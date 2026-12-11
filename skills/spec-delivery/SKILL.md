---
name: spec-delivery
description: >-
  Use the Spec Delivery CLI (sdd) in an OpenSpec project. Use when someone asks
  what is ready to work on, how to prepare a feature or change, whether an sdd
  step awaits acceptance, how to run a specific step, or what happened to an
  interrupted sdd launch, even if they do not say "Spec Delivery". Do not use
  for unrelated OpenSpec work, generic Git or CI troubleshooting, or plugin installation.
---

# Spec Delivery CLI

## Confirm the target

Run `sdd version`. If `sdd` is unavailable, report the missing executable and stop.
Confirm which OpenSpec project the user means; ask for its path if ambiguous. Use
`--root <root>` for project reads and execution when targeting a different project
from the working directory. Confirm the root with `sdd status --root <root> --json`
before running work. This avoids targeting the wrong project when names overlap.
Stop and report if the project cannot be read.

## Read or prepare

- For readiness, use `sdd status --json`; report `ready` and `readyReason`. Treat
  `null` as unknown, not as ready or blocked. To diagnose artifact issues, use
  `sdd lint --strict`.
- For feature scope and dependencies, use `sdd feature status <feature> --json`.
  For the exact artifact format, read `sdd feature guide feature` or
  `sdd feature guide change` before proposing edits. A checked registry row or
  `groomed: true` does not establish step acceptance.
- For a step decision, use `sdd gate show <change> <step> --json`. Report its state,
  attempt, and recorded checks. For a saved execution with an ID, use
  `sdd run show <id> --json`. The CLI has no `sdd run list`; `run/list` is a stdio RPC.

## Run once and stop at the gate

For an explicit request to execute, confirm the root, change, step, and agent. Run
`sdd step run <change> <step> --agent <agent> --root <root> --json` once. For a status
request, use the read commands instead. Leave acceptance, refinement, and rollback
as human decisions; they change or discard work and are not implied by a run request.

- Exit `16` with a run record: use its change and step to read the gate. Report
  that the run awaits a human decision. Do not start the next step.
- Exit `16` without a run record: inspect `sdd gate list <change> --json` in the
  confirmed project. Report the existing pending gate as the blocker, not as a
  result of the requested launch. If the gate cannot be identified, report that.
- Exit `18`: report an execution failure and check whether a gate is pending.
  The failed run can still leave changes for review.
- Exit `19`: report an interruption or timeout and check whether a gate is pending.
  An interrupted run can also leave changes for review.
- Lost response: inspect `sdd gate list --json` in the confirmed project. If you
  know the run ID, read that run; link a gate to it only when change, step,
  `attempt`, and `post` match. Without a verified run ID, report the launch outcome
  as unknown and describe observed gates separately. Do not rerun; missing records
  do not prove that execution never started.
