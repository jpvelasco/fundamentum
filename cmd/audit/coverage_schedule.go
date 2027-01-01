package audit

import (
	"regexp"
	"sort"
	"strings"

	"github.com/jpvelasco/fundamentum/internal/steps"
	"gopkg.in/yaml.v3"
)

type coverageWorkflow struct {
	On   any `yaml:"on"`
	Jobs map[string]struct {
		If    string `yaml:"if"`
		Steps []struct {
			If  string `yaml:"if"`
			Run string `yaml:"run"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

var dependabotMergeCommand = regexp.MustCompile(`(?m)^\s*gh\s+pr\s+merge\b[^\n]*\s--auto(?:\s|$)`)

func coverageScheduleCheck(workflows map[string]string, selector steps.Selector) (check, bool) {
	const name = "Codacy schedule trigger"
	parsed := make(map[string]coverageWorkflow)
	autoMerge := false
	var findings []string
	for path, content := range workflows {
		if selector.ExcludeFileReason(path) != "" {
			continue
		}
		var wf coverageWorkflow
		if err := yaml.Unmarshal([]byte(content), &wf); err != nil {
			lower := strings.ToLower(content)
			if strings.Contains(lower, "codacy-upload") || strings.Contains(lower, "dependabot") {
				findings = append(findings, path+" (could not parse workflow)")
			}
			continue
		}
		parsed[path] = wf
		for _, job := range wf.Jobs {
			for _, step := range job.Steps {
				run := strings.ToLower(step.Run)
				if (isDependabotGuard(job.If) || isDependabotGuard(step.If)) && dependabotMergeCommand.MatchString(run) {
					autoMerge = true
				}
			}
		}
	}
	if len(findings) > 0 {
		sort.Strings(findings)
		return check{Name: name, Status: statusWarn, Detail: "could not verify coverage schedule: " + strings.Join(findings, ", ")}, true
	}
	if !autoMerge {
		return check{}, false
	}
	hasCodacy := false
	for path, wf := range parsed {
		job, ok := wf.Jobs["codacy-upload"]
		if !ok {
			continue
		}
		hasCodacy = true
		if !hasScheduledCron(wf.On) {
			findings = append(findings, path+" (missing schedule trigger)")
		} else if eventGuardMayExcludeSchedule(job.If) {
			findings = append(findings, path+" (codacy-upload condition may exclude schedule)")
		}

	}
	if !hasCodacy {
		return check{}, false
	}
	if len(findings) == 0 {
		return check{Name: name, Status: statusPass, Detail: "schedule trigger present; verify the upload and artifact conditions also allow scheduled runs"}, true
	}
	sort.Strings(findings)
	return check{Name: name, Status: statusWarn, Detail: "Dependabot auto-merge can skip push CI; check Codacy coverage: " + strings.Join(findings, ", ")}, true
}

func eventGuardMayExcludeSchedule(condition string) bool {
	condition = strings.ReplaceAll(strings.ToLower(condition), " ", "")
	if condition == "false" || condition == "${{false}}" {
		return true
	}
	if !strings.Contains(condition, "github.event_name==") ||
		strings.Contains(condition, "github.event_name!=") ||
		strings.Contains(condition, "github.event_name=='schedule'") ||
		strings.Contains(condition, `github.event_name=="schedule"`) {
		return false
	}
	for _, alternative := range strings.Split(condition, "||") {
		if !strings.Contains(alternative, "github.event_name==") {
			return false
		}
	}
	return true
}

func isDependabotGuard(condition string) bool {
	condition = strings.ReplaceAll(strings.ToLower(condition), " ", "")
	condition = strings.TrimPrefix(condition, "${{")
	condition = strings.TrimSuffix(condition, "}}")
	for _, field := range []string{"github.actor", "github.event.pull_request.user.login"} {
		for _, quote := range []string{"'", `"`} {
			if condition == field+"=="+quote+"dependabot[bot]"+quote {
				return true
			}
		}
	}
	return false
}

func hasScheduledCron(on any) bool {
	events, _ := on.(map[string]any)
	schedules, _ := events["schedule"].([]any)
	for _, entry := range schedules {
		schedule, _ := entry.(map[string]any)
		cron, _ := schedule["cron"].(string)
		if len(strings.Fields(cron)) == 5 {
			return true
		}
	}
	return false
}
