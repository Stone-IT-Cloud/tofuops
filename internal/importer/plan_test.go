package importer_test

import (
	"slices"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/importer"
)

func TestBuildPlanExpandsLiteralForEachKeys(t *testing.T) {
	repo := testRepo(t, `
resource "aws_s3_bucket" "site" {
  for_each = toset(["a", "b"])
  bucket   = "site-${each.key}.example.com"
}
`)
	plan := importer.BuildPlan(repo)
	if len(plan.Targets) != 2 {
		t.Fatalf("targets = %+v, want two for_each instances", plan.Targets)
	}
	addresses := []string{plan.Targets[0].Address, plan.Targets[1].Address}
	if !slices.Equal(addresses, []string{`aws_s3_bucket.site["a"]`, `aws_s3_bucket.site["b"]`}) {
		t.Errorf("addresses = %v, want the two indexed addresses", addresses)
	}
	if got := plan.Targets[0].Attrs["bucket"]; got != "site-a.example.com" {
		t.Errorf("bucket attr of the first instance = %q, want site-a.example.com", got)
	}
	if got := plan.Targets[1].Attrs["bucket"]; got != "site-b.example.com" {
		t.Errorf("bucket attr of the second instance = %q, want site-b.example.com", got)
	}
}

func TestBuildPlanExpandsLiteralCount(t *testing.T) {
	repo := testRepo(t, `
resource "aws_s3_bucket" "site" {
  count  = 2
  bucket = "site-${count.index}.example.com"
}
`)
	plan := importer.BuildPlan(repo)
	if len(plan.Targets) != 2 {
		t.Fatalf("targets = %+v, want two count instances", plan.Targets)
	}
	if got := []string{plan.Targets[0].Address, plan.Targets[1].Address}; !slices.Equal(got, []string{"aws_s3_bucket.site[0]", "aws_s3_bucket.site[1]"}) {
		t.Errorf("addresses = %v, want the two count addresses", got)
	}
	if got := plan.Targets[0].Attrs["bucket"]; got != "site-0.example.com" {
		t.Errorf("bucket attr = %q, want site-0.example.com", got)
	}
}

func TestBuildPlanKeepsANonLiteralCountAsOneTarget(t *testing.T) {
	repo := testRepo(t, `
variable "n" { default = 2 }
resource "aws_s3_bucket" "site" {
  count  = var.n
  bucket = "site.example.com"
}
`)
	plan := importer.BuildPlan(repo)
	if len(plan.Targets) != 1 || plan.Targets[0].Address != "aws_s3_bucket.site" {
		t.Fatalf("targets = %+v, want one base target for a non-literal count", plan.Targets)
	}
}

func TestBuildPlanClassifiesUnsupportedAndNotImportableTypes(t *testing.T) {
	repo := testRepo(t, `
resource "grafana_dashboard" "site" {}
resource "aws_cloudformation_stack" "legacy" {}
resource "random_id" "suffix" {}
resource "random_password" "db" {}
resource "aws_acm_certificate_validation" "site" {}
resource "time_sleep" "wait" {}
resource "terraform_data" "guard" {}
resource "aws_s3_bucket" "site" { bucket = "www.example.com" }
`)
	plan := importer.BuildPlan(repo)
	if len(plan.Targets) != 1 || plan.Targets[0].Address != "aws_s3_bucket.site" {
		t.Fatalf("targets = %+v, want only the supported bucket", plan.Targets)
	}
	wantUnsupported := []importer.UnsupportedType{
		{Provider: "aws", Type: "aws_cloudformation_stack", LiveCount: -1},
		{Provider: "grafana", Type: "grafana_dashboard", LiveCount: -1},
	}
	if !slices.Equal(plan.Unsupported, wantUnsupported) {
		t.Errorf("unsupported = %+v, want %+v", plan.Unsupported, wantUnsupported)
	}
	actions := map[string]string{}
	wantAddresses := map[string]string{
		"random_id":                      "random_id.suffix",
		"random_password":                "random_password.db",
		"aws_acm_certificate_validation": "aws_acm_certificate_validation.site",
		"time_sleep":                     "time_sleep.wait",
		"terraform_data":                 "terraform_data.guard",
	}
	for _, entry := range plan.NotImportable {
		actions[entry.Type] = entry.Action
		if entry.Address != wantAddresses[entry.Type] {
			t.Errorf("not_importable address = %q, want the declared address %q", entry.Address, wantAddresses[entry.Type])
		}
	}
	wantActions := map[string]string{
		"random_id":                      importer.ActionFreeze,
		"random_password":                importer.ActionFreeze,
		"aws_acm_certificate_validation": importer.ActionSkip,
		"time_sleep":                     importer.ActionSkip,
		"terraform_data":                 importer.ActionSkip,
	}
	for resourceType, action := range wantActions {
		if actions[resourceType] != action {
			t.Errorf("not_importable action of %s = %q, want %q", resourceType, actions[resourceType], action)
		}
	}
}

func TestLookupReportsTheDocumentedImportIDRule(t *testing.T) {
	cases := map[string]string{
		"aws_s3_bucket":                     "bucket name",
		"aws_route53_record":                "<zone_id>_<name>_<type>[_<set_identifier>]",
		"aws_cloudwatch_log_metric_filter":  "<log_group>:<filter_name>",
		"aws_iam_role_policy_attachment":    "<role_name>/<policy_arn>",
		"aws_wafv2_web_acl":                 "<id>/<name>/<scope>",
		"aws_secretsmanager_secret_version": "secret ARN",
		"aws_apigatewayv2_route":            "<api_id>/<route_id>",
	}
	for resourceType, want := range cases {
		spec, ok := importer.Lookup(resourceType)
		if !ok {
			t.Errorf("Lookup(%q) is not supported", resourceType)
			continue
		}
		if spec.ImportID != want {
			t.Errorf("Lookup(%q).ImportID = %q, want %q", resourceType, spec.ImportID, want)
		}
		if spec.Discovery == "" || spec.Service == "" {
			t.Errorf("Lookup(%q) has no discovery call documented: %+v", resourceType, spec)
		}
	}
	if _, ok := importer.Lookup("grafana_dashboard"); ok {
		t.Error("Lookup(grafana_dashboard) reported a supported type")
	}
	if entry, ok := importer.LookupNonImportable("random_id"); !ok || entry.Action != importer.ActionFreeze {
		t.Errorf("LookupNonImportable(random_id) = %+v, %v; want a freeze action", entry, ok)
	}
}

func TestProviderIsTheTypePrefix(t *testing.T) {
	cases := map[string]string{
		"grafana_dashboard": "grafana",
		"aws_s3_bucket":     "aws",
		"local_file":        "local",
		"null_resource":     "null",
	}
	for resourceType, want := range cases {
		if got := importer.Provider(resourceType); got != want {
			t.Errorf("Provider(%q) = %q, want %q", resourceType, got, want)
		}
	}
}
