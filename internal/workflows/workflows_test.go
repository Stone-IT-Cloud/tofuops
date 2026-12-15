package workflows

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	pinnedSHA    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	versionLabel = regexp.MustCompile(`^#\s*v\d+\.\d+\.\d+`)
	geminiPin    = "Stone-IT-Cloud/gemini-code-review-action@367db566763cdbd187af5f81443c524b85740ac2"
	workflows    = []string{"ci.yml", "code-review.yml", "codeql.yml", "release.yml"}
)

func workflowFiles(t *testing.T) []string {
	t.Helper()
	for _, name := range workflows {
		if _, err := filepath.Abs(repoPath(".github", "workflows", name)); err != nil {
			t.Fatalf("resolve %s: %v", name, err)
		}
		readFile(t, ".github", "workflows", name)
	}
	return workflows
}

func TestWorkflowAndReleaseConfigsAreValidYAML(t *testing.T) {
	for _, name := range workflowFiles(t) {
		doc := loadYAML(t, ".github", "workflows", name)
		if doc["jobs"] == nil {
			t.Errorf("%s has no jobs block", name)
		}
	}
	doc := loadYAML(t, ".goreleaser.yaml")
	if doc["project_name"] != "tofuops" {
		t.Errorf("goreleaser project_name = %v, want tofuops", doc["project_name"])
	}
}

func TestEveryUsesIsPinnedToCommitSHA(t *testing.T) {
	for _, name := range workflowFiles(t) {
		content := readFile(t, ".github", "workflows", name)
		lines := usesLines(t, content)
		if len(lines) == 0 {
			t.Errorf("%s has no uses: lines", name)
		}
		for _, line := range lines {
			ref, comment, _ := strings.Cut(line, "|")
			if strings.HasPrefix(ref, "./") {
				continue
			}
			_, sha, ok := strings.Cut(ref, "@")
			if !ok || !pinnedSHA.MatchString(sha) {
				t.Errorf("%s: %q is not pinned to a 40-hex commit SHA", name, ref)
				continue
			}
			if !versionLabel.MatchString(comment) {
				t.Errorf("%s: %q must name the pinned version in a trailing comment", name, ref)
			}
		}
	}
}

func TestReleaseWorkflowRunsAfterGreenCIRunOnMain(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "release.yml")
	trigger := onSection(t, doc)
	run := childMap(t, trigger, "workflow_run")

	assertSetEqual(t, stringList(t, run, "workflows"), []string{"CI"})
	assertSetEqual(t, stringList(t, run, "types"), []string{"completed"})
	assertSetEqual(t, stringList(t, run, "branches"), []string{"main"})

	if _, ok := trigger["workflow_dispatch"]; !ok {
		t.Error("release workflow must also allow workflow_dispatch")
	}
	if perms := childMap(t, doc, "permissions"); childString(t, perms, "contents") != "write" {
		t.Errorf("release permissions.contents = %q, want write", perms["contents"])
	}
	jobs := childMap(t, doc, "jobs")
	for name := range jobs {
		text := jobText(t, doc, name)
		containsAll(t, text, []string{"workflow_run.conclusion == 'success'", "scripts/next-release-version.sh"})
	}
}

func TestReleaseWorkflowBumpsVersionsWithLabelOverrides(t *testing.T) {
	containsAll(t, readFile(t, ".github", "workflows", "release.yml"), []string{
		"scripts/next-release-version.sh",
		"scripts/publish-release-tag.sh",
		"args: release --clean",
	})
	containsAll(t, readFile(t, "scripts", "next-release-version.sh"), []string{
		"git tag --list 'v*' --sort=-v:refname",
		"v0.0.0",
		"release:major",
		"release:minor",
		"commits/${HEAD_SHA}/pulls",
		"git tag --points-at HEAD",
		"already released",
	})
}

func TestGoreleaserBuildsSixTargetsWithChecksums(t *testing.T) {
	doc := loadYAML(t, ".goreleaser.yaml")
	builds := childList(t, doc, "builds")
	build, ok := builds[0].(map[string]any)
	if !ok {
		t.Fatalf("first build is not a mapping: %v", builds[0])
	}

	assertSetEqual(t, stringList(t, build, "goos"), []string{"linux", "darwin", "windows"})
	assertSetEqual(t, stringList(t, build, "goarch"), []string{"amd64", "arm64"})
	if got := childString(t, build, "main"); got != "./cmd/tofuops" {
		t.Errorf("builds[0].main = %q, want ./cmd/tofuops", got)
	}
	if got := childString(t, build, "binary"); got != "tofuops" {
		t.Errorf("builds[0].binary = %q, want tofuops", got)
	}
	ldflags := strings.Join(stringList(t, build, "ldflags"), " ")
	containsAll(t, ldflags, []string{
		"-X github.com/Stone-IT-Cloud/tofuops/internal/cli.version={{.Version}}",
		"-X github.com/Stone-IT-Cloud/tofuops/internal/cli.commit={{.Commit}}",
		"-X github.com/Stone-IT-Cloud/tofuops/internal/cli.date={{.Date}}",
	})

	checksum := childMap(t, doc, "checksum")
	if checksum["name_template"] != "SHA256SUMS" || checksum["algorithm"] != "sha256" {
		t.Errorf("checksum = %v, want SHA256SUMS with sha256", checksum)
	}
	archives := childList(t, doc, "archives")
	archive, ok := archives[0].(map[string]any)
	if !ok {
		t.Fatalf("first archive is not a mapping: %v", archives[0])
	}
	if archive["name_template"] != "tofuops_{{ .Version }}_{{ .Os }}_{{ .Arch }}" {
		t.Errorf("archive name_template = %v", archive["name_template"])
	}
	release := childMap(t, doc, "release")
	if release["draft"] != false || release["prerelease"] != "auto" {
		t.Errorf("release = %v, want draft false and prerelease auto", release)
	}
}

func TestCIWorkflowGatesPullRequestsWithoutSecrets(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "ci.yml")
	trigger := onSection(t, doc)
	pr, ok := trigger["pull_request"].(map[string]any)
	if !ok {
		t.Fatalf("pull_request trigger is not a mapping: %v", trigger["pull_request"])
	}
	assertSetEqual(t, stringList(t, pr, "branches"), []string{"main"})

	if perms := childMap(t, doc, "permissions"); childString(t, perms, "contents") != "read" {
		t.Errorf("ci permissions.contents = %q, want read", perms["contents"])
	}
	assertSetEqual(t, jobNames(t, doc), []string{
		"build-matrix", "docs", "lint-test", "pre-commit", "sast",
	})
	content := readFile(t, ".github", "workflows", "ci.yml")
	containsNone(t, content, []string{"secrets.", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"})
}

func TestCILintTestJobRunsTheFullGate(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "ci.yml")
	text := jobText(t, doc, "lint-test")

	containsAll(t, text, []string{
		"go build ./...",
		"go vet ./...",
		"go test -race -coverprofile=coverage.out ./...",
		"golangci-lint",
		"actionlint",
		"go-version-file: go.mod",
		"actions/upload-artifact",
	})
	content := readFile(t, ".github", "workflows", "ci.yml")
	containsAll(t, content, []string{"GOLANGCI_LINT_VERSION: v2.16.0", "ACTIONLINT_VERSION: v1.7.12"})
}

func TestCIPreCommitJobValidatesConfig(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "ci.yml")
	text := jobText(t, doc, "pre-commit")

	containsAll(t, text, []string{
		"pre-commit validate-config",
		"pre-commit run --all-files --show-diff-on-failure",
		"pre-commit==",
		"SKIP: go-fmt,go-build,go-vet,go-lint,go-test,docs-gate,semgrep",
	})
	containsNone(t, text, []string{"setup-go", "go test", "go build", "golangci-lint"})
}

// TestCIWorkflowRunsEachGateOnce keeps the pipeline honest: every gate has one
// owner, so a pull request never pays for the same check twice.
func TestCIWorkflowRunsEachGateOnce(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "ci.yml")
	owners := map[string]string{
		"go build ./...":                      "lint-test",
		"go vet ./...":                        "lint-test",
		"go test -race":                       "lint-test",
		"golangci-lint":                       "lint-test",
		"actionlint":                          "lint-test",
		"semgrep scan":                        "sast",
		"pre-commit run":                      "pre-commit",
		"go test ./internal/docscheck/... -v": "docs",
	}
	for gate, owner := range owners {
		var jobs []string
		for _, name := range jobNames(t, doc) {
			if strings.Contains(jobText(t, doc, name), gate) {
				jobs = append(jobs, name)
			}
		}
		if len(jobs) != 1 || jobs[0] != owner {
			t.Errorf("gate %q runs in %v, want only in %q", gate, jobs, owner)
		}
	}
}

// TestCIDocsJobRunsDocscheckUnconditionally keeps the documentation gates
// blocking: the docs job owns them and carries no guard that skips a missing
// package or a stale document.
func TestCIDocsJobRunsDocscheckUnconditionally(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "ci.yml")
	job := childMap(t, childMap(t, doc, "jobs"), "docs")
	if _, guarded := job["if"]; guarded {
		t.Error("the docs job must run unconditionally, without an if guard")
	}
	text := jobText(t, doc, "docs")
	containsAll(t, text, []string{"go test ./internal/docscheck/... -v", "go-version-file: go.mod"})
	containsNone(t, text, []string{"if [", "internal/docscheck ]"})
}

func TestCIBuildMatrixCoversSixTargets(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "ci.yml")
	job := childMap(t, childMap(t, doc, "jobs"), "build-matrix")
	matrix := childMap(t, childMap(t, job, "strategy"), "matrix")
	if jobText(t, doc, "build-matrix") == "" || !strings.Contains(jobText(t, doc, "build-matrix"), "cache: false") {
		t.Error("the cross-compile matrix must not cache the module cache: its empty entry poisons the shared key")
	}

	assertSetEqual(t, stringList(t, matrix, "goos"), []string{"linux", "darwin", "windows"})
	assertSetEqual(t, stringList(t, matrix, "goarch"), []string{"amd64", "arm64"})
	containsAll(t, jobText(t, doc, "build-matrix"), []string{"CGO_ENABLED", "GOOS", "GOARCH", "./cmd/tofuops"})
}

func TestCISastJobRunsSemgrep(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "ci.yml")
	text := jobText(t, doc, "sast")

	containsAll(t, text, []string{
		"semgrep",
		".semgrep/rules.yml",
		"p/golang",
		"p/secrets",
		"--error",
	})
	rules := loadYAML(t, ".semgrep", "rules.yml")
	ruleList := childList(t, rules, "rules")
	ids := make([]string, 0, len(ruleList))
	for _, raw := range ruleList {
		rule, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("semgrep rule is not a mapping: %v", raw)
		}
		ids = append(ids, childString(t, rule, "id"))
	}
	assertSetEqual(t, ids, []string{
		"tofuops-aws-sdk-only-in-awsapi", "tofuops-no-delete-outside-approval",
		"tofuops-no-secret-value-in-output", "tofuops-no-stdio-print",
	})
	for _, raw := range ruleList {
		rule, ok := raw.(map[string]any)
		if !ok || childString(t, rule, "id") != "tofuops-no-delete-outside-approval" {
			continue
		}
		paths := childMap(t, rule, "paths")
		excluded := stringList(t, paths, "exclude")
		if !slices.Contains(excluded, "internal/awsapi/**") {
			t.Errorf("tofuops-no-delete-outside-approval excludes %v, want internal/awsapi/** so the port adapters are allowed to implement Delete*", excluded)
		}
	}
}

func TestCodeReviewWorkflowCommentsWithGemini(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "code-review.yml")
	trigger := onSection(t, doc)
	pr := childMap(t, trigger, "pull_request")
	assertSetEqual(t, stringList(t, pr, "types"), []string{"opened", "synchronize", "reopened", "ready_for_review"})
	assertSetEqual(t, stringList(t, pr, "branches"), []string{"main"})

	perms := childMap(t, doc, "permissions")
	if childString(t, perms, "contents") != "read" || childString(t, perms, "pull-requests") != "write" {
		t.Errorf("code review permissions = %v, want contents read and pull-requests write", perms)
	}
	if concurrency := childMap(t, doc, "concurrency"); concurrency["group"] != "pr-review-${{ github.event.pull_request.number }}" || concurrency["cancel-in-progress"] != true {
		t.Errorf("concurrency = %v", concurrency)
	}

	content := readFile(t, ".github", "workflows", "code-review.yml")
	containsAll(t, content, []string{
		geminiPin + " # v1.8.2",
		"gemini_api_key: ${{ secrets.GEMINI_API_KEY }}",
		"github_token: ${{ secrets.GITHUB_TOKEN }}",
		"model: ${{ env.GEMINI_MODEL }}",
		"GEMINI_MODEL: gemini-3.8-flash",
		"pull_request_chunk_size: \"100000\"",
		"fetch-depth: 0",
		"git diff",
	})
}

func TestCodeQLWorkflowScansGoOnPullRequestsAndMain(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "codeql.yml")
	trigger := onSection(t, doc)

	if _, ok := trigger["pull_request"]; !ok {
		t.Error("codeql workflow must run on pull_request")
	}
	if _, ok := trigger["schedule"]; !ok {
		t.Error("codeql workflow must keep a schedule")
	}
	perms := childMap(t, doc, "permissions")
	if childString(t, perms, "security-events") != "write" || childString(t, perms, "contents") != "read" {
		t.Errorf("codeql permissions = %v, want contents read and security-events write", perms)
	}
	text := jobText(t, doc, "analyze")
	containsAll(t, text, []string{
		"github/codeql-action/init",
		"github/codeql-action/analyze",
		"languages: go",
		"go build ./...",
	})
}

func TestReleaseWorkflowBindsToTheVerifiedCommit(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "release.yml")
	content := readFile(t, ".github", "workflows", "release.yml")
	job := childMap(t, childMap(t, doc, "jobs"), "release")

	condition := childString(t, job, "if")
	containsAll(t, condition, []string{
		"workflow_run.conclusion == 'success'",
		"workflow_run.event == 'push'",
		"workflow_run.head_repository.full_name == github.repository",
		"github.ref == 'refs/heads/main'",
	})
	containsAll(t, content, []string{
		"ref: ${{ github.event.workflow_run.head_sha || github.sha }}",
		"group: release-${{ github.event.workflow_run.head_sha || github.sha }}",
		"steps.tag.outputs.skip != 'true'",
	})
}

func TestCodeReviewWorkflowDiffsTheEventCommits(t *testing.T) {
	content := readFile(t, ".github", "workflows", "code-review.yml")

	containsAll(t, content, []string{
		"BASE_SHA: ${{ github.event.pull_request.base.sha }}",
		"HEAD_SHA: ${{ github.event.pull_request.head.sha }}",
		`git diff "$BASE_SHA...$HEAD_SHA"`,
	})
}

// lintTestSteps returns the steps of the lint-test job keyed by name.
func lintTestSteps(t *testing.T, doc map[string]any) map[string]map[string]any {
	t.Helper()
	job := childMap(t, childMap(t, doc, "jobs"), "lint-test")
	steps := childList(t, job, "steps")
	out := make(map[string]map[string]any, len(steps))
	for _, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("step is not a mapping: %v", raw)
		}
		name, _ := step["name"].(string)
		if name != "" {
			out[name] = step
		}
	}
	return out
}

// TestCICachesThePinnedGoTools pins the caches that keep a run fast and the
// checks that make the restored binaries trustworthy.
func TestCICachesThePinnedGoTools(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "ci.yml")
	steps := lintTestSteps(t, doc)

	cache := steps["Cache the Go tools"]
	uses, _ := cache["uses"].(string)
	if !strings.HasPrefix(uses, "actions/cache@") {
		t.Fatalf("cache step uses %v, want actions/cache", cache["uses"])
	}
	with := childMap(t, cache, "with")
	containsAll(t, childString(t, with, "key"),
		[]string{"runner.os", "hashFiles('go.mod')", "GOLANGCI_LINT_VERSION", "ACTIONLINT_VERSION"})
	containsAll(t, childString(t, with, "path"), []string{"~/go/bin/golangci-lint", "~/go/bin/actionlint"})

	for name, tool := range map[string]string{
		"Install golangci-lint": "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@${{ env.GOLANGCI_LINT_VERSION }}",
		"Install actionlint":    "github.com/rhysd/actionlint/cmd/actionlint@${{ env.ACTIONLINT_VERSION }}",
	} {
		step, ok := steps[name]
		if !ok {
			t.Fatalf("lint-test has no %q step", name)
		}
		if condition, _ := step["if"].(string); !strings.Contains(condition, "steps.tools-cache.outputs.cache-hit != 'true'") {
			t.Errorf("%s: if = %v, want the cache-hit guard", name, step["if"])
		}
		if run, _ := step["run"].(string); !strings.Contains(run, "go install "+tool) {
			t.Errorf("%s: run = %v, want go install %s", name, run, tool)
		}
	}

	verify, ok := steps["Verify the restored Go tools"]
	if !ok {
		t.Fatal("lint-test has no step verifying the restored Go tools")
	}
	verifyRun, _ := verify["run"].(string)
	containsAll(t, verifyRun, []string{
		`golangci-lint" --version | grep -Fq "${GOLANGCI_LINT_VERSION#v}"`,
		`actionlint" --version | grep -Fq "${ACTIONLINT_VERSION#v}"`,
	})

	lint, ok := steps["golangci-lint"]
	if !ok {
		t.Fatal("lint-test has no golangci-lint step")
	}
	if run, _ := lint["run"].(string); !strings.Contains(run, `golangci-lint" run`) {
		t.Errorf("golangci-lint step run = %v, want the lint invocation", lint["run"])
	}
}

// TestCIVerifiesToolsAfterBothInstalls keeps the verification step honest: on a
// cache miss the binaries only exist after their install steps, so the check
// must run after both of them.
func TestCIVerifiesToolsAfterBothInstalls(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "ci.yml")
	steps := childList(t, childMap(t, childMap(t, doc, "jobs"), "lint-test"), "steps")

	index := map[string]int{}
	for i, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("step is not a mapping: %v", raw)
		}
		if name, ok := step["name"].(string); ok {
			index[name] = i
		}
	}
	verify, ok := index["Verify the restored Go tools"]
	if !ok {
		t.Fatal("lint-test has no verification step")
	}
	for _, install := range []string{"Install golangci-lint", "Install actionlint"} {
		at, ok := index[install]
		if !ok {
			t.Fatalf("lint-test has no %q step", install)
		}
		if verify < at {
			t.Errorf("verification runs at position %d, before %q at %d: a cache miss would find no binary", verify, install, at)
		}
	}
	for _, use := range []string{"golangci-lint", "Lint the workflows"} {
		at, ok := index[use]
		if !ok {
			t.Fatalf("lint-test has no %q step", use)
		}
		if at < verify {
			t.Errorf("%q runs at position %d, before the verification at %d", use, at, verify)
		}
	}
}

// TestReleaseTagStepKeepsAuthAndDelegates covers the two failure modes a
// release rerun hits: an unauthenticated version computation drops the PR
// labels, and the tag allocation has to be reusable when the tag already
// exists. The allocation behaviour itself is covered by the script tests.
func TestReleaseTagStepKeepsAuthAndDelegates(t *testing.T) {
	doc := loadYAML(t, ".github", "workflows", "release.yml")
	job := childMap(t, childMap(t, doc, "jobs"), "release")
	tagStep := ""
	for _, raw := range childList(t, job, "steps") {
		step, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("step is not a mapping: %v", raw)
		}
		name, _ := step["name"].(string)
		if name != "Compute the next version" && name != "Create the annotated tag" {
			continue
		}
		env, ok := step["env"].(map[string]any)
		if !ok {
			t.Fatalf("%s has no env block", name)
		}
		if token, _ := env["GH_TOKEN"].(string); !strings.Contains(token, "secrets.GITHUB_TOKEN") {
			t.Errorf("%s: GH_TOKEN = %q, want the token so labels and release lookups work", name, token)
		}
		if name == "Create the annotated tag" {
			tagStep, _ = step["run"].(string)
		}
	}
	if !strings.Contains(tagStep, "./scripts/publish-release-tag.sh") {
		t.Errorf("tag step run = %q, want it to delegate to scripts/publish-release-tag.sh", tagStep)
	}
}
