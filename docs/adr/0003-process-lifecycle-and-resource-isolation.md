# ADR-0003: Process Lifecycle Management and Resource Isolation

- **Status**: Accepted
- **Date**: 2026-12-27

## Context

AI Coding Agent CLIs frequently spawn child tool processes (shells, build tools, language servers, test runners). Naively starting an `exec.CommandContext` process and killing only the direct PID on timeout or cancellation leaves orphan grandchild processes running in the background, leaks file descriptors, and causes hung goroutines during shutdown.

At the same time, a driver MUST ONLY terminate processes it owns and MUST NEVER kill unrelated host processes or external user sessions.

## Decision

We centralize subprocess lifecycle management in `runtime/process`:

1. **Process-Group Ownership**:
   - On Unix platforms, managed child processes are launched in their own process group (`Setpgid: true`) so graceful termination (`SIGTERM` followed by a bounded grace window and `SIGKILL` escalation) reclaims the entire owned process tree.
   - On Windows, child process teardown uses platform-appropriate termination helpers while maintaining cross-platform compilation cleanly via build tags.
2. **Context Propagation & Graceful Teardown**:
   - Context cancellation triggers deterministic graceful shutdown and closes all associated I/O pipes before returning.
   - Unexpected exits capture structured exit status and bounded stderr diagnostics for crash attribution without unbounded memory growth.
3. **Bounded Pools & Idle Reclamation**:
   - Reusable process pools enforce explicit concurrency caps and idle timeouts so inactive worker processes are reclaimed automatically and deterministically on `Close`.
4. **Zero-Leak Verification**:
   - Both `runtime/process` unit tests and the `conformance` suite verify under `go test -race` that cancelled turns and closed drivers leave zero leaked goroutines and zero surviving owned child processes.

## Consequences

- **Positive**: Predictable resource bounds in long-running services and short-lived CLIs; uniform crash diagnostics across all drivers.
- **Negative**: Platform-specific build files are required for Unix and Windows process-group semantics and must be verified via cross-compilation in CI.
