package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

func cliLockBody(t *testing.T, holder string, since time.Time) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{"holder": holder, "since": since.UTC().Format(time.RFC3339)})
	if err != nil {
		t.Fatalf("marshal lock: %v", err)
	}
	return body
}

func TestLockStatusNoLockTextAndJSON(t *testing.T) {
	configPath, auditPath := setupWorkspace(t, "")
	bucket := cliSeededBucket()
	withFakeBucketAPI(t, bucket)

	code, stdout, stderr := runCLI(t, "lock", "status", "--config", configPath, "--env", "dev")
	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stdout != "no lock\n" {
		t.Errorf("stdout = %q, want %q", stdout, "no lock\n")
	}

	code, stdout, stderr = runCLI(t, "lock", "status", "--config", configPath, "--env", "dev", "--json")
	if code != exitcode.OK {
		t.Fatalf("json exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("json stderr = %q, want empty", stderr)
	}
	doc := readJSONDocument(t, stdout)
	if doc["present"] != false || doc["stale"] != false || doc["holder"] != "" || doc["age_seconds"] != float64(0) {
		t.Errorf("document = %v, want an absent lock", doc)
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("lock status issued mutating calls %v, want none", calls)
	}
	records := readAuditRecords(t, auditPath)
	if len(records) != 2 || records[0].Command != "lock status" {
		t.Errorf("audit records = %+v, want two lock status records", records)
	}
}

func newStaleLockWorkspace(t *testing.T) (configPath string, bucket *fakes.FakeBucket, body []byte) {
	t.Helper()
	configPath, _ = setupWorkspace(t, "")
	bucket = cliSeededBucket()
	body = cliLockBody(t, "alice", time.Now().UTC().Add(-31*time.Minute))
	bucket.SeedObject(setupBucket, cliLockKey, body)
	withFakeBucketAPI(t, bucket)
	return configPath, bucket, body
}

func TestLockStatusStaleJSON(t *testing.T) {
	configPath, bucket, body := newStaleLockWorkspace(t)

	code, stdout, stderr := runCLI(t, "lock", "status", "--config", configPath, "--env", "dev", "--json")
	if code != exitcode.OK {
		t.Fatalf("json exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("json stderr = %q, want empty", stderr)
	}
	doc := readJSONDocument(t, stdout)
	if doc["present"] != true || doc["stale"] != true || doc["holder"] != "alice" {
		t.Errorf("document = %v, want a stale lock held by alice", doc)
	}
	if doc["body"] != string(body) {
		t.Errorf("body = %v, want the raw lock body", doc["body"])
	}
	if age, ok := doc["age_seconds"].(float64); !ok || age < 1800 {
		t.Errorf("age_seconds = %v, want at least 1800", doc["age_seconds"])
	}
	if since, _ := doc["since"].(string); since == "" {
		t.Errorf("since = %v, want an RFC3339 timestamp", doc["since"])
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("lock status issued mutating calls %v, want none", calls)
	}
}

func TestLockStatusStaleText(t *testing.T) {
	configPath, bucket, body := newStaleLockWorkspace(t)

	code, stdout, stderr := runCLI(t, "lock", "status", "--config", configPath, "--env", "dev")
	if code != exitcode.OK {
		t.Fatalf("text exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stdout, "lock held since ") || !strings.Contains(stdout, " by alice") {
		t.Errorf("stdout = %q, want the holder and since line", stdout)
	}
	if !strings.Contains(stdout, string(body)) {
		t.Errorf("stdout = %q, want the lock body", stdout)
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("lock status issued mutating calls %v, want none", calls)
	}
}

func TestLockReleaseRequiresConfirmationBeforeAnyAWSCall(t *testing.T) {
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "")
	configPath, auditPath := setupWorkspace(t, "")
	cliBackupDir(t)
	bucket := cliSeededBucket()
	bucket.SeedObject(setupBucket, cliLockKey, cliLockBody(t, "alice", time.Now().UTC()))
	withFakeBucketAPI(t, bucket)

	code, stdout, stderr := runCLI(t, "lock", "release", "--config", configPath, "--env", "dev")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	want := "destructive operation requires a TTY confirmation or TOFUOPS_ALLOW_DESTROY=1 with --confirm=<resource>"
	if !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if len(bucket.Calls) != 0 {
		t.Errorf("lock release without confirmation issued calls %v, want none", bucket.Calls)
	}
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 || records[0].Command != "lock release" || records[0].ExitCode != exitcode.Usage {
		t.Errorf("audit records = %+v, want one failed lock release record", records)
	}
}

type lockReleaseCLIFixture struct {
	configPath string
	auditPath  string
	backupRoot string
	bucket     *fakes.FakeBucket
}

func newLockReleaseCLIFixture(t *testing.T, holder string) lockReleaseCLIFixture {
	t.Helper()
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "1")
	configPath, auditPath := setupWorkspace(t, "")
	backupRoot := cliBackupDir(t)
	bucket := cliSeededBucket()
	bucket.SeedObject(setupBucket, cliStateKey, []byte("state-body"))
	bucket.SeedObject(setupBucket, cliLockKey, cliLockBody(t, holder, time.Now().UTC()))
	withFakeBucketAPI(t, bucket)
	return lockReleaseCLIFixture{configPath: configPath, auditPath: auditPath, backupRoot: backupRoot, bucket: bucket}
}

func TestLockReleaseWithConfirmationBacksUpAndDeletesOnlyTheLock(t *testing.T) {
	fixture := newLockReleaseCLIFixture(t, "alice")

	code, stdout, stderr := runCLI(t, "lock", "release", "--config", fixture.configPath, "--env", "dev", "--confirm=dev")
	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	if !strings.Contains(stdout, "alice") || !strings.Contains(stdout, "released lock") {
		t.Errorf("stdout = %q, want the lock body and the release line", stdout)
	}
	assertReleaseDeletedOnlyLock(t, fixture.bucket)
	assertLiveRestoreBody(t, fixture.bucket, "state-body")
	assertLockBackupDirectory(t, fixture.backupRoot)
	assertReleaseAudit(t, fixture.auditPath, "lock release")
}

func assertReleaseDeletedOnlyLock(t *testing.T, bucket *fakes.FakeBucket) {
	t.Helper()
	deletes := 0
	for _, call := range bucket.MutatingCalls() {
		if call == "DeleteObject "+setupBucket+"/"+cliLockKey {
			deletes++
		}
		if call == "DeleteObject "+setupBucket+"/"+cliStateKey {
			t.Errorf("lock release deleted the state object: %v", bucket.MutatingCalls())
		}
	}
	if deletes != 1 {
		t.Errorf("lock DeleteObject calls = %d, want 1 (%v)", deletes, bucket.MutatingCalls())
	}
}

func assertLockBackupDirectory(t *testing.T, backupRoot string) {
	t.Helper()
	dir := filepath.Join(backupRoot, "dev", "locks")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) < 1 {
		t.Errorf("lock backup files in %s = %v, err %v; want at least one", dir, entries, err)
	}
}

func assertReleaseAudit(t *testing.T, auditPath, command string) {
	t.Helper()
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 || records[0].Command != command || records[0].Result != "ok" || records[0].Env != "dev" {
		t.Errorf("audit records = %+v, want one successful %s on dev", records, command)
	}
}

func TestLockReleaseJSONDocument(t *testing.T) {
	fixture := newLockReleaseCLIFixture(t, "bob")

	code, stdout, stderr := runCLI(t, "lock", "release", "--config", fixture.configPath, "--env", "dev", "--confirm=dev", "--json")
	if code != exitcode.OK {
		t.Fatalf("json exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("json stderr = %q, want empty", stderr)
	}
	doc := readJSONDocument(t, stdout)
	if len(doc) != 5 || doc["env"] != "dev" || doc["released"] != true || doc["holder"] != "bob" {
		t.Errorf("document = %v, want env/released/holder for bob", doc)
	}
	backupPath, _ := doc["lock_backup_path"].(string)
	if !strings.HasPrefix(backupPath, fixture.backupRoot) {
		t.Errorf("lock_backup_path = %q, want a path under %s", backupPath, fixture.backupRoot)
	}
	if _, err := os.Stat(backupPath); err != nil {
		t.Errorf("lock backup %q does not exist: %v", backupPath, err)
	}
}

func TestLockReleaseNoLockExitsTwo(t *testing.T) {
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "1")
	configPath, _ := setupWorkspace(t, "")
	cliBackupDir(t)
	bucket := cliSeededBucket()
	withFakeBucketAPI(t, bucket)

	code, _, stderr := runCLI(t, "lock", "release", "--config", configPath, "--env", "dev", "--confirm=dev")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.Usage, stderr)
	}
	if !strings.Contains(stderr, "no lock object at "+cliLockKey) {
		t.Errorf("stderr = %q, want the missing lock message", stderr)
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("release without a lock issued mutating calls %v, want none", calls)
	}
}

func TestStateAndLockGroupsListTheirSubcommands(t *testing.T) {
	for _, tc := range []struct {
		group string
		subs  []string
	}{
		{"state", []string{"backup", "list", "restore"}},
		{"lock", []string{"status", "release"}},
	} {
		code, stdout, stderr := runCLI(t, tc.group, "--help")
		if code != exitcode.OK {
			t.Fatalf("%s --help exit = %d, want 0 (stderr: %s)", tc.group, code, stderr)
		}
		for _, sub := range tc.subs {
			if !strings.Contains(stdout, sub) {
				t.Errorf("%s --help stdout does not list %q:\n%s", tc.group, sub, stdout)
			}
		}
	}
}
