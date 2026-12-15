package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/runner"
)

// driftPlanResult is the canned answer of one fake tofu plan call.
type driftPlanResult struct {
	stdout string
	stderr string
	exit   int
}

// driftFakeExec answers version, workspace select and plan with the canned
// results of the environment the last workspace select named. It never writes
// a plan file and records every call.
type driftFakeExec struct {
	calls      []runFakeCall
	currentEnv string
	results    map[string]driftPlanResult
}

func (f *driftFakeExec) Run(_ context.Context, dir string, env []string, name string, args ...string) ([]byte, []byte, int, error) {
	f.calls = append(f.calls, runFakeCall{name: name, args: args, env: env, dir: dir})
	if len(args) == 0 {
		return nil, nil, 0, nil
	}
	switch args[0] {
	case "version":
		return []byte(`{"terraform_version":"1.14.2"}`), nil, 0, nil
	case "workspace":
		if len(args) >= 3 {
			f.currentEnv = args[2]
		}
		return nil, nil, 0, nil
	case "plan":
		result := f.results[f.currentEnv]
		return []byte(result.stdout), []byte(result.stderr), result.exit, nil
	default:
		return nil, nil, 0, nil
	}
}

func (f *driftFakeExec) planCalls() []runFakeCall {
	var out []runFakeCall
	for _, call := range f.calls {
		if len(call.args) > 0 && call.args[0] == "plan" {
			out = append(out, call)
		}
	}
	return out
}

func withDriftExec(t *testing.T, exec runner.Exec) {
	t.Helper()
	previous := newExec
	newExec = func() runner.Exec { return exec }
	t.Cleanup(func() { newExec = previous })
}

type driftFixture struct {
	root       string
	configPath string
	bucket     *fakes.FakeBucket
	exec       *driftFakeExec
}

func newDriftFixture(t *testing.T) *driftFixture {
	t.Helper()
	root := t.TempDir()
	writeRunRepository(t, root, runConfigDoc)
	t.Setenv("TOFUOPS_ENV", "")
	t.Setenv("TOFU_TFVARS_FILE", "")
	bucket := &fakes.FakeBucket{}
	bucket.SeedBucket(runBucket, runRegion)
	bucket.SeedObject(runBucket, "tofuops/dev/terraform.tfstate", []byte(`{"version":4,"serial":1}`))
	bucket.SeedObject(runBucket, "tofuops/prod/terraform.tfstate", []byte(`{"version":4,"serial":1}`))
	withFakeBucketAPI(t, bucket)
	exec := &driftFakeExec{results: map[string]driftPlanResult{}}
	withDriftExec(t, exec)
	return &driftFixture{
		root:       root,
		configPath: filepath.Join(root, "tofuops.yaml"),
		bucket:     bucket,
		exec:       exec,
	}
}

const driftPlanText = `OpenTofu will perform the following actions:

  # aws_s3_bucket.new will be created
  + resource "aws_s3_bucket" "new" {
    }

  # aws_lambda_function.api will be updated in-place
  ~ resource "aws_lambda_function" "api" {
    }

  # aws_instance.a will be destroyed
  - resource "aws_instance" "a" {
    }

  # aws_instance.b will be destroyed
  - resource "aws_instance" "b" {
    }

Plan: 1 to add, 1 to change, 2 to destroy.
`

func readDriftDocuments(t *testing.T, stdout string) []map[string]any {
	t.Helper()
	if strings.Count(stdout, "\n") != 1 || !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("stdout = %q, want exactly one JSON document and one newline", stdout)
	}
	var docs []map[string]any
	if err := json.Unmarshal([]byte(stdout), &docs); err != nil {
		t.Fatalf("stdout is not one JSON array document: %v (%q)", err, stdout)
	}
	return docs
}

func assertDriftSafety(t *testing.T, fixture *driftFixture) {
	t.Helper()
	if calls := fixture.bucket.MutatingCalls(); len(calls) != 0 {
		t.Errorf("check --drift issued mutating AWS calls %v, want none", calls)
	}
	for _, call := range fixture.exec.calls {
		if len(call.args) == 0 {
			continue
		}
		if call.args[0] == "apply" {
			t.Errorf("check --drift called tofu apply: %v", call.args)
		}
		if call.args[0] != "plan" {
			continue
		}
		for _, arg := range call.args {
			if strings.HasPrefix(arg, "-out") || strings.HasPrefix(arg, "--out") {
				t.Errorf("check --drift wrote a plan file: %v", call.args)
			}
		}
		if !slices.Contains(call.args, "-lock=false") {
			t.Errorf("plan args = %v, want -lock=false", call.args)
		}
		if !slices.Contains(call.args, "-detailed-exitcode") {
			t.Errorf("plan args = %v, want -detailed-exitcode", call.args)
		}
	}
	if _, err := os.Stat(filepath.Join(fixture.root, ".tofuops")); !os.IsNotExist(err) {
		t.Errorf("check --drift wrote %s (stat error %v), want no plan directory", filepath.Join(fixture.root, ".tofuops"), err)
	}
}

func TestCheckDriftS1ReportsJSONDriftAndExitsThree(t *testing.T) {
	fixture := newDriftFixture(t)
	fixture.exec.results["dev"] = driftPlanResult{stdout: driftPlanText, exit: 2}
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join(fixture.root, "tf", "envs", "dev.tfvars"))

	code, stdout, stderr := runCLI(t, "check", "--drift", "--json", "--config", fixture.configPath,
		"--repo", fixture.root, "--env", "dev")

	if code != exitcode.Drift {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.Drift, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty for a silent drift exit", stderr)
	}
	docs := readDriftDocuments(t, stdout)
	if len(docs) != 1 {
		t.Fatalf("documents = %+v, want one drift block", docs)
	}
	assertDriftDocument(t, docs[0], "dev", 1, 1, 2, 0)
	assertDriftResources(t, docs[0], []runner.ResourceChange{
		{Address: "aws_s3_bucket.new", Actions: []string{"create"}},
		{Address: "aws_lambda_function.api", Actions: []string{"update"}},
		{Address: "aws_instance.a", Actions: []string{"delete"}},
		{Address: "aws_instance.b", Actions: []string{"delete"}},
	})
	planCalls := fixture.exec.planCalls()
	if len(planCalls) != 1 {
		t.Fatalf("plan calls = %v, want one", planCalls)
	}
	wantArgs := []string{
		"plan",
		"-detailed-exitcode",
		"-lock=false",
		"-input=false",
		"-var-file=" + filepath.Join(fixture.root, "tf", "envs", "dev.tfvars"),
	}
	if !slices.Equal(planCalls[0].args, wantArgs) {
		t.Errorf("plan args = %v, want %v", planCalls[0].args, wantArgs)
	}
	assertDriftSafety(t, fixture)
}

func assertDriftDocument(t *testing.T, doc map[string]any, env string, add, change, destroy, replace int) {
	t.Helper()
	if doc["schema_version"] != float64(1) || doc["env"] != env || doc["drift"] != true {
		t.Errorf("document header = %v, want schema_version 1, env %s and drift true", doc, env)
	}
	want := map[string]int{"add": add, "change": change, "destroy": destroy, "replace": replace}
	for field, value := range want {
		if doc[field] != float64(value) {
			t.Errorf("document %s = %v, want %d", field, doc[field], value)
		}
	}
}

func assertDriftResources(t *testing.T, doc map[string]any, want []runner.ResourceChange) {
	t.Helper()
	raw, ok := doc["resources"].([]any)
	if !ok {
		t.Fatalf("resources = %v, want an array", doc["resources"])
	}
	if len(raw) != len(want) {
		t.Fatalf("resources = %v, want %v", raw, want)
	}
	for index, item := range raw {
		resource, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("resource %d is not an object: %v", index, item)
		}
		if resource["address"] != want[index].Address {
			t.Errorf("resource %d address = %v, want %q", index, resource["address"], want[index].Address)
		}
		actions, ok := resource["actions"].([]any)
		if !ok || len(actions) != len(want[index].Actions) {
			t.Errorf("resource %d actions = %v, want %v", index, resource["actions"], want[index].Actions)
			continue
		}
		for actionIndex, action := range actions {
			if action != want[index].Actions[actionIndex] {
				t.Errorf("resource %d action %d = %v, want %q", index, actionIndex, action, want[index].Actions[actionIndex])
			}
		}
	}
}

func TestCheckDriftS1NoChangesExitsZero(t *testing.T) {
	fixture := newDriftFixture(t)
	fixture.exec.results["dev"] = driftPlanResult{stdout: "No changes. Your infrastructure matches the configuration.\n", exit: 0}
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join(fixture.root, "tf", "envs", "dev.tfvars"))

	code, stdout, stderr := runCLI(t, "check", "--drift", "--json", "--config", fixture.configPath,
		"--repo", fixture.root, "--env", "dev")

	if code != exitcode.OK {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	docs := readDriftDocuments(t, stdout)
	if len(docs) != 1 {
		t.Fatalf("documents = %+v, want one drift block", docs)
	}
	if docs[0]["env"] != "dev" || docs[0]["drift"] != false ||
		docs[0]["add"] != float64(0) || docs[0]["change"] != float64(0) ||
		docs[0]["destroy"] != float64(0) || docs[0]["replace"] != float64(0) {
		t.Errorf("document = %v, want env dev and no drift", docs[0])
	}
	if resources, ok := docs[0]["resources"].([]any); !ok || len(resources) != 0 {
		t.Errorf("resources = %v, want an empty array", docs[0]["resources"])
	}
	assertDriftSafety(t, fixture)
}

func TestCheckDriftS8AllEnvsProducesAnArray(t *testing.T) {
	fixture := newDriftFixture(t)
	fixture.exec.results["dev"] = driftPlanResult{stdout: "No changes. Your infrastructure matches the configuration.\n", exit: 0}
	fixture.exec.results["prod"] = driftPlanResult{stdout: driftPlanText, exit: 2}

	code, stdout, stderr := runCLI(t, "check", "--drift", "--json", "--config", fixture.configPath, "--repo", fixture.root)

	if code != exitcode.Drift {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.Drift, stderr)
	}
	docs := readDriftDocuments(t, stdout)
	if len(docs) != 2 {
		t.Fatalf("documents = %+v, want one block per env", docs)
	}
	if docs[0]["env"] != "dev" || docs[0]["drift"] != false {
		t.Errorf("document[0] = %v, want dev without drift", docs[0])
	}
	if docs[1]["env"] != "prod" || docs[1]["drift"] != true || docs[1]["destroy"] != float64(2) {
		t.Errorf("document[1] = %v, want prod with drift", docs[1])
	}
	planCalls := fixture.exec.planCalls()
	if len(planCalls) != 2 {
		t.Fatalf("plan calls = %d, want one per env", len(planCalls))
	}
	if !slices.Contains(planCalls[0].args, "-var-file="+filepath.Join(fixture.root, "tf", "envs", "dev.tfvars")) ||
		!slices.Contains(planCalls[1].args, "-var-file="+filepath.Join(fixture.root, "tf", "envs", "prod.tfvars")) {
		t.Errorf("plan args = %v / %v, want the per-env tfvars file", planCalls[0].args, planCalls[1].args)
	}
	assertDriftSafety(t, fixture)
}

func TestCheckDriftS4TofuErrorExitsFour(t *testing.T) {
	fixture := newDriftFixture(t)
	fixture.exec.results["dev"] = driftPlanResult{stderr: "Error: Invalid reference", exit: 1}
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join(fixture.root, "tf", "envs", "dev.tfvars"))

	code, stdout, stderr := runCLI(t, "check", "--drift", "--config", fixture.configPath,
		"--repo", fixture.root, "--env", "dev")

	if code != exitcode.AWS {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.AWS, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "Invalid reference") {
		t.Errorf("stderr = %q, want the tofu failure", stderr)
	}
	assertDriftSafety(t, fixture)
}

func TestCheckDriftS8GuardFailureExitsTwoBeforeTofu(t *testing.T) {
	fixture := newDriftFixture(t)

	code, stdout, stderr := runCLI(t, "check", "--drift", "--config", fixture.configPath,
		"--repo", fixture.root, "--env", "dev")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want %d (stderr: %s)", code, exitcode.Usage, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "TOFU_TFVARS_FILE") {
		t.Errorf("stderr = %q, want the guard tfvars error", stderr)
	}
	if len(fixture.exec.calls) != 0 {
		t.Errorf("tofu calls = %v, want none before the guard passes", fixture.exec.calls)
	}
}

func TestCheckDriftFlagsAreMutuallyExclusive(t *testing.T) {
	fixture := newDriftFixture(t)

	for _, other := range []string{"--list", "--markdown"} {
		code, stdout, stderr := runCLI(t, "check", "--drift", other, "--config", fixture.configPath, "--repo", fixture.root)
		if code != exitcode.Usage {
			t.Errorf("--drift %s: exit = %d, want %d (stderr: %s)", other, code, exitcode.Usage, stderr)
		}
		if stdout != "" {
			t.Errorf("--drift %s: stdout = %q, want empty", other, stdout)
		}
		if !strings.Contains(stderr, other) {
			t.Errorf("--drift %s: stderr = %q, want it to name %s", other, stderr, other)
		}
	}
	if len(fixture.exec.calls) != 0 {
		t.Errorf("mutually exclusive flags ran tofu: %v", fixture.exec.calls)
	}
}
