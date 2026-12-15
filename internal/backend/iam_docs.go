package backend

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/Stone-IT-Cloud/tofuops/internal/config"
)

// GitHub Actions OIDC constants shared by the trust policies and the OIDC step.
const (
	oidcProviderURL  = "https://token.actions.githubusercontent.com"
	oidcProviderHost = "token.actions.githubusercontent.com"
	oidcAudienceKey  = "token.actions.githubusercontent.com:aud"
	oidcSubjectKey   = "token.actions.githubusercontent.com:sub"
	oidcAudience     = "sts.amazonaws.com"
)

// Secret store kind names, matching the values tofuops.yaml accepts.
const (
	secretKindSSM = "ssm"
	secretKindSM  = "sm"
)

// GitHub OIDC values exported for read-only consumers such as check.
const (
	// OIDCProviderURL is the GitHub Actions token issuer URL.
	OIDCProviderURL = oidcProviderURL
	// OIDCAudience is the audience the GitHub token must carry.
	OIDCAudience = oidcAudience
)

// Policy document literals shared by several statements.
const (
	effectAllow          = "Allow"
	principalKeyAWS      = "AWS"
	actionKMSDecrypt     = "kms:Decrypt"
	actionKMSDescribeKey = "kms:DescribeKey"
	actionKMSEncrypt     = "kms:Encrypt"
	actionKMSGenerateKey = "kms:GenerateDataKey"
)

// readOnlyAccessPolicyARN is the AWS managed policy both roles carry.
const readOnlyAccessPolicyARN = "arn:aws:iam::aws:policy/ReadOnlyAccess"

// iamDocument is one IAM policy document. Action and Principal stay any so a
// single statement can use either the string or the array form.
type iamDocument struct {
	Version   string         `json:"Version"`
	Statement []iamStatement `json:"Statement"`
}

// iamStatement is one statement of an IAM policy document.
type iamStatement struct {
	Sid       string                       `json:"Sid,omitempty"`
	Effect    string                       `json:"Effect"`
	Principal any                          `json:"Principal,omitempty"`
	Action    any                          `json:"Action"`
	Resource  any                          `json:"Resource,omitempty"`
	Condition map[string]map[string]string `json:"Condition,omitempty"`
}

// marshalIAM encodes one policy document compactly.
func marshalIAM(document iamDocument) string {
	encoded, err := json.Marshal(document)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// oidcProviderARN resolves the provider ARN the trust policies name: the one
// configured in tofuops.yaml, or the standard ARN IAM assigns to the GitHub
// provider in this account.
func oidcProviderARN(cfg *config.Config) string {
	if cfg.GitHub.OIDCProviderARN != "" {
		return cfg.GitHub.OIDCProviderARN
	}
	return fmt.Sprintf("arn:aws:iam::%s:oidc-provider/%s", cfg.AccountID, oidcProviderHost)
}

// PlanTrust returns the trust policy of the plan role: GitHub Actions tokens
// of the repository may assume it from any branch or environment.
func PlanTrust(cfg *config.Config) string {
	return marshalIAM(iamDocument{Version: policyVersion, Statement: []iamStatement{{
		Sid:       "TofuopsGitHubPlan",
		Effect:    effectAllow,
		Principal: map[string]string{"Federated": oidcProviderARN(cfg)},
		Action:    "sts:AssumeRoleWithWebIdentity",
		Condition: map[string]map[string]string{
			"StringEquals": {oidcAudienceKey: oidcAudience},
			"StringLike":   {oidcSubjectKey: fmt.Sprintf("repo:%s/%s:*", cfg.GitHub.Org, cfg.GitHub.Repo)},
		},
	}}})
}

// DeployTrust returns the trust policy of the deploy role of env: only the
// GitHub environment env of the repository may assume it.
func DeployTrust(cfg *config.Config, env string) string {
	return marshalIAM(iamDocument{Version: policyVersion, Statement: []iamStatement{{
		Sid:       "TofuopsGitHubDeploy",
		Effect:    effectAllow,
		Principal: map[string]string{"Federated": oidcProviderARN(cfg)},
		Action:    "sts:AssumeRoleWithWebIdentity",
		Condition: map[string]map[string]string{
			"StringEquals": {
				oidcAudienceKey: oidcAudience,
				oidcSubjectKey:  fmt.Sprintf("repo:%s/%s:environment:%s", cfg.GitHub.Org, cfg.GitHub.Repo, env),
			},
		},
	}}})
}

// keyResources returns the distinct KMS key ARNs of the configured
// environments that are known at this point. IAM policies only authorise KMS
// actions on key ARNs: an alias ARN there authorises nothing, so an
// environment whose key ARN is still unknown is left out instead of being
// listed under its alias.
func keyResources(keyARNs []string) []string {
	resources := make([]string, 0, len(keyARNs))
	for _, arn := range keyARNs {
		if arn != "" && !slices.Contains(resources, arn) {
			resources = append(resources, arn)
		}
	}
	sort.Strings(resources)
	return resources
}

// PlanRolePolicy returns the inline policy of the plan role: read the state of
// every environment and the secrets the plan needs, and nothing that writes.
func PlanRolePolicy(cfg *config.Config, keyARNs []string) string {
	bucket := bucketARN(cfg.Bucket())
	statements := []iamStatement{
		{
			Sid:      "TofuopsPlanStateRead",
			Effect:   effectAllow,
			Action:   []string{"s3:GetObject", "s3:ListBucket"},
			Resource: []string{bucket, bucket + "/" + cfg.State.Prefix + "/*"},
		},
	}
	if keys := keyResources(keyARNs); len(keys) > 0 {
		statements = append(statements, iamStatement{
			Sid:      "TofuopsPlanKMSDecrypt",
			Effect:   effectAllow,
			Action:   []string{actionKMSDecrypt, actionKMSDescribeKey},
			Resource: keys,
		})
	}
	statements = appendSecretReadStatements(statements, cfg, cfg.Envs(), "TofuopsPlanSecretsRead")
	return marshalIAM(iamDocument{Version: policyVersion, Statement: statements})
}

// DeployRolePolicy returns the inline policy of the deploy role of env: write
// the state of env, use its KMS key and read its secrets.
func DeployRolePolicy(cfg *config.Config, env string, keyARN ...string) string {
	bucket := bucketARN(cfg.Bucket())
	key := cfg.KMSAliasResourceARN(env)
	if len(keyARN) > 0 && keyARN[0] != "" {
		key = keyARN[0]
	}
	statements := []iamStatement{
		{
			Sid:      "TofuopsDeployStateWrite",
			Effect:   effectAllow,
			Action:   []string{"s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:ListBucket"},
			Resource: []string{bucket, bucket + "/" + cfg.StatePrefix(env) + "*"},
		},
		{
			Sid:      "TofuopsDeployKeyUse",
			Effect:   effectAllow,
			Action:   []string{actionKMSDecrypt, actionKMSEncrypt, actionKMSGenerateKey, actionKMSDescribeKey},
			Resource: []string{key},
		},
	}
	statements = appendSecretReadStatements(statements, cfg, []string{env}, "TofuopsDeploySecretsRead")
	return marshalIAM(iamDocument{Version: policyVersion, Statement: statements})
}

// appendSecretReadStatements adds the secret-read statement of the configured
// store kind: SSM GetParameter, Secrets Manager read and describe, or nothing
// for the github and none kinds.
func appendSecretReadStatements(statements []iamStatement, cfg *config.Config, envs []string, sid string) []iamStatement {
	switch cfg.Secrets.Kind {
	case secretKindSSM:
		resources := make([]string, 0, len(envs))
		for _, env := range envs {
			resources = append(resources, fmt.Sprintf("arn:aws:ssm:%s:%s:parameter%s", cfg.Region, cfg.AccountID, cfg.SecretEntry(env)))
		}
		return append(statements, iamStatement{
			Sid: sid, Effect: effectAllow, Action: "ssm:GetParameter", Resource: resources,
		})
	case secretKindSM:
		resources := make([]string, 0, len(envs))
		for _, env := range envs {
			resources = append(resources, fmt.Sprintf("arn:aws:secretsmanager:%s:%s:secret:%s*", cfg.Region, cfg.AccountID, cfg.SecretEntry(env)))
		}
		return append(statements, iamStatement{
			Sid: sid, Effect: effectAllow, Action: []string{"secretsmanager:GetSecretValue", "secretsmanager:DescribeSecret"}, Resource: resources,
		})
	default:
		return statements
	}
}

// KMSKeyPolicy returns the key policy of the state key of env: the account root
// keeps IAM delegation working, the plan role may only decrypt, and the deploy
// role of env may encrypt, decrypt and generate data keys.
func KMSKeyPolicy(cfg *config.Config, _ string, planRoleARN, deployRoleARN string) string {
	root := fmt.Sprintf("arn:aws:iam::%s:root", cfg.AccountID)
	return marshalIAM(iamDocument{Version: policyVersion, Statement: []iamStatement{
		{
			Sid:       "TofuopsAccountDelegation",
			Effect:    effectAllow,
			Principal: map[string]string{principalKeyAWS: root},
			Action:    "kms:*",
			Resource:  "*",
		},
		{
			Sid:       "TofuopsRoleMetadata",
			Effect:    effectAllow,
			Principal: map[string][]string{principalKeyAWS: {planRoleARN, deployRoleARN}},
			Action:    []string{actionKMSDescribeKey, "kms:GetKeyPolicy"},
			Resource:  "*",
		},
		{
			Sid:       "TofuopsDeployKeyUse",
			Effect:    effectAllow,
			Principal: map[string]string{principalKeyAWS: deployRoleARN},
			Action:    []string{actionKMSDecrypt, actionKMSGenerateKey, actionKMSEncrypt, actionKMSDescribeKey},
			Resource:  "*",
		},
		{
			Sid:       "TofuopsPlanKeyUse",
			Effect:    effectAllow,
			Principal: map[string]string{principalKeyAWS: planRoleARN},
			Action:    []string{actionKMSDecrypt, actionKMSDescribeKey},
			Resource:  "*",
		},
	}})
}

// NormalizePolicy returns the canonical form of one policy document, so two
// semantically equivalent policies rendered differently by AWS compare equal.
// Every statement element is canonicalized before sorting: Action, NotAction,
// Resource, NotResource and the members of a Principal or NotPrincipal map are
// rendered as sorted string arrays (a scalar string equals its single-element
// array), condition values are sorted the same way, Statement as an object and
// as a one-element array render identically, and statements are sorted by Sid
// and then their canonical JSON. The result is re-encoded with sorted keys and
// indented JSON.
func NormalizePolicy(doc string) (string, error) {
	var decoded map[string]any
	if err := json.Unmarshal([]byte(doc), &decoded); err != nil {
		return "", fmt.Errorf("parse policy document: %w", err)
	}
	if raw, ok := decoded["Statement"]; ok {
		statements, err := normalizeStatements(raw)
		if err != nil {
			return "", err
		}
		decoded["Statement"] = statements
	}
	encoded, err := json.MarshalIndent(decoded, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode policy document: %w", err)
	}
	return string(encoded), nil
}

// normalizeStatements accepts the array and the single-object Statement forms,
// canonicalizes every statement and sorts them by Sid then canonical JSON.
func normalizeStatements(raw any) ([]any, error) {
	var statements []any
	switch value := raw.(type) {
	case []any:
		statements = value
	case map[string]any:
		statements = []any{value}
	default:
		return nil, fmt.Errorf("policy Statement must be an object or an array")
	}
	for _, statement := range statements {
		normalizeStatement(statement)
	}
	sort.SliceStable(statements, func(i, j int) bool {
		return statementSortKey(statements[i]) < statementSortKey(statements[j])
	})
	return statements, nil
}

// normalizeStatement canonicalizes the string-or-array elements, the principal
// members and the condition values of one statement in place.
func normalizeStatement(raw any) {
	statement, ok := raw.(map[string]any)
	if !ok {
		return
	}
	for _, field := range []string{"Action", "NotAction", "Resource", "NotResource"} {
		if value, exists := statement[field]; exists {
			statement[field] = canonicalStringList(value)
		}
	}
	for _, field := range []string{"Principal", "NotPrincipal"} {
		if value, exists := statement[field]; exists {
			statement[field] = canonicalPrincipal(value)
		}
	}
	if condition, exists := statement["Condition"]; exists {
		statement["Condition"] = canonicalCondition(condition)
	}
}

// canonicalStringList renders a scalar string or an array of strings as one
// sorted string array, so a scalar equals its single-element array.
func canonicalStringList(value any) any {
	switch typed := value.(type) {
	case string:
		return []string{typed}
	case []any:
		items, ok := stringItems(typed)
		if !ok {
			return value
		}
		slices.Sort(items)
		return items
	case []string:
		items := slices.Clone(typed)
		slices.Sort(items)
		return items
	default:
		return value
	}
}

// stringItems converts an array value to strings when every element is one.
func stringItems(values []any) ([]string, bool) {
	items := make([]string, len(values))
	for index, value := range values {
		text, ok := value.(string)
		if !ok {
			return nil, false
		}
		items[index] = text
	}
	return items, true
}

// canonicalPrincipal canonicalizes a top-level principal value or every member
// of a Principal/NotPrincipal object (AWS, Service, Federated and any other).
func canonicalPrincipal(value any) any {
	members, ok := value.(map[string]any)
	if !ok {
		return canonicalStringList(value)
	}
	normalized := make(map[string]any, len(members))
	for member, memberValue := range members {
		normalized[member] = canonicalStringList(memberValue)
	}
	return normalized
}

// canonicalCondition canonicalizes the values of every condition operator.
func canonicalCondition(value any) any {
	operators, ok := value.(map[string]any)
	if !ok {
		return value
	}
	normalized := make(map[string]any, len(operators))
	for operator, entries := range operators {
		normalized[operator] = canonicalConditionEntries(entries)
	}
	return normalized
}

// canonicalConditionEntries canonicalizes the string-or-array value of every
// condition key of one operator.
func canonicalConditionEntries(value any) any {
	entries, ok := value.(map[string]any)
	if !ok {
		return value
	}
	normalized := make(map[string]any, len(entries))
	for key, entry := range entries {
		normalized[key] = canonicalStringList(entry)
	}
	return normalized
}

// statementSortKey orders statements by Sid and then by their canonical JSON.
func statementSortKey(raw any) string {
	statement, ok := raw.(map[string]any)
	if !ok {
		return ""
	}
	sid, _ := statement["Sid"].(string)
	encoded, _ := json.Marshal(statement)
	return sid + "\x00" + string(encoded)
}

// RequiredPlanManagedPolicies returns the managed policies attached to the plan
// role: ReadOnlyAccess plus deploy.extra_managed_policy_arns, deduplicated in
// order.
func RequiredPlanManagedPolicies(cfg *config.Config) []string {
	return dedupePolicies(append([]string{readOnlyAccessPolicyARN}, cfg.Deploy.ExtraManagedPolicyARNs...))
}

// RequiredDeployManagedPolicies returns the managed policies attached to every
// deploy role: ReadOnlyAccess plus deploy.extra_managed_policy_arns and
// deploy.extra_deploy_managed_policy_arns, deduplicated in order.
func RequiredDeployManagedPolicies(cfg *config.Config) []string {
	return dedupePolicies(append(RequiredPlanManagedPolicies(cfg), cfg.Deploy.ExtraDeployManagedPolicyARNs...))
}

// dedupePolicies removes empty and duplicate ARNs, preserving order.
func dedupePolicies(arns []string) []string {
	required := make([]string, 0, len(arns))
	for _, arn := range arns {
		if arn == "" || slices.Contains(required, arn) {
			continue
		}
		required = append(required, arn)
	}
	return required
}
