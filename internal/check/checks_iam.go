package check

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/backend"
)

// policiesEqual compares two policy documents after NormalizePolicy.
func policiesEqual(current, desired string) bool {
	currentNorm, currentErr := backend.NormalizePolicy(current)
	desiredNorm, desiredErr := backend.NormalizePolicy(desired)
	return currentErr == nil && desiredErr == nil && currentNorm == desiredNorm
}

// envKeyARNs resolves the KMS key ARN of each configured env read-only; an
// env whose key cannot be resolved contributes an empty string.
func envKeyARNs(ctx context.Context, env *Env) []string {
	arns := make([]string, 0, len(env.Cfg.Envs()))
	for _, name := range env.Cfg.Envs() {
		arns = append(arns, envKeyARN(ctx, env, name))
	}
	return arns
}

// envKeyARN resolves one env key ARN through its alias, read-only.
func envKeyARN(ctx context.Context, env *Env, name string) string {
	kms := env.Ports.KMS()
	keyID, err := kms.GetAlias(ctx, env.Cfg.KMSAliasARN(name))
	if err != nil {
		return ""
	}
	meta, err := kms.DescribeKey(ctx, keyID)
	if err != nil {
		return ""
	}
	return meta.ARN
}

// checkOIDC verifies the configured or discovered GitHub OIDC provider.
func checkOIDC(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	iam := env.Ports.IAM()
	if cfg.GitHub.OIDCProviderARN != "" {
		provider, err := iam.GetOpenIDConnectProvider(ctx, cfg.GitHub.OIDCProviderARN)
		if err != nil {
			if errors.Is(err, awsapi.ErrNotFound) {
				return failure(check, cfg.GitHub.OIDCProviderARN, "OIDC provider missing",
					"OIDC provider exists with audience "+backend.OIDCAudience)
			}
			return portFailure(check, cfg.GitHub.OIDCProviderARN, err)
		}
		return checkOIDCAudience(check, provider)
	}
	arns, err := iam.ListOpenIDConnectProviders(ctx)
	if err != nil {
		return portFailure(check, "oidc", err)
	}
	for _, arn := range arns {
		provider, getErr := iam.GetOpenIDConnectProvider(ctx, arn)
		if errors.Is(getErr, awsapi.ErrNotFound) {
			continue
		}
		if getErr != nil {
			return portFailure(check, arn, getErr)
		}
		if backend.NormalizeOIDCProviderURL(provider.URL) != backend.NormalizeOIDCProviderURL(backend.OIDCProviderURL) {
			continue
		}
		if provider.ARN == "" {
			provider.ARN = arn
		}
		return checkOIDCAudience(check, provider)
	}
	return failure(check, "oidc", "no OIDC provider for "+backend.OIDCProviderURL,
		"GitHub OIDC provider registered with audience "+backend.OIDCAudience)
}

// checkOIDCAudience requires the sts.amazonaws.com client id.
func checkOIDCAudience(check Check, provider awsapi.OpenIDProvider) *Finding {
	if slices.Contains(provider.ClientIDs, backend.OIDCAudience) {
		return nil
	}
	return failure(check, provider.ARN, "client_ids="+strings.Join(provider.ClientIDs, ","),
		"client id list contains "+backend.OIDCAudience)
}

// checkPlanRole verifies the plan role, its trust policy and its inline policy.
func checkPlanRole(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	roleName := cfg.PlanRoleName()
	resource := "role:" + roleName
	role, err := env.Ports.IAM().GetRole(ctx, roleName)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, resource, "role missing", "plan role exists with the desired trust and inline policy")
		}
		return portFailure(check, resource, err)
	}
	if !policiesEqual(role.AssumeRolePolicy, backend.PlanTrust(cfg)) {
		return failure(check, resource, "trust policy differs", "trust policy equals backend.PlanTrust")
	}
	desired := backend.PlanRolePolicy(cfg, envKeyARNs(ctx, env))
	current, policyErr := env.Ports.IAM().GetRolePolicy(ctx, roleName, cfg.PlanPolicyName())
	if policyErr != nil {
		if errors.Is(policyErr, awsapi.ErrNotFound) {
			return failure(check, resource, "inline policy "+cfg.PlanPolicyName()+" missing",
				"inline policy equals backend.PlanRolePolicy")
		}
		return portFailure(check, resource, policyErr)
	}
	if !policiesEqual(current, desired) {
		return failure(check, resource, "inline policy "+cfg.PlanPolicyName()+" differs",
			"inline policy equals backend.PlanRolePolicy")
	}
	return nil
}

// checkDeployRole verifies the deploy role of one env.
func checkDeployRole(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	roleName := cfg.DeployRoleName(env.Env)
	resource := "role:" + roleName
	role, err := env.Ports.IAM().GetRole(ctx, roleName)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, resource, "role missing", "deploy role exists with the desired trust and inline policy")
		}
		return portFailure(check, resource, err)
	}
	subject := fmt.Sprintf("repo:%s/%s:environment:%s", cfg.GitHub.Org, cfg.GitHub.Repo, env.Env)
	if !policiesEqual(role.AssumeRolePolicy, backend.DeployTrust(cfg, env.Env)) {
		return failure(check, resource, "trust policy differs", "sub "+subject+" with audience "+backend.OIDCAudience)
	}
	desired := backend.DeployRolePolicy(cfg, env.Env, envKeyARN(ctx, env, env.Env))
	current, policyErr := env.Ports.IAM().GetRolePolicy(ctx, roleName, cfg.DeployPolicyName())
	if policyErr != nil {
		if errors.Is(policyErr, awsapi.ErrNotFound) {
			return failure(check, resource, "inline policy "+cfg.DeployPolicyName()+" missing",
				"inline policy equals backend.DeployRolePolicy")
		}
		return portFailure(check, resource, policyErr)
	}
	if !policiesEqual(current, desired) {
		return failure(check, resource, "inline policy "+cfg.DeployPolicyName()+" differs",
			"inline policy equals backend.DeployRolePolicy")
	}
	return nil
}

// checkPermissionsBoundary requires the configured boundary on the deploy role.
func checkPermissionsBoundary(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	if cfg.Deploy.PermissionsBoundaryARN == "" {
		return nil
	}
	roleName := cfg.DeployRoleName(env.Env)
	resource := "role:" + roleName
	role, err := env.Ports.IAM().GetRole(ctx, roleName)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, resource, "role missing", "permissions_boundary="+cfg.Deploy.PermissionsBoundaryARN)
		}
		return portFailure(check, resource, err)
	}
	if role.PermissionsBoundary != cfg.Deploy.PermissionsBoundaryARN {
		observed := role.PermissionsBoundary
		if observed == "" {
			observed = "none"
		}
		return failure(check, resource, "permissions_boundary="+observed,
			"permissions_boundary="+cfg.Deploy.PermissionsBoundaryARN)
	}
	return nil
}

// checkInlinePolicies compares the managed inline policies with the desired ones.
func checkInlinePolicies(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	planDesired := backend.PlanRolePolicy(cfg, envKeyARNs(ctx, env))
	if finding := checkInlinePolicy(ctx, env, check, cfg.PlanRoleName(), cfg.PlanPolicyName(), planDesired); finding != nil {
		return finding
	}
	for _, name := range scopedEnvs(cfg, env.Env) {
		desired := backend.DeployRolePolicy(cfg, name, envKeyARN(ctx, env, name))
		if finding := checkInlinePolicy(ctx, env, check, cfg.DeployRoleName(name), cfg.DeployPolicyName(), desired); finding != nil {
			return finding
		}
	}
	return nil
}

// checkInlinePolicy compares one role's inline policy with desired.
func checkInlinePolicy(ctx context.Context, env *Env, check Check, roleName, policyName, desired string) *Finding {
	resource := "role:" + roleName
	current, err := env.Ports.IAM().GetRolePolicy(ctx, roleName, policyName)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, resource, "inline policy "+policyName+" missing",
				"inline policy "+policyName+" equals the desired document (normalised JSON)")
		}
		return portFailure(check, resource, err)
	}
	if !policiesEqual(current, desired) {
		return failure(check, resource, "inline policy "+policyName+" differs",
			"inline policy "+policyName+" equals the desired document (normalised JSON)")
	}
	return nil
}

// foreignPolicyIssue is one role carrying policies tofuops does not manage.
type foreignPolicyIssue struct {
	resource string
	detail   string
}

// managedRole is one role, the inline policy name tofuops owns and the managed
// policies the configuration declares for it.
type managedRole struct {
	name            string
	managedInline   string
	allowedAttached []string
}

// checkForeignPolicies warns about inline or attached policies tofuops does not
// manage on the managed roles.
func checkForeignPolicies(ctx context.Context, env *Env, check Check) *Finding {
	issues, portFinding := collectForeignPolicies(ctx, env, check)
	if portFinding != nil {
		return portFinding
	}
	if len(issues) == 0 {
		return nil
	}
	return foreignFinding(check, issues)
}

// managedRoleNames returns the plan role and the deploy roles in scope.
func managedRoleNames(env *Env) []managedRole {
	cfg := env.Cfg
	envs := scopedEnvs(cfg, env.Env)
	roles := make([]managedRole, 0, len(envs)+1)
	roles = append(roles, managedRole{
		name:            cfg.PlanRoleName(),
		managedInline:   cfg.PlanPolicyName(),
		allowedAttached: backend.RequiredPlanManagedPolicies(cfg),
	})
	for _, name := range envs {
		roles = append(roles, managedRole{
			name:            cfg.DeployRoleName(name),
			managedInline:   cfg.DeployPolicyName(),
			allowedAttached: backend.RequiredDeployManagedPolicies(cfg),
		})
	}
	return roles
}

// collectForeignPolicies scans every role for unmanaged inline or attached
// policies. A port error is returned as a FAIL finding.
func collectForeignPolicies(ctx context.Context, env *Env, check Check) ([]foreignPolicyIssue, *Finding) {
	var issues []foreignPolicyIssue
	for _, role := range managedRoleNames(env) {
		issue, err := scanRolePolicies(ctx, env, role)
		if err != nil {
			return nil, portFailure(check, "role:"+role.name, err)
		}
		if issue != nil {
			issues = append(issues, *issue)
		}
	}
	return issues, nil
}

// scanRolePolicies inspects one role's inline and attached policies.
func scanRolePolicies(ctx context.Context, env *Env, role managedRole) (*foreignPolicyIssue, error) {
	iam := env.Ports.IAM()
	inline, err := iam.ListRolePolicies(ctx, role.name)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	attached, err := iam.ListAttachedRolePolicies(ctx, role.name)
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	foreignInline := unmanagedStrings(inline, []string{role.managedInline})
	foreignAttached := unmanagedStrings(attached, role.allowedAttached)
	if len(foreignInline) == 0 && len(foreignAttached) == 0 {
		return nil, nil
	}
	return &foreignPolicyIssue{
		resource: "role:" + role.name,
		detail:   fmt.Sprintf("role %s inline=%v attached=%v", role.name, foreignInline, foreignAttached),
	}, nil
}

// unmanagedStrings returns the values of found that allowed does not contain.
func unmanagedStrings(found, allowed []string) []string {
	var foreign []string
	for _, value := range found {
		if !slices.Contains(allowed, value) {
			foreign = append(foreign, value)
		}
	}
	return foreign
}

// foreignFinding builds the WARN finding of ID-006.
func foreignFinding(check Check, issues []foreignPolicyIssue) *Finding {
	details := make([]string, 0, len(issues))
	for _, issue := range issues {
		details = append(details, issue.detail)
	}
	resource := "roles"
	if len(issues) == 1 {
		resource = issues[0].resource
	}
	return failure(check, resource, strings.Join(details, "; "),
		"only tofuops-managed inline policies and managed attachments")
}
