package cli

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

const (
	setupBucket   = "linia-tfstate-454334563305"
	setupAccount  = "454334563305"
	setupRegion   = "us-east-1"
	setupHolder   = "arn:aws:iam::454334563305:role/tofuops-setup"
	setupLock     = "tofuops/setup.lock"
	setupResource = "s3://" + setupBucket
)

// fakeSetupClients satisfies setupClients with the in-memory fakes.
type fakeSetupClients struct {
	sts    *fakes.FakeSTS
	bucket *fakes.FakeBucket
	kms    *fakes.FakeKMS
	iam    *fakes.FakeIAM
	dynamo *fakes.FakeDynamo
}

func (f fakeSetupClients) STS() awsapi.STSAPI       { return f.sts }
func (f fakeSetupClients) Bucket() awsapi.BucketAPI { return f.bucket }
func (f fakeSetupClients) KMS() awsapi.KMSAPI       { return f.kms }
func (f fakeSetupClients) IAM() awsapi.IAMAPI       { return f.iam }
func (f fakeSetupClients) Dynamo() awsapi.DynamoAPI { return f.dynamo }

func withFakeSetupClients(t *testing.T, clients fakeSetupClients) {
	t.Helper()
	previous := newSetupClients
	newSetupClients = func(context.Context, string) (setupClients, error) { return clients, nil }
	t.Cleanup(func() { newSetupClients = previous })
}

// setupWorkspace writes a tofuops.yaml whose state block carries stateExtra and
// points the audit log at a temporary file.
func setupWorkspace(t *testing.T, stateExtra string) (configPath, auditPath string) {
	t.Helper()
	root := t.TempDir()
	document := `schema_version: 1
project: linia
account_id: "` + setupAccount + `"
region: ` + setupRegion + `
state:
  prefix: tofuops
` + stateExtra + `envs: [dev]
github:
  org: Stone-IT-Cloud
  repo: linia
`
	configPath = filepath.Join(root, "tofuops.yaml")
	mustWrite(t, configPath, document)
	auditPath = filepath.Join(t.TempDir(), "audit.jsonl")
	t.Setenv(audit.EnvAuditLog, auditPath)
	return configPath, auditPath
}

// setupFakes returns fakes whose STS reports the account the workspace targets.
func setupFakes() fakeSetupClients {
	sts := &fakes.FakeSTS{}
	sts.SeedIdentity(awsapi.Identity{Account: setupAccount, ARN: setupHolder})
	return fakeSetupClients{
		sts:    sts,
		bucket: &fakes.FakeBucket{},
		kms:    &fakes.FakeKMS{Account: setupAccount, Region: setupRegion},
		iam:    &fakes.FakeIAM{Account: setupAccount},
		dynamo: &fakes.FakeDynamo{Account: setupAccount, Region: setupRegion},
	}
}

// setupSinceNow returns the timestamp a lock taken right now carries.
func setupSinceNow() string { return time.Now().UTC().Format(time.RFC3339) }

// setupReportStep is one line of the text report: its id and resource.
type setupReportStep struct {
	id       string
	resource string
}

// setupReportSteps is the action order of a fresh run over the dev environment.
func setupReportSteps() []setupReportStep {
	aliasARN := "arn:aws:kms:" + setupRegion + ":" + setupAccount + ":alias/linia-tfstate-dev"
	oidcARN := "arn:aws:iam::" + setupAccount + ":oidc-provider/token.actions.githubusercontent.com"
	planARN := "arn:aws:iam::" + setupAccount + ":role/linia-tofu-plan"
	deployARN := "arn:aws:iam::" + setupAccount + ":role/linia-tofu-deploy-dev"
	steps := []setupReportStep{
		{"bucket", setupResource},
		{"versioning", setupResource},
		{"public-access-block", setupResource},
		{"ownership", setupResource},
		{"bucket-policy", setupResource},
		{"lifecycle", setupResource},
		{"tags", setupResource},
		{"oidc", oidcARN},
		{"role:plan", planARN},
		{"attach:plan", planARN},
		{"role:deploy:dev", deployARN},
		{"attach:deploy:dev", deployARN},
		{"kms:dev", aliasARN},
		{"kms-alias:dev", "alias/linia-tfstate-dev"},
		{"encryption", setupResource},
		{"inline:plan", planARN},
		{"inline:deploy:dev", deployARN},
	}
	return steps
}

// setupLines is the text output of a run whose steps all report action.
func setupLines(action string) string {
	var out strings.Builder
	for _, step := range setupReportSteps() {
		out.WriteString(action + "  " + step.id + "  " + step.resource + "\n")
	}
	return out.String()
}

// expectedSetupAuditActions is the audit action list of a run whose steps all report
// action: one "<verb> <step> <resource>" entry per report line.
func expectedSetupAuditActions(action string) []string {
	actions := make([]string, 0, len(setupReportSteps()))
	for _, step := range setupReportSteps() {
		actions = append(actions, action+" "+step.id+" "+step.resource)
	}
	return actions
}

// expectedSetupJSON renders the --json document of a fresh run whose every
// action is action.
func expectedSetupJSON(action string) string {
	var out strings.Builder
	out.WriteString(`{"schema_version":1,"ok":true,"dry_run":false,"account":"` + setupAccount + `","region":"` + setupRegion + `","actions":[`)
	for index, step := range setupReportSteps() {
		if index > 0 {
			out.WriteString(",")
		}
		out.WriteString(`{"id":"` + step.id + `","resource":"` + step.resource + `","action":"` + action + `"}`)
	}
	out.WriteString("]}\n")
	return out.String()
}

// nonLockWrites returns the mutating calls that are not the setup lock being
// taken and released.
func nonLockWrites(bucket *fakes.FakeBucket) []string {
	var writes []string
	for _, call := range bucket.MutatingCalls() {
		if call == "PutObject "+setupBucket+"/"+setupLock || call == "DeleteObject "+setupBucket+"/"+setupLock {
			continue
		}
		writes = append(writes, call)
	}
	return writes
}

func TestSetupCreatesTheBucketAndPrintsEveryStep(t *testing.T) {
	configPath, auditPath := setupWorkspace(t, "")
	clients := setupFakes()
	withFakeSetupClients(t, clients)

	code, stdout, stderr := runCLI(t, "setup", "--config", configPath)

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	want := setupLines("created") + "17 created, 0 updated, 0 unchanged\n"
	if stdout != want {
		t.Errorf("stdout = %q\nwant %q", stdout, want)
	}
	if len(nonLockWrites(clients.bucket)) == 0 {
		t.Error("the run recorded no bucket write; the fake was not wired")
	}
	assertSetupAudit(t, auditPath)
}

// assertSetupAudit checks the single audit record of a successful setup run.
func assertSetupAudit(t *testing.T, auditPath string) {
	t.Helper()
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 {
		t.Fatalf("audit records = %d, want 1", len(records))
	}
	record := records[0]
	if record.Command != "setup" || record.Bucket != setupBucket || record.Account != setupAccount ||
		record.Region != setupRegion || record.CallerARN != setupHolder {
		t.Errorf("audit record = %+v, want the run identified by command, bucket, account, region and caller ARN", record)
	}
	if record.Result != "ok" || record.ExitCode != exitcode.OK || record.DurationMS < 0 {
		t.Errorf("audit result/exit/duration = %q/%d/%d, want ok/0 and a duration", record.Result, record.ExitCode, record.DurationMS)
	}
	if want := expectedSetupAuditActions("created"); !slices.Equal(record.Actions, want) {
		t.Errorf("audit actions = %v, want %v", record.Actions, want)
	}
}

func TestSetupSecondRunIsANoOp(t *testing.T) {
	configPath, auditPath := setupWorkspace(t, "")
	clients := setupFakes()
	withFakeSetupClients(t, clients)
	if code, _, stderr := runCLI(t, "setup", "--config", configPath); code != exitcode.OK {
		t.Fatalf("first run: exit = %d (stderr: %s)", code, stderr)
	}
	clients.bucket.Reset()

	code, stdout, stderr := runCLI(t, "setup", "--config", configPath)

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	want := setupLines("unchanged") + "0 created, 0 updated, 17 unchanged\nnothing to do\n"
	if stdout != want {
		t.Errorf("stdout = %q\nwant %q", stdout, want)
	}
	if writes := nonLockWrites(clients.bucket); len(writes) != 0 {
		t.Errorf("the second run wrote %v, want nothing beyond the lock", writes)
	}
	records := readAuditRecords(t, auditPath)
	if len(records) != 2 {
		t.Fatalf("audit records = %d, want one per run", len(records))
	}
	if want := expectedSetupAuditActions("unchanged"); !slices.Equal(records[1].Actions, want) {
		t.Errorf("second run audit actions = %v, want %v", records[1].Actions, want)
	}
}

func TestSetupJSONDocument(t *testing.T) {
	configPath, _ := setupWorkspace(t, "")
	withFakeSetupClients(t, setupFakes())

	code, stdout, stderr := runCLI(t, "setup", "--config", configPath, "--json")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	want := expectedSetupJSON("created")
	if stdout != want {
		t.Errorf("stdout = %q\nwant %q", stdout, want)
	}
}

func TestSetupDryRunWithDriftExitsThree(t *testing.T) {
	configPath, auditPath := setupWorkspace(t, "")
	clients := setupFakes()
	withFakeSetupClients(t, clients)

	code, stdout, stderr := runCLI(t, "setup", "--config", configPath, "--dry-run", "--json")

	if code != exitcode.Drift {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.Drift, stderr)
	}
	if !strings.HasPrefix(stdout, `{"schema_version":1,"ok":true,"dry_run":true,"account":"454334563305","region":"us-east-1","actions":[`) {
		t.Errorf("stdout = %q, want the dry-run document", stdout)
	}
	if strings.Count(stdout, `"action":"would-create"`) != 17 {
		t.Errorf("stdout = %q, want every step reported as would-create", stdout)
	}
	if writes := clients.bucket.MutatingCalls(); len(writes) != 0 {
		t.Errorf("dry-run wrote %v, want nothing at all", writes)
	}
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 || records[0].ExitCode != exitcode.Drift || records[0].Result != "drift" {
		t.Errorf("audit records = %+v, want one drift record with exit code 3", records)
	}
	if len(records) == 1 {
		if want := expectedSetupAuditActions("would-create"); !slices.Equal(records[0].Actions, want) {
			t.Errorf("dry-run audit actions = %v, want %v", records[0].Actions, want)
		}
	}
}

func TestSetupDryRunOnAConvergedBucketExitsZero(t *testing.T) {
	configPath, _ := setupWorkspace(t, "")
	clients := setupFakes()
	withFakeSetupClients(t, clients)
	if code, _, stderr := runCLI(t, "setup", "--config", configPath); code != exitcode.OK {
		t.Fatalf("converge: exit = %d (stderr: %s)", code, stderr)
	}

	code, stdout, stderr := runCLI(t, "setup", "--config", configPath, "--dry-run")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if !strings.HasSuffix(stdout, "0 created, 0 updated, 17 unchanged\nnothing to do\n") {
		t.Errorf("stdout = %q, want the no-op summary", stdout)
	}
}

func TestSetupAccountMismatchExitsTwoBeforeAnyCall(t *testing.T) {
	configPath, _ := setupWorkspace(t, "")
	clients := setupFakes()
	clients.sts.SeedIdentity(awsapi.Identity{Account: "999999999999", ARN: "arn:aws:iam::999999999999:user/ci"})
	withFakeSetupClients(t, clients)

	code, _, stderr := runCLI(t, "setup", "--config", configPath)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, "999999999999") || !strings.Contains(stderr, setupAccount) {
		t.Errorf("stderr = %q, want both accounts named", stderr)
	}
	if len(clients.bucket.Calls) != 0 {
		t.Errorf("bucket calls = %v, want none before the account check passes", clients.bucket.Calls)
	}
}

func TestSetupRegionMismatchExitsTwoWithoutAWrite(t *testing.T) {
	configPath, _ := setupWorkspace(t, "")
	clients := setupFakes()
	clients.bucket.SeedBucket(setupBucket, "eu-west-1")
	withFakeSetupClients(t, clients)

	code, stdout, stderr := runCLI(t, "setup", "--config", configPath)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "eu-west-1") || !strings.Contains(stderr, setupRegion) {
		t.Errorf("stderr = %q, want both regions named", stderr)
	}
	if writes := clients.bucket.MutatingCalls(); len(writes) != 0 {
		t.Errorf("a region mismatch wrote %v, want nothing", writes)
	}
}

func TestSetupUnknownEnvironmentExitsTwo(t *testing.T) {
	configPath, _ := setupWorkspace(t, "")
	clients := setupFakes()
	withFakeSetupClients(t, clients)

	code, _, stderr := runCLI(t, "setup", "--config", configPath, "--env", "staging")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, "is not configured") {
		t.Errorf("stderr = %q, want the unknown-environment message", stderr)
	}
	if len(clients.sts.Calls) != 0 || len(clients.bucket.Calls) != 0 {
		t.Errorf("calls = %v / %v, want none for an unknown environment", clients.sts.Calls, clients.bucket.Calls)
	}
}

func TestSetupWithAFreshLockExitsTwo(t *testing.T) {
	configPath, _ := setupWorkspace(t, "")
	clients := setupFakes()
	clients.bucket.SeedBucket(setupBucket, setupRegion)
	clients.bucket.SeedObject(setupBucket, setupLock, []byte(`{"holder":"arn:aws:iam::454334563305:role/other","since":"`+setupSinceNow()+`","ttl_seconds":900}`))
	withFakeSetupClients(t, clients)

	code, _, stderr := runCLI(t, "setup", "--config", configPath)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, "role/other") {
		t.Errorf("stderr = %q, want the lock holder named", stderr)
	}
	for _, write := range nonLockWrites(clients.bucket) {
		if write != "PutVersioning "+setupBucket {
			t.Errorf("a refused lock wrote %q, want only the versioning enablement that precedes the lock", write)
		}
	}
}

func TestSetupReportsTheActionsAppliedBeforeAFailure(t *testing.T) {
	configPath, auditPath := setupWorkspace(t, "")
	clients := setupFakes()
	clients.bucket.SetError("PutVersioning", awsapi.ErrAccessDenied)
	withFakeSetupClients(t, clients)

	code, stdout, stderr := runCLI(t, "setup", "--config", configPath, "--json")

	if code != exitcode.AWS {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.AWS, stderr)
	}
	want := `{"schema_version":1,"ok":false,"dry_run":false,"account":"454334563305","region":"us-east-1","actions":[` +
		`{"id":"bucket","resource":"s3://linia-tfstate-454334563305","action":"created"},` +
		`{"id":"versioning","resource":"s3://linia-tfstate-454334563305","action":"failed","detail":"put the versioning of bucket linia-tfstate-454334563305: aws: access denied"}]}` + "\n"
	if stdout != want {
		t.Errorf("stdout = %q\nwant %q", stdout, want)
	}
	if !strings.Contains(stderr, "puts the versioning") && !strings.Contains(stderr, "put the versioning") {
		t.Errorf("stderr = %q, want the failure message", stderr)
	}
	assertFailedSetupAudit(t, auditPath)
}

// assertFailedSetupAudit checks the single audit record of a failed setup run.
func assertFailedSetupAudit(t *testing.T, auditPath string) {
	t.Helper()
	records := readAuditRecords(t, auditPath)
	if len(records) != 1 || records[0].Result != "error" || records[0].ExitCode != exitcode.AWS {
		t.Fatalf("audit records = %+v, want one error record with exit %d", records, exitcode.AWS)
	}
	record := records[0]
	wantActions := []string{
		"created bucket " + setupResource,
		"failed versioning " + setupResource,
	}
	if !slices.Equal(record.Actions, wantActions) {
		t.Errorf("failed run audit actions = %v, want %v", record.Actions, wantActions)
	}
	if record.Command != "setup" || record.Bucket != setupBucket || record.Account != setupAccount ||
		record.Region != setupRegion || record.CallerARN != setupHolder {
		t.Errorf("failed run audit record = %+v, want the existing identity fields unchanged", record)
	}
}

func TestSetupKMSIgnoresTheTfvarsPlaceholderAndUsesTheAliasARN(t *testing.T) {
	configPath, _ := setupWorkspace(t, "  sse: aws:kms\n")
	clients := setupFakes()
	withFakeSetupClients(t, clients)
	root := filepath.Dir(configPath)
	mustWrite(t, filepath.Join(root, "tf", "main.tf"), "terraform {\n  required_version = \">= 1.13.0\"\n}\n")
	mustWrite(t, filepath.Join(root, "tf", "envs", "dev.tfvars"), "stack = \"dev\"\nstate_kms_key_arn = \"<set the state KMS key ARN from tofuops setup>\"\n")

	code, _, stderr := runCLI(t, "setup", "--config", configPath, "--repo", root, "--env", "dev")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	wantKey := "arn:aws:kms:" + setupRegion + ":" + setupAccount + ":alias/linia-tfstate-dev"
	encryption, err := clients.bucket.GetEncryption(context.Background(), setupBucket)
	if err != nil {
		t.Fatalf("GetEncryption: %v", err)
	}
	if encryption.Algorithm != awsapi.EncryptionKMS || encryption.KMSKeyID != wantKey || !encryption.BucketKeyEnabled {
		t.Errorf("encryption = %+v, want aws:kms with %s and the bucket key", encryption, wantKey)
	}
}

func TestSetupKMSConvergesWithoutAnyTfvarsKey(t *testing.T) {
	configPath, _ := setupWorkspace(t, "  sse: aws:kms\n")
	clients := setupFakes()
	withFakeSetupClients(t, clients)
	root := filepath.Dir(configPath)
	mustWrite(t, filepath.Join(root, "tf", "main.tf"), "terraform {\n  required_version = \">= 1.13.0\"\n}\n")

	code, _, stderr := runCLI(t, "setup", "--config", configPath, "--repo", root)

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	wantKey := "arn:aws:kms:" + setupRegion + ":" + setupAccount + ":alias/linia-tfstate-dev"
	encryption, err := clients.bucket.GetEncryption(context.Background(), setupBucket)
	if err != nil {
		t.Fatalf("GetEncryption: %v", err)
	}
	if encryption.Algorithm != awsapi.EncryptionKMS || encryption.KMSKeyID != wantKey || !encryption.BucketKeyEnabled {
		t.Errorf("encryption = %+v, want aws:kms with %s and the bucket key", encryption, wantKey)
	}
}

func TestSetupRefusesDynamoLockWithUseLockfileBeforeAnyCall(t *testing.T) {
	root := t.TempDir()
	document := `schema_version: 1
project: linia
account_id: "` + setupAccount + `"
region: ` + setupRegion + `
state:
  prefix: tofuops
envs: [dev]
lock:
  mode: dynamodb
  dynamodb_table: linia-locks
github:
  org: Stone-IT-Cloud
  repo: linia
`
	configPath := filepath.Join(root, "tofuops.yaml")
	mustWrite(t, configPath, document)
	mustWrite(t, filepath.Join(root, "tf", "state.tf"), `terraform {
  backend "s3" {
    bucket = "linia-tfstate-454334563305"
    key    = "terraform.tfstate"
    region = "us-east-1"
    use_lockfile = true
  }
}
`)
	t.Setenv(audit.EnvAuditLog, filepath.Join(t.TempDir(), "audit.jsonl"))
	clients := setupFakes()
	called := false
	previous := newSetupClients
	newSetupClients = func(context.Context, string) (setupClients, error) {
		called = true
		return clients, nil
	}
	t.Cleanup(func() { newSetupClients = previous })

	code, stdout, stderr := runCLI(t, "setup", "--config", configPath, "--repo", root)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d", code, exitcode.Usage)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	for _, want := range []string{"lock.mode", "dynamodb", "use_lockfile", "state.tf"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want %q named", stderr, want)
		}
	}
	if called {
		t.Error("newSetupClients was called, want the conflict rule to stop before any AWS client")
	}
	if len(clients.sts.Calls) != 0 || len(clients.dynamo.Calls) != 0 {
		t.Errorf("AWS calls = %v / %v, want none", clients.sts.Calls, clients.dynamo.Calls)
	}
}

func TestSetupReportsTheDynamoLockTableAction(t *testing.T) {
	root := t.TempDir()
	document := `schema_version: 1
project: linia
account_id: "` + setupAccount + `"
region: ` + setupRegion + `
state:
  prefix: tofuops
envs: [dev]
lock:
  mode: dynamodb
  dynamodb_table: linia-locks
github:
  org: Stone-IT-Cloud
  repo: linia
`
	configPath := filepath.Join(root, "tofuops.yaml")
	mustWrite(t, configPath, document)
	mustWrite(t, filepath.Join(root, "tf", "state.tf"), `terraform {
  backend "s3" {
    bucket = "linia-tfstate-454334563305"
    key    = "terraform.tfstate"
    region = "us-east-1"
  }
}
`)
	t.Setenv(audit.EnvAuditLog, filepath.Join(t.TempDir(), "audit.jsonl"))
	clients := setupFakes()
	withFakeSetupClients(t, clients)

	code, stdout, stderr := runCLI(t, "setup", "--config", configPath, "--repo", root, "--json")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	wantAction := `{"id":"dynamodb","resource":"arn:aws:dynamodb:` + setupRegion + `:` + setupAccount + `:table/linia-locks","action":"created"}`
	if !strings.Contains(stdout, wantAction) {
		t.Errorf("stdout = %q, want %q", stdout, wantAction)
	}
	if !slices.Contains(clients.dynamo.MutatingCalls(), "CreateTable linia-locks") {
		t.Errorf("DynamoDB writes = %v, want CreateTable", clients.dynamo.MutatingCalls())
	}
}

func TestSetupFlagsAreDocumented(t *testing.T) {
	want := []string{"config", "dry-run", "env", "json", "repo"}

	if got := FlagNames("setup"); !slices.Equal(got, want) {
		t.Errorf("FlagNames(setup) = %v, want %v", got, want)
	}
}
