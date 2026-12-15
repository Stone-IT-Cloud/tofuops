package vault

import (
	"context"
	"strings"
)

// tfVarPrefix is the environment variable prefix a child process reads its
// Terraform variables from.
const tfVarPrefix = "TF_VAR_"

// Loader turns the payload of one environment into the environment of a child
// process. It is the only place TF_VAR_* variables are built, so run and env
// exec cannot drift apart.
type Loader struct {
	Store     Store
	Env       string
	Sensitive []string
}

// Values returns the payload of the environment for the caller that owns the
// value, such as the guard that checks presence.
func (l Loader) Values(ctx context.Context) (Payload, error) {
	payload, err := l.Store.Read(ctx, l.Env)
	if err != nil {
		return nil, err
	}
	return CanonicalizeKeys(payload, l.Sensitive)
}

// ChildEnv returns base with every inherited TF_VAR_* removed and one
// TF_VAR_<KEY>=<value> per payload key appended, so a value exported in the
// caller's shell can never reach the child. The values are returned only as
// part of the child environment.
func (l Loader) ChildEnv(ctx context.Context, base []string) ([]string, error) {
	payload, err := l.Values(ctx)
	if err != nil {
		return nil, err
	}
	if err := payload.Validate(); err != nil {
		return nil, err
	}
	out := BaseEnv(base)
	for _, key := range payload.Names() {
		out = append(out, tfVarPrefix+key+"="+payload[key])
	}
	return out, nil
}

// BaseEnv returns base with every inherited TF_VAR_* removed. It is the
// inherited-environment half of ChildEnv, also used when no secret store is
// configured.
func BaseEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, entry := range base {
		if strings.HasPrefix(entry, tfVarPrefix) {
			continue
		}
		out = append(out, entry)
	}
	return out
}
