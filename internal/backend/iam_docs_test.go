package backend

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/config"
)

const (
	docAccount  = "454334563305"
	docRegion   = "us-east-1"
	docProject  = "linia"
	docOIDCARN  = "arn:aws:iam::454334563305:oidc-provider/token.actions.githubusercontent.com"
	docPlanARN  = "arn:aws:iam::454334563305:role/linia-tofu-plan"
	docDevARN   = "arn:aws:iam::454334563305:role/linia-tofu-deploy-dev"
	docKeyARN   = "arn:aws:kms:us-east-1:454334563305:key/key-1"
	docBucket   = "linia-tfstate-454334563305"
	docPlanName = "linia-tofu-plan-state"
	docDepName  = "linia-tofu-deploy-state"
)

// docConfig loads a configuration for policy document tests with the extra
// YAML appended.
func docConfig(t *testing.T, extra string) *config.Config {
	t.Helper()
	body := `schema_version: 1
project: linia
account_id: "` + docAccount + `"
region: ` + docRegion + `
state:
  prefix: tofuops
envs: [dev, prod]
github:
  org: Stone-IT-Cloud
  repo: linia
  oidc_provider_arn: ` + docOIDCARN + `
` + extra
	cfg, err := config.LoadBytes([]byte(body), "tofuops.yaml")
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	return cfg
}

// policyJSON decodes a policy document into its statement objects.
func policyJSON(t *testing.T, document string) []map[string]any {
	t.Helper()
	var raw struct {
		Version   string           `json:"Version"`
		Statement []map[string]any `json:"Statement"`
	}
	if err := json.Unmarshal([]byte(document), &raw); err != nil {
		t.Fatalf("policy is not valid JSON: %v\n%s", err, document)
	}
	if raw.Version != policyVersion {
		t.Errorf("policy Version = %q, want %q", raw.Version, policyVersion)
	}
	return raw.Statement
}

// statementActions returns every action named by a statement, accepting both
// the string and the array form.
func statementActions(t *testing.T, statement map[string]any) []string {
	t.Helper()
	switch action := statement["Action"].(type) {
	case string:
		return []string{action}
	case []any:
		out := make([]string, 0, len(action))
		for _, item := range action {
			text, ok := item.(string)
			if !ok {
				t.Fatalf("action entry %v is not a string", item)
			}
			out = append(out, text)
		}
		return out
	default:
		t.Fatalf("statement Action = %v (%T), want a string or array", statement["Action"], statement["Action"])
		return nil
	}
}

// policyActions returns every action of every statement.
func policyActions(t *testing.T, document string) []string {
	t.Helper()
	statements := policyJSON(t, document)
	actions := make([]string, 0, len(statements)*2)
	for _, statement := range statements {
		actions = append(actions, statementActions(t, statement)...)
	}
	return actions
}

// statementResources returns every resource string of a statement.
func statementResources(t *testing.T, statement map[string]any) []string {
	t.Helper()
	switch resource := statement["Resource"].(type) {
	case string:
		return []string{resource}
	case []any:
		out := make([]string, 0, len(resource))
		for _, item := range resource {
			text, ok := item.(string)
			if !ok {
				t.Fatalf("resource entry %v is not a string", item)
			}
			out = append(out, text)
		}
		return out
	default:
		t.Fatalf("statement Resource = %v (%T), want a string or array", statement["Resource"], statement["Resource"])
		return nil
	}
}

// policyResources returns every resource of every statement.
func policyResources(t *testing.T, document string) []string {
	t.Helper()
	statements := policyJSON(t, document)
	resources := make([]string, 0, len(statements)*2)
	for _, statement := range statements {
		resources = append(resources, statementResources(t, statement)...)
	}
	return resources
}

func TestPlanTrustHasTheWildcardSubjectAndAudience(t *testing.T) {
	document := PlanTrust(docConfig(t, ""))
	statements := policyJSON(t, document)
	if len(statements) != 1 {
		t.Fatalf("PlanTrust has %d statements, want 1", len(statements))
	}
	statement := statements[0]
	if statement["Effect"] != "Allow" || statement["Action"] != "sts:AssumeRoleWithWebIdentity" {
		t.Errorf("statement = %v, want Allow sts:AssumeRoleWithWebIdentity", statement)
	}
	principal, ok := statement["Principal"].(map[string]any)
	if !ok || principal["Federated"] != docOIDCARN {
		t.Errorf("Principal = %v, want the OIDC provider %s", statement["Principal"], docOIDCARN)
	}
	condition, ok := statement["Condition"].(map[string]any)
	if !ok {
		t.Fatalf("Condition = %v, want an object", statement["Condition"])
	}
	assertConditionValue(t, condition, "StringEquals", oidcAudienceKey, oidcAudience)
	assertConditionValue(t, condition, "StringLike", oidcSubjectKey, "repo:Stone-IT-Cloud/linia:*")
}

// assertConditionValue checks one condition operator/key pair.
func assertConditionValue(t *testing.T, condition map[string]any, operator, key, want string) {
	t.Helper()
	group, ok := condition[operator].(map[string]any)
	if !ok {
		t.Fatalf("Condition.%s = %v, want an object", operator, condition[operator])
	}
	if got := group[key]; got != want {
		t.Errorf("Condition.%s.%s = %v, want %q", operator, key, got, want)
	}
}

func TestDeployTrustIsExactPerEnvironment(t *testing.T) {
	cfg := docConfig(t, "")
	for _, env := range []string{"dev", "prod"} {
		document := DeployTrust(cfg, env)
		statements := policyJSON(t, document)
		if len(statements) != 1 {
			t.Fatalf("DeployTrust(%s) has %d statements, want 1", env, len(statements))
		}
		condition, ok := statements[0]["Condition"].(map[string]any)
		if !ok {
			t.Fatalf("DeployTrust(%s) Condition = %v", env, statements[0]["Condition"])
		}
		want := "repo:Stone-IT-Cloud/linia:environment:" + env
		assertConditionValue(t, condition, "StringEquals", oidcAudienceKey, oidcAudience)
		assertConditionValue(t, condition, "StringEquals", oidcSubjectKey, want)
		if _, wildcard := condition["StringLike"]; wildcard {
			t.Errorf("DeployTrust(%s) uses StringLike, want StringEquals only", env)
		}
		if strings.Contains(document, ":*") {
			t.Errorf("DeployTrust(%s) contains a wildcard subject: %s", env, document)
		}
	}
	if strings.Contains(DeployTrust(cfg, "prod"), "environment:dev") {
		t.Error("DeployTrust(prod) contains the dev environment subject")
	}
}

func TestPlanRolePolicyIsReadOnlyAndLeastPrivilege(t *testing.T) {
	cfg := docConfig(t, "")
	document := PlanRolePolicy(cfg, []string{docKeyARN})

	forbidden := []string{
		"s3:PutObject", "s3:DeleteObject", "s3:DeleteBucket",
		"kms:Encrypt", "kms:GenerateDataKey", "kms:ScheduleKeyDeletion",
		"iam:CreateRole", "iam:AttachRolePolicy", "iam:PutRolePolicy", "iam:PassRole",
		"ssm:PutParameter", "secretsmanager:PutSecretValue",
	}
	actions := policyActions(t, document)
	for _, action := range actions {
		if slices.Contains(forbidden, action) {
			t.Errorf("PlanRolePolicy contains forbidden action %q", action)
		}
		if strings.HasPrefix(action, "iam:") {
			t.Errorf("PlanRolePolicy contains IAM action %q, want no IAM write access", action)
		}
	}
	for _, want := range []string{"s3:GetObject", "s3:ListBucket", "kms:Decrypt", "kms:DescribeKey"} {
		if !slices.Contains(actions, want) {
			t.Errorf("PlanRolePolicy actions = %v, want %q", actions, want)
		}
	}
	resources := policyResources(t, document)
	for _, want := range []string{
		"arn:aws:s3:::" + docBucket,
		"arn:aws:s3:::" + docBucket + "/tofuops/*",
		docKeyARN,
	} {
		if !slices.Contains(resources, want) {
			t.Errorf("PlanRolePolicy resources = %v, want %q", resources, want)
		}
	}
}

func TestPlanRolePolicySecretPermissionsPerKind(t *testing.T) {
	cases := []struct {
		name     string
		extra    string
		actions  []string
		resource string
	}{
		{"ssm", "secrets:\n  kind: ssm\n  prefix: linia/tf\n", []string{"ssm:GetParameter"}, "arn:aws:ssm:" + docRegion + ":" + docAccount + ":parameter/linia/tf/dev"},
		{"sm", "secrets:\n  kind: sm\n  prefix: linia/tf\n", []string{"secretsmanager:GetSecretValue", "secretsmanager:DescribeSecret"}, "arn:aws:secretsmanager:" + docRegion + ":" + docAccount + ":secret:linia/tf/dev*"},
		{"github", "secrets:\n  kind: github\n", nil, ""},
		{"none", "", nil, ""},
	}
	for _, tc := range cases {
		cfg := docConfig(t, tc.extra)
		document := PlanRolePolicy(cfg, nil)
		actions := policyActions(t, document)
		resources := policyResources(t, document)
		if len(tc.actions) == 0 {
			for _, action := range actions {
				if strings.HasPrefix(action, "ssm:") || strings.HasPrefix(action, "secretsmanager:") {
					t.Errorf("%s: PlanRolePolicy action %q, want no secret permissions", tc.name, action)
				}
			}
			continue
		}
		for _, want := range tc.actions {
			if !slices.Contains(actions, want) {
				t.Errorf("%s: actions = %v, want %q", tc.name, actions, want)
			}
		}
		if !slices.Contains(resources, tc.resource) {
			t.Errorf("%s: resources = %v, want %q", tc.name, resources, tc.resource)
		}
	}
}

func TestPlanRolePolicyListsOnlyResolvedKeyARNs(t *testing.T) {
	cfg := docConfig(t, "")
	document := PlanRolePolicy(cfg, nil)
	if strings.Contains(document, ":alias/") {
		t.Errorf("PlanRolePolicy = %s, want no alias ARN: an IAM policy authorises KMS actions on key ARNs only", document)
	}
	if strings.Contains(document, "TofuopsPlanKMSDecrypt") {
		t.Errorf("PlanRolePolicy = %s, want no KMS statement while every key ARN is unknown", document)
	}
	withKeys := PlanRolePolicy(cfg, []string{"", docKeyARN, docKeyARN})
	resources := policyResources(t, withKeys)
	want := []string{"arn:aws:s3:::" + "linia-tfstate-454334563305", "arn:aws:s3:::" + "linia-tfstate-454334563305/tofuops/*", docKeyARN}
	if !slices.Equal(resources, want) {
		t.Errorf("resources = %v, want %v", resources, want)
	}
	if got := strings.Count(withKeys, docKeyARN); got != 1 {
		t.Errorf("key ARN appears %d times, want once", got)
	}
}

func TestDeployRolePolicyCoversItsEnvironment(t *testing.T) {
	cfg := docConfig(t, "")
	document := DeployRolePolicy(cfg, "dev", docKeyARN)

	actions := policyActions(t, document)
	for _, want := range []string{
		"s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:ListBucket",
		"kms:Decrypt", "kms:Encrypt", "kms:GenerateDataKey", "kms:DescribeKey",
	} {
		if !slices.Contains(actions, want) {
			t.Errorf("DeployRolePolicy actions = %v, want %q", actions, want)
		}
	}
	resources := policyResources(t, document)
	for _, want := range []string{
		"arn:aws:s3:::" + docBucket,
		"arn:aws:s3:::" + docBucket + "/tofuops/dev/*",
		docKeyARN,
	} {
		if !slices.Contains(resources, want) {
			t.Errorf("DeployRolePolicy resources = %v, want %q", resources, want)
		}
	}
	if strings.Contains(document, "/tofuops/prod/") {
		t.Error("DeployRolePolicy(dev) reaches the prod state prefix")
	}
}

func TestDeployRolePolicyFallsBackToAliasARN(t *testing.T) {
	cfg := docConfig(t, "")
	resources := policyResources(t, DeployRolePolicy(cfg, "prod"))
	want := "arn:aws:kms:" + docRegion + ":" + docAccount + ":alias/linia-tfstate-prod"
	if !slices.Contains(resources, want) {
		t.Errorf("DeployRolePolicy resources = %v, want alias ARN %q", resources, want)
	}
}

func TestKMSKeyPolicyGrantsExactRolePermissions(t *testing.T) {
	cfg := docConfig(t, "")
	document := KMSKeyPolicy(cfg, "dev", docPlanARN, docDevARN)
	statements := policyJSON(t, document)

	root := "arn:aws:iam::" + docAccount + ":root"
	assertKMSStatement(t, statements, root, []string{"kms:*"})
	planDescribe := findStatementByActions(t, statements, []string{"kms:DescribeKey", "kms:GetKeyPolicy"})
	if !principalContains(planDescribe, docPlanARN) || !principalContains(planDescribe, docDevARN) {
		t.Errorf("metadata statement principals = %v, want both role ARNs", planDescribe["Principal"])
	}
	deployUse := findStatementByActions(t, statements, []string{"kms:Decrypt", "kms:GenerateDataKey", "kms:Encrypt"})
	assertOnlyRolePrincipal(t, deployUse, docDevARN)
	planUse := decryptStatements(t, statements)
	if len(planUse) != 1 {
		t.Fatalf("KMSKeyPolicy has %d kms:Decrypt statements, want 2 (deploy and plan)", len(planUse)+1)
	}
	assertOnlyRolePrincipal(t, planUse[0], docPlanARN)
	for _, statement := range statements {
		if principal, ok := statement["Principal"].(string); ok {
			t.Errorf("KMSKeyPolicy has a wildcard principal %q", principal)
		}
	}
}

// decryptStatements returns the statements that grant kms:Decrypt without
// kms:GenerateDataKey (the plan role statement).
func decryptStatements(t *testing.T, statements []map[string]any) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, statement := range statements {
		actions := statementActions(t, statement)
		if !slices.Contains(actions, "kms:Decrypt") {
			continue
		}
		if slices.Contains(actions, "kms:GenerateDataKey") {
			continue
		}
		if isRootPrincipal(statement) {
			continue
		}
		out = append(out, statement)
	}
	return out
}

// isRootPrincipal reports whether the statement principal is the account root.
func isRootPrincipal(statement map[string]any) bool {
	principal, ok := statement["Principal"].(map[string]any)
	if !ok {
		return false
	}
	value, _ := principal["AWS"].(string)
	return strings.HasSuffix(value, ":root")
}

// assertKMSStatement checks one principal has exactly the expected actions.
func assertKMSStatement(t *testing.T, statements []map[string]any, principal string, actions []string) {
	t.Helper()
	for _, statement := range statements {
		if principalContains(statement, principal) {
			got := statementActions(t, statement)
			for _, action := range actions {
				if !slices.Contains(got, action) {
					t.Errorf("statement for %s actions = %v, want %q", principal, got, action)
				}
			}
			return
		}
	}
	t.Errorf("no statement for principal %s in %v", principal, statements)
}

// principalContains reports whether an AWS principal value includes arn.
func principalContains(statement map[string]any, arn string) bool {
	principal, ok := statement["Principal"].(map[string]any)
	if !ok {
		return false
	}
	switch value := principal["AWS"].(type) {
	case string:
		return value == arn
	case []any:
		for _, item := range value {
			if item == arn {
				return true
			}
		}
	}
	return false
}

// assertOnlyRolePrincipal checks the statement principal is exactly arn.
func assertOnlyRolePrincipal(t *testing.T, statement map[string]any, arn string) {
	t.Helper()
	principal, ok := statement["Principal"].(map[string]any)
	if !ok {
		t.Fatalf("statement Principal = %v, want an AWS principal map", statement["Principal"])
	}
	if principal["AWS"] != arn {
		t.Errorf("statement principal = %v, want only %s", principal["AWS"], arn)
	}
}

// findStatementByActions returns the statement that carries every action.
func findStatementByActions(t *testing.T, statements []map[string]any, actions []string) map[string]any {
	t.Helper()
	for _, statement := range statements {
		got := statementActions(t, statement)
		all := true
		for _, action := range actions {
			if !slices.Contains(got, action) {
				all = false
				break
			}
		}
		if all {
			return statement
		}
	}
	t.Fatalf("no statement carries actions %v", actions)
	return nil
}

func TestNormalizePolicyIgnoresStatementOrderAndWhitespace(t *testing.T) {
	first := `{"Version":"2012-10-17","Statement":[{"Sid":"B","Effect":"Allow","Action":"s3:GetObject"},{"Sid":"A","Effect":"Allow","Action":"s3:ListBucket"}]}`
	second := `{
  "Statement": [
    {"Action": "s3:ListBucket", "Effect": "Allow", "Sid": "A"},
    {"Action": "s3:GetObject", "Effect": "Allow", "Sid": "B"}
  ],
  "Version": "2012-10-17"
}`
	normalizedFirst, err := NormalizePolicy(first)
	if err != nil {
		t.Fatalf("NormalizePolicy(first): %v", err)
	}
	normalizedSecond, err := NormalizePolicy(second)
	if err != nil {
		t.Fatalf("NormalizePolicy(second): %v", err)
	}
	if normalizedFirst != normalizedSecond {
		t.Errorf("normalized policies differ:\n%s\n%s", normalizedFirst, normalizedSecond)
	}
	if !strings.Contains(normalizedFirst, "\n") {
		t.Error("NormalizePolicy returned compact JSON, want indented JSON")
	}
}

func TestNormalizePolicyRejectsAnInvalidDocument(t *testing.T) {
	if _, err := NormalizePolicy("{ not json"); err == nil {
		t.Error("NormalizePolicy accepted an invalid document")
	}
	if _, err := NormalizePolicy(`{"Version":"2012-10-17","Statement":42}`); err == nil {
		t.Error("NormalizePolicy accepted a non-object Statement")
	}
}

// statementPolicy wraps one statement in a policy document.
func statementPolicy(statement string) string {
	return `{"Version":"2012-10-17","Statement":[` + statement + `]}`
}

// assertNormalizedEqual checks two policies render the same canonical form.
func assertNormalizedEqual(t *testing.T, first, second string) {
	t.Helper()
	normalizedFirst, err := NormalizePolicy(first)
	if err != nil {
		t.Fatalf("NormalizePolicy(first): %v", err)
	}
	normalizedSecond, err := NormalizePolicy(second)
	if err != nil {
		t.Fatalf("NormalizePolicy(second): %v", err)
	}
	if normalizedFirst != normalizedSecond {
		t.Errorf("normalized policies differ:\n%s\n%s", normalizedFirst, normalizedSecond)
	}
}

// assertNormalizedDifferent checks two policies keep distinct canonical forms.
func assertNormalizedDifferent(t *testing.T, first, second string) {
	t.Helper()
	normalizedFirst, err := NormalizePolicy(first)
	if err != nil {
		t.Fatalf("NormalizePolicy(first): %v", err)
	}
	normalizedSecond, err := NormalizePolicy(second)
	if err != nil {
		t.Fatalf("NormalizePolicy(second): %v", err)
	}
	if normalizedFirst == normalizedSecond {
		t.Errorf("genuinely different policies normalized equal:\n%s", normalizedFirst)
	}
}

func TestNormalizePolicyCanonicalizesScalarArrayAndOrder(t *testing.T) {
	cases := []struct {
		name          string
		first, second string
	}{
		{
			"principal members",
			statementPolicy(`{"Sid":"S","Effect":"Allow","Principal":{"AWS":["arn:b","arn:a"],"Service":"s3.amazonaws.com"},"Action":"s3:GetObject"}`),
			statementPolicy(`{"Sid":"S","Effect":"Allow","Principal":{"Service":["s3.amazonaws.com"],"AWS":["arn:a","arn:b"]},"Action":["s3:GetObject"]}`),
		},
		{
			"not principal members",
			statementPolicy(`{"Sid":"S","Effect":"Deny","NotPrincipal":{"AWS":["arn:b","arn:a"],"Federated":"oidc"},"Action":"s3:GetObject"}`),
			statementPolicy(`{"Sid":"S","Effect":"Deny","NotPrincipal":{"Federated":["oidc"],"AWS":["arn:a","arn:b"]},"Action":["s3:GetObject"]}`),
		},
		{
			"action array order",
			statementPolicy(`{"Sid":"S","Effect":"Allow","Action":["s3:ListBucket","s3:GetObject"]}`),
			statementPolicy(`{"Sid":"S","Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"]}`),
		},
		{
			"not action scalar and array",
			statementPolicy(`{"Sid":"S","Effect":"Deny","NotAction":"iam:DeleteUser"}`),
			statementPolicy(`{"Sid":"S","Effect":"Deny","NotAction":["iam:DeleteUser"]}`),
		},
		{
			"resource array order",
			statementPolicy(`{"Sid":"S","Effect":"Allow","Action":"s3:GetObject","Resource":["arn:b","arn:a"]}`),
			statementPolicy(`{"Sid":"S","Effect":"Allow","Action":"s3:GetObject","Resource":["arn:a","arn:b"]}`),
		},
		{
			"not resource scalar and array",
			statementPolicy(`{"Sid":"S","Effect":"Deny","Action":"s3:*","NotResource":"arn:a"}`),
			statementPolicy(`{"Sid":"S","Effect":"Deny","Action":"s3:*","NotResource":["arn:a"]}`),
		},
		{
			"condition values",
			statementPolicy(`{"Sid":"S","Effect":"Allow","Action":"s3:GetObject","Condition":{"StringEquals":{"key":["b","a"],"other":"x"}}}`),
			statementPolicy(`{"Sid":"S","Effect":"Allow","Action":"s3:GetObject","Condition":{"StringEquals":{"other":["x"],"key":["a","b"]}}}`),
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assertNormalizedEqual(t, testCase.first, testCase.second)
		})
	}
}

func TestNormalizePolicyRendersObjectAndOneElementStatementIdentically(t *testing.T) {
	statement := `{"Sid":"S","Effect":"Allow","Action":"s3:GetObject"}`
	asObject := `{"Version":"2012-10-17","Statement":` + statement + `}`
	asArray := statementPolicy(statement)

	assertNormalizedEqual(t, asObject, asArray)
}

func TestNormalizePolicySortsStatementsBySidThenCanonicalJSON(t *testing.T) {
	first := `{"Version":"2012-10-17","Statement":[` +
		`{"Sid":"Same","Effect":"Allow","Action":"s3:ListBucket"},` +
		`{"Sid":"Same","Effect":"Allow","Action":"s3:GetObject"}]}`
	second := `{"Version":"2012-10-17","Statement":[` +
		`{"Sid":"Same","Effect":"Allow","Action":"s3:GetObject"},` +
		`{"Sid":"Same","Effect":"Allow","Action":"s3:ListBucket"}]}`

	assertNormalizedEqual(t, first, second)
}

func TestNormalizePolicyKeepsGenuinelyDifferentPoliciesApart(t *testing.T) {
	base := statementPolicy(`{"Sid":"S","Effect":"Allow","Principal":{"AWS":"arn:a"},"Action":["s3:GetObject","s3:ListBucket"],"Resource":"arn:a","Condition":{"StringEquals":{"key":"value"}}}`)
	variants := map[string]string{
		"extra action":              statementPolicy(`{"Sid":"S","Effect":"Allow","Principal":{"AWS":"arn:a"},"Action":["s3:GetObject","s3:ListBucket","s3:PutObject"],"Resource":"arn:a","Condition":{"StringEquals":{"key":"value"}}}`),
		"different principal":       statementPolicy(`{"Sid":"S","Effect":"Allow","Principal":{"AWS":"arn:b"},"Action":["s3:GetObject","s3:ListBucket"],"Resource":"arn:a","Condition":{"StringEquals":{"key":"value"}}}`),
		"different condition value": statementPolicy(`{"Sid":"S","Effect":"Allow","Principal":{"AWS":"arn:a"},"Action":["s3:GetObject","s3:ListBucket"],"Resource":"arn:a","Condition":{"StringEquals":{"key":"other"}}}`),
	}
	for name, variant := range variants {
		t.Run(name, func(t *testing.T) {
			assertNormalizedDifferent(t, base, variant)
		})
	}
}

func TestPolicyNamesComeFromConfig(t *testing.T) {
	cfg := docConfig(t, "")
	if got := cfg.PlanPolicyName(); got != docPlanName {
		t.Errorf("PlanPolicyName = %q, want %q", got, docPlanName)
	}
	if got := cfg.DeployPolicyName(); got != docDepName {
		t.Errorf("DeployPolicyName = %q, want %q", got, docDepName)
	}
	wantAlias := "arn:aws:kms:" + docRegion + ":" + docAccount + ":alias/linia-tfstate-dev"
	if got := cfg.KMSAliasResourceARN("dev"); got != wantAlias {
		t.Errorf("KMSAliasResourceARN(dev) = %q, want %q", got, wantAlias)
	}
}

func TestRequiredPlanAndDeployManagedPoliciesDeduplicateExtras(t *testing.T) {
	shared := "arn:aws:iam::454334563305:policy/extra"
	deployOnly := "arn:aws:iam::454334563305:policy/deploy-only"
	cfg := docConfig(t, "deploy:\n"+
		"  extra_managed_policy_arns:\n    - "+shared+"\n    - "+shared+"\n"+
		"  extra_deploy_managed_policy_arns:\n    - "+deployOnly+"\n    - "+shared+"\n")
	planWant := []string{"arn:aws:iam::aws:policy/ReadOnlyAccess", shared}
	if got := RequiredPlanManagedPolicies(cfg); !slices.Equal(got, planWant) {
		t.Errorf("RequiredPlanManagedPolicies = %v, want %v", got, planWant)
	}
	deployWant := []string{"arn:aws:iam::aws:policy/ReadOnlyAccess", shared, deployOnly}
	if got := RequiredDeployManagedPolicies(cfg); !slices.Equal(got, deployWant) {
		t.Errorf("RequiredDeployManagedPolicies = %v, want %v", got, deployWant)
	}
}
