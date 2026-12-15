// Package vault owns the per-environment secret payload model, the store
// contract the SSM, Secrets Manager and GitHub back ends implement, and the
// loader that turns a payload into the TF_VAR_* environment of a child process.
// A payload value never reaches stdout, the audit log or an error message: only
// key names, store kinds, entries, environments and actions are ever reported.
package vault

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// Payload is the secret payload of one environment: a JSON object keyed by
// Terraform variable name.
type Payload map[string]string

// Action kind values reported by Diff and Merge.
const (
	Added     = "added"
	Updated   = "updated"
	Unchanged = "unchanged"
)

// msgPayloadObject is the error every malformed payload document states.
const msgPayloadObject = "payload must be a JSON object of strings"

// keyPattern is the only key shape a TF_VAR export container accepts.
var keyPattern = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*$")

// Action is the outcome of one key in a merge or diff, sorted by key.
type Action struct {
	Key  string `json:"key"`
	Kind string `json:"action"`
}

// invalidPayloadError keeps the documented payload message while wrapping
// ErrInvalidPayload, so a caller can tell a malformed payload from an
// unreachable store.
type invalidPayloadError struct{ message string }

func (e invalidPayloadError) Error() string { return e.message }

func (e invalidPayloadError) Unwrap() error { return ErrInvalidPayload }

// invalidPayload wraps message as a usage error carrying ErrInvalidPayload.
func invalidPayload(message string) error {
	return &exitcode.Error{Code: exitcode.Usage, Err: invalidPayloadError{message: message}}
}

// ParseJSON decodes a payload document. It requires a JSON object of strings,
// validates every key and rejects a value carrying a newline, which the TF_VAR
// export container cannot pass to a child process.
func ParseJSON(data []byte) (Payload, error) {
	var document any
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, invalidPayload(msgPayloadObject)
	}
	object, ok := document.(map[string]any)
	if !ok {
		return nil, invalidPayload(msgPayloadObject)
	}
	payload := make(Payload, len(object))
	for key, raw := range object {
		value, ok := raw.(string)
		if !ok {
			return nil, invalidPayload(fmt.Sprintf("value for %s must be a JSON string", key))
		}
		payload[key] = value
	}
	if err := payload.Validate(); err != nil {
		return nil, err
	}
	return payload, nil
}

// Validate checks every key against the export-container pattern and rejects
// values carrying a carriage return or newline.
func (p Payload) Validate() error {
	for _, key := range p.Names() {
		if !keyPattern.MatchString(key) {
			return exitcode.Usagef("secret key %q must match %s", key, keyPattern)
		}
		if strings.ContainsAny(p[key], "\n\r") {
			return exitcode.Usagef("value for %s contains a newline, which is not supported by the TF_VAR export container", key)
		}
	}
	return nil
}

// Names returns the sorted key names of the payload.
func (p Payload) Names() []string {
	return slices.Sorted(maps.Keys(p))
}

// clone returns an independent copy of the payload.
func (p Payload) clone() Payload {
	out := make(Payload, len(p))
	maps.Copy(out, p)
	return out
}

// CanonicalizeKeys rewrites every payload key that matches a declared name
// case-insensitively to the declared spelling. Keys matching no declared name
// stay unchanged, and two keys mapping to the same declared name with different
// values are a usage error.
func CanonicalizeKeys(p Payload, declared []string) (Payload, error) {
	exact := make(map[string]bool, len(declared))
	byFold := make(map[string]string, len(declared))
	for _, name := range declared {
		exact[name] = true
		folded := strings.ToLower(name)
		if _, exists := byFold[folded]; !exists {
			byFold[folded] = name
		}
	}
	out := make(Payload, len(p))
	origin := make(map[string]string, len(p))
	for _, key := range p.Names() {
		target := key
		if !exact[key] {
			if declaredName, ok := byFold[strings.ToLower(key)]; ok {
				target = declaredName
			}
		}
		if previous, seen := origin[target]; seen {
			if out[target] != p[key] {
				return nil, exitcode.Usagef("payload keys %s and %s both canonicalize to %s with different values", previous, key, target)
			}
			continue
		}
		origin[target] = key
		out[target] = p[key]
	}
	return out, nil
}

// ValidateKeys reports every payload key that is not declared sensitive in the
// repository. Unless allowUnknown is set, an unknown key is also an error
// naming all of them; the unknown list is returned either way.
func ValidateKeys(p Payload, sensitive []string, allowUnknown bool) (unknown []string, err error) {
	declared := make(map[string]bool, len(sensitive))
	for _, name := range sensitive {
		declared[name] = true
	}
	for _, key := range p.Names() {
		if !declared[key] {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 && !allowUnknown {
		return unknown, exitcode.Usagef("unknown secret keys %s: payload keys are the variable names as declared in variables.tf; declare them sensitive or pass --allow-unknown", strings.Join(unknown, ", "))
	}
	return unknown, nil
}

// Merge overlays desired onto current, keeping every untouched key, and reports
// one action per desired key sorted by key.
func Merge(current, desired Payload) (Payload, []Action) {
	merged := make(Payload, len(current)+len(desired))
	maps.Copy(merged, current)
	maps.Copy(merged, desired)
	return merged, Diff(current, desired)
}

// Diff reports one action per desired key, sorted by key: added when current
// does not hold the key, updated when the value differs, unchanged otherwise.
func Diff(current, desired Payload) []Action {
	actions := make([]Action, 0, len(desired))
	for _, key := range desired.Names() {
		previous, existed := current[key]
		switch {
		case !existed:
			actions = append(actions, Action{Key: key, Kind: Added})
		case previous != desired[key]:
			actions = append(actions, Action{Key: key, Kind: Updated})
		default:
			actions = append(actions, Action{Key: key, Kind: Unchanged})
		}
	}
	return actions
}
