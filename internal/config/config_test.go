package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

const minimalYAML = `schema_version: 1
project: tofuops
account_id: "123456789012"
region: us-east-1
state:
  prefix: tofuops
envs: [dev, prod]
github:
  org: Stone-IT-Cloud
  repo: tofuops
`

const githubBlock = "github:\n  org: Stone-IT-Cloud\n  repo: tofuops\n"

func withState(extra string) string {
	return strings.Replace(minimalYAML, "state:\n  prefix: tofuops\n", "state:\n  prefix: tofuops\n"+extra, 1)
}

func withGitHub(extra string) string {
	return strings.Replace(minimalYAML, githubBlock, githubBlock+extra, 1)
}

func load(t *testing.T, body string) (*config.Config, error) {
	t.Helper()
	return config.LoadBytes([]byte(body), "tofuops.yaml")
}

func mustLoad(t *testing.T, body string) *config.Config {
	t.Helper()
	cfg, err := load(t, body)
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	return cfg
}

func TestMinimalConfigAppliesDefaults(t *testing.T) {
	cfg := mustLoad(t, minimalYAML)

	cases := map[string][2]string{
		"Bucket":                    {cfg.Bucket(), "tofuops-tfstate-123456789012"},
		"State.Key":                 {cfg.State.Key, "terraform.tfstate"},
		"State.SSE":                 {cfg.State.SSE, "AES256"},
		"Lock.Mode":                 {cfg.Lock.Mode, "s3"},
		"Secrets.Kind":              {cfg.Secrets.Kind, "none"},
		"Repo.TFDir":                {cfg.Repo.TFDir, "tf"},
		"Repo.TFVarsDir":            {cfg.Repo.TFVarsDir, "envs"},
		"Repo.MinTofuVersion":       {cfg.Repo.MinTofuVersion, "1.13.0"},
		"Repo.PreCommit.TFLintConf": {cfg.Repo.PreCommit.TFLintConfig, ".tflint.hcl"},
		"Backups.KeepLast":          {strconv.Itoa(cfg.Backups.KeepLast), "20"},
		"Backups.MaxAgeDays":        {strconv.Itoa(cfg.Backups.MaxAgeDays), "30"},
	}
	for field, pair := range cases {
		if pair[0] != pair[1] {
			t.Errorf("%s = %q, want %q", field, pair[0], pair[1])
		}
	}
	if got := cfg.Envs(); len(got) != 2 || got[0] != "dev" || got[1] != "prod" {
		t.Errorf("Envs() = %v, want [dev prod]", got)
	}
}

func TestDerivedNames(t *testing.T) {
	cfg := mustLoad(t, minimalYAML)

	cases := map[string][2]string{
		"StateKey":            {cfg.StateKey("dev"), "tofuops/dev/terraform.tfstate"},
		"LockObjectKey":       {cfg.LockObjectKey("dev"), "tofuops/dev/terraform.tfstate.tflock"},
		"StatePrefix":         {cfg.StatePrefix("dev"), "tofuops/dev/"},
		"StateObjectURL":      {cfg.StateObjectURL("dev"), "s3://tofuops-tfstate-123456789012/tofuops/dev/terraform.tfstate"},
		"PlanRoleName":        {cfg.PlanRoleName(), "tofuops-tofu-plan"},
		"DeployRoleName":      {cfg.DeployRoleName("prod"), "tofuops-tofu-deploy-prod"},
		"PlanPolicyName":      {cfg.PlanPolicyName(), "tofuops-tofu-plan-state"},
		"DeployPolicyName":    {cfg.DeployPolicyName(), "tofuops-tofu-deploy-state"},
		"KMSAlias":            {cfg.KMSAlias("dev"), "tofuops-tfstate-dev"},
		"KMSAliasARN":         {cfg.KMSAliasARN("dev"), "alias/tofuops-tfstate-dev"},
		"KMSAliasResourceARN": {cfg.KMSAliasResourceARN("dev"), "arn:aws:kms:us-east-1:123456789012:alias/tofuops-tfstate-dev"},
		"SecretEntryNone":     {cfg.SecretEntry("dev"), ""},
	}
	for name, pair := range cases {
		if pair[0] != pair[1] {
			t.Errorf("%s = %q, want %q", name, pair[0], pair[1])
		}
	}
}

func TestBackupRetentionDefaultsOnlyAbsentFields(t *testing.T) {
	cases := []struct {
		name     string
		extra    string
		keepLast int
		maxAge   int
	}{
		{"section absent", "", 20, 30},
		{"keep_last only", "backups:\n  keep_last: 5\n", 5, 30},
		{"max_age only", "backups:\n  max_age_days: 7\n", 20, 7},
		{"zero keep_last disables the count bound", "backups:\n  keep_last: 0\n  max_age_days: 7\n", 0, 7},
		{"zero max_age disables the age bound", "backups:\n  keep_last: 5\n  max_age_days: 0\n", 5, 0},
	}
	for _, tc := range cases {
		cfg, err := load(t, minimalYAML+tc.extra)
		if err != nil {
			t.Fatalf("%s: LoadBytes: %v", tc.name, err)
		}
		if cfg.Backups.KeepLast != tc.keepLast || cfg.Backups.MaxAgeDays != tc.maxAge {
			t.Errorf("%s: backups = %d/%d, want %d/%d", tc.name, cfg.Backups.KeepLast, cfg.Backups.MaxAgeDays, tc.keepLast, tc.maxAge)
		}
	}
}

func TestValidationRejectsBrokenBackups(t *testing.T) {
	assertBrokenConfig(t, []brokenCase{
		{"negative keep_last", minimalYAML + "backups: {keep_last: -1}\n", "backups.keep_last"},
		{"negative max_age_days", minimalYAML + "backups: {max_age_days: -2}\n", "backups.max_age_days"},
		{"both bounds zero", minimalYAML + "backups: {keep_last: 0, max_age_days: 0}\n", "backups"},
	})
}

func TestSecretEntryPerKind(t *testing.T) {
	cases := []struct {
		name  string
		extra string
		want  string
	}{
		{"ssm", "secrets:\n  kind: ssm\n  prefix: tofuops\n", "/tofuops/dev"},
		{"sm", "secrets:\n  kind: sm\n  prefix: tofuops/state\n", "tofuops/state/dev"},
		{"github", "secrets:\n  kind: github\n", "dev"},
	}
	for _, tc := range cases {
		cfg := mustLoad(t, minimalYAML+tc.extra)
		if got := cfg.SecretEntry("dev"); got != tc.want {
			t.Errorf("%s: SecretEntry(dev) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

type brokenCase struct {
	name  string
	body  string
	names string
}

func assertBrokenConfig(t *testing.T, cases []brokenCase) {
	t.Helper()
	for _, tc := range cases {
		_, err := load(t, tc.body)
		if err == nil {
			t.Errorf("%s: LoadBytes succeeded, want an error naming %s", tc.name, tc.names)
			continue
		}
		if !strings.Contains(err.Error(), tc.names) {
			t.Errorf("%s: error %q does not name %q", tc.name, err, tc.names)
		}
		var coded *exitcode.Error
		if !errors.As(err, &coded) || coded.Code != exitcode.Usage {
			t.Errorf("%s: error is not a usage error (exit 2): %v", tc.name, err)
		}
	}
}

func TestValidationRejectsBrokenTopLevel(t *testing.T) {
	assertBrokenConfig(t, []brokenCase{
		{"missing schema_version", strings.Replace(minimalYAML, "schema_version: 1\n", "", 1), "schema_version"},
		{"unsupported schema_version", strings.Replace(minimalYAML, "schema_version: 1", "schema_version: 2", 1), "schema_version 2 is not supported by this build"},
		{"bad project", strings.Replace(minimalYAML, "project: tofuops", "project: Tofu_Ops", 1), "project"},
		{"missing project", strings.Replace(minimalYAML, "project: tofuops\n", "", 1), "project"},
		{"bad account", strings.Replace(minimalYAML, `"123456789012"`, `"12345"`, 1), "account_id"},
		{"bad region", strings.Replace(minimalYAML, "region: us-east-1", "region: useast1", 1), "region"},
		{"no envs", strings.Replace(minimalYAML, "envs: [dev, prod]", "envs: []", 1), "envs"},
		{"duplicate env", strings.Replace(minimalYAML, "envs: [dev, prod]", "envs: [dev, dev]", 1), "envs"},
		{"bad env name", strings.Replace(minimalYAML, "envs: [dev, prod]", "envs: [DEV]", 1), "envs"},
	})
}

func TestValidationRejectsBrokenState(t *testing.T) {
	assertBrokenConfig(t, []brokenCase{
		{"prefix with leading slash", strings.Replace(minimalYAML, "prefix: tofuops", "prefix: /tofuops", 1), "state.prefix"},
		{"prefix with trailing slash", strings.Replace(minimalYAML, "prefix: tofuops", "prefix: tofuops/", 1), "state.prefix"},
		{"bad prefix chars", strings.Replace(minimalYAML, "prefix: tofuops", "prefix: Tofu Ops", 1), "state.prefix"},
		{"missing prefix", strings.Replace(minimalYAML, "  prefix: tofuops\n", "", 1), "state.prefix"},
		{"bad bucket", withState("  bucket: Bad_Bucket\n"), "state.bucket"},
		{"short bucket", withState("  bucket: ab\n"), "state.bucket"},
		{"key escapes the prefix", withState("  key: ../secret.tfstate\n"), "state.key"},
		{"absolute key", withState("  key: /abs.tfstate\n"), "state.key"},
		{"bad sse", withState("  sse: none\n"), "state.sse"},
	})
}

func TestValidationRejectsBrokenLockSecretsAndGitHub(t *testing.T) {
	assertBrokenConfig(t, []brokenCase{
		{"bad lock mode", minimalYAML + "lock: {mode: file}\n", "lock.mode"},
		{"dynamodb without table", minimalYAML + "lock: {mode: dynamodb}\n", "lock.dynamodb_table"},
		{"short dynamodb table", minimalYAML + "lock: {mode: dynamodb, dynamodb_table: ab}\n", "lock.dynamodb_table"},
		{"bad secrets kind", minimalYAML + "secrets: {kind: vault}\n", "secrets.kind"},
		{"ssm without prefix", minimalYAML + "secrets: {kind: ssm}\n", "secrets.prefix"},
		{"sm without prefix", minimalYAML + "secrets: {kind: sm}\n", "secrets.prefix"},
		{"prefix with leading slash", minimalYAML + "secrets: {kind: ssm, prefix: /tofuops}\n", "secrets.prefix"},
		{"missing github org", strings.Replace(minimalYAML, githubBlock, "github:\n  repo: tofuops\n", 1), "github.org"},
		{"missing github repo", strings.Replace(minimalYAML, githubBlock, "github:\n  org: Stone-IT-Cloud\n", 1), "github.repo"},
		{"bad oidc arn", withGitHub("  oidc_provider_arn: arn:aws:iam::123:oidc-provider/x\n"), "github.oidc_provider_arn"},
	})
}

func TestValidationRejectsBrokenDeployAndRepo(t *testing.T) {
	assertBrokenConfig(t, []brokenCase{
		{"bad boundary arn", minimalYAML + "deploy: {permissions_boundary_arn: not-an-arn}\n", "deploy.permissions_boundary_arn"},
		{"bad extra policy arn", minimalYAML + "deploy: {extra_managed_policy_arns: [not-an-arn]}\n", "deploy.extra_managed_policy_arns"},
		{"bad extra deploy policy arn", minimalYAML + "deploy: {extra_deploy_managed_policy_arns: [not-an-arn]}\n", "deploy.extra_deploy_managed_policy_arns"},
		{"bad aws account literal", minimalYAML + "deploy: {extra_managed_policy_arns: [arn:aws:iam::awsx:policy/AdministratorAccess]}\n", "deploy.extra_managed_policy_arns"},
		{"bad short account", minimalYAML + "deploy: {permissions_boundary_arn: arn:aws:iam::12345:policy/boundary}\n", "deploy.permissions_boundary_arn"},
		{"empty aws managed resource", minimalYAML + "deploy: {extra_deploy_managed_policy_arns: [arn:aws:iam::aws:]}\n", "deploy.extra_deploy_managed_policy_arns"},
		{"placeholder arn", minimalYAML + "deploy: {extra_managed_policy_arns: [\"<set the policy ARN>\"]}\n", "deploy.extra_managed_policy_arns"},
		{"bad tofu version", minimalYAML + "repo: {min_tofu_version: \"1.13\"}\n", "repo.min_tofu_version"},
	})
}

func TestDeployLoadsAWSManagedPolicyARNs(t *testing.T) {
	body := minimalYAML + "deploy:\n" +
		"  permissions_boundary_arn: arn:aws:iam::aws:policy/AdministratorAccess\n" +
		"  extra_managed_policy_arns:\n" +
		"    - arn:aws:iam::aws:policy/ReadOnlyAccess\n" +
		"    - arn:aws:iam::aws:policy/service-role/AWSBackupDefaultServiceRole\n" +
		"    - arn:aws-cn:iam::aws:policy/ReadOnlyAccess\n" +
		"    - arn:aws-us-gov:iam::aws:policy/ReadOnlyAccess\n" +
		"    - arn:aws:iam::123456789012:policy/customer\n" +
		"  extra_deploy_managed_policy_arns:\n" +
		"    - arn:aws:iam::aws:policy/AdministratorAccess\n" +
		"    - arn:aws:iam::aws:policy/service-role/AWSBackupDefaultServiceRole\n" +
		"    - arn:aws-cn:iam::aws:policy/AdministratorAccess\n" +
		"    - arn:aws-us-gov:iam::aws:policy/AdministratorAccess\n" +
		"    - arn:aws:iam::123456789012:policy/customer-deploy\n"

	cfg := mustLoad(t, body)
	if cfg.Deploy.PermissionsBoundaryARN != "arn:aws:iam::aws:policy/AdministratorAccess" {
		t.Errorf("PermissionsBoundaryARN = %q", cfg.Deploy.PermissionsBoundaryARN)
	}
	if len(cfg.Deploy.ExtraManagedPolicyARNs) != 5 {
		t.Errorf("ExtraManagedPolicyARNs = %v, want 5", cfg.Deploy.ExtraManagedPolicyARNs)
	}
	if len(cfg.Deploy.ExtraDeployManagedPolicyARNs) != 5 {
		t.Errorf("ExtraDeployManagedPolicyARNs = %v, want 5", cfg.Deploy.ExtraDeployManagedPolicyARNs)
	}
}

func TestDeployExtraDeployPoliciesDefaultEmpty(t *testing.T) {
	cfg := mustLoad(t, minimalYAML)
	if len(cfg.Deploy.ExtraDeployManagedPolicyARNs) != 0 {
		t.Errorf("ExtraDeployManagedPolicyARNs = %v, want empty", cfg.Deploy.ExtraDeployManagedPolicyARNs)
	}
}

func TestValidOptionalSectionsLoad(t *testing.T) {
	body := minimalYAML +
		"lock: {mode: dynamodb, dynamodb_table: tofuops-locks}\n" +
		"secrets: {kind: ssm, prefix: tofuops}\n" +
		"deploy:\n  permissions_boundary_arn: arn:aws:iam::123456789012:policy/boundary\n  extra_managed_policy_arns: [arn:aws:iam::123456789012:policy/extra]\n  extra_deploy_managed_policy_arns: [arn:aws:iam::123456789012:policy/deploy-extra]\n" +
		"repo: {tf_dir: infra, tfvars_dir: vars, pre_commit: {tflint_config: .tflint.hcl}, min_tofu_version: \"1.13.2\"}\n"

	cfg := mustLoad(t, body)

	if cfg.Lock.DynamoDBTable != "tofuops-locks" {
		t.Errorf("Lock.DynamoDBTable = %q", cfg.Lock.DynamoDBTable)
	}
	if cfg.Repo.TFDir != "infra" || cfg.Repo.TFVarsDir != "vars" {
		t.Errorf("repo dirs = %q/%q, want infra/vars", cfg.Repo.TFDir, cfg.Repo.TFVarsDir)
	}
	if cfg.Deploy.PermissionsBoundaryARN == "" || len(cfg.Deploy.ExtraManagedPolicyARNs) != 1 ||
		len(cfg.Deploy.ExtraDeployManagedPolicyARNs) != 1 {
		t.Errorf("deploy section not loaded: %+v", cfg.Deploy)
	}
}

func TestUnknownFieldsAreRejectedNamingFieldAndFile(t *testing.T) {
	cases := []struct {
		name string
		body string
		key  string
	}{
		{"top level", minimalYAML + "surprise: true\n", "surprise"},
		{"nested", withState("  region: us-east-1\n"), "region"},
		{"backups", minimalYAML + "backups: {keep_last: 5, surprise: 1}\n", "surprise"},
		{"deploy", minimalYAML + "deploy: {surprise: true}\n", "surprise"},
	}
	for _, tc := range cases {
		_, err := config.LoadBytes([]byte(tc.body), "configs/tofuops.yaml")
		if err == nil {
			t.Fatalf("%s: LoadBytes succeeded, want an error", tc.name)
		}
		for _, want := range []string{tc.key, "configs/tofuops.yaml"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: error %q does not contain %q", tc.name, err, want)
			}
		}
	}
}

func TestLoadReportsMissingFileByPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent.yaml")

	_, err := config.Load(path)

	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("Load error = %v, want it to name %s", err, path)
	}
}

func TestLoadReadsAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tofuops.yaml")
	if err := os.WriteFile(path, []byte(minimalYAML), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := config.Load(path)

	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Project != "tofuops" {
		t.Errorf("Project = %q, want tofuops", cfg.Project)
	}
}

// TestDocumentedExampleLoads keeps docs/user/configuration.md honest: the
// fenced YAML example in the manual must load through LoadBytes.
func TestDocumentedExampleLoads(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "user", "configuration.md"))
	if err != nil {
		t.Fatalf("read configuration.md: %v", err)
	}

	cfg, err := config.LoadBytes([]byte(firstFencedYAML(t, string(doc))), "docs/user/configuration.md")

	if err != nil {
		t.Fatalf("documented example does not load: %v", err)
	}
	if len(cfg.Envs()) == 0 {
		t.Error("documented example has no envs")
	}
}

func firstFencedYAML(t *testing.T, doc string) string {
	t.Helper()
	_, rest, found := strings.Cut(doc, "```yaml\n")
	if !found {
		t.Fatal("configuration.md has no yaml code fence")
	}
	body, _, found := strings.Cut(rest, "```")
	if !found {
		t.Fatal("configuration.md has an unterminated yaml code fence")
	}
	return body
}
