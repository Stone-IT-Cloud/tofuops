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
