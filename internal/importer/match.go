package importer

import (
	"slices"
	"strings"
)

// Match vocabulary of the JSON document.
const (
	MatchUnique    = "unique"
	MatchCandidate = "candidate"
)

// Confidence vocabulary of the JSON document.
const (
	ConfidenceHigh   = "high"
	ConfidenceMedium = "medium"
	ConfidenceLow    = "low"
)

// ReasonMissing is the reason of a target that has no live counterpart.
const ReasonMissing = "declared in HCL, not found live"

// ReasonUnmapped is the reason of a live resource no declaration matches.
const ReasonUnmapped = "no HCL declaration matches this live resource"

// MatchResult is the outcome of matching the work plan against the live
// resources and the addresses already tracked in the state object.
type MatchResult struct {
	Resources      []Resource
	Unmapped       []Unmapped
	Missing        []Missing
	AlreadyInState []AlreadyInState
}

// pair is one target matched by one live resource, with the evidence that
// produced the match.
type pair struct {
	target     Target
	liveIndex  int
	live       LiveResource
	confidence string
	evidence   []string
}

// Match pairs every target with the live resources of the same type and turns
// the result into the report lists. It never guesses: a match needs identity
// attribute equality or tag Name equality, the evidence that proved it is
// recorded, and any ambiguity becomes a candidate that needs review.
func Match(targets []Target, live []LiveResource, inState map[string]bool) MatchResult {
	pairs := matchPairs(targets, live)
	targetCount, liveCount := countPairs(pairs)
	candidates := liveCandidates(pairs)
	matchedTargets := map[string]bool{}
	matchedLive := map[int]bool{}
	result := MatchResult{}
	for _, entry := range pairs {
		matchedTargets[entry.target.Address] = true
		matchedLive[entry.liveIndex] = true
		if inState[entry.target.Address] {
			result.AlreadyInState = append(result.AlreadyInState, AlreadyInState{
				Address:  entry.target.Address,
				Type:     entry.target.Type,
				Identity: entry.live.Identity,
			})
			continue
		}
		result.Resources = append(result.Resources, buildResource(entry, targetCount, liveCount, candidates))
	}
	result.Unmapped = unmappedLive(live, matchedLive)
	result.Missing = missingTargets(targets, matchedTargets)
	sortMatchResult(&result)
	return result
}

// matchPairs returns every match between a target and a live resource of the
// same type, ordered by the target address and then the live identity.
func matchPairs(targets []Target, live []LiveResource) []pair {
	var pairs []pair
	for _, target := range targets {
		spec, ok := Lookup(target.Type)
		if !ok {
			continue
		}
		for index, resource := range live {
			if resource.Type != target.Type {
				continue
			}
			if matched, ok := matchOne(spec, target, index, resource); ok {
				pairs = append(pairs, matched)
			}
		}
	}
	slices.SortFunc(pairs, func(a, b pair) int {
		if order := strings.Compare(a.target.Address, b.target.Address); order != 0 {
			return order
		}
		return strings.Compare(a.live.Identity, b.live.Identity)
	})
	return pairs
}

// matchOne compares one target with one live resource and reports whether they
// match and how strong the evidence is.
func matchOne(spec TypeSpec, target Target, index int, resource LiveResource) (pair, bool) {
	if targetKey, _, ok := candidateKey(spec, target.Attrs); ok {
		if liveKey, liveEvidence, liveOK := candidateKey(spec, resource.Attrs); liveOK && targetKey == liveKey {
			confidence := ConfidenceMedium
			if liveKey == resource.Identity {
				confidence = ConfidenceHigh
			}
			return pair{target: target, liveIndex: index, live: resource, confidence: confidence, evidence: liveEvidence}, true
		}
	}
	if tagName := tagEvidenceName(target); tagName != "" && resource.Tags["Name"] == tagName {
		return pair{
			target:     target,
			liveIndex:  index,
			live:       resource,
			confidence: ConfidenceMedium,
			evidence:   []string{"tag Name=" + tagName},
		}, true
	}
	return pair{}, false
}

// tagEvidenceName returns the declared name a tag Name may match: the literal
// name attribute when the declaration has one, the resource label otherwise.
func tagEvidenceName(target Target) string {
	if name := target.Attrs["name"]; name != "" {
		return name
	}
	return target.Label
}

// countPairs counts how many pairs share a target and how many share a live
// resource.
func countPairs(pairs []pair) (map[string]int, map[int]int) {
	targetCount := map[string]int{}
	liveCount := map[int]int{}
	for _, entry := range pairs {
		targetCount[entry.target.Address]++
		liveCount[entry.liveIndex]++
	}
	return targetCount, liveCount
}

// liveCandidates maps every live index to the sorted candidate addresses that
// matched it.
func liveCandidates(pairs []pair) map[int][]string {
	candidates := map[int][]string{}
	for _, entry := range pairs {
		candidates[entry.liveIndex] = append(candidates[entry.liveIndex], entry.target.Address)
	}
	for index := range candidates {
		slices.Sort(candidates[index])
	}
	return candidates
}

// buildResource renders one matched pair. A pair that is ambiguous on either
// side becomes a candidate that needs review.
func buildResource(entry pair, targetCount map[string]int, liveCount map[int]int, candidates map[int][]string) Resource {
	resource := Resource{
		Address:      entry.target.Address,
		ResourceType: entry.target.Type,
		ImportID:     entry.live.Identity,
		Match:        MatchUnique,
		Confidence:   entry.confidence,
		Evidence:     slices.Clone(entry.evidence),
	}
	if liveCount[entry.liveIndex] == 1 && targetCount[entry.target.Address] == 1 {
		return resource
	}
	resource.Match = MatchCandidate
	resource.Confidence = ConfidenceLow
	resource.NeedsReview = true
	resource.Evidence = append(resource.Evidence, "candidates="+strings.Join(candidates[entry.liveIndex], ","))
	return resource
}

// unmappedLive returns the live resources no target matched.
func unmappedLive(live []LiveResource, matched map[int]bool) []Unmapped {
	var unmapped []Unmapped
	for index, resource := range live {
		if matched[index] {
			continue
		}
		unmapped = append(unmapped, Unmapped{
			Type:     resource.Type,
			Identity: resource.Identity,
			Name:     resource.Name,
			Evidence: tagEvidence(resource.Tags),
			Reason:   ReasonUnmapped,
		})
	}
	return unmapped
}

// missingTargets returns the targets no pair matched.
func missingTargets(targets []Target, matched map[string]bool) []Missing {
	var missing []Missing
	for _, target := range targets {
		if matched[target.Address] {
			continue
		}
		missing = append(missing, Missing{Address: target.Address, Type: target.Type, Reason: ReasonMissing})
	}
	return missing
}

// tagEvidence renders the tags of an unmapped resource as evidence strings.
func tagEvidence(tags map[string]string) []string {
	if len(tags) == 0 {
		return nil
	}
	keys := make([]string, 0, len(tags))
	for key := range tags {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	evidence := make([]string, 0, len(keys))
	for _, key := range keys {
		evidence = append(evidence, "tag "+key+"="+tags[key])
	}
	return evidence
}

// sortMatchResult orders every list of a result deterministically.
func sortMatchResult(result *MatchResult) {
	slices.SortFunc(result.Resources, func(a, b Resource) int {
		if order := strings.Compare(a.Address, b.Address); order != 0 {
			return order
		}
		return strings.Compare(a.ImportID, b.ImportID)
	})
	slices.SortFunc(result.AlreadyInState, func(a, b AlreadyInState) int {
		if order := strings.Compare(a.Address, b.Address); order != 0 {
			return order
		}
		return strings.Compare(a.Identity, b.Identity)
	})
	slices.SortFunc(result.Unmapped, func(a, b Unmapped) int {
		if order := strings.Compare(a.Type, b.Type); order != 0 {
			return order
		}
		return strings.Compare(a.Identity, b.Identity)
	})
	slices.SortFunc(result.Missing, func(a, b Missing) int { return strings.Compare(a.Address, b.Address) })
}
