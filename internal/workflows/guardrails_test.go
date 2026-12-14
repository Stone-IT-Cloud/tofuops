package workflows

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestAgentsDocumentStatesTheWorkingAgreement(t *testing.T) {
	content := readFile(t, "AGENTS.md")
	if lines := strings.Count(content, "\n"); lines > 140 {
		t.Errorf("AGENTS.md has %d lines, want at most 140", lines)
	}
	containsAll(t, content, []string{
		"Documentation is a primary deliverable",
		"same pull request",
		"## Project in one paragraph",
		"## Documentation mandate",
		"## Conventions",
		"## Repository layout",
		"## Quality gates, TDD and how to run them",
		"## Definition of done",
		"## What not to do",
		"## Where the roadmap lives",
		"pre-commit install --hook-type pre-commit --hook-type commit-msg",
		"pre-commit run --all-files",
		"gofmt -l .",
		"go build ./...",
		"go vet ./...",
		"golangci-lint run",
		"go test -race ./...",
		"make lint",
		"internal/awsapi",
		`^(feat|fix|docs|refactor|test|perf|build|ci|chore|revert)(\(.+\))?: .+`,
		"--no-verify",
		"scripts/run-semgrep.sh",
		"#1",
		"#14",
		"gocyclo",
		"gocognit",
		"funlen",
		"dupl",
	})
	assertNoDraftMarkers(t, content)
}

func TestPreCommitConfigDefinesEveryGate(t *testing.T) {
	doc := loadYAML(t, ".pre-commit-config.yaml")
	assertSetEqual(t, stringList(t, doc, "default_install_hook_types"), []string{"pre-commit", "commit-msg"})

	var localIDs []string
	foundHooksRepo := false
	for _, entry := range childList(t, doc, "repos") {
		repo, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("repo entry is not a mapping: %v", entry)
		}
		switch repo["repo"] {
		case "https://github.com/pre-commit/pre-commit-hooks":
			if repo["rev"] != "v5.0.0" {
				t.Errorf("pre-commit-hooks rev = %v, want v5.0.0", repo["rev"])
			}
			foundHooksRepo = true
			assertSetEqual(t, hookIDs(t, repo), []string{
				"check-added-large-files", "check-json", "check-merge-conflict",
				"check-yaml", "end-of-file-fixer", "mixed-line-ending", "trailing-whitespace",
			})
		case "local":
			localIDs = hookIDs(t, repo)
		}
	}
	if !foundHooksRepo {
		t.Error("pre-commit-hooks repository is missing")
	}
	assertSetEqual(t, localIDs, []string{
		"commit-msg", "docs-gate", "go-build", "go-fmt", "go-lint", "go-test", "go-vet", "semgrep",
	})
}

func hookIDs(t *testing.T, repo map[string]any) []string {
	t.Helper()
	hooks := childList(t, repo, "hooks")
	ids := make([]string, 0, len(hooks))
	for _, hook := range hooks {
		entry, ok := hook.(map[string]any)
		if !ok {
			t.Fatalf("hook entry is not a mapping: %v", hook)
		}
		ids = append(ids, childString(t, entry, "id"))
	}
	return ids
}

// localHooks returns the local hooks of .pre-commit-config.yaml keyed by id.
func localHooks(t *testing.T) map[string]map[string]any {
	t.Helper()
	doc := loadYAML(t, ".pre-commit-config.yaml")
	hooks := map[string]map[string]any{}
	for _, entry := range childList(t, doc, "repos") {
		repo, ok := entry.(map[string]any)
		if !ok || repo["repo"] != "local" {
			continue
		}
		for _, hook := range childList(t, repo, "hooks") {
			item, ok := hook.(map[string]any)
			if !ok {
				t.Fatalf("hook entry is not a mapping: %v", hook)
			}
			hooks[childString(t, item, "id")] = item
		}
	}
	return hooks
}

func TestPreCommitLocalHooksUseTheRealGates(t *testing.T) {
	hooks := localHooks(t)

	entries := map[string]string{
		"go-build":   "go build ./...",
		"go-vet":     "go vet ./...",
		"go-lint":    "scripts/run-golangci-lint.sh",
		"go-test":    "go test -race ./...",
		"go-fmt":     "scripts/gofmt-check.sh",
		"commit-msg": "scripts/check-commit-msg.sh",
		"semgrep":    "scripts/run-semgrep.sh",
	}
	for id, want := range entries {
		if got, _ := hooks[id]["entry"].(string); !strings.Contains(got, want) {
			t.Errorf("hook %s entry = %q, want it to run %q", id, got, want)
		}
	}
	stages, ok := hooks["commit-msg"]["stages"].([]any)
	if !ok || len(stages) != 1 || stages[0] != "commit-msg" {
		t.Errorf("commit-msg hook stages = %v, want [commit-msg]", hooks["commit-msg"]["stages"])
	}
	host, ok := hooks["docs-gate"]["entry"].(string)
	if !ok || !strings.Contains(host, "internal/docscheck") {
		t.Errorf("docs-gate entry = %v, want the docscheck guard", hooks["docs-gate"]["entry"])
	}
}

func TestGolangciConfigEnforcesThresholds(t *testing.T) {
	doc := loadYAML(t, ".golangci.yml")
	linters := childMap(t, doc, "linters")
	if linters["default"] != "none" {
		t.Errorf("linters.default = %v, want none so no default linter is hidden", linters["default"])
	}
	assertSetEqual(t, stringList(t, linters, "enable"), []string{
		"bodyclose", "depguard", "dupl", "errcheck", "errorlint", "forbidigo", "funlen",
		"gocognit", "goconst", "gocyclo", "godox", "gosec", "govet", "ineffassign",
		"misspell", "nakedret", "prealloc", "revive", "staticcheck", "unconvert",
		"unparam", "unused", "wastedassign",
	})

	checks := []struct {
		path []string
		want int
	}{
		{[]string{"linters", "settings", "gocyclo", "min-complexity"}, 12},
		{[]string{"linters", "settings", "gocognit", "min-complexity"}, 20},
		{[]string{"linters", "settings", "funlen", "lines"}, 70},
		{[]string{"linters", "settings", "funlen", "statements"}, 45},
		{[]string{"linters", "settings", "dupl", "threshold"}, 150},
		{[]string{"linters", "settings", "goconst", "min-occurrences"}, 3},
		{[]string{"issues", "max-issues-per-linter"}, 0},
		{[]string{"issues", "max-same-issues"}, 0},
	}
	for _, check := range checks {
		if got := lookupInt(t, doc, check.path...); got != check.want {
			t.Errorf("%s = %d, want %d", strings.Join(check.path, "."), got, check.want)
		}
	}
	if onlyNew, ok := childMap(t, doc, "issues")["new"].(bool); !ok || onlyNew {
		t.Errorf("issues.new = %v, want false so every issue is reported", childMap(t, doc, "issues")["new"])
	}
}

func TestGolangciDepguardKeepsAWSSDKInsideAwsapi(t *testing.T) {
	doc := loadYAML(t, ".golangci.yml")
	rules := childMap(t, childMap(t, childMap(t, doc, "linters"), "settings"), "depguard")
	denied := ""
	for name, rawRule := range childMap(t, rules, "rules") {
		rule, ok := rawRule.(map[string]any)
		if !ok {
			t.Fatalf("depguard rule %s is not a mapping", name)
		}
		for _, file := range stringList(t, rule, "files") {
			if file != "!**/internal/awsapi/**" {
				continue
			}
			for _, denyRaw := range childList(t, rule, "deny") {
				deny, ok := denyRaw.(map[string]any)
				if ok && strings.HasPrefix(childString(t, deny, "pkg"), "github.com/aws/aws-sdk-go-v2/service") {
					denied = childString(t, deny, "pkg")
				}
			}
		}
	}
	if denied == "" {
		t.Error("depguard must deny github.com/aws/aws-sdk-go-v2/service/* outside internal/awsapi/**")
	}
}

func TestCommitMsgScriptChecksConventionalCommits(t *testing.T) {
	cases := []struct {
		subject string
		wantOK  bool
	}{
		{"feat: add something", true},
		{"fix(cli): handle empty state", true},
		{"chore: tidy go.mod", true},
		{"updated stuff", false},
		{"feature: wrong prefix", false},
	}
	for _, tc := range cases {
		code, output := runScript(t, "scripts/check-commit-msg.sh", writeMessage(t, tc.subject))
		if tc.wantOK && code != 0 {
			t.Errorf("subject %q: exit %d, want 0 (%s)", tc.subject, code, output)
		}
		if !tc.wantOK {
			if code == 0 {
				t.Errorf("subject %q: exit 0, want non-zero", tc.subject)
			}
			if !strings.Contains(output, "feat, fix, docs, refactor, test, perf, build, ci, chore, revert") {
				t.Errorf("subject %q: output does not name the allowed prefixes: %s", tc.subject, output)
			}
		}
	}
}

func TestNextReleaseVersionScriptBumpsFromLabelsAndTags(t *testing.T) {
	cases := []struct {
		name   string
		tags   []string
		labels string
		want   string
	}{
		{"first release", nil, "", "version=v0.0.1"},
		{"patch bump", []string{"v0.3.4"}, "enhancement\nbug", "version=v0.3.5"},
		{"minor bump", []string{"v0.3.4"}, "release:minor", "version=v0.4.0"},
		{"major bump wins", []string{"v0.3.4"}, "release:minor\nrelease:major", "version=v1.0.0"},
		{"prerelease is not a bump base", []string{"v0.1.3", "v0.2.0-rc.1"}, "", "version=v0.1.4"},
		{"only prereleases", []string{"v0.2.0-rc.1"}, "", "version=v0.0.1"},
	}
	for _, tc := range cases {
		repo := initTempRepo(t, tc.tags...)
		code, output := runScriptIn(t, repo, map[string]string{"TOFUOPS_LABELS": tc.labels}, "scripts/next-release-version.sh")
		if code != 0 {
			t.Errorf("%s: exit %d (%s)", tc.name, code, output)
		}
		if !strings.Contains(output, tc.want) || !strings.Contains(output, "skip=false") {
			t.Errorf("%s: output = %q, want %q and skip=false", tc.name, output, tc.want)
		}
	}
}

func TestNextReleaseVersionScriptSkipsWhenHeadIsAlreadyReleased(t *testing.T) {
	repo := initTempRepo(t, "v0.3.4")
	gitRun(t, repo, "tag", "v0.3.5")

	env := map[string]string{"TOFUOPS_LABELS": "", "TOFUOPS_RELEASE_EXISTS": "true"}
	code, output := runScriptIn(t, repo, env, "scripts/next-release-version.sh")

	if code != 0 {
		t.Fatalf("exit %d, want 0 (%s)", code, output)
	}
	if !strings.Contains(output, "skip=true") || strings.Contains(output, "version=") {
		t.Errorf("output = %q, want skip=true and no version", output)
	}
}

func TestNextReleaseVersionScriptRepublishesATagWithoutARelease(t *testing.T) {
	repo := initTempRepo(t, "v0.3.4")
	gitRun(t, repo, "tag", "v0.3.5")

	env := map[string]string{"TOFUOPS_LABELS": "", "TOFUOPS_RELEASE_EXISTS": "false"}
	code, output := runScriptIn(t, repo, env, "scripts/next-release-version.sh")

	if code != 0 {
		t.Fatalf("exit %d, want 0 (%s)", code, output)
	}
	if !strings.Contains(output, "version=v0.3.5") || !strings.Contains(output, "skip=false") {
		t.Errorf("output = %q, want version=v0.3.5 and skip=false", output)
	}
}

// initTempRepo builds a throwaway repository whose tagged commit is one commit
// behind HEAD, so HEAD itself is never already released.
func initTempRepo(t *testing.T, tags ...string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts are exercised on Unix CI runners")
	}
	dir := t.TempDir()
	writeTemp(t, filepath.Join(dir, "README.md"), "seed\n")
	gitRun(t, dir, "init", "-q")
	gitRun(t, dir, "config", "user.email", "ci@example.com")
	gitRun(t, dir, "config", "user.name", "CI")
	gitRun(t, dir, "add", "README.md")
	gitRun(t, dir, "commit", "-q", "-m", "chore: seed")
	for _, tag := range tags {
		gitRun(t, dir, "tag", tag)
	}
	writeTemp(t, filepath.Join(dir, "README.md"), "next\n")
	gitRun(t, dir, "add", "README.md")
	gitRun(t, dir, "commit", "-q", "-m", "feat: next")
	return dir
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil { //nolint:gosec // test helper: fixed git arguments.
		t.Fatalf("git %v: %v (%s)", args, err, out)
	}
}

// runScriptIn runs a repository script with cwd inside dir and extra env vars.
func runScriptIn(t *testing.T, dir string, env map[string]string, script string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command("bash", append([]string{repoPath(script)}, args...)...) //nolint:gosec // test helper runs a repository script.
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GITHUB_OUTPUT=")
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), string(out)
	}
	t.Fatalf("run %s: %v (%s)", script, err, out)
	return 1, string(out)
}

func TestGofmtCheckScriptFailsOnUnformattedFiles(t *testing.T) {
	dir := t.TempDir()
	unformatted := filepath.Join(dir, "bad.go")
	formatted := filepath.Join(dir, "good.go")
	writeTemp(t, unformatted, "package sample\n\nfunc Bad(  ) {}\n")
	writeTemp(t, formatted, "package sample\n\nfunc Good() {}\n")

	if code, output := runScript(t, "scripts/gofmt-check.sh", formatted); code != 0 {
		t.Errorf("formatted file: exit %d, want 0 (%s)", code, output)
	}
	code, output := runScript(t, "scripts/gofmt-check.sh", unformatted)
	if code == 0 {
		t.Fatalf("unformatted file: exit 0, want non-zero")
	}
	if !strings.Contains(output, "bad.go") {
		t.Errorf("output does not name the offending file: %s", output)
	}
}

func TestMakefileExposesTheDocumentedTargets(t *testing.T) {
	content := readFile(t, "Makefile")

	containsAll(t, content, []string{
		"CGO_ENABLED=0 go build -o bin/tofuops ./cmd/tofuops",
		"go test -race ./...",
		"go vet ./...",
		"gofmt -l .",
		"build:", "test:", "vet:", "lint:", "fmt-check:", "sast:",
		"scripts/run-semgrep.sh",
	})
}

func TestGitignoreCoversBuildOutputs(t *testing.T) {
	content := readFile(t, ".gitignore")

	containsAll(t, content, []string{"/bin/", "coverage.out", ".tofuops/", "dist/"})
}

func TestReadmeDocumentsInstallExitCodesAndDocs(t *testing.T) {
	content := readFile(t, "README.md")

	containsAll(t, content, []string{
		"Provision, verify and safely run an OpenTofu S3 state backend on AWS",
		"Status",
		"go install github.com/Stone-IT-Cloud/tofuops/cmd/tofuops@latest",
		"tofuops_<version>_<os>_<arch>",
		"tofuops version",
		"docs/user/commands.md",
		"MIT",
	})
	for _, code := range []string{"| 0 |", "| 1 |", "| 2 |", "| 3 |", "| 4 |"} {
		if !strings.Contains(content, code) {
			t.Errorf("README exit-code table is missing the row %q", code)
		}
	}
}

func TestShippedDocsHaveNoDraftMarkers(t *testing.T) {
	docs := [][]string{
		{"README.md"},
		{"docs", "user", "commands.md"},
		{"docs", "developer", "architecture.md"},
		{"docs", "developer", "testing.md"},
		{"docs", "developer", "releasing.md"},
	}
	for _, parts := range docs {
		content := readFile(t, parts...)
		if strings.TrimSpace(content) == "" {
			t.Errorf("%s is empty", filepath.Join(parts...))
		}
		assertNoDraftMarkers(t, content)
	}
}

// assertNoDraftMarkers fails when a shipped document carries an unfinished
// marker at the start of a line, or announces future content.
func assertNoDraftMarkers(t *testing.T, content string) {
	t.Helper()
	marker := regexp.MustCompile(`(?mi)^\s*(?:[-*#]+\s*)?(TODO|FIXME|TBD)\b`)
	if found := marker.FindString(content); found != "" {
		t.Errorf("document carries a draft marker: %q", strings.TrimSpace(found))
	}
	containsNone(t, content, []string{"coming soon"})
}

func writeMessage(t *testing.T, subject string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	writeTemp(t, path, subject+"\n\n# Please enter the commit message.\n")
	return path
}

func writeTemp(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// runScript executes one repository script and returns its combined output.
func runScript(t *testing.T, script string, args ...string) (int, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts are exercised on Unix CI runners")
	}
	cmd := exec.Command("bash", append([]string{repoPath(script)}, args...)...) //nolint:gosec // test helper runs a repository script.
	cmd.Dir = repoPath()
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), string(out)
	}
	t.Fatalf("run %s: %v (%s)", script, err, out)
	return 1, string(out)
}

func TestGolangciScriptRefusesAnUnpinnedBinary(t *testing.T) {
	script := readFile(t, "scripts", "run-golangci-lint.sh")

	containsAll(t, script, []string{
		"pinned_version=\"2.16.0\"",
		`if [ "$installed" = "$pinned_version" ]; then`,
		"golangci-lint --version",
	})
}

func TestReleasingDocExplainsBranchCleanupAndCommitBinding(t *testing.T) {
	doc := readFile(t, "docs", "developer", "releasing.md")

	containsAll(t, doc, []string{
		"delete_branch_on_merge",
		"workflow_run.head_sha",
		"git rev-parse -q --verify",
	})
}

func TestCodeownersNamesBothOwners(t *testing.T) {
	content := readFile(t, ".github", "CODEOWNERS")

	if rule := regexp.MustCompile(`(?m)^\*\s+@alecavallo\s+@Stone-IT-Cloud\s*$`); !rule.MatchString(content) {
		t.Errorf("CODEOWNERS has no default rule naming both owners:\n%s", content)
	}
}
