package docscheck

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/check"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
)

const (
	configurationDoc = "docs/user/configuration.md"
	checksDoc        = "docs/user/checks.md"
)

// collectConfigFields walks the yaml-tagged structs and records every dotted
// field path.
func collectConfigFields(typ reflect.Type, prefix string, out *[]string) {
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		return
	}
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		name := strings.Split(field.Tag.Get("yaml"), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		child := field.Type
		for child.Kind() == reflect.Pointer || child.Kind() == reflect.Slice {
			child = child.Elem()
		}
		if child.Kind() == reflect.Struct {
			collectConfigFields(child, path, out)
			continue
		}
		*out = append(*out, path)
	}
}

// configFieldPaths returns every yaml field path of the configuration schema.
func configFieldPaths() []string {
	var fields []string
	collectConfigFields(reflect.TypeOf(config.Config{}), "", &fields)
	return fields
}

// checkConfigFields requires every field of the config schema to appear in
// docs/user/configuration.md.
func checkConfigFields(root string) error {
	doc, err := readDoc(root, configurationDoc)
	if err != nil {
		return err
	}
	var errs []error
	for _, field := range configFieldPaths() {
		if !strings.Contains(doc, field) {
			errs = append(errs, fmt.Errorf("%s does not document field %s", configurationDoc, field))
		}
	}
	return errors.Join(errs...)
}

// checkConfigExample requires at least one fenced yaml block in
// docs/user/configuration.md and that every one loads with config.LoadBytes.
func checkConfigExample(root string) error {
	doc, err := readDoc(root, configurationDoc)
	if err != nil {
		return err
	}
	blocks := fencedBlocks(doc, "yaml")
	if len(blocks) == 0 {
		return fmt.Errorf("%s has no fenced yaml example", configurationDoc)
	}
	var errs []error
	for i, block := range blocks {
		if _, err := config.LoadBytes([]byte(block), configurationDoc); err != nil {
			errs = append(errs, fmt.Errorf("%s yaml example %d does not load: %w", configurationDoc, i+1, err))
		}
	}
	return errors.Join(errs...)
}

// firstDifference describes the first differing line of two documents.
func firstDifference(got, want string) string {
	gotLines := strings.Split(got, "\n")
	wantLines := strings.Split(want, "\n")
	for i := 0; i < len(gotLines) && i < len(wantLines); i++ {
		if gotLines[i] != wantLines[i] {
			return fmt.Sprintf("line %d: got %q, want %q", i+1, gotLines[i], wantLines[i])
		}
	}
	return fmt.Sprintf("got %d lines, want %d", len(gotLines), len(wantLines))
}

// checkChecksDoc requires docs/user/checks.md to equal the Markdown catalogue
// rendered by the binary.
func checkChecksDoc(root string) error {
	doc, err := readDoc(root, checksDoc)
	if err != nil {
		return err
	}
	want := check.RenderMarkdown()
	if doc != want {
		return fmt.Errorf("%s does not equal check --list --markdown: %s", checksDoc, firstDifference(doc, want))
	}
	return nil
}

func TestConfigurationDocCoversEveryConfigField(t *testing.T) {
	mustPass(t, checkConfigFields(repoRoot(t)))
}

func TestConfigurationDocDriftFailsOnAMissingField(t *testing.T) {
	root := repoRoot(t)
	doc := readRepo(t, root, configurationDoc)
	mutated := replaceOnce(t, doc, "repo.min_tofu_version", "repo.min_version")
	assertDrift(t, checkConfigFields, configurationDoc, mutated, "repo.min_tofu_version")
}

func TestConfigurationExampleLoadsWithConfigLoadBytes(t *testing.T) {
	mustPass(t, checkConfigExample(repoRoot(t)))
}

func TestConfigurationDriftFailsOnAnInvalidYAMLExample(t *testing.T) {
	root := repoRoot(t)
	doc := readRepo(t, root, configurationDoc)
	mutated := replaceOnce(t, doc, "schema_version: 1", "schema_version: 99")
	assertDrift(t, checkConfigExample, configurationDoc, mutated, "does not load")
}

func TestChecksDocEqualsTheRenderedCatalogue(t *testing.T) {
	mustPass(t, checkChecksDoc(repoRoot(t)))
}

func TestChecksDocDriftFailsWhenARowChanges(t *testing.T) {
	root := repoRoot(t)
	doc := readRepo(t, root, checksDoc)
	mutated := replaceOnce(t, doc, "| BK-002 | FAIL |", "| BK-002 | WARN |")
	assertDrift(t, checkChecksDoc, checksDoc, mutated, checksDoc)
}
