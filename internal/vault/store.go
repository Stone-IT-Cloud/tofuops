package vault

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"time"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// Store kinds accepted by NewStore.
const (
	KindSSM    = "ssm"
	KindSM     = "sm"
	KindGitHub = "github"
	KindNone   = "none"
)

// defaultHTTPTimeout bounds every GitHub REST call.
const defaultHTTPTimeout = 30 * time.Second

// Sentinels every caller classifies a store failure with.
var (
	// ErrReadForbidden reports credentials that can write but not read the entry.
	ErrReadForbidden = errors.New("vault: read forbidden")
	// ErrReadUnsupported reports a store that cannot read values back, such as github.
	ErrReadUnsupported = errors.New("vault: reads unsupported")
	// ErrNotConfigured reports secrets.kind: none.
	ErrNotConfigured = errors.New("vault: store not configured")
	// ErrStoreNotFound reports an entry that does not exist yet.
	ErrStoreNotFound = errors.New("vault: entry not found")
	// ErrTokenMissing reports a GitHub store without GITHUB_TOKEN or GH_TOKEN.
	ErrTokenMissing = errors.New("vault: GitHub token missing")
	// ErrInvalidPayload reports a stored payload that is not a valid JSON object
	// of strings.
	ErrInvalidPayload = errors.New("vault: invalid payload")
)

// Store is the contract the three back ends implement. Read returns key-value
// pairs to the caller that loads a child environment; nothing else may print
// them.
type Store interface {
	// Kind is the configured store kind: "ssm", "sm" or "github".
	Kind() string
	// Entry is the store-specific name of an environment's payload.
	Entry(env string) string
	// Read returns the stored payload, ErrReadUnsupported for github and
	// ErrStoreNotFound when the entry does not exist.
	Read(ctx context.Context, env string) (Payload, error)
	// Write stores p, merging it into the stored payload unless replace is set.
	Write(ctx context.Context, env string, p Payload, replace bool) (WriteResult, error)
	// List returns the stored key names, sorted, and never a value.
	List(ctx context.Context, env string) ([]string, error)
}

// WriteResult reports what a write did, by key name only.
type WriteResult struct {
	Actions  []Action
	Verified bool
	Written  []string
}

// Clients is the subset of the AWS ports the SSM and Secrets Manager stores
// need. *awsapi.Clients satisfies it, and a test supplies the in-memory fakes
// through the same interface.
type Clients interface {
	SSM() awsapi.SSMAPI
	SecretsManager() awsapi.SecretsManagerAPI
}

// NewStore builds the store the configuration selects. It returns
// ErrNotConfigured for secrets.kind: none and names the missing field when a
// store is selected without its required configuration.
func NewStore(cfg *config.Config, clients Clients, httpClient *http.Client) (Store, error) {
	switch cfg.Secrets.Kind {
	case KindNone, "":
		return nil, exitcode.Usagef("secrets.kind is %s: %w", KindNone, ErrNotConfigured)
	case KindSSM:
		return openSSMStore(cfg, clients)
	case KindSM:
		return openSMStore(cfg, clients)
	case KindGitHub:
		return newGitHubStore(cfg, httpClient)
	default:
		return nil, exitcode.Usagef("secrets.kind %q is not supported", cfg.Secrets.Kind)
	}
}

// openSSMStore validates the SSM configuration and its client.
func openSSMStore(cfg *config.Config, clients Clients) (Store, error) {
	if err := requirePrefix(cfg); err != nil {
		return nil, err
	}
	if clients == nil || clients.SSM() == nil {
		return nil, exitcode.Usagef("secrets.kind is %s but no SSM client is configured", KindSSM)
	}
	return &ssmStore{api: clients.SSM(), cfg: cfg}, nil
}

// openSMStore validates the Secrets Manager configuration and its client.
func openSMStore(cfg *config.Config, clients Clients) (Store, error) {
	if err := requirePrefix(cfg); err != nil {
		return nil, err
	}
	if clients == nil || clients.SecretsManager() == nil {
		return nil, exitcode.Usagef("secrets.kind is %s but no Secrets Manager client is configured", KindSM)
	}
	return &smStore{api: clients.SecretsManager(), cfg: cfg}, nil
}

// requirePrefix rejects an ssm or sm store that has no secrets.prefix.
func requirePrefix(cfg *config.Config) error {
	if cfg.Secrets.Prefix == "" {
		return exitcode.Usagef("secrets.prefix is required when secrets.kind is %s", cfg.Secrets.Kind)
	}
	return nil
}

// encodePayload renders the payload as the JSON stored in the entry.
func encodePayload(kind, entry string, p Payload) (string, error) {
	encoded, err := json.Marshal(p)
	if err != nil {
		return "", exitcode.AWSf("encode the payload of %s %s: %v", kind, entry, err)
	}
	return string(encoded), nil
}

// readError classifies a failed AWS read as the shared sentinels, keeping the
// AWS exit code. The message carries only the store kind and the entry.
func readError(kind, entry string, err error) error {
	switch {
	case errors.Is(err, awsapi.ErrNotFound):
		return exitcode.AWSf("read %s %s: %w", kind, entry, ErrStoreNotFound)
	case errors.Is(err, awsapi.ErrAccessDenied):
		return exitcode.AWSf("read %s %s: %w", kind, entry, ErrReadForbidden)
	default:
		return exitcode.AWSf("read %s %s: %w", kind, entry, err)
	}
}

// writeError keeps the AWS failure, and with it the shared sentinels, reachable
// through errors.Is while naming only the store kind and the entry.
func writeError(kind, entry string, err error) error {
	return exitcode.AWSf("write %s %s: %w", kind, entry, err)
}

// listKeys returns the sorted key names of an entry. An absent entry holds no
// keys, which is not an error for a listing.
func listKeys(ctx context.Context, store Store, env string) ([]string, error) {
	payload, err := store.Read(ctx, env)
	if err != nil {
		if errors.Is(err, ErrStoreNotFound) {
			return []string{}, nil
		}
		return nil, err
	}
	return payload.Names(), nil
}

// writeResult assembles the report of a store write. Unless replace skipped the
// read, it reads the entry back and proves the stored payload equals what was
// written, so Verified means verified by a read and never assumed.
func writeResult(ctx context.Context, store Store, env, entry string, merged Payload, actions []Action, replace bool) (WriteResult, error) {
	if actions == nil {
		actions = []Action{}
	}
	result := WriteResult{Actions: actions, Written: merged.Names()}
	if replace {
		return result, nil
	}
	stored, err := store.Read(ctx, env)
	if err != nil {
		return WriteResult{}, err
	}
	if !maps.Equal(stored, merged) {
		return WriteResult{}, exitcode.AWSf("verify %s %s: the stored payload differs from the payload written", store.Kind(), entry)
	}
	result.Verified = true
	return result, nil
}
