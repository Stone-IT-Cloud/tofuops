package cli

import (
	"encoding/json"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

func setBuildInfo(t *testing.T, v, c, d string) {
	t.Helper()
	prevVersion, prevCommit, prevDate := version, commit, date
	version, commit, date = v, c, d
	t.Cleanup(func() { version, commit, date = prevVersion, prevCommit, prevDate })
}

func TestVersionTextOutput(t *testing.T) {
	setBuildInfo(t, "1.2.3", "abc1234", "2026-01-02")

	code, stdout, stderr := runCLI(t, "version")

	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d", code, exitcode.OK)
	}
	want := "tofuops 1.2.3 (commit abc1234, built 2026-01-02) — MIT License\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
}

func TestVersionJSONOutput(t *testing.T) {
	setBuildInfo(t, "1.2.3", "abc1234", "2026-01-02")

	code, stdout, stderr := runCLI(t, "version", "--json")

	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d", code, exitcode.OK)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	want := `{"schema_version":1,"version":"1.2.3","commit":"abc1234","date":"2026-01-02","license":"MIT"}` + "\n"
	if stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v", err)
	}
	if doc["schema_version"] != float64(1) {
		t.Errorf("schema_version = %v, want 1", doc["schema_version"])
	}
}

func TestVersionDefaultsAreDevelopmentValues(t *testing.T) {
	setBuildInfo(t, "dev", "none", "unknown")

	code, stdout, _ := runCLI(t, "version")

	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d", code, exitcode.OK)
	}
	want := "tofuops dev (commit none, built unknown) — MIT License\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}
