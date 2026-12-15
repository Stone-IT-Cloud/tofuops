package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/guard"
	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
	"github.com/Stone-IT-Cloud/tofuops/internal/runner"
	"github.com/Stone-IT-Cloud/tofuops/internal/state"
	"github.com/Stone-IT-Cloud/tofuops/internal/vault"
)

// Names and shared values of the run command group.
const (
	runCommandGroupName  = "run"
	runPlanCommandName   = "run plan"
	runApplyCommandName  = "run apply"
	runPlanSubcommand    = "plan"
	runApplySubcommand   = "apply"
	tofuBinaryName       = "tofu"
	runResultOK          = "ok"
	runAuditSearchLimit  = 200
	runExtraVarFlag      = "extra-var"
	runPlanFlag          = "plan"
	runExpectDestroyFlag = "expect-destroy"
	runConfirmFlag       = "confirm"
	runEmptyApplyOutput  = "0 resources"
)

// runExtraVars collects the repeatable --extra-var KEY=VALUE flag.
type runExtraVars []string

// String renders the collected values for the flag package.
func (e *runExtraVars) String() string { return strings.Join(*e, ",") }

// Set validates one KEY=VALUE pair against the TF_VAR export container and
// appends it.
func (e *runExtraVars) Set(value string) error {
	key, _, found := strings.Cut(value, "=")
	if !found || key == "" {
		return fmt.Errorf("expected KEY=VALUE, got %q", value)
	}
	if err := (vault.Payload{key: value}).Validate(); err != nil {
		return err
	}
	*e = append(*e, value)
	return nil
}

// newExec returns the process exec of run plan and run apply. Tests replace it
// with a fake that records every argv and never executes the real tofu binary.
var newExec = func() runner.Exec { return runner.OSExec{} }

// runOutput carries the raw stdout and stderr of the tofu plan/apply
// invocation in a JSON document.
type runOutput struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}

// runPlanDocument is the JSON document printed by "run plan --json".
type runPlanDocument struct {
	SchemaVersion int                 `json:"schema_version"`
	Env           string              `json:"env"`
	OK            bool                `json:"ok"`
	Error         string              `json:"error,omitempty"`
	PlanFile      string              `json:"plan_file"`
	PlanSHA256    string              `json:"plan_sha256"`
	Add           int                 `json:"add"`
	Change        int                 `json:"change"`
	Destroy       int                 `json:"destroy"`
	Replace       int                 `json:"replace"`
	Destroyed     []string            `json:"destroyed"`
	Diagnostics   []runner.Diagnostic `json:"diagnostics"`
	Output        runOutput           `json:"output"`
}

// runApplyDocument is the JSON document printed by "run apply --json".
type runApplyDocument struct {
	SchemaVersion      int                 `json:"schema_version"`
	Env                string              `json:"env"`
	OK                 bool                `json:"ok"`
	Error              string              `json:"error,omitempty"`
	PlanSHA256         string              `json:"plan_sha256"`
	Applied            bool                `json:"applied"`
	BackupPath         string              `json:"backup_path"`
	StateVersionBefore string              `json:"state_version_before"`
	StateVersionAfter  string              `json:"state_version_after"`
	Diagnostics        []runner.Diagnostic `json:"diagnostics"`
	Output             runOutput           `json:"output"`
}

// runCommandGroup returns the run command with its plan and apply subcommands.
func runCommandGroup() Command {
	return Command{
		Name:        runCommandGroupName,
		Description: "run tofu plan and apply behind the environment and tfvars guard",
		Subcommands: map[string]Command{
			runPlanSubcommand:  runPlanCommand(),
			runApplySubcommand: runApplyCommand(),
		},
	}
}

func runPlanCommand() Command {
	return Command{
		Name:        runPlanSubcommand,
		Description: "plan one environment with the guarded invocation and save the plan",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet(runPlanCommandName, flag.ContinueOnError)
			addRunFlags(fs)
			fs.Var(&runExtraVars{}, runExtraVarFlag, "extra TF_VAR_<KEY>=<value> for the child, repeatable")
			return fs
		},
		Run: runRunPlan,
	}
}

func runApplyCommand() Command {
	return Command{
		Name:        runApplySubcommand,
		Description: "apply a saved plan of one environment after a backup and the destroy gate",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet(runApplyCommandName, flag.ContinueOnError)
			addRunFlags(fs)
			fs.String(runPlanFlag, "", "saved plan file produced by 'tofuops run plan' (required)")
			fs.Bool(runExpectDestroyFlag, false, "allow a plan that destroys or replaces resources")
			fs.String(runConfirmFlag, "", "confirm a destructive apply with the exact environment name")
			fs.Var(&runExtraVars{}, runExtraVarFlag, "extra TF_VAR_<KEY>=<value> for the child, repeatable")
			return fs
		},
		Run: runRunApply,
	}
}

// addRunFlags registers the flags run plan and run apply share.
func addRunFlags(fs *flag.FlagSet) {
	fs.String("env", "", "environment name; defaults to TOFUOPS_ENV")
	fs.String("config", "", "path to tofuops.yaml; defaults to <repo>/tofuops.yaml")
	fs.String("repo", ".", "path to the OpenTofu repository")
	fs.Bool("json", false, "emit one JSON document instead of text")
}

func runRunPlan(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	writer, err := commandAuditWriter(fs, stdout, stderr)
	if err != nil {
		return err
	}
	start := time.Now()
	record := audit.Record{Command: runPlanCommandName}
	runErr := executeRunPlan(ctx, fs, stdout, stderr, writer, &record)
	return finishRunAudit(writer, record, start, runErr)
}

// executeRunPlan guards the invocation, plans, parses the saved plan, records
// its SHA-256 in the audit record and reports the summary. A plan that destroys
// or replaces resources prints its report and exits with the drift code 3.
func executeRunPlan(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer, writer *audit.Writer, record *audit.Record) error {
	cfg, spec, _, err := resolveRunInvocation(ctx, fs, stderr)
	if err != nil {
		return err
	}
	fillStateAuditRecord(record, cfg, spec.Env)
	run, err := buildRunner(ctx, cfg, spec, fs)
	if err != nil {
		return err
	}
	if _, versionErr := run.Version(ctx); versionErr != nil {
		return versionErr
	}
	if selectErr := run.WorkspaceSelect(ctx, spec.Env); selectErr != nil {
		return selectErr
	}
	planFile := runner.PlanPath(spec.RepoRoot, spec.Env, time.Now())
	configureRunWriters(run, fs, stdout, stderr)
	result, err := run.PlanResult(ctx, *spec, planFile)
	if err != nil {
		doc := failedRunPlanDocument(spec.Env, err, result)
		return reportRunFailure(stdout, stderr, boolFlag(fs, "json"), doc, err)
	}
	hash, err := fileSHA256(planFile)
	if err != nil {
		return err
	}
	record.PlanSHA256 = hash
	doc := successRunPlanDocument(spec.Env, planFile, hash, result)
	if err := reportRunPlan(stdout, fs, doc); err != nil {
		return err
	}
	if writer.IsStream() {
		if digestErr := writePlanDigest(planFile, spec.Env, hash); digestErr != nil {
			return digestErr
		}
	}
	if result.Summary.Destructive() {
		return &exitcode.Error{Code: exitcode.Drift}
	}
	return nil
}

func runRunApply(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	writer, err := commandAuditWriter(fs, stdout, stderr)
	if err != nil {
		return err
	}
	start := time.Now()
	record := audit.Record{Command: runApplyCommandName}
	runErr := executeRunApply(ctx, fs, stdout, stderr, writer, &record)
	return finishRunAudit(writer, record, start, runErr)
}

// executeRunApply guards the invocation, proves the plan file hash is recorded
// for the environment, enforces the destroy gate and the approval contract, and
// then applies the plan through applyPlan.
func executeRunApply(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer, writer *audit.Writer, record *audit.Record) error {
	if fs.NArg() > 0 {
		return exitcode.Usagef("run apply takes no arguments after --, got %q", fs.Arg(0))
	}
	planPath := strings.TrimSpace(flagString(fs, runPlanFlag))
	if planPath == "" {
		return exitcode.Usagef("run apply requires --plan <file>")
	}
	cfg, spec, api, run, err := prepareRunApply(ctx, fs, stderr, writer, record, planPath)
	if err != nil {
		return err
	}
	summary, err := run.ShowJSON(ctx, planPath)
	if err != nil {
		return err
	}
	if summary.Destructive() {
		if !boolFlag(fs, runExpectDestroyFlag) {
			return exitcode.Driftf("plan %s destroys or replaces %s; pass --expect-destroy to apply it",
				planPath, strings.Join(summary.Destroyed, ", "))
		}
		if err := approveRunApply(fs, spec.Env, stdout, stderr); err != nil {
			return err
		}
	}
	return applyPlan(ctx, fs, stdout, stderr, record, cfg, spec, api, run, planPath)
}

// prepareRunApply resolves the guarded invocation, verifies the plan file
// against the active audit authority and builds the runner.
func prepareRunApply(ctx context.Context, fs *flag.FlagSet, stderr io.Writer, writer *audit.Writer,
	record *audit.Record, planPath string) (*config.Config, *guard.RunSpec, awsapi.BucketAPI, *runner.Runner, error) {
	cfg, spec, api, err := resolveRunInvocation(ctx, fs, stderr)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	fillStateAuditRecord(record, cfg, spec.Env)
	if statErr := verifyPlanFile(planPath); statErr != nil {
		return nil, nil, nil, nil, statErr
	}
	hash, err := fileSHA256(planPath)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	record.PlanSHA256 = hash
	if verifyErr := verifyPlanAuthority(writer, spec.Env, planPath, hash); verifyErr != nil {
		return nil, nil, nil, nil, verifyErr
	}
	run, err := buildRunner(ctx, cfg, spec, fs)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return cfg, spec, api, run, nil
}

// verifyPlanAuthority checks the plan against the digest sidecar when the audit
// sink streams, or against the audit records when a file log is configured.
func verifyPlanAuthority(writer *audit.Writer, env, path, hash string) error {
	if writer.IsStream() {
		return verifyPlanDigest(path, env, hash)
	}
	return verifyPlanRecord(writer, env, path, hash)
}

// applyPlan backs up the state before any tofu call, applies the saved plan,
// records the state version after the apply and deletes the plan file only on
// success.
func applyPlan(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer, record *audit.Record, cfg *config.Config,
	spec *guard.RunSpec, api awsapi.BucketAPI, run *runner.Runner, planPath string) error {
	retention := state.Retention{KeepLast: cfg.Backups.KeepLast, MaxAgeDays: cfg.Backups.MaxAgeDays}
	manifest, _, err := state.BackupState(ctx, api, cfg.Bucket(), cfg.StateKey(spec.Env), spec.Env, cfg.Project, retention)
	if err != nil {
		return err
	}
	record.StateVersionBefore = manifest.VersionID
	if _, versionErr := run.Version(ctx); versionErr != nil {
		return versionErr
	}
	if selectErr := run.WorkspaceSelect(ctx, spec.Env); selectErr != nil {
		return selectErr
	}
	configureRunWriters(run, fs, stdout, stderr)
	result, err := run.ApplyResult(ctx, *spec, planPath)
	if err != nil {
		doc := failedRunApplyDocument(spec.Env, manifest.Path, record, err, result)
		return reportRunFailure(stdout, stderr, boolFlag(fs, "json"), doc, err)
	}
	meta, err := api.HeadObject(ctx, cfg.Bucket(), cfg.StateKey(spec.Env), "")
	if err != nil {
		return exitcode.AWSf("read the state version after apply: %w", err)
	}
	record.StateVersionAfter = meta.VersionID
	if err := os.Remove(planPath); err != nil {
		return exitcode.AWSf("delete the applied plan %s: %v", planPath, err)
	}
	doc := successRunApplyDocument(spec.Env, manifest.Path, record, result)
	return reportRunApply(stdout, fs, doc, result.Tail)
}

// resolveRunInvocation loads the configuration, builds the bucket port and runs
// the guard over the invocation.
func resolveRunInvocation(ctx context.Context, fs *flag.FlagSet, stderr io.Writer) (*config.Config, *guard.RunSpec, awsapi.BucketAPI, error) {
	cfg, err := config.Load(resolveConfigPath(fs))
	if err != nil {
		return nil, nil, nil, err
	}
	api, err := newBucketAPI(ctx, cfg.Region)
	if err != nil {
		return nil, nil, nil, err
	}
	spec, err := guard.Resolve(ctx, guard.ResolveInput{
		EnvFlag:  flagString(fs, "env"),
		Environ:  os.Environ(),
		RepoRoot: flagString(fs, "repo"),
		Config:   cfg,
		Bucket:   api,
		Args:     fs.Args(),
		Stderr:   stderr,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return cfg, spec, api, nil
}

// buildRunner builds the tofu runner of one invocation with the child
// environment: the secret loader drops every inherited TF_VAR_* and adds the
// payload ones, then the fixed TF_* variables and the --extra-var values.
func buildRunner(ctx context.Context, cfg *config.Config, spec *guard.RunSpec, fs *flag.FlagSet) (*runner.Runner, error) {
	extra, err := flagExtraVars(fs)
	if err != nil {
		return nil, err
	}
	repo, err := hclrepo.Load(spec.RepoRoot, cfg.Repo.TFDir, cfg.Repo.TFVarsDir)
	if err != nil {
		return nil, err
	}
	base, err := runBaseEnv(ctx, cfg, spec.Env, repo.SensitiveVariables())
	if err != nil {
		return nil, err
	}
	return &runner.Runner{
		TofuPath:   tofuBinaryName,
		Exec:       newExec(),
		Dir:        spec.TfDir,
		Env:        runner.ChildEnv(base, spec.Env, extra),
		MinVersion: cfg.Repo.MinTofuVersion,
	}, nil
}

// configureRunWriters points the runner at the command streams in text mode
// and discards them in JSON mode so stdout stays one JSON document.
func configureRunWriters(run *runner.Runner, fs *flag.FlagSet, stdout, stderr io.Writer) {
	if boolFlag(fs, "json") {
		run.Stdout = io.Discard
		run.Stderr = io.Discard
		return
	}
	run.Stdout = stdout
	run.Stderr = stderr
}

// runDiagnostics parses the diagnostics of the combined captured streams.
func runDiagnostics(stdout, stderr []byte) []runner.Diagnostic {
	combined := make([]byte, 0, len(stdout)+len(stderr)+1)
	combined = append(combined, stdout...)
	combined = append(combined, '\n')
	combined = append(combined, stderr...)
	return runner.ParseDiagnostics(combined)
}

// newRunOutput turns the captured invocation streams into the JSON shape.
func newRunOutput(stdout, stderr []byte) runOutput {
	return runOutput{Stdout: string(stdout), Stderr: string(stderr)}
}

// successRunPlanDocument builds the successful run plan JSON document.
func successRunPlanDocument(env, planFile, hash string, result runner.PlanResult) runPlanDocument {
	return runPlanDocument{
		SchemaVersion: 1,
		Env:           env,
		OK:            true,
		PlanFile:      planFile,
		PlanSHA256:    hash,
		Add:           result.Summary.Add,
		Change:        result.Summary.Change,
		Destroy:       result.Summary.Destroy,
		Replace:       result.Summary.Replace,
		Destroyed:     nonNilStrings(result.Summary.Destroyed),
		Diagnostics:   runDiagnostics(result.Stdout, result.Stderr),
		Output:        newRunOutput(result.Stdout, result.Stderr),
	}
}

// failedRunPlanDocument builds the run plan JSON document of a failed tofu
// plan or show invocation.
func failedRunPlanDocument(env string, cause error, result runner.PlanResult) runPlanDocument {
	return runPlanDocument{
		SchemaVersion: 1,
		Env:           env,
		OK:            false,
		Error:         cause.Error(),
		Destroyed:     []string{},
		Diagnostics:   runDiagnostics(result.Stdout, result.Stderr),
		Output:        newRunOutput(result.Stdout, result.Stderr),
	}
}

// successRunApplyDocument builds the successful run apply JSON document.
func successRunApplyDocument(env, backupPath string, record *audit.Record, result runner.ApplyResult) runApplyDocument {
	return runApplyDocument{
		SchemaVersion:      1,
		Env:                env,
		OK:                 true,
		PlanSHA256:         record.PlanSHA256,
		Applied:            true,
		BackupPath:         backupPath,
		StateVersionBefore: record.StateVersionBefore,
		StateVersionAfter:  record.StateVersionAfter,
		Diagnostics:        runDiagnostics(result.Stdout, result.Stderr),
		Output:             newRunOutput(result.Stdout, result.Stderr),
	}
}

// failedRunApplyDocument builds the run apply JSON document of a failed tofu
// apply invocation, keeping the backup and state version already recorded.
func failedRunApplyDocument(env, backupPath string, record *audit.Record, cause error, result runner.ApplyResult) runApplyDocument {
	return runApplyDocument{
		SchemaVersion:      1,
		Env:                env,
		OK:                 false,
		Error:              cause.Error(),
		PlanSHA256:         record.PlanSHA256,
		BackupPath:         backupPath,
		StateVersionBefore: record.StateVersionBefore,
		Diagnostics:        runDiagnostics(result.Stdout, result.Stderr),
		Output:             newRunOutput(result.Stdout, result.Stderr),
	}
}

// reportRunFailure writes the failure JSON document under --json and returns a
// silent coded error so the CLI registry does not emit a second document. In
// text mode it returns cause unchanged for the registry to print.
func reportRunFailure(stdout, stderr io.Writer, jsonMode bool, doc any, cause error) error {
	if !jsonMode {
		return cause
	}
	if err := json.NewEncoder(stdout).Encode(doc); err != nil {
		return exitcode.AWSf("write the run failure document: %v", err)
	}
	writef(stderr, "%s: %v\n", programName, cause)
	return &exitcode.Error{Code: exitCodeOf(cause)}
}

// runBaseEnv returns the inherited environment without TF_VAR_* and with the
// TF_VAR_* of the secret payload. A configuration without a store keeps the
// inherited environment minus every TF_VAR_*.
func runBaseEnv(ctx context.Context, cfg *config.Config, env string, sensitive []string) ([]string, error) {
	if cfg.Secrets.Kind == vault.KindNone || cfg.Secrets.Kind == "" {
		return vault.BaseEnv(os.Environ()), nil
	}
	store, err := openSecretStore(ctx, cfg)
	if err != nil {
		return nil, err
	}
	loader := vault.Loader{Store: store, Env: env, Sensitive: sensitive}
	childEnv, err := loader.ChildEnv(ctx, os.Environ())
	if err != nil {
		return nil, loaderError(store, env, err)
	}
	return childEnv, nil
}

// flagExtraVars returns the parsed --extra-var map of the flag set.
func flagExtraVars(fs *flag.FlagSet) (map[string]string, error) {
	flagValue := fs.Lookup(runExtraVarFlag)
	if flagValue == nil {
		return map[string]string{}, nil
	}
	values, ok := flagValue.Value.(*runExtraVars)
	if !ok {
		return map[string]string{}, nil
	}
	extra := make(map[string]string, len(*values))
	for _, raw := range *values {
		key, value, _ := strings.Cut(raw, "=")
		if _, duplicate := extra[key]; duplicate {
			return nil, exitcode.Usagef("--%s %s is set twice", runExtraVarFlag, key)
		}
		extra[key] = value
	}
	return extra, nil
}

// verifyPlanFile requires --plan to name an existing regular file.
func verifyPlanFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return exitcode.Usagef("plan file %s is not readable: %v", path, err)
	}
	if !info.Mode().IsRegular() {
		return exitcode.Usagef("plan %s is not a regular file", path)
	}
	return nil
}

// verifyPlanRecord proves the plan hash was recorded by a successful run plan
// of the same environment among the last 200 audit records.
func verifyPlanRecord(writer *audit.Writer, env, path, hash string) error {
	records, err := writer.ReadLast(runAuditSearchLimit)
	if err != nil {
		return err
	}
	for index := len(records) - 1; index >= 0; index-- {
		record := records[index]
		if record.Command == runPlanCommandName && record.Env == env &&
			record.PlanSHA256 == hash && record.Result == runResultOK {
			return nil
		}
	}
	return exitcode.Usagef("plan %s does not match any recorded plan for env %s; re-run \"tofuops run plan\"", path, env)
}

// approveRunApply enforces the approval contract for a destructive plan: the
// environment is confirmed with --confirm or typed at a TTY, and a
// non-interactive run also needs TOFUOPS_ALLOW_DESTROY=1.
func approveRunApply(fs *flag.FlagSet, env string, stdout, stderr io.Writer) error {
	interactive := stdinIsTerminal()
	return state.Require(state.Approval{
		Resource:    env,
		Prompt:      fmt.Sprintf("Type %q to confirm applying a destructive plan: ", env),
		Stdin:       os.Stdin,
		Stdout:      approvalWriter(fs, stdout, stderr, interactive),
		Interactive: interactive,
		Confirmed:   flagString(fs, runConfirmFlag) == env,
	})
}

// fileSHA256 returns the lowercase hex SHA-256 of the file at path.
func fileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the plan path is the one --plan or run plan chose.
	if err != nil {
		return "", exitcode.AWSf("read plan file %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// finishRunAudit appends the one audit record of a run command. A plan that
// completed with a destroy finding (exit 3) is a successful plan, so its record
// keeps result ok and run apply can verify the plan hash.
func finishRunAudit(writer *audit.Writer, record audit.Record, start time.Time, runErr error) error {
	record.TS = time.Now().UTC().Format(time.RFC3339)
	record.Tool = "tofuops/" + version
	record.Result = runResultOK
	record.ExitCode = exitcode.OK
	if runErr != nil {
		record.Result = setupResultError
		record.ExitCode = exitCodeOf(runErr)
		if record.Command == runPlanCommandName && record.ExitCode == exitcode.Drift {
			record.Result = runResultOK
		}
	}
	record.DurationMS = time.Since(start).Milliseconds()
	if appendErr := writer.Append(record); appendErr != nil && runErr == nil {
		return appendErr
	}
	return runErr
}

// reportRunPlan prints the text report or the single JSON document.
func reportRunPlan(stdout io.Writer, fs *flag.FlagSet, doc runPlanDocument) error {
	if boolFlag(fs, "json") {
		if err := json.NewEncoder(stdout).Encode(doc); err != nil {
			return exitcode.AWSf("write the run plan document: %v", err)
		}
		return nil
	}
	writef(stdout, "plan: %d to add, %d to change, %d to destroy, %d to replace\n", doc.Add, doc.Change, doc.Destroy, doc.Replace)
	writef(stdout, "plan file: %s\n", doc.PlanFile)
	for _, address := range doc.Destroyed {
		writef(stdout, "destroyed: %s\n", address)
	}
	return nil
}

// reportRunApply prints the text report of an applied plan or the single JSON
// document. The text report names the last line tofu printed.
func reportRunApply(stdout io.Writer, fs *flag.FlagSet, doc runApplyDocument, tail string) error {
	if boolFlag(fs, "json") {
		if err := json.NewEncoder(stdout).Encode(doc); err != nil {
			return exitcode.AWSf("write the run apply document: %v", err)
		}
		return nil
	}
	if tail == "" {
		tail = runEmptyApplyOutput
	}
	writef(stdout, "apply complete: %s\n", tail)
	writef(stdout, "backup %s\n", doc.BackupPath)
	return nil
}

// nonNilStrings returns values, or an empty slice when values is nil, so a JSON
// document always carries an array.
func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
