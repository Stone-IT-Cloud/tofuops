package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/importer"
)

const cliImportConfigDoc = `schema_version: 1
project: linia
account_id: "` + setupAccount + `"
region: ` + setupRegion + `
state:
  prefix: tofuops
envs: [dev]
github:
  org: Stone-IT-Cloud
  repo: linia
`

const cliImportBucketHCL = `
resource "aws_s3_bucket" "site" {
  bucket = "www.example.com"
}
`

// fakeImportClients holds the inline fakes of the import commands.
type fakeImportClients struct {
	bucket    *fakes.FakeBucket
	kms       *fakes.FakeKMS
	iam       *fakes.FakeIAM
	dynamo    *fakes.FakeDynamo
	ssm       *fakes.FakeSSM
	secrets   *fakes.FakeSecretsManager
	discovery *fakes.FakeDiscovery
}

func newFakeImportClients() *fakeImportClients {
	return &fakeImportClients{
		bucket:    &fakes.FakeBucket{},
		kms:       &fakes.FakeKMS{Account: setupAccount, Region: setupRegion},
		iam:       &fakes.FakeIAM{Account: setupAccount},
		dynamo:    &fakes.FakeDynamo{Account: setupAccount, Region: setupRegion},
		ssm:       &fakes.FakeSSM{},
		secrets:   &fakes.FakeSecretsManager{Account: setupAccount, Region: setupRegion},
		discovery: &fakes.FakeDiscovery{},
	}
}

func (f *fakeImportClients) Bucket() awsapi.BucketAPI                 { return f.bucket }
func (f *fakeImportClients) KMS() awsapi.KMSAPI                       { return f.kms }
func (f *fakeImportClients) IAM() awsapi.IAMAPI                       { return f.iam }
func (f *fakeImportClients) Dynamo() awsapi.DynamoAPI                 { return f.dynamo }
func (f *fakeImportClients) SSM() awsapi.SSMAPI                       { return f.ssm }
func (f *fakeImportClients) SecretsManager() awsapi.SecretsManagerAPI { return f.secrets }
func (f *fakeImportClients) Discovery() awsapi.DiscoveryAPI           { return f.discovery }

func (f *fakeImportClients) mutatingCalls() []string {
	var calls []string
	for _, group := range [][]string{
		f.bucket.MutatingCalls(), f.kms.MutatingCalls(), f.iam.MutatingCalls(),
		f.dynamo.MutatingCalls(), f.ssm.MutatingCalls(), f.secrets.MutatingCalls(),
		f.discovery.MutatingCalls(),
	} {
		calls = append(calls, group...)
	}
	return calls
}

func (f *fakeImportClients) resetCalls() {
	f.bucket.Reset()
	f.kms.Reset()
	f.iam.Reset()
	f.dynamo.Reset()
	f.ssm.Reset()
	f.secrets.Reset()
	f.discovery.Reset()
}

// importCLIFixture is one temporary repository with its config and fakes.
type importCLIFixture struct {
	root       string
	configPath string
	clients    *fakeImportClients
}

// newImportCLIFixture writes hcl to <root>/tf/main.tf and the config to
// <root>/tofuops.yaml, then wires the fakes into the command seam.
func newImportCLIFixture(t *testing.T, hcl string) *importCLIFixture {
	t.Helper()
	root := t.TempDir()
	configPath := filepath.Join(root, "tofuops.yaml")
	mustWrite(t, configPath, cliImportConfigDoc)
	mustWrite(t, filepath.Join(root, "tf", "main.tf"), hcl)
	clients := newFakeImportClients()
	withFakeImportClients(t, clients)
	return &importCLIFixture{root: root, configPath: configPath, clients: clients}
}

// args returns the --config and --repo arguments of every import invocation.
func (f *importCLIFixture) args(extra ...string) []string {
	return append([]string{"--config", f.configPath, "--repo", f.root}, extra...)
}

// withFakeImportClients replaces the AWS client seam of the import commands.
func withFakeImportClients(t *testing.T, clients importClients) {
	t.Helper()
	previous := newImportClients
	newImportClients = func(context.Context, string) (importClients, error) { return clients, nil }
	t.Cleanup(func() { newImportClients = previous })
}

// importResource is one resources[] entry of the audit document.
type importResource struct {
	Address      string   `json:"address"`
	ResourceType string   `json:"resource_type"`
	ImportID     string   `json:"import_id"`
	Match        string   `json:"match"`
	Confidence   string   `json:"confidence"`
	Evidence     []string `json:"evidence"`
	NeedsReview  bool     `json:"needs_review"`
}

// importDocument is the decoded JSON document of "import audit --json".
type importDocument struct {
	SchemaVersion int `json:"schema_version"`
	Project       string
	Account       string
	Region        string
	Partial       bool
	Errors        []struct {
		Service string `json:"service"`
		Action  string `json:"action"`
		Message string `json:"message"`
	}
	Resources      []importResource
	AlreadyInState []map[string]any `json:"already_in_state"`
	Unmapped       []map[string]any `json:"unmapped"`
	Missing        []map[string]any `json:"missing"`
	Unsupported    []struct {
		Provider  string `json:"provider"`
		Type      string `json:"type"`
		LiveCount int    `json:"live_count"`
	} `json:"unsupported_types"`
	NotImportable []struct {
		Type    string `json:"type"`
		Address string `json:"address"`
		Action  string `json:"action"`
		Reason  string `json:"reason"`
	} `json:"not_importable"`
	NextActions []string `json:"next_actions"`
	Summary     struct {
		Targets     int `json:"targets"`
		Matched     int `json:"matched"`
		NeedsReview int `json:"needs_review"`
		Unmapped    int `json:"unmapped"`
		Missing     int `json:"missing"`
	}
}

// parseImportDocument decodes the single JSON document of stdout.
func parseImportDocument(t *testing.T, stdout string) importDocument {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(stdout))
	var document importDocument
	if err := decoder.Decode(&document); err != nil {
		t.Fatalf("stdout is not a JSON document: %v\n%s", err, stdout)
	}
	if decoder.More() {
		t.Fatalf("stdout carries more than one JSON document:\n%s", stdout)
	}
	return document
}

func TestImportAuditJSONMatchesADeclaredBucket(t *testing.T) {
	fixture := newImportCLIFixture(t, cliImportBucketHCL)
	fixture.clients.bucket.SeedBucket("www.example.com", setupRegion)
	fixture.clients.resetCalls()

	code, stdout, stderr := runCLI(t, append([]string{"import", "audit"}, fixture.args("--json")...)...)
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (stderr %s)", code, exitcode.OK, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	assertImportAuditDocument(t, parseImportDocument(t, stdout))
	if mutating := fixture.clients.mutatingCalls(); len(mutating) != 0 {
		t.Errorf("the audit issued mutating AWS calls: %v", mutating)
	}
}

// assertImportAuditDocument checks the header and the single matched bucket of
// the acceptance scenario.
func assertImportAuditDocument(t *testing.T, document importDocument) {
	t.Helper()
	if document.SchemaVersion != 1 || document.Project != "linia" || document.Account != setupAccount || document.Region != setupRegion {
		t.Errorf("header = %+v, want schema 1, project linia and the configured account and region", document)
	}
	if len(document.Resources) != 1 {
		t.Fatalf("resources = %+v, want one entry", document.Resources)
	}
	assertImportBucketResource(t, document.Resources[0])
}

// assertImportBucketResource checks the aws_s3_bucket.site entry.
func assertImportBucketResource(t *testing.T, resource importResource) {
	t.Helper()
	if resource.Address != "aws_s3_bucket.site" || resource.ResourceType != "aws_s3_bucket" {
		t.Errorf("address/type = %q/%q, want aws_s3_bucket.site", resource.Address, resource.ResourceType)
	}
	if resource.ImportID != "www.example.com" || resource.Match != importer.MatchUnique ||
		resource.Confidence != importer.ConfidenceHigh || resource.NeedsReview {
		t.Errorf("resource = %+v, want unique/high and needs_review false", resource)
	}
	if !slices.Equal(resource.Evidence, []string{"bucket=www.example.com"}) {
		t.Errorf("evidence = %v, want [bucket=www.example.com]", resource.Evidence)
	}
}

func TestImportAuditJSONReportsAnUnmappedBucketWithoutGuessing(t *testing.T) {
	fixture := newImportCLIFixture(t, cliImportBucketHCL)
	fixture.clients.bucket.SeedBucket("orphan.example.com", setupRegion)

	code, stdout, _ := runCLI(t, append([]string{"import", "audit"}, fixture.args("--json")...)...)
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d", code, exitcode.OK)
	}
	document := parseImportDocument(t, stdout)
	if len(document.Resources) != 0 {
		t.Errorf("resources = %+v, want no guessed address", document.Resources)
	}
	if len(document.Unmapped) != 1 || document.Unmapped[0]["identity"] != "orphan.example.com" {
		t.Errorf("unmapped = %+v, want the undeclared bucket", document.Unmapped)
	}
	if len(document.Missing) != 1 || document.Missing[0]["address"] != "aws_s3_bucket.site" {
		t.Errorf("missing = %+v, want the unmatched declaration", document.Missing)
	}
}

func TestImportAuditJSONFreezesANonImportableResource(t *testing.T) {
	fixture := newImportCLIFixture(t, `
resource "random_id" "suffix" {
  byte_length = 4
}
`)
	code, stdout, _ := runCLI(t, append([]string{"import", "audit"}, fixture.args("--json")...)...)
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d", code, exitcode.OK)
	}
	document := parseImportDocument(t, stdout)
	if len(document.NotImportable) != 1 {
		t.Fatalf("not_importable = %+v, want the random_id entry", document.NotImportable)
	}
	entry := document.NotImportable[0]
	if entry.Action != importer.ActionFreeze || entry.Address != "random_id.suffix" || entry.Type != "random_id" {
		t.Errorf("not_importable entry = %+v, want random_id.suffix frozen", entry)
	}
}

func TestImportAuditJSONReportsAnUnsupportedProviderType(t *testing.T) {
	fixture := newImportCLIFixture(t, `
resource "grafana_dashboard" "site" {}
`)
	code, stdout, _ := runCLI(t, append([]string{"import", "audit"}, fixture.args("--json")...)...)
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d", code, exitcode.OK)
	}
	document := parseImportDocument(t, stdout)
	if len(document.Unsupported) != 1 {
		t.Fatalf("unsupported_types = %+v, want the grafana dashboard", document.Unsupported)
	}
	if document.Unsupported[0].Provider != "grafana" || document.Unsupported[0].Type != "grafana_dashboard" {
		t.Errorf("unsupported entry = %+v, want provider grafana", document.Unsupported[0])
	}
	found := false
	for _, action := range document.NextActions {
		if strings.Contains(action, "grafana_dashboard") && strings.Contains(action, "manually") {
			found = true
		}
	}
	if !found {
		t.Errorf("next_actions = %v, want an action explaining the manual import", document.NextActions)
	}
}

func TestImportAuditJSONIsByteIdenticalAcrossRuns(t *testing.T) {
	fixture := newImportCLIFixture(t, cliImportBucketHCL+`
resource "aws_iam_role" "plan" {
  name = "tofuops-plan"
}
resource "random_id" "suffix" {
  byte_length = 4
}
`)
	fixture.clients.bucket.SeedBucket("www.example.com", setupRegion)
	fixture.clients.bucket.SeedBucket("orphan.example.com", setupRegion)

	_, first, _ := runCLI(t, append([]string{"import", "audit"}, fixture.args("--json")...)...)
	_, second, _ := runCLI(t, append([]string{"import", "audit"}, fixture.args("--json")...)...)
	if first != second {
		t.Fatalf("two runs differ:\nfirst:  %s\nsecond: %s", first, second)
	}
}

func TestImportAuditExitsFourOnAPartialDiscoveryWhileEmittingJSON(t *testing.T) {
	fixture := newImportCLIFixture(t, `
resource "aws_iam_role" "plan" {
  name = "tofuops-plan"
}
`)
	fixture.clients.iam.SetError("ListRoles", awsapi.ErrAccessDenied)

	code, stdout, _ := runCLI(t, append([]string{"import", "audit"}, fixture.args("--json")...)...)
	if code != exitcode.AWS {
		t.Fatalf("exit code = %d, want %d for a partial discovery", code, exitcode.AWS)
	}
	document := parseImportDocument(t, stdout)
	if !document.Partial {
		t.Error("partial = false, want true")
	}
	if len(document.Errors) != 1 || document.Errors[0].Service != importer.ServiceIAM || document.Errors[0].Action != "ListRoles" {
		t.Errorf("errors = %+v, want one IAM ListRoles failure", document.Errors)
	}
}

func TestImportAuditTextOutputPrintsTheSummary(t *testing.T) {
	fixture := newImportCLIFixture(t, cliImportBucketHCL)
	fixture.clients.bucket.SeedBucket("www.example.com", setupRegion)

	code, stdout, stderr := runCLI(t, append([]string{"import", "audit"}, fixture.args()...)...)
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (stderr %s)", code, exitcode.OK, stderr)
	}
	for _, want := range []string{"matched:", "aws_s3_bucket.site -> www.example.com", "summary: 1 targets, 1 matched"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("text output is missing %q:\n%s", want, stdout)
		}
	}
}

func TestImportAuditExitsTwoOnAConfigError(t *testing.T) {
	withFakeImportClients(t, newFakeImportClients())
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "tf", "main.tf"), cliImportBucketHCL)

	code, _, stderr := runCLI(t, "import", "audit", "--repo", root)
	if code != exitcode.Usage {
		t.Fatalf("exit code = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, "tofuops.yaml") {
		t.Errorf("stderr = %q, want it to name the missing configuration", stderr)
	}
}

func TestImportAuditDocumentCarriesEveryField(t *testing.T) {
	fixture := newImportCLIFixture(t, cliImportBucketHCL)
	fixture.clients.bucket.SeedBucket("orphan.example.com", setupRegion)

	_, stdout, _ := runCLI(t, append([]string{"import", "audit"}, fixture.args("--json")...)...)
	var document map[string]any
	if err := json.Unmarshal([]byte(stdout), &document); err != nil {
		t.Fatalf("stdout is not JSON: %v", err)
	}
	for _, field := range []string{
		"schema_version", "project", "account", "region", "partial", "errors", "resources",
		"already_in_state", "unmapped", "missing", "unsupported_types", "not_importable",
		"next_actions", "summary",
	} {
		if _, ok := document[field]; !ok {
			t.Errorf("the document is missing %q", field)
		}
	}
}

func TestImportAuditExcludesResourcesAlreadyInState(t *testing.T) {
	fixture := newImportCLIFixture(t, cliImportBucketHCL)
	fixture.clients.bucket.SeedBucket("www.example.com", setupRegion)
	stateBody := `{"version":4,"resources":[{"type":"aws_s3_bucket","name":"site","instances":[{}]}]}`
	fixture.clients.bucket.SeedObject("linia-tfstate-"+setupAccount, "tofuops/dev/terraform.tfstate", []byte(stateBody))

	code, stdout, _ := runCLI(t, append([]string{"import", "audit"}, fixture.args("--json", "--env", "dev")...)...)
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d", code, exitcode.OK)
	}
	document := parseImportDocument(t, stdout)
	if len(document.Resources) != 0 || len(document.AlreadyInState) != 1 {
		t.Errorf("resources/already_in_state = %+v/%+v, want the bucket excluded", document.Resources, document.AlreadyInState)
	}
}

func TestImportGeneratePrintsSortedImportBlocksAndWritesNoFile(t *testing.T) {
	fixture := newImportCLIFixture(t, cliImportBucketHCL+`
resource "aws_cloudfront_function" "site" {
  name = "a"
}
resource "aws_cloudfront_function" "copy" {
  name = "a"
}
`)
	fixture.clients.bucket.SeedBucket("www.example.com", setupRegion)
	fixture.clients.discovery.CloudFrontFunctions = []string{"a"}
	fixture.clients.resetCalls()

	code, stdout, stderr := runCLI(t, append([]string{"import", "generate"}, fixture.args()...)...)
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (stderr %s)", code, exitcode.OK, stderr)
	}
	want := strings.Join([]string{
		importer.BlocksHeader,
		"",
		"# REVIEW: aws_cloudfront_function.copy (candidate match needs review)",
		"# import {",
		"#   to = aws_cloudfront_function.copy",
		`#   id = "a"`,
		"# }",
		"",
		"# REVIEW: aws_cloudfront_function.site (candidate match needs review)",
		"# import {",
		"#   to = aws_cloudfront_function.site",
		`#   id = "a"`,
		"# }",
		"",
		"import {",
		"  to = aws_s3_bucket.site",
		`  id = "www.example.com"`,
		"}",
		"",
	}, "\n")
	if stdout != want {
		t.Errorf("stdout =\n%s\nwant:\n%s", stdout, want)
	}
	if strings.Contains(stdout, "identity") {
		t.Error("the generated blocks use the identity attribute")
	}
	if mutating := fixture.clients.mutatingCalls(); len(mutating) != 0 {
		t.Errorf("generate issued mutating AWS calls: %v", mutating)
	}
	entries, err := os.ReadDir(fixture.root)
	if err != nil {
		t.Fatalf("read repo root: %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tf") && entry.Name() != "tf" {
			t.Errorf("generate created %s without --write", entry.Name())
		}
	}
}

func TestImportGenerateJSONPrintsTheDocumentAndNoHCL(t *testing.T) {
	fixture := newImportCLIFixture(t, cliImportBucketHCL)
	fixture.clients.bucket.SeedBucket("www.example.com", setupRegion)

	code, stdout, _ := runCLI(t, append([]string{"import", "generate"}, fixture.args("--json")...)...)
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d", code, exitcode.OK)
	}
	var document struct {
		SchemaVersion int    `json:"schema_version"`
		Blocks        int    `json:"blocks"`
		ReviewBlocks  int    `json:"review_blocks"`
		WrittenPath   string `json:"written_path"`
		DryRun        bool   `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(stdout), &document); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if document.SchemaVersion != 1 || document.Blocks != 1 || document.ReviewBlocks != 0 ||
		document.WrittenPath != "" || !document.DryRun {
		t.Errorf("document = %+v, want one block, no review, no path and dry_run true", document)
	}
}

func TestImportGenerateWritesTheFileAndRefusesToOverwriteWithoutForce(t *testing.T) {
	fixture := newImportCLIFixture(t, cliImportBucketHCL)
	fixture.clients.bucket.SeedBucket("www.example.com", setupRegion)
	target := filepath.Join(fixture.root, "tf", "imports.tf")

	code, stdout, stderr := runCLI(t, append([]string{"import", "generate"}, fixture.args("--json", "--write", target)...)...)
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (stderr %s)", code, exitcode.OK, stderr)
	}
	var document struct {
		WrittenPath string `json:"written_path"`
		DryRun      bool   `json:"dry_run"`
		Blocks      int    `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(stdout), &document); err != nil {
		t.Fatalf("stdout is not JSON: %v", err)
	}
	if document.WrittenPath != target || document.DryRun || document.Blocks != 1 {
		t.Errorf("document = %+v, want written_path %s and dry_run false", document, target)
	}
	if !strings.Contains(stderr, target) {
		t.Errorf("stderr = %q, want it to report the written path", stderr)
	}
	body, err := os.ReadFile(target) //nolint:gosec // the test reads the file it asked the command to write.
	if err != nil {
		t.Fatalf("read the written file: %v", err)
	}
	if !strings.Contains(string(body), `id = "www.example.com"`) {
		t.Errorf("written file = %q, want the import block", body)
	}

	code, _, stderr = runCLI(t, append([]string{"import", "generate"}, fixture.args("--write", target)...)...)
	if code != exitcode.Usage {
		t.Fatalf("second --write exit code = %d, want %d", code, exitcode.Usage)
	}
	if !strings.Contains(stderr, "--force") {
		t.Errorf("stderr = %q, want it to point at --force", stderr)
	}

	code, _, _ = runCLI(t, append([]string{"import", "generate"}, fixture.args("--write", target, "--force")...)...)
	if code != exitcode.OK {
		t.Fatalf("--write --force exit code = %d, want %d", code, exitcode.OK)
	}
}

func TestImportCommandFlags(t *testing.T) {
	auditFlags := []string{"config", "env", "json", "repo"}
	if got := FlagNames("import audit"); !slices.Equal(got, auditFlags) {
		t.Errorf("FlagNames(import audit) = %v, want %v", got, auditFlags)
	}
	generateFlags := []string{"config", "force", "json", "repo", "write"}
	if got := FlagNames("import generate"); !slices.Equal(got, generateFlags) {
		t.Errorf("FlagNames(import generate) = %v, want %v", got, generateFlags)
	}
}
