package fakes_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
)

// recorderStep is one port method call of a recorder test.
type recorderStep = struct {
	method string
	run    func() error
}

func TestFakeSTSCallerIdentity(t *testing.T) {
	fake := &fakes.FakeSTS{}
	fake.SeedIdentity(awsapi.Identity{Account: "111122223333", ARN: "arn:aws:iam::111122223333:user/ci", UserID: "AIDA1"})
	ctx := context.Background()

	identity, err := fake.CallerIdentity(ctx)
	if err != nil || identity.Account != "111122223333" {
		t.Fatalf("CallerIdentity = %+v, %v; want the seeded identity", identity, err)
	}
	if !slices.Equal(fake.Calls, []string{"CallerIdentity"}) {
		t.Errorf("Calls = %v, want one CallerIdentity call", fake.Calls)
	}
	if len(fake.MutatingCalls()) != 0 || len(fake.ReadCalls()) != 1 {
		t.Errorf("MutatingCalls/ReadCalls = %v/%v, want CallerIdentity to be a read", fake.MutatingCalls(), fake.ReadCalls())
	}

	fake.SetError("CallerIdentity", awsapi.ErrAccessDenied)
	if _, deniedErr := fake.CallerIdentity(ctx); !errors.Is(deniedErr, awsapi.ErrAccessDenied) {
		t.Errorf("CallerIdentity after SetError = %v, want ErrAccessDenied", deniedErr)
	}
	if len(fake.Calls) != 2 {
		t.Errorf("Calls = %v, want the failed call recorded too", fake.Calls)
	}
}

func TestFakeKMSMissingResourcesAreNotFound(t *testing.T) {
	fake := &fakes.FakeKMS{}
	ctx := context.Background()

	if _, err := fake.DescribeKey(ctx, "missing"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("DescribeKey on a missing key = %v, want ErrNotFound", err)
	}
	if _, err := fake.GetAlias(ctx, "alias/tofuops"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("GetAlias on a missing alias = %v, want ErrNotFound", err)
	}
	if _, err := fake.GetKeyPolicy(ctx, "missing", "default"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("GetKeyPolicy on a missing key = %v, want ErrNotFound", err)
	}
	if err := fake.EnableKey(ctx, "missing"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("EnableKey on a missing key = %v, want ErrNotFound", err)
	}
	if err := fake.EnableKeyRotation(ctx, "missing"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("EnableKeyRotation on a missing key = %v, want ErrNotFound", err)
	}
	if _, err := fake.GetKeyRotationStatus(ctx, "missing"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("GetKeyRotationStatus on a missing key = %v, want ErrNotFound", err)
	}
}

func TestFakeKMSCreateKeyAliasPolicyAndTags(t *testing.T) {
	fake := &fakes.FakeKMS{}
	ctx := context.Background()

	key, err := fake.CreateKey(ctx, "tofuops state", awsapi.KeySpecSymmetricDefault, map[string]string{"env": "prod"})
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}
	if key.KeyID == "" || key.ARN == "" || key.Description != "tofuops state" || !key.Enabled {
		t.Fatalf("CreateKey = %+v, want a key with an id, an ARN and the description", key)
	}
	if desc, keyErr := fake.DescribeKey(ctx, key.KeyID); keyErr != nil || desc.ARN != key.ARN {
		t.Fatalf("DescribeKey = %+v, %v; want the created key", desc, keyErr)
	}
	if aliasErr := fake.PutAlias(ctx, "alias/tofuops", key.KeyID); aliasErr != nil {
		t.Fatalf("PutAlias: %v", aliasErr)
	}
	keyID, err := fake.GetAlias(ctx, "alias/tofuops")
	if err != nil || keyID != key.KeyID {
		t.Fatalf("GetAlias = %q, %v; want %q", keyID, err, key.KeyID)
	}
	assertKeyRotationAndPolicy(t, fake, key.KeyID)
}

// assertKeyRotationAndPolicy drives the write-only key operations and reads
// their effect back.
func assertKeyRotationAndPolicy(t *testing.T, fake *fakes.FakeKMS, keyID string) {
	t.Helper()
	ctx := context.Background()
	if err := fake.EnableKeyRotation(ctx, keyID); err != nil {
		t.Fatalf("EnableKeyRotation: %v", err)
	}
	if !fake.KeyRotationEnabled(keyID) {
		t.Error("KeyRotationEnabled is false after EnableKeyRotation")
	}
	if err := fake.PutKeyPolicy(ctx, keyID, "default", `{"Version":"2012-10-17"}`); err != nil {
		t.Fatalf("PutKeyPolicy: %v", err)
	}
	policy, err := fake.GetKeyPolicy(ctx, keyID, "default")
	if err != nil || policy != `{"Version":"2012-10-17"}` {
		t.Fatalf("GetKeyPolicy = %q, %v; want the written policy", policy, err)
	}
	if err := fake.TagResource(ctx, keyID, map[string]string{"env": "prod"}); err != nil {
		t.Fatalf("TagResource: %v", err)
	}
	if tags := fake.KeyTags(keyID); tags["env"] != "prod" {
		t.Errorf("KeyTags = %v, want env=prod", tags)
	}
}

func TestFakeKMSRecordsEveryPortMethod(t *testing.T) {
	fake := &fakes.FakeKMS{}
	ctx := context.Background()
	key, err := fake.CreateKey(ctx, "seed", awsapi.KeySpecSymmetricDefault, nil)
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}
	if err := fake.PutAlias(ctx, "alias/seed", key.KeyID); err != nil {
		t.Fatalf("PutAlias: %v", err)
	}
	if err := fake.PutKeyPolicy(ctx, key.KeyID, "default", "{}"); err != nil {
		t.Fatalf("PutKeyPolicy: %v", err)
	}
	fake.Reset()

	steps := kmsRecorderSteps(fake, key.KeyID)
	if len(steps) != 11 {
		t.Fatalf("the recorder test covers %d methods, want the 11 of KMSAPI", len(steps))
	}
	assertOneCallPerStep(t, &fake.Recorder, steps)
}

// kmsRecorderSteps calls every KMSAPI method once.
func kmsRecorderSteps(fake *fakes.FakeKMS, keyID string) []recorderStep {
	ctx := context.Background()
	return []recorderStep{
		{"DescribeKey", func() error { _, err := fake.DescribeKey(ctx, keyID); return err }},
		{"CreateKey", func() error { _, err := fake.CreateKey(ctx, "second", awsapi.KeySpecSymmetricDefault, nil); return err }},
		{"EnableKey", func() error { return fake.EnableKey(ctx, keyID) }},
		{"EnableKeyRotation", func() error { return fake.EnableKeyRotation(ctx, keyID) }},
		{"GetKeyRotationStatus", func() error { _, err := fake.GetKeyRotationStatus(ctx, keyID); return err }},
		{"ListKeys", func() error { _, err := fake.ListKeys(ctx); return err }},
		{"GetAlias", func() error { _, err := fake.GetAlias(ctx, "alias/seed"); return err }},
		{"PutAlias", func() error { return fake.PutAlias(ctx, "alias/other", keyID) }},
		{"GetKeyPolicy", func() error { _, err := fake.GetKeyPolicy(ctx, keyID, "default"); return err }},
		{"PutKeyPolicy", func() error { return fake.PutKeyPolicy(ctx, keyID, "default", "{}") }},
		{"TagResource", func() error { return fake.TagResource(ctx, keyID, map[string]string{"env": "prod"}) }},
	}
}

func TestFakeKMSInjectsTransientErrorForFirstCalls(t *testing.T) {
	fake := &fakes.FakeKMS{}
	ctx := context.Background()
	key, err := fake.CreateKey(ctx, "state", awsapi.KeySpecSymmetricDefault, nil)
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}
	fake.SetTransientError("PutKeyPolicy", awsapi.ErrPrincipalPropagation, 2)
	for attempt := 1; attempt <= 2; attempt++ {
		if policyErr := fake.PutKeyPolicy(ctx, key.KeyID, "default", "{}"); !errors.Is(policyErr, awsapi.ErrPrincipalPropagation) {
			t.Fatalf("PutKeyPolicy attempt %d = %v, want ErrPrincipalPropagation", attempt, policyErr)
		}
	}
	if policyErr := fake.PutKeyPolicy(ctx, key.KeyID, "default", `{"Version":"2012-10-17"}`); policyErr != nil {
		t.Fatalf("PutKeyPolicy after the transient failures: %v", policyErr)
	}
	if got := fake.KeyPolicy(key.KeyID, "default"); got != `{"Version":"2012-10-17"}` {
		t.Errorf("KeyPolicy = %q, want the stored policy", got)
	}
	calls := 0
	for _, call := range fake.Calls {
		if strings.HasPrefix(call, "PutKeyPolicy ") {
			calls++
		}
	}
	if calls != 3 {
		t.Errorf("PutKeyPolicy calls = %d, want 3 including the transient failures", calls)
	}
}

func TestFakeIAMMissingResourcesAreNotFound(t *testing.T) {
	fake := &fakes.FakeIAM{}
	ctx := context.Background()

	if _, err := fake.GetRole(ctx, "missing"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("GetRole on a missing role = %v, want ErrNotFound", err)
	}
	if _, err := fake.GetPolicyVersion(ctx, "arn:aws:iam::111122223333:policy/missing"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("GetPolicyVersion on a missing policy = %v, want ErrNotFound", err)
	}
	if _, err := fake.GetOpenIDConnectProvider(ctx, "arn:missing"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("GetOpenIDConnectProvider on a missing provider = %v, want ErrNotFound", err)
	}
	if arns, err := fake.ListOpenIDConnectProviders(ctx); err != nil || len(arns) != 0 {
		t.Errorf("ListOpenIDConnectProviders on an empty account = %v, %v; want none", arns, err)
	}
}

func TestFakeIAMOIDCProviders(t *testing.T) {
	fake := &fakes.FakeIAM{}
	ctx := context.Background()

	providerARN, err := fake.CreateOpenIDConnectProvider(ctx, awsapi.OpenIDProvider{
		URL: "https://token.actions.githubusercontent.com", ClientIDs: []string{"sts.amazonaws.com"},
	})
	if err != nil || providerARN == "" {
		t.Fatalf("CreateOpenIDConnectProvider = %q, %v; want an ARN", providerARN, err)
	}
	provider, err := fake.GetOpenIDConnectProvider(ctx, providerARN)
	if err != nil || provider.URL != "token.actions.githubusercontent.com" {
		t.Fatalf("GetOpenIDConnectProvider = %+v, %v; want the created provider in the AWS URL shape", provider, err)
	}
	if arns, listErr := fake.ListOpenIDConnectProviders(ctx); listErr != nil || !slices.Equal(arns, []string{providerARN}) {
		t.Errorf("ListOpenIDConnectProviders = %v, %v; want the created provider", arns, listErr)
	}
	duplicate := awsapi.OpenIDProvider{URL: "https://token.actions.githubusercontent.com"}
	if _, dupErr := fake.CreateOpenIDConnectProvider(ctx, duplicate); !errors.Is(dupErr, awsapi.ErrAlreadyExists) {
		t.Errorf("CreateOpenIDConnectProvider twice = %v, want ErrAlreadyExists", dupErr)
	}
}

func TestFakeIAMRoles(t *testing.T) {
	fake := &fakes.FakeIAM{}
	ctx := context.Background()

	role, err := fake.CreateRole(ctx, awsapi.Role{Name: "tofuops-plan", AssumeRolePolicy: "{}", Description: "plan role"})
	if err != nil || role.ARN == "" {
		t.Fatalf("CreateRole = %+v, %v; want an ARN", role, err)
	}
	if _, dupErr := fake.CreateRole(ctx, awsapi.Role{Name: "tofuops-plan"}); !errors.Is(dupErr, awsapi.ErrAlreadyExists) {
		t.Errorf("CreateRole on an existing role = %v, want ErrAlreadyExists", dupErr)
	}
	if updateErr := fake.UpdateAssumeRolePolicy(ctx, role.Name, `{"Version":"2012-10-17"}`); updateErr != nil {
		t.Fatalf("UpdateAssumeRolePolicy: %v", updateErr)
	}
	updated, err := fake.GetRole(ctx, role.Name)
	if err != nil || updated.AssumeRolePolicy != `{"Version":"2012-10-17"}` {
		t.Fatalf("GetRole = %+v, %v; want the updated trust policy", updated, err)
	}
	boundary := "arn:aws:iam::111122223333:policy/tofuops-boundary"
	if err := fake.PutRolePermissionsBoundary(ctx, role.Name, boundary); err != nil {
		t.Fatalf("PutRolePermissionsBoundary: %v", err)
	}
	if bounded, boundErr := fake.GetRole(ctx, role.Name); boundErr != nil || bounded.PermissionsBoundary != boundary {
		t.Errorf("GetRole permissions boundary = %+v, %v; want %s", bounded, boundErr, boundary)
	}
}

func TestFakeIAMInlineRolePolicies(t *testing.T) {
	fake := &fakes.FakeIAM{}
	ctx := context.Background()
	if _, err := fake.CreateRole(ctx, awsapi.Role{Name: "tofuops-plan", AssumeRolePolicy: "{}"}); err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	if err := fake.PutRolePolicy(ctx, "tofuops-plan", "inline", "{}"); err != nil {
		t.Fatalf("PutRolePolicy: %v", err)
	}
	if names, err := fake.ListRolePolicies(ctx, "tofuops-plan"); err != nil || !slices.Equal(names, []string{"inline"}) {
		t.Errorf("ListRolePolicies = %v, %v; want [inline]", names, err)
	}
	if doc, err := fake.GetRolePolicy(ctx, "tofuops-plan", "inline"); err != nil || doc != "{}" {
		t.Errorf("GetRolePolicy = %q, %v; want {}", doc, err)
	}
}

func TestFakeIAMAttachedAndManagedPolicies(t *testing.T) {
	fake := &fakes.FakeIAM{}
	ctx := context.Background()
	if _, err := fake.CreateRole(ctx, awsapi.Role{Name: "tofuops-plan", AssumeRolePolicy: "{}"}); err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	policyARN := "arn:aws:iam::111122223333:policy/ReadOnlyAccess"
	if err := fake.AttachRolePolicy(ctx, "tofuops-plan", policyARN); err != nil {
		t.Fatalf("AttachRolePolicy: %v", err)
	}
	if err := fake.AttachRolePolicy(ctx, "tofuops-plan", policyARN); err != nil {
		t.Fatalf("AttachRolePolicy twice: %v", err)
	}
	if attached, err := fake.ListAttachedRolePolicies(ctx, "tofuops-plan"); err != nil || !slices.Equal(attached, []string{policyARN}) {
		t.Errorf("ListAttachedRolePolicies = %v, %v; want the attached policy once", attached, err)
	}
	fake.SeedManagedPolicy(policyARN, `{"Version":"2012-10-17"}`)
	if doc, err := fake.GetPolicyVersion(ctx, policyARN); err != nil || doc != `{"Version":"2012-10-17"}` {
		t.Errorf("GetPolicyVersion = %q, %v; want the seeded document", doc, err)
	}
}

func TestFakeIAMRecordsEveryPortMethod(t *testing.T) {
	fake := &fakes.FakeIAM{}
	ctx := context.Background()
	providerARN, err := fake.CreateOpenIDConnectProvider(ctx, awsapi.OpenIDProvider{URL: "https://token.actions.githubusercontent.com"})
	if err != nil {
		t.Fatalf("CreateOpenIDConnectProvider: %v", err)
	}
	if _, roleErr := fake.CreateRole(ctx, awsapi.Role{Name: "tofuops-plan", AssumeRolePolicy: "{}"}); roleErr != nil {
		t.Fatalf("CreateRole: %v", roleErr)
	}
	policyARN := "arn:aws:iam::111122223333:policy/Managed"
	fake.SeedManagedPolicy(policyARN, "{}")
	if policyErr := fake.PutRolePolicy(ctx, "tofuops-plan", "inline", "{}"); policyErr != nil {
		t.Fatalf("PutRolePolicy: %v", policyErr)
	}
	fake.Reset()

	steps := iamRecorderSteps(fake, providerARN, policyARN)
	if len(steps) != 14 {
		t.Fatalf("the recorder test covers %d methods, want the 14 of IAMAPI", len(steps))
	}
	assertOneCallPerStep(t, &fake.Recorder, steps)
}

// iamRecorderSteps calls every IAMAPI method once.
func iamRecorderSteps(fake *fakes.FakeIAM, providerARN, policyARN string) []recorderStep {
	ctx := context.Background()
	return []recorderStep{
		{"GetOpenIDConnectProvider", func() error { _, err := fake.GetOpenIDConnectProvider(ctx, providerARN); return err }},
		{"ListOpenIDConnectProviders", func() error { _, err := fake.ListOpenIDConnectProviders(ctx); return err }},
		{"CreateOpenIDConnectProvider", func() error {
			_, err := fake.CreateOpenIDConnectProvider(ctx, awsapi.OpenIDProvider{URL: "https://example.com"})
			return err
		}},
		{"GetRole", func() error { _, err := fake.GetRole(ctx, "tofuops-plan"); return err }},
		{"CreateRole", func() error { _, err := fake.CreateRole(ctx, awsapi.Role{Name: "tofuops-deploy"}); return err }},
		{"UpdateAssumeRolePolicy", func() error { return fake.UpdateAssumeRolePolicy(ctx, "tofuops-plan", "{}") }},
		{"PutRolePermissionsBoundary", func() error {
			return fake.PutRolePermissionsBoundary(ctx, "tofuops-plan", "arn:aws:iam::111122223333:policy/boundary")
		}},
		{"ListRolePolicies", func() error { _, err := fake.ListRolePolicies(ctx, "tofuops-plan"); return err }},
		{"GetRolePolicy", func() error { _, err := fake.GetRolePolicy(ctx, "tofuops-plan", "inline"); return err }},
		{"PutRolePolicy", func() error { return fake.PutRolePolicy(ctx, "tofuops-plan", "inline", "{}") }},
		{"ListAttachedRolePolicies", func() error { _, err := fake.ListAttachedRolePolicies(ctx, "tofuops-plan"); return err }},
		{"AttachRolePolicy", func() error { return fake.AttachRolePolicy(ctx, "tofuops-plan", policyARN) }},
		{"GetPolicyVersion", func() error { _, err := fake.GetPolicyVersion(ctx, policyARN); return err }},
		{"SimulatePrincipalPolicy", func() error {
			_, err := fake.SimulatePrincipalPolicy(ctx, "arn:aws:iam::111122223333:role/tofuops-plan", []string{"s3:GetObject"})
			return err
		}},
	}
}

func TestFakeIAMSimulatePrincipalPolicySeedsDecisions(t *testing.T) {
	fake := &fakes.FakeIAM{}
	ctx := context.Background()
	policyARN := "arn:aws:iam::111122223333:role/ci"

	fake.DenyActions("s3:CreateBucket")
	results, err := fake.SimulatePrincipalPolicy(ctx, policyARN, []string{"s3:CreateBucket", "iam:CreateRole"})
	if err != nil {
		t.Fatalf("SimulatePrincipalPolicy: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %+v, want one per action", results)
	}
	assertFakeSimulationDecision(t, results[0], false)
	assertFakeSimulationDecision(t, results[1], true)
	if len(fake.Calls) != 1 || !strings.HasPrefix(fake.Calls[0], "SimulatePrincipalPolicy "+policyARN) {
		t.Errorf("Calls = %v, want the simulated policy source recorded", fake.Calls)
	}
	if len(fake.MutatingCalls()) != 0 {
		t.Errorf("MutatingCalls = %v, want simulation to be read-only", fake.MutatingCalls())
	}

	fake.AllowActions("s3:CreateBucket")
	allowed, err := fake.SimulatePrincipalPolicy(ctx, policyARN, []string{"s3:CreateBucket"})
	if err != nil || len(allowed) != 1 {
		t.Fatalf("SimulatePrincipalPolicy after AllowActions = %+v, %v", allowed, err)
	}
	assertFakeSimulationDecision(t, allowed[0], true)
}

// assertFakeSimulationDecision checks one seeded decision.
func assertFakeSimulationDecision(t *testing.T, result awsapi.SimulationResult, wantAllowed bool) {
	t.Helper()
	if result.Allowed != wantAllowed || result.Action == "" || result.Decision == "" {
		t.Errorf("result = %+v, want allowed=%t with action and decision", result, wantAllowed)
	}
}

func TestFakeIAMSimulatePrincipalPolicyErrorInjection(t *testing.T) {
	fake := &fakes.FakeIAM{}
	ctx := context.Background()
	policyARN := "arn:aws:iam::111122223333:role/ci"

	fake.SetError("SimulatePrincipalPolicy", awsapi.ErrAccessDenied)
	if _, err := fake.SimulatePrincipalPolicy(ctx, policyARN, []string{"s3:CreateBucket"}); !errors.Is(err, awsapi.ErrAccessDenied) {
		t.Errorf("SimulatePrincipalPolicy after SetError = %v, want ErrAccessDenied", err)
	}
	if len(fake.Calls) != 1 || !strings.HasPrefix(fake.Calls[0], "SimulatePrincipalPolicy "+policyARN) {
		t.Errorf("failed call was not recorded: %v", fake.Calls)
	}
}

func TestFakeDynamoMissingTableIsNotFound(t *testing.T) {
	fake := &fakes.FakeDynamo{}
	ctx := context.Background()

	if _, err := fake.DescribeTable(ctx, "missing"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("DescribeTable on a missing table = %v, want ErrNotFound", err)
	}
	if err := fake.EnablePITR(ctx, "missing"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("EnablePITR on a missing table = %v, want ErrNotFound", err)
	}
	if err := fake.PutDeletionProtection(ctx, "missing", true); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("PutDeletionProtection on a missing table = %v, want ErrNotFound", err)
	}
	if _, err := fake.DescribePITR(ctx, "missing"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("DescribePITR on a missing table = %v, want ErrNotFound", err)
	}
}

func TestFakeDynamoTableLifecycle(t *testing.T) {
	fake := &fakes.FakeDynamo{}
	ctx := context.Background()

	table, err := fake.CreateTable(ctx, awsapi.Table{
		Name: "tofuops-locks", KeyName: "LockID", KeyType: "S",
		KMSKeyARN: "arn:aws:kms:us-east-1:111122223333:key/key-1",
	})
	if err != nil || table.ARN == "" {
		t.Fatalf("CreateTable = %+v, %v; want an ARN", table, err)
	}
	if _, dupErr := fake.CreateTable(ctx, awsapi.Table{Name: "tofuops-locks"}); !errors.Is(dupErr, awsapi.ErrAlreadyExists) {
		t.Errorf("CreateTable on an existing table = %v, want ErrAlreadyExists", dupErr)
	}
	if pitrErr := fake.EnablePITR(ctx, "tofuops-locks"); pitrErr != nil {
		t.Fatalf("EnablePITR: %v", pitrErr)
	}
	if !fake.PITREnabled("tofuops-locks") {
		t.Error("PITREnabled is false after EnablePITR")
	}
	if protectErr := fake.PutDeletionProtection(ctx, "tofuops-locks", true); protectErr != nil {
		t.Fatalf("PutDeletionProtection: %v", protectErr)
	}
	described, err := fake.DescribeTable(ctx, "tofuops-locks")
	if err != nil || !described.DeletionProtection || described.KeyName != "LockID" {
		t.Fatalf("DescribeTable = %+v, %v; want deletion protection on and the seeded key schema", described, err)
	}
}

func TestFakeDynamoRecordsEveryPortMethod(t *testing.T) {
	fake := &fakes.FakeDynamo{}
	ctx := context.Background()
	if _, err := fake.CreateTable(ctx, awsapi.Table{Name: "tofuops-locks", KeyName: "LockID", KeyType: "S"}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	fake.Reset()

	steps := []recorderStep{
		{"DescribeTable", func() error { _, err := fake.DescribeTable(ctx, "tofuops-locks"); return err }},
		{"DescribePITR", func() error { _, err := fake.DescribePITR(ctx, "tofuops-locks"); return err }},
		{"CreateTable", func() error { _, err := fake.CreateTable(ctx, awsapi.Table{Name: "second"}); return err }},
		{"EnablePITR", func() error { return fake.EnablePITR(ctx, "tofuops-locks") }},
		{"PutDeletionProtection", func() error { return fake.PutDeletionProtection(ctx, "tofuops-locks", true) }},
	}
	if len(steps) != 5 {
		t.Fatalf("the recorder test covers %d methods, want the 5 of DynamoAPI", len(steps))
	}
	assertOneCallPerStep(t, &fake.Recorder, steps)
}

func TestFakeSSMParameterDefaultsAndWrites(t *testing.T) {
	fake := &fakes.FakeSSM{}
	ctx := context.Background()

	if _, err := fake.GetParameter(ctx, "/tofuops/prod/key"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("GetParameter on a missing parameter = %v, want ErrNotFound", err)
	}
	written, err := fake.PutParameter(ctx, awsapi.Parameter{Name: "/tofuops/prod/key", Value: "first", Type: awsapi.ParameterTypeSecureString}, false)
	if err != nil || written.Version != 1 {
		t.Fatalf("PutParameter = %+v, %v; want version 1", written, err)
	}
	if _, dupErr := fake.PutParameter(ctx, awsapi.Parameter{Name: "/tofuops/prod/key", Value: "second"}, false); !errors.Is(dupErr, awsapi.ErrAlreadyExists) {
		t.Errorf("PutParameter without overwrite = %v, want ErrAlreadyExists", dupErr)
	}
	overwritten, err := fake.PutParameter(ctx, awsapi.Parameter{Name: "/tofuops/prod/key", Value: "second"}, true)
	if err != nil || overwritten.Version != 2 {
		t.Fatalf("PutParameter with overwrite = %+v, %v; want version 2", overwritten, err)
	}
	got, err := fake.GetParameter(ctx, "/tofuops/prod/key")
	if err != nil || got.Value != "second" || got.Version != 2 {
		t.Fatalf("GetParameter = %+v, %v; want the overwritten value", got, err)
	}
}

func TestFakeSSMRecordsEveryPortMethod(t *testing.T) {
	fake := &fakes.FakeSSM{}
	ctx := context.Background()
	if _, err := fake.PutParameter(ctx, awsapi.Parameter{Name: "/tofuops/key", Value: "v"}, true); err != nil {
		t.Fatalf("PutParameter: %v", err)
	}
	fake.Reset()

	steps := []recorderStep{
		{"GetParameter", func() error { _, err := fake.GetParameter(ctx, "/tofuops/key"); return err }},
		{"PutParameter", func() error {
			_, err := fake.PutParameter(ctx, awsapi.Parameter{Name: "/tofuops/key", Value: "v2"}, true)
			return err
		}},
	}
	assertOneCallPerStep(t, &fake.Recorder, steps)
}

func TestFakeSecretsManagerMissingSecretIsNotFound(t *testing.T) {
	fake := &fakes.FakeSecretsManager{}
	ctx := context.Background()

	if _, err := fake.GetSecretValue(ctx, "tofuops/prod"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("GetSecretValue on a missing secret = %v, want ErrNotFound", err)
	}
	if _, err := fake.DescribeSecret(ctx, "tofuops/prod"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("DescribeSecret on a missing secret = %v, want ErrNotFound", err)
	}
	if _, err := fake.PutSecretValue(ctx, "tofuops/prod", "value"); !errors.Is(err, awsapi.ErrNotFound) {
		t.Errorf("PutSecretValue on a missing secret = %v, want ErrNotFound", err)
	}
}

func TestFakeSecretsManagerCreateAndDescribe(t *testing.T) {
	fake := &fakes.FakeSecretsManager{}
	ctx := context.Background()

	created, err := fake.CreateSecret(ctx, awsapi.Secret{Name: "tofuops/prod", Description: "state key"}, "first")
	if err != nil || created.ARN == "" {
		t.Fatalf("CreateSecret = %+v, %v; want an ARN", created, err)
	}
	if _, dupErr := fake.CreateSecret(ctx, awsapi.Secret{Name: "tofuops/prod"}, "again"); !errors.Is(dupErr, awsapi.ErrAlreadyExists) {
		t.Errorf("CreateSecret on an existing secret = %v, want ErrAlreadyExists", dupErr)
	}
	described, err := fake.DescribeSecret(ctx, "tofuops/prod")
	if err != nil || described.Description != "state key" {
		t.Fatalf("DescribeSecret = %+v, %v; want the description", described, err)
	}
}

func TestFakeSecretsManagerValuesAndSeeds(t *testing.T) {
	fake := &fakes.FakeSecretsManager{}
	ctx := context.Background()
	if _, err := fake.CreateSecret(ctx, awsapi.Secret{Name: "tofuops/prod"}, "first"); err != nil {
		t.Fatalf("CreateSecret: %v", err)
	}
	value, err := fake.GetSecretValue(ctx, "tofuops/prod")
	if err != nil || value.Value != "first" || value.VersionID == "" {
		t.Fatalf("GetSecretValue = %+v, %v; want the created value", value, err)
	}
	updated, err := fake.PutSecretValue(ctx, "tofuops/prod", "second")
	if err != nil || updated.Value != "second" || updated.VersionID == value.VersionID {
		t.Fatalf("PutSecretValue = %+v, %v; want a new version", updated, err)
	}
	seeded := fake.SeedSecret("tofuops/dev", "seeded")
	if seeded.ARN == "" {
		t.Fatal("SeedSecret returned no ARN")
	}
	if got, seedErr := fake.GetSecretValue(ctx, "tofuops/dev"); seedErr != nil || got.Value != "seeded" {
		t.Errorf("GetSecretValue of the seeded secret = %+v, %v", got, seedErr)
	}
}

func TestFakeSecretsManagerRecordsEveryPortMethod(t *testing.T) {
	fake := &fakes.FakeSecretsManager{}
	ctx := context.Background()
	if _, err := fake.CreateSecret(ctx, awsapi.Secret{Name: "tofuops/prod"}, "value"); err != nil {
		t.Fatalf("CreateSecret: %v", err)
	}
	fake.Reset()

	steps := []recorderStep{
		{"GetSecretValue", func() error { _, err := fake.GetSecretValue(ctx, "tofuops/prod"); return err }},
		{"DescribeSecret", func() error { _, err := fake.DescribeSecret(ctx, "tofuops/prod"); return err }},
		{"CreateSecret", func() error { _, err := fake.CreateSecret(ctx, awsapi.Secret{Name: "tofuops/dev"}, "v"); return err }},
		{"PutSecretValue", func() error { _, err := fake.PutSecretValue(ctx, "tofuops/prod", "v2"); return err }},
	}
	if len(steps) != 4 {
		t.Fatalf("the recorder test covers %d methods, want the 4 of SecretsManagerAPI", len(steps))
	}
	assertOneCallPerStep(t, &fake.Recorder, steps)
}

// assertOneCallPerStep proves every port method records exactly one call named
// after itself.
func assertOneCallPerStep(t *testing.T, recorder *fakes.Recorder, steps []recorderStep) {
	t.Helper()
	for _, step := range steps {
		before := len(recorder.Calls)
		if err := step.run(); err != nil {
			t.Errorf("%s: %v", step.method, err)
		}
		if len(recorder.Calls) != before+1 {
			t.Errorf("%s recorded %d calls, want exactly 1", step.method, len(recorder.Calls)-before)
			continue
		}
		if !strings.HasPrefix(recorder.Calls[before], step.method) {
			t.Errorf("%s recorded %q, want a call named after the method", step.method, recorder.Calls[before])
		}
	}
}
