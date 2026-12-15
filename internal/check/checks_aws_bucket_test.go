package check

import (
	"context"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

func TestAWS001AccountMismatch(t *testing.T) {
	fixture := newConvergedFixture(t)
	assertCheckPass(t, "AWS-001", &fixture.env)

	fixture.ports.sts.SeedIdentity(awsapi.Identity{Account: "999999999999", ARN: "arn:aws:iam::999999999999:user/ci"})
	finding := assertCheckFail(t, "AWS-001", &fixture.env, SeverityFail)
	if !contains(finding.Observed, "999999999999") || !contains(finding.Expected, testAccount) {
		t.Errorf("AWS-001 finding = %+v, want both accounts named", *finding)
	}
}

func TestAWS002AccountRootWarning(t *testing.T) {
	fixture := newConvergedFixture(t)
	assertCheckPass(t, "AWS-002", &fixture.env)

	fixture.ports.sts.SeedIdentity(awsapi.Identity{
		Account: testAccount,
		ARN:     "arn:aws:iam::" + testAccount + ":root",
	})
	assertCheckFail(t, "AWS-002", &fixture.env, SeverityWarn)
}

func TestBucketChecksPassOnAConvergedBackend(t *testing.T) {
	fixture := newConvergedFixture(t)
	for _, id := range []string{"BK-001", "BK-002", "BK-003", "BK-004", "BK-005", "BK-006", "BK-007", "BK-008"} {
		assertCheckPass(t, id, &fixture.env)
	}
}

func TestBK001BucketLocationMismatch(t *testing.T) {
	fixture := newConvergedFixture(t)
	fixture.ports.bucket.SeedBucket(testBucket, "eu-west-1")

	finding := assertCheckFail(t, "BK-001", &fixture.env, SeverityFail)
	if !contains(finding.Observed, "eu-west-1") {
		t.Errorf("BK-001 observed = %q, want the actual region", finding.Observed)
	}
}

func TestBK002VersioningSuspended(t *testing.T) {
	fixture := newConvergedFixture(t)
	fixture.ports.bucket.SeedVersioning(testBucket, awsapi.VersioningSuspended)

	finding := assertCheckFail(t, "BK-002", &fixture.env, SeverityFail)
	if !contains(finding.Observed, "Suspended") {
		t.Errorf("BK-002 observed = %q, want Suspended", finding.Observed)
	}
}

func TestBK003EncryptionMismatch(t *testing.T) {
	fixture := newConvergedFixture(t)
	fixture.ports.bucket.SeedEncryption(testBucket, awsapi.Encryption{
		Algorithm:        awsapi.EncryptionAES256,
		BucketKeyEnabled: false,
	})

	assertCheckFail(t, "BK-003", &fixture.env, SeverityFail)
}

func TestBK004PublicAccessBlockFlagFalse(t *testing.T) {
	fixture := newConvergedFixture(t)
	block := awsapi.PublicAccessBlock{
		BlockPublicACLs:       true,
		IgnorePublicACLs:      true,
		BlockPublicPolicy:     true,
		RestrictPublicBuckets: false,
	}
	fixture.ports.bucket.SeedPublicAccessBlock(testBucket, block)

	assertCheckFail(t, "BK-004", &fixture.env, SeverityFail)
}

func TestBK005OwnershipControlsMismatch(t *testing.T) {
	fixture := newConvergedFixture(t)
	fixture.ports.bucket.SeedOwnershipControls(testBucket, awsapi.OwnershipControls{
		ObjectOwnership: awsapi.OwnershipObjectWriter,
	})

	assertCheckFail(t, "BK-005", &fixture.env, SeverityFail)
}

func TestBK006BucketPolicyLacksManagedStatement(t *testing.T) {
	fixture := newConvergedFixture(t)
	fixture.ports.bucket.SeedPolicy(testBucket, `{"Version":"2012-10-17","Statement":[]}`)

	assertCheckFail(t, "BK-006", &fixture.env, SeverityFail)
}

func TestBK006BucketPolicyInAWSSerializedShape(t *testing.T) {
	fixture := newConvergedFixture(t)
	existing, err := fixture.ports.bucket.GetBucketPolicy(context.Background(), testBucket)
	if err != nil {
		t.Fatalf("GetBucketPolicy: %v", err)
	}
	fixture.ports.bucket.SeedPolicy(testBucket, awsRoundTripCheckPolicy(t, existing))
	fixture.ports.reset()

	assertCheckPass(t, "BK-006", &fixture.env)
}

func TestBK007LifecycleMissingRule(t *testing.T) {
	fixture := newConvergedFixture(t)
	fixture.ports.bucket.SeedLifecycle(testBucket, awsapi.LifecycleRules{
		AbortIncompleteMultipartUploadDays: 7,
		ExpireNoncurrentVersionDays:        30,
	})

	assertCheckFail(t, "BK-007", &fixture.env, SeverityFail)
}

func TestBK008BucketTagMissing(t *testing.T) {
	fixture := newConvergedFixture(t)
	fixture.ports.bucket.SeedTags(testBucket, map[string]string{
		"project":   testProject,
		"component": "opentofu-state",
	})

	finding := assertCheckFail(t, "BK-008", &fixture.env, SeverityWarn)
	if !contains(finding.Expected, "managed-by=tofuops") {
		t.Errorf("BK-008 expected = %q, want managed-by=tofuops", finding.Expected)
	}
}

func contains(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
