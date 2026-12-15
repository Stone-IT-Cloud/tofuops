// Package fakes provides in-memory implementations of the internal/awsapi
// ports for tests. Every fake records what it was asked to do in Calls, so a
// test can prove that a command issued no mutating AWS call, and every fake can
// be told to fail one method with SetError. The fakes never import the AWS SDK
// and never touch the network.
package fakes

import (
	"slices"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

// defaultAccount and defaultRegion name the account and region a fake reports
// in the ARNs it synthesises when a test does not set them.
const (
	defaultAccount = "111122223333"
	defaultRegion  = "us-east-1"
)

// Compile-time proof that every fake satisfies its port.
var (
	_ awsapi.STSAPI            = (*FakeSTS)(nil)
	_ awsapi.BucketAPI         = (*FakeBucket)(nil)
	_ awsapi.KMSAPI            = (*FakeKMS)(nil)
	_ awsapi.IAMAPI            = (*FakeIAM)(nil)
	_ awsapi.DynamoAPI         = (*FakeDynamo)(nil)
	_ awsapi.SSMAPI            = (*FakeSSM)(nil)
	_ awsapi.SecretsManagerAPI = (*FakeSecretsManager)(nil)
)

// mutatingPrefixes are the method name prefixes that change AWS state. A call
// whose method starts with one of them belongs to MutatingCalls.
var mutatingPrefixes = []string{"Put", "Create", "Delete", "Attach", "Enable", "Update", "Tag", "Schedule"}

// Recorder keeps every call a fake received as "<Method> <compact target>".
// It is embedded in every fake, so a test reads fake.Calls directly.
type Recorder struct {
	Calls []string
}

// Record appends one call and returns it. Empty targets are skipped and several
// targets are joined with "/", so the record stays on one line.
func (r *Recorder) Record(method string, targets ...string) string {
	clean := make([]string, 0, len(targets))
	for _, target := range targets {
		if target != "" {
			clean = append(clean, target)
		}
	}
	call := method
	if len(clean) > 0 {
		call += " " + strings.Join(clean, "/")
	}
	r.Calls = append(r.Calls, call)
	return call
}

// Reset drops every recorded call.
func (r *Recorder) Reset() {
	r.Calls = nil
}

// MutatingCalls returns the recorded calls whose method changes AWS state.
func (r *Recorder) MutatingCalls() []string {
	return r.matching(true)
}

// ReadCalls returns the recorded calls whose method only reads.
func (r *Recorder) ReadCalls() []string {
	return r.matching(false)
}

// matching returns the calls that are, or are not, mutating.
func (r *Recorder) matching(mutating bool) []string {
	out := make([]string, 0, len(r.Calls))
	for _, call := range r.Calls {
		method, _, _ := strings.Cut(call, " ")
		if isMutating(method) == mutating {
			out = append(out, call)
		}
	}
	return out
}

// isMutating reports whether a method name changes AWS state.
func isMutating(method string) bool {
	return slices.ContainsFunc(mutatingPrefixes, func(prefix string) bool {
		return strings.HasPrefix(method, prefix)
	})
}

// ErrorInjector makes a fake fail one method on demand. It is embedded in every
// fake, so a test calls fake.SetError directly.
type ErrorInjector struct {
	// Errors holds the injected failure of each method.
	Errors map[string]error
	// Transients holds a failure that applies only to the next N calls.
	Transients map[string]transientFailure
}

// transientFailure is a pending failure and how many calls still see it.
type transientFailure struct {
	err       error
	remaining int
}

// SetError makes every later call to method fail with err, still recording the
// call. A nil err clears the injection.
func (e *ErrorInjector) SetError(method string, err error) {
	if err == nil {
		delete(e.Errors, method)
		return
	}
	if e.Errors == nil {
		e.Errors = map[string]error{}
	}
	e.Errors[method] = err
}

// SetTransientError makes the next calls calls to method fail with err. A nil
// err or a non-positive count clears the injection.
func (e *ErrorInjector) SetTransientError(method string, err error, calls int) {
	if err == nil || calls <= 0 {
		delete(e.Transients, method)
		return
	}
	if e.Transients == nil {
		e.Transients = map[string]transientFailure{}
	}
	e.Transients[method] = transientFailure{err: err, remaining: calls}
}

// injected returns the failure a test injected for a method, if any.
func (e *ErrorInjector) injected(method string) error {
	if failure, ok := e.Transients[method]; ok {
		if failure.remaining <= 1 {
			delete(e.Transients, method)
		} else {
			failure.remaining--
			e.Transients[method] = failure
		}
		return failure.err
	}
	return e.Errors[method]
}

// accountOrDefault returns the fake account.
func accountOrDefault(account string) string {
	if account == "" {
		return defaultAccount
	}
	return account
}

// regionOrDefault returns the fake region.
func regionOrDefault(region string) string {
	if region == "" {
		return defaultRegion
	}
	return region
}

// copyTags returns a copy of a tag map, so a caller cannot change fake state
// through the map it passed in.
func copyTags(tags map[string]string) map[string]string {
	out := make(map[string]string, len(tags))
	for key, value := range tags {
		out[key] = value
	}
	return out
}
