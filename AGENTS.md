# AGENTS.md

Unofficial, fast, lightweight, agent-assisted, reviewer-owned CLI for the App Store Connect API. Built in Go with [ffcli](https://github.com/peterbourgon/ff).

## Skills

Skills for using `asc` in app workflows live at https://github.com/rorkai/app-store-connect-cli-skills.

Repository-maintainer workflows live under `.agents/skills/`:

- `$develop-asc-change`: design, implement, and verify commands, flags, endpoints, bug fixes, and behavior-changing refactors.
- `$audit-asc-pr`: audit a complete PR and, when authorized, fix proven defects.
- `$watch-asc-pr`: recheck PR comments, checks, head changes, and merge readiness.
- `$triage-asc-issue`: reproduce, classify, label, and scope an issue.
- `$review-wall-of-apps-prs`: validate, approve, and merge Wall of Apps submissions safely.
- `$release-asc-cli`: publish and verify an end-to-end CLI repository release, including the release film and the announcement thread.
- `$sync-asc-skills`: check the external ASC workflow skills for CLI-surface drift.

Use these skills for their matching workflows instead of expanding this always-loaded file with task-specific procedures.

## Authority and follow-through

- Audits, reviews, research, triage, status checks, and composing draft text are read-only. Creating or updating a remote draft is an external write. Edits, commits, pushes, PR creation, comments, labels, approval, merge, publication, external sends, and deletion require authority from the request or session context. One request may authorize several actions; do not ask again for granted authority. Creating a PR for agreed changes includes the necessary edits, checks, commit, branch push, and PR creation, but not merge.
- User instructions override skill guidelines within system and developer constraints; skill selection grants no authority. Make routine choices from repository conventions. Ask only about material scope, compatibility, or authority gaps, after preparing authorized work for review; continue independent work while awaiting answers.
- If a skill causes a pause or scope change, link its `SKILL.md`, quote the instruction, and explain the unresolved decision. Preserve the objective, targets, authority, and verified progress across follow-ups and skill handoffs unless the user changes scope. Switching skills continues the current task; a failing gate blocks dependent actions, not independent authorized work. Inspect state before retrying an interrupted or uncertain write.

## Core CLI contract

- Use long-form flags in docs, tests, and examples (`--app`, `--output`).
- Output defaults are TTY-aware: `table` in terminals and minified `json` for pipes or CI. Explicit `--output` wins.
- Do not add interactive prompts. Require `--confirm` for destructive operations.
- Use `--paginate` when callers request every page.
- Write data to stdout and errors or diagnostics to stderr.
- Never accept and silently ignore an unsupported flag or value.
- JSON output shape is part of the command contract: reads of ASC collections/resources print Apple's envelope unmodified; mutation receipts and computed results use exported camelCase structs in internal/asc/output_*.go with a registered renderer; added fields are additive and removals follow the stability ladder.
- The JSON-only `asc commands` inventory and the `--error-format json` stderr envelope use their documented version 1 schemas with snake_case keys.
- Website changelog entries must omit Wall of Apps membership churn, including app additions, removals, renames, icon changes, and routine metadata refreshes. Document only significant user-facing changes to the Wall of Apps feature or contribution workflow.

## Discover current behavior

Never rely on memorized command shapes. Before implementing, testing, or documenting a command, inspect its current help:

```bash
asc --help
asc builds --help
asc builds list --help
```

For App Store Connect API documentation, prefer the `sosumi.ai` mirror over `developer.apple.com`.

Use the offline OpenAPI snapshot for endpoint and schema truth:

- `docs/openapi/latest.json`: complete snapshot.
- `docs/openapi/paths.txt`: quick endpoint index.
- `docs/openapi/README.md`: update procedure.

Validate attributes against the exact create or update request schema. Validate filters and includes against the specific endpoint; related top-level and relationship endpoints often differ.

## Development workflow

- Work on a branch and use an isolated worktree when the main checkout is dirty or other work is in progress.
- Do not push directly to `main`, bypass hooks, use `--no-verify`, or skip checks to force a result.
- Use TDD for behavior changes: reproduce or establish RED, implement the smallest coherent change, then reach GREEN.
- Before a release, run one Claude review over the whole release delta, `<previous-tag>...<release-sha>`, with Claude Fable 5.2 (`claude-fable-5-2`) at `high` effort. First refresh with `git fetch origin`. From a Claude Code session, run it as a review subagent with model `fable` and effort `high` that follows `/code-review high` over the delta; from a shell, run `claude -p --model claude-fable-5-2 --effort high "/code-review high <previous-tag>...<release-sha>"`. Record the reviewed head and base commits. Fix and verify every valid finding through normal PRs, and explicitly verify and disposition any false positive or non-actionable finding, before tagging. If the reviewer is unavailable, report the release review as blocked and do not tag. Individual PRs do not need their own Claude review.
- PR readiness requires the GitHub gates below. Revisit affected conclusions when new evidence identifies a concrete integration issue. An investigation may finish with findings or blocked gates without implying PR readiness.
- Keep one logical change per commit.
- Preserve additive PR history. Do not squash, rebase, force-push, or otherwise rewrite commits unless the user explicitly requests that strategy.
- Re-run the focused failing test after each fix before pushing.
- Delegate substantive independent reads or focused validation with distinct ownership; verify conclusions centrally. Handle small or dependent work locally. Serialize edits, commits, pushes, review communication, approvals, merges, releases, and cleanup; agents must not concurrently edit shared branches or files.
- Leave builds, lint, and tests to CI. Unless the user asks, do not run `make build`, `make lint`, `make test`, `go test ./...`, race tests, `golangci-lint`, or `internal/cli/cmdtest` on the host; push and let the PR's required checks run them. The release gate in `release-asc-cli` is the one standing exception. Build a binary once with `go build -o <worktree-path>/asc .` only to verify a behavior change. Run a single focused test (`GOMAXPROCS=2 go test -count=1 -run <Test> ./internal/<pkg>`) only to reproduce or debug a specific failure, one at a time per host. The commit hook runs formatting and docs checks only. Never terminate another task's process without explicit authorization.
- Within a worktree, run one focused test at a time. Record the checked commit, relevant working-tree state, command, and environment. Reuse passing checks while their inputs remain unchanged, including during status-only follow-ups. Rerun affected checks when source, test inputs, commands, environment, toolchain, or requested verification changes; unrelated temporary files do not invalidate results. Require every required CI check to pass on the final head.

User-facing commands and flags are stable until deprecated or removed. Do not delete stable behavior directly. Deprecations require warning text, transition tests, migration guidance, and a release-note entry.

## Implementation invariants

- Put command implementations in `internal/cli/<domain>` and register new top-level commands in `internal/cli/registry/registry.go`.
- Set `UsageFunc: shared.DefaultUsageFunc` on command groups and subcommands.
- Use `shared.ContextWithTimeout` or `shared.ContextWithUploadTimeout` for outbound HTTP.
- Read and write repository-controlled or API-supplied paths through `internal/rootfs`, anchored to the operator-selected root for that command, instead of plain `os` file operations.
- A flag given an empty value is refused for every command before it runs (`internal/cli/shared/blank_flags.go`). When an empty value has a meaning, such as clearing a text, mark the flag with `shared.AllowBlankFlags` where it is declared.
- Validate required flags before side effects and assert stderr messages in tests.
- Use `internal/cli/cmdtest` for CLI-level coverage and `httptest` for HTTP payload coverage.
- Remove shared wrappers or helpers made obsolete by a refactor.

## Tests

Write a test only when it fails if behavior a user or caller depends on breaks, and no existing test already fails for that break. Name that regression before writing the test.

Write:

- A regression test that fails before every bug fix and passes after it.
- CLI contract tests: flag validation with its stderr text, exit codes, JSON output fields, and request wiring (method, path, query, body) through `httptest`.
- End-to-end CLI workflow tests against a stateful `httptest` fake for multi-step commands (pagination, retries, resume, listeners), rather than mocking internal helpers.
- Error, partial-failure, and cancellation paths.
- Security invariants: rootfs anchoring, secret redaction, keychain and `HOME` isolation, credential handling.
- Concurrency ordering and bounds, run under `-race`.

Do not write tests that:

- Restate the implementation: constants, defaults copied from code, fields the test just set, or a stub returning its input.
- Exercise the standard library or a dependency, such as a JSON round-trip of a plain struct.
- Only check for no panic, non-nil, `err == nil`, or `strings.Contains` on one word.
- Copy another test per endpoint, command, or flag with only names or IDs changed. Add a row to the existing table instead of a sibling test.
- Drive the same code path with the same or weaker assertions as an existing test.
- Cover an unexported helper that its callers' tests already cover.
- Lock incidental text: whitespace, help prose, or the order of unordered output.
- Target code no production path runs, or always skip.

Also:

- Ground `httptest` fakes and response fixtures in `docs/openapi/latest.json` or Apple docs (`sosumi.ai`); never invent unverified upstream payload shapes or relax a fake just to make a test pass.
- Do not use `time.Sleep` or real timeouts. Inject intervals, clocks, and retry delays.
- Keep test code proportionate to the change. A small fix gets one small test.
- Justify every new test in the PR body by naming the regression it catches.
- Before removing a test, show which remaining test still fails for the same break.

## Build and validation

Every manual test command must use `ASC_BYPASS_KEYCHAIN=1` to prevent host keychain prompts and profile bleed-through. The `make test` target enforces the same environment internally.

Before opening a substantive behavior PR, run `make format` and `make check-docs`. Do not run `make build`, `make lint`, or `make test` locally unless the user asks; the PR's required CI checks are the merge gate. If command help changed, run `make generate-command-docs` and commit `docs/COMMANDS.md`.

For changes limited to `AGENTS.md` and skill Markdown or `agents/openai.yaml` under `.agents/skills`, require `make check-repo-docs` and `make check-agent-skills`; matching commit-hook results satisfy both. For other narrowly scoped documentation changes, run `make check-docs` instead of the full Go suite unless the changed surface requires more. For a Wall-only PR, require a passing `make check-wall-of-apps` on the exact head; reuse the hook's result when applicable.

Do not weaken CI: formatting, documentation, lint, and tests must run on PR and `main` workflows.

### PR checks

- Merge needs `format-and-lint`, `unit-tests`, and `build`. Wait for them by watching their one run, in the background when possible: `gh run watch "$(gh run list --workflow pr-checks.yml --commit <sha> --limit 1 --json databaseId --jq '.[0].databaseId')" --exit-status`. Do not use `gh pr checks --required --watch`: GitHub lists these checks only when they start, so it exits early. Do not wait for other jobs such as CodeQL or Nix, but report their relevant failures.
- The macOS, Windows, security-key, and Windows telemetry jobs run only when the PR can affect them. A skipped one is expected: the required checks fail if a selected job did not pass. Preview the selection with `git diff --name-only --no-renames origin/main...HEAD | python3 scripts/ci_change_scope.py --github-output`.
- Keep edits to `.github/`, `scripts/`, and `go.mod` out of unrelated PRs, because they select every job.
- Native commands live in `scripts/ci_native_checks.sh`, shared by PRs, `main`, and releases. When one changes, update `NATIVE_CHECKS` in `scripts/test_ci_workflows.py`. When that script reports a package the selector must cover, add it to `NATIVE_CHECK_PACKAGES` in `scripts/ci_change_scope.py`, not to `NATIVE_NEUTRAL_PACKAGES`.
- `main` runs every native job. A platform break in a neutral package, such as `internal/asc`, can first appear there, so check `main` after merging and fix it forward.
- A PR pushed just after a merge to a widely used package compiles slowly until `main` saves new caches. Let the run finish; another push cancels it and starts over.

## GitHub and issue guardrails

- Inspect thread-aware GitHub review state before declaring a PR clean; flat comments do not prove every thread is resolved.
- A PR is ready only when the latest head was reviewed, required checks pass, required reviews are satisfied, actionable threads are resolved, and GitHub reports it mergeable.
- Before merging, confirm the exact PR head, required checks, required reviews, actionable review threads, and GitHub mergeability. A newer `main` alone does not require another local review, test run, or branch update. Update a branch only to resolve an actual merge conflict or a demonstrated integration defect; do not update, rebase, or merge `main` into a clean PR merely to refresh its base. Keep GitHub-required checks enabled and passing. Never bypass branch protection with an admin merge.
- For loop or babysit requests, follow `$watch-asc-pr` until ready or materially blocked, preserving the authorized actions. Use its checkpoint and heartbeat procedure when only waiting remains.
- When merge is explicitly authorized, preserve the PR commits with a regular merge commit, for example `gh pr merge <number> --merge --match-head-commit <sha>`. Do not squash unless the user explicitly requests squash for that PR.
- For read-only triage, recommend exactly one type (`bug`, `enhancement`, `question`), one priority (`p0`-`p3`), and one difficulty (`easy`, `medium`, `hard`). When issue creation or label changes are authorized, apply exactly one label from each bucket and remove conflicting labels.

## Authentication and live testing

App Store Connect API keys come from https://appstoreconnect.apple.com/access/integrations/api and must never be committed.

Tests touching auth must isolate relevant environment and config state. For live verification, prefer read-only calls. Live mutations require authorization, including on disposable app `6759231657`; a disposable target does not itself grant permission. Include temporary-resource cleanup in the authorized verification plan and record anything left behind. Never mutate a non-disposable app without explicit approval.

## Handoff contract

Report the outcome, decisive evidence, material unknowns, and next action concisely. Include design or command details only when useful. Distinguish source review, tests, remote checks, merge, release artifacts, and provider state. Report pre-existing failures and unverified acceptance criteria.

## References

- Go standards: `docs/GO_STANDARDS.md`
- Testing patterns: `docs/TESTING.md`
- Git workflow and CLI structure: `docs/CONTRIBUTING.md`
- API quirks: `docs/API_NOTES.md`
- Development setup, PRs, labels, and Wall submissions: `CONTRIBUTING.md`
