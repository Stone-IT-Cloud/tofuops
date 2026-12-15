// Package backend owns the reconcile engine of tofuops and the desired state of
// the OpenTofu S3 backend: the state bucket, its configuration, the managed
// bucket policy and the setup concurrency lock. Every step reads the live AWS
// state through the ports in internal/awsapi, compares it with the desired
// document computed from tofuops.yaml and issues only the call needed to close
// the gap. setup issues no delete call at all except the release of its own
// lock object in lock.go.
package backend

import (
	"context"
	"errors"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// Action names recorded for each reconciled step.
const (
	// ActionCreated marks a step whose current state was absent and is now set.
	ActionCreated = "created"
	// ActionUpdated marks a step whose current state differed and was repaired.
	ActionUpdated = "updated"
	// ActionUnchanged marks a step whose current state already matched.
	ActionUnchanged = "unchanged"
	// ActionWouldCreate replaces ActionCreated in a dry run.
	ActionWouldCreate = "would-create"
	// ActionWouldUpdate replaces ActionUpdated in a dry run.
	ActionWouldUpdate = "would-update"
	// ActionSkipped marks a step that does not apply to this run.
	ActionSkipped = "skipped"
	// ActionFailed marks the step whose apply call failed and stopped the run.
	ActionFailed = "failed"
)

// Action is one line of the setup report: the step that ran, the resource it
// touched and what happened.
type Action struct {
	ID       string `json:"id"`
	Resource string `json:"resource"`
	Action   string `json:"action"`
	Detail   string `json:"detail,omitempty"`
}

// Ports are the AWS ports a setup run reads and writes. They are interfaces
// defined by internal/awsapi, so a test drives the reconciler with the
// in-memory fakes and never talks to AWS.
type Ports struct {
	STS    awsapi.STSAPI
	Bucket awsapi.BucketAPI
	KMS    awsapi.KMSAPI
	IAM    awsapi.IAMAPI
	Dynamo awsapi.DynamoAPI
}

// Reconciler runs the steps of one setup run and records what each one did.
type Reconciler struct {
	Ports
	// DryRun reports what a run would change and writes nothing.
	DryRun bool
	// Actions is the report of the steps that ran, in step order.
	Actions []Action

	// oidcARN is the resolved GitHub OIDC provider ARN of this run.
	oidcARN string
	// keys holds the resolved key ID and ARN of each reconciled environment.
	keys map[string]resolvedKey
}

// Change describes how the current AWS state of one step relates to the desired
// one: Present tells whether the setting or the resource exists at all, Equal
// whether it already matches the desired document.
type Change struct {
	Present bool
	Equal   bool
}

// Ensure reconciles one step. It records ActionUnchanged when the current state
// already matches, records created or updated (would-create and would-update in
// a dry run) otherwise and calls apply unless this is a dry run. An apply
// failure is recorded as failed, so the run stops on the step that broke. apply
// may be nil when the change is empty, because it is never called then.
func (r *Reconciler) Ensure(id, resource string, change Change, apply func() error) error {
	if change.Equal {
		r.record(id, resource, ActionUnchanged, "")
		return nil
	}
	outcome := ActionUpdated
	if !change.Present {
		outcome = ActionCreated
	}
	if r.DryRun {
		r.record(id, resource, wouldAction(outcome), "")
		return nil
	}
	if err := apply(); err != nil {
		r.record(id, resource, ActionFailed, err.Error())
		return err
	}
	r.record(id, resource, outcome, "")
	return nil
}

// wouldAction maps a real outcome to the one a dry run reports.
func wouldAction(outcome string) string {
	if outcome == ActionCreated {
		return ActionWouldCreate
	}
	return ActionWouldUpdate
}

// record appends one action to the report of the run.
func (r *Reconciler) record(id, resource, action, detail string) {
	r.Actions = append(r.Actions, Action{ID: id, Resource: resource, Action: action, Detail: detail})
}

// runSteps runs the given steps in order and stops at the first failure.
func (r *Reconciler) runSteps(ctx context.Context, cfg *config.Config, opts Options, steps []step) ([]Action, error) {
	for _, current := range steps {
		if err := current.run(ctx, r, cfg, opts); err != nil {
			return r.Actions, err
		}
	}
	return r.Actions, nil
}

// awsError marks a port failure as an AWS, IO or network error (exit 4) unless
// the adapter already classified it. A nil error stays nil.
func awsError(op string, err error) error {
	if err == nil {
		return nil
	}
	var coded *exitcode.Error
	if errors.As(err, &coded) {
		return err
	}
	return exitcode.AWSf("%s: %w", op, err)
}

// presentValue reads one bucket setting and reports whether the bucket has it
// at all: ErrNotFound means absent, any other failure becomes an AWS error.
func presentValue[T any](value T, err error, op string) (T, bool, error) {
	switch {
	case err == nil:
		return value, true, nil
	case errors.Is(err, awsapi.ErrNotFound):
		var zero T
		return zero, false, nil
	default:
		var zero T
		return zero, false, awsError(op, err)
	}
}
