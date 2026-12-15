// Package state owns the state-safety helpers of tofuops: the approval
// contract, the fail-closed state backup, version listing and restore, and the
// S3 lock status and release helpers.
package state

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// EnvAllowDestroy names the environment variable that allows a non-interactive
// destructive run together with a matching --confirm flag.
const EnvAllowDestroy = "TOFUOPS_ALLOW_DESTROY"

// Approval is the confirmation input of a destructive operation. Require is
// the single owner of the TOFUOPS_ALLOW_DESTROY contract: an operator either
// confirms interactively at a TTY or sets the environment variable together
// with a Confirmed --confirm=<resource> flag.
type Approval struct {
	// Resource is the exact value the operator must confirm.
	Resource string
	// Prompt is written to Stdout before reading the interactive answer.
	Prompt string
	// Stdin supplies the interactive answer.
	Stdin io.Reader
	// Stdout receives the prompt and any operator-facing confirmation output.
	Stdout io.Writer
	// Interactive marks that Stdin is a TTY and the operator can answer.
	Interactive bool
	// Confirmed reports whether the caller verified --confirm equals Resource.
	Confirmed bool
}

// Require enforces the approval contract. It is the only place that reads
// TOFUOPS_ALLOW_DESTROY. A non-interactive run succeeds only when the
// environment variable equals "1" and the caller supplied a matching
// confirmation; an interactive run prompts and compares the trimmed answer to
// Resource exactly. Every refusal is a usage error (exit 2).
func Require(a Approval) error {
	allowDestroy := os.Getenv(EnvAllowDestroy) == "1"
	if allowDestroy && a.Confirmed {
		return nil
	}
	if a.Interactive {
		return confirmInteractive(a)
	}
	if allowDestroy {
		return exitcode.Usagef("--confirm=<resource> is required with %s=1", EnvAllowDestroy)
	}
	return exitcode.Usagef("destructive operation requires a TTY confirmation or %s=1 with --confirm=<resource>", EnvAllowDestroy)
}

// confirmInteractive writes the prompt and compares the trimmed answer to the
// resource name.
func confirmInteractive(a Approval) error {
	stdout := a.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	if a.Prompt != "" {
		_, _ = io.WriteString(stdout, a.Prompt)
	}
	stdin := a.Stdin
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) && line == "" {
		return exitcode.Usagef("read approval: %v", err)
	}
	if strings.TrimSpace(line) != a.Resource {
		return exitcode.Usagef("approval aborted: expected %q", a.Resource)
	}
	return nil
}
