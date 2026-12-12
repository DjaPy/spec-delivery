# Spec Delivery architecture

This document describes the current implementation. See the [design document](design.md)
for goals, milestone dependencies, and installation plans, and the [README](../README.md)
for CLI workflows and public contracts.

## System context and boundaries

OpenSpec creates change artifacts. Feature briefs and registries live separately under
`features/`. `sdd` reads both and coordinates execution: it selects a section, runs an
agent in a separate Git worktree, and saves snapshots and check results. A human decides
whether to accept the result, send it back for refinement, or roll it back. They can make
that decision through the CLI or the Spec-driven development module in DeepSeek Harness
(DSH).

```mermaid
flowchart LR
  Human["Developer"] --> OpenSpec["OpenSpec CLI"]
  OpenSpec --> Docs["Artifacts under openspec/"]
  Human --> Features["Briefs and registries under features/"]
  Human --> CLI["sdd commands"]
  Human --> UI["DSH panel"]
  UI -->|"Typert Remote"| Host["DSH Host plugin"]
  Host -->|"JSON-RPC v2 over stdio"| Serve["sdd serve"]
  CLI --> Ops["Shared sdd operations"]
  Serve --> Ops
  Ops --> Docs
  Ops --> Features
  Ops --> Git["Git: worktrees, snapshots, and refs"]
  Ops --> State[".sdd/: gates, checks, and runs"]
  Ops --> Agent["Codex, pi, or oh-my-pi"]
  Ops --> Checks["Checks from sdd.yaml"]
```

### Project storage

| Location | Contents |
| --- | --- |
| `openspec/changes/`, `openspec/changes/archive/` | Change documents and reports on accepted steps |
| `features/<name>/` | Feature brief, change registry with dependencies, and chain plans |
| `sdd.yaml` | Fast and full check commands and reviewer configuration |
| `.sdd/projects-v2/<key>/{wt,gates,runs}/` | Worktrees, gate attempts and comments, and run and check records in the main Git worktree |
| `refs/sdd-v2/projects/<key>/*` | Snapshots and internal Git refs; taking a snapshot does not move the change branch |

Closing the panel does not affect stored state. The canonical relative OpenSpec
project path in Git determines `<key>`, including `.` for a root project. The
project scope is shared across checkouts of that repository, isolates commands and
records but does not narrow a snapshot to the project directory.

## `sdd` components

| Package | Responsibility |
| --- | --- |
| `cmd/sdd`, `internal/cli`, `internal/cliout` | Entry point, commands, exit codes, text output, and JSON schemas |
| `internal/ops` | Operations shared by the CLI and server: reading state, running work, and accepting results |
| `internal/serve`, `internal/serve/wire` | JSON-RPC v2 methods, connection-bound project scope, `Content-Length` framing, errors, and notifications |
| `internal/observe` | Monitoring artifacts, worktrees, and saved state for `serve` and `watch` |
| `internal/project`, `internal/mdscan`, `internal/tasksmd`, `internal/model`, `internal/change` | Safe project reads, shared Markdown parsing, and the readiness model and calculation |
| `internal/lint`, `internal/feature` | Artifact validation and feature views covering dependencies and acceptance |
| `internal/stepwork`, `internal/gate` | Step execution and `apply`; attempts, snapshots, comments, and decisions |
| `internal/checks`, `internal/review` | Checks tied to a specific Git tree and three independent reviews of one snapshot |
| `internal/agents`, `internal/guard`, `internal/execgroup` | Agent adapters, policies for agent actions, and process group shutdown |
| `internal/chains`, `internal/vcs` | Chain execution and resumption, and Git operations |

`mdscan` provides one Markdown parser for readiness and artifact validation. `cliout`
formats output; it does not decide readiness or execution rules. The CLI and the server
share implementations rather than maintaining separate versions of the same operation.

## Workflows

### Feature

`feature status` connects `context.md` and the registry in `features/<name>/` to active
or archived change documents. An active change can be read from its associated worktree.
Grooming (`groomed`) and readiness (`ready`) answer different questions. A manually
checked registry row does not accept a step. Acceptance data comes from `report.md`.

### Step and acceptance

```mermaid
flowchart LR
  Plan["Section in tasks.md"] --> Pre["Worktree and pre snapshot"]
  Pre --> Run["Agent or manual work"]
  Run --> Result["Post snapshot and gate"]
  Result --> Human["Human decision"]
  Human -->|"Accept"| Report["Entry in report.md"]
  Human -->|"Refine or roll back"| Restore["Restore the pre snapshot"]
```

`step run` executes the selected section. `apply` selects the next agent section or
checks the change's readiness. An automated run executes fast checks. The `Review`
section runs three reviews of the same snapshot. Once the change's work has been
accepted, `apply` runs the full check suite on the resulting tree. Neither a successful
step nor a passing check accepts a gate on its own.

### Change chain

A chain validates the plan and registry against the `Base` commit. Each run uses a
separate Git worktree, with changes executed in order. After full checks pass, the chain
saves a commit and continues to the next change. If it stops, the reason and position
are saved for `sdd resume`. Decisions for individual changes are separate from chain
execution. The panel displays the saved graph; chain controls remain in the CLI.

## DSH panel and protocol

- **Client** displays the Feature → Change → Step → Gate workflow and saved runs.
  Standalone changes are accessible from the project overview. The Client does not
  calculate check results or infer acceptance from a checkbox or a commit.
- **Host** starts `sdd serve --stdio` under the selected session's access policy. A change
  of working directory or access mode changes the connection generation. The Host checks
  write access: it requires the owner's browser connection and a mode that permits
  writes. A browser connection alone does not prove that someone clicked the button.
- **Server** checks the protocol version and applies the same rules as the CLI. A gate
  decision targets the exact `attempt` and `post` for the selected step. Notifications
  mean “read state again,” not “repeat the request.” If the connection drops after a
  write is sent, its outcome may be unknown. Writes are not retried automatically.

In v2, `initialize` reports the OpenSpec root without waiting for Git or the observer.
`project/context` establishes the project scope separately. The Host checks the
connection's `scopeId` in state responses and notifications and supplies it on writes.
The server matches that token against its own bound workspace and checks the gate
version under that workspace's lock. The OpenSpec and Git roots need not match. If
scope cannot be established, the panel still shows briefs and changes but hides gates
and runs. Even with a valid scope, a write cannot extend the session sandbox.

## Status and plans

- The [stdio protocol](../openspec/specs/serve-protocol/spec.md) and the
  [DSH panel](../openspec/specs/dsh-panel/spec.md) have been implemented. The owner
  confirmed acceptance for both [serve-protocol](../openspec/changes/archive/2026-12-11-serve-protocol/tasks.md#acceptance)
  and [dsh-panel](../openspec/changes/archive/2026-12-11-dsh-panel/tasks.md#acceptance).
  The [project scope change](../openspec/changes/monorepo-project-scope/design.md)
  describes the v2 transition and tracks its separate acceptance.
- `sdd init` and automatic installation of skills and adapters remain part of the
  [installation milestone](design.md#9-openspec-change-milestones). Packaging a prerelease
  manually does not complete that milestone.
