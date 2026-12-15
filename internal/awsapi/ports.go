package awsapi

import "context"

// STSAPI is the port over AWS Security Token Service.
type STSAPI interface {
	// CallerIdentity returns the identity of the current credentials.
	CallerIdentity(ctx context.Context) (Identity, error)
}

// BucketAPI is the port over S3: the state bucket and its objects.
type BucketAPI interface {
	// HeadBucket reports whether the bucket exists and is readable.
	HeadBucket(ctx context.Context, bucket string) error
	// CreateBucket creates the bucket in region.
	CreateBucket(ctx context.Context, bucket, region string) error
	// GetVersioning returns the versioning status of the bucket.
	GetVersioning(ctx context.Context, bucket string) (VersioningStatus, error)
	// PutVersioning sets the versioning status of the bucket.
	PutVersioning(ctx context.Context, bucket string, status VersioningStatus) error
	// GetEncryption returns the default encryption of the bucket, or
	// ErrNotFound when none is configured.
	GetEncryption(ctx context.Context, bucket string) (Encryption, error)
	// PutEncryption sets the default encryption of the bucket.
	PutEncryption(ctx context.Context, bucket string, encryption Encryption) error
	// GetPublicAccessBlock returns the Block Public Access settings, or
	// ErrNotFound when none are configured.
	GetPublicAccessBlock(ctx context.Context, bucket string) (PublicAccessBlock, error)
	// PutPublicAccessBlock sets the Block Public Access settings.
	PutPublicAccessBlock(ctx context.Context, bucket string, block PublicAccessBlock) error
	// GetOwnershipControls returns the object ownership settings, or
	// ErrNotFound when none are configured.
	GetOwnershipControls(ctx context.Context, bucket string) (OwnershipControls, error)
	// PutOwnershipControls sets the object ownership settings.
	PutOwnershipControls(ctx context.Context, bucket string, controls OwnershipControls) error
	// GetBucketPolicy returns the bucket policy document, or ErrNotFound when
	// the bucket has no policy.
	GetBucketPolicy(ctx context.Context, bucket string) (string, error)
	// PutBucketPolicy replaces the bucket policy document.
	PutBucketPolicy(ctx context.Context, bucket, policy string) error
	// GetLifecycle returns the lifecycle rules tofuops manages, or ErrNotFound
	// when the bucket has no lifecycle configuration.
	GetLifecycle(ctx context.Context, bucket string) (LifecycleRules, error)
	// PutLifecycle replaces the lifecycle configuration of the bucket.
	PutLifecycle(ctx context.Context, bucket string, rules LifecycleRules) error
	// GetBucketTags returns the bucket tags, or ErrNotFound when the bucket has
	// none.
	GetBucketTags(ctx context.Context, bucket string) (map[string]string, error)
	// PutBucketTags replaces the bucket tags.
	PutBucketTags(ctx context.Context, bucket string, tags map[string]string) error
	// GetBucketLocation returns the region of the bucket.
	GetBucketLocation(ctx context.Context, bucket string) (string, error)
	// HeadObject returns the metadata of one object version, or ErrNotFound
	// when it does not exist. An empty versionID selects the latest version.
	HeadObject(ctx context.Context, bucket, key, versionID string) (ObjectMeta, error)
	// GetObject returns the metadata and the body of one object version.
	GetObject(ctx context.Context, bucket, key, versionID string) (ObjectMeta, []byte, error)
	// PutObject writes body and returns the metadata of the new version.
	PutObject(ctx context.Context, bucket, key string, body []byte, opts PutOptions) (ObjectMeta, error)
	// DeleteObject removes one object version. An empty versionID deletes the
	// whole key, leaving a delete marker when the bucket is versioned.
	DeleteObject(ctx context.Context, bucket, key, versionID string) error
	// ListObjectVersions returns every version under prefix, following
	// pagination to the end.
	ListObjectVersions(ctx context.Context, bucket, prefix string) ([]ObjectVersion, error)
	// DeleteObjects removes versions in batches of 1000 keys.
	DeleteObjects(ctx context.Context, bucket string, versions []ObjectVersion) error
	// DeleteBucket removes an empty bucket.
	DeleteBucket(ctx context.Context, bucket string) error
	// ListBuckets returns the sorted names of every bucket of the account.
	ListBuckets(ctx context.Context) ([]string, error)
	// GetBucketLogging reports whether logging is configured, answering false
	// when the bucket has no logging configuration.
	GetBucketLogging(ctx context.Context, bucket string) (bool, error)
	// GetBucketACL reports whether the bucket ACL is readable.
	GetBucketACL(ctx context.Context, bucket string) (bool, error)
	// GetBucketWebsite reports whether a website configuration exists.
	GetBucketWebsite(ctx context.Context, bucket string) (bool, error)
	// GetBucketCORS reports whether a CORS configuration exists.
	GetBucketCORS(ctx context.Context, bucket string) (bool, error)
	// GetBucketObjectLock reports whether an object lock configuration exists.
	GetBucketObjectLock(ctx context.Context, bucket string) (bool, error)
	// GetBucketReplication reports whether a replication configuration exists.
	GetBucketReplication(ctx context.Context, bucket string) (bool, error)
}

// KMSAPI is the port over AWS Key Management Service.
type KMSAPI interface {
	// DescribeKey returns the metadata of a key, or ErrNotFound.
	DescribeKey(ctx context.Context, keyID string) (KeyMetadata, error)
	// CreateKey creates a key with the given description, spec and tags.
	CreateKey(ctx context.Context, description string, spec KeySpec, tags map[string]string) (KeyMetadata, error)
	// EnableKey turns a disabled key back on.
	EnableKey(ctx context.Context, keyID string) error
	// EnableKeyRotation turns automatic rotation on for a key.
	EnableKeyRotation(ctx context.Context, keyID string) error
	// GetKeyRotationStatus reports whether automatic rotation is on.
	GetKeyRotationStatus(ctx context.Context, keyID string) (bool, error)
	// ListKeys returns the IDs of every KMS key of the account and region.
	ListKeys(ctx context.Context) ([]string, error)
	// GetAlias returns the key ID an alias points to, or ErrNotFound.
	GetAlias(ctx context.Context, alias string) (string, error)
	// PutAlias points the alias at keyID, creating it or moving it.
	PutAlias(ctx context.Context, alias, keyID string) error
	// GetKeyPolicy returns the named key policy document, or ErrNotFound.
	GetKeyPolicy(ctx context.Context, keyID, policyName string) (string, error)
	// PutKeyPolicy replaces the named key policy document.
	PutKeyPolicy(ctx context.Context, keyID, policyName, policy string) error
	// TagResource adds tags to a key.
	TagResource(ctx context.Context, keyID string, tags map[string]string) error
	// ListAliases returns every alias of the account and region.
	ListAliases(ctx context.Context) ([]Alias, error)
}

// IAMAPI is the port over AWS Identity and Access Management.
type IAMAPI interface {
	// GetOpenIDConnectProvider returns the provider registered under arn, or
	// ErrNotFound.
	GetOpenIDConnectProvider(ctx context.Context, providerARN string) (OpenIDProvider, error)
	// ListOpenIDConnectProviders returns the ARNs of every provider.
	ListOpenIDConnectProviders(ctx context.Context) ([]string, error)
	// CreateOpenIDConnectProvider registers provider and returns its ARN.
	CreateOpenIDConnectProvider(ctx context.Context, provider OpenIDProvider) (string, error)
	// GetRole returns the role with its trust policy and tags, or ErrNotFound.
	GetRole(ctx context.Context, roleName string) (Role, error)
	// CreateRole creates a role and returns it with the ARN IAM assigned.
	CreateRole(ctx context.Context, role Role) (Role, error)
	// UpdateAssumeRolePolicy replaces the trust policy of a role.
	UpdateAssumeRolePolicy(ctx context.Context, roleName, policy string) error
	// PutRolePermissionsBoundary sets the permissions boundary of a role.
	PutRolePermissionsBoundary(ctx context.Context, roleName, policyARN string) error
	// ListRolePolicies returns the names of the inline policies of a role.
	ListRolePolicies(ctx context.Context, roleName string) ([]string, error)
	// GetRolePolicy returns the document of one inline policy, or ErrNotFound.
	GetRolePolicy(ctx context.Context, roleName, policyName string) (string, error)
	// PutRolePolicy writes one inline policy document.
	PutRolePolicy(ctx context.Context, roleName, policyName, policy string) error
	// ListAttachedRolePolicies returns the ARNs attached to a role.
	ListAttachedRolePolicies(ctx context.Context, roleName string) ([]string, error)
	// AttachRolePolicy attaches a managed policy to a role.
	AttachRolePolicy(ctx context.Context, roleName, policyARN string) error
	// GetPolicyVersion returns the document of the default version of a managed
	// policy, or ErrNotFound.
	GetPolicyVersion(ctx context.Context, policyARN string) (string, error)
	// ListRoles returns every role of the account with its ARN and tags.
	ListRoles(ctx context.Context) ([]Role, error)
	// ListPolicies returns every customer managed policy of the account.
	ListPolicies(ctx context.Context) ([]ManagedPolicy, error)
	// ListInstanceProfiles returns the sorted names of every instance profile.
	ListInstanceProfiles(ctx context.Context) ([]string, error)
	// SimulatePrincipalPolicy evaluates actions against the policies of
	// policySourceARN without performing them. It is read-only: AWS changes
	// nothing, and the adapter reports a refusal to simulate as ErrAccessDenied.
	SimulatePrincipalPolicy(ctx context.Context, policySourceARN string, actions []string) ([]SimulationResult, error)
}

// DynamoAPI is the port over the DynamoDB lock table.
type DynamoAPI interface {
	// DescribeTable returns the table description, or ErrNotFound.
	DescribeTable(ctx context.Context, tableName string) (Table, error)
	// DescribePITR reports whether point-in-time recovery is enabled, or
	// ErrNotFound when the table does not exist.
	DescribePITR(ctx context.Context, tableName string) (bool, error)
	// CreateTable creates the lock table and returns its description.
	CreateTable(ctx context.Context, table Table) (Table, error)
	// EnablePITR turns point-in-time recovery on for a table.
	EnablePITR(ctx context.Context, tableName string) error
	// PutDeletionProtection toggles deletion protection of a table.
	PutDeletionProtection(ctx context.Context, tableName string, enabled bool) error
	// ListTables returns the sorted names of every table of the account and
	// region.
	ListTables(ctx context.Context) ([]string, error)
}

// SSMAPI is the port over AWS Systems Manager Parameter Store.
type SSMAPI interface {
	// GetParameter returns the parameter with its value, or ErrNotFound.
	GetParameter(ctx context.Context, name string) (Parameter, error)
	// PutParameter writes the parameter, replacing an existing one only when
	// overwrite is true.
	PutParameter(ctx context.Context, parameter Parameter, overwrite bool) (Parameter, error)
	// DescribeParameters returns the sorted names of every parameter. It never
	// reads a value.
	DescribeParameters(ctx context.Context) ([]string, error)
}

// SecretsManagerAPI is the port over AWS Secrets Manager.
type SecretsManagerAPI interface {
	// GetSecretValue returns the current value of a secret, or ErrNotFound.
	GetSecretValue(ctx context.Context, secretID string) (SecretValue, error)
	// DescribeSecret returns the metadata of a secret, or ErrNotFound.
	DescribeSecret(ctx context.Context, secretID string) (Secret, error)
	// CreateSecret creates a secret with its first value.
	CreateSecret(ctx context.Context, secret Secret, value string) (Secret, error)
	// PutSecretValue stores a new version of an existing secret.
	PutSecretValue(ctx context.Context, secretID, value string) (SecretValue, error)
	// ListSecrets returns the metadata of every secret, never a value.
	ListSecrets(ctx context.Context) ([]Secret, error)
}
