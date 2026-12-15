package check

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

func TestIAMChecksPassOnAConvergedBackend(t *testing.T) {
	fixture := newConvergedFixture(t)
	for _, id := range []string{"ID-001", "ID-002", "ID-003", "ID-004", "ID-005", "ID-006"} {
		assertCheckPass(t, id, &fixture.env)
	}
}

// awsRoundTripCheckPolicy re-serializes a policy in the shape AWS returns:
// scalar elements as single-element arrays and arrays and statements reordered.
func awsRoundTripCheckPolicy(t *testing.T, document string) string {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(document), &decoded); err != nil {
		t.Fatalf("decode policy: %v", err)
	}
	statements, ok := decoded["Statement"].([]any)
	if !ok {
		t.Fatalf("policy Statement = %T, want an array", decoded["Statement"])
	}
	for _, raw := range statements {
		statement, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		roundTripCheckStatement(statement)
	}
	slices.Reverse(statements)
	decoded["Statement"] = statements
	encoded, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("encode round-tripped policy: %v", err)
	}
	return string(encoded)
}

// roundTripCheckStatement rewrites the string-or-array elements of a statement.
func roundTripCheckStatement(statement map[string]any) {
	for _, field := range []string{"Action", "NotAction", "Resource", "NotResource"} {
		if value, ok := statement[field]; ok {
			statement[field] = roundTripCheckStringList(value)
		}
	}
	for _, field := range []string{"Principal", "NotPrincipal"} {
		members, ok := statement[field].(map[string]any)
		if !ok {
			continue
		}
		for member, value := range members {
			members[member] = roundTripCheckStringList(value)
		}
	}
	operators, ok := statement["Condition"].(map[string]any)
	if !ok {
		return
	}
	for _, raw := range operators {
		entries, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		for key, value := range entries {
			entries[key] = roundTripCheckStringList(value)
		}
	}
}

// roundTripCheckStringList turns a scalar into an array and reverses arrays.
func roundTripCheckStringList(value any) any {
	switch typed := value.(type) {
	case string:
		return []any{typed}
	case []any:
		reversed := slices.Clone(typed)
		slices.Reverse(reversed)
		return reversed
	default:
		return value
	}
}

func TestIAMChecksPassOnAWSSerializedPolicies(t *testing.T) {
	fixture := newConvergedFixture(t)
	ctx := context.Background()
	planRoleName := fixture.cfg.PlanRoleName()
	deployRoleName := fixture.cfg.DeployRoleName("dev")
	planRole, err := fixture.ports.iam.GetRole(ctx, planRoleName)
	if err != nil {
		t.Fatalf("GetRole(plan): %v", err)
	}
	if updateErr := fixture.ports.iam.UpdateAssumeRolePolicy(ctx, planRoleName,
		awsRoundTripCheckPolicy(t, planRole.AssumeRolePolicy)); updateErr != nil {
		t.Fatalf("UpdateAssumeRolePolicy(plan): %v", updateErr)
	}
	deployRole, err := fixture.ports.iam.GetRole(ctx, deployRoleName)
	if err != nil {
		t.Fatalf("GetRole(deploy): %v", err)
	}
	if updateErr := fixture.ports.iam.UpdateAssumeRolePolicy(ctx, deployRoleName,
		awsRoundTripCheckPolicy(t, deployRole.AssumeRolePolicy)); updateErr != nil {
		t.Fatalf("UpdateAssumeRolePolicy(deploy): %v", updateErr)
	}
	for _, role := range []struct{ name, policyName string }{
		{planRoleName, fixture.cfg.PlanPolicyName()},
		{deployRoleName, fixture.cfg.DeployPolicyName()},
	} {
		policy, policyErr := fixture.ports.iam.GetRolePolicy(ctx, role.name, role.policyName)
		if policyErr != nil {
			t.Fatalf("GetRolePolicy(%s, %s): %v", role.name, role.policyName, policyErr)
		}
		if putErr := fixture.ports.iam.PutRolePolicy(ctx, role.name, role.policyName,
			awsRoundTripCheckPolicy(t, policy)); putErr != nil {
			t.Fatalf("PutRolePolicy(%s, %s): %v", role.name, role.policyName, putErr)
		}
	}
	fixture.ports.reset()

	for _, id := range []string{"ID-002", "ID-003", "ID-005"} {
		assertCheckPass(t, id, &fixture.env)
	}
}

func TestID001OIDCProviderMissing(t *testing.T) {
	fixture := newConvergedFixture(t)
	cfgCopy := *fixture.cfg
	cfgCopy.GitHub.OIDCProviderARN = "arn:aws:iam::" + testAccount + ":oidc-provider/missing"
	env := fixture.env
	env.Cfg = &cfgCopy

	assertCheckFail(t, "ID-001", &env, SeverityFail)
}

func TestID001OIDCAudienceMissing(t *testing.T) {
	fixture := newConvergedFixture(t)
	arn := "arn:aws:iam::" + testAccount + ":oidc-provider/token.actions.githubusercontent.com"
	fixture.ports.iam.SeedOpenIDProvider(awsapi.OpenIDProvider{
		ARN:       arn,
		URL:       "https://token.actions.githubusercontent.com",
		ClientIDs: []string{"other"},
	})

	assertCheckFail(t, "ID-001", &fixture.env, SeverityFail)
}

func TestID002PlanRoleTrustDiffers(t *testing.T) {
	fixture := newConvergedFixture(t)
	roleName := fixture.cfg.PlanRoleName()
	if err := fixture.ports.iam.UpdateAssumeRolePolicy(context.Background(), roleName,
		`{"Version":"2012-10-17","Statement":[]}`); err != nil {
		t.Fatalf("UpdateAssumeRolePolicy: %v", err)
	}
	fixture.ports.reset()

	assertCheckFail(t, "ID-002", &fixture.env, SeverityFail)
}

func TestID003DeployRoleTrustDiffers(t *testing.T) {
	fixture := newConvergedFixture(t)
	roleName := fixture.cfg.DeployRoleName("dev")
	wide := `{"Version":"2012-10-17","Statement":[{"Sid":"TofuopsGitHubDeploy","Effect":"Allow","Principal":{"Federated":"arn:aws:iam::` +
		testAccount + `:oidc-provider/token.actions.githubusercontent.com"},"Action":"sts:AssumeRoleWithWebIdentity",` +
		`"Condition":{"StringEquals":{"token.actions.githubusercontent.com:aud":"sts.amazonaws.com"},` +
		`"StringLike":{"token.actions.githubusercontent.com:sub":"repo:Stone-IT-Cloud/linia:*"}}}]}`
	if err := fixture.ports.iam.UpdateAssumeRolePolicy(context.Background(), roleName, wide); err != nil {
		t.Fatalf("UpdateAssumeRolePolicy: %v", err)
	}
	fixture.ports.reset()

	assertCheckFail(t, "ID-003", &fixture.env, SeverityFail)
}

func TestID004PermissionsBoundaryMissing(t *testing.T) {
	boundary := "arn:aws:iam::" + testAccount + ":policy/boundary"
	doc := baseConfigDoc("deploy:\n  permissions_boundary_arn: " + boundary + "\n")
	cfg := loadCheckConfig(t, doc)
	fixture := newConvergedFixtureWith(t, writeBaseRepo(t), cfg)
	assertCheckPass(t, "ID-004", &fixture.env)

	other := "arn:aws:iam::" + testAccount + ":policy/other"
	if err := fixture.ports.iam.PutRolePermissionsBoundary(context.Background(), cfg.DeployRoleName("dev"), other); err != nil {
		t.Fatalf("PutRolePermissionsBoundary: %v", err)
	}
	fixture.ports.reset()

	assertCheckFail(t, "ID-004", &fixture.env, SeverityFail)
}

func TestID005InlinePolicyDiffers(t *testing.T) {
	fixture := newConvergedFixture(t)
	if err := fixture.ports.iam.PutRolePolicy(context.Background(), fixture.cfg.PlanRoleName(),
		fixture.cfg.PlanPolicyName(), `{"Version":"2012-10-17","Statement":[]}`); err != nil {
		t.Fatalf("PutRolePolicy: %v", err)
	}
	fixture.ports.reset()

	assertCheckFail(t, "ID-005", &fixture.env, SeverityFail)
}

func TestID006ForeignPolicyWarning(t *testing.T) {
	fixture := newConvergedFixture(t)
	if err := fixture.ports.iam.PutRolePolicy(context.Background(), fixture.cfg.PlanRoleName(),
		"foreign-policy", `{"Version":"2012-10-17","Statement":[]}`); err != nil {
		t.Fatalf("PutRolePolicy: %v", err)
	}
	fixture.ports.reset()

	finding := assertCheckFail(t, "ID-006", &fixture.env, SeverityWarn)
	if !contains(finding.Observed, "foreign-policy") {
		t.Errorf("ID-006 observed = %q, want foreign-policy named", finding.Observed)
	}
}

func TestID006AcceptsConfiguredAttachmentsPerRole(t *testing.T) {
	shared := "arn:aws:iam::" + testAccount + ":policy/shared"
	deployOnly := "arn:aws:iam::" + testAccount + ":policy/deploy-only"
	cfg := loadCheckConfig(t, baseConfigDoc("deploy:\n"+
		"  extra_managed_policy_arns: ["+shared+"]\n"+
		"  extra_deploy_managed_policy_arns: ["+deployOnly+"]\n"))
	fixture := newConvergedFixtureWith(t, writeBaseRepo(t), cfg)
	ctx := context.Background()
	planAttached, err := fixture.ports.iam.ListAttachedRolePolicies(ctx, cfg.PlanRoleName())
	if err != nil {
		t.Fatalf("ListAttachedRolePolicies(plan): %v", err)
	}
	if !slices.Contains(planAttached, "arn:aws:iam::aws:policy/ReadOnlyAccess") ||
		!slices.Contains(planAttached, shared) || slices.Contains(planAttached, deployOnly) {
		t.Errorf("plan attached = %v, want ReadOnlyAccess and shared only", planAttached)
	}
	deployAttached, err := fixture.ports.iam.ListAttachedRolePolicies(ctx, cfg.DeployRoleName("dev"))
	if err != nil {
		t.Fatalf("ListAttachedRolePolicies(deploy): %v", err)
	}
	if !slices.Contains(deployAttached, shared) || !slices.Contains(deployAttached, deployOnly) {
		t.Errorf("deploy attached = %v, want shared and deploy-only", deployAttached)
	}
	fixture.ports.reset()

	assertCheckPass(t, "ID-006", &fixture.env)
}

func TestID006UndeclaredAttachedPolicyWarns(t *testing.T) {
	foreign := "arn:aws:iam::" + testAccount + ":policy/undeclared"
	fixture := newConvergedFixture(t)
	if err := fixture.ports.iam.AttachRolePolicy(context.Background(), fixture.cfg.PlanRoleName(), foreign); err != nil {
		t.Fatalf("AttachRolePolicy: %v", err)
	}
	fixture.ports.reset()

	finding := assertCheckFail(t, "ID-006", &fixture.env, SeverityWarn)
	if !contains(finding.Observed, foreign) {
		t.Errorf("ID-006 observed = %q, want %s named", finding.Observed, foreign)
	}
}

func TestID006DeployOnlyPolicyOnPlanRoleWarns(t *testing.T) {
	deployOnly := "arn:aws:iam::" + testAccount + ":policy/deploy-only"
	cfg := loadCheckConfig(t, baseConfigDoc("deploy:\n  extra_deploy_managed_policy_arns: ["+deployOnly+"]\n"))
	fixture := newConvergedFixtureWith(t, writeBaseRepo(t), cfg)
	if err := fixture.ports.iam.AttachRolePolicy(context.Background(), cfg.PlanRoleName(), deployOnly); err != nil {
		t.Fatalf("AttachRolePolicy: %v", err)
	}
	fixture.ports.reset()

	finding := assertCheckFail(t, "ID-006", &fixture.env, SeverityWarn)
	if !contains(finding.Observed, deployOnly) {
		t.Errorf("ID-006 observed = %q, want %s named", finding.Observed, deployOnly)
	}
}
