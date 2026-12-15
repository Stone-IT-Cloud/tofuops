package precommit

import (
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// diffOp is one line of a line-based edit script.
type diffOp struct {
	kind byte
	line string
}

// lineSpan is one unified-diff hunk over the edit script.
type lineSpan struct {
	start int
	end   int
}

// yamlDoc is the subset of the pre-commit configuration the drift summary
// compares: the hook types, the repositories, their revisions and their hooks.
type yamlDoc struct {
	DefaultInstallHookTypes []string   `yaml:"default_install_hook_types"`
	Repos                   []yamlRepo `yaml:"repos"`
}

type yamlRepo struct {
	Repo  string     `yaml:"repo"`
	Rev   string     `yaml:"rev"`
	Hooks []yamlHook `yaml:"hooks"`
}

type yamlHook struct {
	ID    string   `yaml:"id"`
	Files string   `yaml:"files"`
	Args  []string `yaml:"args"`
}

// Compare reports whether existing matches rendered and returns a unified diff
// when it does not. Differences in trailing whitespace at EOF are ignored;
// every other difference, including trailing whitespace on an inner line, is
// drift.
func Compare(existing, rendered []byte) (bool, string) {
	oldText := trimEOFWhitespace(string(existing))
	newText := trimEOFWhitespace(string(rendered))
	if oldText == newText {
		return true, ""
	}
	return false, unifiedDiff(splitDiffLines(oldText), splitDiffLines(newText))
}

func trimEOFWhitespace(text string) string {
	return strings.TrimRight(text, " \t\r\n")
}

func splitDiffLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// unifiedDiff builds a deterministic unified diff with three lines of context.
func unifiedDiff(oldLines, newLines []string) string {
	ops := diffLines(oldLines, newLines)
	spans := changeSpans(ops, 3)
	if len(spans) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("--- existing\n+++ template\n")
	for _, span := range spans {
		writeHunk(&out, ops, span)
	}
	return out.String()
}

// diffLines computes the line-based LCS edit script between oldLines and newLines.
func diffLines(oldLines, newLines []string) []diffOp {
	rows := len(oldLines) + 1
	cols := len(newLines) + 1
	lcs := make([][]int, rows)
	for i := range lcs {
		lcs[i] = make([]int, cols)
	}
	for i := len(oldLines) - 1; i >= 0; i-- {
		for j := len(newLines) - 1; j >= 0; j-- {
			lcs[i][j] = lcsCell(oldLines, newLines, lcs, i, j)
		}
	}
	return backtrackDiff(oldLines, newLines, lcs)
}

func lcsCell(oldLines, newLines []string, lcs [][]int, i, j int) int {
	if oldLines[i] == newLines[j] {
		return lcs[i+1][j+1] + 1
	}
	if lcs[i+1][j] >= lcs[i][j+1] {
		return lcs[i+1][j]
	}
	return lcs[i][j+1]
}

func backtrackDiff(oldLines, newLines []string, lcs [][]int) []diffOp {
	ops := make([]diffOp, 0, len(oldLines)+len(newLines))
	i, j := 0, 0
	for i < len(oldLines) && j < len(newLines) {
		switch {
		case oldLines[i] == newLines[j]:
			ops = append(ops, diffOp{kind: ' ', line: oldLines[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			ops = append(ops, diffOp{kind: '-', line: oldLines[i]})
			i++
		default:
			ops = append(ops, diffOp{kind: '+', line: newLines[j]})
			j++
		}
	}
	for ; i < len(oldLines); i++ {
		ops = append(ops, diffOp{kind: '-', line: oldLines[i]})
	}
	for ; j < len(newLines); j++ {
		ops = append(ops, diffOp{kind: '+', line: newLines[j]})
	}
	return ops
}

func changeSpans(ops []diffOp, context int) []lineSpan {
	var spans []lineSpan
	for idx, op := range ops {
		if op.kind == ' ' {
			continue
		}
		start := max(0, idx-context)
		end := min(len(ops), idx+context+1)
		if n := len(spans); n > 0 && start <= spans[n-1].end {
			spans[n-1].end = max(spans[n-1].end, end)
			continue
		}
		spans = append(spans, lineSpan{start: start, end: end})
	}
	return spans
}

func writeHunk(out *strings.Builder, ops []diffOp, span lineSpan) {
	oldBefore, newBefore := lineCounts(ops[:span.start])
	oldCount, newCount := lineCounts(ops[span.start:span.end])
	fmt.Fprintf(out, "@@ -%d,%d +%d,%d @@\n",
		hunkStart(oldBefore, oldCount), oldCount, hunkStart(newBefore, newCount), newCount)
	for _, op := range ops[span.start:span.end] {
		fmt.Fprintf(out, "%c%s\n", op.kind, op.line)
	}
}

func lineCounts(ops []diffOp) (oldCount, newCount int) {
	for _, op := range ops {
		if op.kind != '+' {
			oldCount++
		}
		if op.kind != '-' {
			newCount++
		}
	}
	return oldCount, newCount
}

func hunkStart(before, count int) int {
	if count == 0 {
		return before
	}
	return before + 1
}

// driftDetail names the first missing hook or changed revision so --check and
// REPO-008 tell the operator what drifted.
func driftDetail(existing, rendered []byte) string {
	var want yamlDoc
	if err := yaml.Unmarshal(rendered, &want); err != nil {
		return "differs from the template"
	}
	var got yamlDoc
	if err := yaml.Unmarshal(existing, &got); err != nil {
		return fallbackDrift(existing, want)
	}
	return compareDocs(got, want)
}

func fallbackDrift(existing []byte, want yamlDoc) string {
	text := string(existing)
	for _, repo := range want.Repos {
		for _, hook := range repo.Hooks {
			if !strings.Contains(text, hook.ID) {
				return "missing hook " + hook.ID
			}
		}
	}
	for _, repo := range want.Repos {
		if !strings.Contains(text, repo.Rev) {
			return fmt.Sprintf("missing revision %s of %s", repo.Rev, repo.Repo)
		}
	}
	return "differs from the template (invalid YAML)"
}

func compareDocs(got, want yamlDoc) string {
	if !slices.Equal(got.DefaultInstallHookTypes, want.DefaultInstallHookTypes) {
		return fmt.Sprintf("default_install_hook_types is %v, want %v",
			got.DefaultInstallHookTypes, want.DefaultInstallHookTypes)
	}
	for _, wantRepo := range want.Repos {
		gotRepo, ok := repoByName(got.Repos, wantRepo.Repo)
		if !ok {
			return fmt.Sprintf("missing repository %s (revision %s)", wantRepo.Repo, wantRepo.Rev)
		}
		if gotRepo.Rev != wantRepo.Rev {
			return fmt.Sprintf("revision of %s is %s, want %s", wantRepo.Repo, gotRepo.Rev, wantRepo.Rev)
		}
		if detail := compareHooks(gotRepo, wantRepo); detail != "" {
			return detail
		}
	}
	return "differs from the template"
}

func compareHooks(gotRepo, wantRepo yamlRepo) string {
	for _, wantHook := range wantRepo.Hooks {
		gotHook, ok := hookByID(gotRepo.Hooks, wantHook.ID)
		if !ok {
			return fmt.Sprintf("missing hook %s of %s", wantHook.ID, wantRepo.Repo)
		}
		if gotHook.Files != wantHook.Files || !slices.Equal(gotHook.Args, wantHook.Args) {
			return fmt.Sprintf("hook %s of %s differs from the template", wantHook.ID, wantRepo.Repo)
		}
	}
	return ""
}

func repoByName(repos []yamlRepo, name string) (yamlRepo, bool) {
	for _, repo := range repos {
		if repo.Repo == name {
			return repo, true
		}
	}
	return yamlRepo{}, false
}

func hookByID(hooks []yamlHook, id string) (yamlHook, bool) {
	for _, hook := range hooks {
		if hook.ID == id {
			return hook, true
		}
	}
	return yamlHook{}, false
}

// DriftDetail returns a short description of the first drift between existing
// and rendered, naming the first missing hook or changed revision.
func DriftDetail(existing, rendered []byte) string {
	return driftDetail(existing, rendered)
}
