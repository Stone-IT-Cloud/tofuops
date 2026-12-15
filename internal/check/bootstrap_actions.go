package check

import (
	"slices"

	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/vault"
)

// lockModeDynamoDB is the lock.mode that adds the DynamoDB lock-table actions.
const lockModeDynamoDB = "dynamodb"

// BootstrapAction is one IAM action tofuops needs. CreateOnly marks an action
// that setup only issues when creating a resource that does not exist yet, so
// the steady-state profile of a rerun that repairs drift can leave it out.
type BootstrapAction struct {
	Name       string
	CreateOnly bool
}

// ActionFamily is one resource family of the bootstrap permissions: the exact
// IAM actions the adapters issue for it, derived from the setup steps in
// internal/backend and the AWS adapters in internal/awsapi.
type ActionFamily struct {
	Name    string
	Actions []BootstrapAction
}

// s3BootstrapFamily covers the state bucket configuration and the setup lock.
var s3BootstrapFamily = ActionFamily{
	Name: "S3 bucket configuration",
	Actions: []BootstrapAction{
		{Name: "s3:CreateBucket", CreateOnly: true},
		{Name: "s3:ListBucket"},
		{Name: "s3:GetBucketLocation"},
		{Name: "s3:GetBucketVersioning"},
		{Name: "s3:PutBucketVersioning"},
		{Name: "s3:GetEncryptionConfiguration"},
		{Name: "s3:PutEncryptionConfiguration"},
		{Name: "s3:GetBucketPublicAccessBlock"},
		{Name: "s3:PutBucketPublicAccessBlock"},
		{Name: "s3:GetBucketOwnershipControls"},
		{Name: "s3:PutBucketOwnershipControls"},
		{Name: "s3:GetBucketPolicy"},
		{Name: "s3:PutBucketPolicy"},
		{Name: "s3:GetLifecycleConfiguration"},
		{Name: "s3:PutLifecycleConfiguration"},
		{Name: "s3:GetBucketTagging"},
		{Name: "s3:PutBucketTagging"},
		{Name: "s3:GetObject"},
		{Name: "s3:PutObject"},
		{Name: "s3:DeleteObject"},
	},
}

// kmsBootstrapFamily covers the per-environment state keys and their aliases.
var kmsBootstrapFamily = ActionFamily{
	Name: "KMS",
	Actions: []BootstrapAction{
		{Name: "kms:CreateKey", CreateOnly: true},
		{Name: "kms:TagResource", CreateOnly: true},
		{Name: "kms:DescribeKey"},
		{Name: "kms:EnableKey"},
		{Name: "kms:EnableKeyRotation"},
		{Name: "kms:GetKeyRotationStatus"},
		{Name: "kms:GetKeyPolicy"},
		{Name: "kms:PutKeyPolicy"},
		{Name: "kms:ListKeys"},
		{Name: "kms:ListAliases"},
		{Name: "kms:CreateAlias"},
		{Name: "kms:UpdateAlias"},
	},
}

// iamBootstrapFamily covers the GitHub OIDC provider, roles and their policies.
var iamBootstrapFamily = ActionFamily{
	Name: "IAM roles, policies and OIDC",
	Actions: []BootstrapAction{
		{Name: "iam:GetOpenIDConnectProvider"},
		{Name: "iam:ListOpenIDConnectProviders"},
		{Name: "iam:CreateOpenIDConnectProvider", CreateOnly: true},
		{Name: "iam:GetRole"},
		{Name: "iam:CreateRole", CreateOnly: true},
		{Name: "iam:UpdateAssumeRolePolicy"},
		{Name: "iam:PutRolePermissionsBoundary"},
		{Name: "iam:GetRolePolicy"},
		{Name: "iam:PutRolePolicy"},
		{Name: "iam:ListAttachedRolePolicies"},
		{Name: "iam:AttachRolePolicy"},
	},
}

// dynamoBootstrapFamily covers the optional DynamoDB lock table.
var dynamoBootstrapFamily = ActionFamily{
	Name: "DynamoDB lock table",
	Actions: []BootstrapAction{
		{Name: "dynamodb:DescribeTable"},
		{Name: "dynamodb:DescribeContinuousBackups"},
		{Name: "dynamodb:CreateTable", CreateOnly: true},
		{Name: "dynamodb:UpdateContinuousBackups"},
		{Name: "dynamodb:UpdateTable"},
	},
}

// stsBootstrapFamily covers the account guard that precedes every write.
var stsBootstrapFamily = ActionFamily{
	Name: "STS",
	Actions: []BootstrapAction{
		{Name: "sts:GetCallerIdentity"},
	},
}

// ssmBootstrapFamily covers reading the payload when secrets.kind is ssm.
var ssmBootstrapFamily = ActionFamily{
	Name: "SSM read",
	Actions: []BootstrapAction{
		{Name: "ssm:GetParameter"},
	},
}

// smBootstrapFamily covers reading the payload when secrets.kind is sm.
var smBootstrapFamily = ActionFamily{
	Name: "Secrets Manager read",
	Actions: []BootstrapAction{
		{Name: "secretsmanager:GetSecretValue"},
		{Name: "secretsmanager:DescribeSecret"},
	},
}

// BootstrapFamilies returns the bootstrap action families selected by cfg: the
// DynamoDB family only for lock.mode dynamodb and the SSM or Secrets Manager
// family only for the matching secrets.kind.
func BootstrapFamilies(cfg *config.Config) []ActionFamily {
	families := []ActionFamily{s3BootstrapFamily, kmsBootstrapFamily, iamBootstrapFamily}
	if cfg.Lock.Mode == lockModeDynamoDB {
		families = append(families, dynamoBootstrapFamily)
	}
	families = append(families, stsBootstrapFamily)
	switch cfg.Secrets.Kind {
	case vault.KindSSM:
		families = append(families, ssmBootstrapFamily)
	case vault.KindSM:
		families = append(families, smBootstrapFamily)
	}
	return families
}

// AllBootstrapFamilies returns every family variant regardless of the
// configuration, so the documentation gate can require the docs to list every
// action the code can send.
func AllBootstrapFamilies() []ActionFamily {
	return []ActionFamily{
		s3BootstrapFamily, kmsBootstrapFamily, iamBootstrapFamily,
		dynamoBootstrapFamily, stsBootstrapFamily, ssmBootstrapFamily, smBootstrapFamily,
	}
}

// BootstrapActions returns the sorted, unique bootstrap admin actions of cfg.
func BootstrapActions(cfg *config.Config) []string {
	return actionNames(BootstrapFamilies(cfg), false)
}

// SteadyStateActions returns the sorted, unique actions a rerun needs once the
// resources exist, leaving out the create-only actions.
func SteadyStateActions(cfg *config.Config) []string {
	return actionNames(BootstrapFamilies(cfg), true)
}

// AllBootstrapActionNames returns every bootstrap action of every family
// variant, sorted and deduplicated.
func AllBootstrapActionNames() []string {
	return actionNames(AllBootstrapFamilies(), false)
}

// actionNames flattens families into sorted, unique action names, optionally
// dropping the create-only actions of the steady-state profile.
func actionNames(families []ActionFamily, steady bool) []string {
	seen := make(map[string]bool)
	names := make([]string, 0)
	for _, family := range families {
		for _, action := range family.Actions {
			if (steady && action.CreateOnly) || seen[action.Name] {
				continue
			}
			seen[action.Name] = true
			names = append(names, action.Name)
		}
	}
	slices.Sort(names)
	return names
}
