package workflows

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func repoPath(parts ...string) string {
	joined := filepath.Join(append([]string{"..", ".."}, parts...)...)
	abs, err := filepath.Abs(joined)
	if err != nil {
		return joined
	}
	return abs
}

func readFile(t *testing.T, parts ...string) string {
	t.Helper()
	path := repoPath(parts...)
	data, err := os.ReadFile(path) //nolint:gosec // test helper: paths are repository-relative constants.
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func loadYAML(t *testing.T, parts ...string) map[string]any {
	t.Helper()
	path := repoPath(parts...)
	data, err := os.ReadFile(path) //nolint:gosec // test helper: paths are repository-relative constants.
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%s is not valid YAML: %v", path, err)
	}
	if len(doc) == 0 {
		t.Fatalf("%s is empty", path)
	}
	return doc
}

func childMap(t *testing.T, node map[string]any, key string) map[string]any {
	t.Helper()
	child, ok := node[key].(map[string]any)
	if !ok {
		t.Fatalf("key %q is missing or not a mapping", key)
	}
	return child
}

func childList(t *testing.T, node map[string]any, key string) []any {
	t.Helper()
	child, ok := node[key].([]any)
	if !ok {
		t.Fatalf("key %q is missing or not a list", key)
	}
	return child
}

func stringList(t *testing.T, node map[string]any, key string) []string {
	t.Helper()
	items := childList(t, node, key)
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("key %q holds a non-string item %v", key, item)
		}
		out = append(out, s)
	}
	return out
}

func childString(t *testing.T, node map[string]any, key string) string {
	t.Helper()
	s, ok := node[key].(string)
	if !ok {
		t.Fatalf("key %q is missing or not a string", key)
	}
	return s
}

func lookupInt(t *testing.T, root map[string]any, keys ...string) int {
	t.Helper()
	node := root
	for _, key := range keys[:len(keys)-1] {
		node = childMap(t, node, key)
	}
	leaf := keys[len(keys)-1]
	switch v := node[leaf].(type) {
	case int:
		return v
	case string:
		n, err := strconv.Atoi(v)
		if err != nil {
			t.Fatalf("%s is not a number: %q", strings.Join(keys, "."), v)
		}
		return n
	default:
		t.Fatalf("%s is missing or not a number: %v", strings.Join(keys, "."), node[leaf])
		return 0
	}
}

// onSection returns the workflow trigger block. Some YAML parsers read the bare
// key "on" as the boolean true, so both spellings are accepted.
func onSection(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	for _, key := range []string{"on", "true"} {
		if block, ok := doc[key].(map[string]any); ok {
			return block
		}
	}
	t.Fatalf("workflow has no 'on' block: %v", sortedKeys(doc))
	return nil
}

func sortedKeys(node map[string]any) []string {
	keys := make([]string, 0, len(node))
	for key := range node {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func jobNames(t *testing.T, workflow map[string]any) []string {
	t.Helper()
	jobs := childMap(t, workflow, "jobs")
	return sortedKeys(jobs)
}

func jobText(t *testing.T, workflow map[string]any, name string) string {
	t.Helper()
	encoded, err := yaml.Marshal(childMap(t, childMap(t, workflow, "jobs"), name))
	if err != nil {
		t.Fatalf("marshal job %s: %v", name, err)
	}
	return string(encoded)
}

var usesLine = regexp.MustCompile(`(?m)^\s*(?:-\s*)?uses:\s*(\S+)(.*)$`)

func usesLines(t *testing.T, content string) []string {
	t.Helper()
	matches := usesLine.FindAllStringSubmatch(content, -1)
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		out = append(out, match[1]+"|"+strings.TrimSpace(match[2]))
	}
	return out
}

func containsAll(t *testing.T, haystack string, needles []string) {
	t.Helper()
	for _, needle := range needles {
		if !strings.Contains(haystack, needle) {
			t.Errorf("missing %q", needle)
		}
	}
}

func containsNone(t *testing.T, haystack string, needles []string) {
	t.Helper()
	lower := strings.ToLower(haystack)
	for _, needle := range needles {
		if strings.Contains(lower, strings.ToLower(needle)) {
			t.Errorf("must not contain %q", needle)
		}
	}
}

func assertSetEqual(t *testing.T, got, want []string) {
	t.Helper()
	gotCopy, wantCopy := slices.Clone(got), slices.Clone(want)
	slices.Sort(gotCopy)
	slices.Sort(wantCopy)
	if !slices.Equal(gotCopy, wantCopy) {
		t.Errorf("got %v, want %v", got, want)
	}
}
