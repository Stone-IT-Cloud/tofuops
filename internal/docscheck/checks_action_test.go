package docscheck

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// githubActionDoc is the published GitHub Action usage guide.
const githubActionDoc = "docs/user/github-action.md"

// checkGithubActionDoc requires the usage guide to state the action contract:
// the caller's permissions, the environment protection, the dispatch inputs,
// the inputs and outputs and the link to the CLI reference.
func checkGithubActionDoc(root string) error {
	doc, err := readDoc(root, githubActionDoc)
	if err != nil {
		return err
	}
	var errs []error
	for _, want := range []string{
		"Stone-IT-Cloud/tofuops@",
		"id-token: write",
		"contents: read",
		"environment:",
		"workflow_dispatch:",
		"apply-on-destroy",
		"extra-vars",
		"tofu-version",
		"plan-file",
		"plan-sha256",
		"check-report",
		"reviewers",
		"(commands.md)",
	} {
		if !strings.Contains(doc, want) {
			errs = append(errs, fmt.Errorf("%s does not mention %q", githubActionDoc, want))
		}
	}
	return errors.Join(errs...)
}

// checkReadmeLinksEveryUserAndDeveloperDoc requires every Markdown file under
// docs/user and docs/developer to be linked from README.md, so a new manual
// cannot ship unreachable.
func checkReadmeLinksEveryUserAndDeveloperDoc(root string) error {
	readme, err := readDoc(root, "README.md")
	if err != nil {
		return err
	}
	linked := map[string]bool{}
	for _, target := range linksIn(readme) {
		target = strings.TrimSpace(target)
		path, _, _ := strings.Cut(target, "#")
		if path == "" || strings.Contains(path, "://") {
			continue
		}
		linked[filepath.ToSlash(filepath.Clean(path))] = true
	}
	var errs []error
	for _, dir := range []string{"docs/user", "docs/developer"} {
		entries, err := filepath.Glob(filepath.Join(root, dir, "*.md"))
		if err != nil {
			return fmt.Errorf("glob %s: %w", dir, err)
		}
		for _, entry := range entries {
			relative, err := filepath.Rel(root, entry)
			if err != nil {
				return err
			}
			relative = filepath.ToSlash(relative)
			if !linked[relative] {
				errs = append(errs, fmt.Errorf("README.md does not link %s", relative))
			}
		}
	}
	return errors.Join(errs...)
}

func TestGithubActionDocDocumentsTheActionContract(t *testing.T) {
	mustPass(t, checkGithubActionDoc(repoRoot(t)))
}

func TestGithubActionDocDriftFailsOnAMissingSectionOrLink(t *testing.T) {
	root := repoRoot(t)
	doc := readRepo(t, root, githubActionDoc)
	mutated := strings.ReplaceAll(doc, "id-token: write", "id-token: none")
	if mutated == doc {
		t.Fatal("fixture mutation did not remove id-token: write")
	}
	assertDrift(t, checkGithubActionDoc, githubActionDoc, mutated, "id-token: write")

	missingLink := replaceOnce(t, doc, "(commands.md)", "(commands-removed.md)")
	assertDrift(t, checkGithubActionDoc, githubActionDoc, missingLink, "(commands.md)")
}

func TestReadmeLinksEveryUserAndDeveloperDoc(t *testing.T) {
	mustPass(t, checkReadmeLinksEveryUserAndDeveloperDoc(repoRoot(t)))
}

func TestReadmeDriftFailsOnAnUnlinkedDoc(t *testing.T) {
	root := repoRoot(t)
	readme := readRepo(t, root, "README.md")
	mutated := replaceOnce(t, readme, "docs/user/import.md", "docs/user/import-removed.md")
	requireErrorContaining(t, checkReadmeLinksEveryUserAndDeveloperDoc(writeTree(t, map[string]string{
		"README.md":           mutated,
		"docs/user/import.md": "# Import\n",
	})), "docs/user/import.md")
}

// TestReleasingDocDocumentsTheMovingMajorTag keeps the developer guide aligned
// with the release pipeline's moving major tag for the GitHub Action.
func TestReleasingDocDocumentsTheMovingMajorTag(t *testing.T) {
	mustPass(t, checkReleasingDoc(repoRoot(t)))

	root := repoRoot(t)
	doc := readRepo(t, root, "docs/developer/releasing.md")
	mutated := strings.ReplaceAll(doc, "major tag", "major branch")
	if mutated == doc {
		t.Fatal("fixture mutation did not remove the major tag wording")
	}
	requireErrorContaining(t, checkReleasingDoc(writeTree(t, map[string]string{
		"docs/developer/releasing.md": mutated,
	})), "major tag")
}
