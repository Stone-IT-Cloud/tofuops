package vault

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
)

const smTestEntry = "linia/tf/dev"

func newSMStore(t *testing.T, fake *fakes.FakeSecretsManager) Store {
	t.Helper()
	store, err := NewStore(loadTestConfig(t, testConfigSM), fakeClients{sm: fake}, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return store
}

func TestSMStoreEntryAndKind(t *testing.T) {
	store := newSMStore(t, &fakes.FakeSecretsManager{})

	if got := store.Kind(); got != KindSM {
		t.Errorf("Kind() = %q, want %q", got, KindSM)
	}
	if got := store.Entry("dev"); got != smTestEntry {
		t.Errorf("Entry(dev) = %q, want %q", got, smTestEntry)
	}
}

func TestSMReadAbsentEntryIsStoreNotFound(t *testing.T) {
	_, err := newSMStore(t, &fakes.FakeSecretsManager{}).Read(context.Background(), "dev")

	if !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("Read error = %v, want ErrStoreNotFound", err)
	}
}

func TestSMAddCreatesTheAbsentSecret(t *testing.T) {
	fake := &fakes.FakeSecretsManager{}

	result, err := newSMStore(t, fake).Write(context.Background(), "dev", Payload{"SENTRY_DSN": "value-one"}, false)
	if err != nil {
		t.Fatalf("Write error = %v", err)
	}

	if got := countCalls(fake.Calls, "CreateSecret"); got != 1 {
		t.Errorf("CreateSecret calls = %d, want 1", got)
	}
	if got := countCalls(fake.Calls, "PutSecretValue"); got != 0 {
		t.Errorf("PutSecretValue calls = %d, want 0", got)
	}
	if !result.Verified {
		t.Error("Verified = false, want true after a merged write")
	}
	stored, err := fake.GetSecretValue(context.Background(), smTestEntry)
	if err != nil {
		t.Fatalf("GetSecretValue: %v", err)
	}
	if stored.Value != `{"SENTRY_DSN":"value-one"}` {
		t.Errorf("stored value = %q, want the created payload", stored.Value)
	}
}

func TestSMAddMergesIntoTheStoredSecret(t *testing.T) {
	fake := &fakes.FakeSecretsManager{}
	fake.SeedSecret(smTestEntry, `{"GRAFANA_URL":"https://grafana.test"}`)

	result, err := newSMStore(t, fake).Write(context.Background(), "dev", Payload{"SENTRY_DSN": "value-one"}, false)
	if err != nil {
		t.Fatalf("Write error = %v", err)
	}

	if want := []Action{{Key: "SENTRY_DSN", Kind: Added}}; !slices.Equal(result.Actions, want) {
		t.Errorf("Actions = %v, want %v", result.Actions, want)
	}
	if want := []string{"GRAFANA_URL", "SENTRY_DSN"}; !slices.Equal(result.Written, want) {
		t.Errorf("Written = %v, want %v", result.Written, want)
	}
	if got := countCalls(fake.Calls, "PutSecretValue"); got != 1 {
		t.Errorf("PutSecretValue calls = %d, want 1", got)
	}
	stored, err := fake.GetSecretValue(context.Background(), smTestEntry)
	if err != nil {
		t.Fatalf("GetSecretValue: %v", err)
	}
	payload, err := ParseJSON([]byte(stored.Value))
	if err != nil {
		t.Fatalf("stored value is not a payload: %v", err)
	}
	if payload["GRAFANA_URL"] != "https://grafana.test" || payload["SENTRY_DSN"] != "value-one" {
		t.Errorf("stored payload = %v, want the merged payload", payload.Names())
	}
}

func TestSMReplaceDescribesButNeverReadsTheValue(t *testing.T) {
	fake := &fakes.FakeSecretsManager{}
	fake.SeedSecret(smTestEntry, `{"GRAFANA_URL":"https://grafana.test"}`)

	result, err := newSMStore(t, fake).Write(context.Background(), "dev", Payload{"SENTRY_DSN": "value-one"}, true)
	if err != nil {
		t.Fatalf("Write error = %v", err)
	}

	if calls := countCalls(fake.ReadCalls(), "GetSecretValue"); calls != 0 {
		t.Errorf("replace issued %d GetSecretValue calls, want 0", calls)
	}
	if got := countCalls(fake.Calls, "DescribeSecret"); got != 1 {
		t.Errorf("DescribeSecret calls = %d, want 1", got)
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
	stored, err := fake.GetSecretValue(context.Background(), smTestEntry)
	if err != nil {
		t.Fatalf("GetSecretValue: %v", err)
	}
	if stored.Value != `{"SENTRY_DSN":"value-one"}` {
		t.Errorf("stored value = %q, want only the replaced payload", stored.Value)
	}
}

func TestSMReplaceCreatesAnAbsentSecret(t *testing.T) {
	fake := &fakes.FakeSecretsManager{}

	if _, err := newSMStore(t, fake).Write(context.Background(), "dev", Payload{"SENTRY_DSN": "value-one"}, true); err != nil {
		t.Fatalf("Write error = %v", err)
	}

	if got := countCalls(fake.Calls, "CreateSecret"); got != 1 {
		t.Errorf("CreateSecret calls = %d, want 1", got)
	}
	if calls := countCalls(fake.ReadCalls(), "GetSecretValue"); calls != 0 {
		t.Errorf("replace issued %d GetSecretValue calls, want 0", calls)
	}
}

func TestSMWriteWithoutReadPermissionOnlyWorksWhenReplacing(t *testing.T) {
	fake := &fakes.FakeSecretsManager{}
	fake.SeedSecret(smTestEntry, `{"GRAFANA_URL":"https://grafana.test"}`)
	fake.SetError("GetSecretValue", awsapi.ErrAccessDenied)
	store := newSMStore(t, fake)

	_, mergeErr := store.Write(context.Background(), "dev", Payload{"SENTRY_DSN": "value-one"}, false)
	if !errors.Is(mergeErr, ErrReadForbidden) {
		t.Errorf("merge error = %v, want ErrReadForbidden", mergeErr)
	}
	if calls := fake.MutatingCalls(); len(calls) != 0 {
		t.Errorf("a refused merge wrote %v, want nothing", calls)
	}
	fake.Reset()

	if _, replaceErr := store.Write(context.Background(), "dev", Payload{"SENTRY_DSN": "value-one"}, true); replaceErr != nil {
		t.Fatalf("replace error = %v, want nil", replaceErr)
	}
	if calls := countCalls(fake.ReadCalls(), "GetSecretValue"); calls != 0 {
		t.Errorf("replace issued %d GetSecretValue calls, want 0", calls)
	}
}

func TestSMWriteDeniedKeepsAccessDenied(t *testing.T) {
	fake := &fakes.FakeSecretsManager{}
	fake.SeedSecret(smTestEntry, `{"SENTRY_DSN":"value-one"}`)
	fake.SetError("PutSecretValue", awsapi.ErrAccessDenied)

	_, err := newSMStore(t, fake).Write(context.Background(), "dev", Payload{"SENTRY_DSN": "value-two"}, true)

	if !errors.Is(err, awsapi.ErrAccessDenied) {
		t.Fatalf("Write error = %v, want awsapi.ErrAccessDenied", err)
	}
}

func TestSMListReturnsSortedKeyNames(t *testing.T) {
	fake := &fakes.FakeSecretsManager{}
	fake.SeedSecret(smTestEntry, `{"SENTRY_DSN":"value-one","GRAFANA_AUTH":"value-two"}`)

	keys, err := newSMStore(t, fake).List(context.Background(), "dev")
	if err != nil {
		t.Fatalf("List error = %v", err)
	}
	if want := []string{"GRAFANA_AUTH", "SENTRY_DSN"}; !slices.Equal(keys, want) {
		t.Errorf("List = %v, want %v", keys, want)
	}
}

func TestSMListOfAnAbsentSecretIsEmpty(t *testing.T) {
	keys, err := newSMStore(t, &fakes.FakeSecretsManager{}).List(context.Background(), "dev")
	if err != nil {
		t.Fatalf("List error = %v", err)
	}
	if len(keys) != 0 {
		t.Errorf("List = %v, want no keys", keys)
	}
}
