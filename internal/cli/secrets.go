package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
	"github.com/Stone-IT-Cloud/tofuops/internal/vault"
)

// defaultConfigName is the configuration file a command reads when --config is
// not given, resolved inside --repo.
const defaultConfigName = "tofuops.yaml"

// newAWSClients builds the AWS ports a secrets command needs. Tests replace it
// with the in-memory fakes so no test resolves real AWS credentials.
var newAWSClients = func(ctx context.Context, region string) (vault.Clients, error) {
	return awsapi.New(ctx, region)
}

// secretsAuditMeta is what a secrets command knows about its operation, by name
// only: never a payload value.
type secretsAuditMeta struct {
	store   string
	entry   string
	keys    []string
	actions []string
}

// secretsAddDocument is the JSON document printed by "secrets add --json".
type secretsAddDocument struct {
	SchemaVersion int            `json:"schema_version"`
	Env           string         `json:"env"`
	Store         string         `json:"store"`
	Entry         string         `json:"entry"`
	DryRun        bool           `json:"dry_run"`
	Actions       []vault.Action `json:"actions"`
	Written       []string       `json:"written"`
	Verified      bool           `json:"verified"`
}

// secretsListDocument is the JSON document printed by "secrets list --json".
type secretsListDocument struct {
	SchemaVersion int      `json:"schema_version"`
	Env           string   `json:"env"`
	Store         string   `json:"store"`
	Entry         string   `json:"entry"`
	Keys          []string `json:"keys"`
}

func secretsCommand() Command {
	return Command{
		Name:        "secrets",
		Description: "manage the per-environment secret payload",
		Subcommands: map[string]Command{
			"add":  secretsAddCommand(),
			"list": secretsListCommand(),
		},
	}
}

func secretsAddCommand() Command {
	return Command{
		Name:        "add",
		Description: "write a secret payload to the configured store",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("secrets add", flag.ContinueOnError)
			fs.String("env", "", "environment name (required)")
			fs.String("from-file", "", "JSON file holding the payload")
			fs.Bool("stdin", false, "read the JSON payload from standard input")
			fs.Bool("merge", false, "merge the payload into the stored one (default)")
			fs.Bool("replace", false, "replace the whole stored payload and never read it")
			fs.String("config", "", "path to tofuops.yaml; defaults to <repo>/tofuops.yaml")
			fs.String("repo", ".", "path to the OpenTofu repository")
			fs.Bool("allow-unknown", false, "accept keys that are not sensitive variables")
			fs.Bool("dry-run", false, "report the actions and write nothing")
			fs.Bool("json", false, "emit one JSON document instead of text")
			return fs
		},
		Run: runSecretsAdd,
	}
}

func secretsListCommand() Command {
	return Command{
		Name:        "list",
		Description: "print the key names stored for an environment",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("secrets list", flag.ContinueOnError)
			fs.String("env", "", "environment name (required)")
			fs.String("config", "", "path to tofuops.yaml; defaults to tofuops.yaml")
			fs.Bool("json", false, "emit one JSON document instead of text")
			return fs
		},
		Run: runSecretsList,
	}
}

func runSecretsAdd(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	writer, err := commandAuditWriter(fs, stdout, stderr)
	if err != nil {
		return err
	}
	start := time.Now()
	meta, runErr := addSecrets(ctx, fs, stdout)
	return finishSecretsAudit(writer, "secrets add", flagString(fs, "env"), meta, start, runErr)
}

func runSecretsList(ctx context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	writer, err := commandAuditWriter(fs, stdout, stderr)
	if err != nil {
		return err
	}
	start := time.Now()
	meta, runErr := listSecrets(ctx, fs, stdout)
	return finishSecretsAudit(writer, "secrets list", flagString(fs, "env"), meta, start, runErr)
}

// addSecrets parses the payload, validates it against the repository and writes
// it, or under --dry-run reports the actions a merge would take.
func addSecrets(ctx context.Context, fs *flag.FlagSet, stdout io.Writer) (secretsAuditMeta, error) {
	env := strings.TrimSpace(flagString(fs, "env"))
	if err := validateEnvName("secrets add", env); err != nil {
		return secretsAuditMeta{}, err
	}
	replace, err := addWriteMode(fs)
	if err != nil {
		return secretsAuditMeta{}, err
	}
	payload, err := addPayload(fs)
	if err != nil {
		return secretsAuditMeta{}, err
	}
	configPath := resolveConfigPath(fs)
	cfg, err := loadSecretsConfig(configPath, env)
	if err != nil {
		return secretsAuditMeta{}, err
	}
	payload, err = validatePayloadKeys(payload, cfg, flagString(fs, "repo"), boolFlag(fs, "allow-unknown"))
	if err != nil {
		return secretsAuditMeta{}, err
	}
	store, err := openSecretStore(ctx, cfg)
	if err != nil {
		return secretsAuditMeta{}, err
	}
	meta := secretsAuditMeta{store: store.Kind(), entry: store.Entry(env)}
	dryRun := boolFlag(fs, "dry-run")
	result, err := writeOrPreview(ctx, store, env, payload, replace, dryRun)
	if err != nil {
		return meta, addWriteError(store, env, replace, err)
	}
	meta.keys = result.Written
	meta.actions = actionStrings(result.Actions)
	if err := reportSecretsAdd(stdout, fs, env, meta, dryRun, result); err != nil {
		return meta, err
	}
	return meta, nil
}

// listSecrets prints the key names of the environment. It never reads a value
// for display.
func listSecrets(ctx context.Context, fs *flag.FlagSet, stdout io.Writer) (secretsAuditMeta, error) {
	env := strings.TrimSpace(flagString(fs, "env"))
	if err := validateEnvName("secrets list", env); err != nil {
		return secretsAuditMeta{}, err
	}
	configPath := resolveConfigPath(fs)
	cfg, err := loadSecretsConfig(configPath, env)
	if err != nil {
		return secretsAuditMeta{}, err
	}
	store, err := openSecretStore(ctx, cfg)
	if err != nil {
		return secretsAuditMeta{}, err
	}
	meta := secretsAuditMeta{store: store.Kind(), entry: store.Entry(env)}
	keys, err := store.List(ctx, env)
	if err != nil {
		if errors.Is(err, vault.ErrReadForbidden) {
			return meta, exitcode.AWSf("cannot list the keys of %s %s: read permission is missing; the credentials can write but not read", store.Kind(), meta.entry)
		}
		return meta, err
	}
	if keys == nil {
		keys = []string{}
	}
	meta.keys = keys
	if boolFlag(fs, "json") {
		doc := secretsListDocument{SchemaVersion: 1, Env: env, Store: meta.store, Entry: meta.entry, Keys: keys}
		if err := json.NewEncoder(stdout).Encode(doc); err != nil {
			return meta, exitcode.AWSf("write the secrets list document: %v", err)
		}
		return meta, nil
	}
	writef(stdout, "store=%s entry=%s keys=%s\n", meta.store, meta.entry, strings.Join(keys, ","))
	return meta, nil
}

// finishSecretsAudit appends the one record of a secrets command. A failing
// append is reported only when the command itself succeeded.
func finishSecretsAudit(writer *audit.Writer, command, env string, meta secretsAuditMeta, start time.Time, runErr error) error {
	record := audit.Record{
		TS:         time.Now().UTC().Format(time.RFC3339),
		Tool:       "tofuops/" + version,
		Command:    command,
		Env:        strings.TrimSpace(env),
		Store:      meta.store,
		Entry:      meta.entry,
		Keys:       meta.keys,
		Actions:    meta.actions,
		Result:     "ok",
		ExitCode:   exitcode.OK,
		DurationMS: time.Since(start).Milliseconds(),
	}
	if runErr != nil {
		record.Result = "error"
		record.ExitCode = exitCodeOf(runErr)
	}
	if appendErr := writer.Append(record); appendErr != nil && runErr == nil {
		return appendErr
	}
	return runErr
}

// exitCodeOf maps an error to the process exit code the registry returns for it.
func exitCodeOf(err error) int {
	if err == nil {
		return exitcode.OK
	}
	var coded *exitcode.Error
	if errors.As(err, &coded) {
		return coded.Code
	}
	return exitcode.Usage
}

// addWriteMode resolves the write mode: merge is the default and replace skips
// the read, so the two are mutually exclusive.
func addWriteMode(fs *flag.FlagSet) (bool, error) {
	replace := boolFlag(fs, "replace")
	if boolFlag(fs, "merge") && replace {
		return false, exitcode.Usagef("--merge and --replace are mutually exclusive")
	}
	return replace, nil
}

// addPayload reads the payload from the one input flag the operator chose.
func addPayload(fs *flag.FlagSet) (vault.Payload, error) {
	fromFile := flagString(fs, "from-file")
	fromStdin := boolFlag(fs, "stdin")
	if (fromFile != "") == fromStdin {
		return nil, exitcode.Usagef("secrets add requires exactly one of --from-file and --stdin")
	}
	data, err := readPayloadInput(fromFile, fromStdin)
	if err != nil {
		return nil, err
	}
	return vault.ParseJSON(data)
}

func readPayloadInput(path string, fromStdin bool) ([]byte, error) {
	if fromStdin {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return nil, exitcode.AWSf("read the payload from standard input: %v", err)
		}
		return data, nil
	}
	data, err := os.ReadFile(path) //nolint:gosec // the payload path is chosen by the operator.
	if err != nil {
		return nil, exitcode.AWSf("read payload %s: %v", path, err)
	}
	return data, nil
}

// validatePayloadKeys canonicalizes keys to the sensitive variables of the
// repository and checks every key against them, so a typo cannot write a
// variable OpenTofu never reads.
func validatePayloadKeys(payload vault.Payload, cfg *config.Config, repoRoot string, allowUnknown bool) (vault.Payload, error) {
	repo, err := hclrepo.Load(repoRoot, cfg.Repo.TFDir, cfg.Repo.TFVarsDir)
	if err != nil {
		return nil, err
	}
	sensitive := repo.SensitiveVariables()
	canonical, err := vault.CanonicalizeKeys(payload, sensitive)
	if err != nil {
		return nil, err
	}
	if _, err := vault.ValidateKeys(canonical, sensitive, allowUnknown); err != nil {
		return nil, err
	}
	return canonical, nil
}

// writeOrPreview writes the payload, or under --dry-run only reports the actions
// a merge would take. A dry-run merge needs the same read as a real merge.
func writeOrPreview(ctx context.Context, store vault.Store, env string, payload vault.Payload, replace, dryRun bool) (vault.WriteResult, error) {
	if !dryRun {
		return store.Write(ctx, env, payload, replace)
	}
	if replace || store.Kind() == vault.KindGitHub {
		return vault.WriteResult{Actions: []vault.Action{}, Written: []string{}}, nil
	}
	current, err := store.Read(ctx, env)
	if err != nil && !errors.Is(err, vault.ErrStoreNotFound) {
		return vault.WriteResult{}, err
	}
	_, actions := vault.Merge(current, payload)
	return vault.WriteResult{Actions: actions, Written: []string{}}, nil
}

// addWriteError replaces a bare read refusal with the exact message a write-only
// operator needs: rotate with --replace and the full payload.
func addWriteError(store vault.Store, env string, replace bool, err error) error {
	if !replace && errors.Is(err, vault.ErrReadForbidden) {
		return exitcode.Usagef("cannot read the current payload for %s: %s; re-run with --replace and the full payload to rotate without read permission", store.Kind(), env)
	}
	return err
}

// actionStrings renders actions for the audit record as "<kind> <key>".
func actionStrings(actions []vault.Action) []string {
	if len(actions) == 0 {
		return nil
	}
	out := make([]string, 0, len(actions))
	for _, action := range actions {
		out = append(out, action.Kind+" "+action.Key)
	}
	return out
}

// reportSecretsAdd prints the header, then one line per action, or one "written"
// line per key when no action was computed. No value ever reaches stdout.
func reportSecretsAdd(stdout io.Writer, fs *flag.FlagSet, env string, meta secretsAuditMeta, dryRun bool, result vault.WriteResult) error {
	actions := result.Actions
	if actions == nil {
		actions = []vault.Action{}
	}
	written := result.Written
	if written == nil || dryRun {
		written = []string{}
	}
	if boolFlag(fs, "json") {
		doc := secretsAddDocument{
			SchemaVersion: 1,
			Env:           env,
			Store:         meta.store,
			Entry:         meta.entry,
			DryRun:        dryRun,
			Actions:       actions,
			Written:       written,
			Verified:      result.Verified,
		}
		if err := json.NewEncoder(stdout).Encode(doc); err != nil {
			return exitcode.AWSf("write the secrets add document: %v", err)
		}
		return nil
	}
	writef(stdout, "store=%s entry=%s env=%s\n", meta.store, meta.entry, env)
	for _, action := range actions {
		writef(stdout, "%s %s\n", action.Kind, action.Key)
	}
	if len(actions) == 0 {
		for _, key := range written {
			writef(stdout, "written %s\n", key)
		}
	}
	return nil
}

// resolveConfigPath returns --config, else tofuops.yaml inside --repo when the
// command has that flag, else tofuops.yaml in the working directory.
func resolveConfigPath(fs *flag.FlagSet) string {
	if path := flagString(fs, "config"); path != "" {
		return path
	}
	if repo := flagString(fs, "repo"); repo != "" {
		return filepath.Join(repo, defaultConfigName)
	}
	return defaultConfigName
}

// loadSecretsConfig loads the configuration and checks the store kind and the
// environment, so every secrets command reports the same message for the same
// mistake.
func loadSecretsConfig(path, env string) (*config.Config, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(cfg.Envs(), env) {
		return nil, exitcode.Usagef("environment %q is not configured in %s (configured: %s)", env, path, strings.Join(cfg.Envs(), ", "))
	}
	if cfg.Secrets.Kind == vault.KindNone {
		return nil, exitcode.Usagef("%s: secrets.kind is none; set secrets.kind to ssm, sm or github", path)
	}
	return cfg, nil
}

// openSecretStore builds the configured store. GitHub needs no AWS client, so
// the credential chain is never resolved for it.
func openSecretStore(ctx context.Context, cfg *config.Config) (vault.Store, error) {
	var clients vault.Clients
	if cfg.Secrets.Kind != vault.KindGitHub {
		var err error
		if clients, err = newAWSClients(ctx, cfg.Region); err != nil {
			return nil, err
		}
	}
	return vault.NewStore(cfg, clients, nil)
}
