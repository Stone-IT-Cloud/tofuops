package docscheck

import (
	"strings"
	"testing"
)

// TestCodeownersOwnsWorkflowsAndDocs pins the ownership rules issue #14 requires:
// the CI workflows and the documentation are owned by the maintainer.
func TestCodeownersOwnsWorkflowsAndDocs(t *testing.T) {
	root := repoRoot(t)
	content := readRepo(t, root, ".github/CODEOWNERS")

	for _, want := range []string{
		"* @alecavallo @Stone-IT-Cloud",
		"/.github/workflows/ @alecavallo",
		"/docs/ @alecavallo",
	} {
		if !strings.Contains(content, want) {
			t.Errorf(".github/CODEOWNERS is missing %q", want)
		}
	}
}
