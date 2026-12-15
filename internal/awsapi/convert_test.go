package awsapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	dynamotypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func httpStatusError(status int, err error) error {
	return &smithyhttp.ResponseError{
		Response: &smithyhttp.Response{Response: &http.Response{StatusCode: status}},
		Err:      err,
	}
}

func TestPutObjectInputSetsExplicitServerSideEncryption(t *testing.T) {
	encrypted := putObjectInput("bucket", "key", []byte("body"), PutOptions{ServerSideEncryption: EncryptionAES256})
	if encrypted.ServerSideEncryption != s3types.ServerSideEncryptionAes256 {
		t.Errorf("ServerSideEncryption = %q, want %q", encrypted.ServerSideEncryption, s3types.ServerSideEncryptionAes256)
	}
	plain := putObjectInput("bucket", "key", []byte("body"), PutOptions{})
	if plain.ServerSideEncryption != "" {
		t.Errorf("ServerSideEncryption = %q, want empty when the option is unset", plain.ServerSideEncryption)
	}
}

func TestTranslateErrorMapsKnownCodesToSentinels(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
	}{
		{"s3 no such bucket", &smithy.GenericAPIError{Code: "NoSuchBucket", Message: "The specified bucket does not exist"}, ErrNotFound},
		{"s3 typed no such bucket", &s3types.NoSuchBucket{Message: aws.String("gone")}, ErrNotFound},
		{"s3 no such key", &smithy.GenericAPIError{Code: "NoSuchKey", Message: "The specified key does not exist."}, ErrNotFound},
		{"s3 no such tag set", &smithy.GenericAPIError{Code: "NoSuchTagSet", Message: "The TagSet does not exist"}, ErrNotFound},
		{"s3 no lifecycle", &smithy.GenericAPIError{Code: "NoSuchLifecycleConfiguration", Message: "no lifecycle"}, ErrNotFound},
		{"s3 no public access block", &smithy.GenericAPIError{Code: "NoSuchPublicAccessBlockConfiguration", Message: "none"}, ErrNotFound},
		{"s3 no bucket policy", &smithy.GenericAPIError{Code: "NoSuchBucketPolicy", Message: "The bucket policy does not exist"}, ErrNotFound},
		{"s3 no ownership controls", &smithy.GenericAPIError{Code: "OwnershipControlsNotFoundError", Message: "none"}, ErrNotFound},
		{"s3 no encryption", &smithy.GenericAPIError{Code: "ServerSideEncryptionConfigurationNotFoundError", Message: "none"}, ErrNotFound},
		{"s3 access denied", &smithy.GenericAPIError{Code: "AccessDenied", Message: "Access Denied"}, ErrAccessDenied},
		{"s3 bucket already owned", &s3types.BucketAlreadyOwnedByYou{Message: aws.String("yours")}, ErrAlreadyExists},
		{"s3 bucket already exists", &s3types.BucketAlreadyExists{Message: aws.String("taken")}, ErrAlreadyExists},
		{"s3 precondition failed", &smithy.GenericAPIError{Code: "PreconditionFailed", Message: "condition failed"}, ErrPreconditionFailed},
		{"s3 conditional request conflict", &smithy.GenericAPIError{Code: "ConditionalRequestConflict", Message: "conflict"}, ErrPreconditionFailed},
		{"s3 bucket not empty", &smithy.GenericAPIError{Code: "BucketNotEmpty", Message: "not empty"}, ErrConflict},
		{"iam no such entity", &smithy.GenericAPIError{Code: "NoSuchEntity", Message: "cannot be found"}, ErrNotFound},
		{"iam entity already exists", &smithy.GenericAPIError{Code: "EntityAlreadyExists", Message: "already exists"}, ErrAlreadyExists},
		{"kms not found", &smithy.GenericAPIError{Code: "NotFoundException", Message: "key does not exist"}, ErrNotFound},
		{"kms already exists", &smithy.GenericAPIError{Code: "AlreadyExistsException", Message: "alias exists"}, ErrAlreadyExists},
		{"kms malformed policy invalid principals", &smithy.GenericAPIError{Code: "MalformedPolicyDocumentException", Message: "Policy contains a statement with one or more invalid principals"}, ErrPrincipalPropagation},
		{"dynamo conditional check", &smithy.GenericAPIError{Code: "ConditionalCheckFailedException", Message: "conflict"}, ErrConflict},
		{"dynamo table in use", &smithy.GenericAPIError{Code: "ResourceInUseException", Message: "exists"}, ErrAlreadyExists},
		{"ssm parameter not found", &smithy.GenericAPIError{Code: "ParameterNotFound", Message: "not found"}, ErrNotFound},
		{"ssm parameter already exists", &smithy.GenericAPIError{Code: "ParameterAlreadyExists", Message: "exists"}, ErrAlreadyExists},
		{"secret not found", &smithy.GenericAPIError{Code: "ResourceNotFoundException", Message: "not found"}, ErrNotFound},
		{"http 404 without code", httpStatusError(http.StatusNotFound, &smithy.GenericAPIError{Message: "Not Found"}), ErrNotFound},
		{"http 403 without code", httpStatusError(http.StatusForbidden, &smithy.GenericAPIError{Message: "Forbidden"}), ErrAccessDenied},
		{"http 412 without code", httpStatusError(http.StatusPreconditionFailed, &smithy.GenericAPIError{Message: "precondition"}), ErrPreconditionFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := translateError(tc.err)
			if !errors.Is(got, tc.want) {
				t.Fatalf("translateError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestTranslateErrorHidesSDKTypesBehindSentinels(t *testing.T) {
	got := translateError(&smithy.GenericAPIError{Code: "AccessDenied", Message: "Access Denied"})
	var apiErr smithy.APIError
	if errors.As(got, &apiErr) {
		t.Fatalf("translateError kept the SDK error %T reachable: %v", apiErr, got)
	}
	if !strings.Contains(got.Error(), "AccessDenied") {
		t.Errorf("translated error %q does not name the AWS error code", got)
	}
}

func TestTranslateErrorKeepsKMSInvalidStateMessage(t *testing.T) {
	cause := &smithy.GenericAPIError{
		Code:    "KMSInvalidStateException",
		Message: "arn:aws:kms:us-east-1:111122223333:key/key-1 is pending deletion",
	}
	got := translateError(cause)
	if got == nil {
		t.Fatal("translateError returned nil for a KMSInvalidStateException")
	}
	if !strings.Contains(got.Error(), "is pending deletion") {
		t.Errorf("error %q lost the KMS message", got)
	}
	for _, sentinel := range []error{ErrNotFound, ErrAccessDenied, ErrConflict, ErrPreconditionFailed, ErrAlreadyExists} {
		if errors.Is(got, sentinel) {
			t.Errorf("KMSInvalidStateException must not map to %v", sentinel)
		}
	}
	var apiErr smithy.APIError
	if !errors.As(got, &apiErr) {
		t.Errorf("KMSInvalidStateException must stay wrapped: %v", got)
	}
}

func TestTranslateErrorKeepsOtherMalformedPolicyErrors(t *testing.T) {
	got := translateError(&smithy.GenericAPIError{
		Code:    "MalformedPolicyDocumentException",
		Message: "Policy contains a statement with an invalid Sid",
	})
	if errors.Is(got, ErrPrincipalPropagation) {
		t.Fatalf("translateError mapped an unrelated malformed policy to ErrPrincipalPropagation: %v", got)
	}
	if !strings.Contains(got.Error(), "invalid Sid") {
		t.Errorf("error %q lost the KMS message", got)
	}
}

func TestTranslateErrorReturnsNilForNil(t *testing.T) {
	if got := translateError(nil); got != nil {
		t.Errorf("translateError(nil) = %v, want nil", got)
	}
}

func TestTranslateErrorKeepsContextCancellation(t *testing.T) {
	if got := translateError(context.Canceled); !errors.Is(got, context.Canceled) {
		t.Errorf("translateError(context.Canceled) = %v, want context.Canceled", got)
	}
}

func TestObjectMetaFromSDK(t *testing.T) {
	modified := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	meta := objectMetaFromSDK(aws.String("v3"), aws.String(`"etag-3"`), aws.Int64(128), aws.Time(modified))
	if meta.VersionID != "v3" || meta.ETag != `"etag-3"` || meta.Size != 128 || !meta.LastModified.Equal(modified) {
		t.Errorf("objectMetaFromSDK = %+v, want every field filled", meta)
	}
	if empty := objectMetaFromSDK(nil, nil, nil, nil); empty != (ObjectMeta{}) {
		t.Errorf("objectMetaFromSDK with nil fields = %+v, want the zero value", empty)
	}
}

func TestObjectVersionsFromSDKMarksDeleteMarkers(t *testing.T) {
	modified := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	got := objectVersionsFromSDK(
		[]s3types.ObjectVersion{{
			Key: aws.String("state.tfstate"), VersionId: aws.String("v2"), ETag: aws.String("e2"),
			Size: aws.Int64(9), IsLatest: aws.Bool(true), LastModified: aws.Time(modified),
		}},
		[]s3types.DeleteMarkerEntry{{
			Key: aws.String("state.tfstate"), VersionId: aws.String("v1"),
			IsLatest: aws.Bool(false), LastModified: aws.Time(modified),
		}},
	)
	if len(got) != 2 {
		t.Fatalf("objectVersionsFromSDK returned %d versions, want 2", len(got))
	}
	if got[0].Key != "state.tfstate" || got[0].VersionID != "v2" || !got[0].IsLatest || got[0].DeleteMarker || got[0].Size != 9 {
		t.Errorf("version[0] = %+v, want the live latest version", got[0])
	}
	if got[1].VersionID != "v1" || !got[1].DeleteMarker || got[1].IsLatest {
		t.Errorf("version[1] = %+v, want a non-latest delete marker", got[1])
	}
}

func TestLifecycleRulesRoundTrip(t *testing.T) {
	rules := LifecycleRules{Prefix: "states/", AbortIncompleteMultipartUploadDays: 7, ExpireNoncurrentVersionDays: 30}
	sdk := lifecycleToSDK(rules)
	if len(sdk) != 2 {
		t.Fatalf("lifecycleToSDK produced %d rules, want 2", len(sdk))
	}
	for _, rule := range sdk {
		if rule.Status != s3types.ExpirationStatusEnabled {
			t.Errorf("rule status = %q, want Enabled", rule.Status)
		}
		if rule.Filter == nil || aws.ToString(rule.Filter.Prefix) != "states/" {
			t.Errorf("rule filter = %+v, want the prefix states/", rule.Filter)
		}
	}
	if got := lifecycleFromSDK(sdk); got != rules {
		t.Errorf("lifecycleFromSDK round trip = %+v, want %+v", got, rules)
	}
	if got := lifecycleFromSDK(nil); got != (LifecycleRules{}) {
		t.Errorf("lifecycleFromSDK(nil) = %+v, want the zero value", got)
	}
	if got := lifecycleToSDK(LifecycleRules{}); got != nil {
		t.Errorf("lifecycleToSDK of an empty model = %v, want nil", got)
	}
}

func TestEncryptionRoundTrip(t *testing.T) {
	enc := Encryption{Algorithm: EncryptionKMS, KMSKeyID: "arn:aws:kms:us-east-1:111122223333:key/key-1", BucketKeyEnabled: true}
	sdk := encryptionToSDK(enc)
	if len(sdk.Rules) != 1 || sdk.Rules[0].BucketKeyEnabled == nil || !*sdk.Rules[0].BucketKeyEnabled {
		t.Fatalf("encryptionToSDK = %+v, want one rule with bucket keys enabled", sdk)
	}
	if got := encryptionFromSDK(sdk); got != enc {
		t.Errorf("encryptionFromSDK round trip = %+v, want %+v", got, enc)
	}
	if got := encryptionFromSDK(nil); got != (Encryption{}) {
		t.Errorf("encryptionFromSDK(nil) = %+v, want the zero value", got)
	}
}

func TestVersioningConversion(t *testing.T) {
	if got := versioningFromSDK(nil); got != VersioningUnset {
		t.Errorf("versioningFromSDK(nil) = %q, want unset", got)
	}
	enabled := &s3types.VersioningConfiguration{Status: s3types.BucketVersioningStatusEnabled}
	if got := versioningFromSDK(enabled); got != VersioningEnabled {
		t.Errorf("versioningFromSDK(Enabled) = %q, want Enabled", got)
	}
	suspended := &s3types.VersioningConfiguration{Status: s3types.BucketVersioningStatusSuspended}
	if got := versioningFromSDK(suspended); got != VersioningSuspended {
		t.Errorf("versioningFromSDK(Suspended) = %q, want Suspended", got)
	}
	if got := versioningToSDK(VersioningSuspended); got.Status != s3types.BucketVersioningStatusSuspended {
		t.Errorf("versioningToSDK(Suspended).Status = %q", got.Status)
	}
	if got := versioningToSDK(VersioningUnset); got.Status != "" {
		t.Errorf("versioningToSDK(unset).Status = %q, want empty", got.Status)
	}
}

func TestPublicAccessBlockAndOwnershipRoundTrip(t *testing.T) {
	block := PublicAccessBlock{BlockPublicACLs: true, IgnorePublicACLs: true, BlockPublicPolicy: true, RestrictPublicBuckets: true}
	if got := publicAccessBlockFromSDK(publicAccessBlockToSDK(block)); got != block {
		t.Errorf("public access block round trip = %+v, want %+v", got, block)
	}
	if got := publicAccessBlockFromSDK(nil); got != (PublicAccessBlock{}) {
		t.Errorf("publicAccessBlockFromSDK(nil) = %+v, want the zero value", got)
	}
	ownership := OwnershipControls{ObjectOwnership: OwnershipBucketOwnerEnforced}
	if got := ownershipControlsFromSDK(ownershipControlsToSDK(ownership)); got != ownership {
		t.Errorf("ownership round trip = %+v, want %+v", got, ownership)
	}
	if got := ownershipControlsFromSDK(nil); got != (OwnershipControls{}) {
		t.Errorf("ownershipControlsFromSDK(nil) = %+v, want the zero value", got)
	}
}

func TestBucketTagsConversion(t *testing.T) {
	tags := map[string]string{"env": "prod", "managed-by": "tofuops"}
	sdk := bucketTagsToSDK(tags)
	if len(sdk) != 2 || aws.ToString(sdk[0].Key) != "env" || aws.ToString(sdk[1].Key) != "managed-by" {
		t.Fatalf("bucketTagsToSDK = %+v, want the keys sorted", sdk)
	}
	if got := bucketTagsFromSDK(sdk); len(got) != 2 || got["env"] != "prod" || got["managed-by"] != "tofuops" {
		t.Errorf("bucketTagsFromSDK round trip = %+v, want %+v", got, tags)
	}
	if got := bucketTagsFromSDK(nil); len(got) != 0 {
		t.Errorf("bucketTagsFromSDK(nil) = %+v, want an empty map", got)
	}
}

func TestKeyMetadataFromSDK(t *testing.T) {
	key := keyMetadataFromSDK(&kmstypes.KeyMetadata{
		KeyId: aws.String("key-1"), Arn: aws.String("arn:aws:kms:us-east-1:111122223333:key/key-1"),
		Description: aws.String("tofuops state"), KeySpec: kmstypes.KeySpecSymmetricDefault, Enabled: true,
		KeyState: kmstypes.KeyStateEnabled,
	})
	if key.KeyID != "key-1" || key.ARN == "" {
		t.Fatalf("keyMetadataFromSDK = %+v, want an id and an ARN", key)
	}
	if key.Description != "tofuops state" || key.Spec != KeySpecSymmetricDefault || !key.Enabled || key.KeyState != "Enabled" {
		t.Errorf("keyMetadataFromSDK = %+v, want the description, spec, enabled flag and state", key)
	}
}

func TestRoleFromSDK(t *testing.T) {
	role := roleFromSDK(&iamtypes.Role{
		RoleName: aws.String("tofuops-plan"), Arn: aws.String("arn:aws:iam::111122223333:role/tofuops-plan"),
		RoleId: aws.String("AROA123"), Description: aws.String("plan role"),
		AssumeRolePolicyDocument: aws.String("{}"),
		PermissionsBoundary:      &iamtypes.AttachedPermissionsBoundary{PermissionsBoundaryArn: aws.String("arn:aws:iam::111122223333:policy/boundary")},
		Tags:                     []iamtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if role.Name != "tofuops-plan" || role.ARN == "" || role.ID != "AROA123" {
		t.Fatalf("roleFromSDK = %+v, want the name, ARN and ID", role)
	}
	if role.Description != "plan role" || role.AssumeRolePolicy != "{}" {
		t.Errorf("roleFromSDK = %+v, want the description and trust policy", role)
	}
	if role.PermissionsBoundary != "arn:aws:iam::111122223333:policy/boundary" || role.Tags["env"] != "prod" {
		t.Errorf("roleFromSDK lost the boundary or the tags: %+v", role)
	}
}

func TestTableFromSDK(t *testing.T) {
	table := tableFromSDK(&dynamotypes.TableDescription{
		TableName: aws.String("tofuops-locks"), TableArn: aws.String("arn:aws:dynamodb:us-east-1:111122223333:table/tofuops-locks"),
		TableStatus: dynamotypes.TableStatusActive, DeletionProtectionEnabled: aws.Bool(true),
		AttributeDefinitions: []dynamotypes.AttributeDefinition{{
			AttributeName: aws.String("LockID"), AttributeType: dynamotypes.ScalarAttributeTypeS,
		}},
		KeySchema:      []dynamotypes.KeySchemaElement{{AttributeName: aws.String("LockID"), KeyType: dynamotypes.KeyTypeHash}},
		SSEDescription: &dynamotypes.SSEDescription{KMSMasterKeyArn: aws.String("arn:aws:kms:us-east-1:111122223333:key/key-1")},
	})
	if table.Name != "tofuops-locks" || table.ARN == "" || table.Status != "ACTIVE" {
		t.Fatalf("tableFromSDK = %+v, want the name, ARN and status", table)
	}
	if !table.DeletionProtection || table.KeyName != "LockID" || table.KeyType != "S" {
		t.Errorf("tableFromSDK = %+v, want deletion protection and the key schema", table)
	}
	if table.KMSKeyARN != "arn:aws:kms:us-east-1:111122223333:key/key-1" {
		t.Errorf("tableFromSDK lost the KMS key: %+v", table)
	}
}

func TestPITREnabledFromSDK(t *testing.T) {
	enabled := &dynamotypes.ContinuousBackupsDescription{
		PointInTimeRecoveryDescription: &dynamotypes.PointInTimeRecoveryDescription{
			PointInTimeRecoveryStatus: dynamotypes.PointInTimeRecoveryStatusEnabled,
		},
	}
	if !pitrEnabledFromSDK(enabled) {
		t.Error("pitrEnabledFromSDK(enabled) = false, want true")
	}
	disabled := &dynamotypes.ContinuousBackupsDescription{
		PointInTimeRecoveryDescription: &dynamotypes.PointInTimeRecoveryDescription{
			PointInTimeRecoveryStatus: dynamotypes.PointInTimeRecoveryStatusDisabled,
		},
	}
	if pitrEnabledFromSDK(disabled) || pitrEnabledFromSDK(nil) {
		t.Error("pitrEnabledFromSDK(disabled/nil) = true, want false")
	}
}

func TestSecretConversions(t *testing.T) {
	secret := secretFromSDK(aws.String("arn:secret"), aws.String("tofuops/prod"), aws.String("state key"))
	if secret.ARN != "arn:secret" || secret.Name != "tofuops/prod" || secret.Description != "state key" {
		t.Errorf("secretFromSDK = %+v", secret)
	}
	value := secretValueFromSDK(aws.String("arn:secret"), aws.String("tofuops/prod"), aws.String("version-1"), aws.String("s3cr3t"))
	if value.ARN != "arn:secret" || value.Name != "tofuops/prod" || value.VersionID != "version-1" || value.Value != "s3cr3t" {
		t.Errorf("secretValueFromSDK = %+v", value)
	}
}

func TestRoleFromSDKUnescapesTheTrustPolicy(t *testing.T) {
	role := roleFromSDK(&iamtypes.Role{
		RoleName:                 aws.String("tofuops-plan"),
		AssumeRolePolicyDocument: aws.String("%7B%22Version%22%3A%222012-10-17%22%7D"),
	})

	if role.AssumeRolePolicy != `{"Version":"2012-10-17"}` {
		t.Errorf("AssumeRolePolicy = %q, want the decoded document", role.AssumeRolePolicy)
	}
}

func TestUnequalPlusSurvivesPathUnescape(t *testing.T) {
	encoded := "%7B%22Statement%22%3A%5B%7B%22Condition%22%3A%7B%22a%2Bb%22%3A%221%22%7D%7D%5D%7D"

	if got := unescapeIAMDocument(encoded); !strings.Contains(got, "a+b") {
		t.Errorf("unescapeIAMDocument = %q, want the literal + kept", got)
	}
}
