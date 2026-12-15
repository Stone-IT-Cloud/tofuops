package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

type teardownFakeClients struct {
	sts    *fakes.FakeSTS
	bucket awsapi.BucketAPI
	kms    *fakes.FakeKMS
	iam    *fakes.FakeIAM
}

func (f teardownFakeClients) STS() awsapi.STSAPI       { return f.sts }
func (f teardownFakeClients) Bucket() awsapi.BucketAPI { return f.bucket }

func newTeardownFakeClients(bucket awsapi.BucketAPI) teardownFakeClients {
	sts := &fakes.FakeSTS{}
	sts.SeedIdentity(awsapi.Identity{Account: setupAccount, ARN: setupHolder})
	return teardownFakeClients{
		sts:    sts,
		bucket: bucket,
		kms:    &fakes.FakeKMS{Account: setupAccount, Region: setupRegion},
		iam:    &fakes.FakeIAM{Account: setupAccount},
	}
}

func withFakeTeardownClients(t *testing.T, clients teardownClients) {
	t.Helper()
	previous := newTeardownClients
	newTeardownClients = func(context.Context, string) (teardownClients, error) { return clients, nil }
	t.Cleanup(func() { newTeardownClients = previous })
}

// seedTeardownCLIBucket stores 12 live versions across three keys and two
// delete markers, the shape acceptance criterion S1 names.
func seedTeardownCLIBucket(t *testing.T, bucket *fakes.FakeBucket) {
	t.Helper()
	base := time.Now().UTC().Add(-2 * time.Hour)
	keys := []string{
		"tofuops/dev/a/terraform.tfstate",
		"tofuops/dev/b/terraform.tfstate",
		"tofuops/prod/terraform.tfstate",
	}
	for keyIndex, key := range keys {
		for version := 1; version <= 4; version++ {
			body := []byte(fmt.Sprintf("state-%d-%d", keyIndex, version))
			bucket.SeedObjectVersion(setupBucket, key, awsapi.ObjectVersion{
				VersionID:    fmt.Sprintf("k%d-v%d", keyIndex, version),
				LastModified: base.Add(time.Duration(keyIndex*10+version) * time.Minute),
			}, body)
		}
	}
	bucket.SeedObjectVersion(setupBucket, keys[0], awsapi.ObjectVersion{
		VersionID:    "dm-dev",
		LastModified: base.Add(30 * time.Minute),
		DeleteMarker: true,
	}, nil)
	bucket.SeedObjectVersion(setupBucket, keys[2], awsapi.ObjectVersion{
		VersionID:    "dm-prod",
		LastModified: base.Add(31 * time.Minute),
		DeleteMarker: true,
	}, nil)
}

func deleteCallMethods(calls []string) []string {
	var methods []string
	for _, call := range calls {
		method, _, _ := strings.Cut(call, " ")
		if strings.HasPrefix(method, "Delete") {
			methods = append(methods, method)
		}
	}
	return methods
}

func backupFileCounts(t *testing.T, dir string) (objects, index int) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read teardown backup %s: %v", dir, err)
	}
	for _, entry := range entries {
		switch {
		case entry.Name() == "index.json":
			index++
		case strings.HasSuffix(entry.Name(), ".obj"):
			objects++
		}
	}
	return objects, index
}

func TestTeardownJSONBacksUpAndDeletesTheBucket(t *testing.T) {
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "1")
	configPath, auditPath := setupWorkspace(t, "")
	backupRoot := cliBackupDir(t)
	bucket := cliSeededBucket()
	seedTeardownCLIBucket(t, bucket)
	clients := newTeardownFakeClients(bucket)
	withFakeTeardownClients(t, clients)

	code, stdout, stderr := runCLI(t, "teardown", "--config", configPath, "--confirm="+setupBucket, "--json")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	backupPath := assertTeardownJSONDocument(t, stdout, backupRoot)
	if objects, index := backupFileCounts(t, backupPath); objects != 12 || index != 1 {
		t.Errorf("backup files = %d objects/%d index, want 12/1", objects, index)
	}
	assertTeardownJSONStderr(t, stderr, backupPath)
	assertTeardownDeleteCallsOnly(t, bucket)
	if len(clients.kms.Calls) != 0 || len(clients.iam.Calls) != 0 {
		t.Errorf("teardown issued KMS/IAM calls %v / %v, want none", clients.kms.Calls, clients.iam.Calls)
	}
	assertTeardownAudit(t, auditPath, "ok", exitcode.OK)
}

func assertTeardownJSONDocument(t *testing.T, stdout, backupRoot string) string {
	t.Helper()
	doc := readJSONDocument(t, stdout)
	if len(doc) != 7 {
		t.Errorf("json document keys = %v, want the 7 teardown fields", doc)
	}
	backupPath, _ := doc["backup_path"].(string)
	wantPrefix := filepath.Join(backupRoot, setupBucket+"-teardown-")
	if !strings.HasPrefix(backupPath, wantPrefix) {
		t.Errorf("backup_path = %q, want it under %q", backupPath, wantPrefix)
	}
	if doc["bucket"] != setupBucket || doc["versions_deleted"] != float64(12) ||
		doc["delete_markers_deleted"] != float64(2) || doc["bucket_deleted"] != true || doc["dry_run"] != false {
		t.Errorf("document = %v, want bucket, counts 12/2, bucket_deleted true and dry_run false", doc)
	}
	return backupPath
}

func assertTeardownJSONStderr(t *testing.T, stderr, backupPath string) {
	t.Helper()
	if !strings.Contains(stderr, "note: IAM roles and KMS keys are not deleted by teardown") {
		t.Errorf("stderr = %q, want the IAM/KMS note", stderr)
	}
	if !strings.Contains(stderr, backupPath) || !strings.Contains(stderr, "12") || !strings.Contains(stderr, "2") {
		t.Errorf("stderr = %q, want the summary counts and backup path", stderr)
	}
}

func assertTeardownDeleteCallsOnly(t *testing.T, bucket *fakes.FakeBucket) {
	t.Helper()
	if methods := deleteCallMethods(bucket.Calls); !slices.Equal(methods, []string{"DeleteObjects", "DeleteBucket"}) {
		t.Errorf("delete calls = %v, want only DeleteObjects and DeleteBucket", methods)
	}
}

func assertTeardownAudit(t *testing.T, auditPath, result string, code int) {
	t.Helper()
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 {
		t.Fatalf("audit records = %d, want 1", len(records))
	}
	record := records[0]
	if record.Command != "teardown" || record.Bucket != setupBucket || record.Result != result || record.ExitCode != code {
		t.Errorf("audit record = %+v, want command teardown on %s with result %s and exit %d", record, setupBucket, result, code)
	}
	if len(record.Keys) != 0 || record.Entry != "" || record.Store != "" || len(record.Actions) != 0 {
		t.Errorf("audit record carries per-object detail: %+v", record)
	}
}

func TestTeardownWrongConfirmationExitsTwoWithNoAWSCall(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"mismatched", []string{"--confirm=other-bucket"}},
		{"empty", []string{"--confirm="}},
		{"missing", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withNonInteractiveStdin(t)
			t.Setenv(cliDestructiveEnv, "1")
			configPath, _ := setupWorkspace(t, "")
			bucket := cliSeededBucket()
			seedTeardownCLIBucket(t, bucket)
			clients := newTeardownFakeClients(bucket)
			withFakeTeardownClients(t, clients)
			args := append([]string{"teardown", "--config", configPath}, tc.args...)

			code, stdout, stderr := runCLI(t, args...)

			if code != exitcode.Usage {
				t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.Usage, stderr)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, "confirm") {
				t.Errorf("stderr = %q, want the confirm refusal", stderr)
			}
			if len(clients.sts.Calls) != 0 || len(bucket.Calls) != 0 || len(clients.kms.Calls) != 0 || len(clients.iam.Calls) != 0 {
				t.Errorf("calls = %v / %v, want none before confirmation", clients.sts.Calls, bucket.Calls)
			}
		})
	}
}

func TestTeardownNonInteractiveWithoutAllowDestroyExitsTwoWithoutListing(t *testing.T) {
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "")
	configPath, auditPath := setupWorkspace(t, "")
	bucket := cliSeededBucket()
	seedTeardownCLIBucket(t, bucket)
	clients := newTeardownFakeClients(bucket)
	withFakeTeardownClients(t, clients)

	code, stdout, stderr := runCLI(t, "teardown", "--config", configPath, "--confirm="+setupBucket)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.Usage, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	want := "destructive operation requires a TTY confirmation or TOFUOPS_ALLOW_DESTROY=1 with --confirm=<resource>"
	if !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if len(bucket.Calls) != 0 {
		t.Errorf("bucket calls = %v, want no listing call", bucket.Calls)
	}
	assertTeardownAudit(t, auditPath, "error", exitcode.Usage)
}

func TestTeardownDownloadFailureExitsFourWithoutDeleting(t *testing.T) {
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "1")
	configPath, auditPath := setupWorkspace(t, "")
	cliBackupDir(t)
	bucket := cliSeededBucket()
	seedTeardownCLIBucket(t, bucket)
	bucket.SetError("GetObject", awsapi.ErrAccessDenied)
	clients := newTeardownFakeClients(bucket)
	withFakeTeardownClients(t, clients)

	code, stdout, stderr := runCLI(t, "teardown", "--config", configPath, "--confirm="+setupBucket)

	if code != exitcode.AWS {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.AWS, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "access denied") {
		t.Errorf("stderr = %q, want the download failure", stderr)
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("failed teardown issued mutating calls %v, want none", calls)
	}
	assertTeardownAudit(t, auditPath, "error", exitcode.AWS)
}

func TestTeardownEmptyBucketDeletesOnlyTheBucket(t *testing.T) {
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "1")
	configPath, auditPath := setupWorkspace(t, "")
	backupRoot := cliBackupDir(t)
	bucket := cliSeededBucket()
	clients := newTeardownFakeClients(bucket)
	withFakeTeardownClients(t, clients)

	code, stdout, stderr := runCLI(t, "teardown", "--config", configPath, "--confirm="+setupBucket, "--json")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	doc := readJSONDocument(t, stdout)
	if doc["versions_deleted"] != float64(0) || doc["delete_markers_deleted"] != float64(0) || doc["bucket_deleted"] != true {
		t.Errorf("document = %v, want zero counts and bucket_deleted true", doc)
	}
	backupPath, _ := doc["backup_path"].(string)
	if !strings.HasPrefix(backupPath, filepath.Join(backupRoot, setupBucket+"-teardown-")) {
		t.Errorf("backup_path = %q, want a teardown path", backupPath)
	}
	if mutating := bucket.MutatingCalls(); !slices.Equal(mutating, []string{"DeleteBucket " + setupBucket}) {
		t.Errorf("mutating calls = %v, want only DeleteBucket", mutating)
	}
	if !slices.Contains(bucket.Calls, "HeadBucket "+setupBucket) {
		t.Errorf("calls = %v, want HeadBucket", bucket.Calls)
	}
	assertTeardownAudit(t, auditPath, "ok", exitcode.OK)
}

func TestTeardownDryRunPrintsCountsAndPathWithoutMutating(t *testing.T) {
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "1")
	configPath, auditPath := setupWorkspace(t, "")
	backupRoot := cliBackupDir(t)
	bucket := cliSeededBucket()
	seedTeardownCLIBucket(t, bucket)
	clients := newTeardownFakeClients(bucket)
	withFakeTeardownClients(t, clients)

	code, stdout, stderr := runCLI(t, "teardown", "--config", configPath, "--confirm="+setupBucket, "--dry-run", "--json")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	backupPath := assertTeardownDryRunDocument(t, stdout, backupRoot)
	assertTeardownJSONStderr(t, stderr, backupPath)
	assertTeardownReadOnly(t, bucket)
	if entries, err := os.ReadDir(backupRoot); err != nil || len(entries) != 0 {
		t.Errorf("dry-run wrote backup root entries %v (err %v), want none", entries, err)
	}
	assertTeardownAudit(t, auditPath, "ok", exitcode.OK)
}

func assertTeardownDryRunDocument(t *testing.T, stdout, backupRoot string) string {
	t.Helper()
	doc := readJSONDocument(t, stdout)
	backupPath, _ := doc["backup_path"].(string)
	if doc["versions_deleted"] != float64(12) || doc["delete_markers_deleted"] != float64(2) ||
		doc["bucket_deleted"] != false || doc["dry_run"] != true {
		t.Errorf("document = %v, want dry-run counts 12/2 and bucket_deleted false", doc)
	}
	if !strings.HasPrefix(backupPath, filepath.Join(backupRoot, setupBucket+"-teardown-")) {
		t.Errorf("backup_path = %q, want the path that would be used", backupPath)
	}
	return backupPath
}

func assertTeardownReadOnly(t *testing.T, bucket *fakes.FakeBucket) {
	t.Helper()
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("read-only teardown issued mutating calls %v, want none", calls)
	}
	for _, call := range bucket.Calls {
		if strings.HasPrefix(call, "GetObject") {
			t.Errorf("read-only teardown downloaded an object: %v", bucket.Calls)
		}
	}
}

func TestTeardownDryRunTextPrintsCountsAndPath(t *testing.T) {
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "1")
	configPath, _ := setupWorkspace(t, "")
	backupRoot := cliBackupDir(t)
	bucket := cliSeededBucket()
	seedTeardownCLIBucket(t, bucket)
	withFakeTeardownClients(t, newTeardownFakeClients(bucket))

	code, stdout, stderr := runCLI(t, "teardown", "--config", configPath, "--confirm="+setupBucket, "--dry-run")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	for _, want := range []string{"12", "2", filepath.Join(backupRoot, setupBucket+"-teardown-")} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want %q", stdout, want)
		}
	}
	if calls := bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("dry-run issued mutating calls %v, want none", calls)
	}
}

func TestTeardownAccountMismatchExitsTwoBeforeListing(t *testing.T) {
	withNonInteractiveStdin(t)
	t.Setenv(cliDestructiveEnv, "1")
	configPath, auditPath := setupWorkspace(t, "")
	bucket := cliSeededBucket()
	seedTeardownCLIBucket(t, bucket)
	clients := newTeardownFakeClients(bucket)
	clients.sts.SeedIdentity(awsapi.Identity{Account: "999999999999", ARN: "arn:aws:iam::999999999999:user/ci"})
	withFakeTeardownClients(t, clients)

	code, stdout, stderr := runCLI(t, "teardown", "--config", configPath, "--confirm="+setupBucket, "--json")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.Usage, stderr)
	}
	doc := readJSONDocument(t, stdout)
	if doc["error"] == "" {
		t.Errorf("json document = %v, want the error document", doc)
	}
	if !strings.Contains(stderr, "999999999999") || !strings.Contains(stderr, setupAccount) {
		t.Errorf("stderr = %q, want both accounts named", stderr)
	}
	if len(bucket.Calls) != 0 {
		t.Errorf("bucket calls = %v, want none before the account check passes", bucket.Calls)
	}
	assertTeardownAudit(t, auditPath, "error", exitcode.Usage)
}

func TestTeardownFlagsAreDeclared(t *testing.T) {
	want := []string{"config", "confirm", "dry-run", "json"}
	if got := FlagNames("teardown"); !slices.Equal(got, want) {
		t.Errorf("FlagNames(teardown) = %v, want %v", got, want)
	}
}
