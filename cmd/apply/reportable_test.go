package apply

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/cmd/globals"
	"github.com/jpvelasco/fundamentum/internal/templates"
)

const ciWorkflow = ".github/workflows/ci.yml"

func TestEffectiveWorkflows(t *testing.T) {
	live := map[string]string{ciWorkflow: "live", ".github/workflows/x.yml": "x"}
	rendered := []templates.RenderedFile{{Path: ciWorkflow, Content: "new"}, {Path: "README.md", Content: "r"}, {Path: ".github/workflows/pii-gate.yml", Content: "gate"}}
	reset := func() { globals.NoOverwrite, globals.OnlySteps, globals.SkipSteps = false, nil, nil }
	t.Cleanup(reset)
	for _, tt := range []struct {
		name  string
		setup func()
		want  map[string]string
	}{
		{"overlays rendered workflows", func() {}, map[string]string{ciWorkflow: "new", ".github/workflows/x.yml": "x", ".github/workflows/pii-gate.yml": "gate"}},
		{"no-overwrite keeps live copy", func() { globals.NoOverwrite = true }, map[string]string{ciWorkflow: "live", ".github/workflows/x.yml": "x", ".github/workflows/pii-gate.yml": "gate"}},
		{"only protect-main writes no files", func() { globals.OnlySteps = []string{"protect-main"} }, live},
		{"skipped file stays live", func() { globals.SkipSteps = []string{ciWorkflow} }, map[string]string{ciWorkflow: "live", ".github/workflows/x.yml": "x", ".github/workflows/pii-gate.yml": "gate"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reset()
			tt.setup()
			if got := EffectiveWorkflows(live, rendered); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
	if got := EffectiveWorkflows(nil, nil); got == nil || len(got) != 0 {
		t.Fatalf("nil live must give an empty map, got %v", got)
	}
}

func TestReportableChecks(t *testing.T) {
	exact := map[string]string{ciWorkflow: "jobs:\n  t:\n    name: Test\n  b:\n    name: Build\n"}
	dynamic := map[string]string{ciWorkflow: "jobs:\n  t:\n    uses: ./.github/workflows/r.yml\n"}
	t.Cleanup(func() { globals.RequireChecks = nil })
	for _, tt := range []struct {
		name         string
		eff          map[string]string
		explicit     []string
		checks, ship []string
		wantChecks   []string
		wantShip     []string
		wantOut      string
	}{
		{"all reported", exact, nil, []string{"Test", "Build"}, []string{"Test"}, []string{"Test", "Build"}, []string{"Test"}, ""},
		{"defaults pruned", exact, nil, []string{"Lint", "Test", "Trivy"}, []string{"Lint", "Test"}, []string{"Test"}, []string{"Test"}, "not requiring Lint, Trivy"},
		{"explicit kept with warning", exact, []string{"Lint"}, []string{"Lint", "Test"}, nil, []string{"Lint", "Test"}, nil, "--require-checks names Lint"},
		{"inexact left alone", dynamic, nil, []string{"Lint"}, []string{"Lint"}, []string{"Lint"}, []string{"Lint"}, "could not verify"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			globals.RequireChecks = tt.explicit
			var out bytes.Buffer
			gotChecks, gotShip := ReportableChecks(tt.eff, tt.checks, tt.ship, &out)
			if !reflect.DeepEqual(gotChecks, tt.wantChecks) || !reflect.DeepEqual(gotShip, tt.wantShip) {
				t.Fatalf("checks=%v ship=%v, want %v %v", gotChecks, gotShip, tt.wantChecks, tt.wantShip)
			}
			if !strings.Contains(out.String(), tt.wantOut) || (tt.wantOut == "" && out.Len() != 0) {
				t.Fatalf("output %q, want substring %q", out.String(), tt.wantOut)
			}
		})
	}
}
