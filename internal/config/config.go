// Package config loads, validates and owns the tofuops.yaml configuration.
// Every derived name a later package needs — bucket, state key, role names,
// KMS alias, secret entries — comes from here and is never recomputed.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// Supported schema version and the enumerated values of the schema.
const (
	schemaVersion = 1
	sseAES256     = "AES256"
	sseKMS        = "aws:kms"
	lockS3        = "s3"
	lockDynamoDB  = "dynamodb"
	lockNone      = "none"
	secretSSM     = "ssm"
	secretSM      = "sm"
	secretGitHub  = "github"
	secretNone    = "none"
)

// Defaults applied when a field is absent.
const (
	defaultStateKey         = "terraform.tfstate"
	defaultTFDir            = "tf"
	defaultTFVarsDir        = "envs"
	defaultTFLintConfig     = ".tflint.hcl"
	defaultMinTofuVersion   = "1.13.0"
	defaultBackupKeepLast   = 20
	defaultBackupMaxAgeDays = 30
)

// Validation messages shared by several fields.
const (
	msgMustMatch = "must match %s"
	msgRequired  = "is required"
	msgNotEmpty  = "must not be empty"
)

// Patterns that validate individual fields.
var (
	projectPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,30}$`)
	accountPattern      = regexp.MustCompile(`^[0-9]{12}$`)
	regionPattern       = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]$`)
	bucketPattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	statePrefixPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9/_-]*$`)
	envPattern          = regexp.MustCompile(`^[a-z0-9-]+$`)
	tablePattern        = regexp.MustCompile(`^[A-Za-z0-9_.-]{3,255}$`)
	oidcProviderPattern = regexp.MustCompile(`^arn:aws:iam::[0-9]{12}:oidc-provider/`)
	arnPattern          = regexp.MustCompile(`^arn:aws[a-z-]*:[a-z0-9-]+:[a-z0-9-]*:([0-9]{12}|aws):.+$`)
	semverPattern       = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
)

// Config is the root of tofuops.yaml.
type Config struct {
	SchemaVersion int      `yaml:"schema_version"`
	Project       string   `yaml:"project"`
	AccountID     string   `yaml:"account_id"`
	Region        string   `yaml:"region"`
	State         State    `yaml:"state"`
	Environments  []string `yaml:"envs"`
	Lock          Lock     `yaml:"lock"`
	Secrets       Secrets  `yaml:"secrets"`
	Backups       Backups  `yaml:"backups"`
	GitHub        GitHub   `yaml:"github"`
	Deploy        Deploy   `yaml:"deploy"`
	Repo          Repo     `yaml:"repo"`
}

// State describes where and how the OpenTofu state lives in S3.
type State struct {
	Bucket string `yaml:"bucket"`
	Prefix string `yaml:"prefix"`
	Key    string `yaml:"key"`
	SSE    string `yaml:"sse"`
}

// Lock describes the state locking mode.
type Lock struct {
	Mode          string `yaml:"mode"`
	DynamoDBTable string `yaml:"dynamodb_table"`
}

// Secrets describes where per-environment secret payloads are stored.
type Secrets struct {
	Kind   string `yaml:"kind"`
	Prefix string `yaml:"prefix"`
}

// Backups describes the local state backup retention bounds. A zero value of
// one field disables that bound; validation rejects a negative bound and the
// pair zero/zero.
type Backups struct {
	KeepLast      int `yaml:"keep_last"`
	MaxAgeDays    int `yaml:"max_age_days"`
	keepLastSet   bool
	maxAgeDaysSet bool
}

// UnmarshalYAML records which backup bounds were present so an explicit 0
// disables one bound while an absent field still receives its default.
func (b *Backups) UnmarshalYAML(value *yaml.Node) error {
	if value.Tag == "!!null" {
		return nil
	}
	if value.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: backups must be a mapping", value.Line)
	}
	if err := checkBackupKeys(value); err != nil {
		return err
	}
	var raw struct {
		KeepLast   *int `yaml:"keep_last"`
		MaxAgeDays *int `yaml:"max_age_days"`
	}
	if err := value.Decode(&raw); err != nil {
		return err
	}
	if raw.KeepLast != nil {
		b.KeepLast = *raw.KeepLast
		b.keepLastSet = true
	}
	if raw.MaxAgeDays != nil {
		b.MaxAgeDays = *raw.MaxAgeDays
		b.maxAgeDaysSet = true
	}
	return nil
}

// checkBackupKeys rejects unknown keys of the backups section, keeping the
// known-fields guarantee of the rest of the configuration.
func checkBackupKeys(node *yaml.Node) error {
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i]
		if key.Value != "keep_last" && key.Value != "max_age_days" {
			return fmt.Errorf("line %d: field %s not found in type config.Backups", key.Line, key.Value)
		}
	}
	return nil
}

// GitHub describes the repository whose OIDC identity deploys the stacks.
type GitHub struct {
	Org             string `yaml:"org"`
	Repo            string `yaml:"repo"`
	OIDCProviderARN string `yaml:"oidc_provider_arn"`
}

// Deploy describes optional IAM constraints for the deploy roles.
type Deploy struct {
	PermissionsBoundaryARN       string   `yaml:"permissions_boundary_arn"`
	ExtraManagedPolicyARNs       []string `yaml:"extra_managed_policy_arns"`
	ExtraDeployManagedPolicyARNs []string `yaml:"extra_deploy_managed_policy_arns"`
}

// Repo describes the layout of the OpenTofu repository tofuops operates on.
type Repo struct {
	TFDir          string    `yaml:"tf_dir"`
	TFVarsDir      string    `yaml:"tfvars_dir"`
	PreCommit      PreCommit `yaml:"pre_commit"`
	MinTofuVersion string    `yaml:"min_tofu_version"`
}

// PreCommit describes the pre-commit template settings of the repository.
type PreCommit struct {
	TFLintConfig string `yaml:"tflint_config"`
}

// Load reads path, applies defaults and validates the configuration.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the configuration path is user supplied by design.
	if err != nil {
		return nil, exitcode.Usagef("read config %s: %v", path, err)
	}
	return LoadBytes(data, path)
}

// LoadBytes decodes, defaults and validates a configuration document. source
// names the document in every error message, usually a file path.
func LoadBytes(data []byte, source string) (*Config, error) {
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, exitcode.Usagef("%s: config is empty", source)
		}
		return nil, exitcode.Usagef("%s: %v", source, err)
	}
	cfg.applyDefaults()
	if err := cfg.validate(source); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func fieldErr(source, field, format string, args ...any) error {
	return exitcode.Usagef("%s: %s: %s", source, field, fmt.Sprintf(format, args...))
}

func (c *Config) applyDefaults() {
	if c.State.Bucket == "" {
		c.State.Bucket = fmt.Sprintf("%s-tfstate-%s", c.Project, c.AccountID)
	}
	if c.State.Key == "" {
		c.State.Key = defaultStateKey
	}
	if c.State.SSE == "" {
		c.State.SSE = sseAES256
	}
	if c.Lock.Mode == "" {
		c.Lock.Mode = lockS3
	}
	if c.Secrets.Kind == "" {
		c.Secrets.Kind = secretNone
	}
	if !c.Backups.keepLastSet {
		c.Backups.KeepLast = defaultBackupKeepLast
	}
	if !c.Backups.maxAgeDaysSet {
		c.Backups.MaxAgeDays = defaultBackupMaxAgeDays
	}
	if c.Repo.TFDir == "" {
		c.Repo.TFDir = defaultTFDir
	}
	if c.Repo.TFVarsDir == "" {
		c.Repo.TFVarsDir = defaultTFVarsDir
	}
	if c.Repo.PreCommit.TFLintConfig == "" {
		c.Repo.PreCommit.TFLintConfig = defaultTFLintConfig
	}
	if c.Repo.MinTofuVersion == "" {
		c.Repo.MinTofuVersion = defaultMinTofuVersion
	}
}

func (c *Config) validate(source string) error {
	checks := []func(string) error{
		c.validateTop,
		c.validateState,
		c.validateEnvs,
		c.validateLock,
		c.validateSecrets,
		c.validateBackups,
		c.validateGitHub,
		c.validateDeploy,
		c.validateRepo,
	}
	for _, check := range checks {
		if err := check(source); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validateTop(source string) error {
	switch c.SchemaVersion {
	case schemaVersion:
	case 0:
		return fieldErr(source, "schema_version", "is required and must be %d", schemaVersion)
	default:
		return exitcode.Usagef("%s: schema_version %d is not supported by this build", source, c.SchemaVersion)
	}
	if !projectPattern.MatchString(c.Project) {
		return fieldErr(source, "project", msgMustMatch, projectPattern)
	}
	if !accountPattern.MatchString(c.AccountID) {
		return fieldErr(source, "account_id", "must be 12 digits")
	}
	if !regionPattern.MatchString(c.Region) {
		return fieldErr(source, "region", msgMustMatch, regionPattern)
	}
	return nil
}

func (c *Config) validateState(source string) error {
	if !statePrefixPattern.MatchString(c.State.Prefix) || strings.HasSuffix(c.State.Prefix, "/") {
		return fieldErr(source, "state.prefix", "%s without a trailing slash", fmt.Sprintf(msgMustMatch, statePrefixPattern))
	}
	if !bucketPattern.MatchString(c.State.Bucket) {
		return fieldErr(source, "state.bucket", "must be a lowercase S3 DNS name matching %s", bucketPattern)
	}
	if strings.HasPrefix(c.State.Key, "/") || strings.Contains(c.State.Key, "..") {
		return fieldErr(source, "state.key", "must be a relative path without ..")
	}
	if c.State.SSE != sseAES256 && c.State.SSE != sseKMS {
		return fieldErr(source, "state.sse", "must be %s or %s", sseAES256, sseKMS)
	}
	return nil
}

func (c *Config) validateEnvs(source string) error {
	if len(c.Environments) == 0 {
		return fieldErr(source, "envs", "must list at least one environment")
	}
	seen := make(map[string]bool, len(c.Environments))
	for _, env := range c.Environments {
		if !envPattern.MatchString(env) {
			return fieldErr(source, "envs", "%q must match %s", env, envPattern)
		}
		if seen[env] {
			return fieldErr(source, "envs", "%q is listed twice", env)
		}
		seen[env] = true
	}
	return nil
}

func (c *Config) validateLock(source string) error {
	switch c.Lock.Mode {
	case lockS3, lockNone:
		return nil
	case lockDynamoDB:
		if c.Lock.DynamoDBTable == "" {
			return fieldErr(source, "lock.dynamodb_table", "is required when lock.mode is %s", lockDynamoDB)
		}
		if !tablePattern.MatchString(c.Lock.DynamoDBTable) {
			return fieldErr(source, "lock.dynamodb_table", msgMustMatch, tablePattern)
		}
		return nil
	default:
		return fieldErr(source, "lock.mode", "must be one of %s, %s, %s", lockS3, lockDynamoDB, lockNone)
	}
}

func (c *Config) validateSecrets(source string) error {
	switch c.Secrets.Kind {
	case secretNone, secretGitHub:
		return nil
	case secretSSM, secretSM:
		if c.Secrets.Prefix == "" {
			return fieldErr(source, "secrets.prefix", "is required when secrets.kind is %s", c.Secrets.Kind)
		}
		if strings.HasPrefix(c.Secrets.Prefix, "/") {
			return fieldErr(source, "secrets.prefix", "must not start with /")
		}
		return nil
	default:
		return fieldErr(source, "secrets.kind", "must be one of %s, %s, %s, %s", secretSSM, secretSM, secretGitHub, secretNone)
	}
}

func (c *Config) validateBackups(source string) error {
	if c.Backups.KeepLast < 0 {
		return fieldErr(source, "backups.keep_last", "must be non-negative")
	}
	if c.Backups.MaxAgeDays < 0 {
		return fieldErr(source, "backups.max_age_days", "must be non-negative")
	}
	if c.Backups.KeepLast == 0 && c.Backups.MaxAgeDays == 0 {
		return fieldErr(source, "backups", "backups.keep_last and backups.max_age_days must not both be 0")
	}
	return nil
}

func (c *Config) validateGitHub(source string) error {
	if c.GitHub.Org == "" {
		return fieldErr(source, "github.org", msgRequired)
	}
	if c.GitHub.Repo == "" {
		return fieldErr(source, "github.repo", msgRequired)
	}
	if c.GitHub.OIDCProviderARN != "" && !oidcProviderPattern.MatchString(c.GitHub.OIDCProviderARN) {
		return fieldErr(source, "github.oidc_provider_arn", "must match %s", oidcProviderPattern)
	}
	return nil
}

func (c *Config) validateDeploy(source string) error {
	if c.Deploy.PermissionsBoundaryARN != "" && !arnPattern.MatchString(c.Deploy.PermissionsBoundaryARN) {
		return fieldErr(source, "deploy.permissions_boundary_arn", msgMustMatch, arnPattern)
	}
	for i, arn := range c.Deploy.ExtraManagedPolicyARNs {
		if !arnPattern.MatchString(arn) {
			field := fmt.Sprintf("deploy.extra_managed_policy_arns[%d]", i)
			return fieldErr(source, field, "%q must be an ARN", arn)
		}
	}
	for i, arn := range c.Deploy.ExtraDeployManagedPolicyARNs {
		if !arnPattern.MatchString(arn) {
			field := fmt.Sprintf("deploy.extra_deploy_managed_policy_arns[%d]", i)
			return fieldErr(source, field, "%q must be an ARN", arn)
		}
	}
	return nil
}

func (c *Config) validateRepo(source string) error {
	if !semverPattern.MatchString(c.Repo.MinTofuVersion) {
		return fieldErr(source, "repo.min_tofu_version", "must be a semver like 1.13.0")
	}
	if c.Repo.TFDir == "" {
		return fieldErr(source, "repo.tf_dir", msgNotEmpty)
	}
	if c.Repo.TFVarsDir == "" {
		return fieldErr(source, "repo.tfvars_dir", msgNotEmpty)
	}
	if c.Repo.PreCommit.TFLintConfig == "" {
		return fieldErr(source, "repo.pre_commit.tflint_config", msgNotEmpty)
	}
	return nil
}

// Bucket returns the resolved state bucket name.
func (c *Config) Bucket() string {
	if c.State.Bucket != "" {
		return c.State.Bucket
	}
	return fmt.Sprintf("%s-tfstate-%s", c.Project, c.AccountID)
}

// StateKey returns the state object key of env: <prefix>/<env>/<key>.
func (c *Config) StateKey(env string) string {
	return c.StatePrefix(env) + c.State.Key
}

// LockObjectKey returns the S3 lock object key of env.
func (c *Config) LockObjectKey(env string) string { return c.StateKey(env) + ".tflock" }

// StatePrefix returns the state prefix of env with its trailing slash.
func (c *Config) StatePrefix(env string) string { return c.State.Prefix + "/" + env + "/" }

// StateObjectURL returns the s3:// URL of the state object of env.
func (c *Config) StateObjectURL(env string) string {
	return "s3://" + c.Bucket() + "/" + c.StateKey(env)
}

// PlanRoleName returns the IAM role name used by plan runs.
func (c *Config) PlanRoleName() string { return c.Project + "-tofu-plan" }

// DeployRoleName returns the IAM role name used to deploy env.
func (c *Config) DeployRoleName(env string) string { return c.Project + "-tofu-deploy-" + env }

// PlanPolicyName returns the inline policy name on the plan role.
func (c *Config) PlanPolicyName() string { return c.Project + "-tofu-plan-state" }

// DeployPolicyName returns the inline policy name on every deploy role.
func (c *Config) DeployPolicyName() string { return c.Project + "-tofu-deploy-state" }

// KMSAlias returns the KMS key alias of env, without the alias/ prefix.
func (c *Config) KMSAlias(env string) string { return c.Project + "-tfstate-" + env }

// KMSAliasARN returns the full KMS alias ARN of env.
func (c *Config) KMSAliasARN(env string) string { return "alias/" + c.KMSAlias(env) }

// KMSAliasResourceARN returns the ARN of the KMS alias of env, as an IAM
// policy resource.
func (c *Config) KMSAliasResourceARN(env string) string {
	return "arn:aws:kms:" + c.Region + ":" + c.AccountID + ":alias/" + c.KMSAlias(env)
}

// SecretEntry returns the secret store entry of env, or an empty string when
// no secret store is configured.
func (c *Config) SecretEntry(env string) string {
	switch c.Secrets.Kind {
	case secretSSM:
		return "/" + strings.TrimPrefix(c.Secrets.Prefix, "/") + "/" + env
	case secretSM:
		return strings.TrimPrefix(c.Secrets.Prefix, "/") + "/" + env
	case secretGitHub:
		return env
	default:
		return ""
	}
}

// Envs returns a copy of the configured environments.
func (c *Config) Envs() []string { return slices.Clone(c.Environments) }
