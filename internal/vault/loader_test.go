package vault

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// stubStore is a Store backed by one payload for the loader tests.
type stubStore struct {
	payload Payload
	err     error
}

func (s *stubStore) Kind() string            { return KindSSM }
func (s *stubStore) Entry(env string) string { return "/linia/tf/" + env }
func (s *stubStore) Read(context.Context, string) (Payload, error) {
	return s.payload, s.err
}
func (s *stubStore) Write(context.Context, string, Payload, bool) (WriteResult, error) {
	return WriteResult{}, nil
}
func (s *stubStore) List(context.Context, string) ([]string, error) { return s.payload.Names(), nil }

func TestLoaderValuesReturnsTheStoredPayload(t *testing.T) {
	loader := Loader{Store: &stubStore{payload: Payload{"SENTRY_DSN": "value-one"}}, Env: "dev"}

	values, err := loader.Values(context.Background())
	if err != nil {
		t.Fatalf("Values() error = %v", err)
	}
	if got := values["SENTRY_DSN"]; got != "value-one" {
		t.Errorf("values[SENTRY_DSN] = %q, want value-one", got)
	}
}

func TestChildEnvDropsInheritedTFVarAndSetsPayloadKeys(t *testing.T) {
	loader := Loader{
		Store: &stubStore{payload: Payload{"SENTRY_DSN": "value-one", "GRAFANA_URL": "https://grafana.test"}},
		Env:   "dev",
	}
	base := []string{
		"PATH=/usr/bin",
		"TF_VAR_STALE=inherited",
		"TF_VAR_SENTRY_DSN=inherited",
		"HOME=/home/operator",
	}

	env, err := loader.ChildEnv(context.Background(), base)
	if err != nil {
		t.Fatalf("ChildEnv() error = %v", err)
	}

	want := []string{
		"PATH=/usr/bin",
		"HOME=/home/operator",
		"TF_VAR_GRAFANA_URL=https://grafana.test",
		"TF_VAR_SENTRY_DSN=value-one",
	}
	if !slices.Equal(env, want) {
		t.Errorf("ChildEnv() = %v, want %v", env, want)
	}
}

func TestLoaderCanonicalizesLegacyUppercasePayloadBeforeExport(t *testing.T) {
	loader := Loader{
		Store:     &stubStore{payload: Payload{"SENTRY_DSN": "value-one", "GRAFANA_URL": "https://grafana.test"}},
		Env:       "dev",
		Sensitive: []string{"sentry_dsn", "grafana_url"},
	}

	env, err := loader.ChildEnv(context.Background(), []string{"PATH=/usr/bin"})
	if err != nil {
		t.Fatalf("ChildEnv() error = %v", err)
	}
	want := []string{
		"PATH=/usr/bin",
		"TF_VAR_grafana_url=https://grafana.test",
		"TF_VAR_sentry_dsn=value-one",
	}
	if !slices.Equal(env, want) {
		t.Errorf("ChildEnv() = %v, want %v", env, want)
	}
}

func TestChildEnvPropagatesAReadFailure(t *testing.T) {
	loader := Loader{Store: &stubStore{err: ErrReadForbidden}, Env: "dev"}

	if _, err := loader.ChildEnv(context.Background(), []string{"PATH=/usr/bin"}); !errors.Is(err, ErrReadForbidden) {
		t.Errorf("ChildEnv() error = %v, want ErrReadForbidden", err)
	}
}

func TestBaseEnvDropsEveryInheritedTFVar(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"TF_VAR_STALE=inherited",
		"TF_WORKSPACE=dev",
		"HOME=/home/operator",
	}

	got := BaseEnv(base)

	want := []string{"PATH=/usr/bin", "TF_WORKSPACE=dev", "HOME=/home/operator"}
	if !slices.Equal(got, want) {
		t.Errorf("BaseEnv() = %v, want %v", got, want)
	}
}
