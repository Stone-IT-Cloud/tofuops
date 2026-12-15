package workflows

import (
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/cli"
)

// TestPreCommitDocsCoverBothCommandsAndTheirFlags keeps commands.md complete
// for the two precommit commands.
func TestPreCommitDocsCoverBothCommandsAndTheirFlags(t *testing.T) {
	content := readFile(t, "docs", "user", "commands.md")
	if !slices.Contains(cli.Commands(), "precommit") {
		t.Fatal("the precommit command group is not registered")
	}
	for _, name := range []string{"precommit install", "precommit template"} {
		if !strings.Contains(content, "## "+name+"\n") {
			t.Errorf("docs/user/commands.md has no %q section", name)
		}
		for _, flag := range cli.FlagNames(name) {
			if !strings.Contains(content, "--"+flag) {
				t.Errorf("docs/user/commands.md does not document --%s of %s", flag, name)
			}
		}
	}
}

// TestPreCommitDocsCoverConfigAndTemplateOwnership keeps the configuration
// schema and the developer guide aligned with the template contract.
func TestPreCommitDocsCoverConfigAndTemplateOwnership(t *testing.T) {
	configDoc := readFile(t, "docs", "user", "configuration.md")
	containsAll(t, configDoc, []string{"repo.pre_commit.tflint_config"})

	arch := readFile(t, "docs", "developer", "architecture.md")
	containsAll(t, arch, []string{
		"## Pre-commit template",
		"internal/precommit/templates/.pre-commit-config.yaml.tmpl",
		"//go:embed",
		"internal/precommit/template.go",
	})
}
