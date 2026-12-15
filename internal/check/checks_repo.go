package check

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
	"github.com/Stone-IT-Cloud/tofuops/internal/precommit"
)

// repoRoot returns the repository root recorded on env.
func repoRoot(env *Env) string {
	if env.RepoRoot != "" {
		return env.RepoRoot
	}
	if env.Repo != nil {
		return env.Repo.Root
	}
	return ""
}

// repoResource names a file of the repository in a finding.
func repoResource(env *Env, parts ...string) string {
	return filepath.ToSlash(filepath.Join(append([]string{env.Cfg.Repo.TFDir}, parts...)...))
}

// checkRepoBackend compares the declared backend block with tofuops.yaml.
func checkRepoBackend(_ context.Context, env *Env, check Check) *Finding {
	if env.Repo == nil {
		return nil
	}
	cfg := env.Cfg
	declared := env.Repo.Backend
	resource := repoResource(env, sourceName(declared.SourceFile))
	switch {
	case !declared.Found:
		return failure(check, resource, "no backend block", `backend "s3" matching tofuops.yaml`)
	case declared.Remote:
		return failure(check, resource, "remote/cloud backend", `backend "s3" matching tofuops.yaml`)
	case declared.Bucket != cfg.Bucket():
		return failure(check, resource, "bucket="+declared.Bucket, "bucket="+cfg.Bucket())
	case declared.WorkspaceKeyPrefix != cfg.State.Prefix:
		return failure(check, resource, "workspace_key_prefix="+declared.WorkspaceKeyPrefix,
			"workspace_key_prefix="+cfg.State.Prefix)
	case declared.UseLockfile != (cfg.Lock.Mode == "s3"):
		return failure(check, resource, fmt.Sprintf("use_lockfile=%t", declared.UseLockfile),
			fmt.Sprintf("use_lockfile=%t", cfg.Lock.Mode == "s3"))
	case !declared.Encrypt:
		return failure(check, resource, "encrypt=false", "encrypt=true")
	default:
		return nil
	}
}

// sourceName defaults the backend source file name.
func sourceName(name string) string {
	if name == "" {
		return "state.tf"
	}
	return name
}

// checkRepoRequiredVersion verifies the running tofu satisfies required_version.
func checkRepoRequiredVersion(_ context.Context, env *Env, check Check) *Finding {
	if env.Repo == nil || env.Repo.RequiredVersion == "" || env.TofuVersion == "" {
		return nil
	}
	constraint := env.Repo.RequiredVersion
	satisfied, err := hclrepo.OpenTofuSatisfiable(constraint, env.TofuVersion)
	if err != nil || satisfied {
		return nil
	}
	return failureFix(check, "tofu", "required_version "+constraint+" not satisfied by tofu "+env.TofuVersion,
		"tofu "+env.TofuVersion+" satisfies "+constraint,
		"set `required_version` in `tf/providers.tf` to a range satisfied by tofu "+env.TofuVersion)
}

// checkRepoLockfile requires registry.opentofu.org provider hashes.
func checkRepoLockfile(_ context.Context, env *Env, check Check) *Finding {
	if env.Repo == nil || slices.Contains(env.Repo.LockHosts, "registry.opentofu.org") {
		return nil
	}
	observed := "lock file missing or has no provider blocks"
	if len(env.Repo.LockHosts) > 0 {
		observed = "provider hosts=" + strings.Join(env.Repo.LockHosts, ", ")
	}
	return failure(check, ".terraform.lock.hcl", observed, "provider hashes from registry.opentofu.org")
}

// checkRepoGitignore requires the three state/plan/tfvars patterns, literally
// or scoped to the configured tf_dir.
func checkRepoGitignore(_ context.Context, env *Env, check Check) *Finding {
	if env.Repo == nil {
		return nil
	}
	required := []string{"*.tfstate", "*.tfplan", "*.auto.tfvars"}
	var missing []string
	for _, pattern := range required {
		if !gitignoreCovers(env.Repo.Gitignore, env.Cfg.Repo.TFDir, pattern) {
			missing = append(missing, pattern)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return failure(check, ".gitignore", "missing patterns: "+strings.Join(missing, ", "),
		"ignores "+strings.Join(required, ", "))
}

// gitignoreCovers reports whether the patterns include the required pattern
// literally or scoped to tfDir.
func gitignoreCovers(patterns []string, tfDir, pattern string) bool {
	if slices.Contains(patterns, pattern) {
		return true
	}
	return slices.Contains(patterns, filepath.ToSlash(filepath.Join(tfDir, pattern)))
}

// repoTfvarsIssue is one env whose tfvars file is missing or mismatched.
type repoTfvarsIssue struct {
	resource string
	detail   string
}

// checkRepoTfvars verifies envs/<env>.tfvars exists and matches the env.
func checkRepoTfvars(_ context.Context, env *Env, check Check) *Finding {
	if env.Repo == nil {
		return nil
	}
	var issues []repoTfvarsIssue
	for _, name := range scopedEnvs(env.Cfg, env.Env) {
		if issue := tfvarsIssue(env, name); issue != nil {
			issues = append(issues, *issue)
		}
	}
	if len(issues) == 0 {
		return nil
	}
	if len(issues) == 1 {
		return failure(check, issues[0].resource, issues[0].detail, "exists with stack = the env name")
	}
	details := make([]string, 0, len(issues))
	for _, issue := range issues {
		details = append(details, issue.detail)
	}
	return failure(check, "tf/envs", strings.Join(details, "; "), "exists with stack = the env name")
}

// tfvarsIssue checks one env tfvars file and returns its problem, if any.
func tfvarsIssue(env *Env, name string) *repoTfvarsIssue {
	tfvars, err := env.Repo.Tfvars(name)
	resource := filepath.ToSlash(filepath.Join(env.Cfg.Repo.TFDir, env.Cfg.Repo.TFVarsDir, name+".tfvars"))
	if err != nil {
		return &repoTfvarsIssue{resource: resource, detail: name + ": " + err.Error()}
	}
	if !tfvars.Exists {
		return &repoTfvarsIssue{resource: resource, detail: name + ": missing"}
	}
	if tfvars.StackValue != "" && tfvars.StackValue != name {
		return &repoTfvarsIssue{resource: resource,
			detail: fmt.Sprintf("%s: stack=%q, want %q", name, tfvars.StackValue, name)}
	}
	return nil
}

// checkRepoTofuVersion requires a tofu binary that satisfies min_tofu_version.
func checkRepoTofuVersion(_ context.Context, env *Env, check Check) *Finding {
	minimum := env.Cfg.Repo.MinTofuVersion
	if env.TofuVersion == "" {
		return failure(check, "tofu", "tofu binary missing or not runnable", "tofu >= "+minimum)
	}
	satisfied, err := hclrepo.OpenTofuSatisfiable(">="+minimum, env.TofuVersion)
	if err != nil {
		return failure(check, "tofu", "tofu version "+env.TofuVersion+" is not valid", "tofu >= "+minimum)
	}
	if !satisfied {
		return failure(check, "tofu", "tofu "+env.TofuVersion, "tofu >= "+minimum)
	}
	return nil
}

// checkRepoStalePlans warns about plan files older than 24 hours.
func checkRepoStalePlans(_ context.Context, env *Env, check Check) *Finding {
	root := repoRoot(env)
	if root == "" {
		return nil
	}
	dir := filepath.Join(root, ".tofuops", "plans")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return failure(check, filepath.ToSlash(dir), "cannot read plans directory: "+err.Error(),
			"no plan file older than 24h")
	}
	stale := stalePlanFiles(dir, entries)
	if len(stale) == 0 {
		return nil
	}
	return failure(check, stale[0], "plan older than 24h: "+strings.Join(stale, ", "),
		"no plan file older than 24h")
}

// stalePlanFiles returns the plan files older than 24 hours.
func stalePlanFiles(dir string, entries []fs.DirEntry) []string {
	var stale []string
	now := time.Now()
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) > 24*time.Hour {
			stale = append(stale, filepath.ToSlash(filepath.Join(dir, entry.Name())))
		}
	}
	return stale
}

// checkRepoPreCommit compares .pre-commit-config.yaml with the embedded template.
func checkRepoPreCommit(_ context.Context, env *Env, check Check) *Finding {
	root := repoRoot(env)
	if root == "" {
		return nil
	}
	status, err := precommit.CheckStatus(root, env.Cfg)
	if err != nil {
		return failure(check, ".pre-commit-config.yaml", err.Error(),
			"matches the embedded pre-commit template")
	}
	if status.Matches {
		return nil
	}
	observed := "missing"
	if status.Exists {
		observed = "drifted: " + status.Detail
	}
	return failure(check, ".pre-commit-config.yaml", observed,
		"matches the embedded pre-commit template")
}

// checkRepoEncryption requires an encryption block with state and plan.
func checkRepoEncryption(_ context.Context, env *Env, check Check) *Finding {
	if env.Repo == nil {
		return nil
	}
	encryption := env.Repo.Encryption
	if encryption.HasBlock && encryption.HasState && encryption.HasPlan {
		return nil
	}
	var missing []string
	if !encryption.HasBlock {
		missing = append(missing, "encryption block")
	} else {
		if !encryption.HasState {
			missing = append(missing, "state")
		}
		if !encryption.HasPlan {
			missing = append(missing, "plan")
		}
	}
	return failure(check, env.Cfg.Repo.TFDir, "missing: "+strings.Join(missing, ", "),
		"encryption { state { ... } plan { ... } } block")
}
