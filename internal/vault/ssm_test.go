package vault

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
)

const ssmTestEntry = "/linia/tf/dev"

func newSSMStore(t *testing.T, fake *fakes.FakeSSM) Store {
	t.Helper()
	store, err := NewStore(loadTestConfig(t, testConfigSSM), fakeClients{ssm: fake}, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return store
}

func TestSSMStoreEntryAndKind(t *testing.T) {
	store := newSSMStore(t, &fakes.FakeSSM{})

	if got := store.Kind(); got != KindSSM {
		t.Errorf("Kind() = %q, want %q", got, KindSSM)
	}
	if got := store.Entry("dev"); got != ssmTestEntry {
		t.Errorf("Entry(dev) = %q, want %q", got, ssmTestEntry)
	}
}

func TestSSMReadAbsentEntryIsStoreNotFound(t *testing.T) {
	_, err := newSSMStore(t, &fakes.FakeSSM{}).Read(context.Background(), "dev")

	if !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("Read error = %v, want ErrStoreNotFound", err)
	}
}

func TestSSMAddMergesIntoTheStoredPayload(t *testing.T) {
	fake := &fakes.FakeSSM{}
	fake.SeedParameter(awsapi.Parameter{
		Name:    ssmTestEntry,
		Value:   `{"GRAFANA_URL":"https://grafana.test"}`,
		Type:    awsapi.ParameterTypeSecureString,
		Version: 1,
	})

	result, err := newSSMStore(t, fake).Write(context.Background(), "dev", Payload{"SENTRY_DSN": "value-one"}, false)
	if err != nil {
		t.Fatalf("Write error = %v", err)
	}

	if want := []Action{{Key: "SENTRY_DSN", Kind: Added}}; !slices.Equal(result.Actions, want) {
		t.Errorf("Actions = %v, want %v", result.Actions, want)
	}
	if want := []string{"GRAFANA_URL", "SENTRY_DSN"}; !slices.Equal(result.Written, want) {
		t.Errorf("Written = %v, want %v", result.Written, want)
	}
	if !result.Verified {
		t.Error("Verified = false, want true after a merged write")
	}
	if got := countCalls(fake.Calls, "PutParameter"); got != 1 {
		t.Errorf("PutParameter calls = %d, want 1", got)
	}

	stored, err := fake.GetParameter(context.Background(), ssmTestEntry)
	if err != nil {
		t.Fatalf("GetParameter: %v", err)
	}
	if stored.Type != awsapi.ParameterTypeSecureString {
		t.Errorf("stored type = %q, want %q", stored.Type, awsapi.ParameterTypeSecureString)
	}
	payload, err := ParseJSON([]byte(stored.Value))
	if err != nil {
		t.Fatalf("stored value is not a payload: %v", err)
	}
	if payload["GRAFANA_URL"] != "https://grafana.test" || payload["SENTRY_DSN"] != "value-one" {
		t.Errorf("stored payload = %v, want the merged payload", payload.Names())
	}
}

func TestSSMReplaceIssuesNoReadCall(t *testing.T) {
	fake := &fakes.FakeSSM{}
	fake.SeedParameter(awsapi.Parameter{
		Name:  ssmTestEntry,
		Value: `{"GRAFANA_URL":"https://grafana.test"}`,
		Type:  awsapi.ParameterTypeSecureString,
	})

	result, err := newSSMStore(t, fake).Write(context.Background(), "dev", Payload{"SENTRY_DSN": "value-one"}, true)
	if err != nil {
		t.Fatalf("Write error = %v", err)
	}

	if calls := countCalls(fake.ReadCalls(), "GetParameter"); calls != 0 {
		t.Errorf("replace issued %d GetParameter calls, want 0", calls)
	}
	if result.Verified {
		t.Error("Verified = true, want false for a replace without read")
	}
	if len(result.Actions) != 0 {
		t.Errorf("Actions = %v, want none for a replace without read", result.Actions)
	}
	if want := []string{"SENTRY_DSN"}; !slices.Equal(result.Written, want) {
		t.Errorf("Written = %v, want %v", result.Written, want)
	}

	stored, err := fake.GetParameter(context.Background(), ssmTestEntry)
	if err != nil {
		t.Fatalf("GetParameter: %v", err)
	}
	if stored.Value != `{"SENTRY_DSN":"value-one"}` {
		t.Errorf("stored value = %q, want only the replaced payload", stored.Value)
	}
}

func TestSSMWriteWithoutReadPermissionOnlyWorksWhenReplacing(t *testing.T) {
	fake := &fakes.FakeSSM{}
	fake.SetError("GetParameter", awsapi.ErrAccessDenied)
	store := newSSMStore(t, fake)

	_, mergeErr := store.Write(context.Background(), "dev", Payload{"SENTRY_DSN": "value-one"}, false)
	if !errors.Is(mergeErr, ErrReadForbidden) {
		t.Errorf("merge error = %v, want ErrReadForbidden", mergeErr)
	}
	if calls := fake.MutatingCalls(); len(calls) != 0 {
		t.Errorf("a refused merge wrote %v, want nothing", calls)
	}

	fake.Reset()

	result, replaceErr := store.Write(context.Background(), "dev", Payload{"SENTRY_DSN": "value-one"}, true)
	if replaceErr != nil {
		t.Fatalf("replace error = %v, want nil", replaceErr)
	}
	if result.Verified {
		t.Error("Verified = true, want false for a replace without read")
	}
	if calls := countCalls(fake.ReadCalls(), "GetParameter"); calls != 0 {
		t.Errorf("replace issued %d GetParameter calls, want 0", calls)
	}
}

func TestSSMReadDeniedIsReadForbidden(t *testing.T) {
	fake := &fakes.FakeSSM{}
	fake.SetError("GetParameter", awsapi.ErrAccessDenied)

	_, err := newSSMStore(t, fake).Read(context.Background(), "dev")

	if !errors.Is(err, ErrReadForbidden) {
		t.Fatalf("Read error = %v, want ErrReadForbidden", err)
	}
}

func TestSSMWriteDeniedKeepsAccessDenied(t *testing.T) {
	fake := &fakes.FakeSSM{}
	fake.SetError("PutParameter", awsapi.ErrAccessDenied)

	_, err := newSSMStore(t, fake).Write(context.Background(), "dev", Payload{"SENTRY_DSN": "value-one"}, true)

	if !errors.Is(err, awsapi.ErrAccessDenied) {
		t.Fatalf("Write error = %v, want awsapi.ErrAccessDenied", err)
	}
}

func TestSSMListReturnsSortedKeyNames(t *testing.T) {
	fake := &fakes.FakeSSM{}
	fake.SeedParameter(awsapi.Parameter{
		Name:  ssmTestEntry,
		Value: `{"SENTRY_DSN":"value-one","GRAFANA_AUTH":"value-two"}`,
		Type:  awsapi.ParameterTypeSecureString,
	})

	keys, err := newSSMStore(t, fake).List(context.Background(), "dev")
	if err != nil {
		t.Fatalf("List error = %v", err)
	}
	if want := []string{"GRAFANA_AUTH", "SENTRY_DSN"}; !slices.Equal(keys, want) {
		t.Errorf("List = %v, want %v", keys, want)
	}
}

func TestSSMListOfAnAbsentEntryIsEmpty(t *testing.T) {
	keys, err := newSSMStore(t, &fakes.FakeSSM{}).List(context.Background(), "dev")
	if err != nil {
		t.Fatalf("List error = %v", err)
	}
	if len(keys) != 0 {
		t.Errorf("List = %v, want no keys", keys)
	}
}
