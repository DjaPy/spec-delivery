# Spec Delivery

Spec Delivery helps take an OpenSpec change from definition to verified results.
`sdd` shows what is ready to work on, runs a step in a separate Git worktree, and
saves snapshots and check results. A human decides whether to accept the result,
send it back for revision, or roll it back.

- [Features](#features) group changes and show their dependencies.
- [Change execution](#running-a-change) works with Codex, pi, and oh-my-pi.
  [Change chains](#change-chains) run multiple changes in order and save progress so you can resume.
- The [DeepSeek Harness panel](#deepseek-harness-panel) shows the same project, runs, and gates.

See the [architecture](docs/architecture.md) for the component layout, the
[design guide](docs/design.md) for goals and milestones, and the
[changelog](CHANGELOG.md) for user-visible changes.

## Installation

The first prerelease, `v0.1.0-rc.1`, is being prepared and has not been published yet.
Once released, binaries for macOS and Linux will be available on
[GitHub Releases](https://github.com/djapy/spec-delivery/releases). Windows is not yet supported.

To build from a local checkout, you need Go 1.27.5 or later (see [go.mod](go.mod)):

```sh
make build             # bin/sdd
./bin/sdd version
```

`make` looks for the versioned toolchain from `go.mod` in `PATH` first, then `go`.
To select a different toolchain, use `make GO=/path/to/go build`. Put `sdd` on your
`PATH` or invoke it by its absolute path.
Steps and gates require Git 2.39 or later. Automated execution requires a configured
agent; reading status does not.

## Getting started

In a project directory containing `openspec/`, run:

```sh
sdd status
sdd lint --strict
sdd feature status
```

`status` shows readiness and the reason for it; `lint` reports structural errors;
`feature status` shows feature briefs and registries from `features/`, if present.
These commands do not start an agent. To run a step and review its result, see
[Running a change](#running-a-change).

For coding agents, the optional [Spec Delivery CLI skill](skills/spec-delivery/SKILL.md)
covers readiness, feature preparation, and when to stop for human acceptance.
To enable it manually, add the `skills/spec-delivery` directory to your agent’s skill
location. Installing `sdd` does not install the skill.

## DeepSeek Harness panel

The **Spec-driven development** (**Разработка по спецификациям**) plugin is installed
separately from `sdd`. Its source and [documentation](plugins/dsh-panel/README.md)
(in Russian) are in `plugins/dsh-panel`. A bundle for transfer is available in
`my-harness`. The tested DSH version is `0.2.2-rc.5`. Install a compatible `sdd`
with stdio protocol v2 on the `PATH` visible to the DSH Host, or set the panel's
`executable` to its absolute path. See [Upgrading from the original RC](#upgrading-from-the-original-rc).

Open a session in the OpenSpec project you want to use. In the right-hand panel,
choose **New tab → Spec-driven development** (**Новая вкладка → Разработка по спецификациям**).
The OpenSpec root can be the Git root or a subdirectory. Running a step or accepting
its result requires a [project scope](#project-scope) confirmed by `sdd` and a session
policy that permits the required writes. The panel displays saved chains; use the
CLI to start or resume them.

## Development

Checks do not modify tracked files. Binaries and coverage reports are written to
ignored paths. See [AGENTS.md](AGENTS.md) for repository working rules.

```
make test                 # run tests
make test-coverage        # run tests with -race and coverage
make lint                 # go vet and golangci-lint: lint and check formatting without edits
make lint-specs           # run sdd lint --strict on this repository's artifacts
make check-dependencies   # go mod verify, go mod tidy -diff, and build
make vuln                 # govulncheck
make all-check            # run all checks before release
make fmt                  # format code: gofmt, goimports, golines
```

Build `golangci-lint` with the same Go version as the project:

```
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest
```

CI runs the same check targets without making changes. Unformatted code or an untidy
`go.mod` fails the build rather than being fixed on the fly.

## Commands

```
sdd status [<change>] [--root <path>] [--json]
sdd lint   [<change>] [--root <path>] [--json] [--strict]
sdd check  fast|full [--root <path>] [--json]
sdd step   start|finish|abort <change> <step> [--root <path>]
sdd step   run <change> <step> --agent codex|pi|omp [--model <name>] [--timeout 30m] [--root <path>] [--json]
sdd apply  <change> --agent codex|pi|omp [--model <name>] [--timeout 30m] [--root <path>] [--json]
sdd run    show <id> [--root <path>] [--json]
sdd guard  --interactive|--run --context <file>
sdd gate   list [<change>] | show <change> <step> [--json] [--root <path>]
sdd gate   comment <change> <step> <file>:<line> <text>
sdd gate   accept <change> <step> [--reason <text>]
sdd gate   rollback <change> <step>
sdd gate   refine doc|code|both <change> <step>
sdd feature status [<name>] [--root <path>] [--json]
sdd feature guide feature|change
sdd chain run <feature>/<chain>... --agent codex|pi|omp [--model <name>] [--timeout 30m] [--root <path>] [--json]
sdd resume <id> [--root <path>] [--json]
sdd chain accept <id> <change> [--root <path>] [--json]
sdd chain rollback <id> <change> [--root <path>] [--json]
sdd serve  --stdio [--root <path>]
sdd watch  [--root <path>] [--json]
sdd version [--json]
```

`sdd status` finds the project root (the nearest ancestor containing an `openspec/`
directory) and lists active changes, showing their readiness and its reason,
implementation mode, and task counts. It reports agent and human task counts separately
so work waiting on an agent is not confused with work waiting on a person.

Example (`sdd` output is in Russian):

```
$ sdd status core-model
core-model  не готов: open-work — 6. Правки по ревью, Review
  режим:          interactive
  работа агента:  открыто 15 из 31
  работа человека: открыто 4 из 4
    1. Каркас модуля                    impl         закрыта (3)
    ...
```

With `--json`, the command emits a document with a `schema` field. The DeepSeek Harness
protocol uses the same schemas. Readiness is `true`, `false`, or `null`; when it is not
`true`, `readyReason` gives the reason. `sdd version --json` reports supported schema
versions: `statusSchema` for `status`, `lintSchema` for `lint`, `gateSchema` for `gate`,
`checkSchema` for `check`, `runSchema` for step and change execution, `featureSchema`
for `feature status`, and `chainSchema` for chains.

## Local `serve` protocol

`sdd serve --stdio [--root <path>]` serves one project over JSON-RPC 2.0 on
stdin/stdout, with no network port. Diagnostics go to stderr. Each frame consists
of exactly one `Content-Length: <bytes>\r\n\r\n` header followed by UTF-8 JSON.
The header and body limits are 4 KiB and 8 MiB, respectively. The server exits
normally on clean EOF and returns code 14 for a truncated frame or stream error.
A request has a string or numeric `id`. Its JSON representation must be no larger
than 8 MiB minus 256 bytes so that even an error response fits. Named parameters
are passed as an object; batches are not supported. Client notifications without
an `id` do not trigger actions.

The first request, before framing:

```json
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocol":2}}
```

| Method | Parameters | Result |
| --- | --- | --- |
| `initialize` | `protocol: 2` | `protocol`, `root`, `methods` |
| `project/context` | `{}` or no parameters | `root`, `gitRoot`, `projectPath`, `scopeId` |
| `status` / `feature/status` | `[change]` / `[name]` | JSON from the corresponding command |
| `gate/list` / `gate/show` | `[change]` / `change, step` | Gate JSON (`gates`) plus `scopeId` |
| `run/show` | `id` | JSON for the run or chain plus `scopeId` |
| `run/list` | `{}` or no parameters | `{schema: 1, scopeId, runs: [{id, kind, phase, state}]}` ordered by `id`; `kind` is `step` or `chain` |
| `step/run` | `scopeId, change, step, agent, [model], [timeout]` | `{scopeId, run, sddCode}` |
| `apply` | `scopeId, change, agent, [model], [timeout]` | `{scopeId, run, sddCode}` |
| `gate/comment` | `scopeId, change, step, attempt, post, file, line, text` | JSON for the updated gate plus `scopeId` |
| `gate/accept` | `scopeId, change, step, attempt, post, [reason]` | JSON for the updated gate plus `scopeId` |
| `gate/refine` | `scopeId, change, step, attempt, post, kind` (`doc`, `code`, or `both`) | JSON for the updated gate plus `scopeId` |
| `gate/rollback` | `scopeId, change, step, attempt, post` | JSON for the updated gate plus `scopeId` |

Square brackets mark optional fields. `timeout` is a duration string (for example,
`30m`); `attempt` and `line` are positive integers. In a launch result, `run` is the
`run show` document and `sddCode` is the outcome (for example, 16 when a gate is
pending). If no run record has been written yet, the server returns an error.

Invalid JSON, envelope, method, or parameters yield `-32700`, `-32600`, `-32601`,
or `-32602`, respectively. An internal failure or an oversized response yields
`-32603`. Application error `-32000` carries the CLI code in `error.data.sddCode`.
If `feature/status` returns a partial overview, `error.data.partial` contains the
same JSON the CLI would print. `error.data.kind` carries `gate-conflict` (`-32001`),
`not-initialized` (`-32002`), `busy` (`-32003`), `scope-unavailable` (`-32004`), or
`scope-conflict` (`-32005`). Clients do not need to parse error text.

The server replies to `initialize` before it resolves Git or scans the project for
notifications. Call `project/context` separately to obtain the absolute OpenSpec
root, the absolute main Git worktree root, and the path of the project relative to
its checkout (`.` for the root project). The roots need not match. `scopeId` is
issued by that connection and never selects a project. Verify it in gate and run
responses, and send it with each write. If no Git scope is available, `status` and
`feature/status` can still report OpenSpec data. A changed or lost bound scope
requires a new connection. An incompatible version fails at `initialize`.

While one run is still in progress, `run/show` can read the saved phase; a second
launch receives `busy`. Gate actions waiting for
a lock do not block reads. The connection accepts up to two such actions at a time;
additional ones receive `busy` without being queued. To change a gate, the client
passes the `attempt` and `post` values shown to the user. On conflict, it reads the
gate again rather than retrying the decision. On reconnect, the client calls
`initialize` again and rereads the state: a lost response does not mean the action
had no effect.

The server and `sdd watch` monitor the same sources: artifacts, worktrees, gates,
checks, and runs. The server sends `state/changed` with `{initial: true}` once after
its first scan, even if a source failed, so the client can reconcile any earlier
reads. Existing gates and runs are not emitted as new transitions in that scan.
Source failures are logged to stderr on a best-effort basis; later scans retry them.
When a source is read successfully for the first time after an error, the server
asks the client to reread rather than reporting its existing records as new.
Subsequent notifications are `state/changed` with `{initial: false}`, `run/progress`
with `{scopeId, id, kind, phase, state}`, and `gate/pending` with
`{scopeId, change, step, attempt, post}`. Only the bound project supplies gate and
run details. Shared Git changes can prompt a refresh without exposing another
project's records. Notifications are prompts to reread state, not a journal.
`sdd watch --json` starts with `initial: true`; each event is a line of the form
`{schema: 1, method, params}`, with no connection token.

## Features

Record the goal, intended users, and expected outcome in `features/mail-search/context.md`.
List the OpenSpec changes in `features/mail-search/tasks.md` in the order you want them
to appear in the overview.

```markdown
- [ ] mail-search-index - Build the search index deps: none
- [ ] mail-search-ui - Add search by email subject deps: mail-search-index
```

```sh
sdd feature status
sdd feature status mail-search --json
sdd feature guide feature
sdd feature guide change
```

The overview shows the feature brief, dependencies, and document source for each
change. Active documents are read from the associated worktree when one exists.
After archival, the overview finds the documents and `report.md` in the OpenSpec
archive. The report shows how many steps were accepted, identifies the last step,
and gives its attempt number and acceptance time.

`groomed: true` means the feature brief is complete, the documents for every registry
entry pass strict SDD lint, and none have open questions. `false` means more work is
needed. `null` comes with a reason, such as a dependency cycle or multiple matching
archives. A human marks `[x]` in the registry. Whoever starts work on the feature is
responsible for it as a whole.

## Change chains

The plan at `features/mail-search/chains/index-and-ui.md` uses changes from the
registry at `features/mail-search/tasks.md`. The plan, registry, and documents for
all links must be in the `Base` commit. To run the chain, each link must specify
`autonomous` mode and `sdd.yaml` must define both fast and full checks.

```markdown
# Index and search

Base: main
Coordination: local
Claim: free
Block: none

## Links

- mail-search-index - Pass along the index description.
- mail-search-ui - Verify subject search respects mailbox permissions.

## Log
```

```sh
sdd chain run mail-search/index-and-ui --agent pi
sdd run show <id>
sdd resume <id>
sdd chain accept <id> mail-search-index
sdd chain accept <id> mail-search-ui
```

SDD runs links in order in a single dedicated worktree and saves commits with the
verified results. Each subsequent agent receives links to the reports of completed
links. If execution stops, the run record captures the reason and the current link.
After fixing the issue, `sdd resume` verifies the files and continues from the saved
position. `sdd chain rollback <id> <change>` returns the chain to the beginning of
the selected link. That link and all following links must run again. The decision
history remains in the log.

With `Coordination: origin`, SDD claims the run and publishes state transitions on a
dedicated chain branch in `origin`. To run multiple independent chains, pass their
addresses in one invocation. Each gets its own worktree.

## Running a change

```sh
sdd apply demo --agent pi
sdd gate show demo 1
sdd gate accept demo 1
sdd apply demo --agent pi
```

`apply` selects the first open agent section and stops at the next acceptance gate.
After a human makes a decision, invoke it again. For revisions, the agent receives
comments and check results from the previous attempt. Once the agent sections are
closed and all started steps have been accepted, the command runs the full check
suite on the final tree, including the written report. Human sections remain the
responsibility of the person working on the change.

`step run` runs a specific section. Fast checks may prompt one additional request to
the agent to fix problems. The command returns a run ID. The phases and outcome are
stored in `runs/<id>.yaml` under the [project state directory](#project-scope).

For Codex, add the following hook to your user `config.toml` and approve it through
`/hooks`. Before starting Codex, `sdd` checks that the hook is enabled.

```toml
[[hooks.PreToolUse]]
[[hooks.PreToolUse.hooks]]
type = "command"
command = 'if [ "${SDD_CODEX_RUN:-}" = 1 ]; then "$SDD_CODEX_BIN" guard "${SDD_CODEX_GUARD:---interactive}" --context "$SDD_CODEX_CONTEXT" --codex-hook || exit 2; fi'
```

For chains, use this hook instead of the older one with a fixed `--interactive`
argument and approve it through `/hooks`.

## Independent review

`sdd step run demo review --agent codex` starts three separate review sessions on
the same snapshot: requirements (`spec`), implementation (`code`), and testing
(`tests`). `sdd apply` follows the same procedure when it reaches `Review`. To
override the defaults, set agents and models in `sdd.yaml`.

```yaml
review:
  spec:
    agent: codex
  code:
    agent: pi
  tests:
    agent: omp
```

If `agent` is omitted, it is inherited from the command. Review tracks that use the
same agent inherit the model from `--model`. After receiving three valid reviews,
SDD appends the results to `review.md`, runs fast checks, and sends the result to
acceptance (code 16). `sdd run show <id>` points to the separate review record at
`runs/<id>/review.yaml` under the [project state directory](#project-scope). If any review
fails, the exit code is 18; an interruption
or timeout returns 19.

During `Acceptance fixes`, SDD gives the agent the findings from the accepted report
and reviews the corrected snapshot in all three sessions. `Re-run review on fixes`
is checked after the review rerun succeeds.

## Project checks

Define check commands in `sdd.yaml` at the project root:

```yaml
checks:
  fast:
    - name: lint
      run: make lint
  full:
    - name: test
      run: make test
      timeout: 15m
```

Check names must be unique within a set. `run` is executed via `sh -c` at the project
root. The default timeout is 10 minutes. An empty or missing set is considered
unconfigured. Only run commands from a trusted `sdd.yaml`.

```
sdd check fast
sdd check full --json
```

A check run is tied to the contents of the current worktree, including untracked
files but excluding ignored files. If the tree changes during the check, the result
is `invalid`. The latest result is saved to `runs/checks/<tree>/<set>.yaml` under
the [project state directory](#project-scope); projects with the same tree do not
share check results. An interrupted run does not replace that record. `--json` emits a
document using `checkSchema`. A failed or invalid run returns code 17.

Once tasks are closed, `status` requires a passing `full` check on the current tree.
The reasons `checks-missing`, `tree-unknown`, `checks-stale`, and `checks-invalid`
produce `null`: respectively, the set is not configured, the tree could not be
determined, there is no result for that tree, or the run changed the tree.
`checks-failed` produces `false`. Open work takes precedence. Accept the steps first,
then run `sdd check full` and `sdd status`: acceptance changes `report.md`, so an
earlier check run may become stale.

## Artifact linting

`sdd lint` answers a question that `status` leaves open: why the change's state
cannot be determined. Each finding lists the file, line, severity, rule, and reason.

Example (`sdd` output is in Russian):

```
$ sdd lint demo
openspec/changes/demo/tasks.md: error review-missing — нет раздела ## Review
openspec/changes/demo/tasks.md:15: warning empty-section — раздел "Manual" без задач
```

An `error` means the structure is broken: the core cannot determine the state or
would determine it incorrectly. A `warning` means the artifact can be read, but the
core will miss some of its contents (for example, a task inside a table, a
nonstandard marker, or an empty section). Only `error` triggers exit code 11 by
default. `--strict` promotes warnings to errors without changing the rules.

| Rule | Level | When it triggers |
| --- | --- | --- |
| `unreadable` | error | An artifact exists but cannot be read: insufficient permissions, a path outside the root, something other than a regular file, a file larger than 4 MB, or a chain of symlinks that is too long |
| `tasks-missing`, `proposal-missing` | error | The artifact file is missing |
| `unclosed-fence` | error | The file ends inside a code block |
| `unclosed-comment` | error | The file ends inside an `<!--` comment |
| `no-tasks` | error | There are no tasks in `tasks.md` |
| `unknown-section` | error | The heading is not in the allowed list |
| `duplicate-section` | error | The heading is repeated |
| `tasks-outside-section` | error | A task appears before the first `##` heading |
| `impl-numbering` | error | The numbered implementation sections do not run consecutively from `1..N` |
| `review-missing` | error | The `## Review` section is missing |
| `fixes-missing-rerun` | error | The last item in `## Acceptance fixes` is not `Re-run review on fixes` |
| `mode-missing`, `mode-unrecognized` | error | The mode is missing or does not use a recognized token |
| `hidden-checkbox` | warning | The core did not count a task inside a table or HTML block |
| `nonstandard-checkbox` | warning | An unsupported marker, a check mark the core interprets differently, or an entry the core does not count |
| `empty-section` | warning | An allowed section has no tasks, but the file has at least one |
| `section-order` | warning | The agent sections are not in `impl` → `review` → `fixes` order |

The contents of code blocks and HTML comments are neither checked nor counted. An
example in `tasks.md` or a commented-out template is text, not tasks or sections.
A comment block starts with `<!--` at the beginning of a line and runs through the
line containing `-->` (which may be the same line, as with `<!-->`). A closed
`<!-- … -->` comment in the middle of a line is removed from the text: `## Review <!-- three tracks -->`
is the Review section, and `- [ ] 1.1 task <!-- note -->` is the task `1.1 task`.
Parsing is line-based and less precise than CommonMark: it does not account for
nesting in lists or HTML blocks.

An unreadable artifact does not stop the run. It becomes an `unreadable` finding,
and the other changes are checked. If any such finding exists, the exit code is 13
(`READ_ERROR`), even if there are also structural errors that would return 11.

With `--json`, the command emits one document with its own schema (`schema`, `root`,
`findings`). Each finding has `change`, `file`, `line`, `level`, `rule`, and `message`
fields. When there are no findings, the array is empty. The exit code is independent
of the output format.

Lint only reads artifacts; it does not modify them or offer automatic fixes. The
build provides a separate `make lint-specs` target.

## Project scope

Run `sdd` from the project or one of its subdirectories as usual. A repository-root
`openspec/` needs no additional configuration. In a monorepo, each selected OpenSpec
root has its own state, identified by its canonical path within Git (`.` at the root).
The same project opened from the main checkout, a linked checkout, or its managed
worktree uses the same scope.

State is stored in `.sdd/projects-v2/<key>/` in the main Git worktree. `<key>` is the
SHA-256 of the project path (Git separators, UTF-8, no trailing newline). This
state includes gate attempts, comments, runs, checks, locks, and worktrees. Chain
branches under `sdd-chains-v2/<key>/` are also separate, including on `origin`.
The state directory ignores itself; do not add it to the project's `.gitignore`.
A symlink in place of a state directory or a tracked `.sdd/` is rejected.

The project root selects the documents and the executor's working directory, not
a file filter. Snapshots and decisions still cover the entire Git worktree. A step
can change a shared library or a sibling project's files under the existing write
permissions. Those edits are shown in its diff; the sibling's separate state and
worktree are not changed by the decision.

### Upgrading from the original RC

Finish in-flight attempts with the old CLI and, if used, the compatible old panel
before upgrading. The new version does not adopt or delete old `.sdd/` records,
branches, or refs. Reports already committed to a project remain normal Git files.
Do not start old and new execution for the same change in parallel. Install or
update the CLI and the panel separately, using versions that both support stdio
protocol v2. Loading the panel does not upgrade the CLI or widen session permissions.
See the [panel installation guide](plugins/dsh-panel/README.md).

## Steps and gates

A step is an agent section in `tasks.md`: use the number `N` for `## N. <name>`,
`review` for `## Review`, and `fixes` for `## Acceptance fixes`. Work happens in the
change's `wt/<change>` worktree under the [project state directory](#project-scope),
on branch `sdd-v2/change/<key>/<change>`, not in the main tree. `sdd` creates the
branch from the main worktree's `HEAD` at the first step, so change documents must
already be committed. A normal step does not make a commit on the change branch:
a human commits and merges the result. Snapshots are written to hidden Git refs.
Chain execution saves its own commits; it is a separate mode.

Example session (`sdd` output is in Russian):

```
$ sdd step start demo 1
demo шаг 1  попытка 1
  worktree: .sdd/projects-v2/<key>/wt/demo

… work in the reported worktree, by a human or any agent …

$ sdd step finish demo 1
demo шаг 1  pending, изменено файлов: 1
  openspec/changes/demo/tasks.md:5: section-open — задача раздела шага не отмечена: 1.1 Добавить в README строку о назначении проекта

$ sdd gate show demo 1
demo шаг 1 — 1. Комментарий в README
  состояние: pending, попытка 1
  снапшоты: 0612dcfc3d27 → 67af3ec93679
  файлы:
    M README.md
  находки:
    openspec/changes/demo/tasks.md:5: section-open — задача раздела шага не отмечена: 1.1 Добавить в README строку о назначении проекта
  diff: git diff 0612dcfc3d271189fab77064332ff22d132183d5 67af3ec93679501f14d96ec350142b37482f9aa9
```

The `diff:` line contains full hashes, so you can copy and run the command as-is.

`step start` takes a pre-snapshot; `step finish` takes a post-snapshot and opens a
gate. A snapshot is a commit in a hidden ref under
`refs/sdd-v2/projects/<key>/<change>/<step>/<attempt>/{pre,post}`.
It includes untracked files without moving the branch or touching the index. A step
with no changes or only checkbox changes does not get a gate. Gate findings are
shown to the human but do not block a decision: `section-open` means the step's
section still has open tasks; `outside-section` means tasks in another section were
checked off.

Gate decisions:

- `sdd gate accept` leaves the worktree as-is and appends a step entry to
  `openspec/changes/<change>/report.md` (the report is append-only and contains no
  checkboxes). A passing `sdd check fast` in the worktree on the post-snapshot tree
  is required. Otherwise, supply `--reason <text>`; the reason is recorded as a deviation.
- `sdd gate rollback` restores the worktree to the pre-snapshot.
- `sdd gate refine doc|code|both` works like rollback, but carries the revision type
  and the attempt's comments into the next attempt. Its `step start` output shows
  them as coming from attempt N.

Use `sdd step abort <change> <step>` to cancel an attempt that is still running.
Completed work is kept in the post-snapshot, and the worktree returns to the
pre-snapshot. If the worktree directory is already gone (deleted, removed with
`git worktree prune`, or with `git worktree remove`), `step abort` simply closes the
running attempt or the gate awaiting a decision. If the repository was moved but
the worktree directory still exists, `step abort` refuses and suggests
`git worktree repair <path>`. Rollback removes only files created by the step and
restores modified and deleted files. It does not touch ignored files (`.venv/`, build
outputs, `.env`). Rollback refuses to proceed (code 15) and changes nothing if any
of the following conditions apply:

- The step changed any `.gitignore`, including by creating a rule that hides the
  file itself; the gate reports it as `hidden-ignore`.
- The step exposed previously ignored files by another means, such as deleting
  `.venv/.gitignore` or editing `.git/info/exclude`.
- A path to restore is occupied by a file the snapshots cannot see. Restore the
  worktree manually in this case.
- The step touched a submodule or created a nested repository.

Decisions apply only to the state shown by the gate. `accept` requires the worktree
to match the post-snapshot; `rollback` and `refine` allow it to match either the
post-snapshot or the pre-snapshot. If something changed after `step finish`, running
it again takes a new post-snapshot. Committing to the change branch or switching
branches in the worktree during a step also causes the command to refuse: rollback
would restore files but not undo the commit. The message suggests
the scoped branch name for `git switch`, followed by `git reset --soft`. CLI decisions can be retried:
if the previous call failed before saving the decision, a retry completes it without
appending a duplicate entry to the report.

A snapshot sees files the way `git add` does. With `eol` or `text=auto` attributes,
line-ending-only changes are not visible to the gate, and rollback writes line endings
according to the attributes. With a `clean` filter, the filter's output is compared.
Rollback is byte-for-byte exact for files without these attributes. A comment such as
`sdd gate comment demo 1 README.md:12 "Clarify this sentence"` is attached to a line in
the file from the post-snapshot. `sdd gate list` and `sdd gate show` with `--json` emit
a document with their own schema (`schema`, `root`, `gates`).

In the project state directory, `gates/<change>/<step>/gate.yaml` and `comments.yaml`
can be read and edited. A corrupt file (for example, an invalid hash or an unknown
state) is not used, and the command returns code 13. The snapshot hashes in
`gate.yaml` are copies: `sdd` reads them from the scoped snapshot refs.
Git hooks and
`core.fsmonitor` do not run when invoked by `sdd`, and environment variables such as
`GIT_DIR` are ignored. `core.excludesFile` and `core.attributesFile` are read from
your global config, not from the repository's `.git/config`. Git 2.39 or later is
required for `step` and `gate`; without it, those commands return code 15 and other
commands still work.

## `tasks.md` sections

The heading determines who owns the section. Only the following headings are allowed:

| Heading | kind | Who does the work | Counts toward readiness |
| --- | --- | --- | --- |
| `## <N>. <name>` | `impl` | Agent | Yes |
| `## Review` | `review` | Agent | Yes |
| `## Acceptance fixes` | `fixes` | Agent | Yes |
| `## Acceptance` | `acceptance` | Human | No |
| `## Open questions` | `questions` | Human decides | No |
| `## Manual` | `manual` | Human performs | No |

An unrecognized heading with open tasks makes readiness **indeterminate** (`null`),
not `false`. It is better to report uncertainty than to give a wrong verdict.

The implementation mode is read from `## Mode` in `proposal.md`: the first word is
`autonomous` or `interactive`, and the rest is treated as explanation.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Success, including when a change is not ready |
| 1 | Invocation error: unknown command or flag, or invalid argument |
| 10 | The `openspec/` directory was not found |
| 11 | `sdd lint` found at least one `error`-level finding |
| 12 | The change, feature, chain, link, or run record was not found, or the step has no attempts yet |
| 13 | An artifact or gate state file exists but cannot be read or is corrupt |
| 14 | Environment failure: the working directory is unavailable, output cannot be written, or `git` failed |
| 15 | A command precondition was not met. The command changed nothing and names the reason, such as missing `git`, a step already in progress, or a worktree that differs from the snapshot |
| 16 | The result of a step or completed chain is awaiting a human decision |
| 17 | `CHECKS`: Checks failed or the run is invalid |
| 18 | `RUN_FAILED`: The agent failed or the attempt produced no usable result |
| 19 | `INTERRUPTED`: Execution timed out or was interrupted by a signal |
| 20 | `CLAIM_LOST`: Another run holds the chain claim, or this run lost it |
| 21 | `CHAIN_BLOCKED`: The chain stopped and its reason was saved |

With exit code 18 or 19, substantive changes may still be awaiting acceptance.
Check `gatePending` in the run record.

## License

Copyright (C) 2026 sergey <djapy@yandex.ru>. Dual licensed.

- **AGPL-3.0-or-later** — see [LICENSE](LICENSE). Suitable for personal use,
  teaching, research, and any project willing to distribute its changes under the
  same terms. The AGPL network-use provision means that if you give users access
  to a modified version over a network, you must make that version's source code
  available to them.
- **Commercial license** — for uses where the AGPL terms are not suitable, such
  as closed-source integrations, proprietary derivatives, or SaaS without source
  disclosure. Contact djapy@yandex.ru.

Contributions are accepted on the condition that you agree to dual-license your
contribution; without that agreement, a commercial license cannot be offered. See
[CONTRIBUTING.md](CONTRIBUTING.md) (in Russian) for details.
