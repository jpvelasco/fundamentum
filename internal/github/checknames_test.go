package github

import (
	"reflect"
	"sort"
	"testing"
)

func names(e EmittedChecks) []string {
	out := make([]string, 0, len(e.Names))
	for n := range e.Names {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func TestWorkflowChecks(t *testing.T) {
	for _, tt := range []struct {
		name  string
		files map[string]string
		want  []string
		exact bool
	}{
		{"id defaults name", map[string]string{"a.yml": "jobs:\n  lint:\n    runs-on: x\n"}, []string{"lint"}, true},
		{"explicit name", map[string]string{"a.yml": "jobs:\n  l:\n    name: Lint\n"}, []string{"Lint"}, true},
		{"matrix named", map[string]string{"a.yml": "jobs:\n  b:\n    name: Build (${{ matrix.os }})\n    strategy:\n      matrix:\n        os: [ubuntu-latest, windows-latest]\n"},
			[]string{"Build (ubuntu-latest)", "Build (windows-latest)"}, true},
		{"matrix default name", map[string]string{"a.yml": "jobs:\n  Test:\n    strategy:\n      matrix:\n        os: [a, b]\n        go: ['1.22']\n"},
			[]string{"Test (a, 1.22)", "Test (b, 1.22)"}, true},
		{"two files union", map[string]string{"a.yml": "jobs:\n  x:\n    name: X\n", "b.yml": "jobs:\n  y:\n    name: Y\n"}, []string{"X", "Y"}, true},
		{"matrix include is inexact", map[string]string{"a.yml": "jobs:\n  b:\n    strategy:\n      matrix:\n        include:\n          - os: a\n"}, []string{}, false},
		{"expression matrix is inexact", map[string]string{"a.yml": "jobs:\n  b:\n    strategy:\n      matrix: ${{ fromJSON(needs.x.outputs.m) }}\n"}, []string{}, false},
		{"reusable workflow is inexact", map[string]string{"a.yml": "jobs:\n  b:\n    uses: ./.github/workflows/r.yml\n"}, []string{}, false},
		{"unresolved expression is inexact", map[string]string{"a.yml": "jobs:\n  b:\n    name: ${{ inputs.n }}\n"}, []string{}, false},
		{"strategy without matrix", map[string]string{"a.yml": "jobs:\n  b:\n    strategy:\n      fail-fast: false\n"}, []string{"b"}, true},
		{"job of wrong shape is inexact", map[string]string{"a.yml": "jobs:\n  b: 5\n"}, []string{}, false},
		{"invalid yaml is inexact", map[string]string{"a.yml": "jobs: [\n"}, []string{}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := WorkflowChecks(tt.files)
			if !reflect.DeepEqual(names(got), tt.want) || got.Exact != tt.exact {
				t.Fatalf("got %v exact=%v, want %v exact=%v", names(got), got.Exact, tt.want, tt.exact)
			}
		})
	}
}

func TestEmittedChecksMissing(t *testing.T) {
	e := WorkflowChecks(map[string]string{"a.yml": "jobs:\n  t:\n    name: Test\n"})
	if got := e.Missing([]string{"Test", "Lint"}); !reflect.DeepEqual(got, []string{"Lint"}) {
		t.Fatalf("missing = %v", got)
	}
}

func TestRequiredContexts(t *testing.T) {
	rs := &Ruleset{Rules: []map[string]any{
		{"type": "deletion"},
		{"type": "required_status_checks", "parameters": map[string]any{"required_status_checks": []any{
			map[string]any{"context": "Lint"}, map[string]any{"integration_id": 1}, "junk", map[string]any{"context": "Test"},
		}}},
	}}
	if got := RequiredContexts(rs); !reflect.DeepEqual(got, []string{"Lint", "Test"}) {
		t.Fatalf("contexts = %v", got)
	}
	if RequiredContexts(&Ruleset{}) != nil || RequiredContexts(nil) != nil {
		t.Fatal("no required_status_checks rule must yield nil")
	}
}
