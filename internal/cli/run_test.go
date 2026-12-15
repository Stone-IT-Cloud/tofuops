package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/runner"
	"github.com/Stone-IT-Cloud/tofuops/internal/state"
)

const (
	runBucket      = "linia-tfstate-454334563305"
	runRegion      = "us-east-1"
	runDevStateKey = "tofuops/dev/terraform.tfstate"
	runConfigDoc   = `schema_version: 1
project: linia
account_id: "454334563305"
region: us-east-1
state:
  prefix: tofuops
envs: [dev, prod]
github:
  org: Stone-IT-Cloud
  repo: linia
`
	runMainTF = `terraform {
  required_version = ">= 1.13.0"

  backend "s3" {
    bucket       = "linia-tfstate-454334563305"
    key          = "terraform.tfstate"
    region       = "us-east-1"
    use_lockfile = true
    encrypt      = true
  }
}
`
	runPlanFilePattern = `^\.tofuops/plans/tfplan\.dev\.\d+$`
	runAddShowJSON     = `{"format_version":"1.2","resource_changes":[{"address":"aws_s3_bucket.site","change":{"actions":["create"]}}]}`
	runDestroyShowJSON = `{"format_version":"1.2","resource_changes":[{"address":"aws_instance.a","change":{"actions":["delete"]}},{"address":"aws_instance.b","change":{"actions":["delete"]}}]}`
	runApplyOutput     = "Apply complete! Resources: 1 added, 0 changed, 0 destroyed.\n"
)

// runFakeCall is one child process the fake exec saw.
type runFakeCall struct {
	name string
	args []string
	env  []string
	dir  string
}

// runFakeExec replaces the real tofu binary: it records every call and answers
// the runner commands of a successful run. It never starts a process.
type runFakeExec struct {
	t             *testing.T
	calls         []runFakeCall
	version       string
	showJSON      string
	planOutput    string
	planStderr    string
	planExit      int
	applyOutput   string
	applyError    string
	workspaceFail string
	onApply       func()
	backupSeen    bool
}

func (f *runFakeExec) Run(_ context.Context, dir string, env []string, name string, args ...string) ([]byte, []byte, int, error) {
	f.calls = append(f.calls, runFakeCall{name: name, args: args, env: env, dir: dir})
	if len(args) == 0 {
		return nil, nil, 0, nil
	}
	switch args[0] {
	case "version":
		foundVersion := f.version
		if foundVersion == "" {
			foundVersion = "1.14.2"
		}
		return []byte(`{"terraform_version":"` + foundVersion + `"}`), nil, 0, nil
	case "workspace":
		return f.runWorkspace(env)
	case "plan":
		return f.runPlan(args)
	case "show":
		return []byte(f.showJSON), nil, 0, nil
	case "apply":
		return f.runApply()
	default:
		return nil, nil, 0, nil
	}
}

// runPlan answers the fake tofu plan command, writing the plan file on success.
func (f *runFakeExec) runPlan(args []string) ([]byte, []byte, int, error) {
	if f.planExit != 0 {
		return []byte(f.planOutput), []byte(f.planStderr), f.planExit, nil
	}
	f.writePlanFile(args)
	output := f.planOutput
	if output == "" {
		output = "Plan: 1 to add, 0 to change, 0 to destroy.\n"
	}
	return []byte(output), []byte(f.planStderr), 0, nil
}

// runApply answers the fake tofu apply command after observing the backup.
func (f *runFakeExec) runApply() ([]byte, []byte, int, error) {
	f.observeBackup()
	if f.applyError != "" {
		return nil, []byte(f.applyError), 1, nil
	}
	if f.onApply != nil {
		f.onApply()
	}
	output := f.applyOutput
	if output == "" {
		output = runApplyOutput
	}
	return []byte(output), nil, 0, nil
}

// runWorkspace mimics OpenTofu rejecting workspace select when TF_WORKSPACE
// is present, then honors the configured workspace failure.
func (f *runFakeExec) runWorkspace(env []string) ([]byte, []byte, int, error) {
	if envContains(env, "TF_WORKSPACE") {
		return nil, []byte("The selected workspace is overridden using the TF_WORKSPACE environment variable"), 1, nil
	}
	if f.workspaceFail != "" {
		return nil, []byte(f.workspaceFail), 1, nil
	}
	return nil, nil, 0, nil
}

// writePlanFile writes the plan body the fake tofu plan "produces".
func (f *runFakeExec) writePlanFile(args []string) {
	for _, arg := range args {
		if path, ok := strings.CutPrefix(arg, "-out="); ok {
			mustWrite(f.t, path, `{"planned":true}`)
		}
	}
}

// observeBackup records whether the pre-apply backup already existed when tofu
// apply was invoked.
func (f *runFakeExec) observeBackup() {
	if root := os.Getenv(state.EnvBackupDir); root != "" {
		_, err := os.Stat(filepath.Join(root, "dev", "latest.json")) //nolint:gosec // the backup root is the test's own temp directory.
		f.backupSeen = err == nil
	}
}

// runCalls returns the recorded calls whose first argument is verb.
func (f *runFakeExec) runCalls(verb string) []runFakeCall {
	var out []runFakeCall
	for _, call := range f.calls {
		if len(call.args) > 0 && call.args[0] == verb {
			out = append(out, call)
		}
	}
	return out
}

// withFakeRunExec replaces the process exec of run plan and run apply.
func withFakeRunExec(t *testing.T, fake *runFakeExec) {
	t.Helper()
	previous := newExec
	newExec = func() runner.Exec { return fake }
	t.Cleanup(func() { newExec = previous })
}

// runFixture is a throwaway OpenTofu repository wired to the in-memory fakes.
type runFixture struct {
	root       string
	configPath string
	auditPath  string
	backupRoot string
	bucket     *fakes.FakeBucket
	exec       *runFakeExec
}

func newRunFixture(t *testing.T) *runFixture {
	t.Helper()
	root := t.TempDir()
	writeRunRepository(t, root, runConfigDoc)
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	t.Setenv(audit.EnvAuditLog, auditPath)
	backupRoot := t.TempDir()
	t.Setenv(state.EnvBackupDir, backupRoot)
	t.Setenv("TOFUOPS_ALLOW_DESTROY", "")
	withNonInteractiveStdin(t)
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(runBucket, runRegion)
	bucket.SeedVersioning(runBucket, awsapi.VersioningEnabled)
	bucket.SeedObject(runBucket, runDevStateKey, []byte(`{"version":4,"serial":1}`))
	bucket.SeedObject(runBucket, "tofuops/prod/terraform.tfstate", []byte(`{"version":4,"serial":1}`))
	withFakeBucketAPI(t, bucket)
	exec := &runFakeExec{t: t, showJSON: runAddShowJSON}
	withFakeRunExec(t, exec)
	exec.onApply = func() {
		bucket.SeedObject(runBucket, runDevStateKey, []byte(`{"version":4,"serial":2}`))
	}
	return &runFixture{
		root:       root,
		configPath: filepath.Join(root, "tofuops.yaml"),
		auditPath:  auditPath,
		backupRoot: backupRoot,
		bucket:     bucket,
		exec:       exec,
	}
}

func writeRunRepository(t *testing.T, root, configDoc string) {
	t.Helper()
	mustWrite(t, filepath.Join(root, "tofuops.yaml"), configDoc)
	mustWrite(t, filepath.Join(root, "tf", "main.tf"), runMainTF)
	mustWrite(t, filepath.Join(root, "tf", "envs", "dev.tfvars"), "stack = \"dev\"\n")
	mustWrite(t, filepath.Join(root, "tf", "envs", "prod.tfvars"), "stack = \"prod\"\n")
}

// planIn runs "run plan --json" from the repository root and returns the plan
// document.
func (f *runFixture) planIn(t *testing.T) (int, map[string]any, string) {
	t.Helper()
	code, stdout, stderr := runCLI(t, "run", "plan", "--repo", ".", "--json")
	if stdout == "" {
		return code, nil, stderr
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("plan json stdout = %q: %v", stdout, err)
	}
	return code, doc, stderr
}

func TestRunPlanRefusesAMismatchedTfvarsAndNeverRunsTofu(t *testing.T) {
	fixture := newRunFixture(t)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join(fixture.root, "tf", "envs", "prod.tfvars"))

	code, stdout, stderr := runCLI(t, "run", "plan", "--config", fixture.configPath, "--repo", fixture.root)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want 2 (stderr: %s)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	for _, want := range []string{"prod.tfvars", "dev"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to name %q", stderr, want)
		}
	}
	if len(fixture.exec.calls) != 0 {
		t.Errorf("tofu calls = %v, want zero", fixture.exec.calls)
	}
}

func TestRunPlanRefusesATfvarsThatDeclaresAnotherStack(t *testing.T) {
	fixture := newRunFixture(t)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join(fixture.root, "tf", "envs", "dev.tfvars"))
	mustWrite(t, filepath.Join(fixture.root, "tf", "envs", "dev.tfvars"), "stack = \"prod\"\n")

	code, stdout, stderr := runCLI(t, "run", "plan", "--config", fixture.configPath, "--repo", fixture.root)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want 2 (stderr: %s)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	for _, want := range []string{`"prod"`, "dev"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to name %q", stderr, want)
		}
	}
	if len(fixture.exec.calls) != 0 {
		t.Errorf("tofu calls = %v, want zero", fixture.exec.calls)
	}
}

func TestRunPlanBuildsTheGuardedInvocation(t *testing.T) {
	fixture := newRunFixture(t)
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))
	t.Setenv("TF_VAR_LEAK", "inherited")
	t.Setenv("TF_VAR_SENTRY_DSN", "inherited")

	code, doc, stderr := fixture.planIn(t)

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	planPath := assertRunPlanDocument(t, fixture, doc)
	assertRunPlanInvocation(t, fixture, planPath)
}

// assertRunPlanDocument checks the run plan JSON document and returns the
// absolute plan path.
func assertRunPlanDocument(t *testing.T, fixture *runFixture, doc map[string]any) string {
	t.Helper()
	if doc["schema_version"] != float64(1) || doc["env"] != "dev" {
		t.Errorf("document = %v, want schema_version 1 and env dev", doc)
	}
	planFile, _ := doc["plan_file"].(string)
	if !regexp.MustCompile(runPlanFilePattern).MatchString(planFile) {
		t.Fatalf("plan_file = %q, want it to match %q", planFile, runPlanFilePattern)
	}
	planPath := filepath.Join(fixture.root, planFile)
	if _, err := os.Stat(planPath); err != nil {
		t.Fatalf("plan file %s: %v", planPath, err)
	}
	if doc["plan_sha256"] != sha256File(t, planPath) {
		t.Errorf("plan_sha256 = %v, want the SHA-256 of the plan file", doc["plan_sha256"])
	}
	if doc["add"] != float64(1) || doc["change"] != float64(0) || doc["destroy"] != float64(0) || doc["replace"] != float64(0) {
		t.Errorf("document counts = %v, want 1 add and no other change", doc)
	}
	if _, ok := doc["exit_code"]; ok {
		t.Error("plan document carries an exit_code field")
	}
	return planPath
}

// assertRunPlanInvocation checks the four child processes of a plan run and the
// child environment they received.
func assertRunPlanInvocation(t *testing.T, fixture *runFixture, planPath string) {
	t.Helper()
	if len(fixture.exec.calls) != 4 {
		t.Fatalf("calls = %d, want version, workspace, plan and show", len(fixture.exec.calls))
	}
	versionCall, workspaceCall, planCall, showCall := fixture.exec.calls[0], fixture.exec.calls[1], fixture.exec.calls[2], fixture.exec.calls[3]
	if !slices.Equal(versionCall.args, []string{"version", "-json"}) {
		t.Errorf("version args = %v", versionCall.args)
	}
	if !slices.Equal(workspaceCall.args, []string{"workspace", "select", "dev"}) {
		t.Errorf("workspace args = %v, want workspace select dev", workspaceCall.args)
	}
	wantPlan := []string{
		"plan",
		"-input=false",
		"-lock=false",
		"-var-file=" + filepath.Join(fixture.root, "tf", "envs", "dev.tfvars"),
		"-out=" + planPath,
	}
	if !slices.Equal(planCall.args, wantPlan) {
		t.Errorf("plan args = %v, want %v", planCall.args, wantPlan)
	}
	if !slices.Equal(showCall.args, []string{"show", "-json", planPath}) {
		t.Errorf("show args = %v", showCall.args)
	}
	if planCall.dir != filepath.Join(fixture.root, "tf") {
		t.Errorf("plan dir = %q, want the tf directory", planCall.dir)
	}
	assertPlanChildEnv(t, versionCall.env)
	assertWorkspaceChildEnv(t, workspaceCall.env)
	assertPlanChildEnv(t, planCall.env)
	assertPlanChildEnv(t, showCall.env)
}

// assertWorkspaceChildEnv checks that workspace select runs without
// TF_WORKSPACE while keeping the other fixed TF_* variables.
func assertWorkspaceChildEnv(t *testing.T, env []string) {
	t.Helper()
	if envContains(env, "TF_WORKSPACE") {
		t.Errorf("workspace child env carries TF_WORKSPACE: %v", env)
	}
	for name, value := range map[string]string{"TF_IN_AUTOMATION": "1", "TF_INPUT": "0"} {
		if got := envValue(env, name); got != value {
			t.Errorf("workspace child env %s = %q, want %q", name, got, value)
		}
	}
}

// assertPlanChildEnv checks the fixed TF_* variables and that no inherited
// TF_VAR_* survived into the child environment.
func assertPlanChildEnv(t *testing.T, env []string) {
	t.Helper()
	want := map[string]string{"TF_WORKSPACE": "dev", "TF_IN_AUTOMATION": "1", "TF_INPUT": "0"}
	for name, value := range want {
		if got := envValue(env, name); got != value {
			t.Errorf("child env %s = %q, want %q", name, got, value)
		}
	}
	for _, entry := range env {
		if strings.HasPrefix(entry, "TF_VAR_") {
			t.Errorf("child env carries inherited variable %q, want none", entry)
		}
	}
}

func TestRunPlanChildEnvCarriesPayloadDerivedTFVars(t *testing.T) {
	fixture := newRunFixture(t)
	writeRunRepository(t, fixture.root, runConfigDoc+"secrets:\n  kind: ssm\n  prefix: linia/tf\n")
	ssm := &fakes.FakeSSM{}
	ssm.SeedParameter(awsapi.Parameter{Name: ssmEntryDev, Value: `{"SENTRY_DSN":"value-one"}`, Type: awsapi.ParameterTypeSecureString})
	withFakeSecretClients(t, fakeSecretClients{ssm: ssm})
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))
	t.Setenv("TF_VAR_STALE", "inherited")

	code, _, stderr := fixture.planIn(t)

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	planCall := fixture.exec.runCalls("plan")
	if len(planCall) != 1 {
		t.Fatalf("plan calls = %v, want one", planCall)
	}
	if got := envValue(planCall[0].env, "TF_VAR_SENTRY_DSN"); got != "value-one" {
		t.Errorf("TF_VAR_SENTRY_DSN = %q, want the payload value", got)
	}
	if got := envValue(planCall[0].env, "TF_VAR_STALE"); got != "" {
		t.Errorf("TF_VAR_STALE = %q, want the inherited variable dropped", got)
	}
}

func TestRunPlanCanonicalizesLegacyPayloadKeys(t *testing.T) {
	fixture := newRunFixture(t)
	writeRunRepository(t, fixture.root, runConfigDoc+"secrets:\n  kind: ssm\n  prefix: linia/tf\n")
	mustWrite(t, filepath.Join(fixture.root, "tf", "variables.tf"),
		"variable \"sentry_dsn\" {\n  type      = string\n  sensitive = true\n}\n")
	ssm := &fakes.FakeSSM{}
	ssm.SeedParameter(awsapi.Parameter{Name: ssmEntryDev, Value: `{"SENTRY_DSN":"value-one"}`, Type: awsapi.ParameterTypeSecureString})
	withFakeSecretClients(t, fakeSecretClients{ssm: ssm})
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))

	code, _, stderr := fixture.planIn(t)
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	planCalls := fixture.exec.runCalls("plan")
	if len(planCalls) != 1 {
		t.Fatalf("plan calls = %v, want one", planCalls)
	}
	if got := envValue(planCalls[0].env, "TF_VAR_sentry_dsn"); got != "value-one" {
		t.Errorf("TF_VAR_sentry_dsn = %q, want the canonicalized payload value", got)
	}
	if envContains(planCalls[0].env, "TF_VAR_SENTRY_DSN") {
		t.Error("plan env still carries the uppercase TF_VAR_SENTRY_DSN")
	}
}

func TestRunPlanPrintsTheSummaryAndExitsThreeOnDestroy(t *testing.T) {
	fixture := newRunFixture(t)
	fixture.exec.showJSON = runDestroyShowJSON
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))

	code, stdout, stderr := runCLI(t, "run", "plan", "--repo", ".")

	if code != 3 {
		t.Fatalf("exit = %d, want 3 (stderr: %s)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty for a silent drift exit", stderr)
	}
	planPath := assertPlanSummaryText(t, stdout)
	assertPlanAuditRecord(t, fixture, planPath)
}

// assertPlanSummaryText checks the text report of a destructive plan and
// returns the plan path it printed.
func assertPlanSummaryText(t *testing.T, stdout string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	summaryStart := -1
	for index, line := range lines {
		if strings.HasPrefix(line, "plan: ") {
			summaryStart = index
			break
		}
	}
	if summaryStart < 0 {
		t.Fatalf("stdout = %q, want the plan summary after the streamed tofu output", stdout)
	}
	summary := lines[summaryStart:]
	if len(summary) != 4 {
		t.Fatalf("stdout = %q, want summary, plan path and two destroyed addresses after the tofu output", stdout)
	}
	if summary[0] != "plan: 0 to add, 0 to change, 2 to destroy, 0 to replace" {
		t.Errorf("summary line = %q", summary[0])
	}
	if !strings.HasPrefix(summary[1], "plan file: .tofuops/plans/tfplan.dev.") {
		t.Fatalf("plan file line = %q", summary[1])
	}
	if summary[2] != "destroyed: aws_instance.a" || summary[3] != "destroyed: aws_instance.b" {
		t.Errorf("destroyed lines = %q, %q", summary[2], summary[3])
	}
	return strings.TrimPrefix(summary[1], "plan file: ")
}

// assertPlanAuditRecord checks the one audit record of that plan run.
func assertPlanAuditRecord(t *testing.T, fixture *runFixture, planPath string) {
	t.Helper()
	records := readAuditRecords(t, fixture.auditPath)
	if len(records) != 1 {
		t.Fatalf("audit records = %+v, want one", records)
	}
	record := records[0]
	if record.Command != "run plan" || record.Env != "dev" || record.Result != "ok" || record.ExitCode != 3 {
		t.Errorf("audit record = %+v, want a successful run plan record with exit 3", record)
	}
	if record.PlanSHA256 != sha256File(t, filepath.Join(fixture.root, planPath)) {
		t.Errorf("audit plan_sha256 = %q, want the plan file hash", record.PlanSHA256)
	}
}

func TestRunPlanJSONListsTheDestroyedAddresses(t *testing.T) {
	fixture := newRunFixture(t)
	fixture.exec.showJSON = runDestroyShowJSON
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))

	code, stdout, _ := runCLI(t, "run", "plan", "--repo", ".", "--json")

	if code != 3 {
		t.Fatalf("exit = %d, want 3", code)
	}
	doc := readJSONDocument(t, stdout)
	if doc["destroy"] != float64(2) || doc["add"] != float64(0) {
		t.Errorf("document = %v, want two destroys", doc)
	}
	destroyed, ok := doc["destroyed"].([]any)
	if !ok || len(destroyed) != 2 || destroyed[0] != "aws_instance.a" || destroyed[1] != "aws_instance.b" {
		t.Errorf("destroyed = %v, want the two destroyed addresses", doc["destroyed"])
	}
}

func TestRunPlanRejectsAnOldTofuVersion(t *testing.T) {
	fixture := newRunFixture(t)
	fixture.exec.version = "1.8.0"
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))

	code, stdout, stderr := runCLI(t, "run", "plan", "--repo", ".")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want 2 (stderr: %s)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "tofu 1.8.0 is older than the required 1.13.0") {
		t.Errorf("stderr = %q, want the version guard message", stderr)
	}
	if len(fixture.exec.calls) != 1 {
		t.Errorf("calls = %v, want only the version call", fixture.exec.calls)
	}
}

func TestRunPlanPassesAllowedPassthroughAndRejectsForbiddenFlags(t *testing.T) {
	fixture := newRunFixture(t)
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))

	code, _, stderr := runCLI(t, "run", "plan", "--repo", ".", "--", "-target=aws_s3_bucket.site", "-refresh=false")
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stderr, "WARNING: -target narrows the plan") {
		t.Errorf("stderr = %q, want the -target warning", stderr)
	}
	planCalls := fixture.exec.runCalls("plan")
	if len(planCalls) != 1 || !slices.Contains(planCalls[0].args, "-target=aws_s3_bucket.site") {
		t.Errorf("plan calls = %v, want the -target passthrough", planCalls)
	}

	fixture.exec.calls = nil
	code, _, stderr = runCLI(t, "run", "plan", "--repo", ".", "--", "-auto-approve")
	if code != exitcode.Usage {
		t.Fatalf("forbidden flag exit = %d, want 2 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stderr, "-auto-approve") {
		t.Errorf("stderr = %q, want it to name -auto-approve", stderr)
	}
	if len(fixture.exec.calls) != 0 {
		t.Errorf("tofu calls = %v, want none for a forbidden flag", fixture.exec.calls)
	}
}

func TestRunPlanForwardsExtraVarsToTheChildEnvironment(t *testing.T) {
	fixture := newRunFixture(t)
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))

	code, _, stderr := runCLI(t, "run", "plan", "--repo", ".", "--extra-var", "image_tag=v1.2.3")

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	planCalls := fixture.exec.runCalls("plan")
	if len(planCalls) != 1 || envValue(planCalls[0].env, "TF_VAR_image_tag") != "v1.2.3" {
		t.Errorf("plan env = %v, want TF_VAR_image_tag=v1.2.3", planCalls)
	}

	fixture.exec.calls = nil
	code, _, stderr = runCLI(t, "run", "plan", "--repo", ".", "--extra-var", "bad-key=value")
	if code != exitcode.Usage {
		t.Fatalf("invalid extra var exit = %d, want 2 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stderr, "bad-key") {
		t.Errorf("stderr = %q, want it to name the invalid key", stderr)
	}
	if len(fixture.exec.calls) != 0 {
		t.Errorf("tofu calls = %v, want none for an invalid extra var", fixture.exec.calls)
	}
}

func TestRunApplyRequiresThePlanFlag(t *testing.T) {
	fixture := newRunFixture(t)
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want 2 (stderr: %s)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "requires --plan") {
		t.Errorf("stderr = %q, want the missing-plan message", stderr)
	}
	if len(fixture.exec.calls) != 0 {
		t.Errorf("tofu calls = %v, want zero", fixture.exec.calls)
	}
}

func TestRunApplyRefusesAPlanWithNoRecordedHash(t *testing.T) {
	fixture := newRunFixture(t)
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))
	planPath := filepath.Join(fixture.root, ".tofuops", "plans", "tfplan.dev.1700000000")
	mustWrite(t, planPath, `{"planned":true}`)

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planPath)

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want 2 (stderr: %s)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	want := `plan ` + planPath + ` does not match any recorded plan for env dev; re-run "tofuops run plan"`
	if !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if len(fixture.exec.calls) != 0 {
		t.Errorf("tofu calls = %v, want zero before the plan is verified", fixture.exec.calls)
	}
	assertNoBackup(t, fixture.backupRoot)
}

func TestRunApplyRefusesADestroyPlanWithoutExpectDestroy(t *testing.T) {
	fixture := newRunFixture(t)
	fixture.exec.showJSON = runDestroyShowJSON
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))

	code, doc, stderr := fixture.planIn(t)
	if code != 3 || doc == nil {
		t.Fatalf("plan exit = %d, want 3 (stderr: %s)", code, stderr)
	}
	planFile, _ := doc["plan_file"].(string)

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile)

	if code != 3 {
		t.Fatalf("apply exit = %d, want 3 (stderr: %s)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	for _, want := range []string{"aws_instance.a", "aws_instance.b"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to list %q", stderr, want)
		}
	}
	if got := fixture.exec.runCalls("apply"); len(got) != 0 {
		t.Errorf("apply calls = %v, want none", got)
	}
	assertNoBackup(t, fixture.backupRoot)
}

func TestRunApplyRequiresApprovalForADestroyPlan(t *testing.T) {
	fixture := newRunFixture(t)
	fixture.exec.showJSON = runDestroyShowJSON
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))
	code, doc, stderr := fixture.planIn(t)
	if code != 3 || doc == nil {
		t.Fatalf("plan exit = %d, want 3 (stderr: %s)", code, stderr)
	}
	planFile, _ := doc["plan_file"].(string)

	code, _, stderr = runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile, "--expect-destroy")
	if code != exitcode.Usage {
		t.Fatalf("unapproved apply exit = %d, want 2 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stderr, "TOFUOPS_ALLOW_DESTROY") {
		t.Errorf("stderr = %q, want the approval contract message", stderr)
	}
	if got := fixture.exec.runCalls("apply"); len(got) != 0 {
		t.Errorf("apply calls = %v, want none before approval", got)
	}
	assertNoBackup(t, fixture.backupRoot)

	t.Setenv("TOFUOPS_ALLOW_DESTROY", "1")
	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile, "--expect-destroy", "--confirm", "dev", "--json")
	if code != 0 {
		t.Fatalf("approved apply exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	approvedDoc := readJSONDocument(t, stdout)
	if approvedDoc["applied"] != true {
		t.Errorf("document = %v, want applied true", approvedDoc)
	}
	if got := fixture.exec.runCalls("apply"); len(got) != 1 {
		t.Errorf("apply calls = %v, want one after approval", got)
	}
	if _, err := os.Stat(filepath.Join(fixture.root, planFile)); !os.IsNotExist(err) {
		t.Errorf("plan file still exists after a successful apply: %v", err)
	}
}

func TestRunApplyAppliesARecordedPlanWithABackupFirst(t *testing.T) {
	fixture := newRunFixture(t)
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))
	code, planDoc, stderr := fixture.planIn(t)
	if code != 0 || planDoc == nil {
		t.Fatalf("plan exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	planFile, _ := planDoc["plan_file"].(string)
	planPath := filepath.Join(fixture.root, planFile)
	wantHash := sha256File(t, planPath)

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile, "--json")

	if code != 0 {
		t.Fatalf("apply exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	before, after := assertRunApplyDocument(t, stdout, wantHash)
	assertBackupPrecedesApply(t, fixture, before)
	assertApplyAuditRecord(t, fixture, wantHash, before, after)
	assertApplyInvocation(t, fixture, planPath)
	if _, err := os.Stat(planPath); !os.IsNotExist(err) {
		t.Errorf("plan file still exists after a successful apply: %v", err)
	}
}

// assertRunApplyDocument checks the apply JSON document and returns the recorded
// state versions before and after the apply.
func assertRunApplyDocument(t *testing.T, stdout, wantHash string) (string, string) {
	t.Helper()
	doc := readJSONDocument(t, stdout)
	if doc["schema_version"] != float64(1) || doc["env"] != "dev" || doc["applied"] != true {
		t.Errorf("document = %v, want schema_version 1, env dev and applied true", doc)
	}
	if doc["plan_sha256"] != wantHash {
		t.Errorf("plan_sha256 = %v, want %s", doc["plan_sha256"], wantHash)
	}
	backupPath, _ := doc["backup_path"].(string)
	if backupPath == "" {
		t.Fatal("backup_path is empty")
	}
	if _, err := os.Stat(backupPath); err != nil {
		t.Errorf("backup path %s: %v", backupPath, err)
	}
	before, _ := doc["state_version_before"].(string)
	after, _ := doc["state_version_after"].(string)
	if before == "" || after == "" || before == after {
		t.Errorf("state versions = %q -> %q, want two different recorded versions", before, after)
	}
	return before, after
}

// assertBackupPrecedesApply proves the backup existed when tofu apply ran and
// that its manifest timestamp does not follow the apply audit record.
func assertBackupPrecedesApply(t *testing.T, fixture *runFixture, before string) {
	t.Helper()
	if !fixture.exec.backupSeen {
		t.Error("the backup did not exist when tofu apply was invoked")
	}
	latest, err := state.LatestBackup("dev", "linia")
	if err != nil {
		t.Fatalf("LatestBackup: %v", err)
	}
	if latest.VersionID != before {
		t.Errorf("backup version = %q, want state_version_before %q", latest.VersionID, before)
	}
	records := readAuditRecords(t, fixture.auditPath)
	last := records[len(records)-1]
	appliedAt, err := time.Parse(time.RFC3339, last.TS)
	if err != nil {
		t.Fatalf("audit ts %q: %v", last.TS, err)
	}
	if latest.DownloadedAt.Truncate(time.Second).After(appliedAt) {
		t.Errorf("backup timestamp %v is after the apply audit record %v", latest.DownloadedAt, appliedAt)
	}
}

// assertApplyAuditRecord checks the audit record of a successful apply.
func assertApplyAuditRecord(t *testing.T, fixture *runFixture, wantHash, before, after string) {
	t.Helper()
	records := readAuditRecords(t, fixture.auditPath)
	last := records[len(records)-1]
	if last.Command != "run apply" || last.Env != "dev" || last.Result != "ok" || last.ExitCode != 0 {
		t.Errorf("apply audit record = %+v, want a successful run apply record", last)
	}
	if last.PlanSHA256 != wantHash || last.StateVersionBefore != before || last.StateVersionAfter != after {
		t.Errorf("apply audit record = %+v, want plan hash and before/after versions", last)
	}
}

// assertApplyInvocation checks the single tofu apply invocation: a saved plan
// with no -auto-approve, no -var-file and no -var.
func assertApplyInvocation(t *testing.T, fixture *runFixture, planPath string) {
	t.Helper()
	applyCalls := fixture.exec.runCalls("apply")
	if len(applyCalls) != 1 {
		t.Fatalf("apply calls = %v, want one", applyCalls)
	}
	wantArgs := []string{"apply", "-input=false", planPath}
	if !slices.Equal(applyCalls[0].args, wantArgs) {
		t.Errorf("apply args = %v, want %v", applyCalls[0].args, wantArgs)
	}
	for _, arg := range applyCalls[0].args {
		if strings.HasPrefix(arg, "-auto-approve") || strings.HasPrefix(arg, "-var-file") || strings.HasPrefix(arg, "-var=") {
			t.Errorf("apply argv carries a forbidden flag: %v", applyCalls[0].args)
		}
	}
}

func TestRunApplyTextOutputReportsTheTofuTailAndTheBackup(t *testing.T) {
	fixture := newRunFixture(t)
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))
	code, _, stderr := runCLI(t, "run", "plan", "--repo", ".")
	if code != 0 {
		t.Fatalf("plan exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	planFiles, err := filepath.Glob(filepath.Join(fixture.root, ".tofuops", "plans", "tfplan.dev.*"))
	if err != nil || len(planFiles) != 1 {
		t.Fatalf("plan files = %v (%v), want one", planFiles, err)
	}
	planFile, err := filepath.Rel(fixture.root, planFiles[0])
	if err != nil {
		t.Fatalf("relative plan path: %v", err)
	}

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile)

	if code != 0 {
		t.Fatalf("apply exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("stdout = %q, want the raw apply output and two summary lines", stdout)
	}
	if lines[0] != "Apply complete! Resources: 1 added, 0 changed, 0 destroyed." {
		t.Errorf("first line = %q, want the raw tofu apply output", lines[0])
	}
	wantSecond := "apply complete: Apply complete! Resources: 1 added, 0 changed, 0 destroyed."
	if lines[1] != wantSecond {
		t.Errorf("second line = %q, want %q", lines[1], wantSecond)
	}
	if !strings.HasPrefix(lines[2], "backup "+filepath.Join(fixture.backupRoot, "dev")) {
		t.Errorf("third line = %q, want the backup path", lines[2])
	}
}

func TestRunApplyKeepsThePlanWhenTheBackupFails(t *testing.T) {
	fixture := newRunFixture(t)
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))
	code, planDoc, stderr := fixture.planIn(t)
	if code != 0 || planDoc == nil {
		t.Fatalf("plan exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	planFile, _ := planDoc["plan_file"].(string)
	fixture.bucket.SetError("GetObject", awsapi.ErrAccessDenied)

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile)

	if code != exitcode.AWS {
		t.Fatalf("exit = %d, want 4 (stderr: %s)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if got := fixture.exec.runCalls("apply"); len(got) != 0 {
		t.Errorf("apply calls = %v, want none after a failed backup", got)
	}
	if _, err := os.Stat(filepath.Join(fixture.root, planFile)); err != nil {
		t.Errorf("plan file was removed after a failed backup: %v", err)
	}
	records := readAuditRecords(t, fixture.auditPath)
	last := records[len(records)-1]
	if last.Command != "run apply" || last.Result != "error" || last.ExitCode != exitcode.AWS {
		t.Errorf("audit record = %+v, want a failed run apply record with exit 4", last)
	}
}

func TestRunApplyKeepsThePlanWhenTofuApplyFails(t *testing.T) {
	fixture := newRunFixture(t)
	fixture.exec.applyError = "Error: apply broke"
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))
	code, planDoc, stderr := fixture.planIn(t)
	if code != 0 || planDoc == nil {
		t.Fatalf("plan exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	planFile, _ := planDoc["plan_file"].(string)

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile)

	if code != exitcode.AWS {
		t.Fatalf("exit = %d, want 4 (stderr: %s)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "apply broke") {
		t.Errorf("stderr = %q, want the tofu failure", stderr)
	}
	if _, err := os.Stat(filepath.Join(fixture.root, planFile)); err != nil {
		t.Errorf("plan file was removed after a failed apply: %v", err)
	}
	records := readAuditRecords(t, fixture.auditPath)
	last := records[len(records)-1]
	if last.Command != "run apply" || last.Result != "error" || last.ExitCode != exitcode.AWS {
		t.Errorf("audit record = %+v, want a failed run apply record with exit 4", last)
	}
}

func TestRunApplyRefusesAPlanFileThatIsMissingOrNotARegularFile(t *testing.T) {
	fixture := newRunFixture(t)
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))
	dirPlan := filepath.Join(fixture.root, "plan-dir")
	if err := os.MkdirAll(dirPlan, 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", dirPlan, err)
	}

	cases := []struct {
		name string
		plan string
		want string
	}{
		{"missing plan file", filepath.Join(fixture.root, "missing.tfplan"), "is not readable"},
		{"plan path is a directory", dirPlan, "is not a regular file"},
	}
	for _, tc := range cases {
		code, _, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", tc.plan)
		if code != exitcode.Usage {
			t.Errorf("%s: exit = %d, want 2 (stderr: %s)", tc.name, code, stderr)
		}
		if !strings.Contains(stderr, tc.want) {
			t.Errorf("%s: stderr = %q, want it to contain %q", tc.name, stderr, tc.want)
		}
	}
	if len(fixture.exec.calls) != 0 {
		t.Errorf("tofu calls = %v, want zero", fixture.exec.calls)
	}
}

func TestRunApplyRefusesPositionalArguments(t *testing.T) {
	fixture := newRunFixture(t)
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))

	code, _, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", "plan.tfplan", "--", "-var-file=prod.tfvars")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want 2 (stderr: %s)", code, stderr)
	}
	if len(fixture.exec.calls) != 0 {
		t.Errorf("tofu calls = %v, want none", fixture.exec.calls)
	}
}

func TestRunGroupListsItsSubcommands(t *testing.T) {
	code, stdout, stderr := runCLI(t, "run", "--help")

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	for _, want := range []string{"tofuops run <command>", "plan", "apply"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout does not contain %q:\n%s", want, stdout)
		}
	}
}

func TestRunApplyFlagNames(t *testing.T) {
	want := []string{"config", "confirm", "env", "expect-destroy", "extra-var", "json", "plan", "repo"}
	if got := FlagNames("run apply"); !slices.Equal(got, want) {
		t.Errorf("FlagNames(run apply) = %v, want %v", got, want)
	}
}

func envContains(env []string, name string) bool {
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if ok && key == name {
			return true
		}
	}
	return false
}

func envValue(env []string, name string) string {
	value := ""
	for _, entry := range env {
		key, val, ok := strings.Cut(entry, "=")
		if ok && key == name {
			value = val
		}
	}
	return value
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test reads the plan file it wrote.
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func assertNoBackup(t *testing.T, backupRoot string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(backupRoot, "dev"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read backup directory: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("backup directory holds %v, want no backup", entries)
	}
}
