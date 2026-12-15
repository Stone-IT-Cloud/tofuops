package docscheck

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// repoRoot returns the absolute path of the repository under test.
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve the test file path")
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

// readRepo reads one repository document from the real repository.
func readRepo(t *testing.T, root, relative string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relative))) //nolint:gosec // test helper reads a repository document.
	if err != nil {
		t.Fatalf("read %s: %v", relative, err)
	}
	return string(data)
}

// readDoc reads a document and turns a missing file into a drift error.
func readDoc(root, relative string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relative))) //nolint:gosec // the path is a repository document under the test root.
	if err != nil {
		return "", fmt.Errorf("read %s: %w", relative, err)
	}
	return string(data), nil
}

// writeTree creates a throwaway root holding the given slash-separated files.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for relative, content := range files {
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("create %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil { //nolint:gosec // test fixture inside t.TempDir.
			t.Fatalf("write %s: %v", path, err)
		}
	}
	return root
}

// replaceOnce applies one fixture mutation and fails when it did not apply.
func replaceOnce(t *testing.T, content, old, replacement string) string {
	t.Helper()
	mutated := strings.Replace(content, old, replacement, 1)
	if mutated == content {
		t.Fatalf("fixture mutation %q did not apply", old)
	}
	return mutated
}

// assertDrift writes a single mutated document into a temp root and requires
// the check to reject it for the expected reason.
func assertDrift(t *testing.T, check func(string) error, relative, mutated, want string) {
	t.Helper()
	root := writeTree(t, map[string]string{relative: mutated})
	requireErrorContaining(t, check(root), want)
}

// requireErrorContaining fails when the check accepted stale input or reported
// a different problem.
func requireErrorContaining(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("drift check accepted a stale document, want an error containing %q", want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("drift error %q does not mention %q", err, want)
	}
}

// mustPass fails when a drift check reports a problem on the real repository.
func mustPass(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Errorf("unexpected documentation drift: %v", err)
	}
}

// fencedBlocks returns the body of every fenced block tagged with language.
func fencedBlocks(content, language string) []string {
	var blocks []string
	var current []string
	fenced := false
	lang := ""
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if fenced {
				fenced = false
				if lang == language {
					blocks = append(blocks, strings.Join(current, "\n")+"\n")
				}
				continue
			}
			fenced = true
			lang = strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
			current = current[:0]
			continue
		}
		if fenced {
			current = append(current, line)
		}
	}
	return blocks
}
