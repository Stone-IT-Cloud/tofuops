package importer_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/importer"
)

// mixedReport builds a report with one unique match and one candidate.
func mixedReport() importer.Report {
	return importer.Report{
		SchemaVersion: 1,
		Project:       "linia",
		Account:       testAccount,
		Region:        testRegion,
		Resources: []importer.Resource{
			{
				Address: "aws_s3_bucket.site", ResourceType: "aws_s3_bucket", ImportID: "www.example.com",
				Match: importer.MatchUnique, Confidence: importer.ConfidenceHigh,
				Evidence: []string{"bucket=www.example.com"},
			},
			{
				Address: "aws_iam_role.plan", ResourceType: "aws_iam_role", ImportID: "tofuops-plan",
				Match: importer.MatchCandidate, Confidence: importer.ConfidenceLow,
				Evidence: []string{"name=tofuops-plan", "candidates=aws_iam_role.plan,aws_iam_role.copy"}, NeedsReview: true,
			},
		},
	}
}

func TestRenderBlocksEmitsOneSortedBlockPerResource(t *testing.T) {
	report := mixedReport()
	report.Resources[0], report.Resources[1] = report.Resources[1], report.Resources[0]

	result := importer.RenderBlocks(report)
	want := strings.Join([]string{
		importer.BlocksHeader,
		"",
		"# REVIEW: aws_iam_role.plan (candidate match needs review)",
		"# import {",
		"#   to = aws_iam_role.plan",
		`#   id = "tofuops-plan"`,
		"# }",
		"",
		"import {",
		"  to = aws_s3_bucket.site",
		`  id = "www.example.com"`,
		"}",
		"",
	}, "\n")
	if result.Text != want {
		t.Errorf("blocks =\n%s\nwant:\n%s", result.Text, want)
	}
	if result.Blocks != 2 || result.ReviewBlocks != 1 {
		t.Errorf("blocks/review = %d/%d, want 2/1", result.Blocks, result.ReviewBlocks)
	}
	if strings.Contains(result.Text, "identity") {
		t.Error("the generated blocks use the identity attribute; OpenTofu up to 1.13 supports id only")
	}
}

func TestRenderBlocksIsDeterministic(t *testing.T) {
	first := importer.RenderBlocks(mixedReport())
	second := importer.RenderBlocks(mixedReport())
	if first != second {
		t.Errorf("two renders differ:\n%s\n%s", first.Text, second.Text)
	}
}

func TestRenderBlocksOfAnEmptyReportIsOnlyTheHeader(t *testing.T) {
	result := importer.RenderBlocks(importer.Report{SchemaVersion: 1})
	if strings.TrimSpace(result.Text) != importer.BlocksHeader {
		t.Errorf("blocks = %q, want only the header", result.Text)
	}
	if result.Blocks != 0 || result.ReviewBlocks != 0 {
		t.Errorf("blocks/review = %d/%d, want 0/0", result.Blocks, result.ReviewBlocks)
	}
}

func TestWriteBlocksRefusesToOverwriteWithoutForce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "imports.tf")
	if err := importer.WriteBlocks(path, "first\n", false); err != nil {
		t.Fatalf("WriteBlocks on a new file: %v", err)
	}
	if err := importer.WriteBlocks(path, "second\n", false); err == nil {
		t.Fatal("WriteBlocks over an existing file succeeded, want a usage error")
	} else if !strings.Contains(err.Error(), "--force") {
		t.Errorf("error = %v, want it to point at --force", err)
	}
	body, readErr := os.ReadFile(path) //nolint:gosec // the test reads the temp file it wrote.
	if readErr != nil || string(body) != "first\n" {
		t.Errorf("file body = %q, %v; want the first content untouched", body, readErr)
	}
	if err := importer.WriteBlocks(path, "second\n", true); err != nil {
		t.Fatalf("WriteBlocks with force: %v", err)
	}
	body, readErr = os.ReadFile(path) //nolint:gosec // the test reads the temp file it wrote.
	if readErr != nil || string(body) != "second\n" {
		t.Errorf("file body after force = %q, %v; want the overwritten content", body, readErr)
	}
}
