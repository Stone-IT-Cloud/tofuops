// Package awsapi defines the AWS ports tofuops depends on, the value types
// that cross them and the adapters that implement them over AWS SDK for Go v2.
// No AWS SDK type crosses the interface boundary: callers classify failures
// with the shared sentinels below and read value types from types.go.
package awsapi

import "errors"

// Shared sentinels. Every adapter and fake reports a mapped AWS failure as one
// of these, so a caller never imports the SDK to decide what happened.
var (
	// ErrNotFound reports a bucket, object version, key, alias, role, policy,
	// table, parameter or secret that does not exist.
	ErrNotFound = errors.New("aws: not found")
	// ErrAccessDenied reports a request AWS refused.
	ErrAccessDenied = errors.New("aws: access denied")
	// ErrPreconditionFailed reports a conditional write whose condition did not
	// hold, such as an IfNoneMatch upload over an existing object.
	ErrPreconditionFailed = errors.New("aws: precondition failed")
	// ErrAlreadyExists reports a resource that was created twice.
	ErrAlreadyExists = errors.New("aws: already exists")
	// ErrConflict reports a resource that cannot change in its current state,
	// such as a delete of a bucket that still holds objects.
	ErrConflict = errors.New("aws: conflict")
	// ErrPrincipalPropagation reports a policy AWS rejected because a principal
	// it names is not visible yet (IAM eventual consistency).
	ErrPrincipalPropagation = errors.New("aws: principal propagation pending")
)
