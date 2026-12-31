<!-- lang-nav:start -->
[English](README.md) | **简体中文** | [繁體中文](README.zh-TW.md) | [한국어](README.ko.md) | [日本語](README.ja.md) | [Français](README.fr.md) | [Deutsch](README.de.md) | [Русский](README.ru.md)
<!-- lang-nav:end -->

# tabagent-core

`tabagent-core` 是一个 MIT 开源的 Go SDK，以统一、可验证的分层架构驱动主流 AI Coding Agent。本项目是 [TabAgent](https://www.tabagent.dev) 的开源 AI Coding Agent 适配层。

## 概览

主流 AI Coding Agent 的底层传输协议与生命周期各不相同（stdio JSON-RPC、本地 HTTP/SSE 服务、ACP 协议、原生 RPC 与 SDK 桥接）。`tabagent-core` 将这些差异统一收敛为清晰的三层结构：

- **极简核心层（`core`）**：零重依赖。覆盖会话创建/恢复、统一流式事件消费（文本增量、推理摘要、工具进度、终态结果）、审批与动态询问回调、回合中断、保留 `%w` 原因链的结构化错误、显式 `ErrUnsupported` 与能力声明矩阵。
- **可选扩展端口（`port`）**：领域中立的可选能力接口，覆盖会话列表游标分页、历史分页冷读、模型/Skill 目录与运行时设置、撤回/分叉/压缩、子代理与后台任务观测、用量限额查询以及通用扩展/MCP 注入钩子。
- **受管进程运行时（`runtime/process`）**：可复用的子进程组生命周期管理、上下文取消传播、优雅退出与超时强杀、空闲与池化回收及崩溃归因，保证零孤儿进程与零 goroutine 泄漏。
- **验证驱动工程护栏**：公开 `conformance` 一致性契约测试套件、严格单向包依赖门禁、竞态检测、圈复杂度上限、跨平台编译检查及开源洁净度自动门禁。

## 架构设计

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

包依赖方向严格单向，并由 CI 自动化门禁强制校验：`core` 与 `port` 绝不反向依赖 `driver/*` 或 `internal/transport/*`，各驱动之间互不依赖。详见英文 [ADR-0001](docs/adr/0001-layered-sdk-architecture.md)。

## 驱动支持矩阵

全部 12 家独立驱动合入前均须通过完整 `conformance` 契约测试套件验证。

| 驱动 | 底层协议族 | 核心层 | 目录与历史 | 模型与设置 | 运行前提 | 状态 |
| --- | --- | --- | --- | --- | --- | --- |
| `codex` | JSON-RPC (`app-server`) | 完整支持 | 支持 | 支持 | 纯 Go + Codex CLI | 已可用 |
| `opencode` | HTTP REST + SSE (`serve`) | 完整支持 | 支持 | 支持 | 纯 Go + OpenCode 2.x CLI | 已可用 |
| `grok` | ACP (`grok acp`) | 完整支持 | 支持 | 支持 | 纯 Go + Grok CLI | 已可用 |
| `cursor` | ACP (`cursor-agent acp`) | 完整支持 | 支持 | 支持 | 纯 Go + Cursor CLI | 已可用 |
| `antigravity` | ACP + 无头 CLI | 完整支持 | 支持 | 支持 | 纯 Go + Antigravity CLI | 已可用 |
| `pi` | 原生 stdio RPC | 完整支持 | 支持 | 支持 | 纯 Go + Pi CLI | 已可用 |
| `claude` | 隔离 SDK 桥接 | 完整支持 | 支持 | 支持 | Node.js >= 18.14.0 + Claude Agent SDK | 已可用 |
| `qwen` | ACP (`qwen --acp`) | 完整支持 | 支持 | 支持 | 纯 Go + Qwen Code CLI (Node.js >= 22.0.0) | 已可用 |
| `kimi` | ACP (`kimi acp`) | 完整支持 | 支持 | 支持 | 纯 Go + Kimi Code CLI v2 | 已可用 |
| `minimax` | ACP (`mcode acp --no-ptc`) | 完整支持 | 支持 | 支持 | 纯 Go + MiniMax Code CLI (Node.js >= 22.19) | 已可用 |
| `goose` | ACP (`goose-acp`) | 完整支持 | 支持 | 支持 | 纯 Go + Goose CLI (`goose-acp`, Linux glibc >= 2.28) | 已可用 |
| `mimo` | ACP (`mimo acp --pure`) | 完整支持 | 支持 | 支持 | 纯 Go + MiMo Code CLI (`mimo`) | 已可用 |

原生运行时不支持的可选能力一律返回包装 `core.ErrUnsupported` 的结构化错误，严禁静默降级或伪造终态。详见英文 [ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md)。

## 快速上手

需要 **Go 1.24+**。不到 20 行 Go 代码即可驱动任意已接入的 AI Coding Agent：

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

## 示例 CLI

参考命令行工具（`cmd/tabagent-core`，随首批驱动落地）演示列出驱动与能力矩阵、查看模型与设置、流式对话、审批与询问应答、中断执行以及读取历史会话：

```bash
go run ./cmd/tabagent-core drivers
go run ./cmd/tabagent-core models --driver codex
go run ./cmd/tabagent-core chat --driver opencode --workdir . --prompt "Explain the package layout"
```

## 验证与工程护栏

本地 `Makefile` 与 GitHub Actions CI 执行完全一致的自动化质量门禁：

```bash
make check          # 运行全部静态、洁净度、单测、竞态与跨平台编译门禁
make test-race      # 以 -race 运行全部测试与资源泄漏断言
make lint           # 运行 golangci-lint、go vet 与圈复杂度检查
make check-arch     # 校验严格单向包依赖边界
make check-hygiene  # 校验开源洁净度、英文规范与 8 语种 README 同步
make build-matrix   # 跨平台编译验证 linux / darwin / windows (amd64 & arm64)
```

## Docker 本地隔离验证

针对真实 CLI 的端到端验证在临时 Linux 容器（原生 `linux/arm64` 或 `linux/amd64`）内执行：凭据文件仅只读挂载并拷贝至容器内存目录（`tmpfs`，`0600` 权限），测试结束后自动销毁容器，绝不修改宿主机日常配置，本仓库亦不提交任何第三方闭源 CLI 二进制：

```bash
scripts/docker-verify/run.sh --driver all --install-clis --dry-run
scripts/docker-verify/run.sh --driver codex --install-clis
```

## 贡献与文档

- 架构决策记录（英文）：[ADR-0001](docs/adr/0001-layered-sdk-architecture.md)、[ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md)、[ADR-0003](docs/adr/0003-process-lifecycle-and-resource-isolation.md)、[ADR-0004](docs/adr/0004-isolated-claude-bridge-and-docker-verification.md)
- 贡献与新增驱动指南（英文）：[CONTRIBUTING.md](CONTRIBUTING.md)
- 安全策略（英文）：[SECURITY.md](SECURITY.md)
- 变更日志（英文）：[CHANGELOG.md](CHANGELOG.md)

## 免责声明与开源许可

**第三方免责声明**：本项目为独立开源 SDK，与 OpenAI、Anthropic、xAI、Google、Cursor、Anomaly 或其他任何上游厂商无官方隶属、背书或赞助关系。本项目不打包或分发任何第三方闭源 CLI 二进制文件；使用者需自备合法账号或 API Key 并遵守各上游厂商的服务条款。详见 [NOTICE](NOTICE)。

**许可证**：MIT License。详见 [LICENSE](LICENSE)。
