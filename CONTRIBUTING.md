# Contributing to Loomarr

Thanks for your interest! This page covers the conventions and the PR process.

**Setup, the dev loop, testing and CI live in [`docs/contributing/`](docs/contributing/index.md)**.
They used to be restated here and in three other files, and the copies drifted apart. One home now:

- [Setup](docs/contributing/setup.md): toolchain versions and a clean-clone path that works
- [The dev loop](docs/contributing/dev-loop.md): both halves with live reload
- [Testing](docs/contributing/testing.md): the layers and what each proves
- [CI](docs/contributing/ci.md): jobs, path filters, and what's required
- [Commands](docs/reference/make.md): every `make` target (generated)
- [AI in this project](docs/contributing/ai.md): how it's built with coding agents, and what that
  expects of a contribution
- [Agent development](docs/agents/harness.md): shared sessions, claims, worktrees, and isolated runtimes

## Ground rules

- **The design docs are the single source of truth**: [`docs/design/`](docs/design/README.md),
  plus the `docs/design.md` sections not yet moved there. If a change needs to deviate, update the
  doc in the *same PR, before the code*. Doc and code must never disagree silently.
- **Gates are hard.** Never weaken, skip or stub a selected local or CI gate to make it pass — if a
  gate can't pass, the design or the code is wrong. Fix one of them.
- **New dependencies are fine when they genuinely help** — add a row to
  [`docs/design/dependencies.md`](docs/design/dependencies.md) in the same PR with a one-line rationale. Prefer something already in the tree, and a focused
  library over a framework.
- **Generated files are never hand-edited.** See [codegen](docs/contributing/codegen.md). Migrations are
  forward-only: add a new one, never edit an applied one.
- **All application code is Go.** The exceptions are the frontend (compiles to embedded static
  assets), the vendored binaries invoked via `exec`, and build tooling that doesn't ship.
- **When a PR retires a capability, add its identifier to `scripts/check-retired.sh`** in the
  same PR. The household pages (`docs/get-started.md`, `docs/guides/`, `docs/explanation/`) ship inside the binary and is read as instructions — a retired setting
  still documented sends an operator to configure something nothing reads.

## Before you open a PR

Run the focused tests for each package and surface the change touches. CI selects affected evidence
through a fail-closed impact policy and is the gate: pull-request CI runs the fast checks, and the
merge queue runs the complete set, including `-race` and Postgres. `make verify
BASE=origin/main` reproduces that selection locally; use it to reproduce a CI failure or when CI is
unavailable. Run a specialized gate directly when the change needs that evidence:

| Change | Run |
| --- | --- |
| Go code | focused `go test -run TestName ./internal/<pkg>/` for each touched package |
| API surface | `make openapi-verify` |
| Settings | `make config-docs-verify` |
| Makefile / workflows | `make dev-docs-verify` and `make ci-lint` |
| Documentation | `make docs-lint` |
| Store | `make test-pg` (Docker) |
| Frontend | `make fe`, plus `make fe-visual` and `make e2e` for UI |

`make verify SCOPE=all` is the explicit complete-repository audit. Use it when deliberately auditing
the whole tree, changing gate/classifier machinery, or diagnosing a selection boundary—not for every
change.

⚠ Lint workflows with `make ci-lint`, not a bare `actionlint`. The target passes the pinned
ShellCheck; without one, actionlint silently skips the shell half and exits 0.

## Conventions

- **Commits:** conventional-commit style (`feat(api):`, `fix(store):`, `docs:`) with a body
  explaining the *why*.
- **Frontend:** folder-per-module, arrow functions, barrel exports, a story and a unit test per
  component. Request types are generated — never hand-written.
- **Tests never touch the network.** Extend `internal/testkit` rather than inventing a private
  mock.
- **Prove a new test works** by sabotaging the code and watching it go red. A test that has
  never failed may not be connected to anything.

## AI-assisted contributions

Welcome, and held to the same bar as everything else — much of this codebase was written that
way. You own the diff, you run the gates, and you check that the comments describe the code you
actually shipped rather than the approach you started with. Mention it in the PR body; it's
useful review context, not a mark against the change.

Details, and the specific failure modes this repo has learned to look for, are in
[AI in this project](docs/contributing/ai.md).

## Reporting bugs / proposing features

Open an issue using the templates. For anything security-sensitive, follow
[`SECURITY.md`](SECURITY.md) instead of filing a public issue.

By contributing, you agree that your contributions are licensed under the project's
[MIT License](LICENSE).
