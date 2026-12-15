package runner

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func readDiagnosticsFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/diagnostics/" + name) //nolint:gosec // test fixture under testdata.
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func TestParseDiagnosticsReadsGrafanaErrorsInOrder(t *testing.T) {
	output := readDiagnosticsFixture(t, "grafana_errors.txt")

	diagnostics := ParseDiagnostics(output)

	if len(diagnostics) != 2 {
		t.Fatalf("diagnostics = %+v, want the two Grafana error blocks", diagnostics)
	}
	first := diagnostics[0]
	if first.Severity != "error" || first.Summary != "the Grafana client is required for this resource" {
		t.Errorf("first diagnostic = %+v, want the Grafana error summary", first)
	}
	if first.Resource != "grafana_data_source.cloudwatch[0]" {
		t.Errorf("first resource = %q, want grafana_data_source.cloudwatch[0]", first.Resource)
	}
	if first.File != "grafana.tf" || first.Line != 108 {
		t.Errorf("first location = %s:%d, want grafana.tf:108", first.File, first.Line)
	}
	if !strings.Contains(first.Detail, "The Grafana provider needs a configured client") {
		t.Errorf("first detail = %q, want the provider explanation", first.Detail)
	}
	second := diagnostics[1]
	if second.Resource != "grafana_folder.linia" || second.File != "grafana.tf" || second.Line != 144 {
		t.Errorf("second diagnostic = %+v, want grafana_folder.linia at grafana.tf:144", second)
	}
	if second.Summary != "the Grafana client is required for this resource" {
		t.Errorf("second summary = %q, want the Grafana error summary", second.Summary)
	}
}

func TestParseDiagnosticsReadsWarningsWithTheirLocation(t *testing.T) {
	output := readDiagnosticsFixture(t, "warning.txt")

	diagnostics := ParseDiagnostics(output)

	if len(diagnostics) != 1 {
		t.Fatalf("diagnostics = %+v, want one warning", diagnostics)
	}
	got := diagnostics[0]
	if got.Severity != "warning" || got.Summary != "Argument is deprecated" {
		t.Errorf("diagnostic = %+v, want the deprecation warning", got)
	}
	if got.Resource != "aws_s3_bucket.site" || got.File != "main.tf" || got.Line != 12 {
		t.Errorf("diagnostic = %+v, want aws_s3_bucket.site at main.tf:12", got)
	}
	if !strings.Contains(got.Detail, "Use aws_s3_bucket_acl instead.") {
		t.Errorf("detail = %q, want the replacement guidance", got.Detail)
	}
}

func TestParseDiagnosticsKeepsEmissionOrderAcrossSeverities(t *testing.T) {
	output := readDiagnosticsFixture(t, "warning_and_error.txt")

	diagnostics := ParseDiagnostics(output)

	if len(diagnostics) != 2 {
		t.Fatalf("diagnostics = %+v, want a warning then an error", diagnostics)
	}
	if diagnostics[0].Severity != "warning" || diagnostics[1].Severity != "error" {
		t.Errorf("severities = %s, %s; want warning then error", diagnostics[0].Severity, diagnostics[1].Severity)
	}
	if diagnostics[1].Summary != "Invalid reference" || diagnostics[1].Line != 20 {
		t.Errorf("second diagnostic = %+v, want Invalid reference at line 20", diagnostics[1])
	}
}

func TestParseDiagnosticsReturnsEmptyNonNilSliceWithoutDiagnostics(t *testing.T) {
	for _, name := range []string{"plan_updates.txt", "no_diagnostics.txt"} {
		diagnostics := ParseDiagnostics(readDiagnosticsFixture(t, name))
		if diagnostics == nil {
			t.Errorf("%s: diagnostics = nil, want an empty slice", name)
		}
		if len(diagnostics) != 0 {
			t.Errorf("%s: diagnostics = %+v, want none", name, diagnostics)
		}
		encoded, err := json.Marshal(diagnostics)
		if err != nil {
			t.Fatalf("%s: marshal diagnostics: %v", name, err)
		}
		if string(encoded) != "[]" {
			t.Errorf("%s: JSON = %s, want []", name, encoded)
		}
	}
}

func TestDiagnosticJSONOmitsEmptyFields(t *testing.T) {
	diagnostic := Diagnostic{Severity: "error", Summary: "plain failure"}

	encoded, err := json.Marshal(diagnostic)
	if err != nil {
		t.Fatalf("marshal diagnostic: %v", err)
	}
	want := `{"severity":"error","summary":"plain failure"}`
	if string(encoded) != want {
		t.Errorf("JSON = %s, want %s", encoded, want)
	}
}
