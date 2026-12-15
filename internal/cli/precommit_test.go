package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

func withoutPreCommitOnPath(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}

func fakePreCommit(t *testing.T, exitCode int) (logPath string) {
	t.Helper()
	bin := t.TempDir()
	logPath = filepath.Join(t.TempDir(), "pre-commit.log")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" > '" + logPath + "'\n" +
		"printf '%s\\n' \"$PWD\" >> '" + logPath + "'\n" +
		"exit " + strconv.Itoa(exitCode) + "\n"
	path := filepath.Join(bin, "pre-commit")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil { //nolint:gosec // fake executable must be runnable.
		t.Fatalf("write fake pre-commit: %v", err)
	}
	t.Setenv("PATH", bin)
	return logPath
}

func TestPreCommitInstallWritesTheTemplate(t *testing.T) {
	root := t.TempDir()
	withoutPreCommitOnPath(t)

	code, stdout, stderr := runCLI(t, "precommit", "install", "--repo", root, "--no-install-hook", "--json")

	if code != exitcode.OK {
		t.Fatalf("exit %d, want 0 (stderr: %s)", code, stderr)
	}
	doc := decodeDocument(t, stdout)
	if doc["schema_version"] != float64(1) || doc["path"] != ".pre-commit-config.yaml" ||
		doc["action"] != "written" || doc["hook_install"] != "not_requested" || doc["check"] != false {
		t.Errorf("document = %v", doc)
	}
	content, err := os.ReadFile(filepath.Join(root, ".pre-commit-config.yaml")) //nolint:gosec // test reads the file it installed.
	if err != nil {
		t.Fatalf("read installed file: %v", err)
	}
	assertPreCommitTemplateContent(t, content)
}

func assertPreCommitTemplateContent(t *testing.T, content []byte) {
	t.Helper()
	text := string(content)
	for _, want := range []string{
		"default_install_hook_types: [pre-commit, commit-msg]",
		"https://github.com/pre-commit/pre-commit-hooks",
		"rev: v5.0.0",
		"https://github.com/antonbabenko/pre-commit-terraform",
		"rev: v1.108.1",
		"https://github.com/mxab/pre-commit-trivy.git",
		"rev: v0.18.0",
		"--args=--config=__GIT_WORKING_DIR__/.tflint.hcl",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("installed template does not contain %q", want)
		}
	}
	if got := strings.Count(text, "--hook-config=--tf-path=tofu"); got != 3 {
		t.Errorf("terraform hooks carry --tf-path=tofu %d times, want 3", got)
	}
	var parsed struct {
		Repos []map[string]any `yaml:"repos"`
	}
	if err := yaml.Unmarshal(content, &parsed); err != nil || len(parsed.Repos) != 3 {
		t.Errorf("installed file is not valid YAML with 3 repos: err=%v repos=%d", err, len(parsed.Repos))
	}
}

func TestPreCommitInstallSecondRunIsUnchanged(t *testing.T) {
	root := t.TempDir()
	withoutPreCommitOnPath(t)
	if code, _, stderr := runCLI(t, "precommit", "install", "--repo", root, "--no-install-hook", "--json"); code != exitcode.OK {
		t.Fatalf("first install exit %d: %s", code, stderr)
	}
	target := filepath.Join(root, ".pre-commit-config.yaml")
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(target, old, old); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	code, stdout, stderr := runCLI(t, "precommit", "install", "--repo", root, "--no-install-hook", "--json")

	if code != exitcode.OK {
		t.Fatalf("second install exit %d: %s", code, stderr)
	}
	doc := decodeDocument(t, stdout)
	if doc["action"] != "unchanged" {
		t.Errorf("action = %v, want unchanged", doc["action"])
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !info.ModTime().Equal(old) {
		t.Error("the second install rewrote the file")
	}
}

func TestPreCommitInstallRefusesDriftWithoutForce(t *testing.T) {
	root := t.TempDir()
	withoutPreCommitOnPath(t)
	target := filepath.Join(root, ".pre-commit-config.yaml")
	handwritten := "repos: []\n"
	mustWrite(t, target, handwritten)

	code, stdout, stderr := runCLI(t, "precommit", "install", "--repo", root, "--no-install-hook")

	if code != exitcode.Usage {
		t.Fatalf("exit %d, want 2 (stderr: %s)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	for _, want := range []string{target, "--- existing", "+++ template", "repos: []"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr does not contain %q:\n%s", want, stderr)
		}
	}
	content, _ := os.ReadFile(target) //nolint:gosec // test reads its own file.
	if string(content) != handwritten {
		t.Error("refused install changed the file")
	}
}

func TestPreCommitInstallForceBacksUpAndUpdates(t *testing.T) {
	root := t.TempDir()
	withoutPreCommitOnPath(t)
	target := filepath.Join(root, ".pre-commit-config.yaml")
	handwritten := "repos: []\n"
	mustWrite(t, target, handwritten)

	code, stdout, stderr := runCLI(t, "precommit", "install", "--repo", root, "--force", "--no-install-hook", "--json")

	if code != exitcode.OK {
		t.Fatalf("exit %d, want 0 (stderr: %s)", code, stderr)
	}
	doc := decodeDocument(t, stdout)
	if doc["action"] != "updated" {
		t.Errorf("action = %v, want updated", doc["action"])
	}
	backup, err := os.ReadFile(target + ".bak") //nolint:gosec // test reads the backup it wrote.
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(backup) != handwritten {
		t.Errorf("backup = %q, want the previous content", backup)
	}
	current, _ := os.ReadFile(target) //nolint:gosec // test reads its own file.
	if !strings.Contains(string(current), "terraform_tflint") {
		t.Error("the file was not replaced with the template")
	}
}

func TestPreCommitInstallCheckMode(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, ".pre-commit-config.yaml")
	withoutPreCommitOnPath(t)
	if code, _, stderr := runCLI(t, "precommit", "install", "--repo", root, "--no-install-hook", "--json"); code != exitcode.OK {
		t.Fatalf("install exit %d: %s", code, stderr)
	}

	code, stdout, stderr := runCLI(t, "precommit", "install", "--repo", root, "--check", "--json")
	if code != exitcode.OK {
		t.Fatalf("check equal: exit %d, want 0 (stderr: %s)", code, stderr)
	}
	doc := decodeDocument(t, stdout)
	if doc["check"] != true || doc["action"] != "unchanged" {
		t.Errorf("check document = %v", doc)
	}

	installed, err := os.ReadFile(target) //nolint:gosec // test reads its own file.
	if err != nil {
		t.Fatalf("read installed: %v", err)
	}
	drifted := strings.Replace(string(installed), "      - id: check-json\n", "", 1)
	if drifted == string(installed) {
		t.Fatal("fixture did not contain the check-json hook")
	}
	mustWrite(t, target, drifted)

	code, stdout, stderr = runCLI(t, "precommit", "install", "--repo", root, "--check")
	if code != exitcode.Findings {
		t.Fatalf("check drifted: exit %d, want 1 (stderr: %s)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("check stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "check-json") {
		t.Errorf("check stderr = %q, want the missing hook named", stderr)
	}
	after, _ := os.ReadFile(target) //nolint:gosec // test reads its own file.
	if string(after) != drifted {
		t.Error("--check rewrote the drifted file")
	}
}

func TestPreCommitInstallCheckModeNamesAChangedRevision(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, ".pre-commit-config.yaml")
	withoutPreCommitOnPath(t)
	if code, _, stderr := runCLI(t, "precommit", "install", "--repo", root, "--no-install-hook", "--json"); code != exitcode.OK {
		t.Fatalf("install exit %d: %s", code, stderr)
	}
	installed, err := os.ReadFile(target) //nolint:gosec // test reads its own file.
	if err != nil {
		t.Fatalf("read installed: %v", err)
	}
	changedRev := strings.Replace(string(installed), "rev: v5.0.0", "rev: v4.0.1", 1)
	mustWrite(t, target, changedRev)

	code, _, stderr := runCLI(t, "precommit", "install", "--repo", root, "--check")
	if code != exitcode.Findings {
		t.Fatalf("check changed revision: exit %d, want 1", code)
	}
	if !strings.Contains(stderr, "v5.0.0") {
		t.Errorf("check stderr = %q, want the template revision named", stderr)
	}
}

func TestPreCommitInstallCheckInstallsNoHook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake pre-commit hook needs a Unix shell")
	}
	root := t.TempDir()
	target := filepath.Join(root, ".pre-commit-config.yaml")
	withoutPreCommitOnPath(t)
	if code, _, stderr := runCLI(t, "precommit", "install", "--repo", root, "--no-install-hook", "--json"); code != exitcode.OK {
		t.Fatalf("install exit %d: %s", code, stderr)
	}
	installed, _ := os.ReadFile(target) //nolint:gosec // test reads its own file.
	mustWrite(t, target, strings.Replace(string(installed), "v1.108.1", "v1.108.0", 1))
	logPath := fakePreCommit(t, 0)

	code, _, _ := runCLI(t, "precommit", "install", "--repo", root, "--check")

	if code != exitcode.Findings {
		t.Fatalf("check exit %d, want 1", code)
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Errorf("--check invoked pre-commit (stat err = %v)", err)
	}
}

func TestPreCommitInstallWarnsWhenPreCommitIsMissing(t *testing.T) {
	root := t.TempDir()
	withoutPreCommitOnPath(t)

	code, stdout, stderr := runCLI(t, "precommit", "install", "--repo", root, "--json")

	if code != exitcode.OK {
		t.Fatalf("exit %d, want 0 (stderr: %s)", code, stderr)
	}
	doc := decodeDocument(t, stdout)
	if doc["action"] != "written" || doc["hook_install"] != "skipped (pre-commit not found on PATH)" {
		t.Errorf("document = %v", doc)
	}
	if !strings.Contains(stderr, "warning") || !strings.Contains(stderr, "skipped (pre-commit not found on PATH)") {
		t.Errorf("stderr = %q, want the skip warning", stderr)
	}
	if _, err := os.Stat(filepath.Join(root, ".pre-commit-config.yaml")); err != nil {
		t.Errorf("file was not written when the hook binary is missing: %v", err)
	}
}

func TestPreCommitInstallRunsTheFakeHookInstaller(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake pre-commit hook needs a Unix shell")
	}
	root := t.TempDir()
	logPath := fakePreCommit(t, 0)

	code, stdout, stderr := runCLI(t, "precommit", "install", "--repo", root, "--json")

	if code != exitcode.OK {
		t.Fatalf("exit %d, want 0 (stderr: %s)", code, stderr)
	}
	doc := decodeDocument(t, stdout)
	if doc["hook_install"] != "installed" {
		t.Errorf("hook_install = %v, want installed", doc["hook_install"])
	}
	logged, err := os.ReadFile(logPath) //nolint:gosec // test reads its own log.
	if err != nil {
		t.Fatalf("read hook log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(logged)), "\n")
	if len(lines) < 1 || lines[0] != "install --hook-type pre-commit --hook-type commit-msg" {
		t.Errorf("pre-commit argv = %v, want both hook types", lines)
	}
}

func TestPreCommitInstallNoInstallHookSkipsTheBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake pre-commit hook needs a Unix shell")
	}
	root := t.TempDir()
	logPath := fakePreCommit(t, 0)

	code, stdout, stderr := runCLI(t, "precommit", "install", "--repo", root, "--no-install-hook", "--json")

	if code != exitcode.OK {
		t.Fatalf("exit %d, want 0 (stderr: %s)", code, stderr)
	}
	doc := decodeDocument(t, stdout)
	if doc["hook_install"] != "not_requested" {
		t.Errorf("hook_install = %v, want not_requested", doc["hook_install"])
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Errorf("--no-install-hook invoked pre-commit (stat err = %v)", err)
	}
}

func TestPreCommitInstallUsesTheConfigTFLintPath(t *testing.T) {
	root := t.TempDir()
	withoutPreCommitOnPath(t)
	configPath := filepath.Join(root, "tofuops.yaml")
	mustWrite(t, configPath, `schema_version: 1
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
`)

	code, _, stderr := runCLI(t, "precommit", "install", "--repo", root, "--config", configPath,
		"--no-install-hook", "--json")

	if code != exitcode.OK {
		t.Fatalf("exit %d, want 0 (stderr: %s)", code, stderr)
	}
	content, err := os.ReadFile(filepath.Join(root, ".pre-commit-config.yaml")) //nolint:gosec // test reads the file it installed.
	if err != nil {
		t.Fatalf("read installed: %v", err)
	}
	if !strings.Contains(string(content), "--args=--config=__GIT_WORKING_DIR__/configs/.tflint.hcl") {
		t.Errorf("installed template did not use the configured tflint path:\n%s", content)
	}
}

func TestPreCommitTemplatePrintsYAMLAndWritesNothing(t *testing.T) {
	t.Chdir(t.TempDir())

	code, stdout, stderr := runCLI(t, "precommit", "template")

	if code != exitcode.OK {
		t.Fatalf("exit %d, want 0 (stderr: %s)", code, stderr)
	}
	var parsed struct {
		Repos []map[string]any `yaml:"repos"`
	}
	if err := yaml.Unmarshal([]byte(stdout), &parsed); err != nil {
		t.Fatalf("template output is not valid YAML: %v\n%s", err, stdout)
	}
	if len(parsed.Repos) != 3 {
		t.Errorf("template rendered %d repos, want 3", len(parsed.Repos))
	}
	if _, err := os.Stat(".pre-commit-config.yaml"); !os.IsNotExist(err) {
		t.Errorf("precommit template created a file (stat err = %v)", err)
	}

	code, stdout, stderr = runCLI(t, "precommit", "template",
		"--tflint-config", "configs/.tflint.hcl", "--with-linters")
	if code != exitcode.OK {
		t.Fatalf("template with flags exit %d: %s", code, stderr)
	}
	for _, want := range []string{
		"--args=--config=__GIT_WORKING_DIR__/configs/.tflint.hcl",
		"https://github.com/adrienverge/yamllint",
		"rev: v1.35.1",
		"https://github.com/igorshubovych/markdownlint-cli",
		"rev: v0.42.0",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("template output does not contain %q", want)
		}
	}
	if err := yaml.Unmarshal([]byte(stdout), &parsed); err != nil || len(parsed.Repos) != 5 {
		t.Errorf("template --with-linters is not valid YAML with 5 repos: err=%v", err)
	}
}

func TestPreCommitFlagNames(t *testing.T) {
	if !slices.Contains(Commands(), "precommit") {
		t.Fatal("precommit command group is not registered")
	}
	installFlags := []string{"check", "config", "force", "json", "no-install-hook", "repo", "with-linters"}
	if got := FlagNames("precommit install"); !slices.Equal(got, installFlags) {
		t.Errorf("FlagNames(precommit install) = %v, want %v", got, installFlags)
	}
	templateFlags := []string{"tflint-config", "with-linters"}
	if got := FlagNames("precommit template"); !slices.Equal(got, templateFlags) {
		t.Errorf("FlagNames(precommit template) = %v, want %v", got, templateFlags)
	}
}
