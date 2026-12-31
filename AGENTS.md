# AGENTS.md

fundamentum is a **free, open-source CLI** (MIT License) for one-shot GitHub repo hardening. Focused feature set — no cloud, no org batching.

## Commands

```bash
# Enable repo hooks (required — hooks live in .hooks/)
git config core.hooksPath .hooks

Hooks share code in `.hooks/lib.sh`.
`.hooks/pre-commit` runs template drift → build → lint → test (fail-fast). Lint falls back to `go vet` if `golangci-lint` isn't executable (e.g., AppLocker).
`.hooks/commit-msg` enforces Conventional Commits (`feat:|fix:|refactor:|test:|docs:|chore:|perf:|ci:|build:|deps:` + optional `(scope)` + optional `!` breaking marker; merge/revert/fixup/squash allowed).
`.hooks/pre-push` fails any changed non-test `.go` file with a 0.0%-coverage function, using a full-suite `-coverpkg=./...` run (a function's coverage may come from another package's tests). Early warning only — the real gate is CI's Codecov patch >= 90%. GOOS-constrained files that can't compile here are flagged unverifiable, not silently skipped. Emergency bypass: `git push --no-verify`.

`.gitattributes` forces LF for Go sources, mod/sum, `.sh`, `.hooks/*`, all YAML (`*.yml`/`*.yaml`, including `.github/workflows/`), `.js`, and `.gitattributes` itself so Windows checkouts stay diff-clean against CI and the templatefs parity checks.

# Build
go build -o fundamentum.exe -v .   # Windows
go build -o fundamentum -v .       # Linux/macOS

# Lint
golangci-lint run ./...

# Test
go test ./...

# Test single package
go test ./internal/github/...

# Template drift gate (also runs first in pre-commit)
go test ./internal/templatefs/ -run TestCodecovTemplateDrift -count=1

# Embedded YAML validity gate (raw templates, pre-substitution)
go test ./internal/templatefs/ -run TestEmbeddedYAMLParses -count=1

# Run (GITHUB_TOKEN must be set, or pass --token)
# OWNER is the GitHub username or organization, REPO is the repository name.
go run . apply OWNER/REPO
go run . init OWNER/REPO
```

Pre-commit order: template drift → build → lint → test.

## Contributor workflow

1. Start by reading this file and checking `git status --short --branch`. Enable the
   repository hooks if they are not already configured.
2. Work from a focused feature branch (`feat/`, `fix/`, `docs/`, and so on), never
   directly on `main`. Preserve unrelated working-tree changes.
3. Keep documentation, embedded templates, and their live counterparts in sync. In
   particular, changing a shipped workflow may require updating both
   `.github/workflows/` and `internal/templatefs/templates/`.
4. For any source, template, workflow, or configuration change, run the full local
   gate in its defined order before requesting review:

   ```bash
   go test ./internal/templatefs/ -run TestCodecovTemplateDrift -count=1
   go build ./...
   golangci-lint run ./...
   go test ./...
   ```

   If `golangci-lint` is unavailable or blocked, run `go vet ./...`, matching the
   hook fallback. For a template-only change, also run:

   ```bash
   go test ./internal/templatefs/ -run TestEmbeddedYAMLParses -count=1
   ```

5. Documentation-only changes still require `git diff --check`. Do not claim a PR
   is ready until its applicable local checks and required CI checks are green.

**Codecov template drift gates:** `internal/templatefs/codecov_drift_test.go` compares live `.github/workflows/ci.yml` against the embed template `dotgithub/workflows/public_ci.yml`. Two gates:
- `TestCodecovTemplateDrift` — Codecov upload settings must match functionally (Codecov base reports use the push-only `coverage-upload` job; public-PR reports use the test job without secrets or OIDC, fabrica standard; the gate scans the whole workflow file regardless of job): `id-token: write`, `use_oidc` (literal `true` or the XOR `${{ secrets.CODECOV_TOKEN == '' }}` expression), `use_pypi`, `fail_ci_if_error`, `-covermode=atomic`, coverage `files`/`-coverprofile`, `override_commit`/`override_branch`/`override_pr`, `slug`, `report_type: test_results`, SHA-pinned `codecov/codecov-action`. Value regexes tolerate trailing YAML comments (`TestCodecovGateFieldsDetectedWithComments` asserts both files parse as actively enabled — without this the gate was vacuous: both sides carried `id-token: write  # …` and neither registered).
- `TestLintWindowsParity` — both live workflow and embed template must define the `lint-windows` job (`Lint (Windows)` on windows-latest).

Runs in pre-commit (fail-fast first step) and in CI inside the `Test` job's `go test ./...` — no standalone `Template drift` job. Action SHAs may differ intentionally.

**Embedded YAML must parse raw.** `TestEmbeddedYAMLParses` unmarshals every embedded `.yml/.yaml` template with `gopkg.in/yaml.v3` before substitution — GitHub rejects an invalid workflow file outright, silently killing CI on every hardened repo (this shipped broken once). Consequence: placeholders in YAML value position must be quoted (`branches: ["{{.DefaultBranch}}"]`, never bare `[{{.DefaultBranch}}]`) so the raw file parses.

**Codecov is NOT a required check (deliberate).** `codecov.yml` marks coverage a soft gate; the `protect-main` ruleset contains no `codecov/*` contexts because Codecov App lag/outage would deadlock merges (patch/project checks only post after base+head reports process). Do not add `codecov/patch` or `codecov/project` back unless Codecov guarantees timely posting. Coverage gates live in `codecov.yml`: project threshold 1% drift, patch target 90%.

**CI job names (fabrica standard):** `.github/workflows/ci.yml` jobs are `Lint`,
`Lint (Windows)`, `Vulnerability scan`, `Build (<os>)` and `Test (<os>)` — both 3-OS matrices
(ubuntu/windows/macos) on every run, public repo so Actions minutes are unlimited — plus `gosec`
and `Trivy`. PR-level Codacy checks come from the GitHub integration webhook — no `Codacy
Analysis` CI job needed (verified: cloud analysis updates the dashboard on push to main, and the
CLI's upload completion is rejected for cloud-analyzed repos with `Feature "Repository Analysis"
is disabled`). CodeQL runs as `Analyze (actions|go|javascript-typescript)` in `codeql.yml`. Required checks in the `protect-main` ruleset must match the reportable jobs on PRs —
currently `Lint`, `security`, `Vulnerability scan`,
`Build (ubuntu-latest|windows-latest)`, `Test (ubuntu-latest|windows-latest)`, `gosec`, `Trivy`,
`Analyze (actions)`, `Analyze (go)`, and `Lint (Windows)`. macOS legs run but are NOT required;
neither is any Codecov context. When renaming/adding jobs, update the ruleset required-status-checks list to
match, or PRs deadlock on contexts that never report.

## Release (tag `v*`)

`.github/workflows/release.yml` runs GoReleaser on version tags, then publishes the npm shim
(`fundamentum-cli`) with no install scripts: `npm/copy-binaries.js` copies GoReleaser's
`dist/artifacts.json` binaries into the per-platform packages under `npm/packages/`
(`fundamentum-cli-<os>-<arch>`), each is published first (already-published versions are
skipped so reruns work), then the launcher publishes with `version` and every
`optionalDependencies` entry pinned to the tag. All publishes use OIDC trusted publishing
(`id-token: write`); a new platform package needs a one-time manual publish plus a
trusted-publisher entry on npmjs.com first. `npm/run.js` resolves the binary only from a
declared platform package with a matching version; a `0.0.0` checkout uses a local
`go build -o npm/bin/…` build. `npm/packages.test.js` keeps the package dirs,
`optionalDependencies`, and each package's `os`/`cpu` in sync. `.goreleaser.yml` pins version ldflags to
`cmd/root.Version` (`{{.Version}}`), archives tar.gz (zip on Windows) as
`fundamentum_<version>_<os>_<arch>.{tar.gz,zip}`, ignores Windows/arm64 (juggernaut npm pattern). `npm/package.json` version stays `0.0.0` in the repo; the
workflow sets it (and the platform packages) to the tag version before publishing. Local check:
`goreleaser build --snapshot --clean`, then run `dist/.../fundamentum.exe --version`. Never
publish a release from CI without an explicit tag.

## PR Workflow (use with pr-auto / pr-doctor skills)

For PRs: use pr-auto for full lifecycle (create, fix CI/reviews, land safely).
- Do not merge if CI is red on required checks. Exception: if the check is a known flaky failure unrelated to the PR changes, document the issue and proceed.
- Address and resolve review threads with substantive replies that include code changes or clear justifications.
- For admin actions (force-push, `--admin` merge, branch protection bypass): pause and ask the human before proceeding.
- After changes to `.github/`, `.codacy.yml`, or workflows: suggest `go run . apply <owner>/<repo>` with a dry-run first.
- Load AGENTS.md at the start of a session (root CLAUDE.md is a thin pointer to it); load the global claude/CLAUDE.md separately. Follow squash-merge default, feature branches, and CI-wait rules.
- Use supporting skills as needed:
  - check-work — verify fixes before committing
  - review — surface code quality findings
  - monitor — track long-running CI jobs

## Architecture

Go CLI (Cobra). Entry point: `main.go` → `cmd/root/root.go`.

Seven subcommands:
- **apply OWNER/REPO** — harden an existing repo: upsert community health files, set branch protection, enable security features
- **PII exemptions** (`internal/pii/scanner.go`, embedded verbatim into the generated helper): the allowlist holds exact values plus `path: <glob>` entries (`ParsePolicy`/`validGlob`/`globMatch`; `**` spans segments, other segments use `path.Match`; whole-tree globs are rejected). `ScanFile` applies exact values, then path rules, then the `pii-gate:ignore` inline marker (own line or the line above); `Run` prints a `waivers` summary — path-rule file counts and inline `path:line: shape` locations, never values. `pii-bootstrap` still scans with `ScanBytes` (values only) so it lists every candidate; readiness (`piiReadiness`) uses `ScanFile` so it agrees with the CI helper.
- **pii-scan [PATH...]** (`cmd/piiscan`) — offline; runs the CI helper's scanner (`pii.ScanFiles` → the same `tally`, `ScanFile`, and summaries as `Run`) against the working-tree allowlist `.github/pii-allowlist.txt` (absent = empty policy). Named files/directories (default `.`) are walked without entering `.git` and without following symlinks; paths are slash-relative to the cwd so run from the repo root for `path:` globs to match. No `exec.Command` (repo convention): a pre-commit hook pipes `git diff --cached --name-only -z` into `xargs -0 -r`, so it scans the working tree, not the index. A finding returns `ErrFindings`; an unreadable file or malformed allowlist fails closed. Output is `file:line shape`, never the value.
- **pii-bootstrap OWNER/REPO** — native read-only default-tree scan; writes local unreviewed exact exemptions to `--output` (default `.github/pii-allowlist.txt`), refuses overwrite, and supports no-write `--dry-run`. Values appear only in the local output file.
- **init OWNER/REPO** — create a new repo then apply hardening
- **audit OWNER/REPO** — compare the repo to the intended baseline and print a compact PASS/FAIL/WARN/SKIP report: FAIL fails the run, WARN (optional drift: content drift, tag ruleset, secret scanning / push protection / CodeQL) fails only with `--strict`, SKIP never fails (opted-out steps/files and private-without-GHAS security rows); plan-gated protection is judged by the Actions guard. Stricter-than-baseline settings PASS — required checks are judged "at least the intended ones", stricter review settings are never drift. File content is compared, not just existence: missing = FAIL, content drift = WARN with a diffstat. The `security` row reuses `apply.SecurityMissing`, so audit judges the same posture apply enforces — Dependabot alerts + security updates (FAIL, core), secret scanning / push protection / CodeQL (WARN, optional) — and cannot PASS while apply would enable more.
- **export** — write a portable JSON baseline from the current flags (`--preset`, `--ci`, `--require-checks`, `--advanced-security`, `--strict`, `--skip`, `--only`, `--octopus`, `--codacy-instructions`, `--merge-queue`, `--dependabot-auto-merge`, `--bot-managed`, `--app-audit`, `--branch-up-to-date` as a tri-state; preserves `app_audit` policy loaded through `--from`; `bot_policy_checks` and `keep` are baseline-only, no flag)
- **mcp** — run a read-only stdio MCP server (hand-rolled newline-delimited JSON-RPC 2.0, no extra dependency) exposing `plan` / `audit` tools for agents. `audit` changes no repository or installation settings but a configured app-key audit mints a metadata-only inspection token. Apply changes separately using the interactive CLI. The server speaks `protocolVersion 2024-11-05`; tool failures return `isError` content, not protocol errors; failed audits retain their report, and tokens never appear in tool output.
- **revert OWNER/REPO** — undo the last apply using the snapshot written to `.github/fundamentum-baseline.json` at apply time. `--mode full` (default) restores files + repo settings + security toggles + the managed rulesets + recorded labels; `--mode files` restores files only; `--mode settings` restores files + settings + security (leaves rulesets). `--dry-run` prints the plan.

Shared flags on root: `--dry-run`, `--verbose`, `--token`, `--no-overwrite`, `--pr`, `--advanced-security`, `--strict`, `--require-checks`, `--ci`, `--preset`, `--from`, `--skip`, `--only`, `--octopus`, `--codacy-instructions`, `--merge-queue`, `--dependabot-auto-merge`, `--bot-managed`, `--app-audit`, `--app-private-key`, `--app-private-key-env`, `--app-installation-token-env`, `--branch-up-to-date`.
`init` also takes `--private` (default `true`; pass `--private=false` for public).
Shared flag `--ci auto|go|node|python|rust|generic|none` selects the starter CI pack (`auto` detects from `go.mod` / `package.json` / `pyproject.toml` / `requirements.txt` / `Cargo.toml`, otherwise generic). Shared flag `--preset oss|private|strict` skips wizard prompts (solo default); `strict` also sets `--strict` and `--advanced-security`. `oss` and `private` set no flags — they differ only in intent; the public/private file set follows repo **visibility**, not the preset name. README's flag section carries the full preset matrix (what each sets, how it composes with `--ci`/`--from`/`--strict`).
Shared flags `--skip` / `--only` select steps (`internal/steps`): `settings`, `protect-main`, `protect-version-tags`, `security`, `labels`, `files`, `actions`, `app-audit` (audit only), or an exact file path. `--skip` excludes; a non-empty `--only` restricts to the listed keys. Opted-out rows show as skipped in the plan table and SKIP in audit. Both persist in the baseline (`skip`/`only`). The `actions` step exists only under `--bot-managed`. The baseline `keep` list joins the effective skip set (`globals.SkipTokens()`): a kept exact file path is excluded from apply like a `--skip`, so a hand-tuned workflow is never reverted. Keep entries absent from the rendered set are harmless, and whole-step keys in keep are ignored (only explicit skip can disable a step); only explicit skip/only tokens undergo unknown-key validation.
`--octopus` opts in to the third-party Octopus Review workflow (public only — it uploads PR diffs plus a PR-write token to octopus-review.ai). Off by default; no preset enables it.
`protect-main-guard.yml` — the **free-tier Actions guard** ships to every private repo (private_-prefixed template). GitHub Free private repos cannot have protected branches (the ruleset and classic-protection APIs both 403 "Upgrade to GitHub Pro"), so the guard enforces PR discipline via Actions instead: a push to the default branch whose SHA is not a merged pull request's `merge_commit_sha` is force-reverted to the previous tip via the API ref update (`PATCH /git/refs/heads/{branch}` with force — a local `git init` + push can never work: the empty repo pushes a SHA it never fetched). Detection matches `merge_commit_sha`, NOT `.state == "merged"` — REST list payloads only carry `open|closed`, so a state filter is vacuous and every push (merges included) looks like a direct push. The commit→PR association is eventually consistent, so detection polls through a ~90s grace window before concluding "direct push"; the whole revert lands within a couple of minutes of the push. github-actions[bot] pushes and the initial branch push are excluded; a check that never completes (persistent API errors) fails open with a red X — never revert on a failed check. The workflow grants `pull-requests: read` (the commits/{sha}/pulls call 403s without it). When the guard is shipped or already present, apply forces PR mode for file changes — including the bootstrap commit (a direct commit would be reverted shortly after landing) — and the branch-protection plan item points at the guard file. Audit judges plan-gated protection by the guard: PASS via the guard when present, FAIL with re-apply guidance when missing. Public repos never ship the guard (they get real rulesets); private Pro repos ship it too, where it sits dormant behind the ruleset.
`--codacy-instructions` opts in to `.github/instructions/codacy.instructions.md` (Codacy MCP rules for AI agents). Off by default; the shipped content is conditional — no Codacy MCP server means no Codacy analysis, never a stall — and it points to Codacy's official Agent Skills pack (github.com/codacy/codacy-skills) as optional maintainer tooling instead of bundling it.
`--branch-up-to-date` (default `true`) is the intended `strict_required_status_checks_policy`. Unset on reconcile, the live policy is kept; passed explicitly, it is enforced. Exported as a tri-state (`require_branch_up_to_date`).

`--merge-queue` (baseline `merge_queue`, default `false`) adds a default `merge_queue` rule to protect-main (`BranchProtectionOptions.MergeQueue`, `mergeQueueRule`), relaxes the strict policy unless explicitly set (`intendedStrictChecks`), reports a missing rule as drift (`merge_queue`), and never rewrites a live queue rule. It is inert while `SkipStatusChecks` is set (`queueActive`, the `--pr` deferral). `templates.addMergeGroupTriggers` post-processes `ci.yml` and `pii-gate.yml` to add `merge_group:` (templates stay plain YAML). Audit emits `merge queue triggers` (`github.MergeGroupGaps`) only when the live ruleset has a queue.

`--dependabot-auto-merge` (baseline `dependabot_auto_merge`, default `false`) opts in to `opt_dependabot-auto-merge.yml` (any visibility). `ValidateBotManagedFlags` refuses it without `--bot-managed`. The workflow is `pull_request`-only, same-repo Dependabot only, `gh pr merge --auto --squash` for patch/minor (required checks still gate), with a fail-closed guard step (any change under `.github/`, or an unreadable/mismatched file list, blocks). Audit's `workflowScanCheck` drops only the exact shipped grant finding (`dependabotAutoMergeGrant`) for `.github/workflows/dependabot-auto-merge.yml` when the flag is on (`expectedWriteScope`); drifted scopes or job names still warn.

`--bot-managed` (baseline `bot_managed`, default `false`) is the opt-in profile for repos whose PRs are opened by automation. With it off, every rendered file and API request body is byte-identical to the default baseline (golden tests pin this: `internal/templates/botmanaged_test.go`, `internal/github/botmanaged_test.go`). With it on: settings lock to squash-only merges + auto-delete branches (apply checks each setting independently; audit checks both); a new `actions` step PUTs `actions/permissions/workflow` (`default_workflow_permissions=read`, `can_approve_pull_request_reviews=false`, always printing before/after); the branch ruleset gets the solo PR shape + `allowed_merge_methods: ["squash"]`, an explicit empty `bypass_actors` list (the reconcile prints removed actors via `github.RemovedBypassActors`), shipped checks pinned to the GitHub Actions app (existing missing/wrong pins are corrected in bot-managed mode), and optional baseline `bot_policy_checks` (`[{context, integration_id}]`, integration_id REQUIRED — `github.ValidatePolicyChecks` refuses unpinned, and reconciliation corrects existing pins; ignored when the profile is off); templates drop octocov's `pull-requests: write` (private) and ship no `workflow_run`/`pull_request_target` (CodeQL's `security-events: write` is the one accepted write scope). Guardrails (`validateBotManaged`): refuses `--octopus`, refuses a bot/app token (`IsBotOrAppToken`: `ghs_` installation prefix or GET /user `type == "Bot"`). Audit adds report-only probes (`botManagedChecks`): Actions token posture, repo secret count, environment deployment settings plus paginated branch/tag policies (only an exact default-branch rule with no tag access passes), and a YAML workflow scan (parsed triggers, local `./` actions, each job's effective permissions including inherited grants and `write-all`, writes outside that job's default-branch-only environment, and parse-error warnings) — never deletes, never FAILs.

**Managed labels:** `internal/github/labels.go` owns the four canonical importance labels and metadata comparison. The default-on `labels` step applies only canonical color/description, never issue assignments or unrelated labels. Apply records only selected changes in optional V1 snapshot `labels` entries and refuses label mutation if snapshot capture or persistence fails. Full revert restores recorded metadata/presence; files/settings modes and old snapshots with no labels leave them alone. Under `--pr`, labels change live after the snapshot is saved in the PR; the undo record reaches the default branch only when that PR merges. Deleting a newly created label during revert removes assignments (assignment history is not captured). Audit: missing FAIL, metadata drift/migration WARN. Legacy effort tiers require owner impact review, never automatic relabeling.

### Packages

`--app-audit` adds an audit-only `app installations` row, defaulting on with
`--bot-managed` unless explicitly disabled. The portable `app_audit` block holds
`enabled` (optional bool) and `expected_apps` (`app_id`, permission ceilings,
allowed `repositories`; target-only by default). `cmd/audit/appaudit.go` compares
known app grants; `internal/github/appaudit.go` uses app JWT metadata plus a
metadata-only installation token without repository narrowing to enumerate full
scope. A pre-minted token is always partial evidence (WARN); it cannot establish
the full installation grants or app identity. No credentials means SKIP, confirmed
excess grants/repos or a missing expected installation FAIL, and unknown apps are
never inventoried. Credentials are runtime `APP_ID=PATH`/`APP_ID=ENV_NAME` mappings,
never baseline fields or MCP arguments. App-specific errors omit response bodies,
and token-mint POSTs never retry. Apply/init/plan never consume app credentials.
Export loads `--from` and preserves policy; explicit `--app-audit=false` survives
export and overrides both baseline and bot-managed defaults.

- `cmd/root` — root Cobra command, flags
- `cmd/apply` — apply logic: renders templates, checks existing state, builds item list, runs wizard
- `cmd/audit` — post-apply compliance check using the same ruleset compare as apply
- `cmd/exportcmd` — writes a portable JSON baseline for `--from`
- `cmd/mcp` — read-only stdio MCP server (`cmd/mcp/protocol.go` JSON-RPC dispatch, `cmd/mcp/tools.go` plan/audit tools)
- `cmd/repoinit` — creates repo via API, then delegates to apply
- `cmd/revert` — `revert` command (`cmd/revert/revert.go` modes, `cmd/revert/snapshot.go` state, `cmd/revert/capture.go` apply-time snapshot)
- `cmd/globals` — shared mutable flag state (DryRun, Token, Verbose, NoOverwrite, ViaPR, AdvancedSecurity, Strict, RequireChecks, CIPack, Preset, FromFile, SkipSteps, OnlySteps, Octopus, CodacyInstructions, BotManaged, PolicyChecks, KeepFiles, BranchUpToDate+BranchUpToDateSet)
- `cmd/util` — shared utilities (ParseOwnerRepo, RequireToken with `gh auth token` fallback)
- `internal/steps` — the `--skip`/`--only` step selector shared by apply and audit (keys include `actions` for the bot-managed Actions-token step)
- `internal/pii` — canonical stdlib scanner and Git manifest/batch parser; `source.go` embeds `scanner.go` to derive the standalone helper without maintaining a second matcher. No subprocesses in production or Go tests; `bash scripts/verify-pii-helper.sh` compiles/runs the rendered program against real Git trees after the Go suite.
- `internal/github` — thin HTTP client for GitHub API (net/http, no SDK); includes the git-data-API single-commit batch (`CommitFiles`) and per-file Contents fallback; `actions.go` (default workflow-token permissions) and `botaudit.go` (read-only bot-managed audit probes) back the profile
- `internal/wizard` — interactive summary table + Y/N apply flow
- `internal/templates` — renders embedded templates via plain string substitution (not `text/template`; see `render.go`)
- `internal/templatefs` — `//go:embed` of template files; `dotgithub/` maps to `.github/`, `codacy.yml` (any prefix combination) to `.codacy.yml`; filename prefixes gate and are stripped in any combination: `public_`/`private_` (visibility), `generic_`/`node_`/`python_`/`rust_`/`go_` (CI pack), `opt_` (flag opt-in: octopus, codacy-instructions)

### Templates

`internal/templates/render.go` substitutes `{{.Owner}}`, `{{.RepoName}}`, `{{.DefaultBranch}}`, `{{.Visibility}}`, `{{.CodeOwnerLine}}`, `{{.ReadmePath}}`, `{{.AgentGuideLine}}`, `{{.NodeLintCommand}}`, `{{.NodeTestCommand}}` with plain `strings.ReplaceAll` — no template engine; unknown placeholders are left as-is so broken templates surface in review. Owner, repo, and branch must already be valid GitHub/git names (including `.github` and dotted/plus-sign branches); invalid values return an error instead of being silently rewritten. Visibility is whitelist-checked, and rendered output passes through `sanitizeOutput` (strips dangerous HTML tags) as defense-in-depth. This also avoids false-positive XSS flags from static analyzers on YAML/Markdown output. The node command fields default to FAILING configure-me commands (`internal/templates/nodecommands.go`) so a bare Render cannot produce a vacuously-green required check; `NodeCommands(package.json)` generates `npm run lint` / `npm test` when the scripts exist.

`resolveTarget` path mapping: `dotgithub/` → `.github/`, any `*codacy.yml` → `.codacy.yml`; other top-level template files map to repo root (`public_codecov.yml` → `codecov.yml`, `socket.yml` → `socket.yml`).

Shipped CI follows the **fabrica standard** when the resolved pack is `go` (`--ci go`, or `--ci auto` when the target has `go.mod`): `public_ci.yml` (full Go CI — Lint, Lint (Windows), Vulnerability scan, 3-OS Build/Test matrices, gosec, Trivy — plus two push-only upload jobs that consume the test job's coverage artifacts: `coverage-upload` (Codecov OIDC + Test Analytics; holds the workflow's only `id-token: write`) and `codacy-upload` (Codacy; reads `CODACY_REPOSITORY_API_TOKEN` from a `codacy` environment restricted to the default branch). The test job runs untrusted PR code, so it holds neither token; public PR coverage uploads tokenlessly from each test leg using the `pr<number>:<branch>` Codecov namespace), `private_ci.yml` (same minus Codecov — private repos keep `private_octocov.yml`), `dotgithub/workflows/public_codeql.yml` (→ `.github/workflows/codeql.yml`) plus `dotgithub/codeql/public_codeql-config.yml` (→ `.github/codeql/codeql-config.yml`, `security-extended` queries; add a commented-out `javascript-typescript` leg if the target repo ships JS/TS). `--ci node|python|rust` (and `auto` when those manifests exist) ship `node_ci.yml` / `python_ci.yml` / `rust_ci.yml` (Lint + Test + Trivy). Non-language targets (`--ci auto` with no known manifest, or `--ci generic`) ship `generic_ci.yml` whose `CI` job DELIBERATELY FAILS with a configure-me annotation until real commands replace it — a required check that passes vacuously is false confidence. `--ci none` ships no starter CI. `socket.yml` (Socket Security supply-chain scan via GitHub App — no visibility prefix, ships for every repo; the free plan includes the first private repo; requires the app installed) ships regardless of pack. `dotgithub/workflows/public_opt_octopus.yml` (Octopus Review via `pull_request` — NOT the privileged `pull_request_target` — public only, **`--octopus` opt-in**, `pull-requests: write` scoped to the review job) and `dotgithub/instructions/public_opt_codacy.instructions.md` (Codacy MCP agent rules, public only, **`--codacy-instructions` opt-in**, content conditional on the MCP server being available) ship only with their flags. Dependabot is per-pack: `go_dependabot.yml` (github-actions + gomod), `node_` (npm), `python_` (pip), `rust_` (cargo), `generic_` (github-actions only; also ships for `--ci none`) — all resolve to `.github/dependabot.yml`; root manifests only, monorepos add directory entries by hand. `.codacy.yml` is per-pack too: the go variant is minimal, node/python/rust disable `languages.go` (the pack implies no go.mod), generic ships the pack-neutral config (also for `--ci none`). **Codacy is public-only** — its free Open Source plan covers public repos only, so the Codacy files do not ship to private repos; a repo converted to public later just re-runs `apply` to add them. Required status-check defaults follow the resolved pack (`CI`+`Trivy` for generic; no starter jobs for `--ci none`; eligible `pii-gate` joins every pack). The PR template detects the repo's README filename and agent guide: AGENTS.md is the standard, CLAUDE.md is legacy-supported, and the default when neither exists is AGENTS.md.

### Key behavior

- **Existing `ci.yml` is repo-owned** (`CIWorkflowPath`, `repoOwnedCIDetail` in `cmd/apply/reportable.go`, #348/#357): once `.github/workflows/ci.yml` exists, apply never rewrites it (a rewrite dropped `npm-test`/`shellcheck` jobs and narrowed gosec's `-exclude` list, turning main red). The plan row is SKIP and names the checks a replacement would remove; `--only .github/workflows/ci.yml` is the explicit opt-in. Missing files are still created; audit keeps WARNing on drift. Other shipped workflows (codeql, pii-gate, guard) still update.
- **Required checks must be reportable** (`cmd/apply/reportable.go`, `internal/github/checknames.go`, #349): apply and audit compute the check names the repo's effective workflows emit (live files overlaid with the rendered files apply will write; job `name:`/id, plain list matrices expanded) and drop DEFAULT required contexts nothing reports, printing a notice — a never-reporting required context blocks every merge forever (it deadlocked redstone-rigger and cosmic-assault). `--require-checks` contexts are kept with a warning (a third-party app may post them). Reusable workflows, `include`/`exclude`/expression matrices, or unparsable YAML make the set inexact, and nothing is dropped. Audit adds a `required checks reportable` row (WARN for live-ruleset contexts no workflow reports; SKIP when unverifiable). Workflow bodies come from `Client.WorkflowFiles`, cached per client — read-side only, never refreshed after a write.
- **PII gate rollout:** `.github/workflows/pii-gate.yml` and derived `.github/scripts/pii-gate.go` are generated for every visibility and pack, including `none`, but `apply` HOLDS THEM BACK (`HoldBackPIIGate`, #359) until `PIIRollout.Shippable` — a reviewed valid policy is committed AND the pinned default tree scans clean under it — so a hardening PR can never merge green and leave main red; the plan prints why. Gate files already live keep updating (audit does not FAIL files apply holds back). The allowlist is operator-owned. `apply.ResolvePIIChecks` is shared with audit: only a committed valid policy, exact live assets, and clean pinned default tree enable the default Actions-pinned `pii-gate` requirement. Explicit `--require-checks` overrides completely, but premature explicit gate requests fail. Exact file skips/keep or excluded protection prevent new enrollment; `--only protect-main` can use already-live assets. Never rewrite incompatible live gate pins. API reads fail closed and omit response/decode bodies; CI scans NUL-delimited `ls-tree` plus paired `cat-file --batch` blobs, not archives or checkout filesystem contents. Exemptions are limited to obviously synthetic/public values (`exempt` in `internal/pii/scanner.go`: docs placeholders, repeated-digit account IDs, documentation-body resource IDs, Canonical/Amazon publisher IDs); diagnostics redact ID-shaped filenames and never values. Run `bash scripts/verify-pii-helper.sh` after the template YAML gate.
- **Branch protection**: tries modern ruleset first (names `protect-main`, `protect-version-tags`), falls back to classic protection only when the 403 says branch protection is unavailable on this plan (`IsBranchProtectionUnavailable`). `protect-version-tags` carries a `creation` rule so only bypass actors (the repo admin role, `RepositoryRole` id `RepositoryRoleAdminID` = 5) can cut `v*` tags. When adding the selected CI pack's default checks to `protect-main`, fundamentum pins each check to the GitHub Actions app (`integration_id` = `GitHubActionsAppID` = 15368) so only a real Actions check run satisfies it; checks it did not ship are unpinned unless explicitly configured in `bot_policy_checks`. Ordinary reconciliation preserves existing pins; bot-managed reconciliation corrects intended shipped and policy pins (`newStatusCheck`, `requiredCheckEntries`). Token-scope / SSO / IP-allow-list 403s surface as errors. Existing managed rulesets are fetched and compared, not trusted by name — a disabled or emptied `protect-main` is reconciled in place. **Reconcile MERGES, never replaces** (`internal/github/rulesets.go`): required checks already present keep their `integration_id` except for explicitly intended bot-managed pins, extra checks and unowned rules survive, conditions keep extra entries, and stricter live review settings (higher approval count, last-push approval, stale-review dismissal, code-owner review) are preserved — and pull_request parameters the merge does not own (`allowed_merge_methods`, `require_extra_approval_for_unattributed_changes`, `required_reviewers`, …) pass through untouched, the same fidelity rule as `integration_id` (found on fabrica: a reconcile rebuilt the params map from the baseline five and silently dropped squash-only merges). Drift is judged weaker-only: a ruleset at-or-stricter than the baseline never drifts, so reconcile cannot weaken a hand-tuned repo. **One deliberate exception — solo lockout:** when the repo is solo (explicit, or inferred from CODEOWNERS review being off), a live `required_approving_review_count` > 0 or `require_last_push_approval` is drift and reconcile resets them to 0/false, because GitHub never lets an author approve their own PR and the only maintainer would be locked out (`soloLockedOut`/`clearSoloLockouts`). Team mode still preserves stricter values. The up-to-date policy is `--branch-up-to-date` (default true; unset keeps the live value on reconcile). **Free-tier private limitation:** GitHub 403s *both* the rulesets and classic branch-protection APIs with the same "Upgrade to GitHub Pro" body, so on a free-tier private repo both pre-flight probes are treated as absent and the live apply's classic fallback also 403s — when no guard is shipped or present, fundamentum fails the branch-protection item (all other items still apply). A shipped or existing guard satisfies the plan-gated protection item; upgrade the plan for native rulesets. Use the `--no-overwrite` flag if you only want to add missing files. **Repo merge toggles follow the ruleset** (`BranchProtectionOptions.SquashOnly` = bot-managed or public): when the ruleset allows squash only, the general-settings step also sets `allow_merge_commit`/`allow_rebase_merge` false so the UI and `gh pr merge` offer only permitted methods; audit's `squash-only merges` row WARNs on drift (FAILs for bot-managed). `--skip settings` opts out.
- **File aliasing** (`cmd/apply/apply.go` `aliases` map in `buildItems`): checks path variants before deciding create/skip/update — e.g., `CODEOWNERS` at root counts as existing even though target is `.github/CODEOWNERS`
- **Workflow-file writes need the `workflow` token scope** (`internal/github` `IsWorkflowPath` + `ErrWorkflowLocked`): GitHub gates every write to `.github/workflows/` behind the `workflow` scope (classic PAT) / Workflows permission (fine-grained). Without it the Contents API PUT returns 404 — on **creates as well as updates** (the guard bootstrap on a free-tier private repo shipped a hard failure until this was fixed) — and the git data API refuses to create a tree containing a workflow path with the same 404 (verified live: a workflow-path tree 404s while the same blob under a non-workflow path 201s; the earlier belief that the git data API bypasses the gate is FALSE). `putFileContents` classifies a 404 on a workflow path as `ErrWorkflowLocked` for both creates and updates (`IsWorkflowPath`), so callers skip with a visible "add the workflow scope and re-run" warning instead of failing; `audit` flags the missing file (FAIL) as the honest follow-up.
- **Bounded CI templates** (`internal/templatefs/templates/dotgithub/workflows`): every shipped job sets `timeout-minutes` (15 default, 30 for build/test/ci/analyze, 10 for the review bot) and every PR-triggered workflow carries `concurrency: {group: workflow + (PR ref | sha), cancel-in-progress: event == pull_request}` so superseded PR runs cancel while default-branch pushes get their own group and never cancel (the free-tier guard keeps its own concurrency block). `Codacy upload` is an optional integration: job-level token env, a notice step when absent, `continue-on-error` on the upload. Audit's `job timeouts` row (`github.UntimedJobs`, WARN, skipped with `--skip files`) flags live jobs without `timeout-minutes`; reusable-workflow calls are exempt.
- **Reviewed overrides** (`internal/overrides`, `Client.Overrides`, `cmd/audit` `driftCheck`, `cmd/apply` `acceptedOverride`): `.github/fundamentum-overrides.txt` lines are `<path> sha256:<64 hex> # reason` (pins the exact accepted content) or `<key> ignore # reason` (only `legacy-priority-labels` is defined). Audit turns a template-drift WARN into `PASS — intentional override` only when the live file's hash equals the pin; an edited file stays WARN (with the line to re-record), so only reviewed differences go quiet. Apply skips a pinned file whose hash matches rather than overwriting it. The file is read once per repo per run (cached); a malformed line is an error naming its line number, surfaced as an `overrides` WARN in audit and ignored (no opt-out) in apply — it never aborts a run.
- **Dependabot groups:** Each pack groups CodeQL and artifact action families across major, minor, and patch updates. Other catch-all groups take minor and patch updates. Apply keeps an existing root configuration that includes the shipped groups, including extra groups, exclusions, or tighter update-type limits. It upgrades the previous flat defaults. To keep any reviewed custom policy and have audit recognize it, record `.github/dependabot.yml sha256:<64 hex> # custom update groups` in `.github/fundamentum-overrides.txt`. Use the digest of the committed file, or copy the override line from audit. Refresh the pin after reviewing later edits.
- **API frugality and rate limits** (`internal/github/tarball.go`, `ratelimit.go`): `TrackedTree` reads blob contents from ONE tarball of the pinned commit (`readTarballBlobs`; codeload-served, not core quota) and keeps an entry only when its recomputed git blob id equals the id in the pinned tree — missing/mismatched/export-ignored files fall back to per-blob Blobs reads, never to the moving Contents API. `expectStatus`/`safeTreeGet` turn a quota 403/429 into an `HTTPError{RateLimited}` naming the reset time (`IsRateLimited`); `do` does not retry a refusal whose reset is >1m away. `Client.Usage`/`PrintUsage` (shared `callStats` tally) back the `--verbose` end-of-run line.
- **Single-commit file apply** (`cmd/apply/apply.go` `applyItems` + `internal/github/commits.go` `CommitFiles`): direct-mode file changes land as ONE commit via the git data API (blobs → tree → commit → ref update) — no more N "add X via fundamentum" commits. A 409 ref update (protection requires PR) switches the whole batch to PR mode; any other batch failure (e.g. the batch contains a workflow path the git data API refuses without workflow scope) falls back to the per-file Contents API, which skips scope-refused workflow files with a warning. `--pr` batches into one PR: `ApplyViaPR` (`internal/github/pr.go`) commits the **non-workflow** files as ONE git-data commit on the harden branch and writes **workflow files per-file via the Contents API** (they cannot ride the batch — the tree gate above), skipping them with the same warning when the scope gate refuses; if nothing lands at all, the harden branch is deleted and no PR opens. The branch name is stable (`harden-<default>`): when an open PR already has that head, a re-run commits on top of it and PATCHes its title/body instead of opening another PR (a leftover branch with no open PR is deleted and recreated). The PR is titled for what it holds — a baseline-snapshot-only PR is `chore: record fundamentum baseline snapshot`.
- **Fail-closed security planning** (`cmd/apply/apply.go` `securityMissing`): every security status check error aborts the plan instead of silently planning "would update". CodeQL counts as on via EITHER default setup OR a `codeql*.yml` workflow in `.github/workflows` (`github.CodeQLWorkflowVariants`) — an advanced-workflow repo is not a false positive. Update rows carry the drift fields (`off: dependabot alerts, secret scanning, …`); file update rows carry a diffstat (`content differs (+3/-5)`), and ruleset rows carry `drift: …` — dry-run never says "would update" without saying what.
- **409 auto-fallback to PR mode** (`cmd/apply/apply.go` `applyItems`): a direct commit rejected with 409 (branch protection requires PR) switches the remaining file changes into a single batch PR — no re-run needed.
- **Retry/backoff** (`internal/github/client.go`): transient failures (429, 5xx, 403 rate-limit exhaustion) retry up to `maxAttempts` (3) with exponential backoff + full jitter (capped 30s), honoring `Retry-After`. POST is never retried — a lost 5xx after the write landed can duplicate a repo, ruleset, branch, or PR. Jitter uses `crypto/rand` (gosec), not `math/rand`.
- **Solo/team prompt**: `apply` asks solo/team only when the `protect-main` ruleset doesn't already exist. Only exact `team`/`t` selects team — anything else (typos included) takes the advertised solo default, because team mode enables CODEOWNERS review a solo maintainer can't satisfy. Solo disables the CODEOWNERS-review and stale-review-dismissal requirements (`github.BranchProtectionOptions.Solo`). `ConfirmDefaults` accepts `y` **and** `yes`.
- **Core branch protection is required**: `protect-main` create/upgrade is not `Optional`. A failed ruleset (or classic fallback) fails the run and suppresses the Done banner. Tag ruleset and security remain optional (plan-limit / GHAS).
- **Wizard prompts consume exactly one line each** (`readLine` in `internal/wizard/wizard.go`): never swap them back to per-prompt `bufio.Scanner` — Scanner buffers ahead, so piped/scripted stdin loses answers after the first prompt and later prompts silently take defaults (declined items got applied once). Regression tests live in `wizard/piped_input_test.go`. Progress and skip lines take the injected `io.Writer` (`applyItems`, `ApplyViaPR`, `ShouldSkip`, `SelectInteractive`) — never `fmt.Printf` to process stdout.

- **Existence helpers fail closed** (`RulesetExists`, `ClassicProtectionExists`, `AnyFileExists`): only HTTP 404 means missing. Auth, rate-limit, and 5xx responses are errors, not "does not exist" — a 403 must not skip creating `protect-main`. Ruleset listing follows `Link: rel="next"` so a later-page `protect-main` is not treated as missing.

- **Pre-flight status errors abort the plan** (`buildItems` returns error): a failed `FileStatus`/alias check fails fast with path context — it must not default to "create", which misreports dry-runs and fails later with confusing PUTs.
- **`init --dry-run`**: plans create+harden without calling `GetRepo`. Files, settings, and rulesets are modeled as absent; visibility comes from `--private`.
- **`--no-overwrite`**: skips any file that already exists, even if content differs — including fundamentum's own shipped guard, so a release that changes the guard template leaves guarded repos stale (audit reports the drift as a WARN); refresh with `--only .github/workflows/protect-main-guard.yml` (guard present → PR mode, so the refresh lands as a PR)
- **`--pr`**: batches file changes into a single PR; non-file items (settings, security, labels, protection, and bot-managed Actions permissions) still apply directly. A runtime banner plus `--help` / README spell that split out so operators do not treat `--pr` as files-only. Required status checks (selected contexts and eligible shipped checks) are deferred so the open harden PR cannot be deadlocked by contexts that only exist after merge. The same defer happens on 409 auto-fallback to PR mode. Re-apply after the harden PR lands to require those checks; apply prints a `note:` naming that follow-up. A PR carrying only the baseline snapshot (a ruleset/settings reconcile) does not defer — it ships no workflow, so it cannot deadlock on the checks. Contents `?ref=` uses `url.Values` so branch names with `+`/`&` round-trip.
- **`--strict`**: optional core steps (tag ruleset, security) fail the run the same way required items do, and suppress the Done banner. Default remains warn-and-continue for those steps.
- **`--require-checks`**: comma-separated required status-check contexts for `protect-main`. Default is the shipped CI jobs that report on PRs plus eligible `pii-gate`, not Codacy (a missing Codacy App deadlocks merges). Empty list (`--require-checks=""`) requires none.
- **Paid GHAS gating** (`cmd/apply/apply.go` `buildItems`): private/internal repos get Dependabot only unless `--advanced-security` is passed or the wizard prompt is answered yes (prompt only when not dry-run). Dry-run still *shows* the offered secret-scanning plan line for that visibility. Public repos always get secret scanning + push protection. Internal visibility uses private templates.
- **Dry-run rows are honest (after #216)**: `General settings (…)` and `Security (…)` in `cmd/apply/apply.go` `buildItems` start as `ActionCreate` for a nil `info` (e.g. `init --dry-run`), but a live run resolves them — `generalSettingsItem`/`securityItem` show **skip** when there is no drift and **update** with the drift fields (`off: …`, `delete_branch_on_merge=false`) when there is. The applies remain idempotent PUTs.
- **Windows CRLF embed trap**: template files under `internal/templatefs/templates/` that get rewritten externally with CRLF (editor, scripting) become invisible to git — the clean filter normalizes CRLF→LF, matching the LF blob, so `git status` stays clean and checkout/restore never rewrite the bytes. `//go:embed` then embeds the CRLF bytes and dry-run falsely reports `would update` for content-identical files (live blobs are LF). Fix: delete the file and `git checkout HEAD -- <file>` (or clone fresh). Verify with `git hash-object --no-filters <file>` — it must equal `git rev-parse HEAD:<file>`.
- Auth: `--token`, then `GITHUB_TOKEN`, then `gh auth token`, used as Bearer token. `apply`, `audit`, `pii-bootstrap`, `revert`, and live `init` fail locally when none supplies a token. `init --dry-run` does not require a token. `WithBaseURL` allows non-HTTPS only for true loopback (`localhost`, `127.0.0.1`, `::1`), not prefix matches.

### Testing

- Always use `github.NewClient(token, verbose).WithBaseURL(srv.URL)` to create test clients — never construct `Client` directly (the `client *http.Client` field must be initialized)
- All wizard prompt functions accept `io.Reader`/`io.Writer` for testability; multi-prompt sequences must feed one reader through all prompts so per-line consumption stays honest
- `cmd/globals` is mutable package-level state — use `t.Cleanup` to reset after tests
- Known local flake on Windows: `dial tcp 127.0.0.1:… connectex` timeouts against httptest servers under parallel load — rerun before diagnosing; CI legs are unaffected

### Conventions

- Two import groups: stdlib first, then third-party + internal (mirrors ludus)
- Error wrapping: `fmt.Errorf("ctx: %w", err)`
- No `exec.Command` anywhere, with one sanctioned exception: `cmd/util.GhAuthToken` runs fixed-argv `gh auth token` as the last-resort token fallback (user-directed; no shell, no caller-controlled arguments)
- Table-driven tests; direct deps are limited to `cobra` (CLI wiring) and `gopkg.in/yaml.v3` (workflow auditing and embedded-template validation)
- golangci-lint v2 with staticcheck `-ST1005` excluded; gosec excludes G104, G204, G304, G704

## Codacy

- **Cloud CLI:** `npx --yes @codacy/codacy-cloud-cli@latest issues gh jpvelasco fundamentum --overview`; local analysis: `npx --yes @codacy/analysis-cli@latest analyze ...` (or set CODACY_API_TOKEN / use a global `codacy-analysis`)
- `.codacy.yml` controls exclude paths and engine configs (`engines:` section)
- **Cannot disable tools via `.codacy.yml`.** The `enabled: false` option only works for languages (`languages.<lang>.enabled: false`). Disable tools on the [Code patterns page](https://docs.codacy.com/repositories-configure/configuring-code-patterns/) instead.
- **Legacy `tools:` key ignored.** The `.codacy/codacy.yaml` format is from Codacy CLI v2 and not recognized by the current cloud config.
- **Trivy noise:** Trivy reports "no patterns configured" on repos without Dockerfiles or Kubernetes manifests. Disable Trivy in the Codacy UI per-repo to eliminate this noise. If the repo adds container files later, re-enable Trivy.
- **This-repo workflows (now shipped templates):** Codacy coverage uploads run in the push-only `codacy-upload` job of `.github/workflows/ci.yml` (the old `codacy-coverage.yml` `workflow_run` forwarder was removed — a privileged `workflow_run` job must not consume a PR-built artifact). The job reads `CODACY_REPOSITORY_API_TOKEN` from the `codacy` environment, restricted to the default branch. Codacy analysis itself is entirely webhook/cloud-driven: PR checks come from the GitHub integration, and the main dashboard updates on push without any CI job (the former `Codacy Analysis` CLI-upload job was removed after proving it can never succeed — the CLI's final notification is rejected for cloud-analyzed repos with `Feature "Repository Analysis" is disabled`). If "Run analysis on your build server" is ever enabled in Codacy settings, re-add a push-only CLI job; otherwise keep Codacy fully webhook-driven. `github.DefaultStatusChecks` is the shipped CI jobs that report on PRs (`Lint`, `Vulnerability scan`, `Build/Test (ubuntu-latest|windows-latest)`, `gosec`, `Trivy`) — not Codacy. Override with `--require-checks`.
