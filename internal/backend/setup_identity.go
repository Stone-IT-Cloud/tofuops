package backend

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
)

// Identity step constants.
const (
	// KMSPolicyName is the only key policy tofuops manages.
	KMSPolicyName = "default"
	// kmsPolicyName is the only key policy tofuops manages.
	kmsPolicyName = KMSPolicyName
	// lockModeDynamoDB is the lock.mode that owns a DynamoDB lock table.
	lockModeDynamoDB = "dynamodb"
	// lockTableKeyName and lockTableKeyType describe the OpenTofu lock schema.
	lockTableKeyName = "LockID"
	lockTableKeyType = "S"
	// tagStack marks the environment a KMS key belongs to.
	tagStack = "stack"
	// kmsPolicyMaxAttempts bounds the retries of a transient KMS key policy
	// principal-propagation failure.
	kmsPolicyMaxAttempts = 4
	// kmsPolicyBaseDelay is the first backoff of that retry loop.
	kmsPolicyBaseDelay = 200 * time.Millisecond
)

// kmsPolicySleep waits for the retry delay, honoring context cancellation. Tests
// replace it to observe the backoff without waiting.
var kmsPolicySleep = sleepContext

// sleepContext waits for delay or returns the context error when it ends first.
func sleepContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// oidcThumbprints are the two well-known thumbprints of the GitHub Actions OIDC
// provider, kept for compatibility with IAM's create call.
var oidcThumbprints = []string{
	"6938fd4d98bab03faadb97b34396831e3780aea1",
	"1c58a3a8518e8759bf075b76b750d4f2df264fcd",
}

// resolvedKey is the KMS key ID and ARN resolved for one environment during a
// setup run.
type resolvedKey struct {
	id  string
	arn string
}

// CheckLockConflict refuses the lock.mode dynamodb plus an OpenTofu backend
// that declares use_lockfile = true. Both are lock mechanisms and the run must
// not choose silently. An empty repoRoot skips the check.
func CheckLockConflict(cfg *config.Config, repoRoot string) error {
	if cfg.Lock.Mode != lockModeDynamoDB || repoRoot == "" {
		return nil
	}
	repo, err := hclrepo.Load(repoRoot, cfg.Repo.TFDir, cfg.Repo.TFVarsDir)
	if err != nil {
		return err
	}
	if !repo.Backend.UseLockfile {
		return nil
	}
	source := repo.Backend.SourceFile
	if source == "" {
		source = "state.tf"
	}
	declaration := filepath.ToSlash(filepath.Join(cfg.Repo.TFDir, source))
	return exitcode.Usagef("tofuops.yaml sets lock.mode: %s but %s declares use_lockfile = true; remove use_lockfile or set lock.mode to s3",
		cfg.Lock.Mode, declaration)
}

// scopeEnvs returns the environments an env-scoped step reconciles.
func scopeEnvs(cfg *config.Config, env string) []string {
	if env != "" {
		return []string{env}
	}
	return cfg.Envs()
}

// roleARN returns the ARN IAM assigns to roleName in the configured account.
func roleARN(cfg *config.Config, roleName string) string {
	return fmt.Sprintf("arn:aws:iam::%s:role/%s", cfg.AccountID, roleName)
}

// RoleARN returns the ARN IAM assigns to roleName in the configured account.
func RoleARN(cfg *config.Config, roleName string) string {
	return roleARN(cfg, roleName)
}

// policiesEqual compares two policy documents after NormalizePolicy. A
// document that cannot be parsed never equals the desired one.
func policiesEqual(current, desired string) bool {
	currentNormalized, currentErr := NormalizePolicy(current)
	desiredNormalized, desiredErr := NormalizePolicy(desired)
	if currentErr != nil || desiredErr != nil {
		return false
	}
	return currentNormalized == desiredNormalized
}

// failAction records a failed action and returns the failure.
func failAction(rec *Reconciler, id, resource string, err error) error {
	rec.record(id, resource, ActionFailed, err.Error())
	return err
}

// stepKMS reconciles the per-environment KMS keys and aliases.
func stepKMS(ctx context.Context, rec *Reconciler, cfg *config.Config, opts Options) error {
	for _, env := range scopeEnvs(cfg, opts.Env) {
		if err := ensureKMSKey(ctx, rec, cfg, env); err != nil {
			return err
		}
		if err := ensureKMSAlias(ctx, rec, cfg, env); err != nil {
			return err
		}
	}
	return nil
}

// kmsDescription is the description of the environment state key.
func kmsDescription(cfg *config.Config, env string) string {
	return fmt.Sprintf("OpenTofu state encryption %s/%s", cfg.Project, env)
}

// KMSDescription returns the description of the environment state key.
func KMSDescription(cfg *config.Config, env string) string {
	return kmsDescription(cfg, env)
}

// kmsTags are the tags tofuops writes on a key it creates.
func kmsTags(cfg *config.Config, env string) map[string]string {
	return map[string]string{
		tagManagedBy: tagValueManagedBy,
		tagProject:   cfg.Project,
		tagStack:     env,
	}
}

// ensureKMSKey reconciles the state key of env: create it when missing, or
// repair its state, rotation and key policy when it exists.
func ensureKMSKey(ctx context.Context, rec *Reconciler, cfg *config.Config, env string) error {
	id := "kms:" + env
	resource := cfg.KMSAliasResourceARN(env)
	description := kmsDescription(cfg, env)
	meta, keyID, err := resolveKMSKey(ctx, rec.KMS, cfg.KMSAliasARN(env), description)
	if errors.Is(err, awsapi.ErrNotFound) {
		change := Change{Present: false, Equal: false}
		return rec.Ensure(id, resource, change, func() error {
			return createKMSKey(ctx, rec, cfg, env, description)
		})
	}
	if err != nil {
		return err
	}
	if meta.KeyState == awsapi.KeyStatePendingDeletion {
		return failAction(rec, id, resource, exitcode.AWSf(
			"KMS key %s of env %s is pending deletion; cancel the scheduled deletion in KMS before running setup again", keyID, env))
	}
	rec.storeKey(env, resolvedKey{id: keyID, arn: meta.ARN})
	return reconcileExistingKMSKey(ctx, rec, cfg, env, id, resource, meta, keyID)
}

// resolveKMSKey finds the managed key of env: the alias target when it carries
// the managed description, else any key with that description.
func resolveKMSKey(ctx context.Context, kms awsapi.KMSAPI, alias, description string) (awsapi.KeyMetadata, string, error) {
	target, err := kms.GetAlias(ctx, alias)
	var aliasMeta *awsapi.KeyMetadata
	if err == nil {
		meta, descErr := kms.DescribeKey(ctx, target)
		if descErr == nil {
			if meta.KeyID == "" {
				meta.KeyID = target
			}
			if meta.Description == description {
				return meta, target, nil
			}
			aliasMeta = &meta
		} else if !errors.Is(descErr, awsapi.ErrNotFound) {
			return awsapi.KeyMetadata{}, "", awsError("describe KMS key "+target, descErr)
		}
	} else if !errors.Is(err, awsapi.ErrNotFound) {
		return awsapi.KeyMetadata{}, "", awsError("read KMS alias "+alias, err)
	}
	found, findErr := findManagedKey(ctx, kms, description)
	if findErr == nil {
		return found, found.KeyID, nil
	}
	if !errors.Is(findErr, awsapi.ErrNotFound) {
		return awsapi.KeyMetadata{}, "", findErr
	}
	if aliasMeta != nil {
		return *aliasMeta, target, nil
	}
	return awsapi.KeyMetadata{}, "", awsapi.ErrNotFound
}

// findManagedKey lists the account keys and returns the one with description.
func findManagedKey(ctx context.Context, kms awsapi.KMSAPI, description string) (awsapi.KeyMetadata, error) {
	ids, err := kms.ListKeys(ctx)
	if err != nil {
		return awsapi.KeyMetadata{}, awsError("list KMS keys", err)
	}
	for _, id := range ids {
		meta, descErr := kms.DescribeKey(ctx, id)
		if errors.Is(descErr, awsapi.ErrNotFound) {
			continue
		}
		if descErr != nil {
			return awsapi.KeyMetadata{}, awsError("describe KMS key "+id, descErr)
		}
		if meta.KeyID == "" {
			meta.KeyID = id
		}
		if meta.Description == description {
			return meta, nil
		}
	}
	return awsapi.KeyMetadata{}, awsapi.ErrNotFound
}

// createKMSKey creates the environment key, turns rotation on and writes its
// key policy.
func createKMSKey(ctx context.Context, rec *Reconciler, cfg *config.Config, env, description string) error {
	meta, err := rec.KMS.CreateKey(ctx, description, awsapi.KeySpecSymmetricDefault, kmsTags(cfg, env))
	if err != nil {
		return awsError("create the KMS key of env "+env, err)
	}
	rec.storeKey(env, resolvedKey{id: meta.KeyID, arn: meta.ARN})
	if err := rec.KMS.EnableKeyRotation(ctx, meta.KeyID); err != nil {
		return awsError("enable KMS rotation for env "+env, err)
	}
	desired := KMSKeyPolicy(cfg, env, roleARN(cfg, cfg.PlanRoleName()), roleARN(cfg, cfg.DeployRoleName(env)))
	if err := putKMSKeyPolicy(ctx, rec.KMS, meta.KeyID, kmsPolicyName, desired); err != nil {
		return awsError("put the KMS key policy of env "+env, err)
	}
	return nil
}

// reconcileExistingKMSKey repairs an existing key: enable it, turn rotation on
// and restore its key policy.
func reconcileExistingKMSKey(ctx context.Context, rec *Reconciler, cfg *config.Config, env, id, resource string, meta awsapi.KeyMetadata, keyID string) error {
	desired := KMSKeyPolicy(cfg, env, roleARN(cfg, cfg.PlanRoleName()), roleARN(cfg, cfg.DeployRoleName(env)))
	current, policyErr := rec.KMS.GetKeyPolicy(ctx, keyID, kmsPolicyName)
	if policyErr != nil && !errors.Is(policyErr, awsapi.ErrNotFound) {
		return awsError("read the KMS key policy of "+keyID, policyErr)
	}
	policyEqual := policyErr == nil && policiesEqual(current, desired)
	rotation, rotationErr := rec.KMS.GetKeyRotationStatus(ctx, keyID)
	if rotationErr != nil {
		return awsError("read KMS rotation of "+keyID, rotationErr)
	}
	change := Change{Present: true, Equal: meta.Enabled && rotation && policyEqual}
	return rec.Ensure(id, resource, change, func() error {
		return repairKMSKey(ctx, rec, keyID, desired, meta.Enabled, rotation, policyEqual)
	})
}

// repairKMSKey applies the missing key repairs.
func repairKMSKey(ctx context.Context, rec *Reconciler, keyID, desired string, enabled, rotation, policyEqual bool) error {
	if !enabled {
		if err := rec.KMS.EnableKey(ctx, keyID); err != nil {
			return awsError("enable KMS key "+keyID, err)
		}
	}
	if !rotation {
		if err := rec.KMS.EnableKeyRotation(ctx, keyID); err != nil {
			return awsError("enable KMS rotation for "+keyID, err)
		}
	}
	if !policyEqual {
		if err := putKMSKeyPolicy(ctx, rec.KMS, keyID, kmsPolicyName, desired); err != nil {
			return awsError("put the KMS key policy of "+keyID, err)
		}
	}
	return nil
}

// putKMSKeyPolicy writes a key policy, retrying only the transient invalid
// principals rejection AWS returns while a newly created IAM role propagates.
func putKMSKeyPolicy(ctx context.Context, kms awsapi.KMSAPI, keyID, policyName, desired string) error {
	var err error
	for attempt := 0; attempt < kmsPolicyMaxAttempts; attempt++ {
		err = kms.PutKeyPolicy(ctx, keyID, policyName, desired)
		if err == nil || !errors.Is(err, awsapi.ErrPrincipalPropagation) || attempt == kmsPolicyMaxAttempts-1 {
			return err
		}
		if waitErr := kmsPolicySleep(ctx, kmsPolicyBaseDelay<<attempt); waitErr != nil {
			return waitErr
		}
	}
	return err
}

// ensureKMSAlias points the environment alias at the resolved key.
func ensureKMSAlias(ctx context.Context, rec *Reconciler, cfg *config.Config, env string) error {
	alias := cfg.KMSAliasARN(env)
	keyID := rec.keyID(env)
	current, err := rec.KMS.GetAlias(ctx, alias)
	if err != nil && !errors.Is(err, awsapi.ErrNotFound) {
		return awsError("read KMS alias "+alias, err)
	}
	present := err == nil
	change := Change{Present: present, Equal: present && keyID != "" && current == keyID}
	return rec.Ensure("kms-alias:"+env, alias, change, func() error {
		if keyID == "" {
			return exitcode.AWSf("the KMS key of env %s was not resolved", env)
		}
		return awsError("point KMS alias "+alias+" at "+keyID, rec.KMS.PutAlias(ctx, alias, keyID))
	})
}

// stepOIDC resolves the GitHub OIDC provider the role trust policies name:
// the configured ARN, an existing provider for the GitHub URL, or a new one.
func stepOIDC(ctx context.Context, rec *Reconciler, cfg *config.Config, _ Options) error {
	if cfg.GitHub.OIDCProviderARN != "" {
		return ensureConfiguredOIDC(ctx, rec, cfg)
	}
	return ensureDiscoveredOIDC(ctx, rec, cfg)
}

// ensureConfiguredOIDC reads the provider configured in tofuops.yaml.
func ensureConfiguredOIDC(ctx context.Context, rec *Reconciler, cfg *config.Config) error {
	arn := cfg.GitHub.OIDCProviderARN
	provider, err := rec.IAM.GetOpenIDConnectProvider(ctx, arn)
	if errors.Is(err, awsapi.ErrNotFound) {
		return failAction(rec, "oidc", arn, exitcode.AWSf(
			"the configured OIDC provider %s does not exist; create it in IAM or clear github.oidc_provider_arn", arn))
	}
	if err != nil {
		return awsError("read OIDC provider "+arn, err)
	}
	if provider.ARN == "" {
		provider.ARN = arn
	}
	return acceptOIDCProvider(rec, provider)
}

// ensureDiscoveredOIDC reuses an existing provider for the GitHub URL or
// creates one.
func ensureDiscoveredOIDC(ctx context.Context, rec *Reconciler, cfg *config.Config) error {
	arns, err := rec.IAM.ListOpenIDConnectProviders(ctx)
	if err != nil {
		return awsError("list IAM OIDC providers", err)
	}
	for _, arn := range arns {
		provider, getErr := rec.IAM.GetOpenIDConnectProvider(ctx, arn)
		if errors.Is(getErr, awsapi.ErrNotFound) {
			continue
		}
		if getErr != nil {
			return awsError("read OIDC provider "+arn, getErr)
		}
		if NormalizeOIDCProviderURL(provider.URL) != NormalizeOIDCProviderURL(oidcProviderURL) {
			continue
		}
		if provider.ARN == "" {
			provider.ARN = arn
		}
		return acceptOIDCProvider(rec, provider)
	}
	return createOIDCProvider(ctx, rec, cfg)
}

// NormalizeOIDCProviderURL returns the provider URL without scheme, trailing
// slash or case, so the host-only value IAM reports matches the GitHub URL.
func NormalizeOIDCProviderURL(rawURL string) string {
	normalized := strings.ToLower(strings.TrimSpace(rawURL))
	normalized = strings.TrimPrefix(normalized, "https://")
	normalized = strings.TrimPrefix(normalized, "http://")
	return strings.TrimRight(normalized, "/")
}

// acceptOIDCProvider records the resolved provider when it carries the AWS
// audience, or fails when it does not.
func acceptOIDCProvider(rec *Reconciler, provider awsapi.OpenIDProvider) error {
	if !slices.Contains(provider.ClientIDs, oidcAudience) {
		return failAction(rec, "oidc", provider.ARN, exitcode.AWSf(
			"OIDC provider %s does not list the audience %s; add it in IAM before running setup", provider.ARN, oidcAudience))
	}
	rec.oidcARN = provider.ARN
	return rec.Ensure("oidc", provider.ARN, Change{Present: true, Equal: true}, nil)
}

// createOIDCProvider registers the GitHub Actions OIDC provider.
func createOIDCProvider(ctx context.Context, rec *Reconciler, cfg *config.Config) error {
	expected := oidcProviderARN(cfg)
	rec.oidcARN = expected
	provider := awsapi.OpenIDProvider{
		URL:         oidcProviderURL,
		ClientIDs:   []string{oidcAudience},
		Thumbprints: slices.Clone(oidcThumbprints),
	}
	return rec.Ensure("oidc", expected, Change{Present: false, Equal: false}, func() error {
		arn, err := rec.IAM.CreateOpenIDConnectProvider(ctx, provider)
		if err != nil {
			return awsError("create the GitHub OIDC provider", err)
		}
		if arn != "" {
			rec.oidcARN = arn
		}
		return nil
	})
}

// rolePlan is one role and the inline policy and attachments it carries.
type rolePlan struct {
	roleID      string
	inlineID    string
	attachID    string
	name        string
	resource    string
	trust       string
	policyName  string
	policy      string
	attachments []string
}

// stepRoles reconciles the plan role and the deploy roles in scope: the role
// itself, its trust policy, its permissions boundary and its required managed
// attachments. It runs before stepKMS, because a KMS key policy names the role
// ARNs and KMS rejects a policy whose principal does not exist yet.
func stepRoles(ctx context.Context, rec *Reconciler, cfg *config.Config, opts Options) error {
	for _, plan := range buildRolePlans(ctx, rec, cfg, opts) {
		if err := ensureRole(ctx, rec, cfg, plan); err != nil {
			return err
		}
		if err := ensureRoleAttachments(ctx, rec, plan, plan.attachments); err != nil {
			return err
		}
	}
	return nil
}

// stepRolePolicies writes the managed inline policies of the roles. It runs
// after stepKMS, because the policies name the state key ARNs.
func stepRolePolicies(ctx context.Context, rec *Reconciler, cfg *config.Config, opts Options) error {
	for _, plan := range buildRolePlans(ctx, rec, cfg, opts) {
		if err := ensureInlinePolicy(ctx, rec, plan); err != nil {
			return err
		}
	}
	return nil
}

// buildRolePlans computes the desired role, trust policy and inline policy of
// the plan role and every deploy role in scope.
func buildRolePlans(ctx context.Context, rec *Reconciler, cfg *config.Config, opts Options) []rolePlan {
	trustCfg := *cfg
	trustCfg.GitHub.OIDCProviderARN = rec.resolvedOIDC(cfg)
	keyARNs := make([]string, 0, len(cfg.Envs()))
	for _, env := range cfg.Envs() {
		keyARNs = append(keyARNs, rec.resolvedKeyARN(ctx, cfg, env))
	}
	envs := scopeEnvs(cfg, opts.Env)
	plans := make([]rolePlan, 0, len(envs)+1)
	plans = append(plans, rolePlan{
		roleID:      "role:plan",
		inlineID:    "inline:plan",
		attachID:    "attach:plan",
		name:        cfg.PlanRoleName(),
		resource:    roleARN(cfg, cfg.PlanRoleName()),
		trust:       PlanTrust(&trustCfg),
		policyName:  cfg.PlanPolicyName(),
		policy:      PlanRolePolicy(cfg, keyARNs),
		attachments: RequiredPlanManagedPolicies(cfg),
	})
	for _, env := range envs {
		name := cfg.DeployRoleName(env)
		plans = append(plans, rolePlan{
			roleID:      "role:deploy:" + env,
			inlineID:    "inline:deploy:" + env,
			attachID:    "attach:deploy:" + env,
			name:        name,
			resource:    roleARN(cfg, name),
			trust:       DeployTrust(&trustCfg, env),
			policyName:  cfg.DeployPolicyName(),
			policy:      DeployRolePolicy(cfg, env, rec.keyARN(env)),
			attachments: RequiredDeployManagedPolicies(cfg),
		})
	}
	return plans
}

// ensureRole creates a missing role or repairs its trust policy and permissions
// boundary.
func ensureRole(ctx context.Context, rec *Reconciler, cfg *config.Config, plan rolePlan) error {
	boundary := cfg.Deploy.PermissionsBoundaryARN
	role, err := rec.IAM.GetRole(ctx, plan.name)
	if errors.Is(err, awsapi.ErrNotFound) {
		return rec.Ensure(plan.roleID, plan.resource, Change{Present: false, Equal: false}, func() error {
			return createIAMRole(ctx, rec, plan, boundary)
		})
	}
	if err != nil {
		return awsError("read IAM role "+plan.name, err)
	}
	trustEqual := policiesEqual(role.AssumeRolePolicy, plan.trust)
	boundaryEqual := boundary == "" || role.PermissionsBoundary == boundary
	change := Change{Present: true, Equal: trustEqual && boundaryEqual}
	return rec.Ensure(plan.roleID, plan.resource, change, func() error {
		return repairIAMRole(ctx, rec, plan, boundary, trustEqual, boundaryEqual)
	})
}

// createIAMRole creates one role with its trust policy and boundary.
func createIAMRole(ctx context.Context, rec *Reconciler, plan rolePlan, boundary string) error {
	_, err := rec.IAM.CreateRole(ctx, awsapi.Role{
		Name:                plan.name,
		AssumeRolePolicy:    plan.trust,
		PermissionsBoundary: boundary,
	})
	return awsError("create IAM role "+plan.name, err)
}

// repairIAMRole writes the missing trust policy and permissions boundary.
func repairIAMRole(ctx context.Context, rec *Reconciler, plan rolePlan, boundary string, trustEqual, boundaryEqual bool) error {
	if !trustEqual {
		if err := rec.IAM.UpdateAssumeRolePolicy(ctx, plan.name, plan.trust); err != nil {
			return awsError("update the trust policy of role "+plan.name, err)
		}
	}
	if !boundaryEqual {
		if err := rec.IAM.PutRolePermissionsBoundary(ctx, plan.name, boundary); err != nil {
			return awsError("attach the permissions boundary to role "+plan.name, err)
		}
	}
	return nil
}

// ensureInlinePolicy writes the managed inline policy when it is missing or
// differs from the desired document. Foreign inline policies are never touched.
func ensureInlinePolicy(ctx context.Context, rec *Reconciler, plan rolePlan) error {
	current, err := rec.IAM.GetRolePolicy(ctx, plan.name, plan.policyName)
	present := true
	if errors.Is(err, awsapi.ErrNotFound) {
		present = false
		current = ""
	} else if err != nil {
		return awsError("read the inline policy "+plan.policyName+" of role "+plan.name, err)
	}
	equal := present && policiesEqual(current, plan.policy)
	change := Change{Present: present, Equal: equal}
	return rec.Ensure(plan.inlineID, plan.resource, change, func() error {
		return awsError("put the inline policy "+plan.policyName+" on role "+plan.name,
			rec.IAM.PutRolePolicy(ctx, plan.name, plan.policyName, plan.policy))
	})
}

// ensureRoleAttachments attaches the missing required managed policies. Extra
// policies found attached are preserved: setup never detaches.
func ensureRoleAttachments(ctx context.Context, rec *Reconciler, plan rolePlan, required []string) error {
	attached, err := rec.IAM.ListAttachedRolePolicies(ctx, plan.name)
	if errors.Is(err, awsapi.ErrNotFound) {
		attached = nil
	} else if err != nil {
		return awsError("list the attached policies of role "+plan.name, err)
	}
	missing := missingPolicies(required, attached)
	change := Change{Present: len(attached) > 0, Equal: len(missing) == 0}
	return rec.Ensure(plan.attachID, plan.resource, change, func() error {
		for _, arn := range missing {
			if attachErr := rec.IAM.AttachRolePolicy(ctx, plan.name, arn); attachErr != nil {
				return awsError("attach managed policy "+arn+" to role "+plan.name, attachErr)
			}
		}
		return nil
	})
}

// missingPolicies returns the required ARNs that are not attached yet.
func missingPolicies(required, attached []string) []string {
	var missing []string
	for _, arn := range required {
		if !slices.Contains(attached, arn) {
			missing = append(missing, arn)
		}
	}
	return missing
}

// stepDynamoDB reconciles the optional DynamoDB lock table. It issues no
// DynamoDB call when the lock mode is not dynamodb.
func stepDynamoDB(ctx context.Context, rec *Reconciler, cfg *config.Config, _ Options) error {
	if cfg.Lock.Mode != lockModeDynamoDB {
		return nil
	}
	name := cfg.Lock.DynamoDBTable
	resource := fmt.Sprintf("arn:aws:dynamodb:%s:%s:table/%s", cfg.Region, cfg.AccountID, name)
	table, err := rec.Dynamo.DescribeTable(ctx, name)
	if errors.Is(err, awsapi.ErrNotFound) {
		return rec.Ensure("dynamodb", resource, Change{Present: false, Equal: false}, func() error {
			return createLockTable(ctx, rec, name)
		})
	}
	if err != nil {
		return awsError("describe the DynamoDB lock table "+name, err)
	}
	pitr, err := rec.Dynamo.DescribePITR(ctx, name)
	if err != nil {
		return awsError("read point-in-time recovery of the DynamoDB lock table "+name, err)
	}
	change := Change{Present: true, Equal: pitr && table.DeletionProtection}
	return rec.Ensure("dynamodb", resource, change, func() error {
		return repairLockTable(ctx, rec, name, pitr, table.DeletionProtection)
	})
}

// createLockTable creates the on-demand lock table with PITR and deletion
// protection on, so a second run is a no-op.
func createLockTable(ctx context.Context, rec *Reconciler, name string) error {
	_, err := rec.Dynamo.CreateTable(ctx, awsapi.Table{
		Name:    name,
		KeyName: lockTableKeyName,
		KeyType: lockTableKeyType,
	})
	if err != nil {
		return awsError("create the DynamoDB lock table "+name, err)
	}
	return repairLockTable(ctx, rec, name, false, false)
}

// repairLockTable enables point-in-time recovery and deletion protection when
// either is off. It never changes the billing mode or deletes the table.
func repairLockTable(ctx context.Context, rec *Reconciler, name string, pitr, deletionProtection bool) error {
	if !pitr {
		if err := rec.Dynamo.EnablePITR(ctx, name); err != nil {
			return awsError("enable point-in-time recovery of the DynamoDB lock table "+name, err)
		}
	}
	if !deletionProtection {
		if err := rec.Dynamo.PutDeletionProtection(ctx, name, true); err != nil {
			return awsError("enable deletion protection of the DynamoDB lock table "+name, err)
		}
	}
	return nil
}

// storeKey records the resolved key of one environment.
func (r *Reconciler) storeKey(env string, key resolvedKey) {
	if r.keys == nil {
		r.keys = map[string]resolvedKey{}
	}
	r.keys[env] = key
}

// keyARN returns the resolved key ARN of env, or an empty string.
// resolvedKeyARN returns the key ARN of env: the one this run created or
// repaired, or the one of the existing key its alias points at, read without
// writing anything. An environment whose key does not exist yet yields an empty
// string. The read only fills the plan role policy, so the policy lists key
// ARNs (the only resource an IAM policy can authorise KMS actions on) for every
// environment even on an --env run.
func (r *Reconciler) resolvedKeyARN(ctx context.Context, cfg *config.Config, env string) string {
	if arn := r.keyARN(env); arn != "" {
		return arn
	}
	if r.KMS == nil {
		return ""
	}
	keyID, err := r.KMS.GetAlias(ctx, cfg.KMSAliasARN(env))
	if err != nil {
		return ""
	}
	meta, err := r.KMS.DescribeKey(ctx, keyID)
	if err != nil {
		return ""
	}
	return meta.ARN
}

func (r *Reconciler) keyARN(env string) string {
	if r.keys == nil {
		return ""
	}
	return r.keys[env].arn
}

// keyID returns the resolved key ID of env, or an empty string.
func (r *Reconciler) keyID(env string) string {
	if r.keys == nil {
		return ""
	}
	return r.keys[env].id
}

// resolvedOIDC returns the OIDC provider ARN trust policies use in this run.
func (r *Reconciler) resolvedOIDC(cfg *config.Config) string {
	if r.oidcARN != "" {
		return r.oidcARN
	}
	return oidcProviderARN(cfg)
}
