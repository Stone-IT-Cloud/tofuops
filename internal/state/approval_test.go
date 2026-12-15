package state_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/state"
)

const (
	approvalResource = "dev"
	// allowDestroyEnv mirrors state.EnvAllowDestroy so the test does not hide a
	// typo in the public constant.
	allowDestroyEnv = "TOFUOPS_ALLOW_DESTROY"
)

// requireExitCode asserts that err carries a specific process exit code.
func requireExitCode(t *testing.T, err error, want int) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want exit code %d", want)
	}
	var coded *exitcode.Error
	if !errors.As(err, &coded) {
		t.Fatalf("error %v is not an exitcode.Error", err)
	}
	if coded.Code != want {
		t.Fatalf("exit code = %d, want %d (%v)", coded.Code, want, err)
	}
}

func TestRequireAllowsEnvironmentFlagWithMatchingConfirmation(t *testing.T) {
	t.Setenv(allowDestroyEnv, "1")

	if err := state.Require(state.Approval{Resource: approvalResource, Confirmed: true}); err != nil {
		t.Fatalf("Require = %v, want nil", err)
	}
}

func TestRequireRejectsEnvironmentFlagWithoutMatchingConfirmation(t *testing.T) {
	t.Setenv(allowDestroyEnv, "1")

	err := state.Require(state.Approval{Resource: approvalResource})

	requireExitCode(t, err, exitcode.Usage)
	if !strings.Contains(err.Error(), "--confirm") {
		t.Errorf("error = %q, want it to name the missing --confirm", err)
	}
}

func TestRequireNonInteractiveWithoutEnvironmentFailsWithExactMessage(t *testing.T) {
	t.Setenv(allowDestroyEnv, "")

	err := state.Require(state.Approval{Resource: approvalResource, Confirmed: true})

	requireExitCode(t, err, exitcode.Usage)
	want := "destructive operation requires a TTY confirmation or TOFUOPS_ALLOW_DESTROY=1 with --confirm=<resource>"
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
}

func TestRequireInteractiveConfirmation(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		wantErr  string
		wantCode int
	}{
		{"match", "dev\n", "", exitcode.OK},
		{"match after trim", "  dev  \n", "", exitcode.OK},
		{"mismatch", "prod\n", `approval aborted: expected "dev"`, exitcode.Usage},
		{"empty", "\n", `approval aborted: expected "dev"`, exitcode.Usage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(allowDestroyEnv, "")
			var out bytes.Buffer
			err := state.Require(state.Approval{
				Resource:    approvalResource,
				Prompt:      "confirm dev: ",
				Stdin:       strings.NewReader(tc.input),
				Stdout:      &out,
				Interactive: true,
			})
			if !strings.Contains(out.String(), "confirm dev: ") {
				t.Errorf("stdout = %q, want the prompt", out.String())
			}
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Require = %v, want nil", err)
				}
				return
			}
			requireExitCode(t, err, tc.wantCode)
			if err.Error() != tc.wantErr {
				t.Errorf("error = %q, want %q", err, tc.wantErr)
			}
		})
	}
}
