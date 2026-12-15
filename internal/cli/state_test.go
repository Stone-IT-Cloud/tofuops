package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/state"
)

const (
	cliStateKey       = "tofuops/dev/terraform.tfstate"
	cliLockKey        = cliStateKey + ".tflock"
	cliDestructiveEnv = "TOFUOPS_ALLOW_DESTROY"
)

func withFakeBucketAPI(t *testing.T, bucket awsapi.BucketAPI) {
	t.Helper()
	previous := newBucketAPI
	newBucketAPI = func(context.Context, string) (awsapi.BucketAPI, error) { return bucket, nil }
	t.Cleanup(func() { newBucketAPI = previous })
}

func withNonInteractiveStdin(t *testing.T) {
	t.Helper()
	previous := stdinIsTerminal
	stdinIsTerminal = func() bool { return false }
	t.Cleanup(func() { stdinIsTerminal = previous })
}

func cliSeededBucket() *fakes.FakeBucket {
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(setupBucket, setupRegion)
	bucket.SeedVersioning(setupBucket, awsapi.VersioningEnabled)
	return bucket
}

func cliBackupDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv(state.EnvBackupDir, root)
	return root
}

func readJSONDocument(t *testing.T, stdout string) map[string]any {
	t.Helper()
	if strings.Count(stdout, "\n") != 1 || !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("stdout = %q, want exactly one JSON document and one newline", stdout)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v (%q)", err, stdout)
	}
	if doc["schema_version"] != float64(1) {
		t.Errorf("schema_version = %v, want 1", doc["schema_version"])
	}
	return doc
}

func TestStateBackupText(t *testing.T) {
	configPath, auditPath := setupWorkspace(t, "")
	backupRoot := cliBackupDir(t)
	bucket := cliSeededBucket()
	body := []byte(`{"version":4,"serial":1}`)
	meta := bucket.SeedObject(setupBucket, cliStateKey, body)
	withFakeBucketAPI(t, bucket)

	code, stdout, stderr := runCLI(t, "state", "backup", "--config", configPath, "--env", "dev")
	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	assertStateBackupTextOutput(t, stdout, backupRoot, meta.VersionID)
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("state backup issued mutating calls %v, want none", calls)
	}
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 || records[0].Command != "state backup" || records[0].Env != "dev" ||
		records[0].Bucket != setupBucket || records[0].Result != "ok" {
		t.Errorf("audit records = %+v, want one state backup record on dev and the bucket", records)
	}
}

func assertStateBackupTextOutput(t *testing.T, stdout, backupRoot, versionID string) {
	t.Helper()
	wantPrefix := "backup " + filepath.Join(backupRoot, "dev") + string(filepath.Separator)
	if !strings.HasPrefix(stdout, wantPrefix) {
		t.Errorf("stdout = %q, want it to start with %q", stdout, wantPrefix)
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], " version="+versionID+" sha256=") || !strings.HasSuffix(lines[0], " size=24") {
		t.Errorf("stdout = %q, want the backup line with version, sha256 and size", stdout)
	}
	if lines[1] != "pruned 0 backups" {
		t.Errorf("pruned line = %q, want pruned 0 backups", lines[1])
	}
}

func assertStateBackupDocument(t *testing.T, doc map[string]any, meta awsapi.ObjectMeta, body []byte) {
	t.Helper()
	if len(doc) != 9 {
		t.Errorf("json document keys = %v, want the 9 backup fields", doc)
	}
	if doc["pruned"] != float64(0) {
		t.Errorf("pruned = %v, want 0", doc["pruned"])
	}
	if doc["env"] != "dev" || doc["bucket"] != setupBucket || doc["key"] != cliStateKey {
		t.Errorf("document identity = %v, want env/bucket/key", doc)
	}
	if doc["version_id"] != meta.VersionID || doc["size"] != float64(len(body)) {
		t.Errorf("document version/size = %v/%v, want %s/%d", doc["version_id"], doc["size"], meta.VersionID, len(body))
	}
	path, _ := doc["path"].(string)
	if _, err := os.Stat(path); err != nil {
		t.Errorf("backup path %q does not exist: %v", path, err)
	}
}

func TestStateBackupJSON(t *testing.T) {
	configPath, auditPath := setupWorkspace(t, "")
	cliBackupDir(t)
	bucket := cliSeededBucket()
	body := []byte(`{"version":4,"serial":1}`)
	meta := bucket.SeedObject(setupBucket, cliStateKey, body)
	withFakeBucketAPI(t, bucket)

	code, stdout, stderr := runCLI(t, "state", "backup", "--config", configPath, "--env", "dev", "--json")
	if code != exitcode.OK {
		t.Fatalf("json exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("json stderr = %q, want empty", stderr)
	}
	doc := readJSONDocument(t, stdout)
	assertStateBackupDocument(t, doc, meta, body)
	if records := readAuditRecords(t, auditPath); len(records) != 1 || records[0].Command != "state backup" {
		t.Errorf("audit records = %+v, want one state backup record", records)
	}
}

func TestStateBackupReadFailureExitsFourAndWritesNoManifest(t *testing.T) {
	configPath, auditPath := setupWorkspace(t, "")
	backupRoot := cliBackupDir(t)
	bucket := cliSeededBucket()
	bucket.SetError("GetObject", awsapi.ErrAccessDenied)
	withFakeBucketAPI(t, bucket)

	code, stdout, stderr := runCLI(t, "state", "backup", "--config", configPath, "--env", "dev")

	if code != exitcode.AWS {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.AWS, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "access denied") {
		t.Errorf("stderr = %q, want the AWS failure", stderr)
	}
	entries, err := os.ReadDir(backupRoot)
	if err != nil {
		t.Fatalf("read backup root: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("backup root entries = %v, want no manifest", entries)
	}
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 || records[0].Result != "error" || records[0].ExitCode != exitcode.AWS {
		t.Errorf("audit records = %+v, want one failed record with exit 4", records)
	}
}

func TestStateBackupRequiresConfiguredEnvironment(t *testing.T) {
	configPath, _ := setupWorkspace(t, "")
	withFakeBucketAPI(t, &fakes.FakeBucket{})

	code, _, stderr := runCLI(t, "state", "backup", "--config", configPath, "--env", "staging")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, "is not configured") {
		t.Errorf("stderr = %q, want the unconfigured environment message", stderr)
	}
}

func seedStateListBucket(t *testing.T) *fakes.FakeBucket {
	t.Helper()
	bucket := cliSeededBucket()
	bucket.SeedObject(setupBucket, cliStateKey, []byte("one"))
	bucket.SeedObject(setupBucket, cliStateKey, []byte("two"))
	bucket.SeedObject(setupBucket, cliLockKey, []byte(`{"holder":"alice"}`))
	withFakeBucketAPI(t, bucket)
	return bucket
}

func TestStateListTextIsReadOnly(t *testing.T) {
	configPath, auditPath := setupWorkspace(t, "")
	bucket := seedStateListBucket(t)

	code, stdout, stderr := runCLI(t, "state", "list", "--config", configPath, "--env", "dev")
	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("stdout lines = %d (%q), want header and two state versions", len(lines), stdout)
	}
	if lines[0] != "VERSION_ID  LAST_MODIFIED  SIZE  LATEST" {
		t.Errorf("header = %q, want the documented table header", lines[0])
	}
	if !strings.Contains(stdout, "v2") || !strings.Contains(stdout, "v1") || strings.Contains(stdout, "tflock") {
		t.Errorf("stdout = %q, want only the two state versions", stdout)
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("state list issued mutating calls %v, want none", calls)
	}
	if records := readAuditRecords(t, auditPath); len(records) != 1 || records[0].Command != "state list" {
		t.Errorf("audit records = %+v, want one state list record", records)
	}
}

func TestStateListJSONIsReadOnly(t *testing.T) {
	configPath, auditPath := setupWorkspace(t, "")
	bucket := seedStateListBucket(t)

	code, stdout, stderr := runCLI(t, "state", "list", "--config", configPath, "--env", "dev", "--json")
	if code != exitcode.OK {
		t.Fatalf("json exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("json stderr = %q, want empty", stderr)
	}
	doc := readJSONDocument(t, stdout)
	assertStateListDocument(t, doc)
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("state list --json issued mutating calls %v, want none", calls)
	}
	if records := readAuditRecords(t, auditPath); len(records) != 1 || records[0].Command != "state list" {
		t.Errorf("audit records = %+v, want one state list record", records)
	}
}

func assertStateListDocument(t *testing.T, doc map[string]any) {
	t.Helper()
	if doc["env"] != "dev" || doc["key"] != cliStateKey {
		t.Errorf("document identity = %v, want env and key", doc)
	}
	versions, ok := doc["versions"].([]any)
	if !ok || len(versions) != 2 {
		t.Fatalf("versions = %v, want two entries", doc["versions"])
	}
	first, ok := versions[0].(map[string]any)
	if !ok {
		t.Fatalf("first version is not an object: %v", versions[0])
	}
	if first["version_id"] != "v2" || first["latest"] != true || first["delete_marker"] != false || first["size"] != float64(3) {
		t.Errorf("first version = %v, want latest v2 with size 3", first)
	}
	if _, ok := first["last_modified"].(string); !ok {
		t.Errorf("last_modified = %v, want an RFC3339 string", first["last_modified"])
	}
}

func TestStateRestoreRequiresConfirmationBeforeAnyAWSCall(t *testing.T) {
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "")
	configPath, auditPath := setupWorkspace(t, "")
	cliBackupDir(t)
	bucket := cliSeededBucket()
	meta := bucket.SeedObject(setupBucket, cliStateKey, []byte("state"))
	withFakeBucketAPI(t, bucket)

	code, stdout, stderr := runCLI(t, "state", "restore", "--config", configPath, "--env", "dev", "--version-id", meta.VersionID)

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
		t.Errorf("restore without confirmation issued calls %v, want none", bucket.Calls)
	}
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 || records[0].Command != "state restore" || records[0].ExitCode != exitcode.Usage {
		t.Errorf("audit records = %+v, want one failed state restore record", records)
	}
}

func TestStateRestoreRejectsMismatchedConfirmation(t *testing.T) {
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "1")
	configPath, _ := setupWorkspace(t, "")
	cliBackupDir(t)
	bucket := cliSeededBucket()
	meta := bucket.SeedObject(setupBucket, cliStateKey, []byte("state"))
	withFakeBucketAPI(t, bucket)

	code, _, stderr := runCLI(t, "state", "restore", "--config", configPath, "--env", "dev",
		"--version-id", meta.VersionID, "--confirm=prod")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.Usage, stderr)
	}
	if len(bucket.Calls) != 0 {
		t.Errorf("mismatched confirmation issued calls %v, want none", bucket.Calls)
	}
}

type restoreCLIFixture struct {
	configPath  string
	auditPath   string
	backupRoot  string
	bucket      *fakes.FakeBucket
	oldMeta     awsapi.ObjectMeta
	currentMeta awsapi.ObjectMeta
}

func newRestoreCLIFixture(t *testing.T) restoreCLIFixture {
	t.Helper()
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "1")
	configPath, auditPath := setupWorkspace(t, "")
	backupRoot := cliBackupDir(t)
	bucket := cliSeededBucket()
	oldMeta := bucket.SeedObject(setupBucket, cliStateKey, []byte("old-state"))
	currentMeta := bucket.SeedObject(setupBucket, cliStateKey, []byte("current-state"))
	withFakeBucketAPI(t, bucket)
	return restoreCLIFixture{configPath: configPath, auditPath: auditPath, backupRoot: backupRoot,
		bucket: bucket, oldMeta: oldMeta, currentMeta: currentMeta}
}

func TestStateRestoreWithConfirmationWritesNewVersionAndAuditsVersions(t *testing.T) {
	fixture := newRestoreCLIFixture(t)

	code, stdout, stderr := runCLI(t, "state", "restore", "--config", fixture.configPath, "--env", "dev",
		"--version-id", fixture.oldMeta.VersionID, "--confirm=dev")
	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	if !strings.HasPrefix(stdout, "restored "+cliStateKey+" from "+fixture.oldMeta.VersionID+" to new version ") ||
		!strings.Contains(stdout, " (backup "+filepath.Join(fixture.backupRoot, "dev")+string(filepath.Separator)) {
		t.Errorf("stdout = %q, want the documented restore line", stdout)
	}
	assertLiveRestoreBody(t, fixture.bucket, "old-state")
	records := readAuditRecords(t, fixture.auditPath)
	if len(records) != 1 {
		t.Fatalf("audit records = %d, want 1", len(records))
	}
	record := records[0]
	if record.Command != "state restore" || record.Env != "dev" || record.Result != "ok" {
		t.Errorf("audit record = %+v, want a successful state restore on dev", record)
	}
	if record.StateVersionBefore != fixture.currentMeta.VersionID || record.StateVersionAfter == "" ||
		record.StateVersionAfter == fixture.currentMeta.VersionID {
		t.Errorf("audit versions = before %q after %q, want %q and a new version",
			record.StateVersionBefore, record.StateVersionAfter, fixture.currentMeta.VersionID)
	}
}

func assertLiveRestoreBody(t *testing.T, bucket *fakes.FakeBucket, want string) {
	t.Helper()
	_, body, err := bucket.GetObject(context.Background(), setupBucket, cliStateKey, "")
	if err != nil || string(body) != want {
		t.Errorf("live state = %q, err %v; want %s", body, err, want)
	}
}

func TestStateRestoreJSONDocument(t *testing.T) {
	fixture := newRestoreCLIFixture(t)

	code, stdout, stderr := runCLI(t, "state", "restore", "--config", fixture.configPath, "--env", "dev",
		"--version-id", fixture.oldMeta.VersionID, "--confirm=dev", "--json")
	if code != exitcode.OK {
		t.Fatalf("json exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("json stderr = %q, want empty", stderr)
	}
	doc := readJSONDocument(t, stdout)
	if doc["env"] != "dev" || doc["from_version_id"] != fixture.oldMeta.VersionID {
		t.Errorf("document = %v, want env dev and from_version_id %s", doc, fixture.oldMeta.VersionID)
	}
	if doc["new_version_id"] == "" || doc["new_version_id"] == fixture.oldMeta.VersionID || doc["sha256"] == "" {
		t.Errorf("document = %v, want a new_version_id and sha256", doc)
	}
	backupPath, _ := doc["backup_path"].(string)
	if _, err := os.Stat(backupPath); err != nil {
		t.Errorf("backup_path %q does not exist: %v", backupPath, err)
	}
}

func TestStateRestoreUnknownVersionExitsTwo(t *testing.T) {
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "1")
	configPath, _ := setupWorkspace(t, "")
	cliBackupDir(t)
	bucket := cliSeededBucket()
	bucket.SeedObject(setupBucket, cliStateKey, []byte("state"))
	withFakeBucketAPI(t, bucket)

	code, stdout, stderr := runCLI(t, "state", "restore", "--config", configPath, "--env", "dev",
		"--version-id", "missing-id", "--confirm=dev")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.Usage, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "missing-id") {
		t.Errorf("stderr = %q, want it to name missing-id", stderr)
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("unknown version issued mutating calls %v, want none", calls)
	}
}

func TestStateRestoreRequiresVersionID(t *testing.T) {
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "1")
	configPath, _ := setupWorkspace(t, "")
	bucket := cliSeededBucket()
	withFakeBucketAPI(t, bucket)

	code, _, stderr := runCLI(t, "state", "restore", "--config", configPath, "--env", "dev", "--confirm=dev")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, "--version-id") {
		t.Errorf("stderr = %q, want it to name --version-id", stderr)
	}
	if len(bucket.Calls) != 0 {
		t.Errorf("missing --version-id issued calls %v, want none", bucket.Calls)
	}
}
