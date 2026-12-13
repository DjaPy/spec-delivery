# Changelog

User-visible changes to Spec Delivery are recorded here.

## [0.1.0-rc.2] - 2026-12-13

### Added

- **Project scope.** Root and nested OpenSpec projects get separate gates, runs, checks, Git refs, and worktrees. Step snapshots still cover the entire Git worktree. The new format does not adopt or remove state from the earlier RC.

### Changed

- **Local client protocol.** `sdd serve --stdio` uses JSON-RPC 2.0 with SDD protocol v2 for project data, runs, and versioned gate decisions. `project/context` confirms the connection's project scope. `sdd watch` reports changes; clients reread saved state instead of replaying a write that might already have succeeded.

### Known limitations

- The prerelease targets macOS and Linux. Windows is not supported in this build.
- The panel was tested with DeepSeek Harness `0.2.2-rc.5` and requires a separately installed `sdd` with stdio protocol v2. Launching steps and submitting decisions require session write access to the project's state and worktree, which can be outside a nested OpenSpec root.

## [0.1.0-rc.1] - 2026-12-12

### Added

- **OpenSpec status and validation.** Inspect change readiness and its reasons with `sdd status`, validate artifacts with `sdd lint --strict`, and run configured fast or full project checks with `sdd check`.
- **Steps and acceptance.** Run a step in a separate Git worktree with Codex, pi, or oh-my-pi. `sdd apply` selects the next step and stops at the gate. Saved snapshots, check results, and run records let a person inspect the work before accepting it, requesting revisions, or rolling it back.
- **Independent reviews.** Run separate specification, code, and test reviews against the same snapshot. Keep the findings with the run and repeat the reviews after fixes.
- **Features and change chains.** Group changes into feature registries with dependencies and acceptance summaries. Run ordered chains, inspect saved progress, and resume stopped runs from the CLI.
- **Local client protocol.** `sdd serve --stdio` exposes JSON-RPC v1 for project data, runs, and versioned gate decisions. `sdd watch` reports changes; clients reread saved state instead of replaying a write that might already have succeeded.
- **DeepSeek Harness panel.** The separately installed **Spec-driven development** module displays features, standalone changes, steps, gates, and saved chains. It launches steps and submits decisions against the displayed gate version; starting or resuming chains stays in the CLI.
- **Optional CLI skill.** The `spec-delivery` skill explains how to inspect readiness, prepare changes, and stop for human acceptance. It is installed separately from `sdd`.

### Changed

- The project is now **Spec Delivery**. Its GitHub repository and Go module use `github.com/djapy/spec-delivery`; the executable is still `sdd`.

### Known limitations

- The prerelease targets macOS and Linux. Windows is not supported in this build.
- The panel was tested with DeepSeek Harness `0.2.2-rc.5`. Reading gates and runs, launching steps, and submitting decisions require matching OpenSpec and Git roots.
