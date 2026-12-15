package importer_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/importer"
)

// audit runs one Audit against a repository document and the seeded fakes.
func audit(t *testing.T, ports *testPorts, hcl string) importer.Report {
	t.Helper()
	report, err := importer.Audit(context.Background(), testConfig(t), testRepo(t, hcl), ports.ports(), importer.Options{})
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	return report
}

// encode renders a report as the single JSON document of the CLI.
func encode(t *testing.T, report importer.Report) string {
	t.Helper()
	body, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	return string(body)
}

const bucketHCL = `
resource "aws_s3_bucket" "site" {
  bucket = "www.example.com"
}
`

func TestAuditMatchesADeclaredBucketWithHighConfidence(t *testing.T) {
	ports := newTestPorts()
	seedBucket(ports.bucket)
	ports.resetCalls()

	report := audit(t, ports, bucketHCL)
	if len(report.Resources) != 1 {
		t.Fatalf("resources = %+v, want the declared bucket", report.Resources)
	}
	got := report.Resources[0]
	if got.Address != "aws_s3_bucket.site" || got.ResourceType != "aws_s3_bucket" {
		t.Errorf("address/type = %q/%q, want aws_s3_bucket.site/aws_s3_bucket", got.Address, got.ResourceType)
	}
	if got.ImportID != bucketName || got.Match != importer.MatchUnique || got.Confidence != importer.ConfidenceHigh {
		t.Errorf("import id/match/confidence = %q/%q/%q, want www.example.com/unique/high", got.ImportID, got.Match, got.Confidence)
	}
	if got.NeedsReview {
		t.Error("needs_review = true, want false for a unique identity match")
	}
	if !slices.Equal(got.Evidence, []string{"bucket=" + bucketName}) {
		t.Errorf("evidence = %v, want [bucket=%s]", got.Evidence, bucketName)
	}
	if mutating := ports.mutatingCalls(); len(mutating) != 0 {
		t.Errorf("the audit issued mutating AWS calls: %v", mutating)
	}
	if report.Summary != (importer.Summary{Targets: 1, Matched: 1}) {
		t.Errorf("summary = %+v, want one target and one match", report.Summary)
	}
}

func TestAuditReportsALiveBucketWithoutDeclarationAsUnmapped(t *testing.T) {
	ports := newTestPorts()
	ports.bucket.SeedBucket("orphan.example.com", testRegion)

	report := audit(t, ports, bucketHCL)
	if len(report.Resources) != 0 {
		t.Errorf("resources = %+v, want no guessed address", report.Resources)
	}
	if len(report.Unmapped) != 1 || report.Unmapped[0].Identity != "orphan.example.com" {
		t.Errorf("unmapped = %+v, want the undeclared bucket", report.Unmapped)
	}
}

func TestAuditReportsNonImportableTypesWithTheirDeclaredAddress(t *testing.T) {
	ports := newTestPorts()
	report := audit(t, ports, `
resource "random_id" "suffix" {
  byte_length = 4
}
`)
	if len(report.NotImportable) != 1 {
		t.Fatalf("not_importable = %+v, want the random_id entry", report.NotImportable)
	}
	entry := report.NotImportable[0]
	if entry.Type != "random_id" || entry.Address != "random_id.suffix" || entry.Action != importer.ActionFreeze {
		t.Errorf("not_importable entry = %+v, want random_id.suffix frozen", entry)
	}
	if entry.Reason == "" {
		t.Error("not_importable reason is empty")
	}
}

func TestAuditReportsUnsupportedProviderTypesAndExplainsManualImport(t *testing.T) {
	ports := newTestPorts()
	report := audit(t, ports, `
resource "grafana_dashboard" "site" {}
`)
	if len(report.UnsupportedTypes) != 1 {
		t.Fatalf("unsupported_types = %+v, want the grafana dashboard", report.UnsupportedTypes)
	}
	entry := report.UnsupportedTypes[0]
	if entry.Provider != "grafana" || entry.Type != "grafana_dashboard" || entry.LiveCount != -1 {
		t.Errorf("unsupported entry = %+v, want provider grafana and live_count -1", entry)
	}
	found := false
	for _, action := range report.NextActions {
		if strings.Contains(action, "grafana_dashboard") && strings.Contains(action, "manually") {
			found = true
		}
	}
	if !found {
		t.Errorf("next_actions = %v, want an action explaining the manual import", report.NextActions)
	}
}

func TestAuditJSONIsByteIdenticalAcrossRuns(t *testing.T) {
	ports := newTestPorts()
	seedBucket(ports.bucket)
	ports.discovery.Queues = []string{queueURL}
	ports.iam.SetError("ListRoles", awsapi.ErrAccessDenied)
	hcl := bucketHCL + `
resource "aws_iam_role" "plan" {
  name = "tofuops-plan"
}
resource "aws_sqs_queue" "site" {
  name = "site"
}
resource "random_id" "suffix" {
  byte_length = 4
}
`
	first := encode(t, audit(t, ports, hcl))
	second := encode(t, audit(t, ports, hcl))
	if first != second {
		t.Fatalf("two runs produced different JSON:\nfirst:  %s\nsecond: %s", first, second)
	}
}

func TestAuditMarksAPartialRunWhenADiscoveryServiceFails(t *testing.T) {
	ports := newTestPorts()
	ports.iam.SetError("ListRoles", awsapi.ErrAccessDenied)

	report := audit(t, ports, `
resource "aws_iam_role" "plan" {
  name = "tofuops-plan"
}
`)
	if !report.Partial {
		t.Error("partial = false, want true when a discovery service fails")
	}
	if len(report.Errors) != 1 {
		t.Fatalf("errors = %+v, want one entry", report.Errors)
	}
	entry := report.Errors[0]
	if entry.Service != importer.ServiceIAM || entry.Action != "ListRoles" || !strings.Contains(entry.Message, "access denied") {
		t.Errorf("error = %+v, want service iam, action ListRoles and the denial message", entry)
	}
	if err := json.Unmarshal([]byte(encode(t, report)), &map[string]any{}); err != nil {
		t.Errorf("the partial report is not valid JSON: %v", err)
	}
}

func TestAuditExcludesResourcesAlreadyTrackedInTheStateObject(t *testing.T) {
	ports := newTestPorts()
	seedBucket(ports.bucket)
	cfg := testConfig(t)
	stateBody := `{"version":4,"resources":[{"type":"aws_s3_bucket","name":"site","instances":[{"index_key":null,"attributes":{}}]}]}`
	ports.bucket.SeedObject(cfg.Bucket(), cfg.StateKey("dev"), []byte(stateBody))

	report := audit(t, ports, bucketHCL)
	if len(report.Resources) != 0 {
		t.Errorf("resources = %+v, want the state-tracked bucket excluded", report.Resources)
	}
	if len(report.AlreadyInState) != 1 {
		t.Fatalf("already_in_state = %+v, want the tracked address", report.AlreadyInState)
	}
	if report.AlreadyInState[0].Address != "aws_s3_bucket.site" || report.AlreadyInState[0].Identity != bucketName {
		t.Errorf("already_in_state entry = %+v, want the tracked address and its live id", report.AlreadyInState[0])
	}
}

func TestAuditTreatsAMissingStateObjectAsEmptyState(t *testing.T) {
	ports := newTestPorts()
	seedBucket(ports.bucket)

	report := audit(t, ports, bucketHCL)
	if len(report.AlreadyInState) != 0 || len(report.Resources) != 1 {
		t.Errorf("resources/already_in_state = %+v/%+v, want the bucket unmatched against an empty state",
			report.Resources, report.AlreadyInState)
	}
}

func TestAuditOrdersNextActionsByImpact(t *testing.T) {
	ports := newTestPorts()
	ports.bucket.SeedBucket("orphan.example.com", testRegion)
	ports.discovery.CloudFrontFunctions = []string{"a", "b"}
	report := audit(t, ports, `
resource "aws_cloudfront_function" "site" {
  name = "a"
}
resource "aws_cloudfront_function" "copy" {
  name = "a"
}
resource "grafana_dashboard" "site" {}
resource "random_id" "suffix" {
  byte_length = 4
}
`)
	if len(report.NextActions) < 5 {
		t.Fatalf("next_actions = %v, want the review, unmapped, unsupported and not-importable actions", report.NextActions)
	}
	order := []string{"review the candidate", "review the candidate", "unmapped", "no discovery adapter", "freeze"}
	for index, fragment := range order {
		if !strings.Contains(report.NextActions[index], fragment) {
			t.Errorf("next_actions[%d] = %q, want %q", index, report.NextActions[index], fragment)
		}
	}
}

func TestAuditJSONCarriesEveryDocumentField(t *testing.T) {
	ports := newTestPorts()
	ports.bucket.SeedBucket("orphan.example.com", testRegion)
	report := audit(t, ports, bucketHCL+`
resource "grafana_dashboard" "site" {}
resource "random_id" "suffix" {
  byte_length = 4
}
`)
	var document map[string]any
	if err := json.Unmarshal([]byte(encode(t, report)), &document); err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	for _, field := range []string{
		"schema_version", "project", "account", "region", "partial", "errors", "resources",
		"already_in_state", "unmapped", "missing", "unsupported_types", "not_importable",
		"next_actions", "summary",
	} {
		if _, ok := document[field]; !ok {
			t.Errorf("the JSON document is missing %q", field)
		}
	}
	summary, ok := document["summary"].(map[string]any)
	if !ok {
		t.Fatalf("summary is not an object: %v", document["summary"])
	}
	for _, field := range []string{"targets", "matched", "needs_review", "unmapped", "missing"} {
		if _, exists := summary[field]; !exists {
			t.Errorf("summary is missing %q", field)
		}
	}
	for _, field := range []string{"errors", "resources", "already_in_state", "unmapped", "missing", "unsupported_types", "not_importable", "next_actions"} {
		if _, ok := document[field].([]any); !ok {
			t.Errorf("field %q is not a JSON array: %v", field, document[field])
		}
	}
	if version, _ := document["schema_version"].(float64); version != 1 {
		t.Errorf("schema_version = %v, want 1", document["schema_version"])
	}
}

func TestRenderTextGroupsEveryListAndTheSummary(t *testing.T) {
	ports := newTestPorts()
	seedBucket(ports.bucket)
	ports.bucket.SeedBucket("orphan.example.com", testRegion)
	report := audit(t, ports, bucketHCL+`
resource "grafana_dashboard" "site" {}
resource "random_id" "suffix" {
  byte_length = 4
}
`)
	text := importer.RenderText(report)
	for _, want := range []string{
		"matched:", "aws_s3_bucket.site -> www.example.com", "unmapped:",
		"unsupported types:", "not importable:", "next actions:",
		"summary: 1 targets, 1 matched, 0 needs review, 1 unmapped, 0 missing",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text output is missing %q:\n%s", want, text)
		}
	}
}

func TestAuditRejectsAnUnconfiguredEnvironment(t *testing.T) {
	ports := newTestPorts()
	_, err := importer.Audit(context.Background(), testConfig(t), testRepo(t, bucketHCL), ports.ports(), importer.Options{Env: "staging"})
	if err == nil {
		t.Fatal("Audit with an unconfigured --env succeeded, want a usage error")
	}
	if !strings.Contains(err.Error(), "staging") {
		t.Errorf("error = %v, want it to name the unconfigured environment", err)
	}
}
