# ADR-0001: Three-Tier Layered SDK Architecture

- **Status**: Accepted
- **Date**: 2026-12-27

## Context

Driving multiple AI Coding Agents from Go requires balancing two competing pressures:

1. **Ergonomic community adoption**: External Go developers want a minimal, dependency-light core API with predictable streaming, cancellation, and error semantics.
2. **Deep protocol diversity**: Upstream agents use fundamentally different transports (stdio JSON-RPC, local HTTP/SSE servers, ACP, native stdio RPC, and isolated SDK bridges) and expose uneven feature sets.

Coupling product-specific workflows or driver internals into a single monolithic interface creates high cognitive overhead, prevents selective imports, and causes every upstream protocol change to ripple across callers.

## Decision

We organize `tabagent-core` into three strictly layered tiers with mechanically enforced one-way dependencies:

1. **Tier 1 — Public Contracts (`core` and `port`)**:
   - `core` defines the mandatory, minimal SDK surface: `Driver`, `Session`, `Stream`, unified `Event` types, approval and question responses, capability declarations, and structured errors.
   - `port` defines optional, domain-neutral capability interfaces (`SessionCatalog`, `HistoryReader`, `ModelAndSettings`, `SessionOperations`, `Observability`, `UsageQuota`, `ExtensionHook`) discovered via explicit interface assertion plus capability declaration checks.
   - Both packages depend strictly on the Go standard library (`go 1.24+`).
2. **Tier 2 — Managed Runtime & Internal Transports (`runtime/process` and `internal/transport/*`)**:
   - `runtime/process` provides reusable subprocess lifecycle management, process-group isolation, cancellation propagation, idle/pool reclamation, and crash attribution.
   - `internal/transport/*` isolates raw wire protocols per transport family so wire details stay out of the exported API surface.
3. **Tier 3 — Independent Drivers, Conformance Suite, and CLI (`driver/*`, `conformance`, `cmd/tabagent-core`)**:
   - Each agent driver lives in its own package (`driver/<name>`) so callers import only the drivers they need and avoid unrelated runtime prerequisites (for example, Node.js is only required if importing `driver/claude`).
   - Drivers may import `core`, `port`, `runtime/process`, and `internal/transport/*`, but must never import one another.
   - `conformance` is a public test suite that validates any `core.Driver` implementation against the contract.

## Consequences

- **Positive**: Clean public surface; fast compilation for selective imports; deterministic architecture boundaries verified in CI via automated dependency checks (`make check-arch`); easy onboarding of new drivers using `conformance`.
- **Negative**: Maintaining explicit adapter boundaries between raw transports and public `core`/`port` types requires disciplined mapping code instead of leaking raw wire structs directly to callers.
