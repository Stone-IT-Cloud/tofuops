package check

import (
	"context"
	"errors"
	"fmt"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/state"
)

// checkStateExists requires a state object for the env.
func checkStateExists(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	resource := cfg.StateObjectURL(env.Env)
	if _, err := env.Ports.Bucket().HeadObject(ctx, cfg.Bucket(), cfg.StateKey(env.Env), ""); err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return failure(check, resource, "state object missing", "state object exists")
		}
		return portFailure(check, resource, err)
	}
	return nil
}

// checkStateNotEmpty requires the state object to have a non-zero size.
func checkStateNotEmpty(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	resource := cfg.StateObjectURL(env.Env)
	meta, err := env.Ports.Bucket().HeadObject(ctx, cfg.Bucket(), cfg.StateKey(env.Env), "")
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return nil
		}
		return portFailure(check, resource, err)
	}
	if meta.Size == 0 {
		return failure(check, resource, "size=0", "size>0")
	}
	return nil
}

// checkStateEncrypted warns when the state object looks like plaintext JSON.
func checkStateEncrypted(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	resource := cfg.StateObjectURL(env.Env)
	_, body, err := env.Ports.Bucket().GetObject(ctx, cfg.Bucket(), cfg.StateKey(env.Env), "")
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return nil
		}
		return portFailure(check, resource, err)
	}
	if len(body) > 0 && body[0] == '{' {
		return failure(check, resource, "first byte '{' (plaintext JSON)", "client-side encrypted state (first byte is not '{')")
	}
	return nil
}

// checkStateVersions warns when fewer than two live state versions exist.
func checkStateVersions(ctx context.Context, env *Env, check Check) *Finding {
	cfg := env.Cfg
	resource := cfg.StateObjectURL(env.Env)
	versions, err := state.List(ctx, env.Ports.Bucket(), cfg.Bucket(), cfg.StateKey(env.Env))
	if err != nil {
		if errors.Is(err, awsapi.ErrNotFound) {
			return nil
		}
		return portFailure(check, resource, err)
	}
	live := 0
	for _, version := range versions {
		if !version.DeleteMarker {
			live++
		}
	}
	if live < 2 {
		return failure(check, resource, fmt.Sprintf("versions=%d", live), "versions>=2")
	}
	return nil
}
