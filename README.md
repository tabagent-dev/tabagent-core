<!-- lang-nav:start -->
**English** | [简体中文](README.zh-CN.md) | [繁體中文](README.zh-TW.md) | [한국어](README.ko.md) | [日本語](README.ja.md) | [Français](README.fr.md) | [Deutsch](README.de.md) | [Русский](README.ru.md)
<!-- lang-nav:end -->

# tabagent-core

`tabagent-core` is an MIT-licensed Go SDK for driving mainstream AI Coding Agents through a unified, verification-driven architecture. It is the open-source AI Coding Agent adapter layer of [TabAgent](https://www.tabagent.dev).

## Overview

Modern AI Coding Agents expose incompatible transports (JSON-RPC over stdio, local HTTP/SSE daemons, Agent Client Protocol, custom RPCs, and SDK bridges), divergent streaming formats, and subtle process-lifecycle hazards. `tabagent-core` unifies them behind:

- **Minimal Core API (`core`)**: Zero heavy dependencies. Session creation/resume, unified streaming events (text deltas, reasoning summaries, tool progress, terminal results), approval and dynamic question callbacks, turn cancellation, structured `%w` error chains, explicit `ErrUnsupported`, and runtime capability declarations.
- **Optional Capability Ports (`port`)**: Clean, domain-neutral optional interfaces for cursor-paginated session catalogs, cold history reads, model/skill catalogs and runtime settings, recall/fork/compaction, subagent/background task observation, usage quota queries, and generic extension/MCP hooks.
- **Managed Process Runtime (`runtime/process`)**: Reusable subprocess lifecycle control with process-group teardown, context cancellation propagation, graceful shutdown, idle/pool reclamation, and crash attribution with zero orphan processes or goroutine leaks.
- **Verification-Driven Guardrails**: A public `conformance` suite, strict package dependency enforcement, race detection, cyclomatic complexity limits, cross-platform builds, and automated repository hygiene checks.

## Architecture

```text
+-----------------------------------------------------------------------+
|  Application / CLI (cmd/tabagent-core) / Conformance Suite            |
+-----------------------------------+-----------------------------------+
                                    |
                                    v
+-----------------------------------------------------------------------+
|  Independent Driver Packages (import only what you need)              |
|  driver/codex  driver/opencode  driver/claude  driver/grok            |
|  driver/antigravity  driver/cursor  driver/pi  driver/qwen            |
|  driver/kimi  driver/minimax  driver/goose  driver/mimo               |
+-------------------+-------------------------------+-------------------+
                    |                               |
                    v                               v
+-----------------------------------+   +-------------------------------+
|  Public Contracts (zero heavy dep)|   |  Managed Runtime & Transports |
|  - core (mandatory SDK surface)   |   |  - runtime/process (public)   |
|  - port (optional capability API) |   |  - internal/transport/*       |
+-----------------------------------+   +-------------------------------+
```

Dependency direction is strictly one-way and mechanically verified in CI: `core` and `port` never import `driver/*` or `internal/transport/*`, and drivers never import each other. See [ADR-0001](docs/adr/0001-layered-sdk-architecture.md).

## Driver Support Matrix

All 12 independent drivers are verified against the public `conformance` contract suite before landing.

| Driver | Transport Family | Core API | Catalog & History | Models & Settings | Runtime Prerequisite | Status |
| --- | --- | --- | --- | --- | --- | --- |
| `codex` | JSON-RPC (`app-server`) | Full | Supported | Supported | Pure Go + Codex CLI | Available |
| `opencode` | HTTP REST + SSE (`serve`) | Full | Supported | Supported | Pure Go + OpenCode 2.x CLI | Available |
| `grok` | ACP (`grok acp`) | Full | Supported | Supported | Pure Go + Grok CLI | Available |
| `cursor` | ACP (`cursor-agent acp`) | Full | Supported | Supported | Pure Go + Cursor CLI | Available |
| `antigravity` | ACP + headless CLI | Full | Supported | Supported | Pure Go + Antigravity CLI | Available |
| `pi` | Native stdio RPC | Full | Supported | Supported | Pure Go + Pi CLI | Available |
| `claude` | Isolated SDK bridge | Full | Supported | Supported | Node.js >= 18.14.0 + Claude Agent SDK | Available |
| `qwen` | ACP (`qwen --acp`) | Full | Supported | Supported | Pure Go + Qwen Code CLI (Node.js >= 22.0.0) | Available |
| `kimi` | ACP (`kimi acp`) | Full | Supported | Supported | Pure Go + Kimi Code CLI v2 | Available |
| `minimax` | ACP (`mcode acp --no-ptc`) | Full | Supported | Supported | Pure Go + MiniMax Code CLI (Node.js >= 22.19) | Available |
| `goose` | ACP (`goose-acp`) | Full | Supported | Supported | Pure Go + Goose CLI (`goose-acp`, Linux glibc >= 2.28) | Available |
| `mimo` | ACP (`mimo acp --pure`) | Full | Supported | Supported | Pure Go + MiMo Code CLI (`mimo`) | Available |

Optional capabilities not supported by a given native runtime always return a structured error wrapping `core.ErrUnsupported` rather than silently degrading or synthesizing terminal states. See [ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md).

## Quick Start

Requires **Go 1.24+**. Add the module and drive any agent in under 20 lines of Go:

```go
package main

import (
	"context"
	"fmt"
	"log"
	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/driver/codex"
)

func main() {
	ctx := context.Background()
	drv := codex.New(codex.Config{})
	defer drv.Close(ctx)
	if err := drv.Start(ctx); err != nil { log.Fatal(err) }
	sess, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "."})
	if err != nil { log.Fatal(err) }
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: sess.ID, Prompt: "Summarize this repository."})
	if err != nil { log.Fatal(err) }
	defer stream.Close()
	for ev, err := range core.Events(ctx, stream) {
		if err != nil { log.Fatal(err) }
		if ev.Type == core.EventTextDelta { fmt.Print(ev.Text) }
	}
}
```

## CLI Usage

A minimal reference CLI (`cmd/tabagent-core`, introduced with the first driver batch) demonstrates listing drivers and capability matrices, inspecting models/settings, streaming conversations, answering approval/question prompts, cancelling active turns, and reading session history:

```bash
go run ./cmd/tabagent-core drivers
go run ./cmd/tabagent-core models --driver codex
go run ./cmd/tabagent-core chat --driver opencode --workdir . --prompt "Explain the package layout"
```

## Verification & Engineering Guardrails

All quality gates run identically locally via `Makefile` and in GitHub Actions CI:

```bash
make check          # Run all static, hygiene, unit, race, and cross-compile gates
make test-race      # Run full test suite with -race and leak assertions
make lint           # Run golangci-lint, go vet, and cyclomatic complexity checks
make check-arch     # Verify one-way package dependency boundaries
make check-hygiene  # Verify clean open-source hygiene, English-only rules, and 8-README sync
make build-matrix   # Cross-compile for linux, darwin, and windows (amd64 & arm64)
```

## Docker Isolated Verification

Live verification against real agent CLIs runs inside ephemeral Linux containers (`linux/arm64` native or `linux/amd64`) with read-only credential mounts copied into container `tmpfs` (`0600`) and automatic teardown on exit. Host configurations and credentials are never modified, and no proprietary third-party CLI binaries are committed to this repository:

```bash
scripts/docker-verify/run.sh --driver all --install-clis --dry-run
scripts/docker-verify/run.sh --driver codex --install-clis
```

## Contributing & Documentation

- Architecture Decision Records: [ADR-0001](docs/adr/0001-layered-sdk-architecture.md), [ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md), [ADR-0003](docs/adr/0003-process-lifecycle-and-resource-isolation.md), [ADR-0004](docs/adr/0004-isolated-claude-bridge-and-docker-verification.md)
- Contributing & Adding a New Driver: [CONTRIBUTING.md](CONTRIBUTING.md)
- Security Policy: [SECURITY.md](SECURITY.md)
- Changelog: [CHANGELOG.md](CHANGELOG.md)

## Disclaimer & License

**Third-Party Disclaimer**: This project is an independent open-source SDK and is not affiliated with, endorsed by, or sponsored by OpenAI, Anthropic, xAI, Google, Cursor, Anomaly, or any other upstream provider. It does not bundle or redistribute proprietary third-party CLI binaries. Users must supply their own accounts/API keys and comply with each provider's terms of service. See [NOTICE](NOTICE).

**License**: MIT License. See [LICENSE](LICENSE).
