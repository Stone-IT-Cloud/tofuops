package backend

import (
	"strings"
	"testing"
)

const (
	testBucketARN        = "arn:aws:s3:::" + testBucket
	testBucketObjectsARN = testBucketARN + "/*"
	wantManagedStatement = `{"Sid":"TofuopsDenyInsecureTransport","Effect":"Deny","Principal":"*","Action":"s3:*","Resource":["arn:aws:s3:::linia-tfstate-454334563305","arn:aws:s3:::linia-tfstate-454334563305/*"],"Condition":{"Bool":{"aws:SecureTransport":"false"}}}`
	wantBucketPolicy     = `{"Version":"2012-10-17","Statement":[` + wantManagedStatement + `]}`
	foreignStatement     = `{"Sid":"CompanyAuditRead","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::linia-tfstate-454334563305/*"}`
	legacyStatement      = `{"Sid":"TofuopsLegacy","Effect":"Deny","Principal":"*","Action":"s3:*","Resource":"arn:aws:s3:::linia-tfstate-454334563305/*"}`
)

func TestBucketPolicyIsTheSingleManagedStatement(t *testing.T) {
	cfg := setupConfig(t, "")

	if got := BucketPolicy(testBucket, cfg); got != wantBucketPolicy {
		t.Errorf("BucketPolicy() = %s\nwant %s", got, wantBucketPolicy)
	}
}

func TestMergeBucketPolicyKeepsForeignStatementsAndReplacesManagedOnes(t *testing.T) {
	cfg := setupConfig(t, "")
	desired := BucketPolicy(testBucket, cfg)
	existing := `{"Version":"2012-10-17","Statement":[` + foreignStatement + `,` + legacyStatement + `]}`
	want := `{"Version":"2012-10-17","Statement":[` + foreignStatement + `,` + wantManagedStatement + `]}`

	merged, err := MergeBucketPolicy(existing, desired)

	if err != nil {
		t.Fatalf("MergeBucketPolicy: %v", err)
	}
	if merged != want {
		t.Errorf("merged policy = %s\nwant %s", merged, want)
	}
}

func TestMergeBucketPolicyAcceptsASingleStatementObject(t *testing.T) {
	existing := `{"Version":"2012-10-17","Statement":` + foreignStatement + `}`
	want := `{"Version":"2012-10-17","Statement":[` + foreignStatement + `,` + wantManagedStatement + `]}`

	merged, err := MergeBucketPolicy(existing, wantBucketPolicy)

	if err != nil {
		t.Fatalf("MergeBucketPolicy over a single statement object: %v", err)
	}
	if merged != want {
		t.Errorf("merged = %s\nwant %s", merged, want)
	}
}

func TestMergeBucketPolicyReturnsTheDesiredDocumentForAnEmptyPolicy(t *testing.T) {
	cfg := setupConfig(t, "")
	desired := BucketPolicy(testBucket, cfg)

	for _, existing := range []string{"", "   ", "\n"} {
		merged, err := MergeBucketPolicy(existing, desired)
		if err != nil {
			t.Errorf("existing %q: MergeBucketPolicy: %v", existing, err)
		}
		if merged != desired {
			t.Errorf("existing %q: merged = %s, want %s", existing, merged, desired)
		}
	}
}

func TestMergeBucketPolicyIsIdempotent(t *testing.T) {
	cfg := setupConfig(t, "")
	desired := BucketPolicy(testBucket, cfg)
	existing := `{"Version":"2012-10-17","Statement":[` + foreignStatement + `,` + legacyStatement + `]}`

	first, err := MergeBucketPolicy(existing, desired)
	if err != nil {
		t.Fatalf("first merge: %v", err)
	}
	second, err := MergeBucketPolicy(first, desired)
	if err != nil {
		t.Fatalf("second merge: %v", err)
	}
	if second != first {
		t.Errorf("second merge changed the document:\n%s\nwant %s", second, first)
	}
}

func TestMergeBucketPolicyRefusesAnUnparsableExistingPolicy(t *testing.T) {
	cfg := setupConfig(t, "")
	desired := BucketPolicy(testBucket, cfg)

	for _, existing := range []string{
		"not json at all",
		`{"Version":"2012-10-17","Statement":"oops"}`,
		`{"Version":"2012-10-17","Statement":[42]}`,
	} {
		merged, err := MergeBucketPolicy(existing, desired)
		if err == nil {
			t.Errorf("existing %q: merge succeeded with %s, want an error", existing, merged)
		}
	}
}

func TestMergeBucketPolicyRejectsAMalformedManagedStatement(t *testing.T) {
	if _, err := MergeBucketPolicy(`{"Version":"2012-10-17","Statement":[]}`, "not json"); err == nil {
		t.Error("MergeBucketPolicy accepted an unparsable desired document")
	}
}

func TestMergeBucketPolicyKeepsAStatementWithoutASid(t *testing.T) {
	cfg := setupConfig(t, "")
	desired := BucketPolicy(testBucket, cfg)
	anonymous := `{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::linia-tfstate-454334563305/*"}`
	existing := `{"Version":"2012-10-17","Statement":[` + anonymous + `]}`

	merged, err := MergeBucketPolicy(existing, desired)

	if err != nil {
		t.Fatalf("MergeBucketPolicy: %v", err)
	}
	if !strings.Contains(merged, anonymous) {
		t.Errorf("merged policy dropped the statement without a Sid: %s", merged)
	}
}
