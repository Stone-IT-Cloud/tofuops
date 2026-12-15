package check

import (
	"context"
	"slices"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
	"github.com/Stone-IT-Cloud/tofuops/internal/vault"
)

// Ports are the read-only AWS ports the checks consume. *awsapi.Clients
// satisfies it, and a test supplies the in-memory fakes through this interface.
type Ports interface {
	STS() awsapi.STSAPI
	Bucket() awsapi.BucketAPI
	KMS() awsapi.KMSAPI
	IAM() awsapi.IAMAPI
	Dynamo() awsapi.DynamoAPI
	SSM() awsapi.SSMAPI
	SecretsManager() awsapi.SecretsManagerAPI
}

// Env is the context of one check invocation. Env carries the environment
// name of an env-scoped check, or the only configured env when --env scoped
// the run.
type Env struct {
	Cfg         *config.Config
	Ports       Ports
	Repo        *hclrepo.Repo
	Loader      *vault.Loader
	RepoRoot    string
	Env         string
	TofuVersion string

	store    vault.Store
	storeErr error
}

// Options configure one check run.
type Options struct {
	OnlyEnv  string
	Secrets  bool
	RepoPath string
	JSON     bool
}

// Report is the outcome of one check run.
type Report struct {
	Project  string         `json:"project"`
	Account  string         `json:"account"`
	Region   string         `json:"region"`
	Findings []Finding      `json:"findings"`
	Summary  map[string]int `json:"summary"`
}

// Run executes the catalogue against env and returns the sorted report. Check
// failures become findings; only a configuration or repository load error
// prevents the run and is returned as an error.
func Run(ctx context.Context, env Env, opts Options) (Report, error) {
	if env.Cfg == nil {
		return Report{}, exitcode.Usagef("check requires a loaded tofuops.yaml")
	}
	if env.Ports == nil {
		return Report{}, exitcode.AWSf("check requires the AWS ports")
	}
	cfg := env.Cfg
	if opts.OnlyEnv != "" && !slices.Contains(cfg.Envs(), opts.OnlyEnv) {
		return Report{}, exitcode.Usagef("environment %q is not configured (configured: %s)",
			opts.OnlyEnv, strings.Join(cfg.Envs(), ", "))
	}
	if err := prepareRepo(&env, opts); err != nil {
		return Report{}, err
	}
	store, storeErr := prepareStore(&env, opts)
	findings := make([]Finding, 0)
	for _, check := range catalog {
		runScopedCheck(ctx, check, env, opts, store, storeErr, &findings)
	}
	if opts.RepoPath == "" {
		findings = append(findings, repoSkippedFinding())
	}
	sortFindings(findings)
	return Report{
		Project:  cfg.Project,
		Account:  cfg.AccountID,
		Region:   cfg.Region,
		Findings: findings,
		Summary:  summarise(findings),
	}, nil
}

// prepareRepo loads the repository once when --repo was supplied.
func prepareRepo(env *Env, opts Options) error {
	if opts.RepoPath == "" {
		return nil
	}
	env.RepoRoot = opts.RepoPath
	if env.Repo != nil && env.Repo.Root == opts.RepoPath {
		return nil
	}
	repo, err := hclrepo.Load(opts.RepoPath, env.Cfg.Repo.TFDir, env.Cfg.Repo.TFVarsDir)
	if err != nil {
		return err
	}
	env.Repo = repo
	return nil
}

// prepareStore opens the configured secret store once for the SEC-* group. A
// store failure is kept for the SEC findings, never returned as a run error.
func prepareStore(env *Env, opts Options) (vault.Store, error) {
	cfg := env.Cfg
	if !opts.Secrets || cfg.Secrets.Kind == "" || cfg.Secrets.Kind == vault.KindNone {
		return nil, nil
	}
	if env.Loader != nil && env.Loader.Store != nil {
		return env.Loader.Store, nil
	}
	store, err := vault.NewStore(cfg, env.Ports, nil)
	if err != nil {
		env.storeErr = err
		return nil, err
	}
	env.store = store
	return store, nil
}

// runScopedCheck executes one catalogue entry in its scope and appends every
// finding it returns.
func runScopedCheck(ctx context.Context, check Check, env Env, opts Options, store vault.Store,
	storeErr error, findings *[]Finding) {
	switch check.Scope {
	case ScopeAlways:
		current := env
		current.Env = opts.OnlyEnv
		appendFinding(findings, check.Run(ctx, &current))
	case ScopeEnv:
		for _, name := range scopedEnvs(env.Cfg, opts.OnlyEnv) {
			current := env
			current.Env = name
			appendFinding(findings, check.Run(ctx, &current))
		}
	case ScopeSecrets:
		if !opts.Secrets || env.Cfg.Secrets.Kind == "" || env.Cfg.Secrets.Kind == vault.KindNone {
			return
		}
		for _, name := range scopedEnvs(env.Cfg, opts.OnlyEnv) {
			current := env
			current.Env = name
			current.store, current.storeErr = store, storeErr
			var sensitive []string
			if env.Repo != nil {
				sensitive = env.Repo.SensitiveVariables()
			}
			current.Loader = loaderFor(store, name, sensitive)
			appendFinding(findings, check.Run(ctx, &current))
		}
	case ScopeRepo:
		if opts.RepoPath == "" {
			return
		}
		current := env
		current.Env = opts.OnlyEnv
		appendFinding(findings, check.Run(ctx, &current))
	}
}

// loaderFor returns the per-env loader when a store is available.
func loaderFor(store vault.Store, name string, sensitive []string) *vault.Loader {
	if store == nil {
		return nil
	}
	return &vault.Loader{Store: store, Env: name, Sensitive: sensitive}
}

func appendFinding(findings *[]Finding, finding *Finding) {
	if finding == nil {
		return
	}
	*findings = append(*findings, *finding)
}

// repoSkippedFinding is the single INFO finding emitted without --repo.
func repoSkippedFinding() Finding {
	return Finding{
		ID:          "REPO-000",
		Severity:    SeverityInfo,
		Resource:    "repo",
		Observed:    "repo checks skipped (no --repo)",
		Expected:    "run with --repo <path> to enable the REPO-* checks",
		Remediation: "pass --repo <path> to run the repository checks",
	}
}

// sortFindings orders findings by ID and then Resource.
func sortFindings(findings []Finding) {
	slices.SortStableFunc(findings, func(left, right Finding) int {
		if left.ID != right.ID {
			return strings.Compare(left.ID, right.ID)
		}
		return strings.Compare(left.Resource, right.Resource)
	})
}

// summarise counts findings per severity, always keeping all three counters.
func summarise(findings []Finding) map[string]int {
	summary := map[string]int{"fail": 0, "warn": 0, "info": 0}
	for _, finding := range findings {
		switch finding.Severity {
		case SeverityFail:
			summary["fail"]++
		case SeverityWarn:
			summary["warn"]++
		case SeverityInfo:
			summary["info"]++
		}
	}
	return summary
}

// scopedEnvs returns one env when only is set, else every configured env.
func scopedEnvs(cfg *config.Config, only string) []string {
	if only != "" {
		return []string{only}
	}
	return cfg.Envs()
}

// failure builds a finding for check with its table severity and remediation.
func failure(check Check, resource, observed, expected string) *Finding {
	return &Finding{
		ID:          check.ID,
		Severity:    check.Severity,
		Resource:    resource,
		Observed:    observed,
		Expected:    expected,
		Remediation: check.Remediation,
	}
}

// failureFix builds a finding with a failure-specific remediation.
func failureFix(check Check, resource, observed, expected, remediation string) *Finding {
	finding := failure(check, resource, observed, expected)
	finding.Remediation = remediation
	return finding
}

// portFailure turns a port error into a FAIL finding carrying its text.
func portFailure(check Check, resource string, err error) *Finding {
	return &Finding{
		ID:          check.ID,
		Severity:    SeverityFail,
		Resource:    resource,
		Observed:    err.Error(),
		Expected:    check.Condition,
		Remediation: check.Remediation,
	}
}
