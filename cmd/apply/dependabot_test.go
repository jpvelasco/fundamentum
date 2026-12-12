package apply

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/cmd/globals"
	"github.com/jpvelasco/fundamentum/internal/templatefs"
	"github.com/jpvelasco/fundamentum/internal/wizard"
)

func TestFileItemActionDependabotGroups(t *testing.T) {
	const path = ".github/dependabot.yml"
	const base = `version: 2
updates:
  - package-ecosystem: gomod
    directory: /
    schedule: {interval: weekly}
    groups:
      gomod: {patterns: ['*'], update-types: [minor, patch]}
`
	const custom = `version: 2
updates:
  - package-ecosystem: gomod
    directories: ['/']
    schedule: {interval: daily}
    groups:
      aws-sdk: {patterns: ['github.com/aws/*'], update-types: [minor, patch]}
      gomod: {patterns: ['*'], exclude-patterns: ['github.com/aws/*'], update-types: [patch]}
`
	for _, tc := range []struct {
		name, live string
		want       wizard.Action
	}{
		{"custom groups and stricter limits", custom, wizard.ActionSkip},
		{"old flat catch-all", strings.Replace(base, ", update-types: [minor, patch]", "", 1), wizard.ActionUpdate},
		{"allows major bumps", strings.Replace(custom, "update-types: [patch]", "update-types: [major, patch]", 1), wizard.ActionUpdate},
		{"different directory", strings.Replace(custom, "['/']", "['/subdir']", 1), wizard.ActionUpdate},
		{"missing ecosystem", strings.Replace(custom, "package-ecosystem: gomod", "package-ecosystem: npm", 1), wizard.ActionUpdate},
		{"different target branch", strings.Replace(custom, "    groups:", "    target-branch: release\n    groups:", 1), wizard.ActionUpdate},
		{"security updates only", strings.Replace(custom, "gomod: {patterns:", "gomod: {applies-to: security-updates, patterns:", 1), wizard.ActionUpdate},
		{"missing group", strings.Replace(custom, "gomod: {patterns:", "other: {patterns:", 1), wizard.ActionUpdate},
		{"missing catch-all pattern", strings.Replace(custom, "['*']", "['example.org/*']", 1), wizard.ActionUpdate},
		{"invalid YAML", "updates: [", wizard.ActionUpdate},
		{"wrong version", strings.Replace(custom, "version: 2", "version: 1", 1), wizard.ActionUpdate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, c := newTestServer(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/repos/o/r/contents/"+path {
					_ = json.NewEncoder(w).Encode(map[string][]byte{"content": []byte(tc.live)})
					return
				}
				http.NotFound(w, r)
			})
			defer srv.Close()
			action, detail, err := fileItemAction(c, "o", "r", path, base)
			if err != nil || action != tc.want {
				t.Fatalf("action = %v (%s), %v; want %v", action, detail, err, tc.want)
			}
			if tc.want == wizard.ActionSkip && !strings.Contains(detail, "groups") {
				t.Errorf("skip should explain why the groups were kept, got %q", detail)
			}
		})
	}
}

func TestDryRunDependabotMigration(t *testing.T) {
	shipped, err := fs.ReadFile(templatefs.FS, "dotgithub/go_dependabot.yml")
	if err != nil {
		t.Fatal(err)
	}
	const legacy = `version: 2
updates:
  - package-ecosystem: github-actions
    directory: /
    schedule: {interval: weekly}
    groups: {github-actions: {patterns: ['*']}}
  - package-ecosystem: gomod
    directory: /
    schedule: {interval: weekly}
    groups: {gomod: {patterns: ['*']}}
`
	dryRun, only := globals.DryRun, globals.OnlySteps
	t.Cleanup(func() { globals.DryRun, globals.OnlySteps = dryRun, only })
	globals.DryRun, globals.OnlySteps = true, []string{dependabotPath}
	for _, tc := range []struct{ name, live, row, summary string }{
		{"flat groups", legacy, "would update", "1 to update"},
		{"compatible policy", "# Reviewed\n" + string(shipped), "keeping repository Dependabot groups", "1 already exist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flow := runFlowHandler()
			srv, c := newTestServer(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("dry run issued a %s request", r.Method)
				}
				if r.URL.Path == "/repos/owner/repo/contents/"+dependabotPath {
					_ = json.NewEncoder(w).Encode(map[string][]byte{"content": []byte(tc.live)})
					return
				}
				flow(w, r)
			})
			defer srv.Close()
			var out strings.Builder
			if err := runWithClient(c, "owner", "repo", strings.NewReader(""), &out); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), tc.row) || !strings.Contains(out.String(), tc.summary) {
				t.Errorf("plan must show %q and %q:\n%s", tc.row, tc.summary, &out)
			}
		})
	}
}

func TestDependabotGroupCoverageAcrossEcosystems(t *testing.T) {
	const actions = `  - package-ecosystem: github-actions
    directory: /
    groups:
      artifact-actions: {patterns: [actions/upload-artifact, actions/download-artifact], update-types: [major, minor, patch]}
      actions: {patterns: ['*'], exclude-patterns: [actions/upload-artifact, actions/download-artifact], update-types: [minor, patch]}
`
	const gomod = `  - package-ecosystem: gomod
    directory: /
    groups:
      gomod: {patterns: ['*'], update-types: [minor, patch]}
`
	const header = "version: 2\nupdates:\n"
	const shipped = header + actions + gomod
	for _, tc := range []struct {
		name, live string
		want       bool
	}{
		{"reordered ecosystems and implicit all update types", header + gomod + strings.Replace(actions, ", update-types: [major, minor, patch]", "", 1), true},
		{"missing second ecosystem", header + actions, false},
		{"missing paired action", strings.Replace(shipped, "patterns: [actions/upload-artifact, actions/download-artifact]", "patterns: [actions/upload-artifact]", 1), false},
		{"catch-all missing an exclusion", strings.Replace(shipped, "exclude-patterns: [actions/upload-artifact, actions/download-artifact]", "exclude-patterns: [actions/upload-artifact]", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := keepsDependabotGroups([]byte(tc.live), []byte(shipped)); got != tc.want {
				t.Errorf("keepsDependabotGroups = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDependabotKeepsUnreadableContents(t *testing.T) {
	for name, response := range map[string]map[string]string{
		"content omitted by GitHub": {"encoding": "none", "content": ""},
		"invalid base64":            {"encoding": "base64", "content": "@invalid"},
	} {
		t.Run(name, func(t *testing.T) {
			srv, c := newTestServer(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/repos/o/r/contents/"+dependabotPath {
					_ = json.NewEncoder(w).Encode(response)
					return
				}
				http.NotFound(w, r)
			})
			defer srv.Close()
			action, detail, err := fileItemAction(c, "o", "r", dependabotPath, "version: 2\n")
			if err != nil || action != wizard.ActionSkip || !strings.Contains(detail, "could not read") {
				t.Errorf("unreadable Dependabot file: action=%v detail=%q err=%v", action, detail, err)
			}
		})
	}
}
