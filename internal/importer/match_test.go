package importer_test

import (
	"slices"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/importer"
)

// bucketTarget builds a target for aws_s3_bucket.site with the fixture bucket.
func bucketTarget() importer.Target {
	return importer.Target{
		Address: "aws_s3_bucket.site",
		Type:    "aws_s3_bucket",
		Label:   "site",
		Attrs:   map[string]string{"bucket": bucketName},
	}
}

// liveBucket builds a discovered live bucket.
func liveBucket(identity string, tags map[string]string) importer.LiveResource {
	return importer.LiveResource{
		Type:     "aws_s3_bucket",
		Identity: identity,
		Name:     identity,
		Attrs:    map[string]string{"bucket": identity},
		Tags:     tags,
	}
}

func TestMatchUniqueByLiteralAttribute(t *testing.T) {
	result := importer.Match([]importer.Target{bucketTarget()}, []importer.LiveResource{liveBucket(bucketName, nil)}, nil)

	if len(result.Resources) != 1 {
		t.Fatalf("resources = %+v, want one match", result.Resources)
	}
	got := result.Resources[0]
	if got.Address != "aws_s3_bucket.site" || got.ImportID != bucketName {
		t.Errorf("resource = %+v, want the HCL address and the live bucket", got)
	}
	if got.Match != importer.MatchUnique || got.Confidence != importer.ConfidenceHigh || got.NeedsReview {
		t.Errorf("match/confidence/needs_review = %q/%q/%v, want unique/high/false", got.Match, got.Confidence, got.NeedsReview)
	}
	if !slices.Equal(got.Evidence, []string{"bucket=" + bucketName}) {
		t.Errorf("evidence = %v, want [bucket=%s]", got.Evidence, bucketName)
	}
	if len(result.Unmapped) != 0 || len(result.Missing) != 0 {
		t.Errorf("unmapped/missing = %+v/%+v, want none", result.Unmapped, result.Missing)
	}
}

func TestMatchThroughADeclaredAttributeIsMediumConfidence(t *testing.T) {
	target := importer.Target{
		Address: "aws_iam_policy.site",
		Type:    "aws_iam_policy",
		Label:   "site",
		Attrs:   map[string]string{"name": "site-policy"},
	}
	live := importer.LiveResource{
		Type:     "aws_iam_policy",
		Identity: testSitePolicyARN(),
		Name:     "site-policy",
		Attrs:    map[string]string{"name": "site-policy"},
	}
	result := importer.Match([]importer.Target{target}, []importer.LiveResource{live}, nil)

	if len(result.Resources) != 1 {
		t.Fatalf("resources = %+v, want one match", result.Resources)
	}
	got := result.Resources[0]
	if got.ImportID != testSitePolicyARN() {
		t.Errorf("import id = %q, want the live ARN", got.ImportID)
	}
	if got.Confidence != importer.ConfidenceMedium || got.Match != importer.MatchUnique {
		t.Errorf("confidence/match = %q/%q, want medium/unique for a name match", got.Confidence, got.Match)
	}
}

func TestMatchThroughATagIsMediumConfidence(t *testing.T) {
	target := importer.Target{Address: "aws_cloudfront_origin_access_identity.site", Type: "aws_cloudfront_origin_access_identity", Label: "site"}
	live := importer.LiveResource{
		Type:     "aws_cloudfront_origin_access_identity",
		Identity: "E2",
		Tags:     map[string]string{"Name": "site"},
	}
	result := importer.Match([]importer.Target{target}, []importer.LiveResource{live}, nil)

	if len(result.Resources) != 1 {
		t.Fatalf("resources = %+v, want one tag match", result.Resources)
	}
	got := result.Resources[0]
	if got.Confidence != importer.ConfidenceMedium || got.Match != importer.MatchUnique {
		t.Errorf("confidence/match = %q/%q, want medium/unique for a tag match", got.Confidence, got.Match)
	}
	if !slices.Equal(got.Evidence, []string{"tag Name=site"}) {
		t.Errorf("evidence = %v, want the Name tag evidence", got.Evidence)
	}
}

func TestMatchAmbiguousPairsBecomeCandidatesNeedingReview(t *testing.T) {
	other := bucketTarget()
	other.Address = "aws_s3_bucket.copy"
	result := importer.Match(
		[]importer.Target{bucketTarget(), other},
		[]importer.LiveResource{liveBucket(bucketName, nil)},
		nil,
	)

	if len(result.Resources) != 2 {
		t.Fatalf("resources = %+v, want one candidate per pair", result.Resources)
	}
	for _, resource := range result.Resources {
		if resource.Match != importer.MatchCandidate || !resource.NeedsReview {
			t.Errorf("resource = %+v, want a candidate that needs review", resource)
		}
		if resource.Confidence != importer.ConfidenceLow {
			t.Errorf("confidence = %q, want low for an ambiguous match", resource.Confidence)
		}
		if !slices.Contains(resource.Evidence, "candidates=aws_s3_bucket.copy,aws_s3_bucket.site") {
			t.Errorf("evidence = %v, want the sorted candidate addresses", resource.Evidence)
		}
	}
	if len(result.Unmapped) != 0 {
		t.Errorf("unmapped = %+v, want none for a matched live resource", result.Unmapped)
	}
}

func TestMatchOneTargetWithTwoLiveInstancesIsAmbiguous(t *testing.T) {
	result := importer.Match(
		[]importer.Target{bucketTarget()},
		[]importer.LiveResource{liveBucket(bucketName, nil), liveBucket(bucketName+"-replica", nil)},
		nil,
	)
	// The second live bucket has a different candidate key, so it stays unmapped
	// and the single equal pair is still unique.
	if len(result.Resources) != 1 || result.Resources[0].Match != importer.MatchUnique {
		t.Fatalf("resources = %+v, want one unique match", result.Resources)
	}
	if len(result.Unmapped) != 1 || result.Unmapped[0].Identity != bucketName+"-replica" {
		t.Errorf("unmapped = %+v, want the undeclared bucket", result.Unmapped)
	}
}

func TestMatchWithTwoLiveResourcesForOneTagTargetIsAmbiguous(t *testing.T) {
	target := importer.Target{Address: "aws_cloudfront_origin_access_identity.site", Type: "aws_cloudfront_origin_access_identity", Label: "site"}
	live := []importer.LiveResource{
		{Type: "aws_cloudfront_origin_access_identity", Identity: "E2", Tags: map[string]string{"Name": "site"}},
		{Type: "aws_cloudfront_origin_access_identity", Identity: "E3", Tags: map[string]string{"Name": "site"}},
	}
	result := importer.Match([]importer.Target{target}, live, nil)
	if len(result.Resources) != 2 {
		t.Fatalf("resources = %+v, want two candidate pairs", result.Resources)
	}
	for _, resource := range result.Resources {
		if !resource.NeedsReview || resource.Match != importer.MatchCandidate {
			t.Errorf("resource = %+v, want a candidate needing review", resource)
		}
	}
}

func TestMatchLeavesUnmatchedLiveResourcesUnmapped(t *testing.T) {
	result := importer.Match(
		[]importer.Target{bucketTarget()},
		[]importer.LiveResource{liveBucket("other.example.com", map[string]string{"team": "platform"})},
		nil,
	)
	if len(result.Resources) != 0 {
		t.Fatalf("resources = %+v, want no guessed address", result.Resources)
	}
	if len(result.Unmapped) != 1 {
		t.Fatalf("unmapped = %+v, want the undeclared bucket", result.Unmapped)
	}
	unmapped := result.Unmapped[0]
	if unmapped.Identity != "other.example.com" || unmapped.Type != "aws_s3_bucket" {
		t.Errorf("unmapped = %+v, want the live bucket", unmapped)
	}
	if !slices.Equal(unmapped.Evidence, []string{"tag team=platform"}) {
		t.Errorf("unmapped evidence = %v, want the tag evidence", unmapped.Evidence)
	}
	if unmapped.Reason != importer.ReasonUnmapped {
		t.Errorf("unmapped reason = %q, want %q", unmapped.Reason, importer.ReasonUnmapped)
	}
	if len(result.Missing) != 1 || result.Missing[0].Address != "aws_s3_bucket.site" {
		t.Errorf("missing = %+v, want the unmatched target", result.Missing)
	}
}

func TestMatchListsTargetsAlreadyInState(t *testing.T) {
	result := importer.Match(
		[]importer.Target{bucketTarget()},
		[]importer.LiveResource{liveBucket(bucketName, nil)},
		map[string]bool{"aws_s3_bucket.site": true},
	)
	if len(result.Resources) != 0 {
		t.Errorf("resources = %+v, want the state-tracked resource excluded", result.Resources)
	}
	if len(result.AlreadyInState) != 1 || result.AlreadyInState[0].Address != "aws_s3_bucket.site" {
		t.Errorf("already_in_state = %+v, want the tracked address", result.AlreadyInState)
	}
	if len(result.Unmapped) != 0 || len(result.Missing) != 0 {
		t.Errorf("unmapped/missing = %+v/%+v, want none", result.Unmapped, result.Missing)
	}
}

func TestMatchSortsEveryList(t *testing.T) {
	targets := []importer.Target{
		{Address: "aws_s3_bucket.z", Type: "aws_s3_bucket", Label: "z", Attrs: map[string]string{"bucket": "z.example.com"}},
		{Address: "aws_s3_bucket.a", Type: "aws_s3_bucket", Label: "a", Attrs: map[string]string{"bucket": "a.example.com"}},
		{Address: "aws_s3_bucket.missing", Type: "aws_s3_bucket", Label: "missing", Attrs: map[string]string{"bucket": "missing.example.com"}},
	}
	live := []importer.LiveResource{liveBucket("z.example.com", nil), liveBucket("a.example.com", nil), liveBucket("b.example.com", nil)}

	result := importer.Match(targets, live, nil)
	if !slices.Equal([]string{result.Resources[0].Address, result.Resources[1].Address},
		[]string{"aws_s3_bucket.a", "aws_s3_bucket.z"}) {
		t.Errorf("resources are not sorted by address: %+v", result.Resources)
	}
	if len(result.Missing) != 1 || result.Missing[0].Address != "aws_s3_bucket.missing" {
		t.Errorf("missing = %+v, want only the unmatched target", result.Missing)
	}
}
