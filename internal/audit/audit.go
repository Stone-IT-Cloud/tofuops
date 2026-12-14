// Package audit writes the append-only JSONL audit log every mutating command
// records. The record schema carries no free-form field, so a secret value has
// nowhere to land: only key names, stores, environments and actions are kept.
package audit

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// EnvAuditLog names the environment variable that overrides the audit log path.
const EnvAuditLog = "TOFUOPS_AUDIT_LOG"

// Record is one line of the audit log. Every field except ts, tool, command,
// result and exit_code is omitted when empty. Store, Entry, Keys and Actions
// describe a secret operation by name only: the schema has no field that can
// carry a payload value.
type Record struct {
	TS                 string   `json:"ts"`
	Tool               string   `json:"tool"`
	Command            string   `json:"command"`
	Project            string   `json:"project,omitempty"`
	Account            string   `json:"account,omitempty"`
	Region             string   `json:"region,omitempty"`
	CallerARN          string   `json:"caller_arn,omitempty"`
	Env                string   `json:"env,omitempty"`
	PlanSHA256         string   `json:"plan_sha256,omitempty"`
	StateVersionBefore string   `json:"state_version_before,omitempty"`
	StateVersionAfter  string   `json:"state_version_after,omitempty"`
	Bucket             string   `json:"bucket,omitempty"`
	Store              string   `json:"store,omitempty"`
	Entry              string   `json:"entry,omitempty"`
	Keys               []string `json:"keys,omitempty"`
	Actions            []string `json:"actions,omitempty"`
	Result             string   `json:"result"`
	ExitCode           int      `json:"exit_code"`
	DurationMS         int64    `json:"duration_ms,omitempty"`
}

// ResolvePath returns the audit log path: $TOFUOPS_AUDIT_LOG when set, else
// $XDG_STATE_HOME/tofuops/audit.jsonl, else ~/.local/state/tofuops/audit.jsonl
// (and %LOCALAPPDATA%\tofuops\audit.jsonl on Windows).
func ResolvePath() string {
	if path := os.Getenv(EnvAuditLog); path != "" {
		return path
	}
	if root := os.Getenv("XDG_STATE_HOME"); root != "" {
		return filepath.Join(root, "tofuops", "audit.jsonl")
	}
	if runtime.GOOS == "windows" {
		if root := os.Getenv("LOCALAPPDATA"); root != "" {
			return filepath.Join(root, "tofuops", "audit.jsonl")
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "tofuops", "audit.jsonl")
}

// Writer appends records to one audit log file.
type Writer struct {
	Path string
	mu   sync.Mutex
}

// NewWriter returns a writer for path; an empty path resolves through ResolvePath.
func NewWriter(path string) (*Writer, error) {
	if path == "" {
		path = ResolvePath()
	}
	if path == "" {
		return nil, exitcode.Usagef("audit log path could not be resolved; set %s", EnvAuditLog)
	}
	return &Writer{Path: path}, nil
}

// Probe verifies that the audit log can be written before any mutating work
// starts, creating its parent directory with mode 0700.
func (w *Writer) Probe() error {
	dir := filepath.Dir(w.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return exitcode.Usagef("audit log directory %s is not writable: %v", dir, err)
	}
	file, err := os.OpenFile(w.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // audit log mode is fixed by the contract.
	if err != nil {
		return exitcode.Usagef("audit log %s is not writable: %v", w.Path, err)
	}
	if err := file.Close(); err != nil {
		return exitcode.Usagef("audit log %s is not closable: %v", w.Path, err)
	}
	return nil
}

// Append writes rec as one JSON line.
func (w *Writer) Append(rec Record) error {
	line, err := json.Marshal(rec)
	if err != nil {
		return exitcode.AWSf("encode audit record: %v", err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	file, err := os.OpenFile(w.Path, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // audit log mode is fixed by the contract.
	if err != nil {
		return exitcode.Usagef("open audit log %s: %v", w.Path, err)
	}
	// A record left half-written by an interrupted append must not swallow this one.
	if info, statErr := file.Stat(); statErr == nil && info.Size() > 0 {
		last := make([]byte, 1)
		if _, readErr := file.ReadAt(last, info.Size()-1); readErr == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	if _, err := file.Write(append(line, '\n')); err != nil {
		_ = file.Close()
		return exitcode.AWSf("write audit log %s: %v", w.Path, err)
	}
	if err := file.Close(); err != nil {
		return exitcode.AWSf("close audit log %s: %v", w.Path, err)
	}
	return nil
}

// ReadLast returns the last n records in file order. A line left half-written
// by an interrupted append is skipped.
func (w *Writer) ReadLast(n int) ([]Record, error) {
	data, err := os.ReadFile(w.Path) //nolint:gosec // the audit log path is owned by this writer.
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, exitcode.AWSf("read audit log %s: %v", w.Path, err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	records := make([]Record, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec Record
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			// A line left half-written by an interrupted append is skipped.
			continue
		}
		records = append(records, rec)
	}
	if n > 0 && len(records) > n {
		records = records[len(records)-n:]
	}
	return records, nil
}
