package precommit

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

const testConfigDoc = `schema_version: 1
project: linia
account_id: "454334563305"
region: us-east-1
state:
  prefix: tofuops
envs: [dev]
github:
  org: Stone-IT-Cloud
  repo: linia
repo:
  pre_commit:
    tflint_config: configs/.tflint.hcl
`

func testConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg, err := config.LoadBytes([]byte(testConfigDoc), "tofuops.yaml")
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	return cfg
}

func TestInstallWritesMissingTemplateAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	result, err := Install(root, InstallOptions{})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if result.Path != preCommitFile || result.Action != actionWritten {
		t.Errorf("result = %+v, want written %s", result, preCommitFile)
	}
	target := filepath.Join(root, preCommitFile)
	content, err := os.ReadFile(target) //nolint:gosec // test reads the file it installed.
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	rendered, _ := Render(RenderOptions{})
	if string(content) != string(rendered) {
		t.Error("installed file differs from Render output")
	}

	old := time.Now().Add(-2 * time.Hour)
	if chtimesErr := os.Chtimes(target, old, old); chtimesErr != nil {
		t.Fatalf("chtimes: %v", chtimesErr)
	}
	again, err := Install(root, InstallOptions{})
	if err != nil {
		t.Fatalf("second Install: %v", err)
	}
	if again.Action != actionUnchanged {
		t.Errorf("second action = %q, want %q", again.Action, actionUnchanged)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !info.ModTime().Equal(old) {
		t.Errorf("second install rewrote the file (mtime %v, want %v)", info.ModTime(), old)
	}
}

func TestInstallRefusesDriftWithoutForce(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, preCommitFile)
	handwritten := "repos: []\n"
	if err := os.WriteFile(target, []byte(handwritten), 0o600); err != nil {
		t.Fatalf("write handwritten: %v", err)
	}

	_, err := Install(root, InstallOptions{})
	var coded *exitcode.Error
	if !errors.As(err, &coded) || coded.Code != exitcode.Usage {
		t.Fatalf("Install error = %v, want exit code 2", err)
	}
	if !strings.Contains(err.Error(), target) || !strings.Contains(err.Error(), "repos: []") {
		t.Errorf("error does not name the path and diff: %v", err)
	}
	content, _ := os.ReadFile(target) //nolint:gosec // test reads its own file.
	if string(content) != handwritten {
		t.Error("refused install modified the existing file")
	}
}

func TestInstallForceBacksUpAndUpdates(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, preCommitFile)
	handwritten := "repos: []\n"
	if err := os.WriteFile(target, []byte(handwritten), 0o600); err != nil {
		t.Fatalf("write handwritten: %v", err)
	}

	result, err := Install(root, InstallOptions{Force: true})
	if err != nil {
		t.Fatalf("Install --force: %v", err)
	}
	if result.Action != actionUpdated {
		t.Errorf("action = %q, want %q", result.Action, actionUpdated)
	}
	backup, err := os.ReadFile(target + ".bak") //nolint:gosec // test reads the backup it wrote.
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(backup) != handwritten {
		t.Errorf("backup = %q, want the previous content", backup)
	}
	rendered, _ := Render(RenderOptions{})
	current, _ := os.ReadFile(target) //nolint:gosec // test reads its own file.
	if string(current) != string(rendered) {
		t.Error("updated file differs from the rendered template")
	}
}

func TestInstallGitHookSkipsMissingBinary(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	result, err := InstallGitHook(t.TempDir())
	if err != nil {
		t.Fatalf("InstallGitHook: %v", err)
	}
	if result != hookSkipped {
		t.Errorf("result = %q, want %q", result, hookSkipped)
	}
}

func TestInstallGitHookRunsPreCommitInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake pre-commit hook needs a Unix shell")
	}
	bin := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "hook.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" > '" + logPath + "'\nprintf '%s\\n' \"$PWD\" >> '" + logPath + "'\n"
	path := filepath.Join(bin, "pre-commit")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil { //nolint:gosec // fake executable must be runnable.
		t.Fatalf("write fake pre-commit: %v", err)
	}
	t.Setenv("PATH", bin)
	repo := t.TempDir()

	result, err := InstallGitHook(repo)
	if err != nil {
		t.Fatalf("InstallGitHook: %v", err)
	}
	if result != hookInstalled {
		t.Errorf("result = %q, want %q", result, hookInstalled)
	}
	logged, err := os.ReadFile(logPath) //nolint:gosec // test reads its own log.
	if err != nil {
		t.Fatalf("read hook log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(logged)), "\n")
	if len(lines) != 2 || lines[0] != "install --hook-type pre-commit --hook-type commit-msg" {
		t.Errorf("pre-commit argv = %v, want the two hook types", lines)
	}
	if len(lines) == 2 && !strings.HasSuffix(lines[1], filepath.Base(repo)) {
		t.Errorf("pre-commit cwd = %q, want %q", lines[1], repo)
	}
}

func TestInstallGitHookFailsWhenPreCommitFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake pre-commit hook needs a Unix shell")
	}
	bin := t.TempDir()
	path := filepath.Join(bin, "pre-commit")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho boom >&2\nexit 3\n"), 0o755); err != nil { //nolint:gosec // fake executable must be runnable.
		t.Fatalf("write fake pre-commit: %v", err)
	}
	t.Setenv("PATH", bin)

	if _, err := InstallGitHook(t.TempDir()); err == nil {
		t.Fatal("InstallGitHook = nil error, want the failing exit status")
	}
}

func TestCheckResultReportsMissingFile(t *testing.T) {
	root := t.TempDir()
	exists, matches, err := CheckResult(root, nil)
	if err != nil {
		t.Fatalf("CheckResult missing: %v", err)
	}
	if exists || matches {
		t.Errorf("missing = (%t, %t), want false, false", exists, matches)
	}
}

func TestCheckResultReportsMatchCustomConfigAndDrift(t *testing.T) {
	root := t.TempDir()
	cfg := testConfig(t)
	if _, err := Install(root, InstallOptions{TFLintConfig: cfg.Repo.PreCommit.TFLintConfig}); err != nil {
		t.Fatalf("Install custom: %v", err)
	}
	exists, matches, err := CheckResult(root, cfg)
	if err != nil {
		t.Fatalf("CheckResult: %v", err)
	}
	if !exists || !matches {
		t.Errorf("installed = (%t, %t), want true, true", exists, matches)
	}

	target := filepath.Join(root, preCommitFile)
	content, _ := os.ReadFile(target) //nolint:gosec // test reads its own file.
	drifted := strings.Replace(string(content), "      - id: check-json\n", "", 1)
	if drifted == string(content) {
		t.Fatal("fixture did not contain the check-json hook")
	}
	if writeErr := os.WriteFile(target, []byte(drifted), 0o600); writeErr != nil { //nolint:gosec // test writes its own file.
		t.Fatalf("write drifted: %v", writeErr)
	}
	exists, matches, err = CheckResult(root, cfg)
	if err != nil {
		t.Fatalf("CheckResult drifted: %v", err)
	}
	if !exists || matches {
		t.Errorf("drifted = (%t, %t), want true, false", exists, matches)
	}
	status, err := CheckStatus(root, cfg)
	if err != nil {
		t.Fatalf("CheckStatus drifted: %v", err)
	}
	if !strings.Contains(status.Detail, "check-json") {
		t.Errorf("drift detail = %q, want the missing hook named", status.Detail)
	}
}
