package templatefs

import (
	"io/fs"
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

type templateGroup struct {
	Patterns []string
	Exclude  []string `yaml:"exclude-patterns"`
	Types    []string `yaml:"update-types"`
}

func TestDependabotTemplateGroups(t *testing.T) {
	paths, err := fs.Glob(FS, "dotgithub/*_dependabot.yml")
	if err != nil || len(paths) == 0 {
		t.Fatalf("Dependabot templates: %v, %v", paths, err)
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			body, err := fs.ReadFile(FS, path)
			if err != nil {
				t.Fatal(err)
			}
			var config struct {
				Updates []struct {
					Ecosystem string `yaml:"package-ecosystem"`
					Groups    map[string]templateGroup
				}
			}
			if err := yaml.Unmarshal(body, &config); err != nil {
				t.Fatal(err)
			}
			sawActions := false
			for _, update := range config.Updates {
				catchAll := update.Ecosystem
				if update.Ecosystem == "github-actions" {
					sawActions = true
					catchAll = "actions"
					checkCoupledActions(t, update.Groups)
				}
				if !slices.Contains(update.Groups[catchAll].Patterns, "*") {
					t.Errorf("%s is missing its catch-all group", update.Ecosystem)
				}
				for name, group := range update.Groups {
					if slices.Contains(group.Patterns, "*") {
						checkGroupValues(t, name+" update-types", group.Types, "minor", "patch")
					}
				}
			}
			if !sawActions {
				t.Error("missing github-actions ecosystem")
			}
		})
	}
}

func checkCoupledActions(t *testing.T, groups map[string]templateGroup) {
	t.Helper()
	for name, patterns := range map[string][]string{
		"codeql-action":    {"github/codeql-action*"},
		"artifact-actions": {"actions/upload-artifact", "actions/download-artifact"},
	} {
		group := groups[name]
		checkGroupValues(t, name+" patterns", group.Patterns, patterns...)
		checkGroupValues(t, name+" update-types", group.Types, "major", "minor", "patch")
		for _, pattern := range patterns {
			if !slices.Contains(groups["actions"].Exclude, pattern) {
				t.Errorf("actions catch-all must exclude %q", pattern)
			}
		}
	}
}

func checkGroupValues(t *testing.T, name string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}
