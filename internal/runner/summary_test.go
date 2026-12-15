package runner

import (
	"slices"
	"testing"
)

// summaryFixture is a "tofu show -json" document with one resource of every
// action kind a plan can carry.
const summaryFixture = `{
  "format_version": "1.2",
  "terraform_version": "1.9.0",
  "resource_changes": [
    {"address": "aws_s3_bucket.added", "change": {"actions": ["create"]}},
    {"address": "aws_s3_bucket.changed", "change": {"actions": ["update"]}},
    {"address": "aws_instance.gone", "change": {"actions": ["delete"]}},
    {"address": "aws_instance.replaced", "change": {"actions": ["delete", "create"]}},
    {"address": "aws_s3_bucket.recrated", "change": {"actions": ["create", "delete"]}},
    {"address": "aws_s3_bucket.same", "change": {"actions": ["no-op"]}}
  ]
}`

func TestParseSummaryCountsEveryChangeKind(t *testing.T) {
	summary, err := ParseSummary([]byte(summaryFixture))
	if err != nil {
		t.Fatalf("ParseSummary: %v", err)
	}

	if summary.Add != 1 || summary.Change != 1 || summary.Destroy != 1 || summary.Replace != 2 {
		t.Errorf("counts = add %d, change %d, destroy %d, replace %d; want 1, 1, 1, 2",
			summary.Add, summary.Change, summary.Destroy, summary.Replace)
	}
	wantDestroyed := []string{"aws_instance.gone", "aws_instance.replaced", "aws_s3_bucket.recrated"}
	if !slices.Equal(summary.Destroyed, wantDestroyed) {
		t.Errorf("Destroyed = %v, want %v", summary.Destroyed, wantDestroyed)
	}
	wantChanged := []string{
		"aws_s3_bucket.added",
		"aws_s3_bucket.changed",
		"aws_instance.gone",
		"aws_instance.replaced",
		"aws_s3_bucket.recrated",
	}
	if !slices.Equal(summary.ResourcesChanged, wantChanged) {
		t.Errorf("ResourcesChanged = %v, want %v", summary.ResourcesChanged, wantChanged)
	}
	if !summary.Destructive() {
		t.Error("Destructive() = false, want true for a plan with a delete")
	}
}

func TestParseSummaryOfAnEmptyPlanHasNoChanges(t *testing.T) {
	summary, err := ParseSummary([]byte(`{"format_version":"1.2","resource_changes":[{"address":"aws_s3_bucket.same","change":{"actions":["no-op"]}}]}`))
	if err != nil {
		t.Fatalf("ParseSummary: %v", err)
	}

	if summary.Destructive() || summary.Add != 0 || summary.Change != 0 || summary.Destroy != 0 || summary.Replace != 0 {
		t.Errorf("summary = %+v, want no changes", summary)
	}
	if summary.Destroyed == nil || summary.ResourcesChanged == nil {
		t.Errorf("summary slices = %v/%v, want empty slices rather than nil", summary.Destroyed, summary.ResourcesChanged)
	}
}

func TestParseSummaryRejectsAMalformedDocument(t *testing.T) {
	if _, err := ParseSummary([]byte("not json")); err == nil {
		t.Fatal("ParseSummary succeeded, want an error")
	}
}

// planTextFixture is a "tofu plan" human output with one resource of every
// action kind, a data source read and the summary line.
const planTextFixture = `aws_instance.same: Refreshing state... [id=i-123]

OpenTofu will perform the following actions:

  # aws_s3_bucket.added will be created
  + resource "aws_s3_bucket" "added" {
    }

  # aws_s3_bucket.changed will be updated in-place
  ~ resource "aws_s3_bucket" "changed" {
    }

  # aws_instance.gone will be destroyed
  - resource "aws_instance" "gone" {
    }

  # aws_instance.replaced must be replaced
-/+ resource "aws_instance" "replaced" {
    }

  # aws_instance.tainted is tainted, so must be replaced
-/+ resource "aws_instance" "tainted" {
    }

  # data.aws_ami.ubuntu will be read during apply
 <= data "aws_ami" "ubuntu" {
    }

Plan: 1 to add, 1 to change, 1 to destroy.
`

func TestParsePlanTextExtractsPerResourceActionsAndCounts(t *testing.T) {
	summary := ParsePlanText([]byte(planTextFixture))

	if summary.Add != 1 || summary.Change != 1 || summary.Destroy != 1 || summary.Replace != 2 {
		t.Errorf("counts = add %d, change %d, destroy %d, replace %d; want 1, 1, 1, 2",
			summary.Add, summary.Change, summary.Destroy, summary.Replace)
	}
	if !summary.Drift {
		t.Error("Drift = false, want true for a plan with changes")
	}
	want := []ResourceChange{
		{Address: "aws_s3_bucket.added", Actions: []string{"create"}},
		{Address: "aws_s3_bucket.changed", Actions: []string{"update"}},
		{Address: "aws_instance.gone", Actions: []string{"delete"}},
		{Address: "aws_instance.replaced", Actions: []string{"replace"}},
		{Address: "aws_instance.tainted", Actions: []string{"replace"}},
	}
	if len(summary.Resources) != len(want) {
		t.Fatalf("Resources = %+v, want %+v", summary.Resources, want)
	}
	for index, resource := range summary.Resources {
		if resource.Address != want[index].Address || !slices.Equal(resource.Actions, want[index].Actions) {
			t.Errorf("Resources[%d] = %+v, want %+v", index, resource, want[index])
		}
	}
}

func TestParsePlanTextOfNoChangesHasNoResources(t *testing.T) {
	summary := ParsePlanText([]byte("No changes. Your infrastructure matches the configuration.\n"))

	if summary.Drift || summary.Add != 0 || summary.Change != 0 || summary.Destroy != 0 || summary.Replace != 0 {
		t.Errorf("summary = %+v, want no changes", summary)
	}
	if summary.Resources == nil || summary.Destroyed == nil || summary.ResourcesChanged == nil {
		t.Errorf("summary slices = %v/%v/%v, want empty slices rather than nil",
			summary.Resources, summary.Destroyed, summary.ResourcesChanged)
	}
}

func TestParseSummaryRecordsNormalizedResourceActions(t *testing.T) {
	summary, err := ParseSummary([]byte(summaryFixture))
	if err != nil {
		t.Fatalf("ParseSummary: %v", err)
	}

	want := []ResourceChange{
		{Address: "aws_s3_bucket.added", Actions: []string{"create"}},
		{Address: "aws_s3_bucket.changed", Actions: []string{"update"}},
		{Address: "aws_instance.gone", Actions: []string{"delete"}},
		{Address: "aws_instance.replaced", Actions: []string{"replace"}},
		{Address: "aws_s3_bucket.recrated", Actions: []string{"replace"}},
	}
	if len(summary.Resources) != len(want) {
		t.Fatalf("Resources = %+v, want %+v", summary.Resources, want)
	}
	for index, resource := range summary.Resources {
		if resource.Address != want[index].Address || !slices.Equal(resource.Actions, want[index].Actions) {
			t.Errorf("Resources[%d] = %+v, want %+v", index, resource, want[index])
		}
	}
}

// TestParsePlanTextKeepsAddressesWithSpaces pins the finding that a for_each
// string key containing a space must still be counted and reported.
func TestParsePlanTextKeepsAddressesWithSpaces(t *testing.T) {
	input := "# aws_route53_record.records[\"mail server\"] will be created\n"
	summary := ParsePlanText([]byte(input))

	if summary.Add != 1 {
		t.Errorf("Add = %d, want 1", summary.Add)
	}
	if len(summary.Resources) != 1 {
		t.Fatalf("Resources = %v, want the one changed address", summary.Resources)
	}
	if got := summary.Resources[0].Address; got != `aws_route53_record.records["mail server"]` {
		t.Errorf("Address = %q", got)
	}
}
