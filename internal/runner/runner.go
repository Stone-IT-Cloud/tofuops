// Package runner owns every child process of a tofu run: the Exec interface
// with its os/exec implementation and test fake, the argv of version,
// workspace select, plan, show and apply, the child environment built from the
// secret loader, the saved plan path and the summary parsed from
// "tofu show -json". No command passes -auto-approve or -var-file to apply: a
// run applies only a saved plan whose hash the audit log knows.
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/guard"
)

// Constants of the runner contract.
const (
	// spawnFailed is the exit code reported when the child could not start.
	spawnFailed = -1
	// planDir is the directory, relative to the repository root, that holds
	// the saved plans.
	planDir = ".tofuops"
	// plansSubdir is the directory inside planDir holding the saved plans.
	plansSubdir = "plans"
	// planFilePrefix names one saved plan: tfplan.<env>.<unix>.
	planFilePrefix = "tfplan"
	// maxTailBytes bounds the stderr tail carried in an error message.
	maxTailBytes = 512
	// installHint points at the OpenTofu installation instructions.
	installHint = "https://opentofu.org/docs/intro/install/"
	// envTFWorkspace makes the workspace explicit in the child environment.
	envTFWorkspace = "TF_WORKSPACE"
	// envTFAutomation marks a non-interactive automation run.
	envTFAutomation = "TF_IN_AUTOMATION"
	// envTFInput disables interactive variable prompts.
	envTFInput = "TF_INPUT"
	// tfVarPrefix is the environment prefix of a Terraform variable.
	tfVarPrefix = "TF_VAR_"
)

// Exec is the process boundary of the runner. Run receives the working
// directory, the complete child environment, the binary and its arguments and
// returns stdout, stderr, the process exit code (0 on success, the child's code
// on failure, -1 when the process could not start) and the spawn error.
type Exec interface {
	Run(ctx context.Context, dir string, env []string, name string, args ...string) (stdout, stderr []byte, exitCode int, err error)
}

// OSExec is the real os/exec implementation of Exec.
type OSExec struct{}

// Run executes name with args, capturing stdout and stderr. A nil env inherits
// the current process environment. A process that started and exited non-zero
// reports its exit code and a nil error; a process that could not start reports
// code -1 and the spawn error.
func (OSExec) Run(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, []byte, int, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // the tofu binary and its arguments are built by the runner.
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return stdout.Bytes(), stderr.Bytes(), exitErr.ExitCode(), nil
		}
		return stdout.Bytes(), stderr.Bytes(), spawnFailed, err
	}
	return stdout.Bytes(), stderr.Bytes(), 0, nil
}

// Runner runs the tofu commands of one environment. Dir is the OpenTofu
// working directory of the repository and Env is the complete child
// environment built by ChildEnv. MinVersion is the repo.min_tofu_version the
// Version check compares against. Stdout and Stderr receive the raw child
// streams as each command runs; a nil writer discards its stream.
type Runner struct {
	TofuPath   string
	Exec       Exec
	Dir        string
	Env        []string
	MinVersion string
	Stdout     io.Writer
	Stderr     io.Writer
}

// PlanResult is the outcome of one tofu plan invocation: the summary parsed
// from the saved plan and the raw stdout and stderr of the plan process.
type PlanResult struct {
	Summary Summary
	Stdout  []byte
	Stderr  []byte
}

// ApplyResult is the outcome of one tofu apply invocation: the last non-empty
// stdout line and the raw stdout and stderr of the apply process.
type ApplyResult struct {
	Tail   string
	Stdout []byte
	Stderr []byte
}

// run invokes the configured tofu binary with the runner's directory and
// environment.
func (r *Runner) run(ctx context.Context, args ...string) ([]byte, []byte, int, error) {
	return r.runWithEnv(ctx, r.Env, args...)
}

// runWithEnv invokes the configured tofu binary with an explicit child
// environment and tees its raw streams to the configured writers.
func (r *Runner) runWithEnv(ctx context.Context, env []string, args ...string) ([]byte, []byte, int, error) {
	return r.execute(ctx, env, r.Stdout, r.Stderr, args...)
}

// runQuiet invokes the configured tofu binary without streaming its output.
func (r *Runner) runQuiet(ctx context.Context, args ...string) ([]byte, []byte, int, error) {
	return r.execute(ctx, r.Env, nil, nil, args...)
}

// execute runs one child process and writes its raw stdout and stderr to the
// given writers while still returning the complete captured bytes.
func (r *Runner) execute(ctx context.Context, env []string, stdoutWriter, stderrWriter io.Writer,
	args ...string) ([]byte, []byte, int, error) {
	stdout, stderr, code, err := r.Exec.Run(ctx, r.Dir, env, r.TofuPath, args...)
	writeRawOutput(stdoutWriter, stdout)
	writeRawOutput(stderrWriter, stderr)
	return stdout, stderr, code, err
}

// writeRawOutput writes data to w, discarding it when w is nil or data is empty.
func writeRawOutput(w io.Writer, data []byte) {
	if w == nil || len(data) == 0 {
		return
	}
	_, _ = w.Write(data)
}

// envWithout returns env with every entry of name removed, preserving the rest.
func envWithout(env []string, name string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if key == name {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// Version parses "tofu version -json" and refuses a binary older than
// MinVersion. A missing binary or a failed command is a usage error (exit 2)
// telling the operator how to install OpenTofu.
func (r *Runner) Version(ctx context.Context) (string, error) {
	stdout, stderr, code, err := r.run(ctx, "version", "-json")
	if code == spawnFailed {
		return "", exitcode.Usagef("cannot run %s: %v; install OpenTofu %s or newer (%s)",
			r.TofuPath, err, r.MinVersion, installHint)
	}
	if code != 0 || err != nil {
		return "", exitcode.Usagef("tofu version failed: %s", failureDetail(stderr, err))
	}
	var document struct {
		TerraformVersion string `json:"terraform_version"`
	}
	if decodeErr := json.Unmarshal(stdout, &document); decodeErr != nil || document.TerraformVersion == "" {
		return "", exitcode.Usagef("tofu version -json returned an unexpected document")
	}
	if compareSemver(document.TerraformVersion, r.MinVersion) < 0 {
		return "", exitcode.Usagef("tofu %s is older than the required %s", document.TerraformVersion, r.MinVersion)
	}
	return document.TerraformVersion, nil
}

// WorkspaceSelect selects the workspace of env with TF_WORKSPACE removed from
// the child environment, because OpenTofu rejects workspace select when
// TF_WORKSPACE is set. A missing workspace is a usage error (exit 2) surfacing
// what tofu printed; the runner never creates a workspace.
func (r *Runner) WorkspaceSelect(ctx context.Context, env string) error {
	_, stderr, code, err := r.runWithEnv(ctx, envWithout(r.Env, envTFWorkspace), "workspace", "select", env)
	if code == 0 && err == nil {
		return nil
	}
	return exitcode.Usagef("tofu workspace select %s failed: %s; create the workspace with 'tofu workspace new %s' before running tofuops",
		env, failureDetail(stderr, err), env)
}

// Plan runs tofu plan with the guarded invocation and returns the summary of
// that plan parsed by ShowJSON.
func (r *Runner) Plan(ctx context.Context, spec guard.RunSpec, outPath string) (Summary, error) {
	result, err := r.PlanResult(ctx, spec, outPath)
	return result.Summary, err
}

// PlanResult runs tofu plan with the guarded invocation, writing the saved
// plan to outPath, and returns the raw plan stdout/stderr plus the summary of
// that plan parsed by ShowJSON. The plan directory is created with mode 0700
// and outPath is resolved to an absolute path because tofu runs in Dir, not in
// the caller's directory.
func (r *Runner) PlanResult(ctx context.Context, spec guard.RunSpec, outPath string) (PlanResult, error) {
	absOut, err := absolutePath(outPath)
	if err != nil {
		return PlanResult{}, err
	}
	if mkdirErr := os.MkdirAll(filepath.Dir(absOut), 0o700); mkdirErr != nil {
		return PlanResult{}, exitcode.AWSf("create the plan directory %s: %v", filepath.Dir(absOut), mkdirErr)
	}
	args := make([]string, 0, 5+len(spec.Passthrough))
	args = append(args,
		"plan",
		"-input=false",
		"-lock=false",
		"-var-file="+spec.TfvarsPath,
		"-out="+absOut,
	)
	args = append(args, spec.Passthrough...)
	stdout, stderr, code, err := r.run(ctx, args...)
	result := PlanResult{Stdout: stdout, Stderr: stderr}
	if code != 0 || err != nil {
		return result, exitcode.AWSf("tofu plan failed: %s", invocationFailure(stdout, stderr, err))
	}
	summary, showErr := r.showJSONWith(ctx, absOut, r.runQuiet)
	result.Summary = summary
	return result, showErr
}

// PlanDrift runs a read-only tofu plan in detailed-exitcode mode without a
// saved plan file and parses the per-resource changes of its human output. Exit
// code 0 means no changes, 2 means changes and any other code is a tofu error
// (exit 4). The invocation never passes -out and never calls apply.
func (r *Runner) PlanDrift(ctx context.Context, spec guard.RunSpec) (Summary, error) {
	args := make([]string, 0, 5+len(spec.Passthrough))
	args = append(args,
		"plan",
		"-detailed-exitcode",
		"-lock=false",
		"-input=false",
		"-var-file="+spec.TfvarsPath,
	)
	args = append(args, spec.Passthrough...)
	stdout, stderr, code, err := r.run(ctx, args...)
	if err != nil || code == spawnFailed {
		return Summary{}, exitcode.AWSf("tofu plan failed: %s", failureDetail(stderr, err))
	}
	if code != 0 && code != 2 {
		return Summary{}, exitcode.AWSf("tofu plan failed: %s", failureDetail(stderr, err))
	}
	summary := ParsePlanText(stdout)
	if code == 2 {
		summary.Drift = true
	}
	return summary, nil
}

// ShowJSON parses the saved plan outPath with "tofu show -json".
func (r *Runner) ShowJSON(ctx context.Context, outPath string) (Summary, error) {
	return r.showJSONWith(ctx, outPath, r.run)
}

// showJSONWith parses the saved plan outPath using invoke to run tofu, so plan
// can suppress the show output while direct callers keep the configured writers.
func (r *Runner) showJSONWith(ctx context.Context, outPath string, invoke func(context.Context, ...string) ([]byte, []byte, int, error)) (Summary, error) {
	absPath, err := absolutePath(outPath)
	if err != nil {
		return Summary{}, err
	}
	stdout, stderr, code, err := invoke(ctx, "show", "-json", absPath)
	if code != 0 || err != nil {
		return Summary{}, exitcode.AWSf("tofu show -json %s failed: %s", outPath, failureDetail(stderr, err))
	}
	summary, parseErr := ParseSummary(stdout)
	if parseErr != nil {
		return Summary{}, exitcode.AWSf("parse the plan %s: %v", outPath, parseErr)
	}
	return summary, nil
}

// Apply applies the saved plan planPath with "tofu apply -input=false" and
// returns the last non-empty line tofu printed.
func (r *Runner) Apply(ctx context.Context, spec guard.RunSpec, planPath string) (string, error) {
	result, err := r.ApplyResult(ctx, spec, planPath)
	return result.Tail, err
}

// ApplyResult applies the saved plan planPath with "tofu apply -input=false".
// It passes neither -var-file nor -auto-approve and returns the last non-empty
// line tofu printed plus the raw stdout and stderr of the apply process.
func (r *Runner) ApplyResult(ctx context.Context, spec guard.RunSpec, planPath string) (ApplyResult, error) {
	absPlan, err := absolutePath(planPath)
	if err != nil {
		return ApplyResult{}, err
	}
	stdout, stderr, code, err := r.run(ctx, "apply", "-input=false", absPlan)
	result := ApplyResult{Stdout: stdout, Stderr: stderr}
	if code != 0 || err != nil {
		return result, exitcode.AWSf("tofu apply for env %s failed: %s", spec.Env, invocationFailure(stdout, stderr, err))
	}
	result.Tail = lastLine(stdout)
	return result, nil
}

// PlanPath returns the saved plan path of env:
// <repoRoot>/.tofuops/plans/tfplan.<env>.<unix>.
func PlanPath(repoRoot, env string, at time.Time) string {
	name := planFilePrefix + "." + env + "." + strconv.FormatInt(at.Unix(), 10)
	return filepath.Join(repoRoot, planDir, plansSubdir, name)
}

// ChildEnv builds the child environment of a tofu invocation: base, which the
// secret loader already stripped of inherited TF_VAR_* and filled with the
// payload TF_VAR_* values, plus TF_WORKSPACE, TF_IN_AUTOMATION=1, TF_INPUT=0
// and one TF_VAR_<KEY>=<value> per --extra-var. An inherited value of any of
// those names is replaced.
func ChildEnv(base []string, env string, extra map[string]string) []string {
	fixed := []string{
		envTFWorkspace + "=" + env,
		envTFAutomation + "=1",
		envTFInput + "=0",
	}
	overridden := map[string]bool{envTFWorkspace: true, envTFAutomation: true, envTFInput: true}
	for key := range extra {
		overridden[tfVarPrefix+key] = true
	}
	out := make([]string, 0, len(base)+len(fixed)+len(extra))
	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")
		if overridden[name] {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, fixed...)
	extraKeys := make([]string, 0, len(extra))
	for key := range extra {
		extraKeys = append(extraKeys, key)
	}
	slices.Sort(extraKeys)
	for _, key := range extraKeys {
		out = append(out, tfVarPrefix+key+"="+extra[key])
	}
	return out
}

// absolutePath resolves path against the current working directory, because
// every tofu invocation runs in the OpenTofu directory of the repository.
func absolutePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", exitcode.AWSf("resolve path %s: %v", path, err)
	}
	return abs, nil
}

// invocationFailure returns the parsed error diagnostic summaries of a failed
// invocation, or the trimmed stderr tail when the output carried no diagnostic
// block.
func invocationFailure(stdout, stderr []byte, err error) string {
	if summaries := diagnosticSummaries(combinedOutput(stdout, stderr)); summaries != "" {
		return summaries
	}
	return failureDetail(stderr, err)
}

// failureDetail returns the stderr tail, or the error text when nothing was
// written to stderr.
func failureDetail(stderr []byte, err error) string {
	if detail := tail(stderr); detail != "" {
		return detail
	}
	if err != nil {
		return err.Error()
	}
	return "no output"
}

// tail returns the trimmed end of a child output, bounded to maxTailBytes.
func tail(output []byte) string {
	text := strings.TrimSpace(string(output))
	if len(text) > maxTailBytes {
		text = strings.TrimSpace(text[len(text)-maxTailBytes:])
	}
	return text
}

// lastLine returns the last non-empty line of output, trimmed.
func lastLine(output []byte) string {
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		if line := strings.TrimSpace(lines[index]); line != "" {
			return line
		}
	}
	return ""
}

// compareSemver compares two dot-separated numeric versions, ignoring a
// pre-release suffix on either side. It returns -1 when a is older than b, 0
// when they are equal and 1 when a is newer.
func compareSemver(a, b string) int {
	partsA := numericParts(a)
	partsB := numericParts(b)
	for index := 0; index < len(partsA) || index < len(partsB); index++ {
		left := semverPart(partsA, index)
		right := semverPart(partsB, index)
		switch {
		case left < right:
			return -1
		case left > right:
			return 1
		}
	}
	return 0
}

// numericParts returns the leading numeric segments of a version string.
func numericParts(version string) []int {
	if index := strings.IndexAny(version, "-+"); index >= 0 {
		version = version[:index]
	}
	segments := strings.Split(version, ".")
	parts := make([]int, 0, len(segments))
	for _, segment := range segments {
		value, err := strconv.Atoi(segment)
		if err != nil {
			break
		}
		parts = append(parts, value)
	}
	return parts
}

// semverPart returns the part at index, or zero when the version has fewer
// segments than index.
func semverPart(parts []int, index int) int {
	if index < len(parts) {
		return parts[index]
	}
	return 0
}
