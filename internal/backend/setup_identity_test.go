package backend

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// identityConfigBody is a two-environment configuration for identity tests.
const identityConfigBody = `schema_version: 1
project: linia
account_id: "` + testAccount + `"
region: ` + testRegion + `
state:
  prefix: tofuops
envs: [dev, prod]
github:
  org: Stone-IT-Cloud
  repo: linia
`

// identityConfig loads the two-environment configuration with extra appended.
func identityConfig(t *testing.T, extra string) *config.Config {
	t.Helper()
	cfg, err := config.LoadBytes([]byte(identityConfigBody+extra), "tofuops.yaml")
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	return cfg
}

// identityFixture bundles the in-memory ports of one identity run.
type identityFixture struct {
	sts    *fakes.FakeSTS
	bucket *fakes.FakeBucket
	kms    *fakes.FakeKMS
	iam    *fakes.FakeIAM
	dynamo *fakes.FakeDynamo
	ports  Ports
}

// newIdentityFixture builds fakes wired to the test account and region.
func newIdentityFixture() *identityFixture {
	sts := &fakes.FakeSTS{}
	sts.SeedIdentity(awsapi.Identity{Account: testAccount, ARN: testHolder})
	bucket := &fakes.FakeBucket{}
	kms := &fakes.FakeKMS{Account: testAccount, Region: testRegion}
	iam := &fakes.FakeIAM{Account: testAccount}
	dynamo := &fakes.FakeDynamo{Account: testAccount, Region: testRegion}
	return &identityFixture{
		sts: sts, bucket: bucket, kms: kms, iam: iam, dynamo: dynamo,
		ports: Ports{STS: sts, Bucket: bucket, KMS: kms, IAM: iam, Dynamo: dynamo},
	}
}

// run reconciles with the fixture ports.
func (f *identityFixture) run(t *testing.T, cfg *config.Config, opts Options) ([]Action, error) {
	t.Helper()
	if opts.Holder == "" {
		opts.Holder = testHolder
	}
	return Run(context.Background(), cfg, opts, f.ports)
}

// reset clears every recorder without touching the stored fake state.
func (f *identityFixture) reset() {
	f.sts.Reset()
	f.bucket.Reset()
	f.kms.Reset()
	f.iam.Reset()
	f.dynamo.Reset()
}

// identityMutating returns the mutating calls of the identity ports.
func (f *identityFixture) identityMutating() []string {
	kmsCalls := f.kms.MutatingCalls()
	iamCalls := f.iam.MutatingCalls()
	dynamoCalls := f.dynamo.MutatingCalls()
	calls := make([]string, 0, len(kmsCalls)+len(iamCalls)+len(dynamoCalls))
	calls = append(calls, kmsCalls...)
	calls = append(calls, iamCalls...)
	calls = append(calls, dynamoCalls...)
	return calls
}

// identityActionIDs is the full action order of a run over dev and prod.
func identityActionIDs(envs ...string) []string {
	if len(envs) == 0 {
		envs = []string{"dev", "prod"}
	}
	ids := make([]string, 0, 12+5*len(envs))
	ids = append(ids,
		"bucket", "versioning", "public-access-block", "ownership",
		"bucket-policy", "lifecycle", "tags", "oidc", "role:plan", "attach:plan")
	for _, env := range envs {
		ids = append(ids, "role:deploy:"+env, "attach:deploy:"+env)
	}
	for _, env := range envs {
		ids = append(ids, "kms:"+env, "kms-alias:"+env)
	}
	ids = append(ids, "encryption", "inline:plan")
	for _, env := range envs {
		ids = append(ids, "inline:deploy:"+env)
	}
	return ids
}

// keyARNOf reads the ARN the alias of env points to.
func (f *identityFixture) keyARNOf(t *testing.T, cfg *config.Config, env string) string {
	t.Helper()
	keyID, err := f.kms.GetAlias(context.Background(), cfg.KMSAliasARN(env))
	if err != nil {
		t.Fatalf("GetAlias(%s): %v", env, err)
	}
	meta, err := f.kms.DescribeKey(context.Background(), keyID)
	if err != nil {
		t.Fatalf("DescribeKey(%s): %v", keyID, err)
	}
	return meta.ARN
}

// assertPolicyEqual checks a live document equals the desired one after
// normalization.
func assertPolicyEqual(t *testing.T, label, current, desired string) {
	t.Helper()
	currentNormalized, currentErr := NormalizePolicy(current)
	desiredNormalized, desiredErr := NormalizePolicy(desired)
	if currentErr != nil || desiredErr != nil {
		t.Fatalf("%s: normalize failed: current=%v desired=%v", label, currentErr, desiredErr)
	}
	if currentNormalized != desiredNormalized {
		t.Errorf("%s differs:\ncurrent:\n%s\ndesired:\n%s", label, currentNormalized, desiredNormalized)
	}
}

// assertFreshIdentity checks the resources the fresh identity run created.
func (f *identityFixture) assertFreshIdentity(t *testing.T, cfg *config.Config) {
	t.Helper()
	ctx := context.Background()
	trustCfg := *cfg
	trustCfg.GitHub.OIDCProviderARN = "arn:aws:iam::" + testAccount + ":oidc-provider/token.actions.githubusercontent.com"

	provider, err := f.iam.GetOpenIDConnectProvider(ctx, trustCfg.GitHub.OIDCProviderARN)
	if err != nil {
		t.Fatalf("GetOpenIDConnectProvider: %v", err)
	}
	if provider.URL != oidcProviderHost || !slices.Contains(provider.ClientIDs, oidcAudience) {
		t.Errorf("OIDC provider = %+v, want the GitHub host in the AWS shape and the sts.amazonaws.com audience", provider)
	}

	planAction, err := f.iam.GetRole(ctx, cfg.PlanRoleName())
	if err != nil {
		t.Fatalf("GetRole(plan): %v", err)
	}
	assertPolicyEqual(t, "plan trust", planAction.AssumeRolePolicy, PlanTrust(&trustCfg))

	keyARNs := make([]string, 0, len(cfg.Envs()))
	for _, env := range cfg.Envs() {
		keyARNs = append(keyARNs, f.assertEnvironmentKey(t, cfg, env))
	}
	f.assertRoleInline(t, planAction, cfg.PlanPolicyName(), PlanRolePolicy(cfg, keyARNs))
	for _, env := range cfg.Envs() {
		deploy, deployErr := f.iam.GetRole(ctx, cfg.DeployRoleName(env))
		if deployErr != nil {
			t.Fatalf("GetRole(deploy %s): %v", env, deployErr)
		}
		assertPolicyEqual(t, "deploy trust "+env, deploy.AssumeRolePolicy, DeployTrust(&trustCfg, env))
		f.assertRoleInline(t, deploy, cfg.DeployPolicyName(), DeployRolePolicy(cfg, env, f.keyARNOf(t, cfg, env)))
	}
}

// assertEnvironmentKey checks one environment KMS key, its alias, rotation and
// key policy and returns the key ARN.
func (f *identityFixture) assertEnvironmentKey(t *testing.T, cfg *config.Config, env string) string {
	t.Helper()
	ctx := context.Background()
	alias := cfg.KMSAliasARN(env)
	keyID, err := f.kms.GetAlias(ctx, alias)
	if err != nil {
		t.Fatalf("GetAlias(%s): %v", alias, err)
	}
	meta, err := f.kms.DescribeKey(ctx, keyID)
	if err != nil {
		t.Fatalf("DescribeKey(%s): %v", keyID, err)
	}
	wantDescription := "OpenTofu state encryption linia/" + env
	if meta.Description != wantDescription || !meta.Enabled {
		t.Errorf("KMS key of %s = %+v, want description %q and enabled", env, meta, wantDescription)
	}
	if rotation, rotErr := f.kms.GetKeyRotationStatus(ctx, keyID); rotErr != nil || !rotation {
		t.Errorf("GetKeyRotationStatus(%s) = %v, %v; want rotation on", keyID, rotation, rotErr)
	}
	tags := f.kms.KeyTags(keyID)
	if tags["managed-by"] != "tofuops" || tags["project"] != "linia" || tags["stack"] != env {
		t.Errorf("KMS tags of %s = %v, want managed-by/project/stack", env, tags)
	}
	desiredPolicy := KMSKeyPolicy(cfg, env,
		"arn:aws:iam::"+testAccount+":role/"+cfg.PlanRoleName(),
		"arn:aws:iam::"+testAccount+":role/"+cfg.DeployRoleName(env))
	assertPolicyEqual(t, "KMS key policy "+env, f.kms.KeyPolicy(keyID, kmsPolicyName), desiredPolicy)
	return meta.ARN
}

// assertRoleInline checks one inline policy and the required managed policy
// attachment of a role.
func (f *identityFixture) assertRoleInline(t *testing.T, role awsapi.Role, policyName, desired string) {
	t.Helper()
	ctx := context.Background()
	document, err := f.iam.GetRolePolicy(ctx, role.Name, policyName)
	if err != nil {
		t.Fatalf("GetRolePolicy(%s, %s): %v", role.Name, policyName, err)
	}
	assertPolicyEqual(t, "inline "+role.Name, document, desired)
	attached, err := f.iam.ListAttachedRolePolicies(ctx, role.Name)
	if err != nil {
		t.Fatalf("ListAttachedRolePolicies(%s): %v", role.Name, err)
	}
	if !slices.Equal(attached, []string{readOnlyAccessPolicyARN}) {
		t.Errorf("attached policies of %s = %v, want ReadOnlyAccess", role.Name, attached)
	}
}

func TestSetupCreatesEveryIdentityResource(t *testing.T) {
	cfg := identityConfig(t, "")
	f := newIdentityFixture()

	actions, err := f.run(t, cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := actionIDs(actions); !slices.Equal(got, identityActionIDs()) {
		t.Fatalf("action order = %v, want %v", got, identityActionIDs())
	}
	for _, action := range actions {
		if action.Action != ActionCreated {
			t.Errorf("step %s = %q, want %q", action.ID, action.Action, ActionCreated)
		}
	}
	f.assertFreshIdentity(t, cfg)
	provider, err := f.iam.GetOpenIDConnectProvider(context.Background(), "arn:aws:iam::"+testAccount+":oidc-provider/token.actions.githubusercontent.com")
	if err != nil {
		t.Fatalf("GetOpenIDConnectProvider: %v", err)
	}
	wantThumbprints := []string{"6938fd4d98bab03faadb97b34396831e3780aea1", "1c58a3a8518e8759bf075b76b750d4f2df264fcd"}
	if !slices.Equal(provider.Thumbprints, wantThumbprints) {
		t.Errorf("OIDC thumbprints = %v, want %v", provider.Thumbprints, wantThumbprints)
	}
}

func TestSetupSecondIdentityRunChangesNothing(t *testing.T) {
	cfg := identityConfig(t, "")
	f := newIdentityFixture()
	if _, err := f.run(t, cfg, Options{}); err != nil {
		t.Fatalf("first run: %v", err)
	}
	f.reset()

	actions, err := f.run(t, cfg, Options{})
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	for _, action := range actions {
		if action.Action != ActionUnchanged {
			t.Errorf("second run step %s = %q, want %q", action.ID, action.Action, ActionUnchanged)
		}
	}
	if writes := f.identityMutating(); len(writes) != 0 {
		t.Errorf("second run identity writes = %v, want none", writes)
	}
	if writes := bucketWrites(f.bucket); len(writes) != 0 {
		t.Errorf("second run bucket writes = %v, want none beyond the lock", writes)
	}
}

// attachCalls returns the AttachRolePolicy calls of role in call order.
func attachCalls(calls []string, roleName string) []string {
	prefix := "AttachRolePolicy " + roleName + "/"
	var attached []string
	for _, call := range calls {
		if strings.HasPrefix(call, prefix) {
			attached = append(attached, strings.TrimPrefix(call, prefix))
		}
	}
	return attached
}

// assertActionsHaveType checks every action of a run reports want.
func assertActionsHaveType(t *testing.T, actions []Action, want string) {
	t.Helper()
	for _, action := range actions {
		if action.Action != want {
			t.Errorf("step %s = %q, want %q", action.ID, action.Action, want)
		}
	}
}

// assertRoleAttachCalls checks the AttachRolePolicy call order of one role.
func assertRoleAttachCalls(t *testing.T, calls []string, roleName string, want []string) {
	t.Helper()
	if got := attachCalls(calls, roleName); !slices.Equal(got, want) {
		t.Errorf("attach calls of %s = %v, want %v", roleName, got, want)
	}
}

// attachedPolicies reads the attached managed policy ARNs of one role.
func (f *identityFixture) attachedPolicies(t *testing.T, roleName string) []string {
	t.Helper()
	attached, err := f.iam.ListAttachedRolePolicies(context.Background(), roleName)
	if err != nil {
		t.Fatalf("ListAttachedRolePolicies(%s): %v", roleName, err)
	}
	return attached
}

func TestSetupAttachesManagedPoliciesPerRole(t *testing.T) {
	shared := "arn:aws:iam::" + testAccount + ":policy/shared"
	deployOnly := "arn:aws:iam::" + testAccount + ":policy/deploy-only"
	awsManaged := "arn:aws:iam::aws:policy/AdministratorAccess"
	cfg := identityConfig(t, "deploy:\n"+
		"  extra_managed_policy_arns:\n    - "+shared+"\n    - "+shared+"\n"+
		"  extra_deploy_managed_policy_arns:\n    - "+deployOnly+"\n    - "+awsManaged+"\n    - "+shared+"\n")
	f := newIdentityFixture()

	actions, err := f.run(t, cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertActionsHaveType(t, actions, ActionCreated)
	planWant := []string{readOnlyAccessPolicyARN, shared}
	deployWant := []string{readOnlyAccessPolicyARN, shared, deployOnly, awsManaged}
	assertRoleAttachCalls(t, f.iam.Calls, cfg.PlanRoleName(), planWant)
	planAttached := f.attachedPolicies(t, cfg.PlanRoleName())
	for _, policy := range []string{deployOnly, awsManaged} {
		if slices.Contains(planAttached, policy) {
			t.Errorf("plan role attached policies = %v, must not contain deploy-only policy %s", planAttached, policy)
		}
	}
	for _, env := range cfg.Envs() {
		roleName := cfg.DeployRoleName(env)
		assertRoleAttachCalls(t, f.iam.Calls, roleName, deployWant)
		attached := f.attachedPolicies(t, roleName)
		for _, policy := range []string{deployOnly, awsManaged} {
			if !slices.Contains(attached, policy) {
				t.Errorf("attached policies of %s = %v, want %s", roleName, attached, policy)
			}
		}
	}
	f.reset()

	rerun, err := f.run(t, cfg, Options{})
	if err != nil {
		t.Fatalf("rerun: %v", err)
	}
	assertActionsHaveType(t, rerun, ActionUnchanged)
	if writes := f.identityMutating(); len(writes) != 0 {
		t.Errorf("rerun identity writes = %v, want none", writes)
	}
}

func TestSetupRewritesAWidenedDeployTrust(t *testing.T) {
	cfg := identityConfig(t, "")
	f := newIdentityFixture()
	if _, err := f.run(t, cfg, Options{}); err != nil {
		t.Fatalf("converge: %v", err)
	}
	widened := strings.Replace(DeployTrust(cfg, "dev"), "environment:dev", "*", 1)
	if err := f.iam.UpdateAssumeRolePolicy(context.Background(), cfg.DeployRoleName("dev"), widened); err != nil {
		t.Fatalf("seed widened trust: %v", err)
	}
	f.reset()

	actions, err := f.run(t, cfg, Options{})
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	if got := actionNamed(t, actions, "role:deploy:dev").Action; got != ActionUpdated {
		t.Errorf("role:deploy:dev = %q, want %q", got, ActionUpdated)
	}
	role, err := f.iam.GetRole(context.Background(), cfg.DeployRoleName("dev"))
	if err != nil {
		t.Fatalf("GetRole: %v", err)
	}
	trustCfg := *cfg
	trustCfg.GitHub.OIDCProviderARN = "arn:aws:iam::" + testAccount + ":oidc-provider/token.actions.githubusercontent.com"
	assertPolicyEqual(t, "deploy trust", role.AssumeRolePolicy, DeployTrust(&trustCfg, "dev"))
	if !slices.Contains(f.iam.MutatingCalls(), "UpdateAssumeRolePolicy "+cfg.DeployRoleName("dev")) {
		t.Errorf("IAM writes = %v, want UpdateAssumeRolePolicy", f.iam.MutatingCalls())
	}
	for _, action := range actions {
		if action.ID != "role:deploy:dev" && action.Action != ActionUnchanged {
			t.Errorf("step %s = %q, want unchanged", action.ID, action.Action)
		}
	}
}

// convergedIdentityFixture returns a fixture whose backend already converged.
func convergedIdentityFixture(t *testing.T, cfg *config.Config) (*identityFixture, string) {
	t.Helper()
	f := newIdentityFixture()
	if _, err := f.run(t, cfg, Options{}); err != nil {
		t.Fatalf("converge: %v", err)
	}
	keyID, err := f.kms.GetAlias(context.Background(), cfg.KMSAliasARN("dev"))
	if err != nil {
		t.Fatalf("GetAlias: %v", err)
	}
	return f, keyID
}

// assertDesiredKeyPolicy checks the stored key policy of dev.
func assertDesiredKeyPolicy(t *testing.T, cfg *config.Config, f *identityFixture, keyID string) {
	t.Helper()
	desired := KMSKeyPolicy(cfg, "dev",
		"arn:aws:iam::"+testAccount+":role/"+cfg.PlanRoleName(),
		"arn:aws:iam::"+testAccount+":role/"+cfg.DeployRoleName("dev"))
	assertPolicyEqual(t, "key policy", f.kms.KeyPolicy(keyID, kmsPolicyName), desired)
}

func TestSetupRepairsRotationAndKeyPolicy(t *testing.T) {
	cfg := identityConfig(t, "")
	f, keyID := convergedIdentityFixture(t, cfg)
	f.kms.SeedKeyRotation(keyID, false)
	if policyErr := f.kms.PutKeyPolicy(context.Background(), keyID, kmsPolicyName, `{"Version":"2012-10-17","Statement":[]}`); policyErr != nil {
		t.Fatalf("seed wrong key policy: %v", policyErr)
	}
	f.reset()

	actions, err := f.run(t, cfg, Options{})
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	if got := actionNamed(t, actions, "kms:dev").Action; got != ActionUpdated {
		t.Errorf("kms:dev = %q, want %q", got, ActionUpdated)
	}
	if got := actionNamed(t, actions, "kms-alias:dev").Action; got != ActionUnchanged {
		t.Errorf("kms-alias:dev = %q, want %q", got, ActionUnchanged)
	}
	if rotation, rotErr := f.kms.GetKeyRotationStatus(context.Background(), keyID); rotErr != nil || !rotation {
		t.Errorf("rotation of %s = %v, %v; want re-enabled", keyID, rotation, rotErr)
	}
	assertDesiredKeyPolicy(t, cfg, f, keyID)
}

// awsRoundTripPolicy re-serializes a policy the way AWS returns it: scalars
// become single-element arrays, arrays and statements come back reordered.
func awsRoundTripPolicy(t *testing.T, document string) string {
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
		roundTripStatement(statement)
	}
	slices.Reverse(statements)
	decoded["Statement"] = statements
	encoded, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("encode round-tripped policy: %v", err)
	}
	return string(encoded)
}

// roundTripStatement rewrites the string-or-array elements of one statement.
func roundTripStatement(statement map[string]any) {
	for _, field := range []string{"Action", "NotAction", "Resource", "NotResource"} {
		if value, ok := statement[field]; ok {
			statement[field] = roundTripStringList(value)
		}
	}
	for _, field := range []string{"Principal", "NotPrincipal"} {
		members, ok := statement[field].(map[string]any)
		if !ok {
			continue
		}
		for member, value := range members {
			members[member] = roundTripStringList(value)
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
			entries[key] = roundTripStringList(value)
		}
	}
}

// roundTripStringList turns a scalar into an array and reverses arrays.
func roundTripStringList(value any) any {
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

func TestSetupRerunAgainstARoundTrippedKeyPolicyReportsUnchanged(t *testing.T) {
	cfg := identityConfig(t, "")
	f, keyID := convergedIdentityFixture(t, cfg)
	desired := KMSKeyPolicy(cfg, "dev",
		"arn:aws:iam::"+testAccount+":role/"+cfg.PlanRoleName(),
		"arn:aws:iam::"+testAccount+":role/"+cfg.DeployRoleName("dev"))
	roundTripped := awsRoundTripPolicy(t, desired)
	if policyErr := f.kms.PutKeyPolicy(context.Background(), keyID, kmsPolicyName, roundTripped); policyErr != nil {
		t.Fatalf("seed round-tripped key policy: %v", policyErr)
	}
	f.reset()

	actions, err := f.run(t, cfg, Options{})
	if err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if got := actionNamed(t, actions, "kms:dev").Action; got != ActionUnchanged {
		t.Errorf("kms:dev = %q, want %q", got, ActionUnchanged)
	}
	if writes := f.kms.MutatingCalls(); slices.Contains(writes, "PutKeyPolicy "+keyID) {
		t.Errorf("KMS writes = %v, want no PutKeyPolicy for an identical policy", writes)
	}
}

func TestSetupRepointsAMovedAlias(t *testing.T) {
	cfg := identityConfig(t, "")
	f, keyID := convergedIdentityFixture(t, cfg)
	f.kms.SeedKey(awsapi.KeyMetadata{
		KeyID: "key-other", ARN: "arn:aws:kms:" + testRegion + ":" + testAccount + ":key/key-other",
		Description: "another key", Enabled: true, KeyState: "Enabled",
	})
	f.kms.SeedAlias(cfg.KMSAliasARN("dev"), "key-other")
	f.reset()

	actions, err := f.run(t, cfg, Options{})
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	if got := actionNamed(t, actions, "kms:dev").Action; got != ActionUnchanged {
		t.Errorf("kms:dev = %q, want %q", got, ActionUnchanged)
	}
	if got := actionNamed(t, actions, "kms-alias:dev").Action; got != ActionUpdated {
		t.Errorf("kms-alias:dev = %q, want %q", got, ActionUpdated)
	}
	pointed, err := f.kms.GetAlias(context.Background(), cfg.KMSAliasARN("dev"))
	if err != nil || pointed != keyID {
		t.Errorf("alias target = %q, %v; want %q", pointed, err, keyID)
	}
}

func TestSetupStopsOnAPendingDeletionKey(t *testing.T) {
	cfg := identityConfig(t, "")
	f := newIdentityFixture()
	f.kms.SeedKey(awsapi.KeyMetadata{
		KeyID: "key-dev", ARN: "arn:aws:kms:" + testRegion + ":" + testAccount + ":key/key-dev",
		Spec: awsapi.KeySpecSymmetricDefault, Enabled: false, KeyState: awsapi.KeyStatePendingDeletion,
	})
	f.kms.SeedAlias(cfg.KMSAliasARN("dev"), "key-dev")

	actions, err := f.run(t, cfg, Options{})

	wantAWSError(t, err)
	failed := actionNamed(t, actions, "kms:dev")
	if failed.Action != ActionFailed {
		t.Errorf("kms:dev = %q, want %q", failed.Action, ActionFailed)
	}
	for _, want := range []string{"pending deletion", "cancel"} {
		if !strings.Contains(failed.Detail, want) {
			t.Errorf("kms:dev detail = %q, want %q", failed.Detail, want)
		}
	}
	seenFailed := false
	for _, action := range actions {
		if action.ID == "kms:dev" {
			seenFailed = true
			continue
		}
		if seenFailed && isIdentityAction(action.ID) {
			t.Errorf("step %s ran after the pending-deletion failure", action.ID)
		}
	}
	if writes := f.kms.MutatingCalls(); len(writes) != 0 {
		t.Errorf("KMS writes = %v, want none: cancellation is never attempted", writes)
	}
	if got := countCalls(f.bucket, "DeleteObject "+testBucket+"/"+lockObject); got != 1 {
		t.Errorf("lock releases = %d, want 1", got)
	}
}

// isIdentityAction reports whether id belongs to an identity step.
func isIdentityAction(id string) bool {
	for _, prefix := range []string{"kms:", "oidc", "role:", "inline:", "attach:"} {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

func TestSetupReusesAnExistingOIDCProvider(t *testing.T) {
	cfg := identityConfig(t, "")
	f := newIdentityFixture()
	providerARN := "arn:aws:iam::" + testAccount + ":oidc-provider/token.actions.githubusercontent.com"
	f.iam.SeedOpenIDProvider(awsapi.OpenIDProvider{
		ARN: providerARN, URL: oidcProviderURL, ClientIDs: []string{oidcAudience},
	})

	actions, err := f.run(t, cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := actionNamed(t, actions, "oidc").Action; got != ActionUnchanged {
		t.Errorf("oidc = %q, want %q", got, ActionUnchanged)
	}
	if slices.ContainsFunc(f.iam.Calls, func(call string) bool { return strings.HasPrefix(call, "CreateOpenIDConnectProvider") }) {
		t.Errorf("IAM calls = %v, want no CreateOpenIDConnectProvider", f.iam.Calls)
	}
	if !slices.Contains(f.iam.Calls, "ListOpenIDConnectProviders") ||
		!slices.Contains(f.iam.Calls, "GetOpenIDConnectProvider "+providerARN) {
		t.Errorf("IAM calls = %v, want ListOpenIDConnectProviders and GetOpenIDConnectProvider", f.iam.Calls)
	}
	f.assertFreshIdentity(t, cfg)
}

// captureKMSPolicySleep replaces the retry sleep with a recorder and returns the
// observed delays.
func captureKMSPolicySleep(t *testing.T) *[]time.Duration {
	t.Helper()
	previous := kmsPolicySleep
	t.Cleanup(func() { kmsPolicySleep = previous })
	delays := []time.Duration{}
	kmsPolicySleep = func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	}
	return &delays
}

// countMethodCalls counts the recorded calls of one port method.
func countMethodCalls(calls []string, method string) int {
	count := 0
	for _, call := range calls {
		if call == method || strings.HasPrefix(call, method+" ") {
			count++
		}
	}
	return count
}

func TestSetupRetriesKMSKeyPolicyOnPrincipalPropagation(t *testing.T) {
	cfg := identityConfig(t, "")
	f := newIdentityFixture()
	f.kms.SetTransientError("PutKeyPolicy", awsapi.ErrPrincipalPropagation, 2)
	delays := captureKMSPolicySleep(t)

	actions, err := f.run(t, cfg, Options{Env: "dev"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := actionNamed(t, actions, "kms:dev").Action; got != ActionCreated {
		t.Errorf("kms:dev = %q, want %q", got, ActionCreated)
	}
	if got := countMethodCalls(f.kms.Calls, "PutKeyPolicy"); got != 3 {
		t.Errorf("PutKeyPolicy calls = %d, want 3 after two transient failures", got)
	}
	wantDelays := []time.Duration{kmsPolicyBaseDelay, 2 * kmsPolicyBaseDelay}
	if !slices.Equal(*delays, wantDelays) {
		t.Errorf("retry delays = %v, want %v", *delays, wantDelays)
	}
	keyID, err := f.kms.GetAlias(context.Background(), cfg.KMSAliasARN("dev"))
	if err != nil {
		t.Fatalf("GetAlias: %v", err)
	}
	assertDesiredKeyPolicy(t, cfg, f, keyID)
}

func TestSetupDoesNotRetryOtherKMSKeyPolicyErrors(t *testing.T) {
	cfg := identityConfig(t, "")
	f := newIdentityFixture()
	f.kms.SetError("PutKeyPolicy", awsapi.ErrAccessDenied)
	delays := captureKMSPolicySleep(t)

	actions, err := f.run(t, cfg, Options{Env: "dev"})

	wantAWSError(t, err)
	if got := actionNamed(t, actions, "kms:dev").Action; got != ActionFailed {
		t.Errorf("kms:dev = %q, want %q", got, ActionFailed)
	}
	if got := countMethodCalls(f.kms.Calls, "PutKeyPolicy"); got != 1 {
		t.Errorf("PutKeyPolicy calls = %d, want exactly 1 for a non-transient error", got)
	}
	if len(*delays) != 0 {
		t.Errorf("retry delays = %v, want none for a non-transient error", *delays)
	}
}

func TestSetupBoundsKMSKeyPolicyRetries(t *testing.T) {
	cfg := identityConfig(t, "")
	f := newIdentityFixture()
	f.kms.SetTransientError("PutKeyPolicy", awsapi.ErrPrincipalPropagation, 100)
	delays := captureKMSPolicySleep(t)

	_, err := f.run(t, cfg, Options{Env: "dev"})

	wantAWSError(t, err)
	if got := countMethodCalls(f.kms.Calls, "PutKeyPolicy"); got != kmsPolicyMaxAttempts {
		t.Errorf("PutKeyPolicy calls = %d, want bounded %d attempts", got, kmsPolicyMaxAttempts)
	}
	wantDelays := make([]time.Duration, 0, kmsPolicyMaxAttempts-1)
	for attempt := 0; attempt < kmsPolicyMaxAttempts-1; attempt++ {
		wantDelays = append(wantDelays, kmsPolicyBaseDelay<<attempt)
	}
	if !slices.Equal(*delays, wantDelays) {
		t.Errorf("retry delays = %v, want exponential %v", *delays, wantDelays)
	}
}

func TestSetupSkipsAnOIDCProviderForAnotherURLAndCreatesGitHub(t *testing.T) {
	cfg := identityConfig(t, "")
	f := newIdentityFixture()
	otherARN := "arn:aws:iam::" + testAccount + ":oidc-provider/other.example.com"
	f.iam.SeedOpenIDProvider(awsapi.OpenIDProvider{
		ARN: otherARN, URL: "https://other.example.com", ClientIDs: []string{oidcAudience},
	})

	actions, err := f.run(t, cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := actionNamed(t, actions, "oidc").Action; got != ActionCreated {
		t.Errorf("oidc = %q, want %q", got, ActionCreated)
	}
	if !slices.Contains(f.iam.Calls, "CreateOpenIDConnectProvider "+oidcProviderURL) {
		t.Errorf("IAM calls = %v, want CreateOpenIDConnectProvider for the GitHub URL", f.iam.Calls)
	}
	other, err := f.iam.GetOpenIDConnectProvider(context.Background(), otherARN)
	if err != nil {
		t.Fatalf("the provider for another URL is gone: %v", err)
	}
	if other.URL != "other.example.com" {
		t.Errorf("other provider = %+v, want its URL untouched", other)
	}
}

func TestNormalizeOIDCProviderURLIgnoresSchemeTrailingSlashAndCase(t *testing.T) {
	urls := []string{
		oidcProviderURL,
		"http://token.actions.githubusercontent.com/",
		"TOKEN.ACTIONS.GITHUBUSERCONTENT.COM/",
		"https://Token.Actions.GitHubUserContent.com/",
	}
	for _, raw := range urls {
		if got := NormalizeOIDCProviderURL(raw); got != oidcProviderHost {
			t.Errorf("NormalizeOIDCProviderURL(%q) = %q, want %q", raw, got, oidcProviderHost)
		}
	}
}

func TestSetupFailsWhenTheOIDCProviderLacksTheAudience(t *testing.T) {
	cfg := identityConfig(t, "")
	f := newIdentityFixture()
	providerARN := "arn:aws:iam::" + testAccount + ":oidc-provider/token.actions.githubusercontent.com"
	f.iam.SeedOpenIDProvider(awsapi.OpenIDProvider{
		ARN: providerARN, URL: oidcProviderURL, ClientIDs: []string{"another-audience"},
	})

	actions, err := f.run(t, cfg, Options{})

	wantAWSError(t, err)
	failed := actionNamed(t, actions, "oidc")
	if failed.Action != ActionFailed || !strings.Contains(failed.Detail, oidcAudience) {
		t.Errorf("oidc action = %+v, want failed naming %s", failed, oidcAudience)
	}
	for _, action := range actions {
		if strings.HasPrefix(action.ID, "role:") || strings.HasPrefix(action.ID, "inline:") || strings.HasPrefix(action.ID, "attach:") {
			t.Errorf("step %s ran after the OIDC failure", action.ID)
		}
	}
	if slices.ContainsFunc(f.iam.Calls, func(call string) bool { return strings.HasPrefix(call, "CreateRole") }) {
		t.Errorf("IAM calls = %v, want no CreateRole after the OIDC failure", f.iam.Calls)
	}
}

func TestSetupReadsAConfiguredOIDCProvider(t *testing.T) {
	body := strings.Replace(identityConfigBody, "  repo: linia\n", "  repo: linia\n  oidc_provider_arn: arn:aws:iam::"+testAccount+":oidc-provider/configured\n", 1)
	cfg, err := config.LoadBytes([]byte(body), "tofuops.yaml")
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	f := newIdentityFixture()
	arn := "arn:aws:iam::" + testAccount + ":oidc-provider/configured"
	f.iam.SeedOpenIDProvider(awsapi.OpenIDProvider{
		ARN: arn, URL: oidcProviderURL, ClientIDs: []string{oidcAudience},
	})

	actions, err := f.run(t, cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := actionNamed(t, actions, "oidc").Action; got != ActionUnchanged {
		t.Errorf("oidc = %q, want %q", got, ActionUnchanged)
	}
	if slices.Contains(f.iam.Calls, "ListOpenIDConnectProviders") {
		t.Errorf("IAM calls = %v, want no ListOpenIDConnectProviders for a configured ARN", f.iam.Calls)
	}
	if !slices.Contains(f.iam.Calls, "GetOpenIDConnectProvider "+arn) {
		t.Errorf("IAM calls = %v, want GetOpenIDConnectProvider %s", f.iam.Calls, arn)
	}
}

func TestSetupAttachesThePermissionsBoundaryWhenMissing(t *testing.T) {
	baseCfg := identityConfig(t, "")
	f := newIdentityFixture()
	if _, err := f.run(t, baseCfg, Options{}); err != nil {
		t.Fatalf("converge without boundary: %v", err)
	}
	boundary := "arn:aws:iam::" + testAccount + ":policy/boundary"
	cfg := identityConfig(t, "deploy:\n  permissions_boundary_arn: "+boundary+"\n")
	f.reset()

	actions, err := f.run(t, cfg, Options{})
	if err != nil {
		t.Fatalf("attach boundary: %v", err)
	}
	for _, id := range []string{"role:plan", "role:deploy:dev", "role:deploy:prod"} {
		if got := actionNamed(t, actions, id).Action; got != ActionUpdated {
			t.Errorf("%s = %q, want %q", id, got, ActionUpdated)
		}
	}
	for _, name := range []string{cfg.PlanRoleName(), cfg.DeployRoleName("dev"), cfg.DeployRoleName("prod")} {
		role, err := f.iam.GetRole(context.Background(), name)
		if err != nil {
			t.Fatalf("GetRole(%s): %v", name, err)
		}
		if role.PermissionsBoundary != boundary {
			t.Errorf("PermissionsBoundary of %s = %q, want %q", name, role.PermissionsBoundary, boundary)
		}
	}
	if !slices.Contains(f.iam.MutatingCalls(), "PutRolePermissionsBoundary "+cfg.PlanRoleName()) {
		t.Errorf("IAM writes = %v, want PutRolePermissionsBoundary", f.iam.MutatingCalls())
	}
}

func TestSetupLimitsEnvScopedStepsToTheSelectedEnv(t *testing.T) {
	cfg := identityConfig(t, "")
	f := newIdentityFixture()

	actions, err := f.run(t, cfg, Options{Env: "dev"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := identityActionIDs("dev")
	if got := actionIDs(actions); !slices.Equal(got, want) {
		t.Errorf("action order = %v, want %v", got, want)
	}
	if slices.Contains(actionIDs(actions), "kms:prod") || slices.Contains(actionIDs(actions), "role:deploy:prod") {
		t.Errorf("actions = %v, want no prod-scoped step", actionIDs(actions))
	}
	if _, err := f.kms.GetAlias(context.Background(), cfg.KMSAliasARN("prod")); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("prod alias error = %v, want ErrNotFound", err)
	}
	if _, err := f.iam.GetRole(context.Background(), cfg.DeployRoleName("prod")); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("prod deploy role error = %v, want ErrNotFound", err)
	}
}

func TestSetupWithEnvListsTheOtherEnvKeyARNInThePlanPolicy(t *testing.T) {
	cfg := identityConfig(t, "")
	f := newIdentityFixture()
	if _, err := f.run(t, cfg, Options{}); err != nil {
		t.Fatalf("first full run: %v", err)
	}
	f.reset()

	actions, err := f.run(t, cfg, Options{Env: "dev"})

	if err != nil {
		t.Fatalf("Run --env dev: %v", err)
	}
	document, err := f.iam.GetRolePolicy(context.Background(), cfg.PlanRoleName(), cfg.PlanPolicyName())
	if err != nil {
		t.Fatalf("GetRolePolicy: %v", err)
	}
	if strings.Contains(document, ":alias/") {
		t.Errorf("plan inline policy = %s, want key ARNs only", document)
	}
	for _, env := range []string{"dev", "prod"} {
		if !strings.Contains(document, f.keyARNOf(t, cfg, env)) {
			t.Errorf("plan inline policy = %s, want the %s key ARN", document, env)
		}
	}
	if got := actionNamed(t, actions, "inline:plan").Action; got != ActionUnchanged {
		t.Errorf("inline:plan = %q, want %q: reading the other env key must not rewrite the policy", got, ActionUnchanged)
	}
	if writes := f.identityMutating(); len(writes) != 0 {
		t.Errorf("a converged --env run wrote %v, want nothing", writes)
	}
}

func TestSetupRefusesDynamoLockWithUseLockfile(t *testing.T) {
	cfg := identityConfig(t, "lock:\n  mode: dynamodb\n  dynamodb_table: linia-locks\n")
	repo := writeLockRepo(t, true)
	f := newIdentityFixture()

	_, err := f.run(t, cfg, Options{Repo: repo, Env: "dev"})

	wantUsageError(t, err, "lock.mode")
	for _, want := range []string{"dynamodb", "use_lockfile", "state.tf"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want %q named", err, want)
		}
	}
	if len(f.dynamo.Calls) != 0 {
		t.Errorf("DynamoDB calls = %v, want none", f.dynamo.Calls)
	}
	if len(f.kms.Calls)+len(f.iam.Calls) != 0 {
		t.Errorf("identity calls = %v / %v, want none before the conflict rule", f.kms.Calls, f.iam.Calls)
	}
}

func TestSetupSkipsDynamoWhenTheLockModeIsS3(t *testing.T) {
	cfg := identityConfig(t, "lock:\n  mode: s3\n  dynamodb_table: linia-locks\n")
	f := newIdentityFixture()

	actions, err := f.run(t, cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(f.dynamo.Calls) != 0 {
		t.Errorf("DynamoDB calls = %v, want none for lock.mode s3", f.dynamo.Calls)
	}
	if slices.Contains(actionIDs(actions), "dynamodb") {
		t.Errorf("actions = %v, want no dynamodb step", actionIDs(actions))
	}
}

func TestSetupCreatesTheDynamoLockTableAndSecondRunIsNoOp(t *testing.T) {
	cfg := identityConfig(t, "lock:\n  mode: dynamodb\n  dynamodb_table: linia-locks\n")
	repo := writeLockRepo(t, false)
	f := newIdentityFixture()

	actions, err := f.run(t, cfg, Options{Repo: repo})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := actionNamed(t, actions, "dynamodb").Action; got != ActionCreated {
		t.Errorf("dynamodb = %q, want %q", got, ActionCreated)
	}
	table, err := f.dynamo.DescribeTable(context.Background(), "linia-locks")
	if err != nil {
		t.Fatalf("DescribeTable: %v", err)
	}
	if table.KeyName != "LockID" || table.KeyType != "S" || !table.DeletionProtection || !table.PITREnabled {
		t.Errorf("table = %+v, want LockID/S with PITR and deletion protection", table)
	}

	f.reset()
	actions, err = f.run(t, cfg, Options{Repo: repo})
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if got := actionNamed(t, actions, "dynamodb").Action; got != ActionUnchanged {
		t.Errorf("second dynamodb = %q, want %q", got, ActionUnchanged)
	}
	if len(f.dynamo.MutatingCalls()) != 0 {
		t.Errorf("second run DynamoDB writes = %v, want none", f.dynamo.MutatingCalls())
	}
}

func TestSetupRepairsADriftedDynamoLockTable(t *testing.T) {
	cfg := identityConfig(t, "lock:\n  mode: dynamodb\n  dynamodb_table: linia-locks\n")
	repo := writeLockRepo(t, false)
	f := newIdentityFixture()
	f.dynamo.SeedTable(awsapi.Table{Name: "linia-locks", KeyName: "LockID", KeyType: "S"})

	actions, err := f.run(t, cfg, Options{Repo: repo})
	if err != nil {
		t.Fatalf("repair run: %v", err)
	}
	if got := actionNamed(t, actions, "dynamodb").Action; got != ActionUpdated {
		t.Errorf("drifted dynamodb = %q, want %q", got, ActionUpdated)
	}
	if !slices.Contains(f.dynamo.MutatingCalls(), "PutDeletionProtection linia-locks") {
		t.Errorf("DynamoDB writes = %v, want PutDeletionProtection", f.dynamo.MutatingCalls())
	}
}

// writeLockRepo writes a minimal OpenTofu repository whose s3 backend declares
// use_lockfile only when withLockfile is true.
func writeLockRepo(t *testing.T, withLockfile bool) string {
	t.Helper()
	root := t.TempDir()
	lockfile := ""
	if withLockfile {
		lockfile = "    use_lockfile = true\n"
	}
	body := `terraform {
  backend "s3" {
    bucket = "linia-tfstate-454334563305"
    key    = "terraform.tfstate"
    region = "us-east-1"
` + lockfile + `  }
}
`
	path := filepath.Join(root, "tf", "state.tf")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return root
}

func TestSetupDryRunWritesNoIdentityResource(t *testing.T) {
	cfg := identityConfig(t, "")
	f := newIdentityFixture()

	actions, err := f.run(t, cfg, Options{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	wantIDs := identityActionIDs()
	if got := actionIDs(actions); !slices.Equal(got, wantIDs) {
		t.Fatalf("action order = %v, want %v", got, wantIDs)
	}
	for _, action := range actions {
		if action.Action != ActionWouldCreate {
			t.Errorf("dry-run step %s = %q, want %q", action.ID, action.Action, ActionWouldCreate)
		}
	}
	if writes := f.identityMutating(); len(writes) != 0 {
		t.Errorf("dry-run identity writes = %v, want none", writes)
	}
	if writes := f.bucket.MutatingCalls(); len(writes) != 0 {
		t.Errorf("dry-run bucket writes = %v, want none", writes)
	}
}

func TestConflictRuleReturnsAUsageExitCode(t *testing.T) {
	cfg := identityConfig(t, "lock:\n  mode: dynamodb\n  dynamodb_table: linia-locks\n")
	_, err := Run(context.Background(), cfg, Options{Repo: writeLockRepo(t, true)}, newIdentityFixture().ports)
	var coded *exitcode.Error
	if !errors.As(err, &coded) || coded.Code != exitcode.Usage {
		t.Fatalf("conflict error = %v, want exit code %d", err, exitcode.Usage)
	}
}
