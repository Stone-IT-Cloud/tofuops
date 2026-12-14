// Package exitcode defines the process exit codes tofuops returns and the
// error type that carries them to the CLI boundary.
package exitcode

import "fmt"

// Process exit codes. Every tofuops command maps its outcome to one of these.
const (
	// OK means the command succeeded and had nothing to report.
	OK = 0
	// Findings means a check reported findings or failed a rule.
	Findings = 1
	// Usage means a configuration, usage, validation or guard error.
	Usage = 2
	// Drift means a plan showed drift or requested a destroy.
	Drift = 3
	// AWS means an AWS, IO or network error.
	AWS = 4
)

// Error carries a process exit code together with the failure that produced
// it. A nil Err marks an intentional exit with no message to print.
type Error struct {
	Code int
	Err  error
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit code %d", e.Code)
	}
	return e.Err.Error()
}

// Unwrap returns the wrapped failure so errors.Is and errors.As reach it.
func (e *Error) Unwrap() error { return e.Err }

// Usagef wraps a formatted message as a usage error (exit code 2).
func Usagef(format string, args ...any) error {
	return &Error{Code: Usage, Err: fmt.Errorf(format, args...)}
}

// AWSf wraps a formatted message as an AWS, IO or network error (exit code 4).
func AWSf(format string, args ...any) error {
	return &Error{Code: AWS, Err: fmt.Errorf(format, args...)}
}

// Driftf wraps a formatted message as a drift or destroy finding (exit code 3).
func Driftf(format string, args ...any) error {
	return &Error{Code: Drift, Err: fmt.Errorf(format, args...)}
}

// Findingsf wraps a formatted message as a check finding (exit code 1).
func Findingsf(format string, args ...any) error {
	return &Error{Code: Findings, Err: fmt.Errorf(format, args...)}
}
