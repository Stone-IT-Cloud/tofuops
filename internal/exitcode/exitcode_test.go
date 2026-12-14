package exitcode_test

import (
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

func TestCodes(t *testing.T) {
	cases := []struct {
		name string
		got  int
		want int
	}{
		{"OK", exitcode.OK, 0},
		{"Findings", exitcode.Findings, 1},
		{"Usage", exitcode.Usage, 2},
		{"Drift", exitcode.Drift, 3},
		{"AWS", exitcode.AWS, 4},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}

func TestConstructorsSetCodeAndMessage(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code int
		msg  string
	}{
		{"Usagef", exitcode.Usagef("bad flag %q", "--nope"), exitcode.Usage, `bad flag "--nope"`},
		{"AWSf", exitcode.AWSf("bucket %s unreachable", "state"), exitcode.AWS, "bucket state unreachable"},
		{"Driftf", exitcode.Driftf("drift in %d resources", 2), exitcode.Drift, "drift in 2 resources"},
		{"Findingsf", exitcode.Findingsf("%d findings", 3), exitcode.Findings, "3 findings"},
	}
	for _, tc := range cases {
		var coded *exitcode.Error
		if !errors.As(tc.err, &coded) {
			t.Fatalf("%s: error is not an *exitcode.Error: %v", tc.name, tc.err)
		}
		if coded.Code != tc.code {
			t.Errorf("%s: Code = %d, want %d", tc.name, coded.Code, tc.code)
		}
		if coded.Error() != tc.msg {
			t.Errorf("%s: Error() = %q, want %q", tc.name, coded.Error(), tc.msg)
		}
	}
}

func TestErrorUnwrapsCause(t *testing.T) {
	inner := fmt.Errorf("read state: %w", io.EOF)
	err := error(&exitcode.Error{Code: exitcode.AWS, Err: inner})

	if !errors.Is(err, io.EOF) {
		t.Fatalf("errors.Is(err, io.EOF) = false, want true")
	}
	if err.Error() != "read state: EOF" {
		t.Errorf("Error() = %q, want %q", err.Error(), "read state: EOF")
	}
}

func TestErrorWithoutCauseIsSilent(t *testing.T) {
	err := error(&exitcode.Error{Code: exitcode.Findings})

	if err.Error() != "exit code 1" {
		t.Errorf("Error() = %q, want %q", err.Error(), "exit code 1")
	}
}
