package docscheck

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// placeholderPattern matches the unfinished markers shipped docs must not carry.
var placeholderPattern = regexp.MustCompile(`(?i)\bTODO\b|\bTBD\b|\bFIXME\b|<placeholder>`)

// shippedDocs lists the root documents and every Markdown file under docs/.
func shippedDocs(root string) ([]string, error) {
	files := []string{"README.md", "AGENTS.md", "CONTRIBUTING.md", "SECURITY.md", "CHANGELOG.md"}
	docsRoot := filepath.Join(root, "docs")
	err := filepath.WalkDir(docsRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(relative))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk docs: %w", err)
	}
	slices.Sort(files)
	return files, nil
}

// checkPlaceholders rejects TODO, TBD, FIXME and <placeholder> in shipped docs.
func checkPlaceholders(root string) error {
	files, err := shippedDocs(root)
	if err != nil {
		return err
	}
	var errs []error
	for _, relative := range files {
		content, err := readDoc(root, relative)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if found := placeholderPattern.FindString(content); found != "" {
			errs = append(errs, fmt.Errorf("%s carries a placeholder marker %q", relative, found))
		}
	}
	return errors.Join(errs...)
}

// markdownLinkPattern matches the target of an inline Markdown link.
var markdownLinkPattern = regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)`)

// docPages lists README.md and every Markdown file under docs/.
func docPages(root string) ([]string, error) {
	files, err := shippedDocs(root)
	if err != nil {
		return nil, err
	}
	var pages []string
	for _, relative := range files {
		if relative == "README.md" || strings.HasPrefix(relative, "docs/") {
			pages = append(pages, relative)
		}
	}
	return pages, nil
}

// linksIn returns every inline Markdown link target outside fenced blocks.
func linksIn(content string) []string {
	var out []string
	fenced := false
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		for _, match := range markdownLinkPattern.FindAllStringSubmatch(line, -1) {
			out = append(out, match[1])
		}
	}
	return out
}

// headingAnchors returns the GitHub-style anchors of every heading.
func headingAnchors(content string) []string {
	var anchors []string
	fenced := false
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			fenced = !fenced
			continue
		}
		if fenced || !strings.HasPrefix(trimmed, "#") {
			continue
		}
		level := 0
		for level < len(trimmed) && trimmed[level] == '#' {
			level++
		}
		if level == len(trimmed) || trimmed[level] != ' ' {
			continue
		}
		anchors = append(anchors, slugify(trimmed[level+1:]))
	}
	return anchors
}

// slugify turns a heading into the anchor GitHub generates for it.
func slugify(heading string) string {
	var out strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(heading)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			out.WriteRune(r)
		case r == ' ':
			out.WriteByte('-')
		}
	}
	return out.String()
}

// resolveLink requires a relative link to reach an existing file and anchor.
func resolveLink(root, fromFile, raw string) error {
	target := strings.TrimSpace(raw)
	if title := strings.Index(target, " \""); title >= 0 {
		target = target[:title]
	}
	target = strings.Trim(target, "<>")
	if target == "" || strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") || strings.HasPrefix(target, "tel:") {
		return nil
	}
	pathPart, anchor, _ := strings.Cut(target, "#")
	targetFile := fromFile
	if pathPart != "" {
		targetFile = filepath.ToSlash(filepath.Clean(filepath.Join(filepath.Dir(filepath.FromSlash(fromFile)), pathPart)))
	}
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(targetFile))) //nolint:gosec // the link target lives under the test root.
	if err != nil {
		return fmt.Errorf("%s: link %q does not resolve to a file: %w", fromFile, target, err)
	}
	if anchor == "" || info.IsDir() {
		return nil
	}
	content, err := readDoc(root, targetFile)
	if err != nil {
		return err
	}
	if !slices.Contains(headingAnchors(content), anchor) {
		return fmt.Errorf("%s: link %q points at a missing anchor %q in %s", fromFile, target, anchor, targetFile)
	}
	return nil
}

// checkRelativeLinks verifies every relative link of README.md and docs/.
func checkRelativeLinks(root string) error {
	pages, err := docPages(root)
	if err != nil {
		return err
	}
	var errs []error
	for _, page := range pages {
		content, err := readDoc(root, page)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, target := range linksIn(content) {
			if err := resolveLink(root, page, target); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// adrDecisions lists the decision numbers every ADR set must cover.
var adrDecisions = []string{"0001", "0002", "0003", "0004", "0005", "0006", "0007", "0008", "0009", "0010", "0011", "0012", "0013"}

// checkADRFile requires a title plus the Status, Context, Decision and
// Consequences headings.
func checkADRFile(path, name string) error {
	data, err := os.ReadFile(path) //nolint:gosec // ADR under docs/adr of the test root.
	if err != nil {
		return fmt.Errorf("read docs/adr/%s: %w", name, err)
	}
	content := string(data)
	var errs []error
	if !strings.HasPrefix(content, "# ") {
		errs = append(errs, fmt.Errorf("docs/adr/%s has no '# ' title", name))
	}
	for _, heading := range []string{"## Status", "## Context", "## Decision", "## Consequences"} {
		if !strings.Contains(content, heading+"\n") {
			errs = append(errs, fmt.Errorf("docs/adr/%s has no %q heading", name, heading))
		}
	}
	return errors.Join(errs...)
}

// checkADRs requires one well-formed ADR per design decision.
func checkADRs(root string) error {
	dir := filepath.Join(root, "docs", "adr")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read docs/adr: %w", err)
	}
	var errs []error
	for _, number := range adrDecisions {
		var matches []string
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasPrefix(entry.Name(), number+"-") && strings.HasSuffix(entry.Name(), ".md") {
				matches = append(matches, entry.Name())
			}
		}
		if len(matches) != 1 {
			errs = append(errs, fmt.Errorf("docs/adr has %d files for decision %s, want 1", len(matches), number))
			continue
		}
		if err := checkADRFile(filepath.Join(dir, matches[0]), matches[0]); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Gemini action pin shared with the workflow guardrails of internal/workflows.
const (
	geminiAction  = "Stone-IT-Cloud/gemini-code-review-action"
	geminiSHA     = "367db566763cdbd187af5f81443c524b85740ac2"
	geminiVersion = "v1.8.2"
)

var geminiPinPattern = regexp.MustCompile(`Stone-IT-Cloud/gemini-code-review-action@([0-9a-f]{40})\s*#\s*(v[0-9]+\.[0-9]+\.[0-9]+)`)

// checkTestingDocPin requires the Gemini action pin of the workflow to be
// stated in docs/developer/testing.md.
func checkTestingDocPin(root string) error {
	workflow, err := readDoc(root, ".github/workflows/code-review.yml")
	if err != nil {
		return err
	}
	match := geminiPinPattern.FindStringSubmatch(workflow)
	if match == nil {
		return errors.New("code-review.yml has no pinned Gemini action line")
	}
	if match[1] != geminiSHA || match[2] != geminiVersion {
		return fmt.Errorf("code-review.yml pins Gemini %s %s, want %s %s", match[1], match[2], geminiSHA, geminiVersion)
	}
	doc, err := readDoc(root, "docs/developer/testing.md")
	if err != nil {
		return err
	}
	for _, want := range []string{geminiAction + "@" + match[1], "# " + match[2]} {
		if !strings.Contains(doc, want) {
			return fmt.Errorf("docs/developer/testing.md does not mention %q", want)
		}
	}
	return nil
}

// releasingMarkers are the facts docs/developer/releasing.md must state.
var releasingMarkers = []string{
	".github/workflows/release.yml",
	"scripts/next-release-version.sh",
	"scripts/publish-release-tag.sh",
	"merge to main",
	"sha256sum -c SHA256SUMS",
	"release:minor",
	"release:major",
	"major tag",
	"v1.x.y",
}

// checkReleasingDoc requires the release flow and checksum verification.
func checkReleasingDoc(root string) error {
	doc, err := readDoc(root, "docs/developer/releasing.md")
	if err != nil {
		return err
	}
	var errs []error
	for _, marker := range releasingMarkers {
		if !strings.Contains(doc, marker) {
			errs = append(errs, fmt.Errorf("docs/developer/releasing.md does not mention %q", marker))
		}
	}
	return errors.Join(errs...)
}

// changelogMarkers are the Keep a Changelog sections of CHANGELOG.md.
var changelogMarkers = []string{"## [Unreleased]", "### Added", "### Changed", "### Fixed", "### Security", "merge to `main`"}

// checkChangelog requires the Unreleased section describing the v0.1 features.
func checkChangelog(root string) error {
	doc, err := readDoc(root, "CHANGELOG.md")
	if err != nil {
		return err
	}
	var errs []error
	for _, marker := range changelogMarkers {
		if !strings.Contains(doc, marker) {
			errs = append(errs, fmt.Errorf("CHANGELOG.md does not mention %q", marker))
		}
	}
	return errors.Join(errs...)
}

func TestShippedDocsHaveNoPlaceholders(t *testing.T) {
	mustPass(t, checkPlaceholders(repoRoot(t)))
}

func TestPlaceholderDriftFails(t *testing.T) {
	root := writeTree(t, map[string]string{
		"README.md":             "TODO: describe the tool\n",
		"AGENTS.md":             "ok\n",
		"CONTRIBUTING.md":       "ok\n",
		"SECURITY.md":           "ok\n",
		"CHANGELOG.md":          "ok\n",
		"docs/user/commands.md": "ok\n",
	})
	requireErrorContaining(t, checkPlaceholders(root), "README.md")
}

func TestRelativeLinksResolve(t *testing.T) {
	mustPass(t, checkRelativeLinks(repoRoot(t)))
}

func TestBrokenRelativeLinkFails(t *testing.T) {
	root := writeTree(t, map[string]string{
		"README.md":             "[missing](docs/user/nope.md)\n",
		"docs/user/commands.md": "# Commands\n",
	})
	requireErrorContaining(t, checkRelativeLinks(root), "docs/user/nope.md")
}

func TestBrokenRelativeAnchorFails(t *testing.T) {
	root := writeTree(t, map[string]string{
		"README.md":             "[anchor](docs/user/commands.md#no-such-section)\n",
		"docs/user/commands.md": "# Commands\n\n## Real section\n",
	})
	requireErrorContaining(t, checkRelativeLinks(root), "no-such-section")
}

// validADRFileSet builds one complete, well-formed set of ADR fixtures.
func validADRFileSet() map[string]string {
	files := map[string]string{}
	for _, number := range adrDecisions {
		files["docs/adr/"+number+"-decision.md"] = "# ADR " + number + "\n\n## Status\n\nAccepted\n\n## Context\n\nContext.\n\n## Decision\n\nDecision.\n\n## Consequences\n\nConsequences.\n"
	}
	return files
}

func TestADRsCoverEveryDesignDecision(t *testing.T) {
	mustPass(t, checkADRs(repoRoot(t)))
}

func TestADRDriftFailsWhenADecisionIsMissingOrMalformed(t *testing.T) {
	missing := validADRFileSet()
	delete(missing, "docs/adr/0007-decision.md")
	requireErrorContaining(t, checkADRs(writeTree(t, missing)), "0007")

	broken := validADRFileSet()
	broken["docs/adr/0007-decision.md"] = "# Secret loader\n\n## Status\n\nAccepted\n"
	requireErrorContaining(t, checkADRs(writeTree(t, broken)), "## Decision")
}

func TestTestingDocMentionsThePinnedGeminiAction(t *testing.T) {
	mustPass(t, checkTestingDocPin(repoRoot(t)))
}

func TestTestingDocPinDriftFails(t *testing.T) {
	root := repoRoot(t)
	workflow := readRepo(t, root, ".github/workflows/code-review.yml")
	doc := readRepo(t, root, "docs/developer/testing.md")
	mutated := replaceOnce(t, doc, geminiSHA, strings.Repeat("0", 40))
	fixture := writeTree(t, map[string]string{
		".github/workflows/code-review.yml": workflow,
		"docs/developer/testing.md":         mutated,
	})
	requireErrorContaining(t, checkTestingDocPin(fixture), geminiSHA)
}

func TestReleasingDocMatchesTheReleaseFlow(t *testing.T) {
	mustPass(t, checkReleasingDoc(repoRoot(t)))
}

func TestReleasingDocDriftFails(t *testing.T) {
	root := repoRoot(t)
	doc := readRepo(t, root, "docs/developer/releasing.md")
	mutated := replaceOnce(t, doc, "sha256sum -c SHA256SUMS", "sha256sum SHA256SUMS")
	assertDrift(t, checkReleasingDoc, "docs/developer/releasing.md", mutated, "sha256sum -c SHA256SUMS")
}

func TestChangelogHasAnUnreleasedSection(t *testing.T) {
	mustPass(t, checkChangelog(repoRoot(t)))
}

func TestChangelogDriftFails(t *testing.T) {
	assertDrift(t, checkChangelog, "CHANGELOG.md", "# Changelog\n\n## [0.1.0]\n", "## [Unreleased]")
}
