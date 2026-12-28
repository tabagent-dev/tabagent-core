# ADR-0004: Isolated Claude SDK Bridge and Ephemeral Docker Live Verification

- **Status**: Accepted
- **Date**: 2026-12-28

## Context

Two architectural questions arise when delivering all 7 drivers in `tabagent-core` v0.1:

1. **Claude Code runtime integration**: Unlike Codex (`app-server` JSON-RPC), OpenCode 2.x (local HTTP/SSE), Pi (native stdio RPC), and ACP-based agents (Grok, Cursor, Antigravity), Anthropic defines its stable programmatic control surface (bidirectional `canUseTool` approvals, dynamic user questions, session listing, and transcript reading) in `@anthropic-ai/claude-agent-sdk` running on Node.js (`>= 18.14.0`). Relying on undocumented CLI flags or internal local storage schemas would risk frequent breakage across upstream CLI releases.
2. **Safe live verification against real CLIs**: Offline protocol stubs validate contract invariants deterministically in CI, but real upstream CLIs evolve rapidly (authentication headers, nested JSON schemas, startup flags, streaming deltas). Live end-to-end verification must validate real wire compatibility without mutating host configurations, leaking credentials, or committing proprietary third-party binaries into the repository.

## Decision

1. **Package-Isolated Node.js Bridge (`driver/claude` + `internal/transport/claudebridge`)**:
   - `driver/claude` embeds a minimal, domain-neutral ESM bridge script (`bridge.mjs`) that speaks NDJSON JSON-RPC over stdio to the Go driver and delegates execution to `@anthropic-ai/claude-agent-sdk`.
   - The Node.js runtime prerequisite is strictly confined to `driver/claude` and explicitly declared in `CapabilityDeclaration.RuntimePrerequisites`. Callers that import any of the other 6 drivers remain 100% pure Go with zero Node.js dependency.
   - `driver/claude` supports a test bridge command override so offline `conformance` tests run deterministically in pure Go without requiring Node.js or network access.
2. **Ephemeral Docker Live Verification (`scripts/docker-verify/` + `tools/liveverify`)**:
   - Live verification runs inside disposable Linux containers (`docker run --rm`, supporting native `linux/arm64` and `linux/amd64`) using a shared `tools/liveverify` runner that exercises a 6-step loop per driver (startup/catalog, single-turn streaming, tool/approval interaction, mid-turn cancellation, cold history read, and zero-residue teardown).
   - Host credential files are mounted strictly read-only (`:ro`) and staged into an in-memory container `tmpfs` (`/run/creds`, mode `0600`) that disappears automatically on container exit.
   - Official Linux CLI binaries are downloaded on demand from upstream official distribution channels into ephemeral caches; proprietary third-party binaries are never committed to this repository.
   - Objective headless-container authentication limits (such as expired OIDC tokens requiring interactive login) are reported honestly with sanitized diagnostics rather than bypassed or fabricated.

## Consequences

- **Positive**: All 7 drivers achieve real-CLI wire fidelity while preserving zero Node.js dependency for pure-Go consumers and zero host side effects during live testing.
- **Negative**: Consumers enabling `driver/claude` must provision Node.js (`>= 18.14.0`) and `@anthropic-ai/claude-agent-sdk` at runtime; live Docker runs depend on upstream network access and valid user-supplied credentials.
