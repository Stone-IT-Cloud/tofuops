package workflows

import (
	"errors"
	"fmt"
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
		"Conventional Commits decide the release version",
		"bumps **major**",
		"bumps **minor**",
		"bumps **patch**",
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
	docsGate := hooks["docs-gate"]
	host, ok := docsGate["entry"].(string)
	if !ok || !strings.Contains(host, "go test ./internal/docscheck/...") {
		t.Errorf("docs-gate entry = %v, want go test ./internal/docscheck/...", docsGate["entry"])
	}
	if pass, _ := docsGate["pass_filenames"].(bool); pass {
		t.Errorf("docs-gate pass_filenames = %v, want false", docsGate["pass_filenames"])
	}
	containsAll(t, fmt.Sprint(docsGate["files"]), []string{
		`\.md$`, "^docs/.*", "^internal/docscheck/.*", "^internal/cli/.*", "^internal/config/.*", "^internal/check/catalog\\.go$",
	})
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

func TestNextReleaseVersionScriptBumpsFromConventionalCommits(t *testing.T) {
	cases := []struct {
		name    string
		tags    []string
		commits []string
		want    string
	}{
		{"first release from a feature", nil, []string{"chore: seed", "feat: next"}, "version=v0.1.0"},
		{"fix bumps patch", []string{"v0.3.4"}, []string{"fix: next"}, "version=v0.3.5"},
		{"feat bumps minor", []string{"v0.3.4"}, []string{"feat: next"}, "version=v0.4.0"},
		{"scoped feat bumps minor", []string{"v0.3.4"}, []string{"feat(cli): next"}, "version=v0.4.0"},
		{"bang bumps major", []string{"v0.3.4"}, []string{"feat!: next"}, "version=v1.0.0"},
		{"breaking footer bumps major", []string{"v0.3.4"}, []string{"fix: next\n\nBREAKING CHANGE: config format"}, "version=v1.0.0"},
		{"docs only bumps patch", []string{"v0.3.4"}, []string{"docs: next"}, "version=v0.3.5"},
		{"prose about the convention is not breaking", []string{"v0.3.4"}, []string{"docs: next\n\nThis explains the BREAKING CHANGE: convention."}, "version=v0.3.5"},
		{"prerelease is not a bump base", []string{"v0.1.3", "v0.2.0-rc.1"}, []string{"feat: next"}, "version=v0.2.0"},
		{"only prereleases start from v0.0.0", []string{"v0.2.0-rc.1"}, []string{"fix: next"}, "version=v0.0.1"},
	}
	for _, tc := range cases {
		repo := initTempRepo(t, tc.tags, tc.commits...)
		code, output := runReleaseVersionScript(t, repo, map[string]string{"TOFUOPS_LABELS": ""})
		if code != 0 {
			t.Errorf("%s: exit %d (%s)", tc.name, code, output)
		}
		if !strings.Contains(output, tc.want) || !strings.Contains(output, "skip=false") {
			t.Errorf("%s: output = %q, want %q and skip=false", tc.name, output, tc.want)
		}
	}
}

func TestNextReleaseVersionScriptLabelsOverrideTheDerivedBump(t *testing.T) {
	cases := []struct {
		labels string
		want   string
	}{
		{"release:minor", "version=v0.4.0"},
		{"release:major", "version=v1.0.0"},
	}
	for _, tc := range cases {
		repo := initTempRepo(t, []string{"v0.3.4"}, "fix: next")
		code, output := runReleaseVersionScript(t, repo, map[string]string{"TOFUOPS_LABELS": tc.labels})

		if code != 0 || !strings.Contains(output, tc.want) {
			t.Errorf("%s: exit %d, output = %q, want %q", tc.labels, code, output, tc.want)
		}
	}
}

func TestNextReleaseVersionScriptSkipsWhenHeadIsAlreadyReleased(t *testing.T) {
	repo := initTempRepo(t, []string{"v0.3.4"}, "fix: next")
	gitRun(t, repo, "tag", "v0.3.5")

	env := map[string]string{"TOFUOPS_LABELS": "", "TOFUOPS_RELEASE_EXISTS": "true"}
	code, output := runReleaseVersionScript(t, repo, env)

	if code != 0 {
		t.Fatalf("exit %d, want 0 (%s)", code, output)
	}
	if !strings.Contains(output, "skip=true") || strings.Contains(output, "version=") {
		t.Errorf("output = %q, want skip=true and no version", output)
	}
}

func TestNextReleaseVersionScriptRepublishesATagWithoutARelease(t *testing.T) {
	repo := initTempRepo(t, []string{"v0.3.4"}, "fix: next")
	gitRun(t, repo, "tag", "v0.3.5")

	env := map[string]string{"TOFUOPS_LABELS": "", "TOFUOPS_RELEASE_EXISTS": "false"}
	code, output := runReleaseVersionScript(t, repo, env)

	if code != 0 {
		t.Fatalf("exit %d, want 0 (%s)", code, output)
	}
	if !strings.Contains(output, "version=v0.3.5") || !strings.Contains(output, "skip=false") {
		t.Errorf("output = %q, want version=v0.3.5 and skip=false", output)
	}
}

// initTempRepo builds a throwaway repository: the seed commit carries the given
// tags and every subject becomes one more commit on top. Without subjects the
// head commit is "feat: next".
func initTempRepo(t *testing.T, tags []string, subjects ...string) string {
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
	if len(subjects) == 0 {
		subjects = []string{"feat: next"}
	}
	for i, subject := range subjects {
		writeTemp(t, filepath.Join(dir, "README.md"), fmt.Sprintf("change %d\n", i))
		gitRun(t, dir, "add", "README.md")
		gitRun(t, dir, "commit", "-q", "-m", subject)
	}
	return dir
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil { //nolint:gosec // test helper: fixed git arguments.
		t.Fatalf("git %v: %v (%s)", args, err, out)
	}
}

// runReleaseVersionScript runs scripts/next-release-version.sh inside dir with
// extra environment variables.
func runReleaseVersionScript(t *testing.T, dir string, env map[string]string) (int, string) {
	t.Helper()
	cmd := exec.Command("bash", repoPath("scripts", "next-release-version.sh")) //nolint:gosec // test helper runs a repository script.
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
	t.Fatalf("run next-release-version.sh: %v (%s)", err, out)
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
		{"AGENTS.md"},
		{"CONTRIBUTING.md"},
		{"SECURITY.md"},
		{"CHANGELOG.md"},
		{"docs", "adr", "README.md"},
		{"docs", "user", "commands.md"},
		{"docs", "user", "configuration.md"},
		{"docs", "user", "github-action.md"},
		{"docs", "user", "checks.md"},
		{"docs", "user", "import.md"},
		{"docs", "user", "secrets.md"},
		{"docs", "user", "security.md"},
		{"docs", "user", "troubleshooting.md"},
		{"docs", "developer", "architecture.md"},
		{"docs", "developer", "importer-coverage.md"},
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
	t.Fatalf("run next-release-version.sh: %v (%s)", err, out)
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

func TestNextReleaseVersionScriptResolvesTheRepositoryFromGithubEnv(t *testing.T) {
	repo := initTempRepo(t, []string{"v0.3.4"}, "fix: next")
	gitRun(t, repo, "tag", "v0.3.5")

	bin := t.TempDir()
	ghLog := filepath.Join(bin, "gh.log")
	writeTemp(t, filepath.Join(bin, "gh"), fmt.Sprintf("#!/usr/bin/env bash\nprintf '%%s\\n' \"$*\" >> %q\nexit 64\n", ghLog))
	if err := os.Chmod(filepath.Join(bin, "gh"), 0o755); err != nil { //nolint:gosec // test stub must be executable
		t.Fatalf("chmod gh stub: %v", err)
	}
	cmd := exec.Command("bash", repoPath("scripts", "next-release-version.sh")) //nolint:gosec // test helper runs a repository script.
	cmd.Dir = repo
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GITHUB_REPOSITORY=Stone-IT-Cloud/tofuops",
		"GITHUB_OUTPUT=",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("script failed: %v (%s)", err, out)
	}
	if !strings.Contains(string(out), "version=v0.3.5") || !strings.Contains(string(out), "skip=false") {
		t.Errorf("output = %q, want a republish of v0.3.5", out)
	}
	logged, err := os.ReadFile(ghLog) //nolint:gosec // test helper reads its own log file.
	if err != nil {
		t.Fatalf("read gh log: %v", err)
	}
	if !strings.Contains(string(logged), "--repo Stone-IT-Cloud/tofuops") {
		t.Errorf("gh was called with %q, want --repo from GITHUB_REPOSITORY", logged)
	}
}

func TestNextReleaseVersionScriptSkipsACommitBehindTheLatestRelease(t *testing.T) {
	repo := initTempRepo(t, nil, "fix: a", "fix: b")
	gitRun(t, repo, "tag", "v0.3.5")
	gitRun(t, repo, "checkout", "-q", "HEAD~1")

	code, output := runReleaseVersionScript(t, repo, map[string]string{"TOFUOPS_LABELS": "", "TOFUOPS_RELEASE_EXISTS": "false"})
	if code != 0 || !strings.Contains(output, "skip=true") || strings.Contains(output, "version=") {
		t.Errorf("exit %d, output = %q; want skip=true and no version for a superseded commit", code, output)
	}
}

// initRepoWithRemote builds a throwaway repository with a bare origin remote,
// one tagged seed commit and the given commits on top.
func initRepoWithRemote(t *testing.T, tags []string, subjects ...string) (dir, headSHA string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts are exercised on Unix CI runners")
	}
	dir = initTempRepo(t, tags, subjects...)
	remote := filepath.Join(t.TempDir(), "origin.git")
	gitRun(t, dir, "init", "--bare", "-q", remote)
	gitRun(t, dir, "remote", "add", "origin", remote)
	gitRun(t, dir, "push", "--quiet", "origin", "HEAD:refs/heads/main", "--tags")
	return dir, strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput() //nolint:gosec // test helper: fixed git arguments.
	if err != nil {
		t.Fatalf("git %v: %v (%s)", args, err, out)
	}
	return string(out)
}

func runPublishTag(t *testing.T, dir, headSHA string) (int, string) {
	t.Helper()
	cmd := exec.Command("bash", repoPath("scripts", "publish-release-tag.sh")) //nolint:gosec // test helper runs a repository script.
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"HEAD_SHA="+headSHA,
		"GITHUB_OUTPUT=",
		"GITHUB_REPOSITORY=Stone-IT-Cloud/tofuops",
		"TOFUOPS_LABELS=",
		"TOFUOPS_RELEASE_EXISTS=false",
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), string(out)
	}
	t.Fatalf("run publish-release-tag.sh: %v (%s)", err, out)
	return 1, string(out)
}

func TestPublishReleaseTagScriptCreatesThenReusesTheTag(t *testing.T) {
	dir, headSHA := initRepoWithRemote(t, []string{"v0.3.4"}, "fix: next")

	code, first := runPublishTag(t, dir, headSHA)
	if code != 0 || !strings.Contains(first, "version=v0.3.5") {
		t.Fatalf("first run: exit %d, output = %q; want version=v0.3.5", code, first)
	}

	code, second := runPublishTag(t, dir, headSHA)
	if code != 0 || !strings.Contains(second, "version=v0.3.5") {
		t.Fatalf("rerun: exit %d, output = %q; want the pushed tag reused", code, second)
	}
	if !strings.Contains(second, "reusing tag v0.3.5") {
		t.Errorf("rerun output = %q, want it to report the reuse", second)
	}

	tags := gitOutput(t, dir, "tag", "--list")
	if strings.Count(tags, "v0.3.5") != 1 || strings.Contains(tags, "v0.3.6") {
		t.Errorf("tags after the rerun = %q, want exactly one v0.3.5 and no new tag", tags)
	}
}

// TestPublishReleaseTagScriptRetriesWhenTheFirstPushIsRejected simulates a
// concurrent release that claims the tag between the fetch and the push: the
// loop must recompute and publish on the next attempt.
func TestPublishReleaseTagScriptRetriesWhenTheFirstPushIsRejected(t *testing.T) {
	dir, headSHA := initRepoWithRemote(t, []string{"v0.3.4"}, "fix: next")
	remote := strings.TrimSpace(gitOutput(t, dir, "remote", "get-url", "origin"))
	hook := filepath.Join(remote, "hooks", "pre-receive")
	marker := filepath.Join(t.TempDir(), "pushed")
	writeTemp(t, hook, fmt.Sprintf("#!/usr/bin/env bash\nif [ -f %q ]; then exit 0; fi\ntouch %q\nexit 1\n", marker, marker))
	if err := os.Chmod(hook, 0o755); err != nil { //nolint:gosec // the hook must be executable.
		t.Fatalf("chmod hook: %v", err)
	}

	cmd := exec.Command("bash", repoPath("scripts", "publish-release-tag.sh")) //nolint:gosec // test helper runs a repository script.
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"HEAD_SHA="+headSHA,
		"GITHUB_OUTPUT=",
		"GITHUB_REPOSITORY=Stone-IT-Cloud/tofuops",
		"TOFUOPS_LABELS=",
		"TOFUOPS_RELEASE_EXISTS=false",
		"TOFUOPS_RELEASE_ATTEMPTS=2",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("publish-release-tag.sh: %v (%s)", err, out)
	}
	if !strings.Contains(string(out), "version=v0.3.5") {
		t.Errorf("output = %q, want version=v0.3.5 after the retry", out)
	}
	if !strings.Contains(gitOutput(t, dir, "ls-remote", "--tags", "origin"), "refs/tags/v0.3.5") {
		t.Error("the retried push did not publish v0.3.5 to origin")
	}
}

func TestPublishReleaseTagScriptFailsWhenTheTagBelongsToAnotherCommit(t *testing.T) {
	dir, headSHA := initRepoWithRemote(t, []string{"v0.3.4"}, "fix: next")
	parent := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD~1"))
	gitRun(t, dir, "tag", "-f", "v0.3.6", parent)
	gitRun(t, dir, "push", "--quiet", "--force", "origin", "v0.3.6")

	// v0.3.6 already belongs to the parent commit, so the next version above it
	// is computed and published instead of reusing the existing tag.
	code, output := runPublishTag(t, dir, headSHA)
	if code != 0 || !strings.Contains(output, "version=v0.3.7") {
		t.Fatalf("exit %d, output = %q; want version=v0.3.7", code, output)
	}
	if strings.Contains(output, "reusing tag") {
		t.Errorf("output = %q; the script must never reuse a tag that points at another commit", output)
	}
}
