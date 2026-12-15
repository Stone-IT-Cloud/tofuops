package check

import (
	"context"
	"errors"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/backend"
)

// resolveEnvKey finds the managed KMS key of env the same way setup does:
// the alias target when its description matches, else any key carrying the
// managed description, else the alias target.
func resolveEnvKey(ctx context.Context, env *Env, name string) (awsapi.KeyMetadata, string, error) {
	kms := env.Ports.KMS()
	desc := backend.KMSDescription(env.Cfg, name)
	aliasMeta, target, aliasErr := aliasKey(ctx, kms, env.Cfg.KMSAliasARN(name))
	if aliasErr != nil && !errors.Is(aliasErr, awsapi.ErrNotFound) {
		return awsapi.KeyMetadata{}, "", aliasErr
	}
	if aliasErr == nil && aliasMeta.Description == desc {
		return aliasMeta, target, nil
	}
	found, findErr := findKeyByDescription(ctx, kms, desc)
	if findErr == nil {
		return found, found.KeyID, nil
	}
	if !errors.Is(findErr, awsapi.ErrNotFound) {
		return awsapi.KeyMetadata{}, "", findErr
	}
	if aliasErr == nil {
		return aliasMeta, target, nil
	}
	return awsapi.KeyMetadata{}, "", awsapi.ErrNotFound
}

// aliasKey returns the key metadata an alias points at.
func aliasKey(ctx context.Context, kms awsapi.KMSAPI, alias string) (awsapi.KeyMetadata, string, error) {
	target, err := kms.GetAlias(ctx, alias)
	if err != nil {
		return awsapi.KeyMetadata{}, "", err
	}
	meta, err := kms.DescribeKey(ctx, target)
	if err != nil {
		return awsapi.KeyMetadata{}, target, err
	}
	if meta.KeyID == "" {
		meta.KeyID = target
	}
	return meta, target, nil
}

// findKeyByDescription lists every account key and returns the managed one.
func findKeyByDescription(ctx context.Context, kms awsapi.KMSAPI, desc string) (awsapi.KeyMetadata, error) {
	ids, err := kms.ListKeys(ctx)
	if err != nil {
		return awsapi.KeyMetadata{}, err
	}
	for _, id := range ids {
		meta, descErr := kms.DescribeKey(ctx, id)
		if errors.Is(descErr, awsapi.ErrNotFound) {
			continue
		}
		if descErr != nil {
			return awsapi.KeyMetadata{}, descErr
		}
		if meta.KeyID == "" {
			meta.KeyID = id
		}
		if meta.Description == desc {
			return meta, nil
		}
	}
	return awsapi.KeyMetadata{}, awsapi.ErrNotFound
}

// checkKMSKeyEnabled requires the env key to exist, be enabled and not be
// pending deletion.
func checkKMSKeyEnabled(ctx context.Context, env *Env, check Check) *Finding {
	resource := env.Cfg.KMSAliasResourceARN(env.Env)
	meta, _, err := resolveEnvKey(ctx, env, env.Env)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, resource, "KMS key missing", "KMS key exists and is enabled")
		}
		return portFailure(check, resource, err)
	}
	if meta.KeyState == awsapi.KeyStatePendingDeletion {
		return failureFix(check, resource, "key state="+meta.KeyState, "key state=enabled",
			"cancel the scheduled key deletion in KMS, then run `tofuops setup`")
	}
	if !meta.Enabled || meta.KeyState == "Disabled" {
		return failure(check, resource, "key state=disabled", "key state=enabled")
	}
	return nil
}

// checkKMSRotation requires automatic rotation on the env key.
func checkKMSRotation(ctx context.Context, env *Env, check Check) *Finding {
	resource := env.Cfg.KMSAliasResourceARN(env.Env)
	_, keyID, err := resolveEnvKey(ctx, env, env.Env)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return nil
		}
		return portFailure(check, resource, err)
	}
	rotation, err := env.Ports.KMS().GetKeyRotationStatus(ctx, keyID)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, resource, "rotation=unknown", "rotation=enabled")
		}
		return portFailure(check, resource, err)
	}
	if !rotation {
		return failure(check, resource, "rotation=disabled", "rotation=enabled")
	}
	return nil
}

// checkKMSAlias requires the env alias to point at the env key.
func checkKMSAlias(ctx context.Context, env *Env, check Check) *Finding {
	alias := env.Cfg.KMSAliasARN(env.Env)
	target, err := env.Ports.KMS().GetAlias(ctx, alias)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, alias, "alias missing", "alias points at the env KMS key")
		}
		return portFailure(check, alias, err)
	}
	_, keyID, err := resolveEnvKey(ctx, env, env.Env)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, alias, "alias points at "+target+" but the env key is missing",
				"alias points at the env KMS key")
		}
		return portFailure(check, alias, err)
	}
	if target != keyID {
		return failure(check, alias, "alias points at "+target, "alias points at "+keyID)
	}
	return nil
}

// checkKMSPolicy warns when the key policy never names the deploy role ARN.
func checkKMSPolicy(ctx context.Context, env *Env, check Check) *Finding {
	resource := env.Cfg.KMSAliasResourceARN(env.Env)
	_, keyID, err := resolveEnvKey(ctx, env, env.Env)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return nil
		}
		return portFailure(check, resource, err)
	}
	policy, err := env.Ports.KMS().GetKeyPolicy(ctx, keyID, backend.KMSPolicyName)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			deployARN := backend.RoleARN(env.Cfg, env.Cfg.DeployRoleName(env.Env))
			return failure(check, resource, "key policy absent", "key policy references "+deployARN)
		}
		return portFailure(check, resource, err)
	}
	deployARN := backend.RoleARN(env.Cfg, env.Cfg.DeployRoleName(env.Env))
	if !strings.Contains(policy, deployARN) {
		return failure(check, resource, "deploy role ARN "+deployARN+" not referenced",
			"key policy references "+deployARN)
	}
	return nil
}
