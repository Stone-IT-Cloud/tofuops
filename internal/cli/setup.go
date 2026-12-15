package cli

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/backend"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
)

// setupCommandName is the name setup records in the audit log.
const setupCommandName = "setup"

// Audit results of a setup run.
const (
	setupResultOK    = "ok"
	setupResultDrift = "drift"
	setupResultError = "error"
)

// setupClients are the AWS ports a setup run needs. *awsapi.Clients satisfies
// it, so the command depends on the ports only.
type setupClients interface {
	STS() awsapi.STSAPI
	Bucket() awsapi.BucketAPI
	KMS() awsapi.KMSAPI
	IAM() awsapi.IAMAPI
	Dynamo() awsapi.DynamoAPI
}

// newSetupClients builds the AWS ports of a setup run. Tests replace it with
// the in-memory fakes so no test resolves real AWS credentials.
var newSetupClients = func(ctx context.Context, region string) (setupClients, error) {
	return awsapi.New(ctx, region)
}

// setupDocument is the JSON document printed by "setup --json".
type setupDocument struct {
	SchemaVersion int              `json:"schema_version"`
	OK            bool             `json:"ok"`
	DryRun        bool             `json:"dry_run"`
	Account       string           `json:"account"`
	Region        string           `json:"region"`
	Actions       []backend.Action `json:"actions"`
}

func setupCommand() Command {
	return Command{
		Name:        setupCommandName,
		Description: "create or repair the state bucket, KMS keys, GitHub OIDC roles and lock table",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet(setupCommandName, flag.ContinueOnError)
			fs.String("config", "", "path to tofuops.yaml; defaults to <repo>/tofuops.yaml")
			fs.String("env", "", "limit the env-scoped steps to this environment")
			fs.String("repo", ".", "path to the OpenTofu repository")
			fs.Bool("dry-run", false, "report the actions and write nothing")
			fs.Bool("json", false, "emit one JSON document instead of text")
			return fs
		},
		Run: runSetup,
	}
}

// runSetup loads the configuration, verifies the AWS account, reconciles the
// state bucket under the setup lock and appends one audit record.
func runSetup(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	start := time.Now()
	cfg, env, err := setupConfig(fs)
	if err != nil {
		return err
	}
	if conflictErr := backend.CheckLockConflict(cfg, flagString(fs, "repo")); conflictErr != nil {
		return conflictErr
	}
	clients, err := newSetupClients(ctx, cfg.Region)
	if err != nil {
		return err
	}
	ports := backend.Ports{
		STS:    clients.STS(),
		Bucket: clients.Bucket(),
		KMS:    clients.KMS(),
		IAM:    clients.IAM(),
		Dynamo: clients.Dynamo(),
	}
	identity, err := backend.CheckAccount(ctx, cfg, ports)
	if err != nil {
		return err
	}
	writer, err := commandAuditWriter(fs, stdout, stderr)
	if err != nil {
		return err
	}
	opts, err := setupOptions(fs, cfg, env, identity)
	if err != nil {
		return appendFailedSetup(writer, setupRecord(cfg, env, identity, exitCodeOf(err), start), err)
	}
	actions, reported, failure := reconcileAndReport(ctx, fs, cfg, opts, ports, stdout, identity)
	if failure != nil {
		return failSetup(writer, setupRecord(cfg, env, identity, exitCodeOf(failure), start), failure, reported, stderr)
	}
	code := exitcode.OK
	if setupReportsDrift(opts.DryRun, actions) {
		code = exitcode.Drift
	}
	if appendErr := writer.Append(setupRecord(cfg, env, identity, code, start)); appendErr != nil {
		return appendErr
	}
	if code == exitcode.Drift {
		return &exitcode.Error{Code: exitcode.Drift}
	}
	return nil
}

// setupConfig loads tofuops.yaml and validates the environment in scope: an
// unknown --env is a usage error before any AWS call.
func setupConfig(fs *flag.FlagSet) (*config.Config, string, error) {
	configPath := resolveConfigPath(fs)
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, "", err
	}
	env := strings.TrimSpace(flagString(fs, "env"))
	if env != "" && !slices.Contains(cfg.Envs(), env) {
		return nil, "", exitcode.Usagef("environment %q is not configured in %s (configured: %s)", env, configPath, strings.Join(cfg.Envs(), ", "))
	}
	return cfg, env, nil
}

// setupOptions builds the backend options of the run: the caller ARN is the
// lock holder, and aws:kms needs the state KMS key ARN of the env in scope.
func setupOptions(fs *flag.FlagSet, cfg *config.Config, env string, identity awsapi.Identity) (backend.Options, error) {
	opts := backend.Options{
		Env:    env,
		DryRun: boolFlag(fs, "dry-run"),
		Holder: identity.ARN,
		Repo:   flagString(fs, "repo"),
	}
	if cfg.State.SSE != awsapi.EncryptionKMS {
		return opts, nil
	}
	keyARN, err := setupKMSKeyARN(cfg, flagString(fs, "repo"), env)
	if err != nil {
		return opts, err
	}
	opts.KMSKeyARN = keyARN
	return opts, nil
}

// setupKMSKeyARN reads state_kms_key_arn from the tfvars file of env. Without
// --env the first configured environment selects the key.
func setupKMSKeyARN(cfg *config.Config, repoRoot, env string) (string, error) {
	if env == "" {
		env = cfg.Envs()[0]
	}
	repo, err := hclrepo.Load(repoRoot, cfg.Repo.TFDir, cfg.Repo.TFVarsDir)
	if err != nil {
		return "", err
	}
	tfvars, err := repo.Tfvars(env)
	if err != nil {
		return "", err
	}
	return tfvars.Attributes[tfvarsKMSKeyField], nil
}

// reportSetup prints the actions of the run: one action line each plus a
// summary in text mode, or the single JSON document under --json.
func reportSetup(stdout io.Writer, fs *flag.FlagSet, cfg *config.Config, identity awsapi.Identity, dryRun bool, actions []backend.Action, ok bool) error {
	if actions == nil {
		actions = []backend.Action{}
	}
	if boolFlag(fs, "json") {
		doc := setupDocument{
			SchemaVersion: 1,
			OK:            ok,
			DryRun:        dryRun,
			Account:       identity.Account,
			Region:        cfg.Region,
			Actions:       actions,
		}
		if err := json.NewEncoder(stdout).Encode(doc); err != nil {
			return exitcode.AWSf("write the setup document: %v", err)
		}
		return nil
	}
	created, updated, unchanged := setupCounts(actions)
	for _, action := range actions {
		writef(stdout, "%s  %s  %s\n", action.Action, action.ID, action.Resource)
	}
	writef(stdout, "%d created, %d updated, %d unchanged\n", created, updated, unchanged)
	if created == 0 && updated == 0 {
		writef(stdout, "nothing to do\n")
	}
	return nil
}

// setupCounts summarises a report: would-create and would-update count as the
// created and updated steps they stand for.
func setupCounts(actions []backend.Action) (created, updated, unchanged int) {
	for _, action := range actions {
		switch action.Action {
		case backend.ActionCreated, backend.ActionWouldCreate:
			created++
		case backend.ActionUpdated, backend.ActionWouldUpdate:
			updated++
		case backend.ActionUnchanged:
			unchanged++
		}
	}
	return created, updated, unchanged
}

// reconcileAndReport runs the reconcile and prints the action report of every
// successful run and of every failed run that already changed something, so a
// failure keeps the actions it applied. It returns the actions, whether the
// report was printed and the failure of the run, if any.
func reconcileAndReport(ctx context.Context, fs *flag.FlagSet, cfg *config.Config, opts backend.Options, ports backend.Ports, stdout io.Writer, identity awsapi.Identity) ([]backend.Action, bool, error) {
	actions, runErr := backend.Run(ctx, cfg, opts, ports)
	created, updated, _ := setupCounts(actions)
	if runErr != nil && created+updated == 0 {
		return actions, false, runErr
	}
	reportErr := reportSetup(stdout, fs, cfg, identity, opts.DryRun, actions, runErr == nil)
	if runErr != nil {
		return actions, reportErr == nil, runErr
	}
	if reportErr != nil {
		return actions, false, reportErr
	}
	return actions, true, nil
}

// setupReportsDrift reports whether a dry run found at least one change, which
// is what makes the command exit 3.
func setupReportsDrift(dryRun bool, actions []backend.Action) bool {
	if !dryRun {
		return false
	}
	created, updated, _ := setupCounts(actions)
	return created+updated > 0
}

// setupRecord is the one audit record of a setup run: it names the bucket, the
// account, the region and the caller, and carries no per-resource detail.
func setupRecord(cfg *config.Config, env string, identity awsapi.Identity, code int, start time.Time) audit.Record {
	return audit.Record{
		TS:         time.Now().UTC().Format(time.RFC3339),
		Tool:       "tofuops/" + version,
		Command:    setupCommandName,
		Env:        env,
		Account:    identity.Account,
		Region:     cfg.Region,
		CallerARN:  identity.ARN,
		Bucket:     cfg.Bucket(),
		Result:     setupResult(code),
		ExitCode:   code,
		DurationMS: time.Since(start).Milliseconds(),
	}
}

// setupResult names the outcome of a setup run: ok when it converged, drift
// when a dry run found changes to make, error otherwise.
func setupResult(code int) string {
	switch code {
	case exitcode.OK:
		return setupResultOK
	case exitcode.Drift:
		return setupResultDrift
	default:
		return setupResultError
	}
}

// failSetup records a failed run and returns the error of the CLI: when the
// report was already printed, the message goes to stderr and no second document.
func failSetup(writer *audit.Writer, record audit.Record, cause error, reported bool, stderr io.Writer) error {
	if reported {
		writef(stderr, "%s: %v\n", programName, cause)
		return appendFailedSetup(writer, record, &exitcode.Error{Code: exitCodeOf(cause)})
	}
	return appendFailedSetup(writer, record, cause)
}

// appendFailedSetup records a failed run and returns the failure, so the
// operator sees the cause even when the audit log cannot be written.
func appendFailedSetup(writer *audit.Writer, record audit.Record, cause error) error {
	_ = writer.Append(record)
	return cause
}
