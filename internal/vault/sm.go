package vault

import (
	"context"
	"errors"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// smDescription describes the secret tofuops creates for an environment.
const smDescription = "tofuops secret payload"

// smStore keeps the per-environment payload in one Secrets Manager secret.
type smStore struct {
	api awsapi.SecretsManagerAPI
	cfg *config.Config
}

// Kind returns the configured store kind.
func (s *smStore) Kind() string { return KindSM }

// Entry returns the secret name of env: <secrets.prefix>/<env>.
func (s *smStore) Entry(env string) string { return s.cfg.SecretEntry(env) }

// Read returns the current secret value of env parsed as a payload.
func (s *smStore) Read(ctx context.Context, env string) (Payload, error) {
	entry := s.Entry(env)
	value, err := s.api.GetSecretValue(ctx, entry)
	if err != nil {
		return nil, readError(KindSM, entry, err)
	}
	payload, err := ParseJSON([]byte(value.Value))
	if err != nil {
		return nil, exitcode.AWSf("decode %s %s: %w", KindSM, entry, err)
	}
	return payload, nil
}

// Write stores the payload in the secret of env. A merge reads the secret and
// updates it, creating it when absent; replace never reads the value and asks
// DescribeSecret only whether the secret exists, so a write-only operator can
// rotate without GetSecretValue.
func (s *smStore) Write(ctx context.Context, env string, p Payload, replace bool) (WriteResult, error) {
	if err := p.Validate(); err != nil {
		return WriteResult{}, err
	}
	entry := s.Entry(env)
	merged, actions, exists, err := s.prepareWrite(ctx, env, entry, p, replace)
	if err != nil {
		return WriteResult{}, err
	}
	encoded, err := encodePayload(KindSM, entry, merged)
	if err != nil {
		return WriteResult{}, err
	}
	if err := s.storeValue(ctx, entry, exists, encoded); err != nil {
		return WriteResult{}, err
	}
	return writeResult(ctx, s, env, entry, merged, actions, replace)
}

// prepareWrite resolves the payload to store and whether the secret exists.
func (s *smStore) prepareWrite(ctx context.Context, env, entry string, p Payload, replace bool) (Payload, []Action, bool, error) {
	if replace {
		exists, err := s.describe(ctx, entry)
		if err != nil {
			return nil, nil, false, err
		}
		return p.clone(), []Action{}, exists, nil
	}
	current, err := s.Read(ctx, env)
	if err != nil && !errors.Is(err, ErrStoreNotFound) {
		return nil, nil, false, err
	}
	merged, actions := Merge(current, p)
	return merged, actions, err == nil, nil
}

// describe reports whether the secret exists, classifying a refusal like a
// failed read so a missing permission names the entry.
func (s *smStore) describe(ctx context.Context, entry string) (bool, error) {
	_, err := s.api.DescribeSecret(ctx, entry)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, awsapi.ErrNotFound):
		return false, nil
	default:
		return false, readError(KindSM, entry, err)
	}
}

// storeValue creates the secret or stores a new version of it.
func (s *smStore) storeValue(ctx context.Context, entry string, exists bool, payloadJSON string) error {
	if exists {
		if _, err := s.api.PutSecretValue(ctx, entry, payloadJSON); err != nil {
			return writeError(KindSM, entry, err)
		}
		return nil
	}
	secret := awsapi.Secret{Name: entry, Description: smDescription}
	if _, err := s.api.CreateSecret(ctx, secret, payloadJSON); err != nil {
		return writeError(KindSM, entry, err)
	}
	return nil
}

// List returns the key names stored in the secret of env.
func (s *smStore) List(ctx context.Context, env string) ([]string, error) {
	return listKeys(ctx, s, env)
}
