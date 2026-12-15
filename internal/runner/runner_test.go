package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/guard"
)

// recordedCall is one child process invocation as the fake Exec saw it.
type recordedCall struct {
	dir  string
	env  []string
	name string
	args []string
}

// fakeExec records every call and answers it through handler.
type fakeExec struct {
	calls   []recordedCall
	handler func(call recordedCall) (stdout, stderr []byte, code int, err error)
}

func (f *fakeExec) Run(_ context.Context, dir string, env []string, name string, args ...string) ([]byte, []byte, int, error) {
	call := recordedCall{dir: dir, env: env, name: name, args: args}
	f.calls = append(f.calls, call)
	if f.handler == nil {
		return nil, nil, 0, nil
	}
	return f.handler(call)
}

// planFixture is the "tofu show -json" document the fake answers with.
const planFixture = `{
  "format_version": "1.2",
  "terraform_version": "1.9.0",
  "resource_changes": [
    {"address": "aws_s3_bucket.site", "change": {"actions": ["create"]}},
    {"address": "aws_instance.api", "change": {"actions": ["delete"]}}
  ]
}`

// defaultTofu answers the commands of a successful run: version, workspace
// select, plan (writing the -out file), show -json and apply.
func defaultTofu(call recordedCall) ([]byte, []byte, int, error) {
	switch call.args[0] {
	case "version":
		return []byte(`{"terraform_version":"1.14.2","platform":"darwin_arm64"}`), nil, 0, nil
	case "workspace":
		if envHas(call.env, "TF_WORKSPACE") {
			return nil, []byte("The selected workspace is overridden using the TF_WORKSPACE environment variable"), 1, nil
		}
		return nil, nil, 0, nil
	case "plan":
		writeOutFile(call.args)
		return []byte("Plan: 1 to add, 1 to destroy."), nil, 0, nil
	case "show":
		return []byte(planFixture), nil, 0, nil
	case "apply":
		return []byte("Apply complete! Resources: 1 added, 0 changed, 0 destroyed.\n"), nil, 0, nil
	default:
		return nil, nil, 0, nil
	}
}

func writeOutFile(args []string) {
	for _, arg := range args {
		if path, ok := strings.CutPrefix(arg, "-out="); ok {
			_ = os.MkdirAll(filepath.Dir(path), 0o700)
			_ = os.WriteFile(path, []byte(`{"planned":true}`), 0o600)
		}
	}
}

func wantExit(t *testing.T, err error, code int) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want exit %d", code)
	}
	var coded *exitcode.Error
	if !errors.As(err, &coded) {
		t.Fatalf("error %v is not an exitcode.Error, want exit %d", err, code)
	}
	if coded.Code != code {
		t.Fatalf("exit code = %d, want %d (%v)", coded.Code, code, err)
	}
}

func wantContains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("text %q does not contain %q", text, part)
		}
	}
}

func testRunnerEnv() []string {
	return []string{"PATH=/usr/bin", "TF_WORKSPACE=dev", "TF_IN_AUTOMATION=1", "TF_INPUT=0"}
}

func envHas(env []string, name string) bool {
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if ok && key == name {
			return true
		}
	}
	return false
}

// assertCallsEnv checks that every recorded call received want as its env.
func assertCallsEnv(t *testing.T, calls []recordedCall, want []string) {
	t.Helper()
	for _, call := range calls {
		if !slices.Equal(call.env, want) {
			t.Errorf("%v env = %v, want %v", call.args, call.env, want)
		}
	}
}

func newTestRunner(fake *fakeExec) *Runner {
	return &Runner{
		TofuPath:   "tofu",
		Exec:       fake,
		Dir:        "/repo/tf",
		Env:        testRunnerEnv(),
		MinVersion: "1.13.0",
	}
}

func TestVersionRunsVersionJSONAndAcceptsANewEnoughTofu(t *testing.T) {
	fake := &fakeExec{handler: defaultTofu}
	found, err := newTestRunner(fake).Version(context.Background())
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if found != "1.14.2" {
		t.Errorf("version = %q, want 1.14.2", found)
	}
	if len(fake.calls) != 1 || fake.calls[0].name != "tofu" || fake.calls[0].dir != "/repo/tf" {
		t.Fatalf("calls = %+v, want one tofu call in /repo/tf", fake.calls)
	}
	if !slices.Equal(fake.calls[0].args, []string{"version", "-json"}) {
		t.Errorf("args = %v, want [version -json]", fake.calls[0].args)
	}
	if !slices.Equal(fake.calls[0].env, testRunnerEnv()) {
		t.Errorf("env = %v, want the runner environment", fake.calls[0].env)
	}
}

func TestVersionRejectsAnOlderTofu(t *testing.T) {
	fake := &fakeExec{handler: func(recordedCall) ([]byte, []byte, int, error) {
		return []byte(`{"terraform_version":"1.8.0"}`), nil, 0, nil
	}}

	_, err := newTestRunner(fake).Version(context.Background())

	wantExit(t, err, exitcode.Usage)
	if got := err.Error(); got != "tofu 1.8.0 is older than the required 1.13.0" {
		t.Errorf("message = %q, want the exact version message", got)
	}
}

func TestVersionReportsAMissingBinaryWithAnInstallHint(t *testing.T) {
	fake := &fakeExec{handler: func(recordedCall) ([]byte, []byte, int, error) {
		return nil, nil, -1, errors.New("exec: \"tofu\": executable file not found in $PATH")
	}}

	_, err := newTestRunner(fake).Version(context.Background())

	wantExit(t, err, exitcode.Usage)
	wantContains(t, err.Error(), "tofu", "1.13.0", "https://opentofu.org/docs/intro/install/")
}

func TestVersionSurfacesAFailedVersionCommand(t *testing.T) {
	fake := &fakeExec{handler: func(recordedCall) ([]byte, []byte, int, error) {
		return nil, []byte("Error: broken installation"), 1, nil
	}}

	_, err := newTestRunner(fake).Version(context.Background())

	wantExit(t, err, exitcode.Usage)
	wantContains(t, err.Error(), "broken installation")
}

func TestWorkspaceSelectRunsSelectAndNeverCreatesTheWorkspace(t *testing.T) {
	fake := &fakeExec{handler: defaultTofu}

	if err := newTestRunner(fake).WorkspaceSelect(context.Background(), "dev"); err != nil {
		t.Fatalf("WorkspaceSelect: %v", err)
	}

	if len(fake.calls) != 1 {
		t.Fatalf("calls = %+v, want one workspace call", fake.calls)
	}
	if !slices.Equal(fake.calls[0].args, []string{"workspace", "select", "dev"}) {
		t.Errorf("args = %v, want [workspace select dev]", fake.calls[0].args)
	}
	wantEnv := []string{"PATH=/usr/bin", "TF_IN_AUTOMATION=1", "TF_INPUT=0"}
	if !slices.Equal(fake.calls[0].env, wantEnv) {
		t.Errorf("workspace env = %v, want %v without TF_WORKSPACE", fake.calls[0].env, wantEnv)
	}
	for _, call := range fake.calls {
		if slices.Contains(call.args, "new") {
			t.Errorf("workspace new was called: %v", call.args)
		}
	}
}

func TestWorkspaceSelectSurfacesAMissingWorkspace(t *testing.T) {
	fake := &fakeExec{handler: func(recordedCall) ([]byte, []byte, int, error) {
		return nil, []byte("Workspace \"dev\" doesn't exist."), 1, nil
	}}

	err := newTestRunner(fake).WorkspaceSelect(context.Background(), "dev")

	wantExit(t, err, exitcode.Usage)
	wantContains(t, err.Error(), `Workspace "dev" doesn't exist.`)
}

func TestPlanUsesTheGuardedArgvAndReturnsTheShowSummary(t *testing.T) {
	fake := &fakeExec{handler: defaultTofu}
	outPath := filepath.Join(t.TempDir(), ".tofuops", "plans", "tfplan.dev.1700000000")
	spec := guard.RunSpec{
		Env:         "dev",
		TfvarsPath:  "/repo/tf/envs/dev.tfvars",
		Workspace:   "dev",
		Passthrough: []string{"-target=aws_instance.api", "-refresh=false"},
	}

	summary, err := newTestRunner(fake).Plan(context.Background(), spec, outPath)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if summary.Add != 1 || summary.Destroy != 1 || summary.Change != 0 || summary.Replace != 0 {
		t.Errorf("summary = %+v, want one add and one destroy", summary)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("calls = %+v, want the plan and show calls", fake.calls)
	}
	wantPlan := []string{
		"plan",
		"-input=false",
		"-lock=false",
		"-var-file=/repo/tf/envs/dev.tfvars",
		"-out=" + outPath,
		"-target=aws_instance.api",
		"-refresh=false",
	}
	if !slices.Equal(fake.calls[0].args, wantPlan) {
		t.Errorf("plan args = %v, want %v", fake.calls[0].args, wantPlan)
	}
	if !slices.Equal(fake.calls[1].args, []string{"show", "-json", outPath}) {
		t.Errorf("show args = %v, want [show -json %s]", fake.calls[1].args, outPath)
	}
	assertCallsEnv(t, fake.calls, testRunnerEnv())
	info, statErr := os.Stat(filepath.Dir(outPath))
	if statErr != nil {
		t.Fatalf("plan directory: %v", statErr)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Errorf("plan directory mode = %o, want 700", info.Mode().Perm())
	}
}

func TestPlanFailsWithExitFourWhenTofuPlanFails(t *testing.T) {
	fake := &fakeExec{handler: func(call recordedCall) ([]byte, []byte, int, error) {
		if call.args[0] == "plan" {
			return nil, []byte("Error: Invalid reference"), 1, nil
		}
		return defaultTofu(call)
	}}
	spec := guard.RunSpec{Env: "dev", TfvarsPath: "/repo/tf/envs/dev.tfvars"}

	_, err := newTestRunner(fake).Plan(context.Background(), spec, filepath.Join(t.TempDir(), "tfplan.dev.1"))

	wantExit(t, err, exitcode.AWS)
	wantContains(t, err.Error(), "Invalid reference")
}

func TestShowJSONReportsAFailedShowAsAnAWSError(t *testing.T) {
	fake := &fakeExec{handler: func(recordedCall) ([]byte, []byte, int, error) {
		return nil, []byte("Error: plan file not found"), 1, nil
	}}

	_, err := newTestRunner(fake).ShowJSON(context.Background(), "/repo/.tofuops/plans/tfplan.dev.1")

	wantExit(t, err, exitcode.AWS)
	wantContains(t, err.Error(), "plan file not found")
}

func TestApplyRunsTheSavedPlanWithoutAutoApproveOrVarFile(t *testing.T) {
	fake := &fakeExec{handler: defaultTofu}
	planPath := filepath.Join(t.TempDir(), "tfplan.dev.1700000000")
	spec := guard.RunSpec{Env: "dev", TfvarsPath: "/repo/tf/envs/dev.tfvars"}

	tail, err := newTestRunner(fake).Apply(context.Background(), spec, planPath)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %+v, want one apply call", fake.calls)
	}
	want := []string{"apply", "-input=false", planPath}
	if !slices.Equal(fake.calls[0].args, want) {
		t.Errorf("apply args = %v, want %v", fake.calls[0].args, want)
	}
	if !slices.Equal(fake.calls[0].env, testRunnerEnv()) {
		t.Errorf("apply env = %v, want the runner environment", fake.calls[0].env)
	}
	for _, arg := range fake.calls[0].args {
		if strings.HasPrefix(arg, "-var-file") || strings.HasPrefix(arg, "-auto-approve") {
			t.Errorf("apply argv carries a forbidden flag: %v", fake.calls[0].args)
		}
	}
	if tail != "Apply complete! Resources: 1 added, 0 changed, 0 destroyed." {
		t.Errorf("stdout tail = %q, want the last output line", tail)
	}
}

func TestApplyFailsWithExitFourWhenTofuApplyFails(t *testing.T) {
	fake := &fakeExec{handler: func(recordedCall) ([]byte, []byte, int, error) {
		return nil, []byte("Error: apply failed"), 1, nil
	}}
	spec := guard.RunSpec{Env: "dev"}

	_, err := newTestRunner(fake).Apply(context.Background(), spec, "/repo/tfplan.dev.1")

	wantExit(t, err, exitcode.AWS)
	wantContains(t, err.Error(), "apply failed")
}

func TestChildEnvAddsFixedVariablesAndExtraVars(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"TF_WORKSPACE=prod",
		"TF_IN_AUTOMATION=0",
		"TF_INPUT=1",
		"TF_VAR_FROM_PAYLOAD=payload-value",
		"TF_VAR_image_tag=inherited",
	}

	env := ChildEnv(base, "dev", map[string]string{"image_tag": "v1.2.3", "zeta": "z"})

	want := []string{
		"PATH=/usr/bin",
		"TF_VAR_FROM_PAYLOAD=payload-value",
		"TF_WORKSPACE=dev",
		"TF_IN_AUTOMATION=1",
		"TF_INPUT=0",
		"TF_VAR_image_tag=v1.2.3",
		"TF_VAR_zeta=z",
	}
	if !slices.Equal(env, want) {
		t.Errorf("ChildEnv() = %v, want %v", env, want)
	}
}

func TestPlanPathNamesTheEnvironmentAndUnixTime(t *testing.T) {
	at := time.Unix(1765000000, 0)

	got := PlanPath("/repo", "dev", at)

	want := filepath.Join("/repo", ".tofuops", "plans", "tfplan.dev.1765000000")
	if got != want {
		t.Errorf("PlanPath() = %q, want %q", got, want)
	}
}

func TestOSExecCapturesOutputStreamsAndExitCode(t *testing.T) {
	exec := OSExec{}
	t.Setenv("TOFUOPS_TEST_HELPER", "success")

	stdout, stderr, code, err := exec.Run(context.Background(), ".", nil, os.Args[0], "-test.run=TestOSExecHelperProcess")
	if err != nil || code != 0 {
		t.Fatalf("Run: code %d, err %v (stderr %s)", code, err, stderr)
	}
	if strings.TrimSpace(string(stdout)) != "helper stdout" {
		t.Errorf("stdout = %q, want the helper output", stdout)
	}
	if !strings.Contains(string(stderr), "helper stderr") {
		t.Errorf("stderr = %q, want the helper error output", stderr)
	}

	t.Setenv("TOFUOPS_TEST_HELPER", "failure")
	_, _, code, err = exec.Run(context.Background(), ".", nil, os.Args[0], "-test.run=TestOSExecHelperProcess")
	if err != nil {
		t.Fatalf("Run on a failing process: unexpected error %v", err)
	}
	if code != 3 {
		t.Errorf("exit code = %d, want 3", code)
	}

	_, _, code, err = exec.Run(context.Background(), ".", nil, "tofuops-no-such-binary")
	if code != -1 || err == nil {
		t.Errorf("missing binary: code %d, err %v; want code -1 and an error", code, err)
	}
}

// TestOSExecHelperProcess is the child process of TestOSExecCapturesOutputStreamsAndExitCode.
func TestOSExecHelperProcess(t *testing.T) {
	mode := os.Getenv("TOFUOPS_TEST_HELPER")
	if mode == "" {
		return
	}
	_, _ = os.Stdout.WriteString("helper stdout\n")
	_, _ = os.Stderr.WriteString("helper stderr\n")
	if mode == "failure" {
		os.Exit(3)
	}
	os.Exit(0)
}

func TestPlanDriftUsesDetailedExitcodeWithoutAPlanFile(t *testing.T) {
	fake := &fakeExec{handler: func(call recordedCall) ([]byte, []byte, int, error) {
		return []byte(planTextFixture), nil, 2, nil
	}}
	spec := guard.RunSpec{
		Env:         "dev",
		TfvarsPath:  "/repo/tf/envs/dev.tfvars",
		Workspace:   "dev",
		Passthrough: []string{"-target=aws_instance.api", "-refresh=false"},
	}

	summary, err := newTestRunner(fake).PlanDrift(context.Background(), spec)
	if err != nil {
		t.Fatalf("PlanDrift: %v", err)
	}
	if !summary.Drift || summary.Add != 1 || summary.Change != 1 || summary.Destroy != 1 || summary.Replace != 2 {
		t.Errorf("summary = %+v, want a drifted plan with every change kind", summary)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %+v, want one plan call", fake.calls)
	}
	want := []string{
		"plan",
		"-detailed-exitcode",
		"-lock=false",
		"-input=false",
		"-var-file=/repo/tf/envs/dev.tfvars",
		"-target=aws_instance.api",
		"-refresh=false",
	}
	if !slices.Equal(fake.calls[0].args, want) {
		t.Errorf("plan args = %v, want %v", fake.calls[0].args, want)
	}
	if !slices.Equal(fake.calls[0].env, testRunnerEnv()) {
		t.Errorf("plan drift env = %v, want the runner environment", fake.calls[0].env)
	}
	for _, arg := range fake.calls[0].args {
		if strings.HasPrefix(arg, "-out") {
			t.Errorf("plan argv carries a plan file flag: %v", fake.calls[0].args)
		}
	}
}

func TestPlanDriftReportsNoChangesOnExitZero(t *testing.T) {
	fake := &fakeExec{handler: func(recordedCall) ([]byte, []byte, int, error) {
		return []byte("No changes. Your infrastructure matches the configuration.\n"), nil, 0, nil
	}}
	spec := guard.RunSpec{Env: "dev", TfvarsPath: "/repo/tf/envs/dev.tfvars"}

	summary, err := newTestRunner(fake).PlanDrift(context.Background(), spec)
	if err != nil {
		t.Fatalf("PlanDrift: %v", err)
	}
	if summary.Drift || summary.Add != 0 || summary.Change != 0 || summary.Destroy != 0 || summary.Replace != 0 {
		t.Errorf("summary = %+v, want no drift", summary)
	}
}

func TestPlanDriftReportsExitOneAsAnAWSError(t *testing.T) {
	fake := &fakeExec{handler: func(recordedCall) ([]byte, []byte, int, error) {
		return nil, []byte("Error: Invalid reference"), 1, nil
	}}
	spec := guard.RunSpec{Env: "dev", TfvarsPath: "/repo/tf/envs/dev.tfvars"}

	_, err := newTestRunner(fake).PlanDrift(context.Background(), spec)

	wantExit(t, err, exitcode.AWS)
	wantContains(t, err.Error(), "Invalid reference")
}
