package cli

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/check"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/guard"
	"github.com/Stone-IT-Cloud/tofuops/internal/runner"
)

// checkDriftFlag is the flag name shared by the check command and its drift
// branch.
const checkDriftFlag = "drift"

// newCheckClients builds the read-only AWS ports of a check run. Tests replace
// it with the in-memory fakes so no test resolves real AWS credentials.
var newCheckClients = func(ctx context.Context, region string) (check.Ports, error) {
	return awsapi.New(ctx, region)
}

// driftDocument is one environment block printed by "check --drift --json";
// the command emits an array with one block per processed environment.
type driftDocument struct {
	SchemaVersion int                     `json:"schema_version"`
	Env           string                  `json:"env"`
	Drift         bool                    `json:"drift"`
	Add           int                     `json:"add"`
	Change        int                     `json:"change"`
	Destroy       int                     `json:"destroy"`
	Replace       int                     `json:"replace"`
	Resources     []runner.ResourceChange `json:"resources"`
}

// checkDocument is the JSON document printed by "check --json".
type checkDocument struct {
	SchemaVersion int             `json:"schema_version"`
	Project       string          `json:"project"`
	Account       string          `json:"account"`
	Region        string          `json:"region"`
	Findings      []check.Finding `json:"findings"`
	Summary       map[string]int  `json:"summary"`
}

func checkCommand() Command {
	return Command{
		Name:        "check",
		Description: "audit the backend, repository and secret configuration read-only",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("check", flag.ContinueOnError)
			fs.String("config", "", "path to tofuops.yaml; defaults to <repo>/tofuops.yaml")
			fs.String("env", "", "limit env-scoped checks to this environment")
			fs.String("repo", "", "path to the OpenTofu repository; enables the REPO-* checks")
			fs.Bool("secrets", false, "enable the SEC-* checks against the configured secret store")
			fs.Bool("json", false, "emit one JSON document instead of text")
			fs.Bool("list", false, "print the check catalogue and exit")
			fs.Bool("markdown", false, "with --list, print the catalogue as Markdown")
			fs.Bool(checkDriftFlag, false, "run a read-only tofu plan per env and report drift")
			return fs
		},
		Run: runCheck,
	}
}

func runCheck(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	if boolFlag(fs, checkDriftFlag) {
		if boolFlag(fs, "list") || boolFlag(fs, "markdown") {
			return exitcode.Usagef("check --drift cannot be combined with --list or --markdown")
		}
		return runCheckDrift(ctx, fs, stdout, stderr)
	}
	if boolFlag(fs, "list") {
		return listChecks(fs, stdout)
	}
	cfg, err := config.Load(resolveConfigPath(fs))
	if err != nil {
		return err
	}
	clients, err := newCheckClients(ctx, cfg.Region)
	if err != nil {
		return err
	}
	repoPath := strings.TrimSpace(flagString(fs, "repo"))
	env := check.Env{
		Cfg:         cfg,
		Ports:       clients,
		RepoRoot:    repoPath,
		TofuVersion: discoverTofuVersion(ctx, cfg, repoPath),
	}
	report, err := check.Run(ctx, env, check.Options{
		OnlyEnv:  strings.TrimSpace(flagString(fs, "env")),
		Secrets:  boolFlag(fs, "secrets"),
		RepoPath: repoPath,
		JSON:     boolFlag(fs, "json"),
	})
	if err != nil {
		return err
	}
	if err := reportCheck(stdout, fs, report); err != nil {
		return err
	}
	if report.Summary["fail"] > 0 {
		return &exitcode.Error{Code: exitcode.Findings}
	}
	return nil
}

// runCheckDrift loads the configuration once, runs the guard and a read-only
// detailed-exitcode plan per environment sequentially and prints one drift
// block per environment. Any drift exits 3 after the report is printed.
func runCheckDrift(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	cfg, err := config.Load(resolveConfigPath(fs))
	if err != nil {
		return err
	}
	api, err := newBucketAPI(ctx, cfg.Region)
	if err != nil {
		return err
	}
	repoRoot := effectiveRepoRoot(fs)
	repoAbs, err := filepath.Abs(repoRoot)
	if err != nil {
		return exitcode.AWSf("resolve repository path %s: %v", repoRoot, err)
	}
	envFlag := strings.TrimSpace(flagString(fs, "env"))
	docs := make([]driftDocument, 0, len(cfg.Envs()))
	for _, env := range driftTargets(cfg, envFlag) {
		doc, driftErr := driftEnvironment(ctx, fs, stderr, driftScope{cfg: cfg, api: api, repoRoot: repoRoot, repoAbs: repoAbs, allEnvs: envFlag == ""}, env)
		if driftErr != nil {
			return driftErr
		}
		docs = append(docs, doc)
	}
	if err := reportDrift(stdout, fs, docs); err != nil {
		return err
	}
	if driftDetected(docs) {
		return &exitcode.Error{Code: exitcode.Drift}
	}
	return nil
}

// driftScope carries the loaded configuration and resolved repository paths
// shared by every environment of one drift check.
type driftScope struct {
	cfg      *config.Config
	api      awsapi.BucketAPI
	repoRoot string
	repoAbs  string
	allEnvs  bool
}

// driftEnvironment guards one environment and runs its drift plan.
func driftEnvironment(ctx context.Context, fs *flag.FlagSet, stderr io.Writer, scope driftScope, env string) (driftDocument, error) {
	spec, err := guard.Resolve(ctx, guard.ResolveInput{
		EnvFlag:  env,
		Environ:  driftEnviron(scope.cfg, env, scope.repoAbs, scope.allEnvs),
		RepoRoot: scope.repoRoot,
		Config:   scope.cfg,
		Bucket:   scope.api,
		Args:     fs.Args(),
		Stderr:   stderr,
	})
	if err != nil {
		return driftDocument{}, err
	}
	run, err := buildRunner(ctx, scope.cfg, spec, fs)
	if err != nil {
		return driftDocument{}, err
	}
	if _, versionErr := run.Version(ctx); versionErr != nil {
		return driftDocument{}, versionErr
	}
	if selectErr := run.WorkspaceSelect(ctx, spec.Env); selectErr != nil {
		return driftDocument{}, selectErr
	}
	summary, planErr := run.PlanDrift(ctx, *spec)
	if planErr != nil {
		return driftDocument{}, planErr
	}
	resources := summary.Resources
	if resources == nil {
		resources = []runner.ResourceChange{}
	}
	return driftDocument{
		SchemaVersion: 1,
		Env:           spec.Env,
		Drift:         summary.Drift,
		Add:           summary.Add,
		Change:        summary.Change,
		Destroy:       summary.Destroy,
		Replace:       summary.Replace,
		Resources:     resources,
	}, nil
}

// driftTargets returns the --env environment, or every configured environment
// when --env is omitted.
func driftTargets(cfg *config.Config, envFlag string) []string {
	if envFlag != "" {
		return []string{envFlag}
	}
	return cfg.Envs()
}

// effectiveRepoRoot returns --repo or the working directory when it is omitted.
func effectiveRepoRoot(fs *flag.FlagSet) string {
	if repo := strings.TrimSpace(flagString(fs, "repo")); repo != "" {
		return repo
	}
	return "."
}

// driftEnviron returns the operator environment for one drift environment. In
// all-env mode it derives TOFU_TFVARS_FILE from the repository tfvars path of
// env so the guard still validates existence, location and declared stack.
func driftEnviron(cfg *config.Config, env, repoAbs string, allEnvs bool) []string {
	environ := os.Environ()
	if !allEnvs {
		return environ
	}
	tfvars := filepath.Join(repoAbs, cfg.Repo.TFDir, cfg.Repo.TFVarsDir, env+".tfvars")
	out := make([]string, 0, len(environ)+1)
	for _, entry := range environ {
		key, _, found := strings.Cut(entry, "=")
		if found && key == guard.EnvTfvarsFile {
			continue
		}
		out = append(out, entry)
	}
	return append(out, guard.EnvTfvarsFile+"="+tfvars)
}

// reportDrift prints the array JSON document or one text block per env.
func reportDrift(stdout io.Writer, fs *flag.FlagSet, docs []driftDocument) error {
	if boolFlag(fs, "json") {
		if err := json.NewEncoder(stdout).Encode(docs); err != nil {
			return exitcode.AWSf("write the check drift document: %v", err)
		}
		return nil
	}
	for _, doc := range docs {
		state := "no drift"
		if doc.Drift {
			state = "drift"
		}
		writef(stdout, "env %s: %s\n", doc.Env, state)
		writef(stdout, "%d to add, %d to change, %d to destroy, %d to replace\n",
			doc.Add, doc.Change, doc.Destroy, doc.Replace)
		for _, resource := range doc.Resources {
			writef(stdout, "%s: %s\n", resource.Address, strings.Join(resource.Actions, ","))
		}
	}
	return nil
}

// driftDetected reports whether any environment found drift.
func driftDetected(docs []driftDocument) bool {
	for _, doc := range docs {
		if doc.Drift {
			return true
		}
	}
	return false
}

// listChecks prints the catalogue without loading config or building AWS clients.
func listChecks(fs *flag.FlagSet, stdout io.Writer) error {
	if boolFlag(fs, "json") {
		return exitcode.Usagef("check --list cannot be combined with --json")
	}
	output := check.RenderText()
	if boolFlag(fs, "markdown") {
		output = check.RenderMarkdown()
	}
	if _, err := io.WriteString(stdout, output); err != nil {
		return exitcode.AWSf("write the check catalogue: %v", err)
	}
	return nil
}

// discoverTofuVersion reads the installed tofu version for the repo checks and
// returns "" when the binary is missing or unusable, which REPO-006 reports.
func discoverTofuVersion(ctx context.Context, cfg *config.Config, repoPath string) string {
	if repoPath == "" {
		return ""
	}
	run := &runner.Runner{
		TofuPath:   tofuBinaryName,
		Exec:       newExec(),
		Dir:        filepath.Join(repoPath, cfg.Repo.TFDir),
		MinVersion: "0.0.0",
	}
	version, err := run.Version(ctx)
	if err != nil {
		return ""
	}
	return version
}

// reportCheck prints the text report grouped by severity or the single JSON
// document.
func reportCheck(stdout io.Writer, fs *flag.FlagSet, report check.Report) error {
	if boolFlag(fs, "json") {
		doc := checkDocument{
			SchemaVersion: 1,
			Project:       report.Project,
			Account:       report.Account,
			Region:        report.Region,
			Findings:      report.Findings,
			Summary:       report.Summary,
		}
		if doc.Findings == nil {
			doc.Findings = []check.Finding{}
		}
		if err := json.NewEncoder(stdout).Encode(doc); err != nil {
			return exitcode.AWSf("write the check document: %v", err)
		}
		return nil
	}
	for _, severity := range []string{check.SeverityFail, check.SeverityWarn, check.SeverityInfo} {
		for _, finding := range report.Findings {
			if finding.Severity != severity {
				continue
			}
			writef(stdout, "[%s] %s %s — observed: %s expected: %s — fix: %s\n",
				finding.Severity, finding.ID, finding.Resource, finding.Observed, finding.Expected, finding.Remediation)
		}
	}
	writef(stdout, "%d fail, %d warn, %d info\n",
		report.Summary["fail"], report.Summary["warn"], report.Summary["info"])
	return nil
}
