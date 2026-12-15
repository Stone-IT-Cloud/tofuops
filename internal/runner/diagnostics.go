package runner

import (
	"regexp"
	"strconv"
	"strings"
)

// Diagnostic is one OpenTofu diagnostic block parsed from the human output.
// Severity is "error" or "warning"; Summary is the first line after the
// severity and Detail carries the remaining prose and source excerpt lines.
// Resource, File and Line are set only when the block names a location.
type Diagnostic struct {
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
	Detail   string `json:"detail,omitempty"`
	Resource string `json:"resource,omitempty"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
}

// diagnosticWith matches the "with <address>," line of a diagnostic block.
var diagnosticWith = regexp.MustCompile(`^with (.+),$`)

// diagnosticOn matches the "on <file> line <N>, ..." location line.
var diagnosticOn = regexp.MustCompile(`^on (.+?) line (\d+)(?:,|$)`)

// ParseDiagnostics parses the boxed OpenTofu diagnostic blocks of output into
// emission order. A run without diagnostics yields an initialized empty slice
// so a JSON document always carries [] rather than null.
func ParseDiagnostics(output []byte) []Diagnostic {
	diagnostics := []Diagnostic{}
	inBlock := false
	var block []string
	for _, raw := range strings.Split(strings.ReplaceAll(string(output), "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		switch line {
		case "╷":
			inBlock = true
			block = nil
		case "╵":
			if inBlock {
				if diagnostic, ok := parseDiagnosticBlock(block); ok {
					diagnostics = append(diagnostics, diagnostic)
				}
			}
			inBlock = false
			block = nil
		default:
			if inBlock {
				block = append(block, line)
			}
		}
	}
	return diagnostics
}

// parseDiagnosticBlock parses the content lines of one ╷ … ╵ block.
func parseDiagnosticBlock(lines []string) (Diagnostic, bool) {
	var diagnostic Diagnostic
	var details []string
	for _, line := range lines {
		content, ok := diagnosticContent(line)
		if !ok {
			continue
		}
		if diagnostic.Severity == "" {
			if parsed := newDiagnostic(content); parsed != nil {
				diagnostic = *parsed
			}
			continue
		}
		if applyDiagnosticLocation(&diagnostic, content) {
			continue
		}
		if content != "" {
			details = append(details, content)
		}
	}
	if diagnostic.Severity == "" {
		return Diagnostic{}, false
	}
	diagnostic.Detail = strings.Join(details, "\n")
	return diagnostic, true
}

// diagnosticContent strips the box border of one content line.
func diagnosticContent(line string) (string, bool) {
	if !strings.HasPrefix(line, "│") {
		return "", false
	}
	return strings.TrimSpace(strings.TrimPrefix(line, "│")), true
}

// newDiagnostic builds a diagnostic from its severity line, or returns nil when
// the line is not an Error or Warning header.
func newDiagnostic(content string) *Diagnostic {
	if summary, ok := strings.CutPrefix(content, "Error:"); ok {
		return &Diagnostic{Severity: "error", Summary: strings.TrimSpace(summary)}
	}
	if summary, ok := strings.CutPrefix(content, "Warning:"); ok {
		return &Diagnostic{Severity: "warning", Summary: strings.TrimSpace(summary)}
	}
	return nil
}

// applyDiagnosticLocation records a "with" or "on" metadata line in d and
// reports whether content was such a line.
func applyDiagnosticLocation(d *Diagnostic, content string) bool {
	if matches := diagnosticWith.FindStringSubmatch(content); matches != nil {
		d.Resource = strings.TrimSpace(matches[1])
		return true
	}
	if matches := diagnosticOn.FindStringSubmatch(content); matches != nil {
		d.File = strings.TrimSpace(matches[1])
		if line, err := strconv.Atoi(matches[2]); err == nil {
			d.Line = line
		}
		return true
	}
	return false
}

// diagnosticSummaries returns the error summaries of output in emission order,
// or "" when there is no error diagnostic to report.
func diagnosticSummaries(output []byte) string {
	parts := make([]string, 0)
	for _, diagnostic := range ParseDiagnostics(output) {
		if diagnostic.Severity != "error" || diagnostic.Summary == "" {
			continue
		}
		parts = append(parts, "Error: "+diagnostic.Summary)
	}
	return strings.Join(parts, "; ")
}

// combinedOutput joins captured stdout and stderr so diagnostics from either
// stream are parsed in one pass.
func combinedOutput(stdout, stderr []byte) []byte {
	combined := make([]byte, 0, len(stdout)+len(stderr)+1)
	combined = append(combined, stdout...)
	combined = append(combined, '\n')
	return append(combined, stderr...)
}
