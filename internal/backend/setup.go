package backend

import (
	"context"
	"errors"
	"maps"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// Options configure one setup run.
type Options struct {
	// Env limits the env-scoped steps (KMS key and deploy role) to one
	// environment. Bucket-level, OIDC, plan role and conflict steps always run;
	// an empty Env runs every environment.
	Env string
	// DryRun reports what the run would change and writes nothing, not even
	// the lock.
	DryRun bool
	// Holder is the caller ARN the setup lock document records.
	Holder string
	// Repo is the OpenTofu repository path used by the lock-mode conflict rule.
	// Empty skips the rule.
	Repo string
}

// step is one named step of the setup reconciliation.
type step struct {
	id  string
	run func(ctx context.Context, rec *Reconciler, cfg *config.Config, opts Options) error
}

// setupSteps is the fixed order every setup run follows: bucket existence →
// bucket location → versioning → public access block → ownership → bucket
// policy → lifecycle → tags → OIDC provider → roles and their attachments →
// KMS keys and aliases → bucket default encryption → role inline policies →
// DynamoDB lock table. Encryption follows KMS so a fresh account with
// state.sse aws:kms converges in one run. Each step is idempotent on its own.
var setupSteps = []step{
	{"bucket", stepBucket},
	{"bucket-location", stepBucketLocation},
	{"versioning", stepVersioning},
	{"public-access-block", stepPublicAccessBlock},
	{"ownership", stepOwnership},
	{"bucket-policy", stepBucketPolicy},
	{"lifecycle", stepLifecycle},
	{"tags", stepTags},
	{"oidc", stepOIDC},
	{"roles", stepRoles},
	{"kms", stepKMS},
	{"encryption", stepEncryption},
	{"role-inlines", stepRolePolicies},
	{"dynamodb", stepDynamoDB},
}

// lockStepCount is how many leading steps run before the lock is taken: the
// lock object lives inside the state bucket, so the bucket must exist, live in
// cfg.region and have versioning enabled before setup can lock it. Enabling
// versioning is idempotent and never disables it, and it must precede the lock
// because a lock written to an unversioned bucket has no version to release:
// its release would then leave a delete marker that hides a successor's lock. A
// region mismatch therefore refuses the run without a single write, not even
// versioning or the lock.
const lockStepCount = 3

// CheckAccount verifies that the AWS credentials belong to the account
// tofuops.yaml targets and returns the caller identity. It issues one read
// (CallerIdentity) and runs before any write of the run.
func CheckAccount(ctx context.Context, cfg *config.Config, ports Ports) (awsapi.Identity, error) {
	identity, err := ports.STS.CallerIdentity(ctx)
	if err != nil {
		return awsapi.Identity{}, awsError("read the caller identity", err)
	}
	if identity.Account != cfg.AccountID {
		return identity, exitcode.Usagef("the AWS credentials belong to account %s but tofuops.yaml targets account %s; use the credentials of the configured account",
			identity.Account, cfg.AccountID)
	}
	return identity, nil
}

// Run reconciles the state bucket of cfg and returns the actions it recorded,
// in step order. It takes the setup lock once the bucket exists in cfg.region,
// releases it when the run ends and stops at the first failure. The caller
// verifies the AWS account with CheckAccount before calling Run.
func Run(ctx context.Context, cfg *config.Config, opts Options, ports Ports) ([]Action, error) {
	if err := CheckLockConflict(cfg, opts.Repo); err != nil {
		return nil, err
	}
	if _, err := DesiredEncryption(cfg, encryptionKeyID(cfg, opts)); err != nil {
		return nil, err
	}
	rec := &Reconciler{DryRun: opts.DryRun, Ports: ports}
	if actions, err := rec.runSteps(ctx, cfg, opts, setupSteps[:lockStepCount]); err != nil {
		return actions, err
	}
	if opts.DryRun {
		return rec.runSteps(ctx, cfg, opts, setupSteps[lockStepCount:])
	}
	release, err := Acquire(ctx, ports.Bucket, cfg.Bucket(), opts.Holder)
	if err != nil {
		return rec.Actions, err
	}
	actions, runErr := rec.runSteps(ctx, cfg, opts, setupSteps[lockStepCount:])
	if releaseErr := release(); releaseErr != nil && runErr == nil {
		return actions, releaseErr
	}
	return actions, runErr
}

// s3URL names the state bucket in the action report.
func s3URL(bucket string) string { return "s3://" + bucket }

// bucketARN names a bucket in an IAM policy resource.
func bucketARN(bucket string) string { return "arn:aws:s3:::" + bucket }

// stepBucket makes the state bucket exist: HeadBucket first, CreateBucket only
// when it is missing.
func stepBucket(ctx context.Context, rec *Reconciler, cfg *config.Config, _ Options) error {
	bucket := cfg.Bucket()
	err := rec.Bucket.HeadBucket(ctx, bucket)
	if err == nil {
		return rec.Ensure("bucket", s3URL(bucket), Change{Present: true, Equal: true}, nil)
	}
	if !errors.Is(err, awsapi.ErrNotFound) {
		return awsError("head bucket "+bucket, err)
	}
	return rec.Ensure("bucket", s3URL(bucket), Change{Present: false, Equal: false}, func() error {
		return createBucket(ctx, rec.Bucket, bucket, cfg.Region)
	})
}

// createBucket creates the state bucket. A name that is taken globally is a
// configuration error to fix in tofuops.yaml, never something to retry.
func createBucket(ctx context.Context, bucket awsapi.BucketAPI, name, region string) error {
	if err := bucket.CreateBucket(ctx, name, region); err != nil {
		if errors.Is(err, awsapi.ErrAlreadyExists) {
			return exitcode.Usagef("bucket %s is already taken globally; set another name in state.bucket in tofuops.yaml", name)
		}
		return awsError("create bucket "+name, err)
	}
	return nil
}

// stepBucketLocation guards the run: a bucket that lives in another region
// cannot be moved, so the run stops before it writes anything. A bucket that
// does not exist yet is created in cfg.region by stepBucket and a dry run on a
// fresh account has no location to read, so neither case records an action.
func stepBucketLocation(ctx context.Context, rec *Reconciler, cfg *config.Config, _ Options) error {
	bucket := cfg.Bucket()
	region, err := rec.Bucket.GetBucketLocation(ctx, bucket)
	if errors.Is(err, awsapi.ErrNotFound) {
		return nil
	}
	if err != nil {
		return awsError("read the location of bucket "+bucket, err)
	}
	if region != cfg.Region {
		return exitcode.Usagef("bucket %s lives in %s but tofuops.yaml configures region %s; a bucket cannot be moved between regions, so choose a new state.bucket",
			bucket, region, cfg.Region)
	}
	return nil
}

// stepVersioning keeps versioning enabled. The only status tofuops ever writes
// is Enabled: suspended versioning would lose history.
func stepVersioning(ctx context.Context, rec *Reconciler, cfg *config.Config, _ Options) error {
	bucket := cfg.Bucket()
	status, readErr := rec.Bucket.GetVersioning(ctx, bucket)
	current, present, err := presentValue(status, readErr, "read the versioning of bucket "+bucket)
	if err != nil {
		return err
	}
	// An unset status reads as present from the port but means the bucket has
	// never had versioning configured, so the step creates it.
	change := Change{Present: present && current != awsapi.VersioningUnset, Equal: current == awsapi.VersioningEnabled}
	return rec.Ensure("versioning", s3URL(bucket), change, func() error {
		return awsError("put the versioning of bucket "+bucket, rec.Bucket.PutVersioning(ctx, bucket, awsapi.VersioningEnabled))
	})
}

// encryptionKeyID returns the deterministic KMS alias ARN the bucket default
// encryption uses when state.sse is aws:kms: the alias of the env in scope, or
// of the first configured environment.
func encryptionKeyID(cfg *config.Config, opts Options) string {
	env := opts.Env
	if env == "" {
		env = cfg.Envs()[0]
	}
	return cfg.KMSAliasResourceARN(env)
}

// stepEncryption reconciles the default encryption of the state bucket. It
// runs after stepKMS and uses the env alias ARN, so a fresh account with
// state.sse aws:kms converges in one run without any tfvars key.
func stepEncryption(ctx context.Context, rec *Reconciler, cfg *config.Config, opts Options) error {
	bucket := cfg.Bucket()
	desired, err := DesiredEncryption(cfg, encryptionKeyID(cfg, opts))
	if err != nil {
		return err
	}
	value, readErr := rec.Bucket.GetEncryption(ctx, bucket)
	current, present, err := presentValue(value, readErr, "read the encryption of bucket "+bucket)
	if err != nil {
		return err
	}
	change := Change{Present: present, Equal: encryptionEqual(current, desired)}
	return rec.Ensure("encryption", s3URL(bucket), change, func() error {
		return awsError("put the encryption of bucket "+bucket, rec.Bucket.PutEncryption(ctx, bucket, desired))
	})
}

// encryptionEqual compares the algorithm, the bucket key flag and, for aws:kms,
// the key id.
func encryptionEqual(current, desired awsapi.Encryption) bool {
	if current.Algorithm != desired.Algorithm || current.BucketKeyEnabled != desired.BucketKeyEnabled {
		return false
	}
	if desired.Algorithm == awsapi.EncryptionKMS {
		return current.KMSKeyID == desired.KMSKeyID
	}
	return true
}

// stepPublicAccessBlock turns every Block Public Access flag on.
func stepPublicAccessBlock(ctx context.Context, rec *Reconciler, cfg *config.Config, _ Options) error {
	bucket := cfg.Bucket()
	value, readErr := rec.Bucket.GetPublicAccessBlock(ctx, bucket)
	current, present, err := presentValue(value, readErr, "read the public access block of bucket "+bucket)
	if err != nil {
		return err
	}
	desired := DesiredPublicAccessBlock()
	return rec.Ensure("public-access-block", s3URL(bucket), Change{Present: present, Equal: current == desired}, func() error {
		return awsError("put the public access block of bucket "+bucket, rec.Bucket.PutPublicAccessBlock(ctx, bucket, desired))
	})
}

// stepOwnership keeps the bucket on BucketOwnerEnforced, so every object belongs
// to the bucket owner and ACLs stay disabled.
func stepOwnership(ctx context.Context, rec *Reconciler, cfg *config.Config, _ Options) error {
	bucket := cfg.Bucket()
	value, readErr := rec.Bucket.GetOwnershipControls(ctx, bucket)
	current, present, err := presentValue(value, readErr, "read the ownership controls of bucket "+bucket)
	if err != nil {
		return err
	}
	desired := DesiredOwnership()
	return rec.Ensure("ownership", s3URL(bucket), Change{Present: present, Equal: current == desired}, func() error {
		return awsError("put the ownership controls of bucket "+bucket, rec.Bucket.PutOwnershipControls(ctx, bucket, desired))
	})
}

// stepBucketPolicy merges the managed statement into the policy the bucket
// already has and writes the result only when the canonical JSON differs. A
// policy tofuops cannot parse is a hard error: an unknown document is never
// overwritten.
func stepBucketPolicy(ctx context.Context, rec *Reconciler, cfg *config.Config, _ Options) error {
	bucket := cfg.Bucket()
	existing, readErr := rec.Bucket.GetBucketPolicy(ctx, bucket)
	if readErr != nil && !errors.Is(readErr, awsapi.ErrNotFound) {
		return awsError("read the bucket policy of "+bucket, readErr)
	}
	merged, err := MergeBucketPolicy(existing, BucketPolicy(bucket, cfg))
	if err != nil {
		return exitcode.Usagef("bucket %s: %v", bucket, err)
	}
	change := Change{Present: existing != "", Equal: canonicalJSON(existing) == canonicalJSON(merged)}
	return rec.Ensure("bucket-policy", s3URL(bucket), change, func() error {
		return awsError("put the bucket policy of "+bucket, rec.Bucket.PutBucketPolicy(ctx, bucket, merged))
	})
}

// stepLifecycle keeps the managed lifecycle rules: expire noncurrent versions
// after 90 days and abort incomplete multipart uploads after 7 days.
func stepLifecycle(ctx context.Context, rec *Reconciler, cfg *config.Config, _ Options) error {
	bucket := cfg.Bucket()
	value, readErr := rec.Bucket.GetLifecycle(ctx, bucket)
	current, present, err := presentValue(value, readErr, "read the lifecycle of bucket "+bucket)
	if err != nil {
		return err
	}
	desired := LifecycleRules(cfg)
	return rec.Ensure("lifecycle", s3URL(bucket), Change{Present: present, Equal: current == desired}, func() error {
		return awsError("put the lifecycle of bucket "+bucket, rec.Bucket.PutLifecycle(ctx, bucket, desired))
	})
}

// stepTags merges the tofuops tags into the bucket tags, keeping every tag the
// operator owns.
func stepTags(ctx context.Context, rec *Reconciler, cfg *config.Config, _ Options) error {
	bucket := cfg.Bucket()
	value, readErr := rec.Bucket.GetBucketTags(ctx, bucket)
	current, present, err := presentValue(value, readErr, "read the tags of bucket "+bucket)
	if err != nil {
		return err
	}
	merged := MergeTags(current, Tags(cfg))
	return rec.Ensure("tags", s3URL(bucket), Change{Present: present, Equal: maps.Equal(current, merged)}, func() error {
		return awsError("put the tags of bucket "+bucket, rec.Bucket.PutBucketTags(ctx, bucket, merged))
	})
}
