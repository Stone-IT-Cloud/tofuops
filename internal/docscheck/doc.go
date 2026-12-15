// Package docscheck holds the documentation-drift gates: tests that compare the
// shipped documents against the binary's commands, flags, environment
// variables, configuration schema, check catalogue and workflows. The package
// ships no production code; a stale document fails `go test ./...`, the CI
// `docs` job and the pre-commit `docs-gate` hook.
package docscheck
