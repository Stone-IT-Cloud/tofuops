package precommit

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

const (
	preCommitFile    = ".pre-commit-config.yaml"
	preCommitBinary  = "pre-commit"
	backupSuffix     = ".bak"
	actionWritten    = "written"
	actionUnchanged  = "unchanged"
	actionUpdated    = "updated"
	hookInstalled    = "installed"
	hookNotRequested = "not_requested"
	hookSkipped      = "skipped (pre-commit not found on PATH)"
)

// InstallOptions configure one Install run.
type InstallOptions struct {
	// TFLintConfig overrides the rendered tflint configuration path.
	TFLintConfig string
	// WithLinters adds the optional yaml and markdown lint repositories.
	WithLinters bool
	// Force backs up and replaces an existing drifted file instead of failing.
	Force bool
}

// InstallResult reports what Install did to the repository.
type InstallResult struct {
	// Path is the repository-relative file name of the pre-commit configuration.
	Path string
	// Action is "written", "unchanged" or "updated".
	Action string
	// Diff is the unified diff of an updated file, empty otherwise.
	Diff string
}

// Status reports whether a repository carries the template and, when it does
// not match, a short description of the first drift found.
type Status struct {
	// Exists reports whether .pre-commit-config.yaml is present.
	Exists bool
	// Matches reports whether the existing file equals the rendered template.
	Matches bool
	// Detail names the first missing hook or changed revision when Matches is false.
	Detail string
}

// Install writes or compares .pre-commit-config.yaml in repoPath. A missing
// file is written, an equal file is left untouched, and a drifted file is
// refused unless opts.Force backs it up to <file>.bak first.
func Install(repoPath string, opts InstallOptions) (InstallResult, error) {
	rendered, err := Render(RenderOptions{TFLintConfig: opts.TFLintConfig, WithLinters: opts.WithLinters})
	if err != nil {
		return InstallResult{}, err
	}
	target := filepath.Join(repoPath, preCommitFile)
	existing, err := os.ReadFile(target) //nolint:gosec // the repository path is supplied by the operator.
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if writeErr := writeTemplateFile(target, rendered); writeErr != nil {
			return InstallResult{}, writeErr
		}
		return InstallResult{Path: preCommitFile, Action: actionWritten}, nil
	case err != nil:
		return InstallResult{}, exitcode.AWSf("read %s: %v", target, err)
	default:
		return reconcileTarget(target, existing, rendered, opts.Force)
	}
}

// reconcileTarget handles an existing target: it leaves equal content alone and
// either refuses or replaces drifted content.
func reconcileTarget(target string, existing, rendered []byte, force bool) (InstallResult, error) {
	equal, diff := Compare(existing, rendered)
	if equal {
		return InstallResult{Path: preCommitFile, Action: actionUnchanged}, nil
	}
	if !force {
		return InstallResult{}, exitcode.Usagef(
			"%s differs from the pre-commit template; run with --force to back it up and replace it:\n%s",
			target, diff)
	}
	if err := os.WriteFile(target+backupSuffix, existing, 0o600); err != nil { //nolint:gosec // backup beside the operator-supplied repository file.
		return InstallResult{}, exitcode.AWSf("write backup %s: %v", target+backupSuffix, err)
	}
	if err := writeTemplateFile(target, rendered); err != nil {
		return InstallResult{}, err
	}
	return InstallResult{Path: preCommitFile, Action: actionUpdated, Diff: diff}, nil
}

func writeTemplateFile(target string, content []byte) error {
	if err := os.WriteFile(target, content, 0o644); err != nil { //nolint:gosec // pre-commit config is a repository file.
		return exitcode.AWSf("write %s: %v", target, err)
	}
	return nil
}

// InstallGitHook installs the pre-commit and commit-msg git hooks through the
// pre-commit binary. A missing binary is reported as a skip without an error.
func InstallGitHook(repoPath string) (string, error) {
	if _, err := exec.LookPath(preCommitBinary); err != nil {
		return hookSkipped, nil
	}
	cmd := exec.Command(preCommitBinary, "install", "--hook-type", "pre-commit", "--hook-type", "commit-msg") //nolint:gosec // fixed binary and hook types.
	cmd.Dir = repoPath
	output, err := cmd.CombinedOutput()
	if err != nil {
		if detail := strings.TrimSpace(string(output)); detail != "" {
			return "", exitcode.AWSf("pre-commit install failed: %v: %s", err, detail)
		}
		return "", exitcode.AWSf("pre-commit install failed: %v", err)
	}
	return hookInstalled, nil
}

// CheckResult reports whether the repository carries .pre-commit-config.yaml
// and whether it matches the rendered template of cfg, using the configured
// tflint path and without the optional linters.
func CheckResult(repoPath string, cfg *config.Config) (exists, matches bool, err error) {
	status, err := CheckStatus(repoPath, cfg)
	if err != nil {
		return false, false, err
	}
	return status.Exists, status.Matches, nil
}

// CheckStatus is CheckResult plus the first drift detail when the file exists
// and differs, so check REPO-008 can name the missing hook or revision.
func CheckStatus(repoPath string, cfg *config.Config) (Status, error) {
	tflint := DefaultTFLintConfig
	if cfg != nil && cfg.Repo.PreCommit.TFLintConfig != "" {
		tflint = cfg.Repo.PreCommit.TFLintConfig
	}
	rendered, err := Render(RenderOptions{TFLintConfig: tflint})
	if err != nil {
		return Status{}, err
	}
	target := filepath.Join(repoPath, preCommitFile)
	existing, err := os.ReadFile(target) //nolint:gosec // the repository path is supplied by the operator.
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Status{}, nil
		}
		return Status{}, exitcode.AWSf("read %s: %v", target, err)
	}
	equal, _ := Compare(existing, rendered)
	status := Status{Exists: true, Matches: equal}
	if !equal {
		status.Detail = driftDetail(existing, rendered)
	}
	return status, nil
}
