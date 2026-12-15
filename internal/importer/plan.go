package importer

import (
	"slices"
	"strconv"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/hclrepo"
)

// Target is one importable resource instance the audit tries to match. A
// declaration with a literal for_each or count expands into one target per
// instance, addressed the way OpenTofu addresses it.
type Target struct {
	Address string
	Type    string
	Label   string
	Attrs   map[string]string
}

// WorkPlan is the work plan of one audit run: the importable targets, the
// declared types without a discovery adapter and the declared types that never
// have an import id.
type WorkPlan struct {
	Targets       []Target
	Unsupported   []UnsupportedType
	NotImportable []NotImportable
}

// BuildPlan turns the parsed repository into the work plan of the audit:
// every declaration becomes targets, an unsupported_type entry or a
// not_importable entry, so no declaration is ever dropped silently.
func BuildPlan(repo *hclrepo.Repo) WorkPlan {
	var plan WorkPlan
	seenUnsupported := map[string]bool{}
	for _, decl := range repo.Resources {
		if buildDeclaration(&plan, decl, seenUnsupported) {
			continue
		}
		plan.Targets = append(plan.Targets, expandTargets(decl)...)
	}
	slices.SortFunc(plan.Targets, func(a, b Target) int { return strings.Compare(a.Address, b.Address) })
	slices.SortFunc(plan.Unsupported, func(a, b UnsupportedType) int { return strings.Compare(a.Type, b.Type) })
	slices.SortFunc(plan.NotImportable, func(a, b NotImportable) int {
		if order := strings.Compare(a.Address, b.Address); order != 0 {
			return order
		}
		return strings.Compare(a.Type, b.Type)
	})
	return plan
}

// buildDeclaration adds a declaration that is not importable to the plan and
// reports whether it was consumed.
func buildDeclaration(plan *WorkPlan, decl hclrepo.ResourceDecl, seenUnsupported map[string]bool) bool {
	if entry, ok := LookupNonImportable(decl.Type); ok {
		plan.NotImportable = append(plan.NotImportable, NotImportable{
			Type:    decl.Type,
			Address: decl.Address,
			Action:  entry.Action,
			Reason:  entry.Reason,
		})
		return true
	}
	if _, ok := Lookup(decl.Type); !ok {
		if !seenUnsupported[decl.Type] {
			seenUnsupported[decl.Type] = true
			plan.Unsupported = append(plan.Unsupported, UnsupportedType{
				Provider:  Provider(decl.Type),
				Type:      decl.Type,
				LiveCount: -1,
			})
		}
		return true
	}
	return false
}

// expandTargets expands one declaration into its importable instances. A
// literal for_each key becomes one target per key, a literal count one target
// per index, and a declaration without a literal collection stays a single
// target at its base address.
func expandTargets(decl hclrepo.ResourceDecl) []Target {
	if decl.HasForEach && len(decl.ForEachKeys) > 0 {
		keys := slices.Clone(decl.ForEachKeys)
		slices.Sort(keys)
		targets := make([]Target, 0, len(keys))
		for _, key := range keys {
			targets = append(targets, Target{
				Address: decl.Address + `["` + key + `"]`,
				Type:    decl.Type,
				Label:   decl.Name,
				Attrs:   substitute(decl, "each.key", key),
			})
		}
		return targets
	}
	if count, ok := literalCount(decl); ok {
		targets := make([]Target, 0, count)
		for index := range count {
			targets = append(targets, Target{
				Address: decl.Address + "[" + strconv.Itoa(index) + "]",
				Type:    decl.Type,
				Label:   decl.Name,
				Attrs:   substitute(decl, "count.index", strconv.Itoa(index)),
			})
		}
		return targets
	}
	return []Target{{Address: decl.Address, Type: decl.Type, Label: decl.Name, Attrs: decl.Literal}}
}

// literalCount returns the literal count of a declaration, or false when count
// is absent, not a literal or not positive.
func literalCount(decl hclrepo.ResourceDecl) (int, bool) {
	if !decl.HasCount {
		return 0, false
	}
	count, err := strconv.Atoi(decl.Literal["count"])
	if err != nil || count <= 0 {
		return 0, false
	}
	return count, true
}

// substitute copies the literal attributes of a declaration and replaces every
// interpolation of placeholder in the template attributes with value.
func substitute(decl hclrepo.ResourceDecl, placeholder, value string) map[string]string {
	attrs := make(map[string]string, len(decl.Literal)+len(decl.Template))
	for name, literal := range decl.Literal {
		attrs[name] = literal
	}
	for name, template := range decl.Template {
		attrs[name] = replacePlaceholder(template, placeholder, value)
	}
	return attrs
}

// replacePlaceholder substitutes ${placeholder} and ${ placeholder } in a
// template string.
func replacePlaceholder(template, placeholder, value string) string {
	replaced := strings.ReplaceAll(template, "${"+placeholder+"}", value)
	return strings.ReplaceAll(replaced, "${ "+placeholder+" }", value)
}
