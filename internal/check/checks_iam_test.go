package check

import (
	"context"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

func TestIAMChecksPassOnAConvergedBackend(t *testing.T) {
	fixture := newConvergedFixture(t)
	for _, id := range []string{"ID-001", "ID-002", "ID-003", "ID-004", "ID-005", "ID-006"} {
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
