package runner

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/guard"
)

const (
	streamPlanOutput = `OpenTofu will perform the following actions:

  # aws_s3_bucket.site will be updated in-place
  ~ resource "aws_s3_bucket" "site" {
        id = "linia-site"
    }

Plan: 0 to add, 1 to change, 0 to destroy.
`
	streamGrafanaError = `OpenTofu planned the following actions, but then encountered a problem:

╷
│ Error: the Grafana client is required for this resource
│
│   with grafana_data_source.cloudwatch[0],
│   on grafana.tf line 108, in resource "grafana_data_source" "cloudwatch":
│  108: resource "grafana_data_source" "cloudwatch" {
╵
`
	streamApplyOutput = "aws_s3_bucket.site: Modifying...\naws_s3_bucket.site: Modifications complete\nApply complete! Resources: 0 added, 1 changed, 0 destroyed.\n"
)

func runnerWithWriters(fake *fakeExec) (*Runner, *bytes.Buffer, *bytes.Buffer) {
	runner := newTestRunner(fake)
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	runner.Stdout = stdout
	runner.Stderr = stderr
	return runner, stdout, stderr
}

func TestPlanResultStreamsRawPlanOutputAndCapturesIt(t *testing.T) {
	fake := &fakeExec{handler: func(call recordedCall) ([]byte, []byte, int, error) {
		if call.args[0] == "plan" {
			return []byte(streamPlanOutput), []byte("Warning prose\n"), 0, nil
		}
		return defaultTofu(call)
	}}
	runner, stdout, stderr := runnerWithWriters(fake)
	spec := guard.RunSpec{Env: "dev", TfvarsPath: "/repo/tf/envs/dev.tfvars"}
	outPath := filepath.Join(t.TempDir(), ".tofuops", "plans", "tfplan.dev.1")

	result, err := runner.PlanResult(context.Background(), spec, outPath)
	if err != nil {
		t.Fatalf("PlanResult: %v", err)
	}
	if stdout.String() != streamPlanOutput {
		t.Errorf("streamed stdout = %q, want the full raw plan output", stdout.String())
	}
	if stderr.String() != "Warning prose\n" {
		t.Errorf("streamed stderr = %q, want the raw stderr", stderr.String())
	}
	if string(result.Stdout) != streamPlanOutput || string(result.Stderr) != "Warning prose\n" {
		t.Errorf("captured output = stdout %q stderr %q, want the raw streams", result.Stdout, result.Stderr)
	}
	if result.Summary.Add != 1 || result.Summary.Destroy != 1 {
		t.Errorf("summary = %+v, want the show summary", result.Summary)
	}
}

func TestPlanResultStreamsAndReportsDiagnosticsWhenTofuPlanFails(t *testing.T) {
	longOutput := streamPlanOutput + strings.Repeat("diff line\n", 80)
	fake := &fakeExec{handler: func(call recordedCall) ([]byte, []byte, int, error) {
		if call.args[0] == "plan" {
			return []byte(longOutput), []byte(streamGrafanaError), 1, nil
		}
		return defaultTofu(call)
	}}
	runner, stdout, stderr := runnerWithWriters(fake)
	spec := guard.RunSpec{Env: "dev", TfvarsPath: "/repo/tf/envs/dev.tfvars"}

	result, err := runner.PlanResult(context.Background(), spec, filepath.Join(t.TempDir(), "tfplan.dev.1"))

	wantExit(t, err, exitcode.AWS)
	wantContains(t, err.Error(), "the Grafana client is required for this resource")
	if stdout.String() != longOutput {
		t.Errorf("streamed stdout = %q, want the complete untruncated output", stdout.String())
	}
	if stderr.String() != streamGrafanaError {
		t.Errorf("streamed stderr = %q, want the complete raw error block", stderr.String())
	}
	if string(result.Stdout) != longOutput || string(result.Stderr) != streamGrafanaError {
		t.Errorf("captured output = %q / %q, want the complete raw streams", result.Stdout, result.Stderr)
	}
	if len(result.Stdout) <= maxTailBytes {
		t.Errorf("captured stdout length = %d, want more than the old tail bound", len(result.Stdout))
	}
}

func TestApplyResultStreamsRawApplyOutputAndCapturesIt(t *testing.T) {
	fake := &fakeExec{handler: func(call recordedCall) ([]byte, []byte, int, error) {
		if call.args[0] == "apply" {
			return []byte(streamApplyOutput), []byte("apply warning\n"), 0, nil
		}
		return defaultTofu(call)
	}}
	runner, stdout, stderr := runnerWithWriters(fake)
	spec := guard.RunSpec{Env: "dev"}

	result, err := runner.ApplyResult(context.Background(), spec, "/repo/tfplan.dev.1")
	if err != nil {
		t.Fatalf("ApplyResult: %v", err)
	}
	if stdout.String() != streamApplyOutput || stderr.String() != "apply warning\n" {
		t.Errorf("streamed output = stdout %q stderr %q, want the raw apply streams", stdout.String(), stderr.String())
	}
	if string(result.Stdout) != streamApplyOutput || string(result.Stderr) != "apply warning\n" {
		t.Errorf("captured output = stdout %q stderr %q, want the raw apply streams", result.Stdout, result.Stderr)
	}
	if result.Tail != "Apply complete! Resources: 0 added, 1 changed, 0 destroyed." {
		t.Errorf("tail = %q, want the final apply line", result.Tail)
	}
}

func TestApplyResultStreamsAndReportsDiagnosticsWhenTofuApplyFails(t *testing.T) {
	fake := &fakeExec{handler: func(recordedCall) ([]byte, []byte, int, error) {
		return []byte("apply output before failure\n"), []byte(streamGrafanaError), 1, nil
	}}
	runner, stdout, stderr := runnerWithWriters(fake)
	spec := guard.RunSpec{Env: "dev"}

	result, err := runner.ApplyResult(context.Background(), spec, "/repo/tfplan.dev.1")

	wantExit(t, err, exitcode.AWS)
	wantContains(t, err.Error(), "the Grafana client is required for this resource")
	if stdout.String() != "apply output before failure\n" || stderr.String() != streamGrafanaError {
		t.Errorf("streamed output = stdout %q stderr %q, want the raw streams", stdout.String(), stderr.String())
	}
	if string(result.Stdout) != "apply output before failure\n" || string(result.Stderr) != streamGrafanaError {
		t.Errorf("captured output = %q / %q, want the raw streams", result.Stdout, result.Stderr)
	}
}

func TestShowJSONStillWorksWhenPlanResultSuppressesItsOutput(t *testing.T) {
	fake := &fakeExec{handler: defaultTofu}
	runner, stdout, _ := runnerWithWriters(fake)
	spec := guard.RunSpec{Env: "dev", TfvarsPath: "/repo/tf/envs/dev.tfvars"}

	if _, err := runner.PlanResult(context.Background(), spec, filepath.Join(t.TempDir(), "tfplan.dev.1")); err != nil {
		t.Fatalf("PlanResult: %v", err)
	}
	if strings.Contains(stdout.String(), "resource_changes") {
		t.Errorf("streamed stdout = %q, want no show -json output", stdout.String())
	}
	if slices.Contains(fake.calls[1].args, "show") == false {
		t.Errorf("second call = %v, want show -json", fake.calls[1].args)
	}
}
