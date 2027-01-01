package audit

import (
	"os"
	"strings"
	"testing"

	"github.com/jpvelasco/fundamentum/internal/steps"
)

func TestCoverageScheduleCheck(t *testing.T) {
	const bot = `
on: pull_request
jobs:
  auto-merge:
    if: github.actor == 'dependabot[bot]'
    steps:
      - run: gh pr merge "$PR" --auto --squash
`
	const noSchedule = `
on: [push, workflow_dispatch]
jobs:
  codacy-upload:
    runs-on: ubuntu-latest
`
	const scheduled = `
on:
  schedule:
    - cron: "23 6 * * 1"
jobs:
  codacy-upload:
    runs-on: ubuntu-latest
`
	for _, tt := range []struct {
		name       string
		workflows  map[string]string
		skip       []string
		wantStatus status
		wantCheck  bool
	}{
		{"missing", map[string]string{"bot.yml": bot, "ci.yml": noSchedule}, nil, statusWarn, true},
		{"scheduled", map[string]string{"bot.yml": bot, "ci.yml": scheduled}, nil, statusPass, true},
		{"excluded event", map[string]string{"bot.yml": bot, "ci.yml": strings.Replace(scheduled, "runs-on: ubuntu-latest", "if: github.event_name == 'push'\n    runs-on: ubuntu-latest", 1)}, nil, statusWarn, true},
		{"allowed alternative", map[string]string{"bot.yml": bot, "ci.yml": strings.Replace(scheduled, "runs-on: ubuntu-latest", "if: github.ref == 'refs/heads/main' || github.event_name == 'push'\n    runs-on: ubuntu-latest", 1)}, nil, statusPass, true},
		{"empty cron", map[string]string{"bot.yml": bot, "ci.yml": strings.Replace(scheduled, "23 6 * * 1", "", 1)}, nil, statusWarn, true},
		{"invalid workflow", map[string]string{"bot.yml": bot, "ci.yml": "codacy-upload: ["}, nil, statusWarn, true},
		{"no bot", map[string]string{"ci.yml": noSchedule}, nil, statusPass, false},
		{"excluded CI", map[string]string{"bot.yml": bot, "ci.yml": noSchedule}, []string{"ci.yml"}, statusPass, false},
		{"commented command", map[string]string{"bot.yml": strings.Replace(bot, "gh pr merge", "# gh pr merge", 1), "ci.yml": noSchedule}, nil, statusPass, false},
		{"opposite condition", map[string]string{"bot.yml": strings.Replace(bot, "==", "!=", 1), "ci.yml": noSchedule}, nil, statusPass, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := coverageScheduleCheck(tt.workflows, steps.New(tt.skip, nil))
			if ok != tt.wantCheck || (ok && got.Status != tt.wantStatus) {
				t.Fatalf("check = %+v, %v", got, ok)
			}
			if ok && got.Status == statusWarn && (!strings.Contains(got.Detail, "schedule") || !strings.Contains(got.Detail, "ci.yml")) {
				t.Fatalf("warning must name the missing trigger and workflow: %s", got.Detail)
			}
		})
	}
}

func TestCoverageScheduleCheckLiveWorkflows(t *testing.T) {
	bot, err := os.ReadFile("../../.github/workflows/dependabot-auto-merge.yml")
	if err != nil {
		t.Fatal(err)
	}
	ci, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	got, ok := coverageScheduleCheck(map[string]string{"bot.yml": string(bot), "ci.yml": string(ci)}, steps.New(nil, nil))
	if !ok || got.Status != statusPass {
		t.Fatalf("live workflows = %+v, %v", got, ok)
	}
}
