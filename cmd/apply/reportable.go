package apply

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/jpvelasco/fundamentum/cmd/globals"
	"github.com/jpvelasco/fundamentum/internal/github"
	"github.com/jpvelasco/fundamentum/internal/steps"
	"github.com/jpvelasco/fundamentum/internal/templates"
)

const workflowDir = ".github/workflows/"

// CIWorkflowPath is the starter CI workflow. Once it exists it belongs to the
// repo: apply never rewrites it unless the operator names it with --only,
// because a rewrite dropped merge-blocking jobs and narrowed scanner
// suppressions on real repos (#348, #357). Audit still reports the drift.
const CIWorkflowPath = workflowDir + "ci.yml"

// namedInOnly reports whether --only names the exact file path.
func namedInOnly(path string) bool {
	return slices.ContainsFunc(globals.OnlySteps, func(token string) bool { return strings.EqualFold(token, path) })
}

// repoOwnedCIDetail explains why an existing ci.yml was left alone, naming
// the checks the shipped template would have removed when they can be read.
func repoOwnedCIDetail(c *github.Client, owner, repo, shipped string) string {
	detail := "repo-owned CI differs from the template; left as is — name it with --only " + CIWorkflowPath + " to replace it"
	live, ok, err := c.ReadFileContents(owner, repo, CIWorkflowPath)
	if err != nil || !ok {
		return detail
	}
	liveNames := github.WorkflowChecks(map[string]string{CIWorkflowPath: string(live)})
	shippedNames := github.WorkflowChecks(map[string]string{CIWorkflowPath: shipped})
	if !liveNames.Exact || !shippedNames.Exact {
		return detail
	}
	var removed []string
	for name := range liveNames.Names {
		if !shippedNames.Names[name] {
			removed = append(removed, name)
		}
	}
	if len(removed) == 0 {
		return detail
	}
	slices.Sort(removed)
	return detail + " (replacing it would remove: " + strings.Join(removed, ", ") + ")"
}

// EffectiveWorkflows is the workflow set a repo will have once apply has
// run: its live files overlaid with the rendered ones apply will write. A
// rendered file is left out when the step selector excludes it, or when
// --no-overwrite protects an existing live copy. Passing nil rendered files
// yields the live set (audit's view).
func EffectiveWorkflows(live map[string]string, rendered []templates.RenderedFile) map[string]string {
	effective := maps.Clone(live)
	if effective == nil {
		effective = map[string]string{}
	}
	selector := steps.New(globals.SkipTokens(), globals.OnlySteps)
	for _, file := range rendered {
		if !strings.HasPrefix(file.Path, workflowDir) || !selector.IncludeFile(file.Path) {
			continue
		}
		if _, exists := live[file.Path]; exists && globals.NoOverwrite {
			continue
		}
		effective[file.Path] = file.Content
	}
	return effective
}

// ReportableChecks keeps only the required contexts some workflow in the
// effective set actually reports. A context nothing reports blocks every
// merge forever, so unreportable DEFAULT contexts are dropped with a notice;
// contexts the operator named via --require-checks are kept (they may come
// from a third-party app) with a warning. When workflow names cannot be
// resolved statically the lists pass through untouched.
func ReportableChecks(effective map[string]string, checks, shipped []string, out io.Writer) ([]string, []string) {
	emitted := github.WorkflowChecks(effective)
	missing := emitted.Missing(checks)
	if len(missing) == 0 {
		return checks, shipped
	}
	list := strings.Join(missing, ", ")
	switch {
	case !emitted.Exact:
		_, _ = fmt.Fprintf(out, "note: could not verify that workflows report required check(s) %s (reusable workflows or dynamic matrices); leaving them as configured\n", list)
		return checks, shipped
	case globals.RequireChecks != nil:
		_, _ = fmt.Fprintf(out, "warning: --require-checks names %s, but no workflow reports it; if no app posts it either, every merge will block. Fix the workflow or drop the check\n", list)
		return checks, shipped
	}
	_, _ = fmt.Fprintf(out, "note: not requiring %s: no workflow in this repo reports it (it would block every merge). Add the job or pass --require-checks to override\n", list)
	keep := func(name string) bool { return !slices.Contains(missing, name) }
	return slices.DeleteFunc(slices.Clone(checks), func(n string) bool { return !keep(n) }),
		slices.DeleteFunc(slices.Clone(shipped), func(n string) bool { return !keep(n) })
}
