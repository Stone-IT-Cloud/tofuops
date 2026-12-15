// Package precommit renders, compares and installs the shared pre-commit
// configuration template used by OpenTofu repositories.
package precommit

import (
	"bytes"
	_ "embed"
	"strings"
	"text/template"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// DefaultTFLintConfig is the tflint configuration path rendered when the
// configuration and the command flag leave it empty.
const DefaultTFLintConfig = ".tflint.hcl"

// Pinned repository revisions of the embedded template. Every revision lives
// here so an upgrade happens in one place and is reported as template drift.
const (
	// RevisionPreCommitHooks is the pinned pre-commit-hooks revision.
	RevisionPreCommitHooks = "v5.0.0"
	// RevisionPreCommitTerraform is the pinned antonbabenko/pre-commit-terraform revision.
	RevisionPreCommitTerraform = "v1.108.1"
	// RevisionPreCommitTrivy is the pinned mxab/pre-commit-trivy revision.
	RevisionPreCommitTrivy = "v0.18.0"
	// RevisionPreCommitYamllint is the pinned adrienverge/yamllint revision.
	RevisionPreCommitYamllint = "v1.35.1"
	// RevisionPreCommitMarkdownlint is the pinned igorshubovych/markdownlint-cli revision.
	RevisionPreCommitMarkdownlint = "v0.42.0"
)

//go:embed templates/.pre-commit-config.yaml.tmpl
var templateText string

// RenderOptions configure one rendered template.
type RenderOptions struct {
	// TFLintConfig is the tflint configuration path relative to the repository
	// root; empty renders DefaultTFLintConfig.
	TFLintConfig string
	// WithLinters adds the optional yamllint and markdownlint repositories.
	WithLinters bool
}

// templateData is the value handed to the embedded template.
type templateData struct {
	RevisionHooks        string
	RevisionTerraform    string
	RevisionTrivy        string
	RevisionYamllint     string
	RevisionMarkdownlint string
	TFLintConfig         string
	WithLinters          bool
}

// Render returns the deterministic pre-commit configuration template: LF line
// endings, a trailing newline and every repository revision pinned.
func Render(opts RenderOptions) ([]byte, error) {
	tmpl, err := template.New("pre-commit").Option("missingkey=error").Parse(templateText)
	if err != nil {
		return nil, exitcode.Usagef("parse the pre-commit template: %v", err)
	}
	data := templateData{
		RevisionHooks:        RevisionPreCommitHooks,
		RevisionTerraform:    RevisionPreCommitTerraform,
		RevisionTrivy:        RevisionPreCommitTrivy,
		RevisionYamllint:     RevisionPreCommitYamllint,
		RevisionMarkdownlint: RevisionPreCommitMarkdownlint,
		TFLintConfig:         normalizeTFLintConfig(opts.TFLintConfig),
		WithLinters:          opts.WithLinters,
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, data); err != nil {
		return nil, exitcode.Usagef("render the pre-commit template: %v", err)
	}
	return bytes.ReplaceAll(out.Bytes(), []byte("\r\n"), []byte("\n")), nil
}

// normalizeTFLintConfig resolves the default and keeps the path portable
// inside the __GIT_WORKING_DIR__/ prefix of the rendered argument.
func normalizeTFLintConfig(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return DefaultTFLintConfig
	}
	return strings.ReplaceAll(path, "\\", "/")
}
