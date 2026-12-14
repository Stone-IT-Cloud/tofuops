package vault

import (
	"context"
	"errors"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// ssmStore keeps the per-environment payload in one SSM SecureString parameter.
type ssmStore struct {
	api awsapi.SSMAPI
	cfg *config.Config
}

// Kind returns the configured store kind.
func (s *ssmStore) Kind() string { return KindSSM }

// Entry returns the parameter name of env: /<secrets.prefix>/<env>.
func (s *ssmStore) Entry(env string) string { return s.cfg.SecretEntry(env) }

// Read decrypts the parameter of env and parses its JSON payload.
func (s *ssmStore) Read(ctx context.Context, env string) (Payload, error) {
	entry := s.Entry(env)
	parameter, err := s.api.GetParameter(ctx, entry)
	if err != nil {
		return nil, readError(KindSSM, entry, err)
	}
	payload, err := ParseJSON([]byte(parameter.Value))
	if err != nil {
		return nil, exitcode.AWSf("decode %s %s: %v", KindSSM, entry, err)
	}
	return payload, nil
}

// Write stores the payload in the SecureString parameter of env. Without
// replace it reads and merges first, so untouched keys survive; with replace it
// issues no read call at all and a write-only operator can rotate.
func (s *ssmStore) Write(ctx context.Context, env string, p Payload, replace bool) (WriteResult, error) {
	if err := p.Validate(); err != nil {
		return WriteResult{}, err
	}
	entry := s.Entry(env)
	merged, actions := p.clone(), []Action{}
	if !replace {
		current, err := s.Read(ctx, env)
		if err != nil && !errors.Is(err, ErrStoreNotFound) {
			return WriteResult{}, err
		}
		merged, actions = Merge(current, p)
	}
	encoded, err := encodePayload(KindSSM, entry, merged)
	if err != nil {
		return WriteResult{}, err
	}
	parameter := awsapi.Parameter{Name: entry, Value: encoded, Type: awsapi.ParameterTypeSecureString}
	if _, err := s.api.PutParameter(ctx, parameter, true); err != nil {
		return WriteResult{}, writeError(KindSSM, entry, err)
	}
	return writeResult(ctx, s, env, entry, merged, actions, replace)
}

// List returns the key names stored in the parameter of env.
func (s *ssmStore) List(ctx context.Context, env string) ([]string, error) {
	return listKeys(ctx, s, env)
}
