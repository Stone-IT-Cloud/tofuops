// Package guard decides whether a tofu invocation may run at all. It resolves
// the environment, requires the explicit tfvars file of that environment,
// refuses a tfvars file whose declared stack belongs to another environment,
// verifies that the state object exists, keeps the OpenTofu backend lock mode
// and tofuops.yaml in agreement and rejects the passthrough flags that would
// break the guard. Every check happens before any tofu child process starts.
package guard

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
)

// Environment variables the guard reads from the operator environment.
const (
	// EnvTofuopsEnv names the environment when --env is not passed.
	EnvTofuopsEnv = "TOFUOPS_ENV"
	// EnvTfvarsFile names the tfvars file of the run; it is never defaulted.
	EnvTfvarsFile = "TOFU_TFVARS_FILE"
)

// Constants of the guard rules.
const (
	lockModeS3     = "s3"
	tfvarsSuffix   = ".tfvars"
	defaultStateTF = "state.tf"
	targetFlag     = "-target"
	targetWarning  = "WARNING: -target narrows the plan\n"
	missingEnvMsg  = "environment not set: pass --env or set " + EnvTofuopsEnv
)

// forbiddenFlags are the tofu arguments the guard refuses: each of them would
// let an invocation escape the environment and tfvars the guard resolved.
var forbiddenFlags = []string{
	"-auto-approve",
	"-var-file",
	"-var",
	"-backend-config",
	"-upgrade",
	"-reconfigure",
	"-migrate-state",
}

// RunSpec is the validated invocation of one tofu run for an environment.
type RunSpec struct {
	// Env is the configured environment the run targets.
	Env string
	// RepoRoot is the repository path as the operator passed it.
	RepoRoot string
	// TfDir is the absolute path of the OpenTofu working directory.
	TfDir string
	// TfvarsPath is the absolute path of the resolved tfvars file.
	TfvarsPath string
	// StateKey is the state object key of Env.
	StateKey string
	// Workspace is the OpenTofu workspace of the run.
	Workspace string
	// TFWorkspaceEnv is the value of TF_WORKSPACE in the child environment.
	TFWorkspaceEnv string
	// Passthrough are the validated tofu arguments to forward to plan.
	Passthrough []string
}

// ResolveInput carries everything Resolve validates: the --env flag, the
// operator environment, the --repo path, the configuration, the bucket port
// for the state existence check, the passthrough arguments and the writer that
// receives the -target warning.
type ResolveInput struct {
	EnvFlag  string
	Environ  []string
	RepoRoot string
	Config   *config.Config
	Bucket   awsapi.BucketAPI
	Args     []string
	Stderr   io.Writer
}

// Resolve validates the guarded invocation and returns the RunSpec it may run
// with, or an exit-2 guard error (exit 4 for an AWS read failure).
func Resolve(ctx context.Context, in ResolveInput) (*RunSpec, error) {
	if in.Config == nil {
		return nil, exitcode.Usagef("guard needs a tofuops.yaml configuration")
	}
	env, err := resolveEnv(in.Config, in.EnvFlag, in.Environ)
	if err != nil {
		return nil, err
	}
	passthrough, err := validateArgs(in.Args, in.Stderr)
	if err != nil {
		return nil, err
	}
	repoRoot := in.RepoRoot
	if repoRoot == "" {
		repoRoot = "."
	}
	repoAbs, err := filepath.Abs(repoRoot)
	if err != nil {
		return nil, exitcode.AWSf("resolve repository path %s: %v", repoRoot, err)
	}
	repo, tfvarsPath, err := loadRepository(in.Config, env, repoRoot, repoAbs, in.Environ)
	if err != nil {
		return nil, err
	}
	if err := checkBackendLock(in.Config, repo); err != nil {
		return nil, err
	}
	if err := checkState(ctx, in.Config, env, in.Bucket); err != nil {
		return nil, err
	}
	return &RunSpec{
		Env:            env,
		RepoRoot:       repoRoot,
		TfDir:          filepath.Join(repoAbs, in.Config.Repo.TFDir),
		TfvarsPath:     tfvarsPath,
		StateKey:       in.Config.StateKey(env),
		Workspace:      env,
		TFWorkspaceEnv: env,
		Passthrough:    passthrough,
	}, nil
}

// resolveEnv picks --env over TOFUOPS_ENV and checks it against the configured
// environments.
func resolveEnv(cfg *config.Config, flagValue string, environ []string) (string, error) {
	env := strings.TrimSpace(flagValue)
	if env == "" {
		env = strings.TrimSpace(environValue(environ, EnvTofuopsEnv))
	}
	if env == "" {
		return "", exitcode.Usagef("%s", missingEnvMsg)
	}
	if !slices.Contains(cfg.Envs(), env) {
		return "", exitcode.Usagef("environment %q is not configured (configured: %s)", env, strings.Join(cfg.Envs(), ", "))
	}
	return env, nil
}

// environValue returns the value of name in environ, or an empty string.
func environValue(environ []string, name string) string {
	for _, entry := range environ {
		key, value, found := strings.Cut(entry, "=")
		if found && key == name {
			return value
		}
	}
	return ""
}

// validateArgs rejects the forbidden passthrough flags, prints the -target
// warning and returns the arguments that may be forwarded to tofu.
func validateArgs(args []string, stderr io.Writer) ([]string, error) {
	passthrough := make([]string, 0, len(args))
	var rejected []string
	for _, arg := range args {
		name := flagName(arg)
		if slices.Contains(forbiddenFlags, name) {
			if !slices.Contains(rejected, name) {
				rejected = append(rejected, name)
			}
			continue
		}
		if name == targetFlag && stderr != nil {
			_, _ = io.WriteString(stderr, targetWarning)
		}
		passthrough = append(passthrough, arg)
	}
	if len(rejected) > 0 {
		return nil, exitcode.Usagef("forbidden tofu arguments: %s; tofuops owns these flags to keep the guard intact", strings.Join(rejected, ", "))
	}
	return passthrough, nil
}

// flagName normalizes an argument to its single-dash flag name, dropping any
// -- spelling and the =value part.
func flagName(arg string) string {
	if !strings.HasPrefix(arg, "-") {
		return arg
	}
	name, _, _ := strings.Cut("-"+strings.TrimLeft(arg, "-"), "=")
	return name
}

// loadRepository validates TOFU_TFVARS_FILE, loads the repository and parses
// the tfvars file of env, returning the repository and the absolute tfvars path.
func loadRepository(cfg *config.Config, env, repoRoot, repoAbs string, environ []string) (*hclrepo.Repo, string, error) {
	path, err := resolveTfvarsPath(cfg, env, repoAbs, environ)
	if err != nil {
		return nil, "", err
	}
	repo, err := hclrepo.Load(repoRoot, cfg.Repo.TFDir, cfg.Repo.TFVarsDir)
	if err != nil {
		return nil, "", err
	}
	tfvars, err := repo.Tfvars(env)
	if err != nil {
		return nil, "", err
	}
	if !tfvars.Exists {
		return nil, "", exitcode.Usagef("tfvars file %s does not exist", path)
	}
	if tfvars.StackValue != "" && tfvars.StackValue != env {
		return nil, "", exitcode.Usagef("tfvars file %s declares stack = %q but the environment is %s", path, tfvars.StackValue, env)
	}
	return repo, path, nil
}

// resolveTfvarsPath requires TOFU_TFVARS_FILE, resolves it to an absolute path
// and checks that it is the repository tfvars file of env.
func resolveTfvarsPath(cfg *config.Config, env, repoAbs string, environ []string) (string, error) {
	raw := strings.TrimSpace(environValue(environ, EnvTfvarsFile))
	expected := env + tfvarsSuffix
	if raw == "" {
		return "", exitcode.Usagef("%s must be set to %s", EnvTfvarsFile,
			filepath.ToSlash(filepath.Join(cfg.Repo.TFDir, cfg.Repo.TFVarsDir, expected)))
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", exitcode.AWSf("resolve tfvars file %s: %v", raw, err)
	}
	if filepath.Base(abs) != expected {
		return "", exitcode.Usagef("tfvars file %s does not match environment %s: expected %s", raw, env, expected)
	}
	dir := filepath.Join(repoAbs, cfg.Repo.TFDir, cfg.Repo.TFVarsDir)
	rel, err := filepath.Rel(dir, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", exitcode.Usagef("tfvars file %s is outside the repository tfvars directory %s", raw, dir)
	}
	if filepath.Dir(rel) != "." {
		return "", exitcode.Usagef("tfvars file %s must be the repository tfvars file %s", raw, filepath.Join(dir, expected))
	}
	return abs, nil
}

// checkBackendLock refuses a repository whose backend lockfile declaration
// disagrees with lock.mode. An S3 lock mode needs use_lockfile = true;
// dynamodb and none need it off.
func checkBackendLock(cfg *config.Config, repo *hclrepo.Repo) error {
	if !repo.Backend.Found || repo.Backend.Remote {
		return nil
	}
	if repo.Backend.UseLockfile == (cfg.Lock.Mode == lockModeS3) {
		return nil
	}
	source := repo.Backend.SourceFile
	if source == "" {
		source = defaultStateTF
	}
	declaration := filepath.ToSlash(filepath.Join(cfg.Repo.TFDir, source))
	if repo.Backend.UseLockfile {
		return exitcode.Usagef("tofuops.yaml sets lock.mode: %s but %s declares use_lockfile = true; remove use_lockfile or set lock.mode to s3",
			cfg.Lock.Mode, declaration)
	}
	return exitcode.Usagef("tofuops.yaml sets lock.mode: %s but %s does not declare use_lockfile = true; set use_lockfile = true or set lock.mode to none",
		cfg.Lock.Mode, declaration)
}

// checkState verifies that the state object of env exists. A missing object is
// a guard error (exit 2) telling the operator to import or restore it; any
// other AWS failure stays an AWS error (exit 4).
func checkState(ctx context.Context, cfg *config.Config, env string, bucket awsapi.BucketAPI) error {
	if bucket == nil {
		return exitcode.Usagef("guard needs a bucket client to check the state object")
	}
	key := cfg.StateKey(env)
	if _, err := bucket.HeadObject(ctx, cfg.Bucket(), key, ""); err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return exitcode.Usagef("state object %s is missing for env %s; import or restore the state before running tofu (%s)",
				key, env, cfg.StateObjectURL(env))
		}
		return exitcode.AWSf("check state object %s: %w", key, err)
	}
	return nil
}
