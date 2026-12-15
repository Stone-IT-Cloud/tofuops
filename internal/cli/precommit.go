package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	fsys "io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/precommit"
)

const (
	precommitInstallCommandName  = "precommit install"
	precommitTemplateCommandName = "precommit template"
	precommitFileName            = ".pre-commit-config.yaml"
	precommitHookNotRequested    = "not_requested"
	precommitUpToDate            = "up to date"
)

// precommitInstallDocument is the JSON document printed by
// "precommit install --json".
type precommitInstallDocument struct {
	SchemaVersion int    `json:"schema_version"`
	Path          string `json:"path"`
	Action        string `json:"action"`
	HookInstall   string `json:"hook_install"`
	Check         bool   `json:"check"`
}

// precommitCommand groups the template installer and the template printer.
func precommitCommand() Command {
	return Command{
		Name:        "precommit",
		Description: "install and render the shared pre-commit configuration template",
		Subcommands: map[string]Command{
			"install":  precommitInstallCommand(),
			"template": precommitTemplateCommand(),
		},
	}
}

func precommitInstallCommand() Command {
	return Command{
		Name:        "install",
		Description: "write or compare the shared .pre-commit-config.yaml template",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet(precommitInstallCommandName, flag.ContinueOnError)
			fs.String("repo", ".", "path to the OpenTofu repository")
			fs.String("config", "", "path to tofuops.yaml to read repo.pre_commit.tflint_config")
			fs.Bool("check", false, "compare the file with the template and write nothing")
			fs.Bool("force", false, "back up and replace an existing drifted file")
			fs.Bool("with-linters", false, "add the optional yamllint and markdownlint repositories")
			fs.Bool("no-install-hook", false, "skip installing the git hook with pre-commit")
			fs.Bool("json", false, "emit one JSON document instead of text")
			return fs
		},
		Run: runPrecommitInstall,
	}
}

func precommitTemplateCommand() Command {
	return Command{
		Name:        "template",
		Description: "print the rendered .pre-commit-config.yaml template",
		NewFlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet(precommitTemplateCommandName, flag.ContinueOnError)
			fs.String("tflint-config", "", "tflint configuration path rendered into the terraform_tflint hook")
			fs.Bool("with-linters", false, "add the optional yamllint and markdownlint repositories")
			return fs
		},
		Run: runPrecommitTemplate,
	}
}

// runPrecommitInstall writes, compares or updates the template and installs
// the git hook unless --no-install-hook or --check was requested.
func runPrecommitInstall(_ context.Context, fs *flag.FlagSet, stdout, stderr io.Writer) error {
	if fs.NArg() > 0 {
		return exitcode.Usagef("%s takes no arguments, got %q", precommitInstallCommandName, fs.Arg(0))
	}
	repoPath := precommitRepoPath(fs)
	tflintConfig, err := precommitTFLintConfig(flagString(fs, "config"))
	if err != nil {
		return err
	}
	renderOpts := precommit.RenderOptions{
		TFLintConfig: tflintConfig,
		WithLinters:  boolFlag(fs, "with-linters"),
	}
	if boolFlag(fs, "check") {
		return runPrecommitCheck(fs, stdout, repoPath, renderOpts)
	}
	result, err := precommit.Install(repoPath, precommit.InstallOptions{
		TFLintConfig: renderOpts.TFLintConfig,
		WithLinters:  renderOpts.WithLinters,
		Force:        boolFlag(fs, "force"),
	})
	if err != nil {
		return err
	}
	hookResult, err := installPreCommitHook(fs, repoPath, stderr)
	if err != nil {
		return err
	}
	doc := precommitInstallDocument{
		SchemaVersion: 1,
		Path:          result.Path,
		Action:        result.Action,
		HookInstall:   hookResult,
	}
	if boolFlag(fs, "json") {
		return writePrecommitDocument(stdout, doc)
	}
	writef(stdout, "%s %s\n", doc.Action, doc.Path)
	return nil
}

// precommitRepoPath returns --repo, defaulting to the current directory.
func precommitRepoPath(fs *flag.FlagSet) string {
	repoPath := strings.TrimSpace(flagString(fs, "repo"))
	if repoPath == "" {
		return "."
	}
	return repoPath
}

// precommitTFLintConfig reads repo.pre_commit.tflint_config when --config is
// given; without it the template renders its default.
func precommitTFLintConfig(configPath string) (string, error) {
	configPath = strings.TrimSpace(configPath)
	if configPath == "" {
		return "", nil
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return "", err
	}
	return cfg.Repo.PreCommit.TFLintConfig, nil
}

// installPreCommitHook runs the pre-commit hook installer unless --no-install-hook
// or --check skips it, warning on stderr when the binary is absent.
func installPreCommitHook(fs *flag.FlagSet, repoPath string, stderr io.Writer) (string, error) {
	if boolFlag(fs, "no-install-hook") {
		return precommitHookNotRequested, nil
	}
	hookResult, err := precommit.InstallGitHook(repoPath)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(hookResult, "skipped") {
		writef(stderr, "warning: %s\n", hookResult)
	}
	return hookResult, nil
}

// runPrecommitCheck compares the repository file with the template without
// writing anything: equal exits 0 with "up to date", drift exits 1 naming the
// first missing hook or changed revision.
func runPrecommitCheck(fs *flag.FlagSet, stdout io.Writer, repoPath string, opts precommit.RenderOptions) error {
	rendered, err := precommit.Render(opts)
	if err != nil {
		return err
	}
	target := filepath.Join(repoPath, precommitFileName)
	existing, err := os.ReadFile(target) //nolint:gosec // the repository path is supplied by the operator.
	if err != nil {
		if errors.Is(err, fsys.ErrNotExist) {
			return exitcode.Findingsf("%s is missing; run `tofuops precommit install --repo .`", target)
		}
		return exitcode.AWSf("read %s: %v", target, err)
	}
	equal, diff := precommit.Compare(existing, rendered)
	if !equal {
		detail := precommit.DriftDetail(existing, rendered)
		return exitcode.Findingsf("%s differs from the pre-commit template: %s\n%s", target, detail, diff)
	}
	doc := precommitInstallDocument{
		SchemaVersion: 1,
		Path:          precommitFileName,
		Action:        "unchanged",
		HookInstall:   precommitHookNotRequested,
		Check:         true,
	}
	if boolFlag(fs, "json") {
		return writePrecommitDocument(stdout, doc)
	}
	writef(stdout, "%s\n", precommitUpToDate)
	return nil
}

// runPrecommitTemplate prints the rendered template to stdout and writes no file.
func runPrecommitTemplate(_ context.Context, fs *flag.FlagSet, stdout, _ io.Writer) error {
	if fs.NArg() > 0 {
		return exitcode.Usagef("%s takes no arguments, got %q", precommitTemplateCommandName, fs.Arg(0))
	}
	rendered, err := precommit.Render(precommit.RenderOptions{
		TFLintConfig: strings.TrimSpace(flagString(fs, "tflint-config")),
		WithLinters:  boolFlag(fs, "with-linters"),
	})
	if err != nil {
		return err
	}
	if _, err := stdout.Write(rendered); err != nil {
		return exitcode.AWSf("write the pre-commit template: %v", err)
	}
	return nil
}

func writePrecommitDocument(w io.Writer, doc precommitInstallDocument) error {
	if err := json.NewEncoder(w).Encode(doc); err != nil {
		return exitcode.AWSf("write the precommit document: %v", err)
	}
	return nil
}
