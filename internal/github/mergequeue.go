package github

import (
	"slices"
	"sort"

	"gopkg.in/yaml.v3"
)

// HasMergeQueue reports whether the ruleset carries a merge_queue rule.
func HasMergeQueue(rs *Ruleset) bool {
	return rs != nil && hasRuleType(rs, "merge_queue")
}

// MergeGroupGaps lists required contexts that only workflows without a
// merge_group trigger emit. With a merge queue, GitHub runs required checks
// on merge_group events, so such a context never reports for a queued merge
// and the queue times out. Contexts emitted by a merge_group-enabled workflow
// are covered; unparsable workflows are ignored rather than guessed.
func MergeGroupGaps(files map[string]string, required []string) []string {
	with, without := map[string]string{}, map[string]string{}
	for path, body := range files {
		if triggersMergeGroup(body) {
			with[path] = body
		} else {
			without[path] = body
		}
	}
	covered, uncovered := WorkflowChecks(with).Names, WorkflowChecks(without).Names
	var gaps []string
	for _, ctx := range required {
		if uncovered[ctx] && !covered[ctx] {
			gaps = append(gaps, ctx)
		}
	}
	sort.Strings(gaps)
	return slices.Compact(gaps)
}

// triggersMergeGroup reports whether a workflow runs on merge_group. A file
// that does not parse counts as covered: the audit cannot judge it.
func triggersMergeGroup(body string) bool {
	var wf struct {
		On any `yaml:"on"`
	}
	if yaml.Unmarshal([]byte(body), &wf) != nil {
		return true
	}
	return slices.Contains(workflowTriggers(wf.On), "merge_group")
}
