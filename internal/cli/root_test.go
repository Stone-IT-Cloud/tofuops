package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

func runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Run(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestHelpListsCommands(t *testing.T) {
	for _, arg := range []string{"--help", "-h"} {
		code, stdout, stderr := runCLI(t, arg)
		if code != exitcode.OK {
			t.Fatalf("%s: exit code = %d, want %d", arg, code, exitcode.OK)
		}
		if stderr != "" {
			t.Errorf("%s: stderr = %q, want empty", arg, stderr)
		}
		for _, want := range []string{"tofuops", "Usage:", "version", "print version, commit and build date"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("%s: stdout does not contain %q:\n%s", arg, want, stdout)
			}
		}
	}
}

func TestUnknownCommandExitsTwo(t *testing.T) {
	code, stdout, stderr := runCLI(t, "deploy")

	if code != exitcode.Usage {
		t.Fatalf("exit code = %d, want %d", code, exitcode.Usage)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, `unknown command "deploy"`) {
		t.Errorf("stderr = %q, want it to name the unknown command", stderr)
	}
	if !strings.Contains(stderr, "Usage:") {
		t.Errorf("stderr = %q, want usage text", stderr)
	}
}

func TestNoArgumentsExitsTwo(t *testing.T) {
	code, stdout, stderr := runCLI(t)

	if code != exitcode.Usage {
		t.Fatalf("exit code = %d, want %d", code, exitcode.Usage)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "Usage:") {
		t.Errorf("stderr = %q, want usage text", stderr)
	}
}

func TestCommandsReturnsSortedNames(t *testing.T) {
	want := []string{"version"}

	if got := Commands(); !slices.Equal(got, want) {
		t.Errorf("Commands() = %v, want %v", got, want)
	}
}

func TestFlagNamesReturnsSortedFlags(t *testing.T) {
	if got, want := FlagNames("version"), []string{"json"}; !slices.Equal(got, want) {
		t.Errorf("FlagNames(version) = %v, want %v", got, want)
	}
	if got := FlagNames("deploy"); got != nil {
		t.Errorf("FlagNames(deploy) = %v, want nil", got)
	}
}

func TestSubcommandHelpExitsZero(t *testing.T) {
	code, stdout, stderr := runCLI(t, "version", "--help")

	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d", code, exitcode.OK)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	for _, want := range []string{"Usage:", "tofuops version [flags]", "-json"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout does not contain %q:\n%s", want, stdout)
		}
	}
}

func TestBadFlagExitsTwo(t *testing.T) {
	code, stdout, stderr := runCLI(t, "version", "--nope")

	if code != exitcode.Usage {
		t.Fatalf("exit code = %d, want %d", code, exitcode.Usage)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "nope") {
		t.Errorf("stderr = %q, want it to name the bad flag", stderr)
	}
}

func TestVersionRejectsPositionalArguments(t *testing.T) {
	code, stdout, stderr := runCLI(t, "version", "extra")

	if code != exitcode.Usage {
		t.Fatalf("exit code = %d, want %d", code, exitcode.Usage)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "version takes no arguments") {
		t.Errorf("stderr = %q, want the positional-argument message", stderr)
	}
}

func failingRegistry(err error) registry {
	return registry{
		"boom": {
			Name:        "boom",
			Description: "always fails",
			NewFlagSet:  func() *flag.FlagSet { return flag.NewFlagSet("boom", flag.ContinueOnError) },
			Run: func(context.Context, *flag.FlagSet, io.Writer, io.Writer) error {
				return err
			},
		},
	}
}

func TestRegistryMapsCodedErrors(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode int
		wantOut  string
	}{
		{"aws", exitcode.AWSf("bucket unreachable"), exitcode.AWS, "tofuops: bucket unreachable\n"},
		{"drift", exitcode.Driftf("drift detected"), exitcode.Drift, "tofuops: drift detected\n"},
		{"findings", exitcode.Findingsf("2 findings"), exitcode.Findings, "tofuops: 2 findings\n"},
		{"plain error", errors.New("broken"), exitcode.Usage, "tofuops: broken\n"},
		{"silent findings", &exitcode.Error{Code: exitcode.Findings}, exitcode.Findings, ""},
	}
	for _, tc := range cases {
		var out, errOut bytes.Buffer
		code := failingRegistry(tc.err).run(context.Background(), []string{"boom"}, &out, &errOut)

		if code != tc.wantCode {
			t.Errorf("%s: exit code = %d, want %d", tc.name, code, tc.wantCode)
		}
		if out.String() != "" {
			t.Errorf("%s: stdout = %q, want empty", tc.name, out.String())
		}
		if errOut.String() != tc.wantOut {
			t.Errorf("%s: stderr = %q, want %q", tc.name, errOut.String(), tc.wantOut)
		}
	}
}

func TestVersionJSONUsageErrorStillEmitsOneDocument(t *testing.T) {
	code, stdout, stderr := runCLI(t, "version", "--json", "extra")

	if code != exitcode.Usage {
		t.Fatalf("exit code = %d, want %d", code, exitcode.Usage)
	}
	if stderr == "" {
		t.Error("stderr is empty, want the human-readable failure")
	}
	want := `{"schema_version":1,"error":"version takes no arguments, got \"extra\""}` + "\n"
	if stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v", err)
	}
	if doc["schema_version"] != float64(1) {
		t.Errorf("schema_version = %v, want 1", doc["schema_version"])
	}
}

func TestHelpDoesNotSwallowAnUnknownFlag(t *testing.T) {
	code, stdout, stderr := runCLI(t, "version", "--help", "--nope")

	if code != exitcode.Usage {
		t.Fatalf("exit code = %d, want %d", code, exitcode.Usage)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "nope") {
		t.Errorf("stderr = %q, want it to name the bad flag", stderr)
	}
}
