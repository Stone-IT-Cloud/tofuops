package state_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/state"
)

func TestListReturnsOnlyTheExactKeyNewestFirst(t *testing.T) {
	bucket := seededBucket(t)
	now := time.Now().UTC()
	bucket.SeedObjectVersion(testBucket, testKey, awsapi.ObjectVersion{VersionID: "old", LastModified: now.Add(-2 * time.Hour)}, []byte("old"))
	bucket.SeedObjectVersion(testBucket, testKey, awsapi.ObjectVersion{VersionID: "new", LastModified: now.Add(-time.Hour)}, []byte("new"))
	bucket.SeedObjectVersion(testBucket, testKey+".tflock", awsapi.ObjectVersion{VersionID: "lock", LastModified: now}, []byte("lock"))
	bucket.SeedObjectVersion(testBucket, testKey+".bak", awsapi.ObjectVersion{VersionID: "bak", LastModified: now}, []byte("bak"))

	versions, err := state.List(context.Background(), bucket, testBucket, testKey)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(versions) != 2 {
		t.Fatalf("versions = %+v, want exactly the two versions of %s", versions, testKey)
	}
	if versions[0].VersionID != "new" || versions[1].VersionID != "old" {
		t.Errorf("versions order = %s,%s; want new,old", versions[0].VersionID, versions[1].VersionID)
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("List issued mutating calls %v, want none", calls)
	}
}

// putHookBucket runs beforePut when PutObject is called, so a test can prove
// the backup file already existed at that point.
type putHookBucket struct {
	*fakes.FakeBucket
	beforePut func()
}

func (b *putHookBucket) PutObject(ctx context.Context, bucket, key string, body []byte, opts awsapi.PutOptions) (awsapi.ObjectMeta, error) {
	if b.beforePut != nil {
		b.beforePut()
	}
	return b.FakeBucket.PutObject(ctx, bucket, key, body, opts)
}

type restoreFixture struct {
	backupRoot  string
	base        *fakes.FakeBucket
	oldMeta     awsapi.ObjectMeta
	currentMeta awsapi.ObjectMeta
}

func newRestoreFixture(t *testing.T) restoreFixture {
	t.Helper()
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	t.Setenv(allowDestroyEnv, "1")
	base := seededBucket(t)
	oldMeta := base.SeedObject(testBucket, testKey, []byte("old-state"))
	currentMeta := base.SeedObject(testBucket, testKey, []byte("current-state"))
	return restoreFixture{backupRoot: backupRoot, base: base, oldMeta: oldMeta, currentMeta: currentMeta}
}

func newPutHookBucket(backupRoot string, base *fakes.FakeBucket) (*putHookBucket, *bool) {
	bucket := &putHookBucket{FakeBucket: base}
	backupExisted := false
	bucket.beforePut = func() {
		entries, err := filepath.Glob(filepath.Join(backupRoot, "dev", "*.tfstate"))
		if err != nil || len(entries) == 0 {
			return
		}
		if _, latestErr := os.Stat(filepath.Join(backupRoot, "dev", "latest.json")); latestErr == nil {
			backupExisted = true
		}
	}
	return bucket, &backupExisted
}

func TestRestoreBacksUpCurrentStateBeforeWritingTheOldVersion(t *testing.T) {
	fixture := newRestoreFixture(t)
	bucket, backupExisted := newPutHookBucket(fixture.backupRoot, fixture.base)

	result, err := state.Restore(context.Background(), bucket, testBucket, testKey, "dev", testProject, fixture.oldMeta.VersionID,
		state.Approval{Resource: "dev", Confirmed: true})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if !*backupExisted {
		t.Error("PutObject ran before the pre-restore backup was written")
	}
	assertRestoreResult(t, result, fixture.oldMeta, fixture.currentMeta)
	assertRestoreBackupBody(t, result.Path, fixture.backupRoot, "current-state")
	assertRestoreLatestTimestamp(t, fixture, result.DownloadedAt)
	assertRestoreFileMatches(t, fixture.backupRoot, fixture.oldMeta.VersionID, []byte("old-state"))
	assertLiveRestoredState(t, fixture.base, result.NewVersionID)
}

func assertRestoreResult(t *testing.T, result state.RestoreResult, oldMeta, currentMeta awsapi.ObjectMeta) {
	t.Helper()
	if result.FromVersionID != oldMeta.VersionID {
		t.Errorf("FromVersionID = %q, want %q", result.FromVersionID, oldMeta.VersionID)
	}
	if result.NewVersionID == "" || result.VersionID != result.NewVersionID {
		t.Errorf("new version fields = %q/%q, want the created version", result.VersionID, result.NewVersionID)
	}
	if result.PreviousVersionID != currentMeta.VersionID {
		t.Errorf("PreviousVersionID = %q, want %q", result.PreviousVersionID, currentMeta.VersionID)
	}
	if result.SHA256 != sha256Hex([]byte("old-state")) {
		t.Errorf("restored sha = %s, want the old version hash", result.SHA256)
	}
}

func assertRestoreBackupBody(t *testing.T, backupPath, backupRoot, want string) {
	t.Helper()
	if !strings.HasPrefix(backupPath, filepath.Join(backupRoot, "dev")) {
		t.Errorf("backup path = %q, want a path under %s", backupPath, filepath.Join(backupRoot, "dev"))
	}
	body, err := os.ReadFile(backupPath) //nolint:gosec // test reads its own backup.
	if err != nil {
		t.Fatalf("read pre-restore backup: %v", err)
	}
	if string(body) != want {
		t.Errorf("pre-restore backup = %q, want %q", body, want)
	}
}

func assertRestoreLatestTimestamp(t *testing.T, fixture restoreFixture, restoreAt time.Time) {
	t.Helper()
	latest, err := state.LatestBackup("dev", testProject)
	if err != nil {
		t.Fatalf("LatestBackup: %v", err)
	}
	if latest.VersionID != fixture.currentMeta.VersionID {
		t.Errorf("latest backup version = %q, want the current state version %q", latest.VersionID, fixture.currentMeta.VersionID)
	}
	if !latest.DownloadedAt.Before(restoreAt) {
		t.Errorf("pre-restore backup timestamp %s is not earlier than the restore timestamp %s", latest.DownloadedAt, restoreAt)
	}
}

func assertLiveRestoredState(t *testing.T, base *fakes.FakeBucket, newVersionID string) {
	t.Helper()
	meta, liveBody, err := base.GetObject(context.Background(), testBucket, testKey, "")
	if err != nil {
		t.Fatalf("GetObject latest: %v", err)
	}
	if string(liveBody) != "old-state" {
		t.Errorf("live state = %q, want the restored old version", liveBody)
	}
	if meta.VersionID != newVersionID {
		t.Errorf("live version = %q, want the new version %q", meta.VersionID, newVersionID)
	}
	versions, err := state.List(context.Background(), base, testBucket, testKey)
	if err != nil {
		t.Fatalf("List after restore: %v", err)
	}
	if len(versions) != 3 {
		t.Errorf("versions = %d, want 3 (lineage preserved)", len(versions))
	}
}

func assertRestoreFileMatches(t *testing.T, backupRoot, versionID string, want []byte) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(backupRoot, "dev", "restore-*.tfstate"))
	if err != nil {
		t.Fatalf("glob restore files: %v", err)
	}
	if len(matches) != 1 {
		t.Fatalf("restore files = %v, want exactly one", matches)
	}
	body, err := os.ReadFile(matches[0]) //nolint:gosec // test reads its own backup.
	if err != nil {
		t.Fatalf("read restore file: %v", err)
	}
	if string(body) != string(want) {
		t.Errorf("restore file = %q, want %q", body, want)
	}
	manifestPath := strings.TrimSuffix(matches[0], ".tfstate") + ".json"
	data, err := os.ReadFile(manifestPath) //nolint:gosec // test reads its own manifest.
	if err != nil {
		t.Fatalf("read restore manifest: %v", err)
	}
	var manifest state.Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("decode restore manifest: %v", err)
	}
	if manifest.VersionID != versionID || manifest.SHA256 != sha256Hex(want) {
		t.Errorf("restore manifest = %+v, want version %s and its hash", manifest, versionID)
	}
}

func TestRestoreMissingVersionExitsTwoWithoutWrites(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	t.Setenv(allowDestroyEnv, "1")
	bucket := seededBucket(t)
	bucket.SeedObject(testBucket, testKey, []byte("current"))

	_, err := state.Restore(context.Background(), bucket, testBucket, testKey, "dev", testProject, "missing-id",
		state.Approval{Resource: "dev", Confirmed: true})

	requireExitCode(t, err, exitcode.Usage)
	if !strings.Contains(err.Error(), "missing-id") {
		t.Errorf("error = %q, want it to name missing-id", err)
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("missing version issued mutating calls %v, want none", calls)
	}
	if _, statErr := os.Stat(filepath.Join(backupRoot, "dev")); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("rejected restore wrote a backup (stat error %v)", statErr)
	}
}

func TestRestoreDeniedApprovalIssuesNoAWSCalls(t *testing.T) {
	t.Setenv(allowDestroyEnv, "")
	bucket := seededBucket(t)
	meta := bucket.SeedObject(testBucket, testKey, []byte("current"))
	bucket.Reset()

	_, err := state.Restore(context.Background(), bucket, testBucket, testKey, "dev", testProject, meta.VersionID,
		state.Approval{Resource: "dev", Confirmed: true})

	requireExitCode(t, err, exitcode.Usage)
	if len(bucket.Calls) != 0 {
		t.Errorf("denied restore issued calls %v, want none", bucket.Calls)
	}
}

func TestRestoreBackupFailureDoesNotPutObject(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	t.Setenv(state.EnvBackupDir, blocker)
	t.Setenv(allowDestroyEnv, "1")
	bucket := seededBucket(t)
	oldMeta := bucket.SeedObject(testBucket, testKey, []byte("old"))
	bucket.SeedObject(testBucket, testKey, []byte("current"))

	_, err := state.Restore(context.Background(), bucket, testBucket, testKey, "dev", testProject, oldMeta.VersionID,
		state.Approval{Resource: "dev", Confirmed: true})

	requireExitCode(t, err, exitcode.AWS)
	for _, call := range bucket.MutatingCalls() {
		if strings.HasPrefix(call, "PutObject") {
			t.Errorf("failed pre-restore backup still wrote state: %v", bucket.MutatingCalls())
		}
	}
}
