package github

import (
	"slices"
	"testing"
)

func queueRule(t *testing.T, rules []map[string]any) map[string]any {
	t.Helper()
	for _, r := range rules {
		if r["type"] == "merge_queue" {
			return r
		}
	}
	return nil
}

func strictOf(t *testing.T, rules []map[string]any) bool {
	t.Helper()
	for _, r := range rules {
		if r["type"] == "required_status_checks" {
			return mapBool(r["parameters"].(map[string]any), "strict_required_status_checks_policy")
		}
	}
	t.Fatal("no required_status_checks rule")
	return false
}

func TestMergeQueueOffKeepsDefaultBody(t *testing.T) {
	rules := rulesFromBody(branchRulesetBody([]string{"Lint"}, BranchProtectionOptions{Solo: true}))
	if queueRule(t, rules) != nil {
		t.Error("merge_queue rule must not appear without --merge-queue")
	}
	if !strictOf(t, rules) {
		t.Error("strict up-to-date stays the default without a queue")
	}
}

func TestMergeQueueCreateAddsRuleAndRelaxesStrict(t *testing.T) {
	rules := rulesFromBody(branchRulesetBody([]string{"Lint"}, BranchProtectionOptions{Solo: true, MergeQueue: true}))
	rule := queueRule(t, rules)
	if rule == nil {
		t.Fatal("--merge-queue must add a merge_queue rule")
	}
	if got := rule["parameters"].(map[string]any)["merge_method"]; got != "SQUASH" {
		t.Errorf("merge_method = %v, want SQUASH", got)
	}
	if strictOf(t, rules) {
		t.Error("a merge queue replaces strict up-to-date")
	}
}

func TestMergeQueueExplicitStrictWins(t *testing.T) {
	opts := BranchProtectionOptions{Solo: true, MergeQueue: true, StrictChecks: true, StrictChecksSet: true}
	if !strictOf(t, rulesFromBody(branchRulesetBody([]string{"Lint"}, opts))) {
		t.Error("an explicit --branch-up-to-date must override the queue default")
	}
}

func TestMergeQueueSkippedWhileChecksDeferred(t *testing.T) {
	opts := BranchProtectionOptions{Solo: true, MergeQueue: true, SkipStatusChecks: true}
	if queueRule(t, rulesFromBody(branchRulesetBody([]string{"Lint"}, opts))) != nil {
		t.Error("--pr deferral must not enable a queue before merge_group triggers land")
	}
	if slices.Contains(BranchRulesetDrift(&Ruleset{Enforcement: "active"}, nil, opts), "merge_queue") {
		t.Error("deferred queue must not count as drift")
	}
}

func TestMergeQueueReconcileKeepsLiveTuning(t *testing.T) {
	live := &Ruleset{
		Enforcement: "active",
		Conditions:  map[string]any{"ref_name": map[string]any{"include": []any{"~DEFAULT_BRANCH"}}},
		Rules: []map[string]any{
			{"type": "merge_queue", "parameters": map[string]any{"merge_method": "MERGE", "max_entries_to_build": 9}},
			{"type": "required_status_checks", "parameters": map[string]any{"strict_required_status_checks_policy": true, "required_status_checks": []any{map[string]any{"context": "Lint"}}}},
		},
	}
	opts := BranchProtectionOptions{Solo: true, MergeQueue: true}
	rules := rulesFromBody(mergeBranchRulesetBody(live, []string{"Lint"}, opts))
	count := 0
	for _, r := range rules {
		if r["type"] == "merge_queue" {
			count++
			if r["parameters"].(map[string]any)["merge_method"] != "MERGE" {
				t.Error("a live merge_queue rule must survive a reconcile untouched")
			}
		}
	}
	if count != 1 {
		t.Errorf("merge_queue rules = %d, want 1", count)
	}
	if strictOf(t, rules) {
		t.Error("reconcile must relax strict when the queue is managed")
	}

	live.Rules = live.Rules[1:]
	if queueRule(t, rulesFromBody(mergeBranchRulesetBody(live, []string{"Lint"}, opts))) == nil {
		t.Error("reconcile must add a missing merge_queue rule")
	}
}

func TestMergeQueueDrift(t *testing.T) {
	opts := BranchProtectionOptions{Solo: true, MergeQueue: true}
	without := &Ruleset{Enforcement: "active"}
	if !slices.Contains(BranchRulesetDrift(without, nil, opts), "merge_queue") {
		t.Error("missing merge_queue must be reported as drift")
	}
	with := &Ruleset{Enforcement: "active", Rules: []map[string]any{{"type": "merge_queue"}}}
	if slices.Contains(BranchRulesetDrift(with, nil, opts), "merge_queue") {
		t.Error("present merge_queue must not be drift")
	}
	if slices.Contains(BranchRulesetDrift(without, nil, BranchProtectionOptions{Solo: true}), "merge_queue") {
		t.Error("no drift without the flag")
	}
}

func TestMergeGroupGaps(t *testing.T) {
	const covered = "on:\n  pull_request:\n  merge_group:\njobs:\n  Lint:\n    runs-on: x\n"
	const plain = "on: [pull_request]\njobs:\n  Test:\n    runs-on: x\n  Lint:\n    runs-on: x\n"
	files := map[string]string{"a.yml": covered, "b.yml": plain, "c.yml": ":\n- [bad"}
	got := MergeGroupGaps(files, []string{"Lint", "Test", "Other"})
	if !slices.Equal(got, []string{"Test"}) {
		t.Errorf("gaps = %v, want [Test] (Lint is covered elsewhere, Other has no workflow)", got)
	}
	if gaps := MergeGroupGaps(nil, []string{"Lint"}); len(gaps) != 0 {
		t.Errorf("no workflows means nothing to flag, got %v", gaps)
	}
}

func TestHasMergeQueue(t *testing.T) {
	if HasMergeQueue(nil) || HasMergeQueue(&Ruleset{}) {
		t.Error("no queue expected")
	}
	if !HasMergeQueue(&Ruleset{Rules: []map[string]any{{"type": "merge_queue"}}}) {
		t.Error("queue expected")
	}
}
