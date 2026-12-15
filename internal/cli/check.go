package cli

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"path/filepath"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/check"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/runner"
)

// newCheckClients builds the read-only AWS ports of a check run. Tests replace
// it with the in-memory fakes so no test resolves real AWS credentials.
var newCheckClients = func(ctx context.Context, region string) (check.Ports, error) {
	return awsapi.New(ctx, region)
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
			return fs
		},
		Run: runCheck,
	}
}

func runCheck(ctx context.Context, fs *flag.FlagSet, stdout, _ io.Writer) error {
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
