# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- Two new independent ACP driver packages bringing the SDK to 12 drivers:
  - `driver/goose` (`goose-acp`) implementing `core.Driver`, `port.SessionCatalog` (including native `_goose/unstable/session/rename`, `archive`, and `unarchive` extensions), `port.HistoryReader`, and `port.ModelAndSettings`, with missing-configuration authentication error classification.
  - `driver/mimo` (`mimo acp --pure`) implementing `core.Driver`, `port.SessionCatalog`, `port.HistoryReader`, and `port.ModelAndSettings`, featuring project directory validation, per-process explicit `session/set_model`, synthetic `<system-reminder>` replay filtering, and driver-scoped pure-Go read-only SQLite WAL terminal error recovery and cross-project session discovery.
- Reference CLI (`cmd/tabagent-core`), `tools/liveverify`, and ephemeral Docker isolated verification harness (`scripts/docker-verify/`) extended to all 12 drivers (`goose` and `mimo` added).
- Synchronized 8-language README driver matrices, architecture diagrams, and `NOTICE` updated to cover all 12 drivers.
- ACP transport helpers for `session/set_model`, custom extension RPC invocation, configurable replay update filters, and configurable replay drain timeouts.

### Changed
- Shared ACP `ReadHistory` paginates `session/list` lookups when resolving missing session working directories, and `driver/antigravity` raises its replay drain timeout to 20s for larger sessions.
- Verified `driver/opencode` compatibility against OpenCode `2.7.0`.

### Fixed
- Shared ACP update decoding now handles both object and array `content` payloads (supporting Kimi Code `2.12` tool update arrays) while preserving synthetic metadata.
- Shared ACP lifecycle clears pending permission requests on cancellation or close, enforces a bounded cancellation fallback, settles unfinished tool items before terminal turn events, and recognizes JSON-RPC `-32002` not-found errors as `core.ErrSessionNotFound`.
- `driver/codex` extends authentication-required classification to cover HTTP 401, `token_revoked`, `invalid_token`, and `auth required` rejections while preserving precedence and underlying `%w` cause chains.
- `driver/grok` aligns authentication-required classification and preserves underlying `*jsonrpc.RPCError` cause chains across lifecycle and port calls.
- `driver/claude` immediately closes stdin and cleans up the bridge subprocess on startup or bind failure while preserving the underlying error chain.
- Shared ACP update decoding now accepts snake_case `tool_call_id`, `arguments_delta`, and optional non-negative `tool_index` fields, and `driver/grok` maintains a bounded per-turn `tool_index` binding map so tool delta chunks omitting an explicit call ID retain their identity.
- Shared ACP content decoding now renders structured `type="diff"` content blocks (single-object and array payloads, camelCase or snake_case diff fields) into readable plain-text tool output while safely skipping malformed or oversized blocks without dropping sibling content.
- `driver/grok` `ReadHistory` now resolves and passes the required session working directory (`cwd`) to `_x.ai/session/updates`, collects streamed `_x.ai/session/updates/chunk` notifications into structured history turns, and preserves compatibility with direct `turns` responses and `session/load` fallback.

## [0.3.0] - 2026-12-29

### Added
- `core.ErrSessionArchived` sentinel error for distinguishing archived-session rejections from generic runtime failures while preserving the underlying `*jsonrpc.RPCError` cause chain.
- ACP transport decoding for `configOptions` returned by `session/new` and `session/load`, together with `session/set_config_option` and `session/set_mode` client methods.
- Pi RPC `abort_retry` client command and auto-retry lifecycle event fields (`willRetry`, `auto_retry_start`, `auto_retry_end`).

### Changed
- `driver/qwen` seeds unset session model and reasoning effort defaults from native ACP `configOptions` and applies changed values via `session/set_config_option` before starting a prompt turn, returning native rejections without emitting `EventTurnStarted` or mutating confirmed session settings.

### Fixed
- `driver/codex` classifies archived-session JSON-RPC `-32600` rejections (excluding `thread/unarchive`) as `core.KindNativeRejection` joined with `core.ErrSessionArchived` while keeping `-32603` internal failures classified as `core.KindNativeFailure` and preserving authentication and session-not-found precedence.
- `driver/pi` aborts active auto-retry loops before sending `abort` on `CancelTurn`, clears transient recoverable error markers when subsequent steps continue in history conversion, and preserves active or retrying turn state during `ReadHistory`.

## [0.2.0] - 2026-12-29

### Added
- Three new independent ACP driver packages (`driver/qwen`, `driver/kimi`, and `driver/minimax`) implementing `core.Driver`, `port.SessionCatalog`, `port.HistoryReader`, and `port.ModelAndSettings` with full `conformance`, settings passthrough, and authentication-required test suites.
- `core.KindAuthRequired` (`"auth_required"`) error kind and `core.ErrAuthenticationRequired` sentinel, with ACP authentication-required classification preserving underlying `*jsonrpc.RPCError` cause chains across start, session creation, prompt streaming, and settings updates.
- Reference CLI (`cmd/tabagent-core`), `tools/liveverify`, and ephemeral Docker isolated verification harness (`scripts/docker-verify/`) extended to all 10 drivers, upgrading the Docker Node.js runtime base to `node:22-bookworm-slim` for Node.js >= 22 CLI prerequisites.
- Deterministic offline settings passthrough and native-rejection contract tests covering all 7 existing drivers (`driver/claude`, `driver/codex`, `driver/opencode`, `driver/grok`, `driver/cursor`, `driver/antigravity`, and `driver/pi`).
- Synchronized 8-language README driver matrices and `NOTICE` updated to cover all 10 drivers.

### Changed
- Shared ACP driver respects declared `core.Feature` flags, rejecting `ApprovalAlways` and omitting approve-always prompt options when undeclared.

### Fixed
- Classify explicit native settings update rejections (`*jsonrpc.RPCError` and `*pirpc.CommandError`) as `core.KindNativeRejection` across `driver/claude`, `driver/codex`, `driver/grok`, and `driver/pi`, while preserving underlying cause chains and keeping transport/process faults classified as `core.KindNativeFailure`.

## [0.1.0] - 2026-12-28

### Added
- Tier 1 standard-library-only (`go 1.24+`) SDK contracts (`core`) and 7 domain-neutral optional capability ports (`port`) with declaration-aware probes and explicit `ErrUnsupported` semantics.
- Cross-platform (`unix`/`windows`) managed subprocess runtime (`runtime/process`) with process-group teardown, bounded stderr crash attribution, explicit env allowlisting, and bounded process pooling.
- Public conformance test suite (`conformance`) covering lifecycle, short-lived `Start` context survival, streaming ordering, strict `ApprovalAlways` non-downgrade, cancellation zero-leak assertions, and fault injection.
- All 7 independent driver packages and reusable internal wire transports:
  - `driver/codex` (`internal/transport/codexrpc`, JSON-RPC `app-server`)
  - `driver/opencode` (`internal/transport/opencodehttp`, OpenCode 2.x REST + SSE)
  - `driver/grok`, `driver/cursor`, `driver/antigravity` (shared `internal/transport/acp` + headless `port.UsageQuota` for Antigravity)
  - `driver/pi` (`internal/transport/pirpc`, native stdio RPC)
  - `driver/claude` (`internal/transport/claudebridge`, isolated embedded Node.js bridge around `@anthropic-ai/claude-agent-sdk`)
- Reference CLI (`cmd/tabagent-core`) supporting `drivers`, `models`, `chat`, `history`, and `usage`.
- Ephemeral Docker isolated live verification harness (`scripts/docker-verify/`, `tools/liveverify`) with read-only credential mounts into container `tmpfs` (`0600`).
- Verification-driven CI and local guardrails (`Makefile`, `.golangci.yml`, `tools/checkarch`, `tools/checkhygiene`, GitHub Actions across Go `1.24.x`, `1.26.x`, and `1.27.x` with `golangci-lint` `v2.16.0` and `govulncheck` on actively supported Go versions).
- Architecture Decision Records (`docs/adr/0001` through `docs/adr/0004`), community docs (`CONTRIBUTING.md`, `SECURITY.md`, `NOTICE`), and synchronized 8-language READMEs.
