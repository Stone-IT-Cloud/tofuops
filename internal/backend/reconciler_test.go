package backend

import (
	"errors"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

func TestActionNamesMatchTheContract(t *testing.T) {
	pairs := map[string]string{
		ActionCreated:     "created",
		ActionUpdated:     "updated",
		ActionUnchanged:   "unchanged",
		ActionWouldCreate: "would-create",
		ActionWouldUpdate: "would-update",
		ActionSkipped:     "skipped",
		ActionFailed:      "failed",
	}
	for got, want := range pairs {
		if got != want {
			t.Errorf("action name = %q, want %q", got, want)
		}
	}
}

func TestReconcilerRecordsUnchangedWithoutApplying(t *testing.T) {
	rec := &Reconciler{}
	applied := false

	err := rec.Ensure("versioning", "s3://bucket", Change{Present: true, Equal: true}, func() error {
		applied = true
		return nil
	})

	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if applied {
		t.Error("apply ran for a step that was already converged")
	}
	if len(rec.Actions) != 1 {
		t.Fatalf("actions = %d, want 1", len(rec.Actions))
	}
	if got := rec.Actions[0]; got.ID != "versioning" || got.Resource != "s3://bucket" || got.Action != ActionUnchanged {
		t.Errorf("action = %+v, want unchanged versioning on s3://bucket", got)
	}
}

func TestReconcilerRecordsCreatedAndUpdated(t *testing.T) {
	cases := []struct {
		name    string
		change  Change
		applyIt bool
		want    string
	}{
		{"absent value", Change{Present: false, Equal: false}, true, ActionCreated},
		{"drifted value", Change{Present: true, Equal: false}, true, ActionUpdated},
		{"converged value", Change{Present: true, Equal: true}, false, ActionUnchanged},
	}
	for _, tc := range cases {
		rec := &Reconciler{}
		applied := false
		err := rec.Ensure("step", "s3://bucket", tc.change, func() error {
			applied = true
			return nil
		})
		if err != nil {
			t.Errorf("%s: Ensure: %v", tc.name, err)
		}
		if applied != tc.applyIt {
			t.Errorf("%s: applied = %v, want %v", tc.name, applied, tc.applyIt)
		}
		if got := rec.Actions[0].Action; got != tc.want {
			t.Errorf("%s: action = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestReconcilerDryRunRecordsWouldActionsAndWritesNothing(t *testing.T) {
	cases := []struct {
		name   string
		change Change
		want   string
	}{
		{"missing", Change{Present: false, Equal: false}, ActionWouldCreate},
		{"drifted", Change{Present: true, Equal: false}, ActionWouldUpdate},
		{"converged", Change{Present: true, Equal: true}, ActionUnchanged},
	}
	for _, tc := range cases {
		rec := &Reconciler{DryRun: true}
		applied := false
		if err := rec.Ensure("step", "s3://bucket", tc.change, func() error {
			applied = true
			return nil
		}); err != nil {
			t.Errorf("%s: Ensure: %v", tc.name, err)
		}
		if applied {
			t.Errorf("%s: dry-run called apply", tc.name)
		}
		if got := rec.Actions[0].Action; got != tc.want {
			t.Errorf("%s: action = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestReconcilerRecordsFailedAndStopsOnAnApplyError(t *testing.T) {
	rec := &Reconciler{}
	boom := exitcode.AWSf("put the versioning of bucket b: boom")

	err := rec.Ensure("versioning", "s3://bucket", Change{Present: true, Equal: false}, func() error {
		return boom
	})

	if !errors.Is(err, boom) {
		t.Fatalf("Ensure error = %v, want %v", err, boom)
	}
	if len(rec.Actions) != 1 {
		t.Fatalf("actions = %d, want 1", len(rec.Actions))
	}
	got := rec.Actions[0]
	if got.Action != ActionFailed {
		t.Errorf("action = %q, want %q", got.Action, ActionFailed)
	}
	if got.Detail != boom.Error() {
		t.Errorf("detail = %q, want %q", got.Detail, boom.Error())
	}
}
