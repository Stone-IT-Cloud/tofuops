package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
)

// Resource is one matched import target of the audit document.
type Resource struct {
	Address      string   `json:"address"`
	ResourceType string   `json:"resource_type"`
	ImportID     string   `json:"import_id"`
	Match        string   `json:"match"`
	Confidence   string   `json:"confidence"`
	Evidence     []string `json:"evidence"`
	NeedsReview  bool     `json:"needs_review"`
}

// AlreadyInState is a matched target the state object already tracks.
type AlreadyInState struct {
	Address  string `json:"address"`
	Type     string `json:"type"`
	Identity string `json:"identity"`
}

// Unmapped is a live resource no HCL declaration matches.
type Unmapped struct {
	Type     string   `json:"type"`
	Identity string   `json:"identity"`
	Name     string   `json:"name"`
	Evidence []string `json:"evidence"`
	Reason   string   `json:"reason"`
}

// Missing is a declared target with no live counterpart.
type Missing struct {
	Address string `json:"address"`
	Type    string `json:"type"`
	Reason  string `json:"reason"`
}

// UnsupportedType is a declared type without a discovery adapter. LiveCount is
// -1 when the audit cannot obtain it, which is the case for every type without
// an adapter.
type UnsupportedType struct {
	Provider  string `json:"provider"`
	Type      string `json:"type"`
	LiveCount int    `json:"live_count"`
}

// NotImportable is a declared type that never has an import id.
type NotImportable struct {
	Type    string `json:"type"`
	Address string `json:"address"`
	Action  string `json:"action"`
	Reason  string `json:"reason"`
}

// ServiceError is one failed discovery call of a partial audit.
type ServiceError struct {
	Service string `json:"service"`
	Action  string `json:"action"`
	Message string `json:"message"`
}

// Summary counts the targets of the audit.
type Summary struct {
	Targets     int `json:"targets"`
	Matched     int `json:"matched"`
	NeedsReview int `json:"needs_review"`
	Unmapped    int `json:"unmapped"`
	Missing     int `json:"missing"`
}

// Report is the document printed by "import audit --json" and rendered as text
// without --json. Every list is sorted, so two runs over the same fakes produce
// byte-identical JSON.
type Report struct {
	SchemaVersion    int               `json:"schema_version"`
	Project          string            `json:"project"`
	Account          string            `json:"account"`
	Region           string            `json:"region"`
	Partial          bool              `json:"partial"`
	Errors           []ServiceError    `json:"errors"`
	Resources        []Resource        `json:"resources"`
	AlreadyInState   []AlreadyInState  `json:"already_in_state"`
	Unmapped         []Unmapped        `json:"unmapped"`
	Missing          []Missing         `json:"missing"`
	UnsupportedTypes []UnsupportedType `json:"unsupported_types"`
	NotImportable    []NotImportable   `json:"not_importable"`
	NextActions      []string          `json:"next_actions"`
	Summary          Summary           `json:"summary"`
}

// Options configures one audit run.
type Options struct {
	// Env limits the state read to one configured environment. Empty reads the
	// state object of every configured environment.
	Env string
}

// Audit runs one read-only import audit: it builds the work plan from the
// repository, discovers the live resources of every declared supported type,
// reads the addresses already tracked in the state object and matches the two.
// It never issues a mutating AWS call.
func Audit(ctx context.Context, cfg *config.Config, repo *hclrepo.Repo, ports Ports, opts Options) (Report, error) {
	plan := BuildPlan(repo)
	live, errs := Discover(ctx, ports, repo.DeclaredTypes())
	inState, err := readStateAddresses(ctx, cfg, ports.Bucket, opts.Env)
	if err != nil {
		return Report{}, err
	}
	return buildReport(cfg, plan, Match(plan.Targets, live, inState), errs), nil
}

// buildReport assembles the audit document with every list sorted and every
// array non-nil, so the JSON document is stable and always carries arrays.
func buildReport(cfg *config.Config, plan WorkPlan, result MatchResult, errs []ServiceError) Report {
	report := Report{
		SchemaVersion:    1,
		Project:          cfg.Project,
		Account:          cfg.AccountID,
		Region:           cfg.Region,
		Partial:          len(errs) > 0,
		Errors:           sortedErrors(errs),
		Resources:        noneIfNil(result.Resources),
		AlreadyInState:   noneIfNil(result.AlreadyInState),
		Unmapped:         noneIfNil(result.Unmapped),
		Missing:          noneIfNil(result.Missing),
		UnsupportedTypes: noneIfNil(plan.Unsupported),
		NotImportable:    noneIfNil(plan.NotImportable),
		Summary:          summarize(plan.Targets, result),
	}
	report.NextActions = nextActions(report)
	return report
}

// sortedErrors orders the discovery failures by service, then action, then
// message.
func sortedErrors(errs []ServiceError) []ServiceError {
	out := slices.Clone(errs)
	slices.SortFunc(out, func(a, b ServiceError) int {
		if order := strings.Compare(a.Service, b.Service); order != 0 {
			return order
		}
		if order := strings.Compare(a.Action, b.Action); order != 0 {
			return order
		}
		return strings.Compare(a.Message, b.Message)
	})
	return noneIfNil(out)
}

// noneIfNil returns an empty slice instead of nil, so a JSON array is always
// present.
func noneIfNil[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

// summarize counts the targets of the audit.
func summarize(targets []Target, result MatchResult) Summary {
	summary := Summary{
		Targets:  len(targets),
		Unmapped: len(result.Unmapped),
		Missing:  len(result.Missing),
	}
	for _, resource := range result.Resources {
		if resource.NeedsReview {
			summary.NeedsReview++
			continue
		}
		summary.Matched++
	}
	return summary
}

// nextActions lists what the agent should do next, ordered by impact: entries
// that need review first, then unmapped live resources, then unsupported
// types, then the non-importable declarations.
func nextActions(report Report) []string {
	actions := []string{}
	for _, resource := range report.Resources {
		if !resource.NeedsReview {
			continue
		}
		actions = append(actions, fmt.Sprintf(
			"review the candidate import of %s (%s) before generating a block for it",
			resource.Address, resource.ImportID))
	}
	for _, unmapped := range report.Unmapped {
		actions = append(actions, fmt.Sprintf(
			"add an HCL declaration for the unmapped %s %s or import it manually",
			unmapped.Type, unmapped.Identity))
	}
	for _, unsupported := range report.UnsupportedTypes {
		actions = append(actions, fmt.Sprintf(
			"import %s (provider %s) manually: tofuops has no discovery adapter for it",
			unsupported.Type, unsupported.Provider))
	}
	for _, entry := range report.NotImportable {
		actions = append(actions, fmt.Sprintf(
			"%s %s (%s): %s", entry.Action, entry.Address, entry.Type, entry.Reason))
	}
	return actions
}

// stateFile is the part of the OpenTofu state object the audit reads.
type stateFile struct {
	Resources []stateResource `json:"resources"`
}

// stateResource is one resource block of the state object.
type stateResource struct {
	Type      string          `json:"type"`
	Name      string          `json:"name"`
	Instances []stateInstance `json:"instances"`
}

// stateInstance is one instance of a state resource block.
type stateInstance struct {
	IndexKey any `json:"index_key"`
}

// readStateAddresses reads the addresses the state object already tracks. A
// missing object leaves the set empty; any other read failure is an AWS error,
// so the audit never reports a resource as pending when it could not tell.
func readStateAddresses(ctx context.Context, cfg *config.Config, bucket awsapi.BucketAPI, env string) (map[string]bool, error) {
	envs, err := stateEnvs(cfg, env)
	if err != nil {
		return nil, err
	}
	addresses := map[string]bool{}
	for _, name := range envs {
		key := cfg.StateKey(name)
		_, body, readErr := bucket.GetObject(ctx, cfg.Bucket(), key, "")
		if readErr != nil {
			if errors.Is(readErr, awsapi.ErrNotFound) {
				continue
			}
			return nil, exitcode.AWSf("read state object %s: %v", cfg.StateObjectURL(name), readErr)
		}
		if parseErr := addStateAddresses(addresses, body, key); parseErr != nil {
			return nil, parseErr
		}
	}
	return addresses, nil
}

// stateEnvs returns the environments whose state is read: the single --env or
// every configured environment.
func stateEnvs(cfg *config.Config, env string) ([]string, error) {
	if env == "" {
		return cfg.Envs(), nil
	}
	if !slices.Contains(cfg.Envs(), env) {
		return nil, exitcode.Usagef("environment %q is not configured in envs", env)
	}
	return []string{env}, nil
}

// addStateAddresses parses one state body and records its resource addresses.
func addStateAddresses(addresses map[string]bool, body []byte, key string) error {
	var state stateFile
	if err := json.Unmarshal(body, &state); err != nil {
		return exitcode.AWSf("parse state object %s: %v", key, err)
	}
	for _, resource := range state.Resources {
		base := resource.Type + "." + resource.Name
		if len(resource.Instances) == 0 {
			addresses[base] = true
			continue
		}
		for _, instance := range resource.Instances {
			addresses[base+indexSuffix(instance.IndexKey)] = true
		}
	}
	return nil
}

// indexSuffix renders the instance index of a state resource, empty when the
// instance is not indexed.
func indexSuffix(indexKey any) string {
	switch key := indexKey.(type) {
	case string:
		return fmt.Sprintf("[%q]", key)
	case float64:
		return fmt.Sprintf("[%.0f]", key)
	default:
		return ""
	}
}

// RenderText renders the human report: the matched resources, the review
// candidates, the unmapped, missing, unsupported and non-importable lists, the
// next actions and the summary.
func RenderText(report Report) string {
	var out strings.Builder
	fmt.Fprintf(&out, "project %s account %s region %s\n", report.Project, report.Account, report.Region)
	if report.Partial {
		fmt.Fprintf(&out, "partial: %d discovery error(s)\n", len(report.Errors))
		for _, entry := range report.Errors {
			fmt.Fprintf(&out, "  error %s %s: %s\n", entry.Service, entry.Action, entry.Message)
		}
	}
	writeMatchedText(&out, report)
	writeReviewText(&out, report)
	writeUnmappedText(&out, report)
	writeMissingText(&out, report)
	writeUnsupportedText(&out, report)
	writeNotImportableText(&out, report)
	writeStateText(&out, report)
	if len(report.NextActions) > 0 {
		out.WriteString("next actions:\n")
		for _, action := range report.NextActions {
			fmt.Fprintf(&out, "  - %s\n", action)
		}
	}
	fmt.Fprintf(&out, "summary: %d targets, %d matched, %d needs review, %d unmapped, %d missing\n",
		report.Summary.Targets, report.Summary.Matched, report.Summary.NeedsReview,
		report.Summary.Unmapped, report.Summary.Missing)
	return out.String()
}

// writeMatchedText prints the unique matches.
func writeMatchedText(out *strings.Builder, report Report) {
	unique := make([]Resource, 0, len(report.Resources))
	for _, resource := range report.Resources {
		if !resource.NeedsReview {
			unique = append(unique, resource)
		}
	}
	if len(unique) == 0 {
		return
	}
	out.WriteString("matched:\n")
	for _, resource := range unique {
		fmt.Fprintf(out, "  %s -> %s (%s, %s)\n", resource.Address, resource.ImportID, resource.Confidence, strings.Join(resource.Evidence, " "))
	}
}

// writeReviewText prints the candidate matches that need review.
func writeReviewText(out *strings.Builder, report Report) {
	wrote := false
	for _, resource := range report.Resources {
		if !resource.NeedsReview {
			continue
		}
		if !wrote {
			out.WriteString("needs review:\n")
			wrote = true
		}
		fmt.Fprintf(out, "  %s -> %s (candidate, %s)\n", resource.Address, resource.ImportID, strings.Join(resource.Evidence, " "))
	}
}

// writeUnmappedText prints the live resources without a declaration.
func writeUnmappedText(out *strings.Builder, report Report) {
	if len(report.Unmapped) == 0 {
		return
	}
	out.WriteString("unmapped:\n")
	for _, entry := range report.Unmapped {
		fmt.Fprintf(out, "  %s %s (%s)\n", entry.Type, entry.Identity, entry.Reason)
	}
}

// writeMissingText prints the declared targets with no live resource.
func writeMissingText(out *strings.Builder, report Report) {
	if len(report.Missing) == 0 {
		return
	}
	out.WriteString("missing:\n")
	for _, entry := range report.Missing {
		fmt.Fprintf(out, "  %s %s (%s)\n", entry.Address, entry.Type, entry.Reason)
	}
}

// writeUnsupportedText prints the declared types without an adapter.
func writeUnsupportedText(out *strings.Builder, report Report) {
	if len(report.UnsupportedTypes) == 0 {
		return
	}
	out.WriteString("unsupported types:\n")
	for _, entry := range report.UnsupportedTypes {
		fmt.Fprintf(out, "  %s (provider %s, live_count %d)\n", entry.Type, entry.Provider, entry.LiveCount)
	}
}

// writeNotImportableText prints the declarations that never have an import id.
func writeNotImportableText(out *strings.Builder, report Report) {
	if len(report.NotImportable) == 0 {
		return
	}
	out.WriteString("not importable:\n")
	for _, entry := range report.NotImportable {
		fmt.Fprintf(out, "  %s %s (%s): %s\n", entry.Address, entry.Type, entry.Action, entry.Reason)
	}
}

// writeStateText prints the matched targets the state object already tracks.
func writeStateText(out *strings.Builder, report Report) {
	if len(report.AlreadyInState) == 0 {
		return
	}
	out.WriteString("already in state:\n")
	for _, entry := range report.AlreadyInState {
		fmt.Fprintf(out, "  %s -> %s\n", entry.Address, entry.Identity)
	}
}
