// Package audit implements the "fundamentum audit" command.
package audit

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jpvelasco/fundamentum/cmd/apply"
	"github.com/jpvelasco/fundamentum/cmd/globals"
	"github.com/jpvelasco/fundamentum/cmd/util"
	"github.com/jpvelasco/fundamentum/internal/github"
	"github.com/jpvelasco/fundamentum/internal/overrides"
	"github.com/jpvelasco/fundamentum/internal/steps"
	"github.com/jpvelasco/fundamentum/internal/templates"
)

// newClient creates the GitHub API client; a package-level var so tests can
// inject a client pointed at a mock server.
var newClient = github.NewClient

// NewCmd returns the audit subcommand.
func NewCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "audit OWNER/REPO",
		Short: "Verify a repo matches the Fundamentum harden baseline",
		Long: `Compare a GitHub repository against the intended Fundamentum baseline
without changing anything. Prints a compact PASS/FAIL/WARN/SKIP report.

FAIL — required drift (missing baseline files, weakened ruleset, disabled
       core settings). Fails the run.
WARN — optional drift (content drift on a shipped file, optional tag
       ruleset or secret-scanning drift). Fails only with --strict.
SKIP — intentionally not checked (a step or file excluded via --skip /
       --only, secret scanning on a private repo without GHAS, plan-gated
       protection). Never fails.

A repo whose settings are STRICTER than the baseline passes: required
status checks are judged as "at least the intended ones", and stricter
review settings never count as drift.

--app-audit checks only named apps from the app_audit baseline block.
It defaults on with --bot-managed; --app-audit=false disables it.
No app credentials means SKIP. App keys permit grant/scope checks and
mint a metadata-only token; supplied installation tokens provide partial
evidence (WARN). Other apps are not inventoried. No installations are changed.

Examples:
  fundamentum audit OWNER/REPO
  fundamentum --preset oss audit OWNER/REPO
  fundamentum --ci generic audit OWNER/REPO
  fundamentum --skip socket.yml audit OWNER/REPO
  fundamentum --strict audit OWNER/REPO`,
		Args: cobra.ExactArgs(1),
		RunE: run,
	}
}

func run(cmd *cobra.Command, args []string) error {
	// Runtime errors must not dump the usage block after the report.
	cmd.SilenceUsage = true

	owner, repo, err := util.ParseOwnerRepo(args[0])
	if err != nil {
		return err
	}
	token, err := util.RequireToken(globals.Token)
	if err != nil {
		return err
	}
	client := newClient(token, globals.Verbose)
	err = runWithClient(client, owner, repo, cmd.OutOrStdout())
	client.PrintUsage(cmd.ErrOrStderr())
	return err
}

// status is the audit verdict for one check.
type status int

const (
	statusPass status = iota
	statusFail
	statusWarn
	statusSkip
)

func (s status) String() string {
	switch s {
	case statusFail:
		return "FAIL"
	case statusWarn:
		return "WARN"
	case statusSkip:
		return "SKIP"
	default:
		return "PASS"
	}
}

type check struct {
	Name   string
	Status status
	Detail string
}

// RunWithClientForMCP runs the read-only audit for the MCP server, writing
// the report to stdout. Callers set globals.Preset / flags first.
func RunWithClientForMCP(client *github.Client, owner, repo string, stdout io.Writer) error {
	return runWithClient(client, owner, repo, stdout)
}

func runWithClient(client *github.Client, owner, repo string, stdout io.Writer) error {
	if err := globals.LoadSharedFlags(); err != nil {
		return err
	}
	info, err := client.GetRepo(owner, repo)
	if err != nil {
		return fmt.Errorf("get repo: %w", err)
	}

	selector := steps.New(globals.SkipTokens(), globals.OnlySteps)

	if err := apply.ValidateBotManagedFlags(); err != nil {
		return err
	}
	opts := github.BranchProtectionOptions{
		SkipCodeOwners:  strings.EqualFold(info.OwnerType, "Organization"),
		StrictChecks:    globals.BranchUpToDate,
		StrictChecksSet: globals.BranchUpToDateSet,
		BotManaged:      globals.BotManaged,
		MergeQueue:      globals.MergeQueue,
		PolicyChecks:    globals.PolicyChecks,
		Public:          github.IsPublicVisibility(info.Visibility),
	}
	m, err := templates.DetectManifests(func(path string) (bool, error) {
		return client.AnyFileExists(owner, repo, []string{path})
	})
	if err != nil {
		return err
	}
	pack, err := templates.ResolveCIPackFrom(globals.CIPack, m)
	if err != nil {
		return err
	}
	data, err := apply.RenderData(client, info, pack, strings.EqualFold(info.OwnerType, "Organization"))
	if err != nil {
		return err
	}
	files, err := templates.Render(data)
	if err != nil {
		return fmt.Errorf("render templates: %w", err)
	}
	checksWanted, shipped, rollout, err := apply.ResolvePIIChecks(client, info, pack, files)
	if err != nil {
		return fmt.Errorf("check pii-gate rollout: %w", err)
	}
	// Gate files apply would hold back (no reviewed policy yet, or a dirty
	// tree) are not expected on the repo, so their absence is not a FAIL.
	files, _, err = apply.HoldBackPIIGate(client, info, files, rollout)
	if err != nil {
		return err
	}
	liveWorkflows, err := client.WorkflowFiles(owner, repo)
	if err != nil {
		return fmt.Errorf("read workflows to verify required checks: %w", err)
	}
	checksWanted, shipped = apply.ReportableChecks(liveWorkflows, checksWanted, shipped, io.Discard)
	opts.ShippedChecks = shipped
	// On a free-tier private repo GitHub 403s both the rulesets and classic
	// branch-protection probes with an "Upgrade to GitHub Pro" body, so plan
	// all three absent (the report then shows SKIP plan-gated) rather than
	// aborting.
	protectionUnavailable := false
	branchPlan, err := client.PlanBranchRuleset(owner, repo, checksWanted, opts)
	protectionUnavailable = protectionUnavailable || github.IsBranchProtectionUnavailable(err)
	if err != nil && !github.IsBranchProtectionUnavailable(err) {
		return fmt.Errorf("check branch ruleset: %w", err)
	}
	tagPlan, err := client.PlanTagRuleset(owner, repo)
	protectionUnavailable = protectionUnavailable || github.IsBranchProtectionUnavailable(err)
	if err != nil && !github.IsBranchProtectionUnavailable(err) {
		return fmt.Errorf("check tag ruleset: %w", err)
	}
	classicExists, err := client.ClassicProtectionExists(owner, repo, info.DefaultBranch)
	protectionUnavailable = protectionUnavailable || github.IsBranchProtectionUnavailable(err)
	if err != nil && !github.IsBranchProtectionUnavailable(err) {
		return fmt.Errorf("check classic protection: %w", err)
	}

	// Free-tier guard: the shipped Actions workflow enforces PR discipline
	// where the platform plan refuses branch protection (GitHub Free private
	// repos cannot have protected branches; the guard reverts direct pushes).
	guardExists, err := client.AnyFileExists(owner, repo, []string{github.FreeTierGuardPath})
	if err != nil {
		return fmt.Errorf("check free-tier guard: %w", err)
	}
	// Security posture is judged against the same intended baseline apply
	// enforces (Dependabot alerts + security updates everywhere; secret
	// scanning, push protection, and CodeQL where the visibility/plan offers
	// them) — sharing apply.SecurityMissing keeps the two from drifting.
	advancedCodeQL := false
	for _, f := range files {
		if f.Path == ".github/workflows/codeql.yml" {
			advancedCodeQL = true
			break
		}
	}
	secOpts := github.SecurityOptions{
		Visibility:     info.Visibility,
		AdvancedCodeQL: advancedCodeQL,
		PaidFeatures:   globals.AdvancedSecurity || github.IsPublicVisibility(info.Visibility),
	}
	missing, skipped, err := apply.SecurityMissing(client, info, owner, repo, secOpts)
	if err != nil {
		return fmt.Errorf("check security: %w", err)
	}

	// Validate --skip/--only tokens the same way apply does: a typo must be
	// an error, not a silent no-op that audits steps the operator excluded.
	paths := make([]string, 0, len(files))
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	if unknown := steps.New(globals.SkipSteps, globals.OnlySteps).Unknown(paths); len(unknown) > 0 {
		return fmt.Errorf("unknown --skip/--only key(s): %s — use settings, protect-main, protect-version-tags, security, labels, files, or an exact shipped file path", strings.Join(unknown, ", "))
	}

	results := []check{
		branchCheck(branchPlan, classicExists, protectionUnavailable, guardExists, selector),
		reportableChecksCheck(branchPlan, liveWorkflows, selector),
		jobTimeoutsCheck(liveWorkflows, selector),
		tagCheck(tagPlan, protectionUnavailable, selector),
		boolCheck("auto-delete branches", info.DeleteBranchOnMerge, "delete_branch_on_merge is false", steps.Settings, selector),
		securityCheck(missing, skipped, selector),
	}
	if coverage, ok := coverageScheduleCheck(liveWorkflows, selector); ok {
		results = append(results, coverage)
	}
	required, detail, err := apply.InspectPIIRule(branchPlan, rollout)
	if err != nil {
		return err
	}
	rolloutStatus := statusWarn
	switch {
	case required && !rollout.Ready:
		// A live broken requirement is visible even when opted out.
	case rollout.OptedOut:
		rolloutStatus = statusSkip
	case rollout.Ready && required:
		rolloutStatus = statusPass
	case rollout.Ready:
		rolloutStatus = statusWarn
		detail = "ready; requirement follows --require-checks and protection availability"
	}
	results = append(results, check{Name: "pii-gate rollout", Status: rolloutStatus, Detail: detail})
	if c, ok := mergeGroupCheck(branchPlan, liveWorkflows, selector); ok {
		results = append(results, c)
	}
	labels, err := labelChecks(client, owner, repo, selector)
	if err != nil {
		return fmt.Errorf("check labels: %w", err)
	}
	results = append(results, labels...)
	if opts.SquashOnly() {
		results = append(results, squashOnlyCheck(info.SquashOnlyDrift(), globals.BotManaged, selector))
	}
	for _, f := range files {
		if !selector.IncludeFile(f.Path) {
			results = append(results, skipFileCheck(f.Path, selector))
			continue
		}
		results = append(results, fileCheck(client, owner, repo, f.Path, []byte(f.Content)))
	}

	// Bot-managed posture probes report WARN rather than FAIL; --strict
	// promotes warnings to a failed run. They never change repository state.
	if globals.BotManaged && selector.IncludeStep(steps.Actions) {
		results = append(results, botManagedChecks(client, owner, repo, info.DefaultBranch)...)
	}
	// pull_request_target is a default-path concern: a PR-head checkout is a
	// pwn-request whether or not the bot-managed profile is in use.
	if selector.IncludeStep(steps.Actions) {
		results = append(results, pullRequestTargetChecks(client, owner, repo)...)
	}
	if appCheck := appAuditCheck(client, owner, repo, selector); appCheck != nil {
		results = append(results, *appCheck)
	}

	_, _ = fmt.Fprint(stdout, formatReport(owner, repo, results))
	if failedRequired(results) {
		return fmt.Errorf("audit failed for %s/%s", owner, repo)
	}
	return nil
}

// skipCheck is a SKIP row for a step excluded via --skip / --only.
func skipCheck(step string, selector steps.Selector) check {
	return check{Name: step, Status: statusSkip, Detail: "opted out (" + selector.ExcludeReason(step) + ")"}
}

// skipFileCheck is a SKIP row for a shipped file excluded via --skip / --only.
func skipFileCheck(path string, selector steps.Selector) check {
	return check{Name: path, Status: statusSkip, Detail: "opted out (" + selector.ExcludeFileReason(path) + ")"}
}

// stepSkipped returns a SKIP row when the step is opted out, otherwise ok=false.
func stepSkipped(step string, selector steps.Selector) (check, bool) {
	if selector.IncludeStep(step) {
		return check{}, false
	}
	return skipCheck(step, selector), true
}

// branchCheck judges protect-main: existing + not-weaker = PASS (stricter
// hand-tuned rulesets pass), drift = FAIL, classic only = FAIL, missing =
// FAIL, plan-gated = judged by the free-tier Actions guard (PASS when the
// guard is present; FAIL with re-apply guidance when it is not).
func branchCheck(plan github.RulesetPlan, classicExists, protectionUnavailable, guardExists bool, selector steps.Selector) check {
	name := "protect-main"
	if c, ok := stepSkipped(steps.ProtectMain, selector); ok {
		c.Name = name
		return c
	}
	if protectionUnavailable && !plan.Exists && !classicExists {
		if guardExists {
			return check{Name: name, Status: statusPass, Detail: "enforced via free-tier Actions guard (" + github.FreeTierGuardPath + ")"}
		}
		return check{Name: name, Status: statusFail, Detail: "missing — branch protection is plan-gated and the free-tier guard is not installed; re-apply to ship it, upgrade to GitHub Pro, or use Settings → Branches"}
	}
	switch {
	case plan.Exists && len(plan.Drift) == 0:
		return check{Name: name, Status: statusPass, Detail: github.ReviewProfile(plan.Live)}
	case plan.Exists:
		return check{Name: name, Status: statusFail, Detail: "weaker than baseline: " + strings.Join(plan.Drift, ", ")}
	case classicExists:
		return check{Name: name, Status: statusFail, Detail: "classic protection only"}
	default:
		return check{Name: name, Status: statusFail, Detail: "missing"}
	}
}

// reportableChecksCheck WARNs when the live protect-main ruleset requires a
// context no workflow reports: such a context blocks every merge forever.
// Names that cannot be resolved statically (reusable workflows, dynamic
// matrices) are SKIPped as unverifiable rather than guessed.
func reportableChecksCheck(plan github.RulesetPlan, workflows map[string]string, selector steps.Selector) check {
	const name = "required checks reportable"
	if c, ok := stepSkipped(steps.ProtectMain, selector); ok {
		c.Name = name
		return c
	}
	required := github.RequiredContexts(plan.Live)
	if !plan.Exists || len(required) == 0 {
		return check{Name: name, Status: statusSkip, Detail: "no required checks to verify"}
	}
	emitted := github.WorkflowChecks(workflows)
	missing := emitted.Missing(required)
	switch {
	case len(missing) == 0:
		return check{Name: name, Status: statusPass}
	case !emitted.Exact:
		return check{Name: name, Status: statusSkip, Detail: "could not verify " + strings.Join(missing, ", ") + " (reusable workflows or dynamic matrices)"}
	default:
		return check{Name: name, Status: statusWarn, Detail: "required but no workflow reports " + strings.Join(missing, ", ") + " — every merge blocks until a job emits it or the ruleset drops it"}
	}
}

// mergeGroupCheck WARNs when protect-main has a merge queue but a required
// check comes only from a workflow with no merge_group trigger: that context
// never reports for a queued merge, so the queue stalls until it times out.
// It reports nothing (ok=false) for rulesets without a merge queue, keeping
// the default audit output unchanged.
func mergeGroupCheck(plan github.RulesetPlan, workflows map[string]string, selector steps.Selector) (check, bool) {
	const name = "merge queue triggers"
	if !plan.Exists || !github.HasMergeQueue(plan.Live) {
		return check{}, false
	}
	if c, ok := stepSkipped(steps.ProtectMain, selector); ok {
		c.Name = name
		return c, true
	}
	gaps := github.MergeGroupGaps(workflows, github.RequiredContexts(plan.Live))
	if len(gaps) == 0 {
		return check{Name: name, Status: statusPass}, true
	}
	return check{Name: name, Status: statusWarn, Detail: "merge queue is on but no merge_group trigger runs " + strings.Join(gaps, ", ") + " — queued merges would wait on checks that never report; add `merge_group:` to those workflows (re-apply with --merge-queue)"}, true
}

// jobTimeoutsCheck WARNs on workflow jobs without timeout-minutes: a runner
// that never picks the job up (or hangs) otherwise holds a required check, and
// with it the merge, for GitHub's 6-hour default.
func jobTimeoutsCheck(workflows map[string]string, selector steps.Selector) check {
	const name = "job timeouts"
	if c, ok := stepSkipped(steps.Files, selector); ok {
		c.Name = name
		return c
	}
	untimed := github.UntimedJobs(workflows)
	if len(untimed) == 0 {
		return check{Name: name, Status: statusPass}
	}
	return check{Name: name, Status: statusWarn, Detail: "no timeout-minutes on " + strings.Join(untimed, ", ") + " — a stalled runner would hold the merge for up to 6 hours"}
}

// tagCheck judges protect-version-tags as a WARN-level optional check.
func tagCheck(plan github.RulesetPlan, protectionUnavailable bool, selector steps.Selector) check {
	name := "protect-version-tags"
	if c, ok := stepSkipped(steps.ProtectVersionTags, selector); ok {
		c.Name = name
		return c
	}
	if protectionUnavailable && !plan.Exists {
		return check{Name: name, Status: statusSkip, Detail: "unavailable on this plan"}
	}
	switch {
	case plan.Exists && len(plan.Drift) == 0:
		return check{Name: name, Status: statusPass}
	case plan.Exists:
		return check{Name: name, Status: statusWarn, Detail: "drift: " + strings.Join(plan.Drift, ", ")}
	default:
		return check{Name: name, Status: statusWarn, Detail: "missing"}
	}
}

// squashOnlyCheck compares the repo-level merge toggles with a squash-only
// ruleset. Bot-managed drift FAILs (the profile promises squash-only); a
// public repo's drift WARNs — the ruleset still rejects the other methods,
// but the UI and `gh pr merge` keep offering them.
func squashOnlyCheck(drift []string, botManaged bool, selector steps.Selector) check {
	const name = "squash-only merges"
	if botManaged {
		return boolCheck(name, len(drift) == 0, strings.Join(drift, ", "), steps.Settings, selector)
	}
	if c, ok := stepSkipped(steps.Settings, selector); ok {
		c.Name = name
		return c
	}
	if len(drift) == 0 {
		return check{Name: name, Status: statusPass}
	}
	return check{Name: name, Status: statusWarn, Detail: strings.Join(drift, ", ") + " — the ruleset allows squash only; re-apply to align the repo toggles"}
}

func boolCheck(name string, pass bool, failDetail, step string, selector steps.Selector) check {
	if c, ok := stepSkipped(step, selector); ok {
		c.Name = name
		return c
	}
	if pass {
		return check{Name: name, Status: statusPass}
	}
	return check{Name: name, Status: statusFail, Detail: failDetail}
}

// securityCheck judges the full security posture apply would enforce:
// Dependabot alerts + security updates (FAIL — always-on core), and secret
// scanning / push protection / CodeQL where the visibility or GHAS opt-in
// offers them (WARN — optional drift). Private repos without GHAS SKIP the
// paid rows via the same rule apply plans with. Features unavailable on this
// plan (plan-gated 403) are recorded in skipped and never fail.
func securityCheck(missing []string, skipped []string, selector steps.Selector) check {
	name := "security"
	if c, ok := stepSkipped(steps.Security, selector); ok {
		c.Name = name
		return c
	}
	if len(missing) == 0 {
		if len(skipped) > 0 {
			return check{Name: name, Status: statusSkip, Detail: "skipped (unavailable on this plan): " + strings.Join(skipped, ", ")}
		}
		return check{Name: name, Status: statusPass}
	}
	core := false
	for _, m := range missing {
		if m == "dependabot alerts" || m == "automated security fixes" {
			core = true
			break
		}
	}
	if core {
		return check{Name: name, Status: statusFail, Detail: "off: " + strings.Join(missing, ", ")}
	}
	return check{Name: name, Status: statusWarn, Detail: "off: " + strings.Join(missing, ", ")}
}

// fileCheck compares a shipped file: missing = FAIL, alias present = PASS
// (legacy path), content drift = WARN with a diffstat. Content drift is
// surfaced (not ignored) but does not hard-fail — intentional local tweaks
// (action version bumps, custom exclude paths) escalate only with --strict.
// Probe errors FAIL, matching the fail-closed planning in apply: an audit
// that could not verify a file must not pass silently.
func fileCheck(client *github.Client, owner, repo, path string, want []byte) check {
	action, detail, err := client.FileStatusDetail(owner, repo, path, want)
	if err != nil {
		return check{Name: path, Status: statusFail, Detail: "status check failed: " + err.Error()}
	}
	switch action {
	case "skip":
		return check{Name: path, Status: statusPass}
	case "update":
		return driftCheck(client, owner, repo, path, "content differs from template ("+detail+")")
	default:
		// Missing at the canonical path — a legacy alias still counts.
		exists, err := client.AnyFileExists(owner, repo, otherAuditAliases(path))
		if err != nil {
			return check{Name: path, Status: statusFail, Detail: "alias check failed: " + err.Error()}
		}
		if exists {
			return check{Name: path, Status: statusPass, Detail: "alias path in use"}
		}
		return check{Name: path, Status: statusFail, Detail: "missing"}
	}
}

// driftCheck judges a shipped file whose content differs from the template
// against the repo's reviewed overrides: an override pinned to exactly this
// content is PASS, an override for older content or no override is a WARN —
// the latter naming the line that would record the difference as reviewed.
// An unreadable overrides file or live file degrades to the plain WARN.
func driftCheck(client *github.Client, owner, repo, path, drift string) check {
	warn := check{Name: path, Status: statusWarn, Detail: drift}
	set, err := client.Overrides(owner, repo)
	if err != nil {
		warn.Detail += "; " + err.Error()
		return warn
	}
	live, ok, err := client.ReadFileContents(owner, repo, path)
	if err != nil || !ok {
		return warn
	}
	switch verdict, entry := set.Decide(path, live); verdict {
	case overrides.Accepted:
		return check{Name: path, Status: statusPass, Detail: "intentional override" + entry.Note()}
	case overrides.Stale:
		warn.Detail += "; changed since its override was reviewed — re-review, then update " + overrides.Path + " to: " + overrides.Line(path, live)
	default:
		warn.Detail += "; if intentional, record it in " + overrides.Path + ": " + overrides.Line(path, live)
	}
	return warn
}

// otherAuditAliases returns the alias variants for a path (the canonical
// path itself excluded — it was already checked).
func otherAuditAliases(path string) []string {
	variants := templates.FileCheckPaths(path)
	var out []string
	for _, v := range variants {
		if v != path {
			out = append(out, v)
		}
	}
	return out
}

// failedRequired reports whether the run must exit non-zero: any FAIL, plus
// any WARN when --strict escalates optional drift.
func failedRequired(results []check) bool {
	for _, c := range results {
		switch c.Status {
		case statusFail:
			return true
		case statusWarn:
			if globals.Strict {
				return true
			}
		}
	}
	return false
}

func formatReport(owner, repo string, results []check) string {
	var b strings.Builder
	fmt.Fprintf(&b, "fundamentum audit %s/%s\n\n", owner, repo)
	fmt.Fprintf(&b, "%-45s  %s\n", "Check", "Result")
	fmt.Fprintf(&b, "%-45s  %s\n", strings.Repeat("-", 45), strings.Repeat("-", 20))
	var failed, warns, skipped int
	for _, c := range results {
		switch c.Status {
		case statusFail:
			failed++
		case statusWarn:
			warns++
		case statusSkip:
			skipped++
		}
		line := c.Status.String()
		if c.Detail != "" {
			line += " — " + c.Detail
		}
		fmt.Fprintf(&b, "%-45s  %s\n", c.Name, line)
	}
	fmt.Fprintf(&b, "\n  %d failed", failed)
	if warns > 0 {
		fmt.Fprintf(&b, ", %d warn", warns)
	}
	if skipped > 0 {
		fmt.Fprintf(&b, ", %d skipped", skipped)
	}
	fmt.Fprint(&b, ".\n")
	return b.String()
}

// botManagedChecks are the bot-managed profile's report-only posture probes.
// They never delete anything and never FAIL the run: a posture gap is a WARN
// (fails only with --strict), a compliant setting is a PASS, and pure
// information (the secret count) is a PASS with the value as detail.
func botManagedChecks(client *github.Client, owner, repo, defaultBranch string) []check {
	var out []check
	out = append(out, actionsTokenCheck(client, owner, repo))
	out = append(out, secretCountCheck(client, owner, repo))
	envChecks, defaultBranchOnly := environmentChecks(client, owner, repo, defaultBranch)
	out = append(out, envChecks...)
	out = append(out, workflowScanCheck(client, owner, repo, defaultBranchOnly)...)
	return out
}

// actionsTokenCheck reports the default GITHUB_TOKEN posture.
func actionsTokenCheck(client *github.Client, owner, repo string) check {
	name := "actions default token"
	perms, err := client.GetActionsWorkflowPermissions(owner, repo)
	if err != nil {
		return check{Name: name, Status: statusWarn, Detail: "could not read: " + err.Error()}
	}
	if perms.DefaultWorkflowPermissions == "read" && !perms.CanApprovePullRequestReviews {
		return check{Name: name, Status: statusPass}
	}
	return check{
		Name:   name,
		Status: statusWarn,
		Detail: fmt.Sprintf("default_workflow_permissions=%s can_approve_pull_request_reviews=%t (want read/false)", perms.DefaultWorkflowPermissions, perms.CanApprovePullRequestReviews),
	}
}

// secretCountCheck reports how many Actions secrets exist (count only).
func secretCountCheck(client *github.Client, owner, repo string) check {
	name := "repo secrets"
	count, err := client.RepoSecretCount(owner, repo)
	if err != nil {
		return check{Name: name, Status: statusWarn, Detail: "could not read: " + err.Error()}
	}
	if count == 0 {
		return check{Name: name, Status: statusPass, Detail: "none"}
	}
	return check{Name: name, Status: statusWarn, Detail: fmt.Sprintf("%d secret(s) present — prefer default-branch-only environment secrets", count)}
}

// environmentChecks reports each environment's deployment-branch posture and
// returns the set of environments restricted to the default branch (used by
// the workflow scan to judge write scopes).
func environmentChecks(client *github.Client, owner, repo, defaultBranch string) ([]check, map[string]bool) {
	defaultBranchOnly := map[string]bool{}
	pols, err := client.EnvironmentBranchPolicies(owner, repo, defaultBranch)
	if err != nil {
		return []check{{Name: "environments", Status: statusWarn, Detail: "could not read: " + err.Error()}}, defaultBranchOnly
	}
	if len(pols) == 0 {
		return []check{{Name: "environments", Status: statusSkip, Detail: "none configured"}}, defaultBranchOnly
	}
	var out []check
	for _, pol := range pols {
		if pol.DefaultBranchOnly {
			defaultBranchOnly[pol.Name] = true
			out = append(out, check{Name: "environment " + pol.Name, Status: statusPass, Detail: "default-branch-only"})
			continue
		}
		detail := "unrestricted — any branch (incl. a PR branch) can reach its secrets"
		if pol.Restricted {
			detail = fmt.Sprintf("deployment restrictions: branches=%v, tags=%v, protected-branches=%t (not default-branch-only)", pol.Patterns, pol.TagPatterns, pol.ProtectedBranches)
		}
		out = append(out, check{Name: "environment " + pol.Name, Status: statusWarn, Detail: detail})
	}
	return out, defaultBranchOnly
}

// pullRequestTargetChecks reports risky pull_request_target workflows on the
// default audit path. A checkout of the PR head FAILs; other concerns WARN.
// An unreadable listing WARNs rather than failing the whole audit.
func pullRequestTargetChecks(client *github.Client, owner, repo string) []check {
	const name = "pull_request_target workflows"
	findings, err := client.ScanPullRequestTargetWorkflows(owner, repo)
	if err != nil {
		return []check{{Name: name, Status: statusWarn, Detail: "could not scan: " + err.Error()}}
	}
	if len(findings) == 0 {
		return []check{{Name: name, Status: statusPass, Detail: "no risky pull_request_target workflows"}}
	}
	out := make([]check, 0, len(findings))
	for _, f := range findings {
		st := statusWarn
		if f.Fail {
			st = statusFail
		}
		out = append(out, check{Name: "pull_request_target " + f.Path, Status: st, Detail: f.Detail})
	}
	return out
}

// workflowScanCheck reports bot-managed concerns in each workflow, including
// leftover workflows the profile would not ship (workflow_run /
// pull_request_target).
func workflowScanCheck(client *github.Client, owner, repo string, defaultBranchOnly map[string]bool) []check {
	findings, err := client.ScanWorkflows(owner, repo, "", defaultBranchOnly)
	if err != nil {
		return []check{{Name: "workflow scan", Status: statusWarn, Detail: "could not scan: " + err.Error()}}
	}
	if len(findings) == 0 {
		return []check{{Name: "workflow scan", Status: statusPass, Detail: "no privileged triggers, local actions, or unscoped writes"}}
	}
	var out []check
	for _, f := range findings {
		if expectedWriteScope(f) {
			continue
		}
		out = append(out, check{Name: "workflow " + f.Path, Status: statusWarn, Detail: f.Detail})
	}
	if len(out) == 0 {
		return []check{{Name: "workflow scan", Status: statusPass, Detail: "no unexpected privileged triggers, local actions, or unscoped writes"}}
	}
	return out
}

// dependabotAutoMergePath is the shipped auto-merge workflow. With
// --dependabot-auto-merge on, only its exact shipped write grant is expected.
const dependabotAutoMergePath = ".github/workflows/dependabot-auto-merge.yml"

// dependabotAutoMergeGrant is the finding the shipped workflow produces: the
// auto-merge job with exactly contents and pull-requests write. A job renamed
// or granted more scopes no longer matches and is reported.
const dependabotAutoMergeGrant = `job "auto-merge": grants a write scope (contents: write, pull-requests: write) outside a default-branch-only environment`

// expectedWriteScope reports whether a finding is the opted-in auto-merge
// workflow's own shipped write grant.
func expectedWriteScope(f github.WorkflowFinding) bool {
	return globals.DependabotAutoMerge && f.Path == dependabotAutoMergePath && f.Detail == dependabotAutoMergeGrant
}
