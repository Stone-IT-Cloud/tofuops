package check

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/vault"
)

// secretResource names a secret entry in a finding without including a value.
func secretResource(cfg *config.Config, kind, envName string) string {
	return "secret:" + kind + ":" + cfg.SecretEntry(envName)
}

// secretStoreFor resolves the store of env: the injected loader, the store the
// run opened, or a fresh store built from the configuration and ports.
func secretStoreFor(env *Env) (vault.Store, error) {
	if env.Loader != nil && env.Loader.Store != nil {
		return env.Loader.Store, nil
	}
	if env.store != nil || env.storeErr != nil {
		return env.store, env.storeErr
	}
	kind := env.Cfg.Secrets.Kind
	if kind == "" || kind == vault.KindNone {
		return nil, nil
	}
	return vault.NewStore(env.Cfg, env.Ports, nil)
}

// checkSecretReachable verifies the configured secret source can list names.
func checkSecretReachable(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	kind := cfg.Secrets.Kind
	if kind == "" || kind == vault.KindNone {
		return nil
	}
	resource := secretResource(cfg, kind, env.Env)
	store, err := secretStoreFor(env)
	if err != nil {
		return failure(check, resource, err.Error(), "secret source reachable")
	}
	if store == nil {
		return nil
	}
	if _, err := store.List(ctx, env.Env); err != nil {
		if errors.Is(err, vault.ErrStoreNotFound) || errors.Is(err, vault.ErrInvalidPayload) {
			return nil
		}
		return failure(check, resource, err.Error(), "secret source reachable")
	}
	return nil
}

// checkSecretSensitiveKeys requires every sensitive variable in the payload.
func checkSecretSensitiveKeys(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	kind := cfg.Secrets.Kind
	if kind == "" || kind == vault.KindNone || env.Repo == nil {
		return nil
	}
	store, err := secretStoreFor(env)
	if err != nil || store == nil {
		return nil
	}
	names, err := store.List(ctx, env.Env)
	if err != nil {
		return nil
	}
	required := env.Repo.SensitiveVariables()
	missing := missingNames(required, names)
	if len(missing) == 0 {
		return nil
	}
	resource := secretResource(cfg, kind, env.Env)
	return failureFix(check, resource, "missing keys: "+strings.Join(missing, ", "),
		"all sensitive variables present: "+strings.Join(required, ", "),
		"run `tofuops secrets add --env "+env.Env+" --replace --from-file payload.json`")
}

// missingNames returns the sorted values of required that names lacks,
// comparing case-insensitively because a GitHub list upper-cases names.
func missingNames(required, names []string) []string {
	var missing []string
	for _, name := range required {
		if !containsNameFold(names, name) {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	return missing
}

// containsNameFold reports whether names holds want ignoring case.
func containsNameFold(names []string, want string) bool {
	return slices.ContainsFunc(names, func(name string) bool {
		return strings.EqualFold(name, want)
	})
}

// checkSecretPayload verifies stored payloads are JSON objects and that the
// GitHub token can list names.
func checkSecretPayload(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	kind := cfg.Secrets.Kind
	if kind == "" || kind == vault.KindNone {
		return nil
	}
	resource := secretResource(cfg, kind, env.Env)
	store, err := secretStoreFor(env)
	if err != nil {
		if kind == vault.KindGitHub {
			return failure(check, resource, err.Error(), "GitHub token with secrets: read permission")
		}
		return nil
	}
	if store == nil {
		return nil
	}
	if kind == vault.KindGitHub {
		if _, listErr := store.List(ctx, env.Env); listErr != nil {
			return failure(check, resource, listErr.Error(), "GitHub token with secrets: read permission")
		}
		return nil
	}
	if kind != vault.KindSSM && kind != vault.KindSM {
		return nil
	}
	if _, readErr := store.Read(ctx, env.Env); readErr != nil && errors.Is(readErr, vault.ErrInvalidPayload) {
		return failureFix(check, resource, readErr.Error(), "stored payload is a JSON object of strings",
			"rewrite the payload with `tofuops secrets add --env "+env.Env+" --replace --from-file payload.json`")
	}
	return nil
}

// checkGitHubStaleSecrets warns about GitHub secret names that are not declared
// sensitive.
func checkGitHubStaleSecrets(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	if cfg.Secrets.Kind != vault.KindGitHub || env.Repo == nil {
		return nil
	}
	store, err := secretStoreFor(env)
	if err != nil || store == nil {
		return nil
	}
	names, err := store.List(ctx, env.Env)
	if err != nil {
		return nil
	}
	declared := env.Repo.SensitiveVariables()
	var stale []string
	for _, name := range names {
		if !containsNameFold(declared, name) {
			stale = append(stale, name)
		}
	}
	slices.Sort(stale)
	if len(stale) == 0 {
		return nil
	}
	resource := secretResource(cfg, vault.KindGitHub, env.Env)
	return failure(check, resource, "stale secret names: "+strings.Join(stale, ", "),
		"only sensitive variables declared in variables.tf")
}
