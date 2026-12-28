# Contributing to tabagent-core

Thank you for your interest in contributing to `tabagent-core`!

## Development Principles

- **Verification-Driven Engineering**: Every behavioral change must ship with deterministic tests. Bug fixes should include a regression test that fails without the fix.
- **Strict Layering**: `core` and `port` depend only on the Go standard library. Drivers live in `driver/<name>` and must never import one another.
- **Honest Failure Modes**: Never silently ignore unsupported features, downgrade approval decisions, or fabricate terminal turn states. Return structured `*core.Error` values wrapping `core.ErrUnsupported` when an operation is unavailable.
- **English-Only Codebase**: All source code, comments, tests, scripts, ADRs, commit messages, and pull requests must be written in English. Multilingual content is strictly limited to the root localized README files (`README.*.md`).

## Local Quality Gates

Before opening a pull request, run the full local verification suite:

```bash
make check
```

Individual targets are also available:

```bash
make lint           # golangci-lint, go vet, and cyclomatic complexity
make check-arch     # Verify one-way package dependency boundaries
make check-hygiene  # Verify open-source hygiene, English-only rules, and 8-README sync
make test-race      # Run all tests with -race
make build-matrix   # Verify linux, darwin, and windows builds
```

## Adding a New Driver

1. Create a dedicated package under `driver/<name>` and put wire-level protocol parsing under `internal/transport/<family>`.
2. Implement the mandatory `core.Driver` interface and only the `port.*` optional interfaces genuinely supported by the upstream runtime.
3. Build an offline deterministic protocol stub and wire your driver into `conformance.RunDriverSuite(t, factory)` so it passes every contract invariant:
   - Session creation, resume, and streaming delta ordering
   - Approval allow/deny/always boundary checks and dynamic question handling
   - Turn cancellation with zero leaked goroutines or child processes
   - Malformed protocol frame and unexpected process crash fault injection
4. Update the capability support matrix across all 8 README files (`README.md` and `README.*.md`) and run `make check`.

## Pull Request Workflow

1. Create a focused feature branch from `main` (keep PRs small and reviewable).
2. Use clear English Conventional Commit messages (e.g., `feat(core): ...`, `fix(process): ...`, `test(conformance): ...`).
3. Ensure all GitHub Actions checks are green before requesting review.
4. Never commit credentials, API keys, local absolute paths, real user transcripts, or third-party proprietary CLI binaries.
