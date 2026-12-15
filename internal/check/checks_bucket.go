package check

import (
	"context"
	"errors"
	"fmt"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/backend"
)

const managedByTag = "managed-by"

// bucketURL returns the s3:// URL naming the state bucket.
func bucketURL(env *Env) string {
	return "s3://" + env.Cfg.Bucket()
}

// checkBucketExists verifies the bucket exists in the configured region.
func checkBucketExists(ctx context.Context, env *Env, check Check) *Finding {
	cfg, api, resource := env.Cfg, env.Ports.Bucket(), bucketURL(env)
	if err := api.HeadBucket(ctx, cfg.Bucket()); err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, resource, "bucket missing", "bucket exists in "+cfg.Region)
		}
		return portFailure(check, resource, err)
	}
	region, err := api.GetBucketLocation(ctx, cfg.Bucket())
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, resource, "bucket missing", "bucket exists in "+cfg.Region)
		}
		return portFailure(check, resource, err)
	}
	if region != cfg.Region {
		return failure(check, resource, "region="+region, "region="+cfg.Region)
	}
	return nil
}

// checkBucketVersioning requires versioning to be Enabled.
func checkBucketVersioning(ctx context.Context, env *Env, check Check) *Finding {
	status, err := env.Ports.Bucket().GetVersioning(ctx, env.Cfg.Bucket())
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, bucketURL(env), "bucket missing", "versioning=Enabled")
		}
		return portFailure(check, bucketURL(env), err)
	}
	if status != awsapi.VersioningEnabled {
		observed := string(status)
		if observed == "" {
			observed = "unset"
		}
		return failure(check, bucketURL(env), "versioning="+observed, "versioning=Enabled")
	}
	return nil
}

// checkBucketEncryption compares the bucket encryption with state.sse.
func checkBucketEncryption(ctx context.Context, env *Env, check Check) *Finding {
	encryption, err := env.Ports.Bucket().GetEncryption(ctx, env.Cfg.Bucket())
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, bucketURL(env), "encryption=none",
				"algorithm="+env.Cfg.State.SSE+" bucket_key=true")
		}
		return portFailure(check, bucketURL(env), err)
	}
	if encryption.Algorithm != env.Cfg.State.SSE || !encryption.BucketKeyEnabled {
		observed := fmt.Sprintf("algorithm=%s bucket_key=%t", encryption.Algorithm, encryption.BucketKeyEnabled)
		expected := fmt.Sprintf("algorithm=%s bucket_key=true", env.Cfg.State.SSE)
		return failure(check, bucketURL(env), observed, expected)
	}
	return nil
}

// checkBucketPublicAccess requires all four public access block flags.
func checkBucketPublicAccess(ctx context.Context, env *Env, check Check) *Finding {
	block, err := env.Ports.Bucket().GetPublicAccessBlock(ctx, env.Cfg.Bucket())
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, bucketURL(env), "public access block absent", publicAccessText(backend.DesiredPublicAccessBlock()))
		}
		return portFailure(check, bucketURL(env), err)
	}
	desired := backend.DesiredPublicAccessBlock()
	if block != desired {
		return failure(check, bucketURL(env), publicAccessText(block), publicAccessText(desired))
	}
	return nil
}

// publicAccessText renders the four public access flags deterministically.
func publicAccessText(block awsapi.PublicAccessBlock) string {
	return fmt.Sprintf("block_public_acls=%t ignore_public_acls=%t block_public_policy=%t restrict_public_buckets=%t",
		block.BlockPublicACLs, block.IgnorePublicACLs, block.BlockPublicPolicy, block.RestrictPublicBuckets)
}

// checkBucketOwnership requires BucketOwnerEnforced.
func checkBucketOwnership(ctx context.Context, env *Env, check Check) *Finding {
	controls, err := env.Ports.Bucket().GetOwnershipControls(ctx, env.Cfg.Bucket())
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, bucketURL(env), "ownership controls absent", "ownership="+awsapi.OwnershipBucketOwnerEnforced)
		}
		return portFailure(check, bucketURL(env), err)
	}
	desired := backend.DesiredOwnership()
	if controls != desired {
		return failure(check, bucketURL(env), "ownership="+controls.ObjectOwnership,
			"ownership="+desired.ObjectOwnership)
	}
	return nil
}

// checkBucketPolicy verifies the current policy already equals the merged one.
func checkBucketPolicy(ctx context.Context, env *Env, check Check) *Finding {
	bucket := env.Cfg.Bucket()
	existing, err := env.Ports.Bucket().GetBucketPolicy(ctx, bucket)
	if err != nil && !errors.Is(err, awsapi.ErrNotFound) {
		return portFailure(check, bucketURL(env), err)
	}
	if errors.Is(err, awsapi.ErrNotFound) {
		existing = ""
	}
	desired := backend.BucketPolicy(bucket, env.Cfg)
	merged, mergeErr := backend.MergeBucketPolicy(existing, desired)
	if mergeErr != nil {
		return failureFix(check, bucketURL(env), mergeErr.Error(),
			"valid bucket policy containing TofuopsDenyInsecureTransport for the bucket ARNs",
			"fix the bucket policy JSON or remove the invalid policy, then run `tofuops setup`")
	}
	if existing == "" {
		return failure(check, bucketURL(env), "bucket policy absent",
			"TofuopsDenyInsecureTransport for the bucket and its objects")
	}
	currentNorm, currentErr := backend.NormalizePolicy(existing)
	mergedNorm, mergedErr := backend.NormalizePolicy(merged)
	if currentErr != nil || mergedErr != nil {
		return failure(check, bucketURL(env), "bucket policy is not valid JSON",
			"TofuopsDenyInsecureTransport for the bucket and its objects")
	}
	if currentNorm != mergedNorm {
		return failure(check, bucketURL(env),
			"bucket policy lacks TofuopsDenyInsecureTransport with the current bucket ARNs",
			"the merged TofuopsDenyInsecureTransport statement for the bucket ARNs")
	}
	return nil
}

// checkBucketLifecycle requires the two managed lifecycle rules.
func checkBucketLifecycle(ctx context.Context, env *Env, check Check) *Finding {
	rules, err := env.Ports.Bucket().GetLifecycle(ctx, env.Cfg.Bucket())
	desired := backend.LifecycleRules(env.Cfg)
	expected := fmt.Sprintf("expire_noncurrent_days>=%d abort_incomplete_multipart_days<=%d",
		desired.ExpireNoncurrentVersionDays, desired.AbortIncompleteMultipartUploadDays)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, bucketURL(env), "lifecycle configuration absent", expected)
		}
		return portFailure(check, bucketURL(env), err)
	}
	if rules.ExpireNoncurrentVersionDays < desired.ExpireNoncurrentVersionDays ||
		rules.AbortIncompleteMultipartUploadDays <= 0 ||
		rules.AbortIncompleteMultipartUploadDays > desired.AbortIncompleteMultipartUploadDays {
		observed := fmt.Sprintf("expire_noncurrent_days=%d abort_incomplete_multipart_days=%d",
			rules.ExpireNoncurrentVersionDays, rules.AbortIncompleteMultipartUploadDays)
		return failure(check, bucketURL(env), observed, expected)
	}
	return nil
}

// checkBucketTags warns when the managed-by tag is missing.
func checkBucketTags(ctx context.Context, env *Env, check Check) *Finding {
	tags, err := env.Ports.Bucket().GetBucketTags(ctx, env.Cfg.Bucket())
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, bucketURL(env), "bucket tags absent", managedByTag+"=tofuops")
		}
		return portFailure(check, bucketURL(env), err)
	}
	value, present := tags[managedByTag]
	if !present || value != "tofuops" {
		observed := "missing"
		if present {
			observed = managedByTag + "=" + value
		}
		return failure(check, bucketURL(env), observed, managedByTag+"=tofuops")
	}
	return nil
}
