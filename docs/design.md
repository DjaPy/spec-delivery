# Spec Delivery design

An open-source tool for spec-driven development with multiple CLI agents. It draws on two
predecessors:

- **FDD** (a Claude Code plugin built on OpenSpec) contributes a structured approach to defining
  work: feature and chain levels, a fixed set of `tasks.md` sections, `true/false/null` readiness,
  guard hooks, claiming work through `origin`, and `report.md`.
- **SpecBuddy** (an IntelliJ plugin) contributes controls for reviewing results: a gate after each
  step (Accept / Refine doc|code|both / Rollback), pre/post snapshots, a worktree per unit of work,
  and prompts that spell out what is out of scope.

Background research: `fdd-plagin-issledovanie.md`, `specbuddy-plagin-issledovanie.md`.
The design was agreed on in a brainstorming session on 2026-09-19. This document
records the design and its milestones. For the current implementation, see the
[architecture guide](architecture.md).

---

## 1. Decisions

| Topic | Decision |
| --- | --- |
| Control points | At both ends: resolve open decisions during grooming (FDD), then gate each step (SpecBuddy) |
| Agents | Codex, pi, and oh-my-pi in milestone 5. Claude Code is deferred as an optional integration |
| Levels | Feature → change → chain |
| Repository layout | Specs and code live in the same repository |
| Core | The Go binary `sdd` is required (see [go.mod](../go.mod) for the Go version). Skills stay thin; rules live in code |
| Libraries | `github.com/DjaPy/gokit-services` is the project standard for service infrastructure: `core/entrypoint` + `core/service` (the `sdd serve` lifecycle), `workerpool` (parallel chains and three reviewers), and `periodic` (`sdd watch`). These packages depend only on the standard library. Tests use `testify`, as the library does. The project does not use heavier packages (`kafka`, `dbservice`, `redisservice`, `grpc`, `http`, `healthserver`) |
| OpenSpec | Wrap `opsx:*` without changing the `openspec/` format |
| Language | Machine-readable tokens are in English; prose and content are in the user's language |
| Orchestration | The binary launches the agent to do the work. Skills are only for interactive grooming |
| Snapshots | A worktree per change and hidden refs `refs/sdd/<change>/<step>/<attempt>/{pre,post}`. Refine and rollback preserve snapshots from previous attempts |
| Accept change | The branch is ready for a human to merge. Skills and interactive `sdd` do not commit |
| Chains | Use parallel worktrees locally. With a shared `origin`, claim the work with a substantive commit |
| Review | Review from three perspectives. Each can be assigned to a different agent or model |
| Checks | The binary, not the agent, runs linters, type checks, and tests. Run `fast` after a step and `full` to determine readiness |
| Panel | DeepSeek Harness is the first client of `sdd serve`; `sdd` owns state and decisions |
| Installation | `sdd init --agents …` sets everything up. The binary embeds the skills |
| Audience | A public, dual-licensed project: AGPL-3.0-or-later plus a commercial license for closed-source integrations and SaaS. No telemetry. Figma is outside the core |
| CLI | `charm.land/fang/v2` (on top of `cobra`) for commands, help, and errors; `lipgloss/v2` for output; `bubbletea/v2` for a future interactive mode |

---

## 2. Components

```
sdd (Go, single binary)
├── core/       model: Feature, Change, Section{kind}, Chain, Link, Step
│               parsers: feature registry, tasks.md, chain.md, report.md
│               resolver: state, readiness (true/false/null), groomed
├── lint/       artifact format validation
├── vcs/        worktrees, hidden refs, synthetic snapshots (write-tree/commit-tree),
│               rollback, claim through origin
├── agents/     codex | pi | omp adapters: readiness checks and separate launches
├── guard/      `sdd guard --run|--interactive`: tool-call JSON on stdin → allow|deny|ask
├── checks/     runs checks.fast / checks.full, stores results in .sdd/runs
├── gate/       pending gates, comments, accept | refine{doc,code,both} | rollback
├── stepwork/   runs one step, selects the next section, runs fast and full checks
├── review/     three perspectives, each with a configurable reviewer
├── assignment/ embedded assignment and refinement templates
├── serve/      JSON-RPC over stdio for thin clients, `watch`
└── install/    `sdd init`: embedded skills, guard adapters, `openspec init`
```

**Invariant:** decisions are based on artifacts, not on the agent's response. After each
run, the binary rereads `tasks.md`, the diff, and the check results itself.

### Checking agent actions

| Agent | Mechanism used during a run |
| --- | --- |
| Codex | `PreToolUse` handler approved through `/hooks` and verified at startup |
| pi 0.84 | `-e <ext.ts>`, `tool_call` event → `{ block: true, reason }` |
| omp 18.2 | `-e <ext.ts>`, with separate mappings for shell and file tool events |

All agents follow the same rules. Each adapter translates events and decisions between
its agent's format and `sdd guard`.

---

## 3. Artifacts

```
openspec/                               unchanged
openspec/changes/<change>/report.md     append-only report with a notice at the top
features/<feature>/
  context.md                            purpose, audience, and feature-level decisions
  tasks.md                              subtask registry
  chains/<chain>.md                     links, transitions, Claim, Block, Log
sdd.yaml                                project config (no machine-specific paths)
.sdd/                                   local state; its own ignore rule keeps it out of Git: wt/, gates/, runs/
~/.config/sdd/                          machine settings
```

The report notice starts with `> Это отчёт, а не задание` ("This is a report, not an
assignment"). A registry entry takes the form `- [ ] <change> - <intent> deps: <changes|none>`.
Whoever starts the change is responsible for delivering the product task.

### Supported `tasks.md` sections for a change

| Heading | kind | Who handles it | Counts toward readiness | Gated step |
| --- | --- | --- | --- | --- |
| `## N. <free name>` | impl | Agent | Yes | Yes — one step per section |
| `## Review` | review | Agent | Yes | Yes |
| `## Acceptance fixes` | fixes | Agent | Yes | Yes |
| `## Acceptance` | acceptance | Human | No | — |
| `## Open questions` | questions | Human decides | No | — |
| `## Manual` | manual | Human executes | No | — |

- A change is ready when `impl`, `review`, and `fixes` are complete **and** `checks.full`
  passes on the current tree. An unrecognized section with open items, an empty `tasks.md`,
  or stale check results yield `null` with a reason.
- When created, `## Acceptance fixes` gets a final item, "Re-run review on fixes".
- The parser ignores the contents of fenced blocks.
- The fingerprint of each section body is stored in `.sdd/` so edits made after completion
  can be detected.
- Machine-readable fields accept only a fixed set of values. Explanations go **after** the
  token: `Mode: autonomous|interactive`, `Claim: free|active|done`, `Block: none (…)`,
  and the link verdict `ready|not-ready`.

---

## 4. Checks

```yaml
checks:
  fast:            # after each step, before the gate
    - { name: lint,  run: "golangci-lint run ./..." }
    - { name: unit,  run: "go test ./... -short" }
  full:            # change readiness and link verdict
    - { name: test,  run: "go test ./...", timeout: 15m }
```

- Before milestone 5, check suites are run manually via `sdd check fast|full`;
  `step finish` does not run `fast`. The latest result is stored in the main worktree
  at `.sdd/runs/checks/<tree>/<suite>.yaml` (command, exit code, output tail, and tree SHA).
  The planned runner will store run phases separately in `.sdd/runs/<id>.yaml`.
- Milestone 5 calls for the binary to run `fast` in the worktree after the agent exits.
- If `fast` fails, the agent gets one attempt to fix the issue within the step. The gate
  then shows the actual check status.
- Accepting a step with failing checks requires a reason, recorded as a deviation in
  `report.md`.
- `sdd init` suggests commands based on the project's stack (Makefile, go.mod, package.json,
  pyproject).

---

## 5. Workflows

**Step** (`sdd step run <change> <step> --agent …`): check the preconditions, then prepare
an isolated worktree and a `pre` snapshot. After the agent exits, run the fast checks and
allow at most one fix attempt. Save the `post` snapshot and hand the result to a human for
acceptance. Record the phases and outcome in `.sdd/runs/<id>.yaml`.

At the gate:

- `accept` records the decision in `report.md`.
- `refine doc|code|both` starts a new run from `pre` with the comments and check output
  as input.
- `rollback` removes what the step created, restores what it changed from `pre`, and
  unchecks the section's checkboxes.

Checked boxes with an empty diff are an error and do not create a gate.

**Change** (`sdd apply <change> --agent …`): run the next section assigned to the agent,
one section per invocation. After all started steps have been accepted and all agent work
is complete, the command runs the project's full check suite against the resulting tree,
including the report.

**Chain** (`sdd chain run <chain>`): run preflight checks. All links must be groomed,
`Mode: autonomous` must be set, there must be no `Open questions`, handoffs must be
documented, guard `--run` must return `allow`, and settings must not contain `ask` or
`deny` for Git. Then claim the chain and create its worktree from the `Base` in the chain
file. For each link: apply without gates, review, run `checks.full`, and use the artifacts
to determine the verdict. If `ready`, commit the link, add a `Log` entry, and pass the
previous links' `report.md` files to the next link. Otherwise, record `Block` and stop.
Create one gate per link after the run; rolling back a link also rolls back the links
that follow it.

---

## 6. Protocol and DeepSeek Harness panel

- `sdd serve --stdio` serves one project using JSON-RPC 2.0 with LSP-style
  `Content-Length` framing and no network port. The CLI and protocol share the same
  `sdd` operations.
- `sdd watch` and `serve` observe persisted state, including writes from another CLI
  process. `state/changed`, `run/progress`, and `gate/pending` tell the client to reread
  state. On a new connection, the client reads state from disk rather than replaying
  the event history.
- The gate is stored on disk (`.sdd/gates/<change>/<step>/gate.yaml`) so it survives
  client shutdown. The panel sends `attempt` and `post`; `sdd` checks them under a lock
  before applying the decision. On conflict, the panel refreshes the gate without
  retrying the decision automatically.
- Attempt comments are stored in `.sdd/gates/<change>/<step>/comments.yaml`.
- DSH panel → Host plugin → `sdd serve --stdio`. The panel shows features, changes,
  sections with separate counts for agent and human tasks, chains, and gates. State,
  checks, and decisions stay in `sdd`.
- Running `dsh headless` from `sdd` is a possible separate agent integration. Neither
  the protocol nor the panel requires it.

---

## 7. Errors

- If the state cannot be determined, return `null` with a reason and do not start the
  runner.
- If Git state is uncertain (`ls-remote` fails or `origin/<chain>:<file>` cannot be
  read), do not claim the work or fall back to the local copy.
- If the agent times out, take a `post` snapshot of the current state, mark the step
  as `interrupted`, and flag the gate.
- If `sdd` is interrupted, use the run phase saved in `.sdd/runs/<id>.yaml` to recover
  with `sdd resume`.
- Fixed exit codes: `NO_ROOT`, `LINT`, `PREFLIGHT`, `CLAIM_LOST`, `CHAIN_BLOCKED`,
  `GATE_PENDING`, …

## 8. Testing

- Unit tests for parsers, readiness, supported section headings, and the guard's Git
  parsing, plus regression cases from FDD.
- Git fixtures in temporary repositories for snapshots, rollback, worktrees, and
  claims through a bare `origin`.
- `sdd-fake-agent`: a scriptable agent for end-to-end tests of the runner, chains, and
  gates without an LLM.
- Adapter contract tests that exercise each agent's guard shim with representative
  tool-call JSON.
- The core must be able to parse the formats from the embedded skills.
- Contract tests for the `serve` protocol; tests for the DeepSeek Harness panel use
  recorded sessions.
- Reserve live-agent end-to-end tests for nightly runs, outside required CI checks.

---

## 9. OpenSpec change milestones

| # | Change | Scope | Depends on |
| --- | --- | --- | --- |
| 1 | `core-model` | Go module, CLI skeleton, model, parsers, resolver, `sdd status --json`, exit codes | — |
| 2 | `lint` | `sdd lint` | 1 |
| 3 | `snapshots-gate` | Worktrees, refs, rollback, gates on disk, comments | 1 |
| 4 | `checks` | `checks.fast/full`, `.sdd/runs`, readiness based on check results | 1, 3 |
| 5 | `agent-adapters-guard` | Codex, pi, oh-my-pi, agent action checks, assignments, `step run`, `apply`, `run show` | 3, 4 |
| 6 | `review` | Three review perspectives, configurable reviewers | 5 |
| 7 | `feature-level` | Feature registry, grooming skills, `report.md` | 1, 5 |
| 8 | `chains` | Chains, claiming work, `chain run`, resume | 5, 6, 7 |
| 9 | `serve-protocol` | `sdd serve --stdio`, `sdd watch`, acceptance with an attempt version check | 3, 4, 5, 7, 8 |
| 10 | `dsh-panel` | DeepSeek Harness panel and gate | 9 |
| 11 | `install` | `sdd init`, distribution (brew, releases) | 5, 7 |
