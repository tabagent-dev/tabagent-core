# ADR-0002: Structured Error Contract and Capability Declarations

- **Status**: Accepted
- **Date**: 2026-12-27

## Context

When integrating multiple heterogeneous AI Coding Agents, silent degradation is one of the most harmful failure modes:

- Treating an unsupported operation as a no-op hides broken assumptions from callers.
- Downgrading an approval decision (such as mapping "always allow" to single-use "allow") violates user expectations.
- Swallowing underlying transport or process exit errors makes production debugging impossible.
- Synthesizing a fake "completed" terminal turn state when a stream disconnects corrupts downstream state machines.

## Decision

1. **Lossless Structured Errors (`*core.Error`)**:
   - Every failure returned across the driver boundary is wrapped in `*core.Error` with a stable `ErrorKind` (`KindNativeRejection`, `KindNativeFailure`, `KindTimeout`, `KindUnavailable`, `KindInternal`), `Operation`, `Driver`, optional `Written` boundary flag, and `Cause`.
   - `*core.Error` implements `Unwrap() error` and `Is(error) bool` so callers can reliably use `errors.Is` (matching both `ErrorKind` and sentinel errors) and `errors.As` while preserving the full `%w` cause chain.
2. **Explicit Unsupported Semantics**:
   - Unsupported mandatory or optional capabilities MUST return a `*core.Error` with `Kind: core.KindNativeRejection` wrapping `core.ErrUnsupported`.
   - Drivers MUST NEVER silently ignore unsupported parameters, downgrade approval scopes, or invent synthetic terminal events.
3. **Truthful Capability Declarations**:
   - Every `core.Driver` exposes `Declaration() core.CapabilityDeclaration`, reporting the driver name, runtime version (when detected), and declared `core.Feature` flags.
   - Optional ports in `port` are paired with explicit capability flags and helper probes so wrappers never falsely advertise unsupported inner behavior.

## Consequences

- **Positive**: Callers write uniform retry, fallback, and UX handling across all drivers; conformance tests mechanically verify error wrapping and `ErrUnsupported` behavior.
- **Negative**: Drivers must explicitly validate requested options and map native error payloads carefully rather than returning raw strings.
