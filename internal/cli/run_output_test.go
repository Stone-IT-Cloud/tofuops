package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

const (
	outputPlanDiff = `OpenTofu will perform the following actions:

  # aws_s3_bucket.site will be updated in-place
  ~ resource "aws_s3_bucket" "site" {
        id = "linia-site"
    }

Plan: 0 to add, 1 to change, 0 to destroy.
`
	outputGrafanaError = `OpenTofu planned the following actions, but then encountered a problem:

╷
│ Error: the Grafana client is required for this resource
│
│   with grafana_data_source.cloudwatch[0],
│   on grafana.tf line 108, in resource "grafana_data_source" "cloudwatch":
│  108: resource "grafana_data_source" "cloudwatch" {
╵
╷
│ Error: the Grafana client is required for this resource
│
│   with grafana_folder.linia,
│   on grafana.tf line 144, in resource "grafana_folder" "linia":
│  144: resource "grafana_folder" "linia" {
╵
`
	outputApplyMultiLine = "aws_s3_bucket.site: Modifying... [id=linia-site]\naws_s3_bucket.site: Modifications complete\nApply complete! Resources: 0 added, 1 changed, 0 destroyed.\n"
)

func setupTextRunFixture(t *testing.T) *runFixture {
	t.Helper()
	fixture := newRunFixture(t)
	t.Chdir(fixture.root)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join("tf", "envs", "dev.tfvars"))
	return fixture
}

func TestRunPlanTextStreamsFullTofuOutputBeforeTheSummary(t *testing.T) {
	fixture := setupTextRunFixture(t)
	fixture.exec.planOutput = outputPlanDiff
	fixture.exec.planStderr = "plain warning text\n"

	code, stdout, stderr := runCLI(t, "run", "plan", "--repo", ".")

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if !strings.HasPrefix(stdout, outputPlanDiff) {
		t.Errorf("stdout = %q, want it to start with the full raw plan output", stdout)
	}
	rest := strings.TrimPrefix(stdout, outputPlanDiff)
	if !strings.HasPrefix(rest, "plan: 1 to add, 0 to change, 0 to destroy, 0 to replace\n") {
		t.Errorf("stdout after the plan output = %q, want the summary", rest)
	}
	if !strings.Contains(stderr, "plain warning text\n") {
		t.Errorf("stderr = %q, want the raw tofu stderr", stderr)
	}
}

func TestRunPlanTextFailureStreamsRawOutputAndReportsDiagnostics(t *testing.T) {
	fixture := setupTextRunFixture(t)
	fixture.exec.planExit = 1
	fixture.exec.planOutput = outputPlanDiff
	fixture.exec.planStderr = outputGrafanaError

	code, stdout, stderr := runCLI(t, "run", "plan", "--repo", ".")

	if code != exitcode.AWS {
		t.Fatalf("exit = %d, want 4 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stdout, outputPlanDiff) {
		t.Errorf("stdout = %q, want the complete raw plan output", stdout)
	}
	if !strings.Contains(stderr, outputGrafanaError) {
		t.Errorf("stderr = %q, want the complete raw error blocks", stderr)
	}
	for _, want := range []string{"tofuops:", "tofu plan failed", "the Grafana client is required for this resource"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
	records := readAuditRecords(t, fixture.auditPath)
	if len(records) != 1 || records[0].Command != "run plan" || records[0].Result != "error" || records[0].ExitCode != exitcode.AWS {
		t.Errorf("audit records = %+v, want one failed run plan record with exit 4", records)
	}
}

func TestRunPlanJSONReturnsOneAgentReadyDocument(t *testing.T) {
	fixture := setupTextRunFixture(t)
	fixture.exec.planOutput = outputPlanDiff
	fixture.exec.planStderr = "plain warning text\n"

	code, stdout, stderr := runCLI(t, "run", "plan", "--repo", ".", "--json")

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	doc := readJSONDocument(t, stdout)
	if doc["ok"] != true {
		t.Errorf("ok = %v, want true", doc["ok"])
	}
	if _, present := doc["error"]; present {
		t.Errorf("document carries error %v, want it omitted when ok true", doc["error"])
	}
	diagnostics, ok := doc["diagnostics"].([]any)
	if !ok || len(diagnostics) != 0 {
		t.Errorf("diagnostics = %v, want an empty array", doc["diagnostics"])
	}
	output := outputObject(t, doc)
	if output["stdout"] != outputPlanDiff || output["stderr"] != "plain warning text\n" {
		t.Errorf("output = %v, want the raw plan invocation streams", output)
	}
	assertJSONOnlyStdout(t, stdout)
}

func TestRunPlanJSONFailureStillEmitsOneDocumentWithDiagnostics(t *testing.T) {
	fixture := setupTextRunFixture(t)
	fixture.exec.planExit = 1
	fixture.exec.planOutput = outputPlanDiff
	fixture.exec.planStderr = outputGrafanaError

	code, stdout, stderr := runCLI(t, "run", "plan", "--repo", ".", "--json")

	if code != exitcode.AWS {
		t.Fatalf("exit = %d, want 4 (stderr: %s)", code, stderr)
	}
	assertRunFailureDocument(t, stdout, stderr, outputPlanDiff, outputGrafanaError, "tofu plan failed")
}

func TestRunPlanJSONGuardFailureKeepsTheGenericErrorDocument(t *testing.T) {
	fixture := newRunFixture(t)
	t.Setenv("TOFUOPS_ENV", "dev")
	t.Setenv("TOFU_TFVARS_FILE", filepath.Join(fixture.root, "tf", "envs", "prod.tfvars"))

	code, stdout, stderr := runCLI(t, "run", "plan", "--config", fixture.configPath, "--repo", fixture.root, "--json")

	if code != exitcode.Usage {
		t.Fatalf("exit = %d, want 2 (stderr: %s)", code, stderr)
	}
	doc := readJSONDocument(t, stdout)
	if _, present := doc["ok"]; present {
		t.Errorf("guard error document = %v, want the generic schema_version/error document", doc)
	}
	if message, _ := doc["error"].(string); !strings.Contains(message, "prod.tfvars") {
		t.Errorf("error = %q, want the guard failure", message)
	}
	if len(fixture.exec.calls) != 0 {
		t.Errorf("tofu calls = %v, want none", fixture.exec.calls)
	}
}

func TestRunApplyTextStreamsFullTofuOutputBeforeTheSummary(t *testing.T) {
	fixture := setupTextRunFixture(t)
	fixture.exec.applyOutput = outputApplyMultiLine
	planFile := createRunPlanFile(t, fixture)

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile)

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if !strings.HasPrefix(stdout, outputApplyMultiLine) {
		t.Errorf("stdout = %q, want the raw apply output first", stdout)
	}
	rest := strings.TrimPrefix(stdout, outputApplyMultiLine)
	if !strings.HasPrefix(rest, "apply complete: Apply complete! Resources: 0 added, 1 changed, 0 destroyed.\n") {
		t.Errorf("stdout after the apply output = %q, want the apply summary", rest)
	}
}

func TestRunApplyJSONReturnsDocumentWithOutputAndDiagnostics(t *testing.T) {
	fixture := setupTextRunFixture(t)
	fixture.exec.applyOutput = outputApplyMultiLine
	planFile := createRunPlanFile(t, fixture)

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile, "--json")

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	doc := readJSONDocument(t, stdout)
	if doc["ok"] != true || doc["applied"] != true {
		t.Errorf("document = %v, want ok true and applied true", doc)
	}
	if diagnostics, ok := doc["diagnostics"].([]any); !ok || len(diagnostics) != 0 {
		t.Errorf("diagnostics = %v, want an empty array", doc["diagnostics"])
	}
	output := outputObject(t, doc)
	if output["stdout"] != outputApplyMultiLine || output["stderr"] != "" {
		t.Errorf("output = %v, want the raw apply streams", output)
	}
}

func TestRunApplyJSONFailureStillEmitsOneDocumentAndKeepsThePlan(t *testing.T) {
	fixture := setupTextRunFixture(t)
	fixture.exec.applyError = outputGrafanaError
	planFile := createRunPlanFile(t, fixture)
	planPath := filepath.Join(fixture.root, planFile)

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile, "--json")

	if code != exitcode.AWS {
		t.Fatalf("exit = %d, want 4 (stderr: %s)", code, stderr)
	}
	doc := assertRunFailureDocument(t, stdout, stderr, "", outputGrafanaError, "tofu apply")
	if doc["applied"] != false {
		t.Errorf("applied = %v, want false", doc["applied"])
	}
	if _, err := os.Stat(planPath); err != nil {
		t.Errorf("plan file was removed after a failed apply: %v", err)
	}
	records := readAuditRecords(t, fixture.auditPath)
	last := records[len(records)-1]
	if last.Command != "run apply" || last.Result != "error" || last.ExitCode != exitcode.AWS {
		t.Errorf("last audit record = %+v, want a failed run apply record", last)
	}
}

func TestRunApplyTextFailureStreamsRawOutputAndReportsDiagnostics(t *testing.T) {
	fixture := setupTextRunFixture(t)
	fixture.exec.applyError = outputGrafanaError
	planFile := createRunPlanFile(t, fixture)

	code, stdout, stderr := runCLI(t, "run", "apply", "--repo", ".", "--plan", planFile)

	if code != exitcode.AWS {
		t.Fatalf("exit = %d, want 4 (stderr: %s)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty when tofu apply prints nothing", stdout)
	}
	if !strings.Contains(stderr, outputGrafanaError) {
		t.Errorf("stderr = %q, want the complete raw apply error blocks", stderr)
	}
	for _, want := range []string{"tofu apply", "the Grafana client is required for this resource"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
}

func createRunPlanFile(t *testing.T, fixture *runFixture) string {
	t.Helper()
	code, planDoc, stderr := fixture.planIn(t)
	if code != 0 || planDoc == nil {
		t.Fatalf("plan exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	planFile, _ := planDoc["plan_file"].(string)
	fixture.exec.calls = nil
	return planFile
}

func assertRunFailureDocument(t *testing.T, stdout, stderr, wantStdout, wantStderr, wantFailure string) map[string]any {
	t.Helper()
	doc := readJSONDocument(t, stdout)
	if doc["ok"] != false {
		t.Errorf("ok = %v, want false", doc["ok"])
	}
	message, _ := doc["error"].(string)
	if !strings.Contains(message, "the Grafana client is required for this resource") {
		t.Errorf("error = %q, want the diagnostic summary", message)
	}
	assertGrafanaDiagnostics(t, doc["diagnostics"])
	output := outputObject(t, doc)
	if output["stdout"] != wantStdout || output["stderr"] != wantStderr {
		t.Errorf("output = %v, want the complete raw invocation streams", output)
	}
	assertJSONOnlyStdout(t, stdout)
	if !strings.Contains(stderr, wantFailure) {
		t.Errorf("stderr = %q, want it to contain %q", stderr, wantFailure)
	}
	return doc
}

func assertGrafanaDiagnostics(t *testing.T, raw any) {
	t.Helper()
	diagnostics, ok := raw.([]any)
	if !ok || len(diagnostics) != 2 {
		t.Fatalf("diagnostics = %v, want the two parsed error blocks", raw)
	}
	first, _ := diagnostics[0].(map[string]any)
	if first["severity"] != "error" || first["resource"] != "grafana_data_source.cloudwatch[0]" ||
		first["file"] != "grafana.tf" || first["line"] != float64(108) {
		t.Errorf("first diagnostic = %v, want the Grafana CloudWatch location", first)
	}
}

func assertJSONOnlyStdout(t *testing.T, stdout string) {
	t.Helper()
	if !strings.HasPrefix(stdout, "{") {
		t.Errorf("stdout = %q, want only the JSON document", stdout)
	}
}

func outputObject(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	output, ok := doc["output"].(map[string]any)
	if !ok {
		t.Fatalf("output = %v, want an object with stdout and stderr", doc["output"])
	}
	return output
}
