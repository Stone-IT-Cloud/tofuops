package runner

import (
	"encoding/json"
	"fmt"
)

// Action strings of a "tofu show -json" resource change. A replace is reported
// as the delete and the create action together, in either order.
const (
	actionCreate = "create"
	actionUpdate = "update"
	actionDelete = "delete"
	actionNoOp   = "no-op"
)

// changeKind is the classification of one resource change's action list.
type changeKind int

// The change kinds a plan can request.
const (
	changeNone changeKind = iota
	changeCreate
	changeUpdate
	changeDelete
	changeReplace
)

// Summary is the plan summary parsed from "tofu show -json".
type Summary struct {
	// Add counts the resources the plan creates.
	Add int
	// Change counts the resources the plan updates in place.
	Change int
	// Destroy counts the resources the plan deletes.
	Destroy int
	// Replace counts the resources the plan destroys and creates again.
	Replace int
	// Destroyed lists the addresses the plan deletes or replaces, in plan
	// order. A replaced address is destructive to the existing object, so the
	// destroy gate lists it here too.
	Destroyed []string
	// ResourcesChanged lists every address whose action is not no-op.
	ResourcesChanged []string
}

// Destructive reports whether the plan deletes or replaces a resource, which
// is what the destroy gate of run apply refuses without --expect-destroy.
func (s Summary) Destructive() bool { return s.Destroy > 0 || s.Replace > 0 }

// showDocument is the subset of "tofu show -json" the summary needs.
type showDocument struct {
	ResourceChanges []struct {
		Address string `json:"address"`
		Change  struct {
			Actions []string `json:"actions"`
		} `json:"change"`
	} `json:"resource_changes"`
}

// ParseSummary parses the "tofu show -json" document of a saved plan into a
// Summary. A malformed document is an error; an empty plan yields a summary
// with every count at zero and empty slices.
func ParseSummary(document []byte) (Summary, error) {
	var show showDocument
	if err := json.Unmarshal(document, &show); err != nil {
		return Summary{}, fmt.Errorf("decode show -json output: %w", err)
	}
	summary := Summary{Destroyed: []string{}, ResourcesChanged: []string{}}
	for _, change := range show.ResourceChanges {
		summary.add(classify(change.Change.Actions), change.Address)
	}
	return summary, nil
}

// classify maps the action list of one resource change to its kind.
func classify(actions []string) changeKind {
	if len(actions) == 1 {
		return singleAction(actions[0])
	}
	if len(actions) == 2 && replaces(actions) {
		return changeReplace
	}
	return changeNone
}

// singleAction maps a one-action list, ignoring anything that is not a change.
func singleAction(action string) changeKind {
	switch action {
	case actionCreate:
		return changeCreate
	case actionUpdate:
		return changeUpdate
	case actionDelete:
		return changeDelete
	default:
		return changeNone
	}
}

// replaces reports whether the two actions of a replace are present.
func replaces(actions []string) bool {
	pair := func(first, second string) bool {
		return (actions[0] == first && actions[1] == second) || (actions[0] == second && actions[1] == first)
	}
	return pair(actionDelete, actionCreate)
}

// add counts one address under the kind of its change.
func (s *Summary) add(kind changeKind, address string) {
	switch kind {
	case changeCreate:
		s.Add++
	case changeUpdate:
		s.Change++
	case changeDelete:
		s.Destroy++
		s.Destroyed = append(s.Destroyed, address)
	case changeReplace:
		s.Replace++
		s.Destroyed = append(s.Destroyed, address)
	default:
		return
	}
	s.ResourcesChanged = append(s.ResourcesChanged, address)
}
