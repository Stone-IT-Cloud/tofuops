package vault

import (
	"slices"
	"strings"
	"testing"
)

func TestParseJSONRejectsNonObjectInput(t *testing.T) {
	for _, input := range []string{`["a"]`, `"text"`, `1`, `null`, `not json`} {
		_, err := ParseJSON([]byte(input))
		if err == nil {
			t.Errorf("ParseJSON(%s) succeeded, want an error", input)
			continue
		}
		if !strings.Contains(err.Error(), msgPayloadObject) {
			t.Errorf("ParseJSON(%s) error = %q, want it to state %q", input, err, msgPayloadObject)
		}
	}
}

func TestParseJSONRejectsNonStringValues(t *testing.T) {
	_, err := ParseJSON([]byte(`{"SENTRY_DSN": 42}`))
	if err == nil || !strings.Contains(err.Error(), "SENTRY_DSN") {
		t.Fatalf("ParseJSON error = %v, want it to name SENTRY_DSN", err)
	}
}

func TestParseJSONRejectsAnInvalidKey(t *testing.T) {
	for _, raw := range []string{`{"1BAD": "value-one"}`, `{"BAD-KEY": "value-one"}`, `{"": "value-one"}`} {
		_, err := ParseJSON([]byte(raw))
		if err == nil {
			t.Errorf("ParseJSON(%s) succeeded, want an error", raw)
		}
	}
}

func TestParseJSONRejectsNewlinesInValues(t *testing.T) {
	want := "value for SENTRY_DSN contains a newline, which is not supported by the TF_VAR export container"
	for _, raw := range []string{`{"SENTRY_DSN": "a\nb"}`, `{"SENTRY_DSN": "a\rb"}`} {
		_, err := ParseJSON([]byte(raw))
		if err == nil || err.Error() != want {
			t.Errorf("ParseJSON(%s) error = %v, want %q", raw, err, want)
		}
	}
}

func TestParseJSONAcceptsAnEmptyObjectAndEmptyValues(t *testing.T) {
	empty, err := ParseJSON([]byte(`{}`))
	if err != nil {
		t.Fatalf("ParseJSON({}) error = %v, want nil", err)
	}
	if len(empty) != 0 {
		t.Errorf("ParseJSON({}) = %v, want an empty payload", empty)
	}
	payload, err := ParseJSON([]byte(`{"GRAFANA_URL": "", "A_1": "value-one"}`))
	if err != nil {
		t.Fatalf("ParseJSON error = %v, want nil", err)
	}
	if got := payload["GRAFANA_URL"]; got != "" {
		t.Errorf("GRAFANA_URL = %q, want an empty value", got)
	}
	if got := payload["A_1"]; got != "value-one" {
		t.Errorf("A_1 = %q, want value-one", got)
	}
}

func TestNamesAreSorted(t *testing.T) {
	payload := Payload{"SENTRY_DSN": "v", "GRAFANA_AUTH": "v", "GRAFANA_URL": "v"}
	want := []string{"GRAFANA_AUTH", "GRAFANA_URL", "SENTRY_DSN"}
	if got := payload.Names(); !slices.Equal(got, want) {
		t.Errorf("Names() = %v, want %v", got, want)
	}
}

func TestMergeKeepsUntouchedKeysAndSortsActions(t *testing.T) {
	current := Payload{"GRAFANA_URL": "https://grafana.test", "GRAFANA_AUTH": "old", "KEEP_ME": "kept"}
	desired := Payload{"SENTRY_DSN": "value-one", "GRAFANA_AUTH": "new", "GRAFANA_URL": "https://grafana.test"}

	merged, actions := Merge(current, desired)

	wantMerged := Payload{
		"GRAFANA_URL": "https://grafana.test", "GRAFANA_AUTH": "new",
		"KEEP_ME": "kept", "SENTRY_DSN": "value-one",
	}
	if len(merged) != len(wantMerged) {
		t.Fatalf("merged = %v, want %v", merged, wantMerged)
	}
	for key, want := range wantMerged {
		if merged[key] != want {
			t.Errorf("merged[%s] = %q, want %q", key, merged[key], want)
		}
	}
	wantActions := []Action{
		{Key: "GRAFANA_AUTH", Kind: Updated},
		{Key: "GRAFANA_URL", Kind: Unchanged},
		{Key: "SENTRY_DSN", Kind: Added},
	}
	if !slices.Equal(actions, wantActions) {
		t.Errorf("actions = %v, want %v", actions, wantActions)
	}
}

func TestDiffReportsOnlyTheDesiredKeys(t *testing.T) {
	current := Payload{"KEEP_ME": "kept"}
	desired := Payload{"SENTRY_DSN": "value-one"}

	want := []Action{{Key: "SENTRY_DSN", Kind: Added}}
	if got := Diff(current, desired); !slices.Equal(got, want) {
		t.Errorf("Diff() = %v, want %v", got, want)
	}
	if got := Diff(nil, desired); !slices.Equal(got, want) {
		t.Errorf("Diff(nil, desired) = %v, want %v", got, want)
	}
}

func TestValidateKeysReportsUnknownKeys(t *testing.T) {
	payload := Payload{"SENTRY_DSN": "v", "GRAFANA_URL": "v"}

	unknown, err := ValidateKeys(payload, []string{"SENTRY_DSN"}, false)
	if got, want := unknown, []string{"GRAFANA_URL"}; !slices.Equal(got, want) {
		t.Errorf("unknown = %v, want %v", got, want)
	}
	if err == nil || !strings.Contains(err.Error(), "GRAFANA_URL") {
		t.Errorf("err = %v, want it to name GRAFANA_URL", err)
	}

	unknown, err = ValidateKeys(payload, []string{"SENTRY_DSN"}, true)
	if got, want := unknown, []string{"GRAFANA_URL"}; !slices.Equal(got, want) {
		t.Errorf("unknown with allowUnknown = %v, want %v", got, want)
	}
	if err != nil {
		t.Errorf("err with allowUnknown = %v, want nil", err)
	}

	unknown, err = ValidateKeys(payload, []string{"GRAFANA_URL", "SENTRY_DSN"}, false)
	if len(unknown) != 0 || err != nil {
		t.Errorf("ValidateKeys(declared) = %v, %v; want no unknown keys and no error", unknown, err)
	}
}
