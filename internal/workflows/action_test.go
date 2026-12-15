package workflows

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// awsCredentialInput matches an input name that would carry an AWS credential
// or secret into the action.
var awsCredentialInput = regexp.MustCompile(`(?i)(aws|secret|access[-_]?key|session[-_]?token|token)`)

// actionSteps returns the composite steps of action.yml in order plus their
// positions keyed by step id.
func actionSteps(t *testing.T, doc map[string]any) ([]map[string]any, map[string]int) {
	t.Helper()
	runs := childMap(t, doc, "runs")
	if using, _ := runs["using"].(string); using != "composite" {
		t.Fatalf("runs.using = %v, want composite", runs["using"])
	}
	rawSteps := childList(t, runs, "steps")
	steps := make([]map[string]any, 0, len(rawSteps))
	index := make(map[string]int, len(rawSteps))
	for i, raw := range rawSteps {
		step, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("action step %d is not a mapping: %v", i, raw)
		}
		steps = append(steps, step)
		if id, ok := step["id"].(string); ok {
			index[id] = i
		}
	}
	return steps, index
}

// actionStep returns the composite step with the given id.
func actionStep(t *testing.T, steps []map[string]any, index map[string]int, id string) map[string]any {
	t.Helper()
	at, ok := index[id]
	if !ok {
		t.Fatalf("action.yml has no step with id %q", id)
	}
	return steps[at]
}

// TestActionManifestDeclaresTheSpecInputsAndOutputs pins the contract of spec
// S1: the composite action exposes exactly the documented inputs with their
// defaults and the three outputs, and accepts no AWS credential input.
func TestActionManifestDeclaresTheSpecInputsAndOutputs(t *testing.T) {
	doc := loadYAML(t, "action.yml")
	if got, _ := doc["name"].(string); got != "tofuops" {
		t.Errorf("action name = %v, want tofuops", doc["name"])
	}
	if desc, _ := doc["description"].(string); strings.TrimSpace(desc) == "" {
		t.Error("action.yml must carry a description")
	}

	inputs := childMap(t, doc, "inputs")
	assertSetEqual(t, sortedKeys(inputs), []string{
		"apply-on-destroy", "config", "drift", "env", "extra-vars", "mode", "repo", "tofu-version",
	})
	defaults := map[string]string{
		"config":           "tofuops.yaml",
		"repo":             ".",
		"tofu-version":     "1.13.0",
		"mode":             "plan",
		"apply-on-destroy": "false",
		"drift":            "false",
	}
	for name, want := range defaults {
		input := childMap(t, inputs, name)
		if got, _ := input["default"].(string); got != want {
			t.Errorf("inputs.%s.default = %v, want %q", name, input["default"], want)
		}
	}
	if required, _ := childMap(t, inputs, "env")["required"].(bool); !required {
		t.Error("inputs.env must be required")
	}
	for _, name := range sortedKeys(inputs) {
		if awsCredentialInput.MatchString(name) {
			t.Errorf("inputs.%s: the action must not accept AWS credentials or secrets", name)
		}
		if desc, _ := childMap(t, inputs, name)["description"].(string); strings.TrimSpace(desc) == "" {
			t.Errorf("inputs.%s has no description", name)
		}
	}

	if configDoc := readFile(t, "docs", "user", "configuration.md"); !strings.Contains(configDoc, "| `repo.min_tofu_version` | string | no | `1.13.0` |") {
		t.Error("inputs.tofu-version default 1.13.0 must match the repo.min_tofu_version default in docs/user/configuration.md")
	}

	outputs := childMap(t, doc, "outputs")
	assertSetEqual(t, sortedKeys(outputs), []string{"check-report", "plan-file", "plan-sha256"})
	for _, name := range sortedKeys(outputs) {
		output := childMap(t, outputs, name)
		value, _ := output["value"].(string)
		if !strings.HasPrefix(value, "${{ steps.") {
			t.Errorf("outputs.%s.value = %q, want a step output reference", name, value)
		}
	}
}

// TestActionStepsNeverAutoApproveOrHandleAWSCredentials covers spec S3 and S6:
// no step passes -auto-approve, no step or manifest references plaintext AWS
// keys or the secrets context, every step runs bash and any action used is
// pinned by commit SHA.
func TestActionStepsNeverAutoApproveOrHandleAWSCredentials(t *testing.T) {
	doc := loadYAML(t, "action.yml")
	steps, _ := actionSteps(t, doc)
	containsNone(t, readFile(t, "action.yml"), []string{
		"auto-approve", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "secrets.",
	})

	for _, step := range steps {
		name, _ := step["name"].(string)
		if uses, ok := step["uses"].(string); ok {
			_, sha, found := strings.Cut(uses, "@")
			if !found || !pinnedSHA.MatchString(sha) {
				t.Errorf("step %q uses %q, want a 40-hex commit pin", name, uses)
			}
			continue
		}
		run, _ := step["run"].(string)
		if strings.TrimSpace(run) == "" {
			t.Fatalf("step %q has neither uses nor run", name)
		}
		if shell, _ := step["shell"].(string); shell != "bash" {
			t.Errorf("step %q shell = %v, want bash", name, step["shell"])
		}
		if strings.Contains(strings.ToLower(run), "auto-approve") {
			t.Errorf("step %q must never pass -auto-approve", name)
		}
	}
}

// TestActionInstallStepsVerifyChecksums covers spec S2: the tofuops and tofu
// install steps both verify the downloaded archive against a checksum file.
func TestActionInstallStepsVerifyChecksums(t *testing.T) {
	doc := loadYAML(t, "action.yml")
	steps, index := actionSteps(t, doc)

	for _, id := range []string{"install-tofuops", "install-tofu"} {
		step := actionStep(t, steps, index, id)
		run, _ := step["run"].(string)
		containsAll(t, run, []string{"SHA256SUMS", "sha256", "releases/download", "GITHUB_PATH"})
	}
}

// TestActionStepsRunCheckThenPlanThenApply covers spec S2: check runs before
// the plan and the plan before the apply, the plan is skipped in check mode,
// the apply only runs in plan-apply mode behind the apply-on-destroy guard and
// the extra vars reach run plan.
func TestActionStepsRunCheckThenPlanThenApply(t *testing.T) {
	doc := loadYAML(t, "action.yml")
	steps, index := actionSteps(t, doc)

	checkAt, checkOK := index["check"]
	planAt, planOK := index["plan"]
	applyAt, applyOK := index["apply"]
	if !checkOK || !planOK || !applyOK {
		t.Fatalf("action.yml must have check, plan and apply steps (check=%v plan=%v apply=%v)", checkOK, planOK, applyOK)
	}
	if checkAt >= planAt || planAt >= applyAt {
		t.Fatalf("step order check=%d plan=%d apply=%d, want check before plan before apply", checkAt, planAt, applyAt)
	}

	checkRun, _ := steps[checkAt]["run"].(string)
	containsAll(t, checkRun, []string{"check --json", "--env", "--config", "--repo", "--drift", "check-report="})
	planRun, _ := steps[planAt]["run"].(string)
	containsAll(t, planRun, []string{"run plan --json", "--extra-var", ".plan_file", ".plan_sha256", "plan-file=", "plan-sha256="})
	applyRun, _ := steps[applyAt]["run"].(string)
	containsAll(t, applyRun, []string{"run apply", "--plan", "APPLY_ON_DESTROY", "--expect-destroy", "--confirm"})

	if got, _ := steps[planAt]["if"].(string); !strings.Contains(got, "inputs.mode != 'check'") {
		t.Errorf("plan step if = %q, want it skipped in check mode", got)
	}
	if got, _ := steps[applyAt]["if"].(string); !strings.Contains(got, "inputs.mode == 'plan-apply'") {
		t.Errorf("apply step if = %q, want it run only in plan-apply mode", got)
	}

	guard := `if [ "${APPLY_ON_DESTROY}" = "true" ]; then`
	at := strings.Index(applyRun, guard)
	destroyAt := strings.Index(applyRun, "--expect-destroy")
	if at < 0 || destroyAt < at {
		t.Errorf("apply step must pass --expect-destroy only under the apply-on-destroy guard:\n%s", applyRun)
	}

	for _, id := range []string{"check", "plan"} {
		env := childMap(t, steps[index[id]], "env")
		containsAll(t, strings.Join(sortedKeys(env), " "), []string{"CONFIG", "ENV_NAME", "REPO"})
	}
	planEnv := childMap(t, steps[index["plan"]], "env")
	if got, _ := planEnv["EXTRA_VARS"].(string); !strings.Contains(got, "inputs.extra-vars") {
		t.Errorf("plan step must read inputs.extra-vars, got %v", planEnv["EXTRA_VARS"])
	}
}

// TestActionStepScriptsAreValidBash keeps every inline script syntactically
// valid: actionlint does not parse composite action manifests.
func TestActionStepScriptsAreValidBash(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash syntax checks are exercised on Unix CI runners")
	}
	doc := loadYAML(t, "action.yml")
	steps, _ := actionSteps(t, doc)
	for _, step := range steps {
		name, _ := step["name"].(string)
		run, _ := step["run"].(string)
		if strings.TrimSpace(run) == "" {
			continue
		}
		path := filepath.Join(t.TempDir(), "step.sh")
		writeTemp(t, path, run+"\n")
		if out, err := exec.Command("bash", "-n", path).CombinedOutput(); err != nil { //nolint:gosec // test helper runs bash -n on a temp file.
			t.Errorf("step %q is not valid bash: %v (%s)", name, err, out)
		}
	}
}

// TestActionDriftInputWiresTheCheckDriftFlag covers spec S5 of the drift task:
// the drift input defaults to false and switches the check step to
// "tofuops check --drift".
func TestActionDriftInputWiresTheCheckDriftFlag(t *testing.T) {
	doc := loadYAML(t, "action.yml")
	inputs := childMap(t, doc, "inputs")
	drift := childMap(t, inputs, "drift")
	if got, _ := drift["default"].(string); got != "false" {
		t.Errorf("inputs.drift.default = %v, want false", drift["default"])
	}
	if desc, _ := drift["description"].(string); !strings.Contains(desc, "--drift") {
		t.Errorf("inputs.drift.description = %q, want it to document --drift", desc)
	}
	steps, index := actionSteps(t, doc)
	checkRun, _ := steps[index["check"]]["run"].(string)
	containsAll(t, checkRun, []string{"--drift", "DRIFT"})
	checkEnv := childMap(t, steps[index["check"]], "env")
	if got, _ := checkEnv["DRIFT"].(string); !strings.Contains(got, "inputs.drift") {
		t.Errorf("check step must read inputs.drift, got %v", checkEnv["DRIFT"])
	}
}
