package backend

import (
	"maps"
	"regexp"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// Tags tofuops owns on the state bucket. Every other tag the operator set is
// preserved by MergeTags.
const (
	tagManagedBy = "managed-by"
	tagProject   = "project"
	tagComponent = "component"

	tagValueManagedBy = "tofuops"
	tagValueComponent = "opentofu-state"
)

// Day counts of the two managed lifecycle rules.
const (
	expireNoncurrentVersionDays = 90
	abortIncompleteUploadDays   = 7
)

// kmsKeyIdentifierPatterns accept the identifiers S3 accepts in a default
// encryption configuration: a key ARN, an alias ARN, a UUID key id or a
// multi-Region key id. Anything else, such as a scaffold placeholder, is refused.
var kmsKeyIdentifierPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^arn:aws[a-z-]*:kms:[a-z0-9-]+:[0-9]{12}:key/.+$`),
	regexp.MustCompile(`^arn:aws[a-z-]*:kms:[a-z0-9-]+:[0-9]{12}:alias/.+$`),
	regexp.MustCompile(`^[0-9a-fA-F-]{36}$`),
	regexp.MustCompile(`^mrk-[0-9a-f]{32}$`),
}

// validKMSKeyIdentifier reports whether id is a key ARN, an alias ARN, a UUID
// key id or a multi-Region key id.
func validKMSKeyIdentifier(id string) bool {
	for _, pattern := range kmsKeyIdentifierPatterns {
		if pattern.MatchString(id) {
			return true
		}
	}
	return false
}

// DesiredEncryption returns the default encryption of the state bucket: AES256
// with the bucket key, or aws:kms with the given KMS key identifier when
// state.sse asks for it. An identifier that is not a key ARN, an alias ARN or a
// key id is a configuration error (exit 2) naming the value.
func DesiredEncryption(cfg *config.Config, kmsKeyID string) (awsapi.Encryption, error) {
	if cfg.State.SSE == awsapi.EncryptionKMS {
		if !validKMSKeyIdentifier(kmsKeyID) {
			return awsapi.Encryption{}, exitcode.Usagef(
				"state.sse is %s but the KMS key identifier %q is not a key ARN, an alias ARN or a key id", awsapi.EncryptionKMS, kmsKeyID)
		}
		return awsapi.Encryption{Algorithm: awsapi.EncryptionKMS, KMSKeyID: kmsKeyID, BucketKeyEnabled: true}, nil
	}
	return awsapi.Encryption{Algorithm: awsapi.EncryptionAES256, BucketKeyEnabled: true}, nil
}

// LifecycleRules returns the lifecycle rules of the state bucket: expire
// noncurrent versions after 90 days and abort incomplete multipart uploads after
// 7 days, for every object (an empty prefix).
func LifecycleRules(_ *config.Config) awsapi.LifecycleRules {
	return awsapi.LifecycleRules{
		AbortIncompleteMultipartUploadDays: abortIncompleteUploadDays,
		ExpireNoncurrentVersionDays:        expireNoncurrentVersionDays,
	}
}

// Tags returns the tags tofuops puts on the state bucket.
func Tags(cfg *config.Config) map[string]string {
	return map[string]string{
		tagManagedBy: tagValueManagedBy,
		tagProject:   cfg.Project,
		tagComponent: tagValueComponent,
	}
}

// MergeTags copies existing and then overwrites the keys tofuops owns with
// desired, so a tag the operator added stays on the bucket untouched.
func MergeTags(existing, desired map[string]string) map[string]string {
	merged := make(map[string]string, len(existing)+len(desired))
	maps.Copy(merged, existing)
	maps.Copy(merged, desired)
	return merged
}

// DesiredOwnership returns the object ownership setting of the state bucket:
// BucketOwnerEnforced disables ACLs and makes the bucket owner own every object.
func DesiredOwnership() awsapi.OwnershipControls {
	return awsapi.OwnershipControls{ObjectOwnership: awsapi.OwnershipBucketOwnerEnforced}
}

// DesiredPublicAccessBlock returns the Block Public Access configuration of the
// state bucket: all four flags true.
func DesiredPublicAccessBlock() awsapi.PublicAccessBlock {
	return awsapi.PublicAccessBlock{
		BlockPublicACLs:       true,
		IgnorePublicACLs:      true,
		BlockPublicPolicy:     true,
		RestrictPublicBuckets: true,
	}
}
