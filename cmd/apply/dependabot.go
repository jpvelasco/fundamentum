package apply

import (
	"slices"

	"gopkg.in/yaml.v3"
)

const dependabotPath = ".github/dependabot.yml"

type dependabotConfig struct {
	Version int
	Updates []dependabotUpdate
}

type dependabotUpdate struct {
	Ecosystem    string `yaml:"package-ecosystem"`
	Directory    string
	Directories  []string
	TargetBranch string `yaml:"target-branch"`
	Groups       map[string]dependabotGroup
}

type dependabotGroup struct {
	Patterns  []string
	Excludes  []string `yaml:"exclude-patterns"`
	Types     []string `yaml:"update-types"`
	AppliesTo string   `yaml:"applies-to"`
}

// keepsDependabotGroups recognizes the shipped version-update policies even
// when the repo adds groups, exclusions or tighter update-type limits.
func keepsDependabotGroups(live, shipped []byte) bool {
	var current, baseline dependabotConfig
	if yaml.Unmarshal(shipped, &baseline) != nil || baseline.Version != 2 || len(baseline.Updates) == 0 {
		return false
	}
	if yaml.Unmarshal(live, &current) != nil || current.Version != baseline.Version {
		return false
	}
	for _, required := range baseline.Updates {
		if !slices.ContainsFunc(current.Updates, func(u dependabotUpdate) bool { return u.covers(required) }) {
			return false
		}
	}
	return true
}

func (u dependabotUpdate) covers(required dependabotUpdate) bool {
	if u.Ecosystem != required.Ecosystem || u.TargetBranch != required.TargetBranch ||
		(u.Directory != required.Directory && !slices.Contains(u.Directories, required.Directory)) {
		return false
	}
	for name, want := range required.Groups {
		got, ok := u.Groups[name]
		if !ok || !got.covers(want) {
			return false
		}
	}
	return len(required.Groups) > 0
}

func (g dependabotGroup) covers(want dependabotGroup) bool {
	types := g.Types
	if len(types) == 0 {
		// Dependabot defaults an omitted update-types to all three levels.
		types = []string{"major", "minor", "patch"}
	}
	return (g.AppliesTo == "" || g.AppliesTo == "version-updates") &&
		containsAll(g.Patterns, want.Patterns) && containsAll(g.Excludes, want.Excludes) &&
		containsAll(want.Types, types)
}

func containsAll(values, required []string) bool {
	for _, v := range required {
		if !slices.Contains(values, v) {
			return false
		}
	}
	return true
}
