package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/state"
)

// stateListSubcommand is the subcommand name shared by the state group map and
// command definition, so goconst keeps one literal per package name.
const stateListSubcommand = "list"

// newBucketAPI builds the S3 port of the state and lock commands. Tests replace
// it with the in-memory fake so no test resolves real AWS credentials.
var newBucketAPI = func(ctx context.Context, region string) (awsapi.BucketAPI, error) {
	clients, err := awsapi.New(ctx, region)
	if err != nil {
		return nil, err
	}
	return clients.Bucket(), nil
}

// stdinIsTerminal reports whether standard input is an interactive terminal.
var stdinIsTerminal = func() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// stateBackupDocument is the JSON document printed by "state backup --json".
type stateBackupDocument struct {
	SchemaVersion int    `json:"schema_version"`
	Env           string `json:"env"`
	Bucket        string `json:"bucket"`
	Key           string `json:"key"`
	VersionID     string `json:"version_id"`
	SHA256        string `json:"sha256"`
	Size          int64  `json:"size"`
	Path          string `json:"path"`
	Pruned        int    `json:"pruned"`
}

// stateListVersion is one version entry of "state list --json".
type stateListVersion struct {
	VersionID    string `json:"version_id"`
	LastModified string `json:"last_modified"`
	Size         int64  `json:"size"`
	Latest       bool   `json:"latest"`
	DeleteMarker bool   `json:"delete_marker"`
}

// stateListDocument is the JSON document printed by "state list --json".
type stateListDocument struct {
	SchemaVersion int                `json:"schema_version"`
	Env           string             `json:"env"`
	Key           string             `json:"key"`
	Versions      []stateListVersion `json:"versions"`
}

// stateRestoreDocument is the JSON document printed by "state restore --json".
type stateRestoreDocument struct {
	SchemaVersion int    `json:"schema_version"`
	Env           string `json:"env"`
	FromVersionID string `json:"from_version_id"`
	NewVersionID  string `json:"new_version_id"`
	BackupPath    string `json:"backup_path"`
	SHA256        string `json:"sha256"`
}

func stateCommand() Command {
	return Command{
		Name:        "state",
		Description: "back up, list and restore OpenTofu state versions with a fail-closed backup",
		Subcommands: map[string]Command{
			"backup":            stateBackupCommand(),
			stateListSubcommand: stateListCommand(),
			"restore":           stateRestoreCommand(),
		},
	}
}

func stateBackupCommand() Command {
	return Command{
		Name:        "backup",
		Description: "download the current state with a manifest and update latest.json",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("state backup", flag.ContinueOnError)
			fs.String("env", "", "environment name (required)")
			fs.String("config", "", "path to tofuops.yaml; defaults to tofuops.yaml")
			fs.Bool("json", false, "emit one JSON document instead of text")
			return fs
		},
		Run: runStateBackup,
	}
}

func stateListCommand() Command {
	return Command{
		Name:        stateListSubcommand,
		Description: "list the stored versions of a state object, newest first",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("state list", flag.ContinueOnError)
			fs.String("env", "", "environment name (required)")
			fs.String("config", "", "path to tofuops.yaml; defaults to tofuops.yaml")
			fs.Bool("json", false, "emit one JSON document instead of text")
			return fs
		},
		Run: runStateList,
	}
}

func stateRestoreCommand() Command {
	return Command{
		Name:        "restore",
		Description: "restore a previous state version as a new version after a backup",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("state restore", flag.ContinueOnError)
			fs.String("env", "", "environment name (required)")
			fs.String("config", "", "path to tofuops.yaml; defaults to tofuops.yaml")
			fs.String("version-id", "", "version ID to restore (required)")
			fs.String("confirm", "", "confirm with the environment name")
			fs.Bool("json", false, "emit one JSON document instead of text")
			return fs
		},
		Run: runStateRestore,
	}
}

func runStateBackup(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	writer, err := commandAuditWriter(fs, stdout, stderr)
	if err != nil {
		return err
	}
	start := time.Now()
	record := audit.Record{Command: "state backup"}
	runErr := executeStateBackup(ctx, fs, stdout, &record)
	return finishStateAudit(writer, record, start, runErr)
}

func runStateList(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	writer, err := commandAuditWriter(fs, stdout, stderr)
	if err != nil {
		return err
	}
	start := time.Now()
	record := audit.Record{Command: "state list"}
	runErr := executeStateList(ctx, fs, stdout, &record)
	return finishStateAudit(writer, record, start, runErr)
}

func runStateRestore(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	writer, err := commandAuditWriter(fs, stdout, stderr)
	if err != nil {
		return err
	}
	start := time.Now()
	record := audit.Record{Command: "state restore"}
	runErr := executeStateRestore(ctx, fs, stdout, stderr, &record)
	return finishStateAudit(writer, record, start, runErr)
}

// executeStateBackup loads the config, downloads the current state and prints
// the backup report. The audit record is filled as soon as the config is known.
func executeStateBackup(ctx context.Context, fs *flag.FlagSet, stdout io.Writer, record *audit.Record) error {
	cfg, env, err := loadStateConfig(fs, "state backup")
	if err != nil {
		return err
	}
	fillStateAuditRecord(record, cfg, env)
	api, err := newBucketAPI(ctx, cfg.Region)
	if err != nil {
		return err
	}
	retention := state.Retention{KeepLast: cfg.Backups.KeepLast, MaxAgeDays: cfg.Backups.MaxAgeDays}
	manifest, pruned, err := state.BackupState(ctx, api, cfg.Bucket(), cfg.StateKey(env), env, cfg.Project, retention)
	if err != nil {
		return err
	}
	return reportStateBackup(stdout, fs, env, manifest, pruned)
}

// executeStateList lists the state versions and prints the report.
func executeStateList(ctx context.Context, fs *flag.FlagSet, stdout io.Writer, record *audit.Record) error {
	cfg, env, err := loadStateConfig(fs, "state list")
	if err != nil {
		return err
	}
	fillStateAuditRecord(record, cfg, env)
	api, err := newBucketAPI(ctx, cfg.Region)
	if err != nil {
		return err
	}
	key := cfg.StateKey(env)
	versions, err := state.List(ctx, api, cfg.Bucket(), key)
	if err != nil {
		return err
	}
	return reportStateList(stdout, fs, env, key, versions)
}

// executeStateRestore validates the approval before building the client, then
// restores the requested version and records the before/after version IDs.
func executeStateRestore(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer, record *audit.Record) error {
	cfg, env, err := loadStateConfig(fs, "state restore")
	if err != nil {
		return err
	}
	fillStateAuditRecord(record, cfg, env)
	versionID := strings.TrimSpace(flagString(fs, "version-id"))
	if versionID == "" {
		return exitcode.Usagef("state restore requires --version-id")
	}
	interactive := stdinIsTerminal()
	approval := state.Approval{
		Resource:    env,
		Prompt:      fmt.Sprintf("Type %q to confirm restoring %s: ", env, cfg.StateKey(env)),
		Stdin:       os.Stdin,
		Stdout:      approvalWriter(fs, stdout, stderr, interactive),
		Interactive: interactive,
		Confirmed:   flagString(fs, "confirm") == env,
	}
	if !interactive {
		if approvalErr := state.Require(approval); approvalErr != nil {
			return approvalErr
		}
	}
	api, err := newBucketAPI(ctx, cfg.Region)
	if err != nil {
		return err
	}
	result, err := state.Restore(ctx, api, cfg.Bucket(), cfg.StateKey(env), env, cfg.Project, versionID, approval)
	if err != nil {
		return err
	}
	record.StateVersionBefore = result.PreviousVersionID
	record.StateVersionAfter = result.NewVersionID
	return reportStateRestore(stdout, fs, env, cfg.StateKey(env), result)
}

// loadStateConfig loads tofuops.yaml and validates the required, configured
// --env value.
func loadStateConfig(fs *flag.FlagSet, command string) (*config.Config, string, error) {
	env := strings.TrimSpace(flagString(fs, "env"))
	if err := validateEnvName(command, env); err != nil {
		return nil, "", err
	}
	configPath := resolveConfigPath(fs)
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, "", err
	}
	if !slices.Contains(cfg.Envs(), env) {
		return nil, "", exitcode.Usagef("environment %q is not configured in %s (configured: %s)", env, configPath, strings.Join(cfg.Envs(), ", "))
	}
	return cfg, env, nil
}

// fillStateAuditRecord copies the configuration identity into the audit record.
func fillStateAuditRecord(record *audit.Record, cfg *config.Config, env string) {
	record.Env = env
	record.Project = cfg.Project
	record.Bucket = cfg.Bucket()
	record.Region = cfg.Region
}

// finishStateAudit appends the one record of a state or lock command. A failing
// append is reported only when the command itself succeeded.
func finishStateAudit(writer *audit.Writer, record audit.Record, start time.Time, runErr error) error {
	record.TS = time.Now().UTC().Format(time.RFC3339)
	record.Tool = "tofuops/" + version
	record.Result = "ok"
	record.ExitCode = exitcode.OK
	if runErr != nil {
		record.Result = setupResultError
		record.ExitCode = exitCodeOf(runErr)
	}
	record.DurationMS = time.Since(start).Milliseconds()
	if appendErr := writer.Append(record); appendErr != nil && runErr == nil {
		return appendErr
	}
	return runErr
}

// approvalWriter picks where interactive prompts and lock bodies go: stdout in
// text mode, stderr for an interactive JSON run, and discarded otherwise so
// --json stdout stays one document.
func approvalWriter(fs *flag.FlagSet, stdout, stderr io.Writer, interactive bool) io.Writer {
	if !boolFlag(fs, "json") {
		return stdout
	}
	if interactive {
		return stderr
	}
	return io.Discard
}

// reportStateBackup prints the text line or the single JSON document.
func reportStateBackup(stdout io.Writer, fs *flag.FlagSet, env string, manifest state.Manifest, pruned int) error {
	if boolFlag(fs, "json") {
		doc := stateBackupDocument{
			SchemaVersion: 1,
			Env:           env,
			Bucket:        manifest.Bucket,
			Key:           manifest.Key,
			VersionID:     manifest.VersionID,
			SHA256:        manifest.SHA256,
			Size:          manifest.Size,
			Path:          manifest.Path,
			Pruned:        pruned,
		}
		if err := json.NewEncoder(stdout).Encode(doc); err != nil {
			return exitcode.AWSf("write the state backup document: %v", err)
		}
		return nil
	}
	writef(stdout, "backup %s version=%s sha256=%s size=%d\n", manifest.Path, manifest.VersionID, manifest.SHA256, manifest.Size)
	writef(stdout, "pruned %d backups\n", pruned)
	return nil
}

// reportStateList prints the text table or the single JSON document.
func reportStateList(stdout io.Writer, fs *flag.FlagSet, env, key string, versions []awsapi.ObjectVersion) error {
	entries := make([]stateListVersion, 0, len(versions))
	for _, version := range versions {
		entries = append(entries, stateListVersion{
			VersionID:    version.VersionID,
			LastModified: formatStateTime(version.LastModified),
			Size:         version.Size,
			Latest:       version.IsLatest,
			DeleteMarker: version.DeleteMarker,
		})
	}
	if boolFlag(fs, "json") {
		doc := stateListDocument{SchemaVersion: 1, Env: env, Key: key, Versions: entries}
		if err := json.NewEncoder(stdout).Encode(doc); err != nil {
			return exitcode.AWSf("write the state list document: %v", err)
		}
		return nil
	}
	writef(stdout, "VERSION_ID  LAST_MODIFIED  SIZE  LATEST\n")
	for _, entry := range entries {
		writef(stdout, "%s  %s  %d  %t\n", entry.VersionID, entry.LastModified, entry.Size, entry.Latest)
	}
	return nil
}

// formatStateTime renders a version timestamp as UTC RFC3339, or empty when
// absent.
func formatStateTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

// reportStateRestore prints the text line or the single JSON document.
func reportStateRestore(stdout io.Writer, fs *flag.FlagSet, env, key string, result state.RestoreResult) error {
	if boolFlag(fs, "json") {
		doc := stateRestoreDocument{
			SchemaVersion: 1,
			Env:           env,
			FromVersionID: result.FromVersionID,
			NewVersionID:  result.NewVersionID,
			BackupPath:    result.Path,
			SHA256:        result.SHA256,
		}
		if err := json.NewEncoder(stdout).Encode(doc); err != nil {
			return exitcode.AWSf("write the state restore document: %v", err)
		}
		return nil
	}
	writef(stdout, "restored %s from %s to new version %s (backup %s)\n",
		key, result.FromVersionID, result.NewVersionID, result.Path)
	return nil
}
