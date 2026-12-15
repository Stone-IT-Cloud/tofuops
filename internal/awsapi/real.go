package awsapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/smithy-go"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	dynamotypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// deleteBatchSize is the number of keys S3 accepts in one DeleteObjects call.
const deleteBatchSize = 1000

// useast1Region is the US East (N. Virginia) region, the S3 default location
// and the only region CloudFront certificates can live in.
const useast1Region = "us-east-1"

// Clients holds one adapter per AWS port. It is built by New and read through
// the accessors, so a command depends only on the ports it uses.
type Clients struct {
	sts            STSAPI
	bucket         BucketAPI
	kms            KMSAPI
	iam            IAMAPI
	dynamo         DynamoAPI
	ssm            SSMAPI
	secretsManager SecretsManagerAPI
	discovery      DiscoveryAPI
}

// New builds every AWS client for region over the default credential chain: the
// environment, the shared configuration files, SSO and the instance metadata
// service, in that order. No static key, custom retry layer or throttling
// sentinel is added; the SDK retries adaptively at most five times.
func New(ctx context.Context, region string) (*Clients, error) {
	cfg, err := config.LoadDefaultConfig(ctx,
		config.WithRegion(region),
		config.WithRetryMode(aws.RetryModeAdaptive),
		config.WithRetryMaxAttempts(5),
	)
	if err != nil {
		return nil, exitcode.AWSf("load AWS configuration for region %q: %w", region, err)
	}
	return &Clients{
		sts:            &RealSTS{client: sts.NewFromConfig(cfg)},
		bucket:         &RealBucket{client: s3.NewFromConfig(cfg)},
		kms:            &RealKMS{client: kms.NewFromConfig(cfg)},
		iam:            &RealIAM{client: iam.NewFromConfig(cfg)},
		dynamo:         &RealDynamo{client: dynamodb.NewFromConfig(cfg)},
		ssm:            &RealSSM{client: ssm.NewFromConfig(cfg)},
		secretsManager: &RealSecretsManager{client: secretsmanager.NewFromConfig(cfg)},
		discovery:      newRealDiscovery(cfg),
	}, nil
}

// STS returns the Security Token Service port.
func (c *Clients) STS() STSAPI { return c.sts }

// Bucket returns the S3 port of the state bucket.
func (c *Clients) Bucket() BucketAPI { return c.bucket }

// KMS returns the Key Management Service port.
func (c *Clients) KMS() KMSAPI { return c.kms }

// IAM returns the Identity and Access Management port.
func (c *Clients) IAM() IAMAPI { return c.iam }

// Dynamo returns the DynamoDB lock table port.
func (c *Clients) Dynamo() DynamoAPI { return c.dynamo }

// SSM returns the Parameter Store port.
func (c *Clients) SSM() SSMAPI { return c.ssm }

// SecretsManager returns the Secrets Manager port.
func (c *Clients) SecretsManager() SecretsManagerAPI { return c.secretsManager }

// Discovery returns the read-only inventory port of the import audit.
func (c *Clients) Discovery() DiscoveryAPI { return c.discovery }

// Compile-time proof that every real adapter satisfies its port.
var (
	_ STSAPI            = (*RealSTS)(nil)
	_ BucketAPI         = (*RealBucket)(nil)
	_ KMSAPI            = (*RealKMS)(nil)
	_ IAMAPI            = (*RealIAM)(nil)
	_ DynamoAPI         = (*RealDynamo)(nil)
	_ SSMAPI            = (*RealSSM)(nil)
	_ SecretsManagerAPI = (*RealSecretsManager)(nil)
	_ DiscoveryAPI      = (*RealDiscovery)(nil)
)

// opError wraps a failed SDK call in the shared vocabulary: the exit code marks
// an AWS failure and the cause is the translated sentinel.
func opError(op, target string, err error) error {
	if err == nil {
		return nil
	}
	if target == "" {
		return exitcode.AWSf("%s: %w", op, translateError(err))
	}
	return exitcode.AWSf("%s %s: %w", op, target, translateError(err))
}

// notFoundError reports a resource AWS did not return, such as an alias that
// no ListAliases page carried.
func notFoundError(op, target string) error {
	return exitcode.AWSf("%s %s: %w", op, target, ErrNotFound)
}

// objectTarget names a bucket and a key in one call record or error.
func objectTarget(bucket, key string) string {
	return bucket + "/" + key
}

// RealSTS adapts AWS Security Token Service to the STSAPI port.
type RealSTS struct {
	client *sts.Client
}

// CallerIdentity returns the identity of the configured credentials.
func (s *RealSTS) CallerIdentity(ctx context.Context) (Identity, error) {
	out, err := s.client.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return Identity{}, opError("sts GetCallerIdentity", "", err)
	}
	return Identity{
		Account: aws.ToString(out.Account),
		ARN:     aws.ToString(out.Arn),
		UserID:  aws.ToString(out.UserId),
	}, nil
}

// RealBucket adapts S3 to the BucketAPI port.
type RealBucket struct {
	client *s3.Client
}

// HeadBucket reports whether the bucket exists and is readable.
func (b *RealBucket) HeadBucket(ctx context.Context, bucket string) error {
	_, err := b.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(bucket)})
	return opError("s3 HeadBucket", bucket, err)
}

// CreateBucket creates the bucket in region.
func (b *RealBucket) CreateBucket(ctx context.Context, bucket, region string) error {
	input := &s3.CreateBucketInput{Bucket: aws.String(bucket)}
	if constraint := bucketLocationConstraint(region); constraint != "" {
		input.CreateBucketConfiguration = &s3types.CreateBucketConfiguration{LocationConstraint: constraint}
	}
	_, err := b.client.CreateBucket(ctx, input)
	return opError("s3 CreateBucket", bucket, err)
}

// bucketLocationConstraint returns the LocationConstraint of a region; us-east-1
// is the S3 default and must not be sent.
func bucketLocationConstraint(region string) s3types.BucketLocationConstraint {
	if region == "" || region == useast1Region {
		return ""
	}
	return s3types.BucketLocationConstraint(region)
}

// GetVersioning returns the versioning status of the bucket.
func (b *RealBucket) GetVersioning(ctx context.Context, bucket string) (VersioningStatus, error) {
	out, err := b.client.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: aws.String(bucket)})
	if err != nil {
		return VersioningUnset, opError("s3 GetBucketVersioning", bucket, err)
	}
	return versioningFromSDK(&s3types.VersioningConfiguration{Status: out.Status}), nil
}

// PutVersioning sets the versioning status of the bucket.
func (b *RealBucket) PutVersioning(ctx context.Context, bucket string, status VersioningStatus) error {
	_, err := b.client.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{
		Bucket:                  aws.String(bucket),
		VersioningConfiguration: versioningToSDK(status),
	})
	return opError("s3 PutBucketVersioning", bucket, err)
}

// GetEncryption returns the default encryption of the bucket.
func (b *RealBucket) GetEncryption(ctx context.Context, bucket string) (Encryption, error) {
	out, err := b.client.GetBucketEncryption(ctx, &s3.GetBucketEncryptionInput{Bucket: aws.String(bucket)})
	if err != nil {
		return Encryption{}, opError("s3 GetBucketEncryption", bucket, err)
	}
	return encryptionFromSDK(out.ServerSideEncryptionConfiguration), nil
}

// PutEncryption sets the default encryption of the bucket.
func (b *RealBucket) PutEncryption(ctx context.Context, bucket string, encryption Encryption) error {
	_, err := b.client.PutBucketEncryption(ctx, &s3.PutBucketEncryptionInput{
		Bucket:                            aws.String(bucket),
		ServerSideEncryptionConfiguration: encryptionToSDK(encryption),
	})
	return opError("s3 PutBucketEncryption", bucket, err)
}

// GetPublicAccessBlock returns the Block Public Access settings of the bucket.
func (b *RealBucket) GetPublicAccessBlock(ctx context.Context, bucket string) (PublicAccessBlock, error) {
	out, err := b.client.GetPublicAccessBlock(ctx, &s3.GetPublicAccessBlockInput{Bucket: aws.String(bucket)})
	if err != nil {
		return PublicAccessBlock{}, opError("s3 GetPublicAccessBlock", bucket, err)
	}
	return publicAccessBlockFromSDK(out.PublicAccessBlockConfiguration), nil
}

// PutPublicAccessBlock sets the Block Public Access settings of the bucket.
func (b *RealBucket) PutPublicAccessBlock(ctx context.Context, bucket string, block PublicAccessBlock) error {
	_, err := b.client.PutPublicAccessBlock(ctx, &s3.PutPublicAccessBlockInput{
		Bucket:                         aws.String(bucket),
		PublicAccessBlockConfiguration: publicAccessBlockToSDK(block),
	})
	return opError("s3 PutPublicAccessBlock", bucket, err)
}

// GetOwnershipControls returns the object ownership settings of the bucket.
func (b *RealBucket) GetOwnershipControls(ctx context.Context, bucket string) (OwnershipControls, error) {
	out, err := b.client.GetBucketOwnershipControls(ctx, &s3.GetBucketOwnershipControlsInput{Bucket: aws.String(bucket)})
	if err != nil {
		return OwnershipControls{}, opError("s3 GetBucketOwnershipControls", bucket, err)
	}
	return ownershipControlsFromSDK(out.OwnershipControls), nil
}

// PutOwnershipControls sets the object ownership settings of the bucket.
func (b *RealBucket) PutOwnershipControls(ctx context.Context, bucket string, controls OwnershipControls) error {
	_, err := b.client.PutBucketOwnershipControls(ctx, &s3.PutBucketOwnershipControlsInput{
		Bucket:            aws.String(bucket),
		OwnershipControls: ownershipControlsToSDK(controls),
	})
	return opError("s3 PutBucketOwnershipControls", bucket, err)
}

// GetBucketPolicy returns the policy document of the bucket.
func (b *RealBucket) GetBucketPolicy(ctx context.Context, bucket string) (string, error) {
	out, err := b.client.GetBucketPolicy(ctx, &s3.GetBucketPolicyInput{Bucket: aws.String(bucket)})
	if err != nil {
		return "", opError("s3 GetBucketPolicy", bucket, err)
	}
	return aws.ToString(out.Policy), nil
}

// PutBucketPolicy replaces the policy document of the bucket.
func (b *RealBucket) PutBucketPolicy(ctx context.Context, bucket, policy string) error {
	_, err := b.client.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{
		Bucket: aws.String(bucket),
		Policy: aws.String(policy),
	})
	return opError("s3 PutBucketPolicy", bucket, err)
}

// GetLifecycle returns the lifecycle rules tofuops manages on the bucket.
func (b *RealBucket) GetLifecycle(ctx context.Context, bucket string) (LifecycleRules, error) {
	out, err := b.client.GetBucketLifecycleConfiguration(ctx, &s3.GetBucketLifecycleConfigurationInput{Bucket: aws.String(bucket)})
	if err != nil {
		return LifecycleRules{}, opError("s3 GetBucketLifecycleConfiguration", bucket, err)
	}
	return lifecycleFromSDK(out.Rules), nil
}

// PutLifecycle replaces the lifecycle configuration of the bucket.
func (b *RealBucket) PutLifecycle(ctx context.Context, bucket string, rules LifecycleRules) error {
	_, err := b.client.PutBucketLifecycleConfiguration(ctx, &s3.PutBucketLifecycleConfigurationInput{
		Bucket:                 aws.String(bucket),
		LifecycleConfiguration: &s3types.BucketLifecycleConfiguration{Rules: lifecycleToSDK(rules)},
	})
	return opError("s3 PutBucketLifecycleConfiguration", bucket, err)
}

// GetBucketTags returns the tags of the bucket.
func (b *RealBucket) GetBucketTags(ctx context.Context, bucket string) (map[string]string, error) {
	out, err := b.client.GetBucketTagging(ctx, &s3.GetBucketTaggingInput{Bucket: aws.String(bucket)})
	if err != nil {
		return nil, opError("s3 GetBucketTagging", bucket, err)
	}
	return bucketTagsFromSDK(out.TagSet), nil
}

// PutBucketTags replaces the tags of the bucket.
func (b *RealBucket) PutBucketTags(ctx context.Context, bucket string, tags map[string]string) error {
	_, err := b.client.PutBucketTagging(ctx, &s3.PutBucketTaggingInput{
		Bucket:  aws.String(bucket),
		Tagging: &s3types.Tagging{TagSet: bucketTagsToSDK(tags)},
	})
	return opError("s3 PutBucketTagging", bucket, err)
}

// GetBucketLocation returns the region the bucket lives in.
func (b *RealBucket) GetBucketLocation(ctx context.Context, bucket string) (string, error) {
	out, err := b.client.GetBucketLocation(ctx, &s3.GetBucketLocationInput{Bucket: aws.String(bucket)})
	if err != nil {
		return "", opError("s3 GetBucketLocation", bucket, err)
	}
	switch out.LocationConstraint {
	case "":
		// S3 answers null for the us-east-1 default region.
		return useast1Region, nil
	case s3types.BucketLocationConstraintEu:
		// S3 still answers the historical EU value for eu-west-1.
		return "eu-west-1", nil
	default:
		return string(out.LocationConstraint), nil
	}
}

// HeadObject returns the metadata of one object version.
func (b *RealBucket) HeadObject(ctx context.Context, bucket, key, versionID string) (ObjectMeta, error) {
	out, err := b.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket:    aws.String(bucket),
		Key:       aws.String(key),
		VersionId: optionalString(versionID),
	})
	if err != nil {
		return ObjectMeta{}, opError("s3 HeadObject", objectTarget(bucket, key), err)
	}
	return objectMetaFromSDK(out.VersionId, out.ETag, out.ContentLength, out.LastModified), nil
}

// GetObject returns the metadata and the body of one object version.
func (b *RealBucket) GetObject(ctx context.Context, bucket, key, versionID string) (ObjectMeta, []byte, error) {
	out, err := b.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket:    aws.String(bucket),
		Key:       aws.String(key),
		VersionId: optionalString(versionID),
	})
	if err != nil {
		return ObjectMeta{}, nil, opError("s3 GetObject", objectTarget(bucket, key), err)
	}
	body, readErr := io.ReadAll(out.Body)
	closeErr := out.Body.Close()
	if readErr != nil {
		return ObjectMeta{}, nil, opError("s3 GetObject body", objectTarget(bucket, key), readErr)
	}
	if closeErr != nil {
		return ObjectMeta{}, nil, opError("s3 GetObject body", objectTarget(bucket, key), closeErr)
	}
	return objectMetaFromSDK(out.VersionId, out.ETag, out.ContentLength, out.LastModified), body, nil
}

// PutObject writes body and returns the metadata of the version S3 created.
func (b *RealBucket) PutObject(ctx context.Context, bucket, key string, body []byte, opts PutOptions) (ObjectMeta, error) {
	out, err := b.client.PutObject(ctx, putObjectInput(bucket, key, body, opts))
	if err != nil {
		return ObjectMeta{}, opError("s3 PutObject", objectTarget(bucket, key), err)
	}
	return objectMetaFromSDK(out.VersionId, out.ETag, aws.Int64(int64(len(body))), nil), nil
}

// putObjectInput builds the PutObject request, carrying the explicit
// server-side encryption when the caller set one.
func putObjectInput(bucket, key string, body []byte, opts PutOptions) *s3.PutObjectInput {
	input := &s3.PutObjectInput{
		Bucket:        aws.String(bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(body),
		ContentLength: aws.Int64(int64(len(body))),
		IfNoneMatch:   optionalString(opts.IfNoneMatch),
		IfMatch:       optionalString(opts.IfMatch),
		ContentType:   optionalString(opts.ContentType),
	}
	if opts.ServerSideEncryption != "" {
		input.ServerSideEncryption = s3types.ServerSideEncryption(opts.ServerSideEncryption)
	}
	return input
}

// DeleteObject removes one object version, or the whole key when versionID is
// empty. It is part of the port the destructive paths in internal/state own.
func (b *RealBucket) DeleteObject(ctx context.Context, bucket, key, versionID string) error {
	_, err := b.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket:    aws.String(bucket),
		Key:       aws.String(key),
		VersionId: optionalString(versionID),
	})
	return opError("s3 DeleteObject", objectTarget(bucket, key), err)
}

// ListObjectVersions returns every version under prefix, following pagination
// to the last page.
func (b *RealBucket) ListObjectVersions(ctx context.Context, bucket, prefix string) ([]ObjectVersion, error) {
	input := &s3.ListObjectVersionsInput{Bucket: aws.String(bucket), Prefix: optionalString(prefix)}
	var all []ObjectVersion
	for {
		page, err := b.client.ListObjectVersions(ctx, input)
		if err != nil {
			return nil, opError("s3 ListObjectVersions", bucket, err)
		}
		all = append(all, objectVersionsFromSDK(page.Versions, page.DeleteMarkers)...)
		if !aws.ToBool(page.IsTruncated) {
			return all, nil
		}
		input.KeyMarker = page.NextKeyMarker
		input.VersionIdMarker = page.NextVersionIdMarker
	}
}

// DeleteObjects removes versions in batches of at most 1000 keys.
func (b *RealBucket) DeleteObjects(ctx context.Context, bucket string, versions []ObjectVersion) error {
	for start := 0; start < len(versions); start += deleteBatchSize {
		end := min(start+deleteBatchSize, len(versions))
		if err := b.deleteObjectBatch(ctx, bucket, versions[start:end]); err != nil {
			return err
		}
	}
	return nil
}

// deleteObjectBatch removes one batch and reports the first per-key failure S3
// answered inside an otherwise successful response.
func (b *RealBucket) deleteObjectBatch(ctx context.Context, bucket string, versions []ObjectVersion) error {
	objects := make([]s3types.ObjectIdentifier, 0, len(versions))
	for _, version := range versions {
		objects = append(objects, s3types.ObjectIdentifier{
			Key:       aws.String(version.Key),
			VersionId: optionalString(version.VersionID),
		})
	}
	out, err := b.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
		Bucket: aws.String(bucket),
		Delete: &s3types.Delete{Objects: objects, Quiet: aws.Bool(true)},
	})
	if err != nil {
		return opError("s3 DeleteObjects", bucket, err)
	}
	if len(out.Errors) == 0 {
		return nil
	}
	first := out.Errors[0]
	return opError("s3 DeleteObjects", bucket, &smithy.GenericAPIError{
		Code:    aws.ToString(first.Code),
		Message: aws.ToString(first.Message),
	})
}

// DeleteBucket removes an empty bucket.
func (b *RealBucket) DeleteBucket(ctx context.Context, bucket string) error {
	_, err := b.client.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String(bucket)})
	return opError("s3 DeleteBucket", bucket, err)
}

// RealKMS adapts AWS Key Management Service to the KMSAPI port.
type RealKMS struct {
	client *kms.Client
}

// DescribeKey returns the metadata of a key.
func (k *RealKMS) DescribeKey(ctx context.Context, keyID string) (KeyMetadata, error) {
	out, err := k.client.DescribeKey(ctx, &kms.DescribeKeyInput{KeyId: aws.String(keyID)})
	if err != nil {
		return KeyMetadata{}, opError("kms DescribeKey", keyID, err)
	}
	return keyMetadataFromSDK(out.KeyMetadata), nil
}

// CreateKey creates a symmetric key with the given description and tags.
func (k *RealKMS) CreateKey(ctx context.Context, description string, spec KeySpec, tags map[string]string) (KeyMetadata, error) {
	keySpec := spec
	if keySpec == "" {
		keySpec = KeySpecSymmetricDefault
	}
	out, err := k.client.CreateKey(ctx, &kms.CreateKeyInput{
		Description: optionalString(description),
		KeySpec:     kmstypes.KeySpec(keySpec),
		KeyUsage:    kmstypes.KeyUsageTypeEncryptDecrypt,
		Tags:        kmsTagsToSDK(tags),
	})
	if err != nil {
		return KeyMetadata{}, opError("kms CreateKey", description, err)
	}
	return keyMetadataFromSDK(out.KeyMetadata), nil
}

// EnableKey turns a disabled key back on.
func (k *RealKMS) EnableKey(ctx context.Context, keyID string) error {
	_, err := k.client.EnableKey(ctx, &kms.EnableKeyInput{KeyId: aws.String(keyID)})
	return opError("kms EnableKey", keyID, err)
}

// EnableKeyRotation turns automatic rotation on for a key.
func (k *RealKMS) EnableKeyRotation(ctx context.Context, keyID string) error {
	_, err := k.client.EnableKeyRotation(ctx, &kms.EnableKeyRotationInput{KeyId: aws.String(keyID)})
	return opError("kms EnableKeyRotation", keyID, err)
}

// GetKeyRotationStatus reports whether automatic rotation is on for a key.
func (k *RealKMS) GetKeyRotationStatus(ctx context.Context, keyID string) (bool, error) {
	out, err := k.client.GetKeyRotationStatus(ctx, &kms.GetKeyRotationStatusInput{KeyId: aws.String(keyID)})
	if err != nil {
		return false, opError("kms GetKeyRotationStatus", keyID, err)
	}
	return out.KeyRotationEnabled, nil
}

// ListKeys returns the sorted IDs of every KMS key of the account and region.
func (k *RealKMS) ListKeys(ctx context.Context) ([]string, error) {
	input := &kms.ListKeysInput{}
	var ids []string
	for {
		page, err := k.client.ListKeys(ctx, input)
		if err != nil {
			return nil, opError("kms ListKeys", "", err)
		}
		for _, key := range page.Keys {
			ids = append(ids, aws.ToString(key.KeyId))
		}
		if page.NextMarker == nil {
			slices.Sort(ids)
			return ids, nil
		}
		input.Marker = page.NextMarker
	}
}

// GetAlias returns the key ID an alias points to. KMS has no GetAlias operation,
// so the alias is looked up in the paginated ListAliases output.
func (k *RealKMS) GetAlias(ctx context.Context, alias string) (string, error) {
	input := &kms.ListAliasesInput{}
	for {
		page, err := k.client.ListAliases(ctx, input)
		if err != nil {
			return "", opError("kms ListAliases", alias, err)
		}
		for _, entry := range page.Aliases {
			if aws.ToString(entry.AliasName) == alias {
				return aws.ToString(entry.TargetKeyId), nil
			}
		}
		if page.NextMarker == nil {
			return "", notFoundError("kms ListAliases", alias)
		}
		input.Marker = page.NextMarker
	}
}

// PutAlias points the alias at keyID, creating the alias or moving it.
func (k *RealKMS) PutAlias(ctx context.Context, alias, keyID string) error {
	_, err := k.client.CreateAlias(ctx, &kms.CreateAliasInput{
		AliasName:   aws.String(alias),
		TargetKeyId: aws.String(keyID),
	})
	if err == nil {
		return nil
	}
	if !errors.Is(translateError(err), ErrAlreadyExists) {
		return opError("kms CreateAlias", alias, err)
	}
	_, err = k.client.UpdateAlias(ctx, &kms.UpdateAliasInput{
		AliasName:   aws.String(alias),
		TargetKeyId: aws.String(keyID),
	})
	return opError("kms UpdateAlias", alias, err)
}

// GetKeyPolicy returns the named key policy document.
func (k *RealKMS) GetKeyPolicy(ctx context.Context, keyID, policyName string) (string, error) {
	out, err := k.client.GetKeyPolicy(ctx, &kms.GetKeyPolicyInput{
		KeyId:      aws.String(keyID),
		PolicyName: aws.String(policyName),
	})
	if err != nil {
		return "", opError("kms GetKeyPolicy", keyID, err)
	}
	return aws.ToString(out.Policy), nil
}

// PutKeyPolicy replaces the named key policy document.
func (k *RealKMS) PutKeyPolicy(ctx context.Context, keyID, policyName, policy string) error {
	_, err := k.client.PutKeyPolicy(ctx, &kms.PutKeyPolicyInput{
		KeyId:      aws.String(keyID),
		PolicyName: aws.String(policyName),
		Policy:     aws.String(policy),
	})
	return opError("kms PutKeyPolicy", keyID, err)
}

// TagResource adds tags to a key.
func (k *RealKMS) TagResource(ctx context.Context, keyID string, tags map[string]string) error {
	_, err := k.client.TagResource(ctx, &kms.TagResourceInput{
		KeyId: aws.String(keyID),
		Tags:  kmsTagsToSDK(tags),
	})
	return opError("kms TagResource", keyID, err)
}

// RealIAM adapts AWS Identity and Access Management to the IAMAPI port.
type RealIAM struct {
	client *iam.Client
}

// GetOpenIDConnectProvider returns the provider registered under providerARN.
func (i *RealIAM) GetOpenIDConnectProvider(ctx context.Context, providerARN string) (OpenIDProvider, error) {
	out, err := i.client.GetOpenIDConnectProvider(ctx, &iam.GetOpenIDConnectProviderInput{
		OpenIDConnectProviderArn: aws.String(providerARN),
	})
	if err != nil {
		return OpenIDProvider{}, opError("iam GetOpenIDConnectProvider", providerARN, err)
	}
	return openIDProviderFromSDK(providerARN, out.Url, out.ClientIDList, out.ThumbprintList), nil
}

// ListOpenIDConnectProviders returns the sorted ARNs of every provider.
func (i *RealIAM) ListOpenIDConnectProviders(ctx context.Context) ([]string, error) {
	out, err := i.client.ListOpenIDConnectProviders(ctx, &iam.ListOpenIDConnectProvidersInput{})
	if err != nil {
		return nil, opError("iam ListOpenIDConnectProviders", "", err)
	}
	arns := make([]string, 0, len(out.OpenIDConnectProviderList))
	for _, entry := range out.OpenIDConnectProviderList {
		arns = append(arns, aws.ToString(entry.Arn))
	}
	slices.Sort(arns)
	return arns, nil
}

// CreateOpenIDConnectProvider registers a provider and returns its ARN.
func (i *RealIAM) CreateOpenIDConnectProvider(ctx context.Context, provider OpenIDProvider) (string, error) {
	out, err := i.client.CreateOpenIDConnectProvider(ctx, &iam.CreateOpenIDConnectProviderInput{
		Url:            aws.String(provider.URL),
		ClientIDList:   provider.ClientIDs,
		ThumbprintList: provider.Thumbprints,
	})
	if err != nil {
		return "", opError("iam CreateOpenIDConnectProvider", provider.URL, err)
	}
	return aws.ToString(out.OpenIDConnectProviderArn), nil
}

// GetRole returns the role with its trust policy, boundary and tags.
func (i *RealIAM) GetRole(ctx context.Context, roleName string) (Role, error) {
	out, err := i.client.GetRole(ctx, &iam.GetRoleInput{RoleName: aws.String(roleName)})
	if err != nil {
		return Role{}, opError("iam GetRole", roleName, err)
	}
	return roleFromSDK(out.Role), nil
}

// CreateRole creates a role and returns it with the ARN IAM assigned.
func (i *RealIAM) CreateRole(ctx context.Context, role Role) (Role, error) {
	out, err := i.client.CreateRole(ctx, &iam.CreateRoleInput{
		RoleName:                 aws.String(role.Name),
		AssumeRolePolicyDocument: aws.String(role.AssumeRolePolicy),
		Description:              optionalString(role.Description),
		PermissionsBoundary:      optionalString(role.PermissionsBoundary),
		Tags:                     iamTagsToSDK(role.Tags),
	})
	if err != nil {
		return Role{}, opError("iam CreateRole", role.Name, err)
	}
	return roleFromSDK(out.Role), nil
}

// UpdateAssumeRolePolicy replaces the trust policy of a role.
func (i *RealIAM) UpdateAssumeRolePolicy(ctx context.Context, roleName, policy string) error {
	_, err := i.client.UpdateAssumeRolePolicy(ctx, &iam.UpdateAssumeRolePolicyInput{
		RoleName:       aws.String(roleName),
		PolicyDocument: aws.String(policy),
	})
	return opError("iam UpdateAssumeRolePolicy", roleName, err)
}

// PutRolePermissionsBoundary sets the permissions boundary of a role.
func (i *RealIAM) PutRolePermissionsBoundary(ctx context.Context, roleName, policyARN string) error {
	_, err := i.client.PutRolePermissionsBoundary(ctx, &iam.PutRolePermissionsBoundaryInput{
		RoleName:            aws.String(roleName),
		PermissionsBoundary: aws.String(policyARN),
	})
	return opError("iam PutRolePermissionsBoundary", roleName, err)
}

// ListRolePolicies returns the sorted names of the inline policies of a role.
func (i *RealIAM) ListRolePolicies(ctx context.Context, roleName string) ([]string, error) {
	out, err := i.client.ListRolePolicies(ctx, &iam.ListRolePoliciesInput{RoleName: aws.String(roleName)})
	if err != nil {
		return nil, opError("iam ListRolePolicies", roleName, err)
	}
	names := slices.Clone(out.PolicyNames)
	slices.Sort(names)
	return names, nil
}

// GetRolePolicy returns the document of one inline policy.
func (i *RealIAM) GetRolePolicy(ctx context.Context, roleName, policyName string) (string, error) {
	out, err := i.client.GetRolePolicy(ctx, &iam.GetRolePolicyInput{
		RoleName:   aws.String(roleName),
		PolicyName: aws.String(policyName),
	})
	if err != nil {
		return "", opError("iam GetRolePolicy", roleName, err)
	}
	return decodeIAMDocument("iam GetRolePolicy", roleName, out.PolicyDocument)
}

// PutRolePolicy writes one inline policy document.
func (i *RealIAM) PutRolePolicy(ctx context.Context, roleName, policyName, policy string) error {
	_, err := i.client.PutRolePolicy(ctx, &iam.PutRolePolicyInput{
		RoleName:       aws.String(roleName),
		PolicyName:     aws.String(policyName),
		PolicyDocument: aws.String(policy),
	})
	return opError("iam PutRolePolicy", roleName, err)
}

// ListAttachedRolePolicies returns the sorted ARNs attached to a role.
func (i *RealIAM) ListAttachedRolePolicies(ctx context.Context, roleName string) ([]string, error) {
	out, err := i.client.ListAttachedRolePolicies(ctx, &iam.ListAttachedRolePoliciesInput{RoleName: aws.String(roleName)})
	if err != nil {
		return nil, opError("iam ListAttachedRolePolicies", roleName, err)
	}
	arns := make([]string, 0, len(out.AttachedPolicies))
	for _, policy := range out.AttachedPolicies {
		arns = append(arns, aws.ToString(policy.PolicyArn))
	}
	slices.Sort(arns)
	return arns, nil
}

// AttachRolePolicy attaches a managed policy to a role.
func (i *RealIAM) AttachRolePolicy(ctx context.Context, roleName, policyARN string) error {
	_, err := i.client.AttachRolePolicy(ctx, &iam.AttachRolePolicyInput{
		RoleName:  aws.String(roleName),
		PolicyArn: aws.String(policyARN),
	})
	return opError("iam AttachRolePolicy", roleName, err)
}

// GetPolicyVersion returns the document of the default version of a managed
// policy, which needs two calls: GetPolicy resolves the default version ID and
// GetPolicyVersion reads it.
func (i *RealIAM) GetPolicyVersion(ctx context.Context, policyARN string) (string, error) {
	policy, err := i.client.GetPolicy(ctx, &iam.GetPolicyInput{PolicyArn: aws.String(policyARN)})
	if err != nil {
		return "", opError("iam GetPolicy", policyARN, err)
	}
	versionID := ""
	if policy.Policy != nil {
		versionID = aws.ToString(policy.Policy.DefaultVersionId)
	}
	out, err := i.client.GetPolicyVersion(ctx, &iam.GetPolicyVersionInput{
		PolicyArn: aws.String(policyARN),
		VersionId: aws.String(versionID),
	})
	if err != nil {
		return "", opError("iam GetPolicyVersion", policyARN, err)
	}
	if out.PolicyVersion == nil {
		return "", nil
	}
	return decodeIAMDocument("iam GetPolicyVersion", policyARN, out.PolicyVersion.Document)
}

// unescapeIAMDocument decodes a URL-encoded IAM document and keeps the raw
// value when it is not encoded, so a malformed document never hides a role.
func unescapeIAMDocument(raw string) string {
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return raw
	}
	return decoded
}

// decodeIAMDocument unescapes the URL-encoded policy document IAM returns, so
// callers always compare plain JSON. PathUnescape is used because IAM encodes
// spaces as %20 and a literal + must survive decoding.
func decodeIAMDocument(op, target string, document *string) (string, error) {
	raw := aws.ToString(document)
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return "", opError(op, target, fmt.Errorf("decode policy document: %w", err))
	}
	return decoded, nil
}

// SimulatePrincipalPolicy evaluates actions against the policies of
// policySourceARN, following the paginated EvaluationResults to the last page.
func (i *RealIAM) SimulatePrincipalPolicy(ctx context.Context, policySourceARN string, actions []string) ([]SimulationResult, error) {
	paginator := iam.NewSimulatePrincipalPolicyPaginator(i.client, &iam.SimulatePrincipalPolicyInput{
		PolicySourceArn: aws.String(policySourceARN),
		ActionNames:     actions,
	})
	var results []SimulationResult
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, opError("iam SimulatePrincipalPolicy", policySourceARN, err)
		}
		for _, result := range page.EvaluationResults {
			results = append(results, simulationResultFromSDK(result))
		}
	}
	return results, nil
}

// RealDynamo adapts the DynamoDB lock table to the DynamoAPI port.
type RealDynamo struct {
	client *dynamodb.Client
}

// DescribeTable returns the description of the lock table.
func (d *RealDynamo) DescribeTable(ctx context.Context, tableName string) (Table, error) {
	out, err := d.client.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: aws.String(tableName)})
	if err != nil {
		return Table{}, opError("dynamodb DescribeTable", tableName, err)
	}
	return tableFromSDK(out.Table), nil
}

// DescribePITR reports whether point-in-time recovery is enabled on a table.
func (d *RealDynamo) DescribePITR(ctx context.Context, tableName string) (bool, error) {
	out, err := d.client.DescribeContinuousBackups(ctx, &dynamodb.DescribeContinuousBackupsInput{TableName: aws.String(tableName)})
	if err != nil {
		return false, opError("dynamodb DescribeContinuousBackups", tableName, err)
	}
	return pitrEnabledFromSDK(out.ContinuousBackupsDescription), nil
}

// CreateTable creates the on-demand lock table tofuops expects, with SSE when a
// KMS key ARN is set.
func (d *RealDynamo) CreateTable(ctx context.Context, table Table) (Table, error) {
	input := &dynamodb.CreateTableInput{
		TableName: aws.String(table.Name),
		AttributeDefinitions: []dynamotypes.AttributeDefinition{{
			AttributeName: aws.String(table.KeyName),
			AttributeType: dynamotypes.ScalarAttributeType(table.KeyType),
		}},
		KeySchema: []dynamotypes.KeySchemaElement{{
			AttributeName: aws.String(table.KeyName),
			KeyType:       dynamotypes.KeyTypeHash,
		}},
		BillingMode: dynamotypes.BillingModePayPerRequest,
	}
	if table.KMSKeyARN != "" {
		input.SSESpecification = &dynamotypes.SSESpecification{
			Enabled:        aws.Bool(true),
			SSEType:        dynamotypes.SSETypeKms,
			KMSMasterKeyId: aws.String(table.KMSKeyARN),
		}
	}
	out, err := d.client.CreateTable(ctx, input)
	if err != nil {
		return Table{}, opError("dynamodb CreateTable", table.Name, err)
	}
	return tableFromSDK(out.TableDescription), nil
}

// EnablePITR turns point-in-time recovery on for the lock table.
func (d *RealDynamo) EnablePITR(ctx context.Context, tableName string) error {
	_, err := d.client.UpdateContinuousBackups(ctx, &dynamodb.UpdateContinuousBackupsInput{
		TableName: aws.String(tableName),
		PointInTimeRecoverySpecification: &dynamotypes.PointInTimeRecoverySpecification{
			PointInTimeRecoveryEnabled: aws.Bool(true),
		},
	})
	return opError("dynamodb UpdateContinuousBackups", tableName, err)
}

// PutDeletionProtection toggles deletion protection of the lock table.
func (d *RealDynamo) PutDeletionProtection(ctx context.Context, tableName string, enabled bool) error {
	_, err := d.client.UpdateTable(ctx, &dynamodb.UpdateTableInput{
		TableName:                 aws.String(tableName),
		DeletionProtectionEnabled: aws.Bool(enabled),
	})
	return opError("dynamodb UpdateTable", tableName, err)
}

// RealSSM adapts Parameter Store to the SSMAPI port.
type RealSSM struct {
	client *ssm.Client
}

// GetParameter returns the parameter with its decrypted value.
func (s *RealSSM) GetParameter(ctx context.Context, name string) (Parameter, error) {
	out, err := s.client.GetParameter(ctx, &ssm.GetParameterInput{
		Name:           aws.String(name),
		WithDecryption: aws.Bool(true),
	})
	if err != nil {
		return Parameter{}, opError("ssm GetParameter", name, err)
	}
	return parameterFromSDK(out.Parameter), nil
}

// PutParameter writes a parameter, replacing an existing one when overwrite is
// true.
func (s *RealSSM) PutParameter(ctx context.Context, parameter Parameter, overwrite bool) (Parameter, error) {
	paramType := parameter.Type
	if paramType == "" {
		paramType = ParameterTypeString
	}
	out, err := s.client.PutParameter(ctx, &ssm.PutParameterInput{
		Name:      aws.String(parameter.Name),
		Value:     aws.String(parameter.Value),
		Type:      ssmtypes.ParameterType(paramType),
		Overwrite: aws.Bool(overwrite),
	})
	if err != nil {
		return Parameter{}, opError("ssm PutParameter", parameter.Name, err)
	}
	return Parameter{
		Name:    parameter.Name,
		Value:   parameter.Value,
		Type:    paramType,
		Version: out.Version,
	}, nil
}

// RealSecretsManager adapts Secrets Manager to the SecretsManagerAPI port.
type RealSecretsManager struct {
	client *secretsmanager.Client
}

// GetSecretValue returns the current value of a secret.
func (s *RealSecretsManager) GetSecretValue(ctx context.Context, secretID string) (SecretValue, error) {
	out, err := s.client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(secretID)})
	if err != nil {
		return SecretValue{}, opError("secretsmanager GetSecretValue", secretID, err)
	}
	return secretValueFromSDK(out.ARN, out.Name, out.VersionId, out.SecretString), nil
}

// DescribeSecret returns the metadata of a secret, never its value.
func (s *RealSecretsManager) DescribeSecret(ctx context.Context, secretID string) (Secret, error) {
	out, err := s.client.DescribeSecret(ctx, &secretsmanager.DescribeSecretInput{SecretId: aws.String(secretID)})
	if err != nil {
		return Secret{}, opError("secretsmanager DescribeSecret", secretID, err)
	}
	return secretFromSDK(out.ARN, out.Name, out.Description), nil
}

// CreateSecret creates a secret with its first value.
func (s *RealSecretsManager) CreateSecret(ctx context.Context, secret Secret, value string) (Secret, error) {
	out, err := s.client.CreateSecret(ctx, &secretsmanager.CreateSecretInput{
		Name:         aws.String(secret.Name),
		Description:  optionalString(secret.Description),
		SecretString: aws.String(value),
	})
	if err != nil {
		return Secret{}, opError("secretsmanager CreateSecret", secret.Name, err)
	}
	return Secret{
		ARN:         aws.ToString(out.ARN),
		Name:        aws.ToString(out.Name),
		Description: secret.Description,
	}, nil
}

// PutSecretValue stores a new version of an existing secret.
func (s *RealSecretsManager) PutSecretValue(ctx context.Context, secretID, value string) (SecretValue, error) {
	out, err := s.client.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{
		SecretId:     aws.String(secretID),
		SecretString: aws.String(value),
	})
	if err != nil {
		return SecretValue{}, opError("secretsmanager PutSecretValue", secretID, err)
	}
	return SecretValue{
		ARN:       aws.ToString(out.ARN),
		Name:      aws.ToString(out.Name),
		VersionID: aws.ToString(out.VersionId),
		Value:     value,
	}, nil
}

// kmsTagsToSDK renders tags in key order, so the request is reproducible.
func kmsTagsToSDK(tags map[string]string) []kmstypes.Tag {
	keys := make([]string, 0, len(tags))
	for key := range tags {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	out := make([]kmstypes.Tag, 0, len(keys))
	for _, key := range keys {
		out = append(out, kmstypes.Tag{TagKey: aws.String(key), TagValue: aws.String(tags[key])})
	}
	return out
}
