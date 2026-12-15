package docscheck

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

// checkYAMLDocument requires a workflow or release config file to unmarshal
// into a non-empty mapping with yaml.v3.
func checkYAMLDocument(path string) error {
	data, err := os.ReadFile(path) //nolint:gosec // workflow or goreleaser file under the test root.
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%s is not valid YAML: %w", path, err)
	}
	if len(doc) == 0 {
		return fmt.Errorf("%s is empty", path)
	}
	return nil
}

func TestWorkflowsAndGoreleaserAreValidYAML(t *testing.T) {
	root := repoRoot(t)
	paths, err := filepath.Glob(filepath.Join(root, ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatalf("glob workflows: %v", err)
	}
	if len(paths) < 4 {
		t.Fatalf("found %d workflow files, want at least 4", len(paths))
	}
	paths = append(paths, filepath.Join(root, ".goreleaser.yaml"), filepath.Join(root, "action.yml"))
	for _, path := range paths {
		if err := checkYAMLDocument(path); err != nil {
			t.Error(err)
		}
	}
}

func TestInvalidWorkflowYAMLIsRejected(t *testing.T) {
	root := writeTree(t, map[string]string{".github/workflows/bad.yml": "on: [pull_request\njobs: {}\n"})
	requireErrorContaining(t, checkYAMLDocument(filepath.Join(root, ".github", "workflows", "bad.yml")), "not valid YAML")
}
