package state_test

import (
	"bytes"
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

const testLockKey = testKey + ".tflock"

func lockBody(t *testing.T, since time.Time) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{"holder": "alice", "since": since.UTC().Format(time.RFC3339)})
	if err != nil {
		t.Fatalf("marshal lock: %v", err)
	}
	return body
}

func TestLockStatusWithoutALock(t *testing.T) {
	bucket := seededBucket(t)
	bucket.SeedObject(testBucket, testKey, []byte("state"))
	bucket.Reset()

	status, err := state.Status(context.Background(), bucket, testBucket, testKey)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.Present {
		t.Errorf("Present = true, want false without a lock object")
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("Status issued mutating calls %v, want none", calls)
	}
}

func TestLockStatusFreshIsNotStale(t *testing.T) {
	bucket := seededBucket(t)
	since := time.Now().UTC().Add(-5 * time.Minute)
	bucket.SeedObject(testBucket, testLockKey, lockBody(t, since))

	status, err := state.Status(context.Background(), bucket, testBucket, testKey)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !status.Present || status.Holder != "alice" || status.Stale {
		t.Errorf("status = %+v, want present, holder alice, not stale", status)
	}
	if status.Age < 4*time.Minute || status.Age > 6*time.Minute {
		t.Errorf("age = %s, want about 5m", status.Age)
	}
	if status.Body != string(lockBody(t, since)) {
		t.Errorf("body = %q, want the raw lock body", status.Body)
	}
}

func TestLockStatusOlderThanThirtyMinutesIsStale(t *testing.T) {
	cases := []struct {
		name string
		seed func(*fakes.FakeBucket)
	}{
		{"tofuops document", func(b *fakes.FakeBucket) {
			b.SeedObject(testBucket, testLockKey, lockBody(t, time.Now().UTC().Add(-31*time.Minute)))
		}},
		{"opentofu document", func(b *fakes.FakeBucket) {
			created := time.Now().UTC().Add(-31 * time.Minute).Format(time.RFC3339)
			b.SeedObject(testBucket, testLockKey, []byte(`{"ID":"abc","Who":"bob","Created":"`+created+`"}`))
		}},
		{"object metadata fallback", func(b *fakes.FakeBucket) {
			b.SeedObjectVersion(testBucket, testLockKey, awsapi.ObjectVersion{
				VersionID:    "v1",
				LastModified: time.Now().UTC().Add(-time.Hour),
			}, []byte(`{}`))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bucket := seededBucket(t)
			tc.seed(bucket)

			status, err := state.Status(context.Background(), bucket, testBucket, testKey)
			if err != nil {
				t.Fatalf("Status: %v", err)
			}
			if !status.Present || !status.Stale {
				t.Errorf("status = %+v, want present and stale", status)
			}
		})
	}
}

// deleteHookBucket runs beforeDelete when DeleteObject is called.
type deleteHookBucket struct {
	*fakes.FakeBucket
	beforeDelete func(bucket, key, versionID string)
}

func (b *deleteHookBucket) DeleteObject(ctx context.Context, bucket, key, versionID string) error {
	if b.beforeDelete != nil {
		b.beforeDelete(bucket, key, versionID)
	}
	return b.FakeBucket.DeleteObject(ctx, bucket, key, versionID)
}

func TestReleaseSavesTheLockBeforeDeletingOnlyTheLockObject(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	t.Setenv(allowDestroyEnv, "1")
	base := seededBucket(t)
	base.SeedObject(testBucket, testKey, []byte("state-body"))
	lockMeta := base.SeedObject(testBucket, testLockKey, lockBody(t, time.Now().UTC()))
	bucket := &deleteHookBucket{FakeBucket: base}
	var deleted []string
	backupPresentAtDelete := false
	bucket.beforeDelete = func(_, key, _ string) {
		deleted = append(deleted, key)
		paths, _ := filepath.Glob(filepath.Join(backupRoot, "dev", "locks", "*.lock.json"))
		backupPresentAtDelete = len(paths) == 1
	}
	var stdout bytes.Buffer

	backupPath, err := state.Release(context.Background(), bucket, testBucket, testKey, "dev", testProject,
		state.Approval{Resource: "dev", Confirmed: true, Stdout: &stdout})
	if err != nil {
		t.Fatalf("Release: %v", err)
	}
	if !backupPresentAtDelete {
		t.Error("DeleteObject ran before the lock backup was written")
	}
	assertDeletedOnlyTheLock(t, deleted)
	assertLockBackup(t, backupPath, lockMeta)
	if !strings.Contains(stdout.String(), "alice") {
		t.Errorf("stdout = %q, want the lock body printed", stdout.String())
	}
	assertLockReleasedStateIntact(t, base)
}

func assertDeletedOnlyTheLock(t *testing.T, deleted []string) {
	t.Helper()
	if len(deleted) != 1 || deleted[0] != testLockKey {
		t.Errorf("deleted keys = %v, want only %s", deleted, testLockKey)
	}
}

func assertLockBackup(t *testing.T, backupPath string, lockMeta awsapi.ObjectMeta) {
	t.Helper()
	if !strings.Contains(backupPath, filepath.Join("dev", "locks")) || !strings.HasSuffix(backupPath, ".lock.json") {
		t.Errorf("backup path = %q, want <backup>/dev/locks/<ts>.lock.json", backupPath)
	}
	assertPrivateFile(t, backupPath)
	assertPrivateDir(t, filepath.Dir(backupPath))
	backup, err := state.ReadLockBackup(backupPath)
	if err != nil {
		t.Fatalf("ReadLockBackup: %v", err)
	}
	if backup.Key != testLockKey || backup.VersionID != lockMeta.VersionID || backup.Holder != "alice" {
		t.Errorf("lock backup = %+v, want key/version/holder of the released lock", backup)
	}
	if !strings.Contains(backup.Body, "alice") || !strings.Contains(backup.Body, `"since"`) {
		t.Errorf("lock backup body = %q, want the lock body", backup.Body)
	}
}

func assertLockReleasedStateIntact(t *testing.T, base *fakes.FakeBucket) {
	t.Helper()
	_, liveBody, err := base.GetObject(context.Background(), testBucket, testKey, "")
	if err != nil || string(liveBody) != "state-body" {
		t.Errorf("state object changed by lock release: body %q, err %v", liveBody, err)
	}
	status, err := state.Status(context.Background(), base, testBucket, testKey)
	if err != nil || status.Present {
		t.Errorf("status after release = %+v, err %v; want no lock", status, err)
	}
}

func TestReleaseWithoutALockExitsTwo(t *testing.T) {
	t.Setenv(allowDestroyEnv, "1")
	bucket := seededBucket(t)

	_, err := state.Release(context.Background(), bucket, testBucket, testKey, "dev", testProject,
		state.Approval{Resource: "dev", Confirmed: true})

	requireExitCode(t, err, exitcode.Usage)
	want := "no lock object at " + testLockKey
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("release without a lock issued mutating calls %v, want none", calls)
	}
}

func TestReleaseDeniedApprovalIssuesNoDelete(t *testing.T) {
	t.Setenv(allowDestroyEnv, "")
	bucket := seededBucket(t)
	bucket.SeedObject(testBucket, testLockKey, lockBody(t, time.Now().UTC()))
	bucket.Reset()

	_, err := state.Release(context.Background(), bucket, testBucket, testKey, "dev", testProject,
		state.Approval{Resource: "dev", Confirmed: true})

	requireExitCode(t, err, exitcode.Usage)
	if len(bucket.Calls) != 0 {
		t.Errorf("denied release issued calls %v, want none", bucket.Calls)
	}
	status, statusErr := state.Status(context.Background(), bucket, testBucket, testKey)
	if statusErr != nil || !status.Present {
		t.Errorf("lock after denied release = %+v, err %v; want it left in place", status, statusErr)
	}
}

func TestReleaseBackupFailureDoesNotDelete(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	t.Setenv(state.EnvBackupDir, blocker)
	t.Setenv(allowDestroyEnv, "1")
	bucket := seededBucket(t)
	bucket.SeedObject(testBucket, testLockKey, lockBody(t, time.Now().UTC()))

	_, err := state.Release(context.Background(), bucket, testBucket, testKey, "dev", testProject,
		state.Approval{Resource: "dev", Confirmed: true})

	requireExitCode(t, err, exitcode.AWS)
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("failed lock backup still issued mutating calls %v", calls)
	}
}

func TestReadLockBackupRejectsMissingFile(t *testing.T) {
	_, err := state.ReadLockBackup(filepath.Join(t.TempDir(), "missing.lock.json"))
	if err == nil {
		t.Fatal("ReadLockBackup of a missing file = nil, want an error")
	}
	var coded *exitcode.Error
	if !errors.As(err, &coded) || coded.Code != exitcode.AWS {
		t.Errorf("error = %v, want an AWS/IO exit-4 error", err)
	}
}
