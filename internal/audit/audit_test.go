package audit_test

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/audit"
)

func sampleRecord() audit.Record {
	return audit.Record{
		TS:       "2026-01-02T15:04:05Z",
		Tool:     "tofuops/0.1.0",
		Command:  "setup",
		Project:  "tofuops",
		Account:  "123456789012",
		Region:   "us-east-1",
		Env:      "dev",
		Bucket:   "tofuops-tfstate-123456789012",
		Result:   "ok",
		ExitCode: 0,
	}
}

func newWriter(t *testing.T) *audit.Writer {
	t.Helper()
	w, err := audit.NewWriter(filepath.Join(t.TempDir(), "audit.jsonl"))
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	return w
}

func TestAppendWritesOneJSONLinePerCall(t *testing.T) {
	w := newWriter(t)

	for i := 0; i < 2; i++ {
		if err := w.Append(sampleRecord()); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}

	data, err := os.ReadFile(w.Path) //nolint:gosec // test reads the file it just wrote.
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("audit log has %d lines, want 2", len(lines))
	}
	for i, line := range lines {
		var doc map[string]any
		if err := json.Unmarshal([]byte(line), &doc); err != nil {
			t.Fatalf("line %d is not JSON: %v", i+1, err)
		}
		if doc["command"] != "setup" {
			t.Errorf("line %d command = %v, want setup", i+1, doc["command"])
		}
	}
}

func TestRecordCarriesOnlyTheDocumentedFields(t *testing.T) {
	documented := map[string]bool{
		"ts": true, "tool": true, "command": true, "project": true, "account": true,
		"region": true, "caller_arn": true, "env": true, "plan_sha256": true,
		"state_version_before": true, "state_version_after": true, "bucket": true,
		"store": true, "entry": true, "keys": true, "actions": true,
		"result": true, "exit_code": true, "duration_ms": true,
	}

	for _, rec := range []audit.Record{sampleRecord(), {TS: "t", Tool: "tofuops/dev", Command: "check", Result: "error", ExitCode: 2}} {
		encoded, err := json.Marshal(rec)
		if err != nil {
			t.Fatalf("marshal record: %v", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(encoded, &doc); err != nil {
			t.Fatalf("unmarshal record: %v", err)
		}
		for key := range doc {
			if !documented[key] {
				t.Errorf("record carries undocumented field %q", key)
			}
		}
	}
}

func TestMinimalRecordKeepsTheRequiredFields(t *testing.T) {
	encoded, err := json.Marshal(audit.Record{TS: "t", Tool: "tofuops/dev", Command: "check", Result: "error", ExitCode: 2})
	if err != nil {
		t.Fatalf("marshal record: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(encoded, &doc); err != nil {
		t.Fatalf("unmarshal record: %v", err)
	}
	for _, key := range []string{"ts", "tool", "command", "result", "exit_code"} {
		if _, ok := doc[key]; !ok {
			t.Errorf("record is missing required field %q", key)
		}
	}
	for _, key := range []string{"bucket", "store", "entry", "keys", "actions"} {
		if _, ok := doc[key]; ok {
			t.Errorf("record emitted an empty %s field; omitempty is missing", key)
		}
	}
}

func TestRecordCarriesTheSecretMetadataWithoutValues(t *testing.T) {
	rec := audit.Record{
		TS:       "2026-01-02T15:04:05Z",
		Tool:     "tofuops/dev",
		Command:  "secrets add",
		Env:      "dev",
		Store:    "ssm",
		Entry:    "/linia/tf/dev",
		Keys:     []string{"GRAFANA_URL", "SENTRY_DSN"},
		Actions:  []string{"added SENTRY_DSN", "unchanged GRAFANA_URL"},
		Result:   "ok",
		ExitCode: 0,
	}

	encoded, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal record: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(encoded, &doc); err != nil {
		t.Fatalf("unmarshal record: %v", err)
	}
	if doc["store"] != "ssm" || doc["entry"] != "/linia/tf/dev" {
		t.Errorf("store/entry = %v/%v, want ssm and /linia/tf/dev", doc["store"], doc["entry"])
	}
	for _, field := range []string{"keys", "actions"} {
		items, ok := doc[field].([]any)
		if !ok || len(items) != 2 {
			t.Errorf("%s = %v, want two entries", field, doc[field])
		}
	}
}

func TestConcurrentAppendsProduceValidLines(t *testing.T) {
	w := newWriter(t)
	const writers = 8

	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.Append(sampleRecord()); err != nil {
				t.Errorf("Append: %v", err)
			}
		}()
	}
	wg.Wait()

	records, err := w.ReadLast(writers + 5)
	if err != nil {
		t.Fatalf("ReadLast: %v", err)
	}
	if len(records) != writers {
		t.Errorf("audit log has %d records, want %d", len(records), writers)
	}
}

func TestReadLastReturnsTheLastNAndIgnoresATruncatedTail(t *testing.T) {
	w := newWriter(t)
	for i := 0; i < 3; i++ {
		rec := sampleRecord()
		rec.Command = string(rune('a' + i))
		if err := w.Append(rec); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	file, err := os.OpenFile(w.Path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open audit log: %v", err)
	}
	if _, writeErr := file.WriteString(`{"ts":"trunc`); writeErr != nil {
		t.Fatalf("write truncated line: %v", writeErr)
	}
	if closeErr := file.Close(); closeErr != nil {
		t.Fatalf("close audit log: %v", closeErr)
	}

	// A later append must close the broken line instead of joining it.
	if appendErr := w.Append(sampleRecord()); appendErr != nil {
		t.Fatalf("Append after the truncated tail: %v", appendErr)
	}

	records, err := w.ReadLast(3)

	if err != nil {
		t.Fatalf("ReadLast: %v", err)
	}
	if len(records) != 3 || records[0].Command != "b" || records[1].Command != "c" || records[2].Command != "setup" {
		t.Errorf("ReadLast = %+v, want b, c and the record appended after the truncation", records)
	}
}

func TestReadLastOnAMissingLogReturnsNoRecords(t *testing.T) {
	w := newWriter(t)

	records, err := w.ReadLast(5)

	if err != nil {
		t.Fatalf("ReadLast: %v", err)
	}
	if len(records) != 0 {
		t.Errorf("ReadLast returned %d records, want 0", len(records))
	}
}

func TestProbeCreatesTheDirectoryAndFailsOnAnUnwritablePath(t *testing.T) {
	w := newWriter(t)

	if err := w.Probe(); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	info, err := os.Stat(filepath.Dir(w.Path))
	if err != nil || !info.IsDir() {
		t.Fatalf("Probe did not create the parent directory: %v", err)
	}

	if runtime.GOOS == "windows" {
		t.Skip("directory permissions behave differently on Windows")
	}
	blocked := filepath.Join(t.TempDir(), "audit.jsonl")
	if writeErr := os.WriteFile(blocked, []byte("not a directory\n"), 0o600); writeErr != nil {
		t.Fatalf("write blocker: %v", writeErr)
	}
	notADir, newErr := audit.NewWriter(filepath.Join(blocked, "audit.jsonl"))
	if newErr != nil {
		t.Fatalf("NewWriter: %v", newErr)
	}

	probeErr := notADir.Probe()

	if probeErr == nil || !strings.Contains(probeErr.Error(), blocked) {
		t.Fatalf("Probe error = %v, want it to name %s", probeErr, blocked)
	}
}

func TestResolvePathPrecedence(t *testing.T) {
	t.Setenv(audit.EnvAuditLog, "/tmp/explicit.jsonl")
	if got := audit.ResolvePath(); got != "/tmp/explicit.jsonl" {
		t.Errorf("ResolvePath with %s = %q", audit.EnvAuditLog, got)
	}

	t.Setenv(audit.EnvAuditLog, "")
	t.Setenv("XDG_STATE_HOME", "/tmp/xdg-state")
	if got := audit.ResolvePath(); got != filepath.Join("/tmp/xdg-state", "tofuops", "audit.jsonl") {
		t.Errorf("ResolvePath with XDG_STATE_HOME = %q", got)
	}

	t.Setenv("XDG_STATE_HOME", "")
	got := audit.ResolvePath()
	if !strings.HasSuffix(got, filepath.Join("tofuops", "audit.jsonl")) {
		t.Errorf("ResolvePath fallback = %q, want it to end in tofuops/audit.jsonl", got)
	}
}

func TestResolvePathKeepsTheStreamMarker(t *testing.T) {
	t.Setenv(audit.EnvAuditLog, "-")

	if got := audit.ResolvePath(); got != "-" {
		t.Errorf("ResolvePath() = %q, want -", got)
	}
}

func TestNewStreamWriterEmitsValidJSONLAndProbesWithoutFilesystem(t *testing.T) {
	var buf bytes.Buffer
	w := audit.NewStreamWriter(&buf)

	if err := w.Probe(); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := w.Append(sampleRecord()); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("stream emitted %d lines, want 2", len(lines))
	}
	for i, line := range lines {
		var rec audit.Record
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("line %d is not JSON: %v (%q)", i+1, err, line)
		}
		if rec.Command != "setup" || rec.ExitCode != 0 {
			t.Errorf("line %d record = %+v, want the sample setup record", i+1, rec)
		}
	}
}

func TestNewWriterWithDashStreamsToStdoutAndProbesWithoutFilesystem(t *testing.T) {
	oldStdout := os.Stdout
	r, pipeWriter, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = pipeWriter
	t.Cleanup(func() {
		os.Stdout = oldStdout
		_ = r.Close()
	})
	missingDir := filepath.Join(t.TempDir(), "should-not-exist")
	t.Setenv("XDG_STATE_HOME", missingDir)
	t.Setenv(audit.EnvAuditLog, "-")

	w, err := audit.NewWriter("")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	if w.Path != "-" {
		t.Errorf("Path = %q, want -", w.Path)
	}
	if probeErr := w.Probe(); probeErr != nil {
		t.Fatalf("Probe: %v", probeErr)
	}
	if _, statErr := os.Stat(missingDir); !os.IsNotExist(statErr) {
		t.Errorf("Probe touched the filesystem: stat error = %v", statErr)
	}
	if appendErr := w.Append(sampleRecord()); appendErr != nil {
		t.Fatalf("Append: %v", appendErr)
	}
	if closeErr := pipeWriter.Close(); closeErr != nil {
		t.Fatalf("close pipe: %v", closeErr)
	}
	data, readErr := io.ReadAll(r)
	if readErr != nil {
		t.Fatalf("read pipe: %v", readErr)
	}
	var rec audit.Record
	if unmarshalErr := json.Unmarshal(bytes.TrimSpace(data), &rec); unmarshalErr != nil {
		t.Fatalf("stdout is not one JSONL record: %v (%q)", unmarshalErr, data)
	}
	if rec.Command != "setup" {
		t.Errorf("record command = %q, want setup", rec.Command)
	}
}

func TestNewWriterDefaultsToResolvedPath(t *testing.T) {
	t.Setenv(audit.EnvAuditLog, filepath.Join(t.TempDir(), "resolved.jsonl"))

	w, err := audit.NewWriter("")

	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	if w.Path != os.Getenv(audit.EnvAuditLog) {
		t.Errorf("Path = %q, want the resolved %q", w.Path, os.Getenv(audit.EnvAuditLog))
	}
}
