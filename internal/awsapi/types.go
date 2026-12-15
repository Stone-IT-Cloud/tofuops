package awsapi

import "time"

// VersioningStatus is the versioning state of a bucket. The empty status means
// the bucket has never had versioning configured.
type VersioningStatus string

// Bucket versioning states.
const (
	// VersioningUnset is a bucket without a versioning configuration.
	VersioningUnset VersioningStatus = ""
	// VersioningEnabled keeps every object version.
	VersioningEnabled VersioningStatus = "Enabled"
	// VersioningSuspended keeps existing versions and stops new ones.
	VersioningSuspended VersioningStatus = "Suspended"
)

// KeySpec is the type of a KMS key.
type KeySpec string

// KMS key specs used by tofuops.
const (
	// KeySpecSymmetricDefault is the default 256-bit symmetric key that SSE-KMS
	// on S3 requires.
	KeySpecSymmetricDefault KeySpec = "SYMMETRIC_DEFAULT"
)

// KeyStatePendingDeletion is the KMS key state of a key scheduled for deletion.
// Setup never cancels the deletion: it stops and tells the operator.
const KeyStatePendingDeletion = "PendingDeletion"

// Encryption algorithms for a bucket's default server-side encryption.
const (
	// EncryptionAES256 is SSE-S3.
	EncryptionAES256 = "AES256"
	// EncryptionKMS is SSE-KMS, which needs Encryption.KMSKeyID.
	EncryptionKMS = "aws:kms"
)

// Bucket ownership rules accepted by S3.
const (
	// OwnershipBucketOwnerEnforced disables ACLs and makes the bucket owner own
	// every object.
	OwnershipBucketOwnerEnforced = "BucketOwnerEnforced"
	// OwnershipBucketOwnerPreferred hands ACL-enabled objects to the bucket owner.
	OwnershipBucketOwnerPreferred = "BucketOwnerPreferred"
	// OwnershipObjectWriter keeps the uploading account as the object owner.
	OwnershipObjectWriter = "ObjectWriter"
)

// SSM parameter types.
const (
	// ParameterTypeString is an unencrypted SSM parameter.
	ParameterTypeString = "String"
	// ParameterTypeSecureString is an SSM parameter encrypted with KMS.
	ParameterTypeSecureString = "SecureString"
)

// Identity is the caller identity STS reports for the current credentials.
type Identity struct {
	Account string
	ARN     string
	UserID  string
}

// SimulationResult is the simulated IAM decision for one action of a principal.
// Decision carries the raw evaluation decision ("allowed", "explicitDeny" or
// "implicitDeny") so a caller can report it without importing SDK types.
type SimulationResult struct {
	Action   string
	Allowed  bool
	Decision string
}

// ObjectMeta describes one stored object version without its body.
type ObjectMeta struct {
	VersionID    string
	ETag         string
	Size         int64
	LastModified time.Time
}

// ObjectVersion is one entry of a bucket version listing. DeleteMarker marks a
// version that only records the deletion of its key.
type ObjectVersion struct {
	Key          string
	VersionID    string
	ETag         string
	Size         int64
	IsLatest     bool
	LastModified time.Time
	DeleteMarker bool
}

// PutOptions are the optional inputs of an object write.
type PutOptions struct {
	// IfNoneMatch makes the write conditional: "*" fails with
	// ErrPreconditionFailed when the key already exists, any other value fails
	// when the current ETag differs.
	IfNoneMatch string
	// IfMatch makes the write conditional on the current ETag: the write fails
	// with ErrPreconditionFailed when the key is missing or its ETag differs,
	// which is how a caller replaces exactly the object it read.
	IfMatch string
	// VersionID is the version the caller believes it is replacing. S3 assigns
	// versions on write and has no request field for it, so the real adapter
	// carries it without sending it and the fakes ignore it.
	VersionID string
	// ContentType is the MIME type stored with the object.
	ContentType string
	// ServerSideEncryption is the explicit server-side encryption algorithm of
	// the object, such as "AES256". An empty value leaves the object under the
	// bucket default encryption.
	ServerSideEncryption string
}

// LifecycleRules is the typed model of the lifecycle rules tofuops manages on
// the state bucket: abort incomplete multipart uploads and expire noncurrent
// object versions. A zero day count leaves that rule out.
type LifecycleRules struct {
	Prefix                             string
	AbortIncompleteMultipartUploadDays int32
	ExpireNoncurrentVersionDays        int32
}

// Encryption is the default server-side encryption of a bucket.
type Encryption struct {
	Algorithm        string
	KMSKeyID         string
	BucketKeyEnabled bool
}

// PublicAccessBlock is the S3 Block Public Access configuration of a bucket.
type PublicAccessBlock struct {
	BlockPublicACLs       bool
	IgnorePublicACLs      bool
	BlockPublicPolicy     bool
	RestrictPublicBuckets bool
}

// OwnershipControls is the object ownership setting of a bucket.
type OwnershipControls struct {
	ObjectOwnership string
}

// TrustPolicy describes the GitHub Actions OIDC trust relationship of a role.
// The caller renders it into the assume-role policy document it puts on the
// role, so the exact JSON layout belongs to the caller that owns the rule.
type TrustPolicy struct {
	ProviderARN  string
	ProviderHost string
	Audience     string
	Subjects     []string
}

// OpenIDProvider is a GitHub OIDC identity provider registered in IAM.
type OpenIDProvider struct {
	ARN         string
	URL         string
	ClientIDs   []string
	Thumbprints []string
}

// Role is an IAM role with the trust policy tofuops manages for it.
type Role struct {
	Name                string
	ARN                 string
	ID                  string
	Description         string
	AssumeRolePolicy    string
	PermissionsBoundary string
	Tags                map[string]string
}

// KeyMetadata describes a KMS key without exposing SDK types.
type KeyMetadata struct {
	KeyID       string
	ARN         string
	Description string
	Spec        KeySpec
	Enabled     bool
	KeyState    string
}

// Table describes the DynamoDB lock table.
type Table struct {
	Name               string
	ARN                string
	Status             string
	KeyName            string
	KeyType            string
	KMSKeyARN          string
	DeletionProtection bool
	PITREnabled        bool
}

// Parameter is an SSM parameter, including its value.
type Parameter struct {
	Name    string
	Value   string
	Type    string
	Version int64
}

// Secret is the metadata of a Secrets Manager secret, never its value.
type Secret struct {
	ARN         string
	Name        string
	Description string
}

// SecretValue is one version of a secret. Its Value is returned to the caller
// that asked for it and must never reach the audit log or an error message.
type SecretValue struct {
	ARN       string
	Name      string
	VersionID string
	Value     string
}

// Alias is one KMS alias and the key it points at.
type Alias struct {
	Name        string
	TargetKeyID string
}

// ManagedPolicy is an IAM managed policy.
type ManagedPolicy struct {
	ARN  string
	Name string
}

// HostedZone is one Route 53 hosted zone, with the zone ID without the
// /hostedzone/ prefix.
type HostedZone struct {
	ID   string
	Name string
}

// RecordSet is one Route 53 resource record set of a zone.
type RecordSet struct {
	ZoneID        string
	Name          string
	Type          string
	SetIdentifier string
}

// Certificate is one ACM certificate.
type Certificate struct {
	ARN        string
	DomainName string
}

// Distribution is one CloudFront distribution.
type Distribution struct {
	ID      string
	Comment string
}

// NamedID is one discovered AWS object carrying an id and a name.
type NamedID struct {
	ID   string
	Name string
}

// Stage is one stage of an API Gateway v2 API.
type Stage struct {
	APIID string
	Name  string
}

// Route is one route of an API Gateway v2 API, with its route key.
type Route struct {
	APIID string
	ID    string
	Key   string
}

// Function is one Lambda function.
type Function struct {
	Name string
}

// WebACL is one WAFv2 web ACL of a scope.
type WebACL struct {
	ID    string
	Name  string
	ARN   string
	Scope string
}
