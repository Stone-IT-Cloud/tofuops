package awsapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	dynamotypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
)

// lifecycle rule IDs tofuops writes, so a later run recognises its own rules.
const (
	lifecycleAbortRuleID      = "tofuops-abort-incomplete-multipart-upload"
	lifecycleNoncurrentRuleID = "tofuops-expire-noncurrent-versions"
)

// sentinelCodes is the single owner of the mapping from AWS error codes to the
// shared sentinels. A code that is missing here stays an unexpected AWS error.
var sentinelCodes = map[string]error{
	"NoSuchBucket":                                   ErrNotFound,
	"NoSuchKey":                                      ErrNotFound,
	"NoSuchTagSet":                                   ErrNotFound,
	"NoSuchLifecycleConfiguration":                   ErrNotFound,
	"NoSuchPublicAccessBlockConfiguration":           ErrNotFound,
	"NoSuchBucketPolicy":                             ErrNotFound,
	"NoSuchWebsiteConfiguration":                     ErrNotFound,
	"NoSuchCORSConfiguration":                        ErrNotFound,
	"ReplicationConfigurationNotFoundError":          ErrNotFound,
	"ObjectLockConfigurationNotFoundError":           ErrNotFound,
	"NoSuchHostedZone":                               ErrNotFound,
	"QueueDoesNotExist":                              ErrNotFound,
	"RepositoryNotFoundException":                    ErrNotFound,
	"RepositoryPolicyNotFoundException":              ErrNotFound,
	"LifecyclePolicyNotFoundException":               ErrNotFound,
	"WAFNonexistentItemException":                    ErrNotFound,
	"NoSuchDistribution":                             ErrNotFound,
	"NoSuchCloudFrontOriginAccessIdentity":           ErrNotFound,
	"NoSuchOriginAccessControl":                      ErrNotFound,
	"NoSuchCachePolicy":                              ErrNotFound,
	"NoSuchFunctionExists":                           ErrNotFound,
	"ServerSideEncryptionConfigurationNotFoundError": ErrNotFound,
	"OwnershipControlsNotFoundError":                 ErrNotFound,
	"NoSuchEntity":                                   ErrNotFound,
	"NotFoundException":                              ErrNotFound,
	"ResourceNotFoundException":                      ErrNotFound,
	"ParameterNotFound":                              ErrNotFound,
	"NotFound":                                       ErrNotFound,
	"404":                                            ErrNotFound,
	"AccessDenied":                                   ErrAccessDenied,
	"AccessDeniedException":                          ErrAccessDenied,
	"Forbidden":                                      ErrAccessDenied,
	"403":                                            ErrAccessDenied,
	"BucketAlreadyExists":                            ErrAlreadyExists,
	"BucketAlreadyOwnedByYou":                        ErrAlreadyExists,
	"EntityAlreadyExists":                            ErrAlreadyExists,
	"AlreadyExistsException":                         ErrAlreadyExists,
	"ResourceAlreadyExistsException":                 ErrAlreadyExists,
	"ResourceInUseException":                         ErrAlreadyExists,
	"ParameterAlreadyExists":                         ErrAlreadyExists,
	"PreconditionFailed":                             ErrPreconditionFailed,
	"ConditionalRequestConflict":                     ErrPreconditionFailed,
	"412":                                            ErrPreconditionFailed,
	"BucketNotEmpty":                                 ErrConflict,
	"ConditionalCheckFailedException":                ErrConflict,
	"ConflictException":                              ErrConflict,
	"ConcurrentModification":                         ErrConflict,
}

// sentinelStatuses classifies the HTTP status of a response that carries no AWS
// error code, such as an S3 HeadObject 404.
var sentinelStatuses = map[int]error{
	http.StatusNotFound:           ErrNotFound,
	http.StatusForbidden:          ErrAccessDenied,
	http.StatusConflict:           ErrPreconditionFailed,
	http.StatusPreconditionFailed: ErrPreconditionFailed,
}

// translateError turns an AWS SDK failure into the shared vocabulary. A known
// failure wraps only its sentinel, so no SDK type stays reachable from the
// error chain; an unknown failure keeps the SDK error as its cause, which is
// how a KMSInvalidStateException keeps its message.
func translateError(err error) error {
	if err == nil {
		return nil
	}
	code, message := errorDetail(err)
	if sentinel, known := sentinelCodes[code]; known {
		return fmt.Errorf("%w: %s", sentinel, joinDetail(code, message))
	}
	if code == "MalformedPolicyDocumentException" && strings.Contains(strings.ToLower(message), "invalid principal") {
		return fmt.Errorf("%w: %s", ErrPrincipalPropagation, joinDetail(code, message))
	}
	if sentinel, known := sentinelStatuses[statusCode(err)]; known {
		return fmt.Errorf("%w: %s", sentinel, joinDetail(code, message))
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("aws error: %w", err)
}

// errorDetail returns the AWS error code and message when the chain carries an
// API error, and the plain error text otherwise.
func errorDetail(err error) (string, string) {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode(), apiErr.ErrorMessage()
	}
	return "", err.Error()
}

// statusCode returns the HTTP status AWS answered with, or 0 when the failure
// did not come from a response.
func statusCode(err error) int {
	var responseErr *smithyhttp.ResponseError
	if errors.As(err, &responseErr) {
		return responseErr.HTTPStatusCode()
	}
	return 0
}

// joinDetail renders the message of a translated failure, naming the AWS code
// when there is one.
func joinDetail(code, message string) string {
	switch {
	case code != "" && message != "":
		return code + ": " + message
	case message != "":
		return message
	default:
		return code
	}
}

// objectMetaFromSDK folds the SDK pointers of an object response into the value
// type.
func objectMetaFromSDK(versionID, etag *string, size *int64, modified *time.Time) ObjectMeta {
	return ObjectMeta{
		VersionID:    aws.ToString(versionID),
		ETag:         aws.ToString(etag),
		Size:         aws.ToInt64(size),
		LastModified: aws.ToTime(modified),
	}
}

// objectVersionsFromSDK returns the live versions first and the delete markers
// after them, the way S3 lists a bucket.
func objectVersionsFromSDK(versions []s3types.ObjectVersion, markers []s3types.DeleteMarkerEntry) []ObjectVersion {
	out := make([]ObjectVersion, 0, len(versions)+len(markers))
	for _, version := range versions {
		out = append(out, ObjectVersion{
			Key:          aws.ToString(version.Key),
			VersionID:    aws.ToString(version.VersionId),
			ETag:         aws.ToString(version.ETag),
			Size:         aws.ToInt64(version.Size),
			IsLatest:     aws.ToBool(version.IsLatest),
			LastModified: aws.ToTime(version.LastModified),
		})
	}
	for _, marker := range markers {
		out = append(out, ObjectVersion{
			Key:          aws.ToString(marker.Key),
			VersionID:    aws.ToString(marker.VersionId),
			IsLatest:     aws.ToBool(marker.IsLatest),
			LastModified: aws.ToTime(marker.LastModified),
			DeleteMarker: true,
		})
	}
	return out
}

// lifecycleFromSDK folds the bucket lifecycle rules back into the typed model,
// recognising the two rules tofuops manages by their action.
func lifecycleFromSDK(rules []s3types.LifecycleRule) LifecycleRules {
	var out LifecycleRules
	for _, rule := range rules {
		if out.Prefix == "" && rule.Filter != nil {
			out.Prefix = aws.ToString(rule.Filter.Prefix)
		}
		if abort := rule.AbortIncompleteMultipartUpload; abort != nil && out.AbortIncompleteMultipartUploadDays == 0 {
			out.AbortIncompleteMultipartUploadDays = aws.ToInt32(abort.DaysAfterInitiation)
		}
		if expire := rule.NoncurrentVersionExpiration; expire != nil && out.ExpireNoncurrentVersionDays == 0 {
			out.ExpireNoncurrentVersionDays = aws.ToInt32(expire.NoncurrentDays)
		}
	}
	return out
}

// lifecycleToSDK renders the typed model as S3 rules, leaving out the rules
// whose day count is zero.
func lifecycleToSDK(rules LifecycleRules) []s3types.LifecycleRule {
	filter := &s3types.LifecycleRuleFilter{Prefix: optionalString(rules.Prefix)}
	var out []s3types.LifecycleRule
	if rules.AbortIncompleteMultipartUploadDays > 0 {
		out = append(out, s3types.LifecycleRule{
			ID:     aws.String(lifecycleAbortRuleID),
			Status: s3types.ExpirationStatusEnabled,
			Filter: filter,
			AbortIncompleteMultipartUpload: &s3types.AbortIncompleteMultipartUpload{
				DaysAfterInitiation: aws.Int32(rules.AbortIncompleteMultipartUploadDays),
			},
		})
	}
	if rules.ExpireNoncurrentVersionDays > 0 {
		out = append(out, s3types.LifecycleRule{
			ID:     aws.String(lifecycleNoncurrentRuleID),
			Status: s3types.ExpirationStatusEnabled,
			Filter: filter,
			NoncurrentVersionExpiration: &s3types.NoncurrentVersionExpiration{
				NoncurrentDays: aws.Int32(rules.ExpireNoncurrentVersionDays),
			},
		})
	}
	return out
}

// encryptionFromSDK reads the default encryption of a bucket.
func encryptionFromSDK(config *s3types.ServerSideEncryptionConfiguration) Encryption {
	if config == nil || len(config.Rules) == 0 {
		return Encryption{}
	}
	rule := config.Rules[0]
	out := Encryption{BucketKeyEnabled: aws.ToBool(rule.BucketKeyEnabled)}
	if defaults := rule.ApplyServerSideEncryptionByDefault; defaults != nil {
		out.Algorithm = string(defaults.SSEAlgorithm)
		out.KMSKeyID = aws.ToString(defaults.KMSMasterKeyID)
	}
	return out
}

// encryptionToSDK writes the default encryption of a bucket.
func encryptionToSDK(encryption Encryption) *s3types.ServerSideEncryptionConfiguration {
	return &s3types.ServerSideEncryptionConfiguration{
		Rules: []s3types.ServerSideEncryptionRule{{
			ApplyServerSideEncryptionByDefault: &s3types.ServerSideEncryptionByDefault{
				SSEAlgorithm:   s3types.ServerSideEncryption(encryption.Algorithm),
				KMSMasterKeyID: optionalString(encryption.KMSKeyID),
			},
			BucketKeyEnabled: aws.Bool(encryption.BucketKeyEnabled),
		}},
	}
}

// publicAccessBlockFromSDK reads the Block Public Access settings.
func publicAccessBlockFromSDK(config *s3types.PublicAccessBlockConfiguration) PublicAccessBlock {
	if config == nil {
		return PublicAccessBlock{}
	}
	return PublicAccessBlock{
		BlockPublicACLs:       aws.ToBool(config.BlockPublicAcls),
		IgnorePublicACLs:      aws.ToBool(config.IgnorePublicAcls),
		BlockPublicPolicy:     aws.ToBool(config.BlockPublicPolicy),
		RestrictPublicBuckets: aws.ToBool(config.RestrictPublicBuckets),
	}
}

// publicAccessBlockToSDK writes the Block Public Access settings.
func publicAccessBlockToSDK(block PublicAccessBlock) *s3types.PublicAccessBlockConfiguration {
	return &s3types.PublicAccessBlockConfiguration{
		BlockPublicAcls:       aws.Bool(block.BlockPublicACLs),
		IgnorePublicAcls:      aws.Bool(block.IgnorePublicACLs),
		BlockPublicPolicy:     aws.Bool(block.BlockPublicPolicy),
		RestrictPublicBuckets: aws.Bool(block.RestrictPublicBuckets),
	}
}

// ownershipControlsFromSDK reads the object ownership setting.
func ownershipControlsFromSDK(config *s3types.OwnershipControls) OwnershipControls {
	if config == nil || len(config.Rules) == 0 {
		return OwnershipControls{}
	}
	return OwnershipControls{ObjectOwnership: string(config.Rules[0].ObjectOwnership)}
}

// ownershipControlsToSDK writes the object ownership setting.
func ownershipControlsToSDK(controls OwnershipControls) *s3types.OwnershipControls {
	return &s3types.OwnershipControls{Rules: []s3types.OwnershipControlsRule{{
		ObjectOwnership: s3types.ObjectOwnership(controls.ObjectOwnership),
	}}}
}

// versioningFromSDK reads a versioning configuration; an empty configuration is
// a bucket that never had versioning.
func versioningFromSDK(config *s3types.VersioningConfiguration) VersioningStatus {
	if config == nil {
		return VersioningUnset
	}
	return VersioningStatus(config.Status)
}

// versioningToSDK writes a versioning configuration.
func versioningToSDK(status VersioningStatus) *s3types.VersioningConfiguration {
	return &s3types.VersioningConfiguration{Status: s3types.BucketVersioningStatus(status)}
}

// bucketTagsFromSDK reads a bucket tag set.
func bucketTagsFromSDK(tags []s3types.Tag) map[string]string {
	out := make(map[string]string, len(tags))
	for _, tag := range tags {
		out[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
	}
	return out
}

// bucketTagsToSDK writes a bucket tag set in key order, so the request is
// reproducible.
func bucketTagsToSDK(tags map[string]string) []s3types.Tag {
	keys := make([]string, 0, len(tags))
	for key := range tags {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	out := make([]s3types.Tag, 0, len(keys))
	for _, key := range keys {
		out = append(out, s3types.Tag{Key: aws.String(key), Value: aws.String(tags[key])})
	}
	return out
}

// keyMetadataFromSDK folds a KMS key description into the value type.
func keyMetadataFromSDK(meta *kmstypes.KeyMetadata) KeyMetadata {
	if meta == nil {
		return KeyMetadata{}
	}
	return KeyMetadata{
		KeyID:       aws.ToString(meta.KeyId),
		ARN:         aws.ToString(meta.Arn),
		Description: aws.ToString(meta.Description),
		Spec:        KeySpec(meta.KeySpec),
		Enabled:     meta.Enabled,
		KeyState:    string(meta.KeyState),
	}
}

// roleFromSDK folds an IAM role into the value type.
func roleFromSDK(role *iamtypes.Role) Role {
	if role == nil {
		return Role{}
	}
	out := Role{
		Name:             aws.ToString(role.RoleName),
		ARN:              aws.ToString(role.Arn),
		ID:               aws.ToString(role.RoleId),
		Description:      aws.ToString(role.Description),
		AssumeRolePolicy: unescapeIAMDocument(aws.ToString(role.AssumeRolePolicyDocument)),
		Tags:             iamTagsFromSDK(role.Tags),
	}
	if role.PermissionsBoundary != nil {
		out.PermissionsBoundary = aws.ToString(role.PermissionsBoundary.PermissionsBoundaryArn)
	}
	return out
}

// iamTagsFromSDK reads IAM tags.
func iamTagsFromSDK(tags []iamtypes.Tag) map[string]string {
	out := make(map[string]string, len(tags))
	for _, tag := range tags {
		out[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
	}
	return out
}

// iamTagsToSDK writes IAM tags in key order, so the request is reproducible.
func iamTagsToSDK(tags map[string]string) []iamtypes.Tag {
	keys := make([]string, 0, len(tags))
	for key := range tags {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	out := make([]iamtypes.Tag, 0, len(keys))
	for _, key := range keys {
		out = append(out, iamtypes.Tag{Key: aws.String(key), Value: aws.String(tags[key])})
	}
	return out
}

// openIDProviderFromSDK folds an IAM OIDC provider into the value type.
func openIDProviderFromSDK(providerARN string, url *string, clientIDs, thumbprints []string) OpenIDProvider {
	return OpenIDProvider{
		ARN:         providerARN,
		URL:         aws.ToString(url),
		ClientIDs:   clientIDs,
		Thumbprints: thumbprints,
	}
}

// simulationResultFromSDK folds one IAM policy evaluation into the value type.
func simulationResultFromSDK(result iamtypes.EvaluationResult) SimulationResult {
	return SimulationResult{
		Action:   aws.ToString(result.EvalActionName),
		Allowed:  result.EvalDecision == iamtypes.PolicyEvaluationDecisionTypeAllowed,
		Decision: string(result.EvalDecision),
	}
}

// tableFromSDK folds a DynamoDB table description into the value type.
func tableFromSDK(description *dynamotypes.TableDescription) Table {
	if description == nil {
		return Table{}
	}
	out := Table{
		Name:               aws.ToString(description.TableName),
		ARN:                aws.ToString(description.TableArn),
		Status:             string(description.TableStatus),
		DeletionProtection: aws.ToBool(description.DeletionProtectionEnabled),
	}
	if len(description.KeySchema) > 0 {
		out.KeyName = aws.ToString(description.KeySchema[0].AttributeName)
		out.KeyType = attributeType(description.AttributeDefinitions, out.KeyName)
	}
	if description.SSEDescription != nil {
		out.KMSKeyARN = aws.ToString(description.SSEDescription.KMSMasterKeyArn)
	}
	return out
}

// pitrEnabledFromSDK reads the point-in-time recovery status of a table.
func pitrEnabledFromSDK(description *dynamotypes.ContinuousBackupsDescription) bool {
	if description == nil || description.PointInTimeRecoveryDescription == nil {
		return false
	}
	return description.PointInTimeRecoveryDescription.PointInTimeRecoveryStatus == dynamotypes.PointInTimeRecoveryStatusEnabled
}

// attributeType finds the scalar type of one attribute of a table.
func attributeType(definitions []dynamotypes.AttributeDefinition, name string) string {
	for _, definition := range definitions {
		if aws.ToString(definition.AttributeName) == name {
			return string(definition.AttributeType)
		}
	}
	return ""
}

// parameterFromSDK folds an SSM parameter into the value type.
func parameterFromSDK(parameter *ssmtypes.Parameter) Parameter {
	if parameter == nil {
		return Parameter{}
	}
	return Parameter{
		Name:    aws.ToString(parameter.Name),
		Value:   aws.ToString(parameter.Value),
		Type:    string(parameter.Type),
		Version: parameter.Version,
	}
}

// secretFromSDK folds the metadata of a Secrets Manager secret into the value
// type. The value is never part of it.
func secretFromSDK(arn, name, description *string) Secret {
	return Secret{
		ARN:         aws.ToString(arn),
		Name:        aws.ToString(name),
		Description: aws.ToString(description),
	}
}

// secretValueFromSDK folds one version of a secret into the value type.
func secretValueFromSDK(arn, name, versionID, value *string) SecretValue {
	return SecretValue{
		ARN:       aws.ToString(arn),
		Name:      aws.ToString(name),
		VersionID: aws.ToString(versionID),
		Value:     aws.ToString(value),
	}
}

// optionalString returns nil for an empty string so the SDK omits the field.
func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return aws.String(value)
}
