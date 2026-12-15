package check

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// expectedCatalogue is the ordered check table of issue #11.
var expectedCatalogue = []struct {
	id       string
	severity string
}{
	{"AWS-001", SeverityFail}, {"AWS-002", SeverityWarn},
	{"BK-001", SeverityFail}, {"BK-002", SeverityFail}, {"BK-003", SeverityFail},
	{"BK-004", SeverityFail}, {"BK-005", SeverityFail}, {"BK-006", SeverityFail},
	{"BK-007", SeverityFail}, {"BK-008", SeverityWarn},
	{"LK-001", SeverityFail}, {"LK-002", SeverityFail}, {"LK-003", SeverityFail},
	{"ST-001", SeverityFail}, {"ST-002", SeverityFail}, {"ST-003", SeverityWarn}, {"ST-004", SeverityWarn},
	{"KM-001", SeverityFail}, {"KM-002", SeverityFail}, {"KM-003", SeverityFail}, {"KM-004", SeverityWarn},
	{"ID-001", SeverityFail}, {"ID-002", SeverityFail}, {"ID-003", SeverityFail},
	{"ID-004", SeverityFail}, {"ID-005", SeverityFail}, {"ID-006", SeverityWarn},
	{"IAM-001", SeverityFail},
	{"SEC-001", SeverityFail}, {"SEC-002", SeverityFail}, {"SEC-004", SeverityFail}, {"SEC-005", SeverityWarn},
	{"REPO-001", SeverityFail}, {"REPO-002", SeverityFail}, {"REPO-003", SeverityWarn},
	{"REPO-004", SeverityWarn}, {"REPO-005", SeverityFail}, {"REPO-006", SeverityFail},
	{"REPO-007", SeverityWarn}, {"REPO-008", SeverityWarn}, {"REPO-009", SeverityWarn},
	{"AUD-001", SeverityFail},
}

func TestCatalogMatchesTheIssueTableInOrder(t *testing.T) {
	catalog := Catalog()
	if len(catalog) != len(expectedCatalogue) {
		t.Fatalf("catalogue has %d checks, want %d", len(catalog), len(expectedCatalogue))
	}
	for index, want := range expectedCatalogue {
		check := catalog[index]
		if check.ID != want.id {
			t.Errorf("catalogue[%d].ID = %q, want %q", index, check.ID, want.id)
		}
		if check.Severity != want.severity {
			t.Errorf("%s severity = %q, want %q", check.ID, check.Severity, want.severity)
		}
		if check.Title == "" || check.Condition == "" || check.Remediation == "" || check.Run == nil {
			t.Errorf("%s is incomplete: %+v", check.ID, check)
		}
		if !slices.Contains([]string{ScopeAlways, ScopeEnv, ScopeRepo, ScopeSecrets}, check.Scope) {
			t.Errorf("%s scope = %q, want a known scope", check.ID, check.Scope)
		}
	}
}

func TestRenderMarkdownAndTextListEveryCheck(t *testing.T) {
	markdown := RenderMarkdown()
	for _, want := range []string{"| ID | Severity | Condition | Remediation |", "| AWS-001 |", "| AUD-001 |"} {
		if !strings.Contains(markdown, want) {
			t.Errorf("RenderMarkdown() does not contain %q", want)
		}
	}
	text := RenderText()
	for _, want := range []string{"ID", "SEVERITY", "CONDITION", "REMEDIATION", "AWS-001", "AUD-001"} {
		if !strings.Contains(text, want) {
			t.Errorf("RenderText() does not contain %q", want)
		}
	}
	if strings.Contains(markdown, "REPO-000") {
		t.Error("RenderMarkdown() lists the synthetic REPO-000 marker")
	}
}

func TestDocsChecksMatchesTheRenderer(t *testing.T) {
	path := filepath.Join("..", "..", "docs", "user", "checks.md")
	data, err := os.ReadFile(path) //nolint:gosec // test reads the repository document.
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(data) != RenderMarkdown() {
		t.Errorf("docs/user/checks.md differs from RenderMarkdown(); regenerate it with 'tofuops check --list --markdown'")
	}
}
