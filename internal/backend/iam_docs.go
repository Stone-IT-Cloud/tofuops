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

// NormalizePolicy returns the canonical form of one policy document: decoded,
// every statement sorted by Sid, and re-encoded with sorted keys and indented
// JSON, so two equivalent documents compare equal.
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

// normalizeStatements accepts the array and the single-object Statement forms
// and sorts the statements by Sid.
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
	sort.SliceStable(statements, func(i, j int) bool {
		return statementSortKey(statements[i]) < statementSortKey(statements[j])
	})
	return statements, nil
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

// RequiredManagedPolicies returns the managed policies attached to both roles:
// ReadOnlyAccess plus the configured extras, deduplicated in order.
func RequiredManagedPolicies(cfg *config.Config) []string {
	return requiredManagedPolicies(cfg)
}

// requiredManagedPolicies returns the managed policies attached to both roles:
// ReadOnlyAccess plus the configured extras, deduplicated in order.
func requiredManagedPolicies(cfg *config.Config) []string {
	required := []string{readOnlyAccessPolicyARN}
	for _, arn := range cfg.Deploy.ExtraManagedPolicyARNs {
		if arn == "" || slices.Contains(required, arn) {
			continue
		}
		required = append(required, arn)
	}
	return required
}
