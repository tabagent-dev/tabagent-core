# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Fixed
- Classify explicit native settings update rejections (`*jsonrpc.RPCError` and `*pirpc.CommandError`) as `core.KindNativeRejection` across `driver/claude`, `driver/codex`, `driver/grok`, and `driver/pi`, while preserving underlying cause chains and keeping transport/process faults classified as `core.KindNativeFailure`.

### Added
- Deterministic offline settings passthrough and native-rejection contract tests covering all 7 drivers (`driver/claude`, `driver/codex`, `driver/opencode`, `driver/grok`, `driver/cursor`, `driver/antigravity`, and `driver/pi`).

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
