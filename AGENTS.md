# AGENTS.md

Guidelines for working on **Spec Delivery**. The executable is `sdd`, and the Go module
is `github.com/djapy/spec-delivery`. See the [README](README.md) for usage, the
[architecture guide](docs/architecture.md) for the implementation, and the
[design document](docs/design.md) for the rationale and milestones.

## Language

These repository guides are in English. Keep OpenSpec artifacts, CLI messages, and
user-facing replies in Russian unless the user requests another language. Preserve
machine-readable tokens such as `tasks.md` section headings, reason codes, lint rule
IDs, exit-code names, and OpenSpec keywords.

## Workflow

- Work through an OpenSpec change under `openspec/changes/<name>/`. Use `openspec`
  to scaffold artifacts, and verify them with `openspec validate <name> --strict`.
- Use only the supported headings in `tasks.md`: `## <N>. <title>`, `## Review`,
  `## Acceptance fixes`, `## Acceptance`, `## Open questions`, and `## Manual`.
- Follow the task as written, including counts. A review from three perspectives
  requires three independent reviewers, not one pass. Record findings before fixing them.
- Check a task off only after verifying it. Leave `## Acceptance`, `## Open questions`,
  and `## Manual` to the person responsible for them.
- Do not add tasks to `tasks.md` or archive a change unless the user asks.
- The user makes commits. Do not stage files, create commits or tags, push changes,
  or publish releases without separate authorization.

## Builds and checks

Run Go commands through `make`. The `go` in `PATH` may be a different version;
the `Makefile` resolves the toolchain and `GOROOT`.

```sh
make build
make test PKG=./internal/lint/... TESTFLAGS='-run TestName'
make lint                 # go vet and golangci-lint; no fixes
make lint-specs           # sdd lint --strict on repository artifacts
make check-dependencies   # checks go.mod and go.sum without changing them
make fmt                  # formats source files in place
```

Run `make test lint` after each batch of Go changes before presenting it. During
implementation, use `PKG` and `TESTFLAGS` to run focused tests.

Checks do not modify tracked source files or OpenSpec artifacts. Build and coverage
outputs go to ignored paths. Before handing off Go changes, run
`make test lint lint-specs check-dependencies`. For artifact changes, run
`openspec validate <name> --strict` and `make lint-specs`. Compare `git status` before
and after to make sure the checks did not introduce changes.

For panel changes, use the [plugin tests](plugins/dsh-panel/README.md#проверка-без-установки-в-рабочий-профиль)
and [test cases](plugins/dsh-panel/TEST-CASES.md). Run live checks only in an authorized
test profile with a separate fixture. Leave human acceptance (A1) to the user.

## Code map

| Location | Responsibility |
| --- | --- |
| `cmd/sdd`, `internal/cli`, `internal/cliout` | Entry point, CLI commands, text output, and JSON schemas |
| `internal/ops`, `internal/serve`, `internal/serve/wire`, `internal/observe` | Shared operations, stdio framing, and observation for `serve` and `watch` |
| `internal/project`, `internal/mdscan`, `internal/tasksmd`, `internal/model`, `internal/change`, `internal/lint` | Safe reads, shared Markdown parsing, readiness, and artifact validation |
| `internal/feature`, `internal/chains` | Feature registries and grooming, and sequences of changes |
| `internal/stepwork`, `internal/gate`, `internal/checks`, `internal/vcs` | Steps, snapshots, gates, reports, checks tied to a Git tree, and Git operations |
| `internal/agents`, `internal/guard`, `internal/review`, `internal/execgroup` | Agent and reviewer execution, action restrictions, and process lifecycle |
| `plugins/dsh-panel` | Host and Client source for the Spec-driven development module in DSH |

Do not add a second Markdown parser. `lint` and the readiness resolver must see the
same artifacts. Add artifact validation rules to `internal/lint`, not to individual
commands.

Exit codes, JSON schemas, reason codes, lint rule IDs, and stdio methods and errors
are public contracts. Update the relevant specification, user documentation, and
tests when changing them. The panel does not duplicate `sdd` rules or replay a write
whose outcome is unknown.

## Code conventions

- Before adding signal handling, lifecycle management, or a library wrapper, check
  the existing code, the change design, and the library API. Reuse existing mechanisms.
- Target the Go version in `go.mod` and prefer the standard library. The CLI uses
  cobra and fang, output uses lipgloss, and tests use testify.
- Comment why, not what. Do not comment every type or constant.
- Assign call results to variables before using them as map keys, indices, or parts
  of compound return expressions.
- Avoid pointers to primitive values. Model a three-state value with an enum and
  `MarshalJSON`.
- Return no more than two values. Use a struct if more are needed.
- Wrap errors with context (`fmt.Errorf("...: %w", err)`). Keep user-facing error
  messages in Russian and omit raw runtime error text.
- Write Cyrillic directly instead of using `\uXXXX` escapes.
- Use table-driven tests with data declared inside the test. Avoid package-level
  test constants and magic literals.
- Explain why a new helper is needed before adding it.
- Make targeted edits with an editor rather than bulk changes via `sed` or scripts.
