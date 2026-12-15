package backend

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

const testKMSKeyARN = "arn:aws:kms:us-east-1:454334563305:key/1b2c3d4e-0000-0000-0000-000000000000"

func TestDesiredEncryptionIsAES256WithTheBucketKeyByDefault(t *testing.T) {
	cfg := setupConfig(t, "")

	got, err := DesiredEncryption(cfg, "")

	if err != nil {
		t.Fatalf("DesiredEncryption: %v", err)
	}
	want := awsapi.Encryption{Algorithm: awsapi.EncryptionAES256, BucketKeyEnabled: true}
	if got != want {
		t.Errorf("encryption = %+v, want %+v", got, want)
	}
}

func TestDesiredEncryptionUsesTheEnvKMSKeyWhenSSEIsKMS(t *testing.T) {
	cfg := setupConfig(t, awsapi.EncryptionKMS)

	got, err := DesiredEncryption(cfg, testKMSKeyARN)

	if err != nil {
		t.Fatalf("DesiredEncryption: %v", err)
	}
	want := awsapi.Encryption{Algorithm: awsapi.EncryptionKMS, KMSKeyID: testKMSKeyARN, BucketKeyEnabled: true}
	if got != want {
		t.Errorf("encryption = %+v, want %+v", got, want)
	}
}

func TestDesiredEncryptionNamesTheMissingKMSKey(t *testing.T) {
	cfg := setupConfig(t, awsapi.EncryptionKMS)

	_, err := DesiredEncryption(cfg, "")

	if err == nil {
		t.Fatal("DesiredEncryption succeeded without a KMS key, want an error")
	}
	var coded *exitcode.Error
	if !errors.As(err, &coded) || coded.Code != exitcode.Usage {
		t.Fatalf("error = %v, want a usage error (exit 2)", err)
	}
	if !strings.Contains(err.Error(), "state_kms_key_arn") || !strings.Contains(err.Error(), "KMS key ARN") {
		t.Errorf("error = %q, want it to name the missing key", err)
	}
}

func TestLifecycleRulesExpireNoncurrentVersionsAndAbortUploads(t *testing.T) {
	cfg := setupConfig(t, "")

	got := LifecycleRules(cfg)

	want := awsapi.LifecycleRules{AbortIncompleteMultipartUploadDays: 7, ExpireNoncurrentVersionDays: 90}
	if got != want {
		t.Errorf("lifecycle = %+v, want %+v", got, want)
	}
}

func TestTagsMarkTheBucketAsManagedByTofuops(t *testing.T) {
	cfg := setupConfig(t, "")

	got := Tags(cfg)

	want := map[string]string{"managed-by": "tofuops", "project": "linia", "component": "opentofu-state"}
	if !maps.Equal(got, want) {
		t.Errorf("tags = %v, want %v", got, want)
	}
}

func TestMergeTagsKeepsForeignTagsAndOverwritesManagedOnes(t *testing.T) {
	existing := map[string]string{"owner": "team-a", "managed-by": "someone-else", "project": "other"}
	desired := map[string]string{"managed-by": "tofuops", "project": "linia", "component": "opentofu-state"}

	got := MergeTags(existing, desired)

	want := map[string]string{
		"owner":      "team-a",
		"managed-by": "tofuops",
		"project":    "linia",
		"component":  "opentofu-state",
	}
	if !maps.Equal(got, want) {
		t.Errorf("merged tags = %v, want %v", got, want)
	}
	if existing["managed-by"] != "someone-else" {
		t.Error("MergeTags changed the map it was given")
	}
}

func TestDesiredOwnershipDisablesACLs(t *testing.T) {
	want := awsapi.OwnershipControls{ObjectOwnership: awsapi.OwnershipBucketOwnerEnforced}

	if got := DesiredOwnership(); got != want {
		t.Errorf("ownership = %+v, want %+v", got, want)
	}
}

func TestDesiredPublicAccessBlockBlocksEveryPublicAccess(t *testing.T) {
	want := awsapi.PublicAccessBlock{
		BlockPublicACLs:       true,
		IgnorePublicACLs:      true,
		BlockPublicPolicy:     true,
		RestrictPublicBuckets: true,
	}

	if got := DesiredPublicAccessBlock(); got != want {
		t.Errorf("public access block = %+v, want %+v", got, want)
	}
}
