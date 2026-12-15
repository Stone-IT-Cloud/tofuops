package runner

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Action strings of a "tofu show -json" resource change. A replace is reported
// as the delete and the create action together, in either order.
const (
	actionCreate  = "create"
	actionUpdate  = "update"
	actionDelete  = "delete"
	actionReplace = "replace"
	actionNoOp    = "no-op"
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

// ResourceChange is one drifted resource of a plan: its address and the
// normalized action strings of the change.
type ResourceChange struct {
	Address string   `json:"address"`
	Actions []string `json:"actions"`
}

// Summary is the plan summary parsed from "tofu show -json" or from the human
// plan output of the drift check.
type Summary struct {
	// Drift reports whether the plan changed anything. A detailed-exitcode plan
	// can report an output-only change that carries no resource address.
	Drift bool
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
	// Resources lists the changed resources with their normalized actions.
	Resources []ResourceChange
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
	summary := emptySummary()
	for _, change := range show.ResourceChanges {
		summary.add(classify(change.Change.Actions), change.Address)
	}
	return summary, nil
}

// planTextChange matches one resource change header of the human plan output,
// for example "# aws_s3_bucket.site will be created".
// The address uses a lazy match because a for_each string key may contain
// spaces, for example `# aws_route53_record.records["mail server"] will be created`.
var planTextChange = regexp.MustCompile(`^# (.+?) (will be created|will be updated in-place|will be destroyed|must be replaced|will be replaced(?:, as requested)?|is tainted, so must be replaced)$`)

// ParsePlanText parses the human "tofu plan" output of a drift check into a
// Summary, recording the address and normalized action of every changed
// resource. A no-changes plan yields a summary with every count at zero and
// empty slices.
func ParsePlanText(output []byte) Summary {
	summary := emptySummary()
	for _, line := range strings.Split(string(output), "\n") {
		matches := planTextChange.FindStringSubmatch(strings.TrimSpace(line))
		if matches == nil {
			continue
		}
		summary.add(planTextKind(matches[2]), matches[1])
	}
	return summary
}

// planTextKind maps the change phrase of a plan output line to its kind.
func planTextKind(phrase string) changeKind {
	switch phrase {
	case "will be created":
		return changeCreate
	case "will be updated in-place":
		return changeUpdate
	case "will be destroyed":
		return changeDelete
	default:
		return changeReplace
	}
}

// emptySummary returns a summary with initialized slices so a JSON document
// always carries arrays rather than null.
func emptySummary() Summary {
	return Summary{Destroyed: []string{}, ResourcesChanged: []string{}, Resources: []ResourceChange{}}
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
	actions := kindActions(kind)
	if actions == nil {
		return
	}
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
	}
	s.Drift = true
	s.ResourcesChanged = append(s.ResourcesChanged, address)
	s.Resources = append(s.Resources, ResourceChange{Address: address, Actions: actions})
}

// kindActions returns the normalized action strings of one change kind, or nil
// for a change that is not drift.
func kindActions(kind changeKind) []string {
	switch kind {
	case changeCreate:
		return []string{actionCreate}
	case changeUpdate:
		return []string{actionUpdate}
	case changeDelete:
		return []string{actionDelete}
	case changeReplace:
		return []string{actionReplace}
	default:
		return nil
	}
}
