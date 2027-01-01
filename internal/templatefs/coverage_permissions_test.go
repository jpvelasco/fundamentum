package templatefs

import (
	"io/fs"
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestCoverageUploadTrustBoundaries(t *testing.T) {
	live, err := os.ReadFile(liveCIWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	template, err := fs.ReadFile(FS, "dotgithub/workflows/public_ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, branch   string
		content        []byte
		codacySchedule bool
	}{
		{"live", "main", live, true},
		{"template", "{{.DefaultBranch}}", template, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var workflow struct {
				On          map[string]any
				Permissions map[string]string
				Jobs        map[string]struct {
					If          string
					Environment string
					Permissions map[string]string
					Steps       []struct {
						Uses string
						If   string
						With map[string]any
						Env  map[string]string
					}
				}
			}
			if err := yaml.Unmarshal(tc.content, &workflow); err != nil {
				t.Fatal(err)
			}
			if _, ok := workflow.On["workflow_dispatch"]; !ok {
				t.Error("CI must support manual coverage refreshes")
			}
			schedule, ok := workflow.On["schedule"].([]any)
			if !ok || len(schedule) == 0 {
				t.Error("CI must schedule coverage refreshes with a cron expression")
			} else {
				entry, ok := schedule[0].(map[string]any)
				cron, valid := entry["cron"].(string)
				if !ok || !valid || strings.TrimSpace(cron) == "" {
					t.Error("CI schedule must include a cron expression")
				}
			}
			for scope, grant := range workflow.Permissions {
				if grant == "write" {
					t.Errorf("workflow grants %s: write to untrusted jobs", scope)
				}
			}
			testJob := workflow.Jobs["test"]
			if testJob.Environment != "" {
				t.Error("test job must not access environment secrets")
			}
			for scope, grant := range testJob.Permissions {
				if grant == "write" {
					t.Errorf("test job grants %s: write", scope)
				}
			}
			trustedRun := "github.ref == 'refs/heads/" + tc.branch + "' && (github.event_name == 'push' || github.event_name == 'workflow_dispatch')"
			codacyRun := trustedRun
			if tc.codacySchedule {
				codacyRun = "github.ref == 'refs/heads/" + tc.branch + "' && (github.event_name == 'push' || github.event_name == 'workflow_dispatch' || github.event_name == 'schedule')"
			}
			var artifactGuard string
			uploads := 0
			for _, step := range testJob.Steps {
				if strings.HasPrefix(step.Uses, "actions/upload-artifact@") && step.With["name"] == "coverage-${{ matrix.os }}" {
					artifactGuard = step.If
				}
				if !strings.HasPrefix(step.Uses, "codecov/codecov-action@") {
					continue
				}
				uploads++
				// Tokenless upload must be restricted to public same-repo PRs.
				// Fork PRs are excluded because OIDC tokens are not issued to
				// forked-repo runs (issue #329).
				wantIf := "github.event_name == 'pull_request' && github.event.repository.private == false && github.event.pull_request.head.repo.full_name == github.repository"
				if step.If != wantIf {
					t.Errorf("tokenless upload must be restricted to public same-repo PRs: %s", step.If)
				}
				if len(step.Env) != 0 || step.With["token"] != nil || step.With["use_oidc"] != false {
					t.Error("PR upload must use neither secrets nor OIDC")
				}
				for key, want := range map[string]string{
					"files":           "./coverage.out",
					"override_commit": "${{ github.event.pull_request.head.sha }}",
					"override_pr":     "${{ github.event.number }}",
					"override_branch": "pr${{ github.event.number }}:${{ github.head_ref }}",
					"slug":            "${{ github.repository }}",
				} {
					if step.With[key] != want {
						t.Errorf("PR upload %s = %v, want %s", key, step.With[key], want)
					}
				}
			}
			if uploads != 1 {
				t.Errorf("expected one tokenless PR coverage upload, got %d", uploads)
			}
			// The artifact feeds both uploaders, so it must run whenever either
			// does; the Codecov job alone stays on the push/dispatch boundary.
			if artifactGuard != codacyRun {
				t.Errorf("coverage artifact guard = %q, want %q", artifactGuard, codacyRun)
			}
			for job, want := range map[string]string{
				"coverage-upload": trustedRun,
				"codacy-upload":   codacyRun,
			} {
				if got := workflow.Jobs[job].If; got != want {
					t.Errorf("%s guard = %q, want %q", job, got, want)
				}
			}
			if workflow.Jobs["coverage-upload"].Permissions["id-token"] != "write" {
				t.Error("trusted Codecov upload must use OIDC")
			}
			if workflow.Jobs["codacy-upload"].Environment != "codacy" {
				t.Error("Codacy secret must be scoped to its environment")
			}
		})
	}
}
