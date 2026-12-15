package workflows

import (
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/cli"
	"github.com/Stone-IT-Cloud/tofuops/internal/importer"
)

// TestImportDocsCoverEverySupportedType keeps the user manual, the developer
// coverage map and internal/importer/ids.go in agreement: a supported type
// missing from either document, or a row whose discovery call or import id
// drifted, fails the build.
func TestImportDocsCoverEverySupportedType(t *testing.T) {
	userDoc := readFile(t, "docs", "user", "import.md")
	coverageDoc := readFile(t, "docs", "developer", "importer-coverage.md")
	specs := importer.Specs()
	if len(specs) == 0 {
		t.Fatal("importer.Specs() returned no supported type")
	}
	for _, spec := range specs {
		row := "| `" + spec.Type + "` | `" + spec.Discovery + "` | " + spec.ImportID + " |"
		if !strings.Contains(userDoc, row) {
			t.Errorf("docs/user/import.md is missing the row %q", row)
		}
		for _, line := range strings.Split(coverageDoc, "\n") {
			if strings.HasPrefix(line, "| `"+spec.Type+"` |") {
				if !strings.HasPrefix(line, row[:len(row)-1]) {
					t.Errorf("docs/developer/importer-coverage.md row %q does not match %q", line, row)
				}
				row = ""
				break
			}
		}
		if row != "" {
			t.Errorf("docs/developer/importer-coverage.md is missing %s", spec.Type)
		}
	}
}

// TestImportDocsCoverBothCommandsAndTheirFlags keeps commands.md complete for
// the two import commands.
func TestImportDocsCoverBothCommandsAndTheirFlags(t *testing.T) {
	content := readFile(t, "docs", "user", "commands.md")
	names := cli.Commands()
	if !slices.Contains(names, "import") {
		t.Fatal("the import command group is not registered")
	}
	for _, name := range []string{"import audit", "import generate"} {
		if !strings.Contains(content, "## "+name+"\n") {
			t.Errorf("docs/user/commands.md has no %q section", name)
		}
		for _, flag := range cli.FlagNames(name) {
			if !strings.Contains(content, "--"+flag) {
				t.Errorf("docs/user/commands.md does not document --%s of %s", flag, name)
			}
		}
	}
}

// TestImportDocIsListedInTheRepositoryDocumentation checks that the new manual
// and the coverage map are reachable from the README.
func TestImportDocIsListedInTheRepositoryDocumentation(t *testing.T) {
	content := readFile(t, "README.md")
	containsAll(t, content, []string{
		"docs/user/import.md",
		"docs/developer/importer-coverage.md",
		"tofuops import audit",
		"tofuops import generate",
	})
}
