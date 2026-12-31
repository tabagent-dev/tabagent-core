<!-- lang-nav:start -->
[English](README.md) | [简体中文](README.zh-CN.md) | **繁體中文** | [한국어](README.ko.md) | [日本語](README.ja.md) | [Français](README.fr.md) | [Deutsch](README.de.md) | [Русский](README.ru.md)
<!-- lang-nav:end -->

# tabagent-core

`tabagent-core` 是一個採 MIT 授權的開源 Go SDK，透過統一且以驗證為驅動的分層架構來驅動主流 AI Coding Agent。本專案是 [TabAgent](https://www.tabagent.dev) 的開源 AI Coding Agent 適配層。

## 概覽

主流 AI Coding Agent 採用各自不同的底層傳輸協議與生命週期管理（stdio JSON-RPC、本地 HTTP/SSE 服務、ACP 協議、原生 RPC 與 SDK 橋接）。`tabagent-core` 將這些差異統一收斂為三層清晰架構：

- **極簡核心層（`core`）**：零重依賴。涵蓋會話建立/恢復、統一串流事件消費（文字增量、推理摘要、工具進度、終態結果）、審批與動態詢問回呼、回合中斷、保留 `%w` 原因鏈的結構化錯誤、顯式 `ErrUnsupported` 與能力聲明矩陣。
- **可選擴充埠（`port`）**：領域中立的可選能力介面，涵蓋會話列表游標分頁、歷史分頁冷讀、模型/Skill 目錄與執行時設定、撤回/分叉/壓縮、子代理與背景任務觀測、用量限額查詢及通用擴充/MCP 注入掛鉤。
- **受管行程執行時（`runtime/process`）**：可複用的子行程群組生命週期管控、上下文取消傳播、優雅關閉與逾時強殺、閒置與池化回收及崩潰歸因，確保零孤兒行程與零 goroutine 洩漏。
- **驗證驅動工程護欄**：公開 `conformance` 一致性契約測試套件、嚴格單向套件依賴門禁、競態檢測、圈複雜度上限、跨平台編譯檢查與開源潔淨度自動門禁。

## 架構設計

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

套件依賴方向嚴格單向，並由 CI 自動化門禁強制校驗：`core` 與 `port` 絕不反向依賴 `driver/*` 或 `internal/transport/*`，各驅動之間互不依賴。詳見英文 [ADR-0001](docs/adr/0001-layered-sdk-architecture.md)。

## 驅動支援矩陣

全部 12 家獨立驅動合入前皆須通過完整 `conformance` 契約測試套件驗證。

| 驅動 | 底層協議族 | 核心層 | 目錄與歷史 | 模型與設定 | 執行前提 | 狀態 |
| --- | --- | --- | --- | --- | --- | --- |
| `codex` | JSON-RPC (`app-server`) | 完整支援 | 支援 | 支援 | 純 Go + Codex CLI | 已可用 |
| `opencode` | HTTP REST + SSE (`serve`) | 完整支援 | 支援 | 支援 | 純 Go + OpenCode 2.x CLI | 已可用 |
| `grok` | ACP (`grok acp`) | 完整支援 | 支援 | 支援 | 純 Go + Grok CLI | 已可用 |
| `cursor` | ACP (`cursor-agent acp`) | 完整支援 | 支援 | 支援 | 純 Go + Cursor CLI | 已可用 |
| `antigravity` | ACP + 無頭 CLI | 完整支援 | 支援 | 支援 | 純 Go + Antigravity CLI | 已可用 |
| `pi` | 原生 stdio RPC | 完整支援 | 支援 | 支援 | 純 Go + Pi CLI | 已可用 |
| `claude` | 隔離 SDK 橋接 | 完整支援 | 支援 | 支援 | Node.js >= 18.14.0 + Claude Agent SDK | 已可用 |
| `qwen` | ACP (`qwen --acp`) | 完整支援 | 支援 | 支援 | 純 Go + Qwen Code CLI (Node.js >= 22.0.0) | 已可用 |
| `kimi` | ACP (`kimi acp`) | 完整支援 | 支援 | 支援 | 純 Go + Kimi Code CLI v2 | 已可用 |
| `minimax` | ACP (`mcode acp --no-ptc`) | 完整支援 | 支援 | 支援 | 純 Go + MiniMax Code CLI (Node.js >= 22.19) | 已可用 |
| `goose` | ACP (`goose-acp`) | 完整支援 | 支援 | 支援 | 純 Go + Goose CLI (`goose-acp`, Linux glibc >= 2.28) | 已可用 |
| `mimo` | ACP (`mimo acp --pure`) | 完整支援 | 支援 | 支援 | 純 Go + MiMo Code CLI (`mimo`) | 已可用 |

原生執行時不支援的可選能力一律回傳包裝 `core.ErrUnsupported` 的結構化錯誤，嚴禁靜默降級或偽造終態。詳見英文 [ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md)。

## 快速上手

需要 **Go 1.24+**。不到 20 行 Go 程式碼即可驅動任意已接入的 AI Coding Agent：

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

## 範例 CLI

參考命令列工具（`cmd/tabagent-core`，隨首批驅動交付）示範列出驅動與能力矩陣、檢視模型與設定、串流對話、審批與詢問應答、中斷執行以及讀取歷史會話：

```bash
go run ./cmd/tabagent-core drivers
go run ./cmd/tabagent-core models --driver codex
go run ./cmd/tabagent-core chat --driver opencode --workdir . --prompt "Explain the package layout"
```

## 驗證與工程護欄

本地 `Makefile` 與 GitHub Actions CI 執行完全一致的自動化品質門禁：

```bash
make check          # 執行全部靜態、潔淨度、單測、競態與跨平台編譯門禁
make test-race      # 以 -race 執行全部測試與資源洩漏斷言
make lint           # 執行 golangci-lint、go vet 與圈複雜度檢查
make check-arch     # 校驗嚴格單向套件依賴邊界
make check-hygiene  # 校驗開源潔淨度、英文規範與 8 語種 README 同步
make build-matrix   # 跨平台編譯驗證 linux / darwin / windows (amd64 & arm64)
```

## Docker 本地隔離驗證

針對真實 CLI 的端對端驗證於臨時 Linux 容器（原生 `linux/arm64` 或 `linux/amd64`）內執行：憑證檔案僅唯讀掛載並複製至容器記憶體目錄（`tmpfs`，`0600` 權限），測試結束後自動銷毀容器，絕不修改宿主機日常設定，本倉庫亦不提交任何第三方閉源 CLI 二進位檔：

```bash
scripts/docker-verify/run.sh --driver all --install-clis --dry-run
scripts/docker-verify/run.sh --driver codex --install-clis
```

## 貢獻與文件

- 架構決策紀錄（英文）：[ADR-0001](docs/adr/0001-layered-sdk-architecture.md)、[ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md)、[ADR-0003](docs/adr/0003-process-lifecycle-and-resource-isolation.md)、[ADR-0004](docs/adr/0004-isolated-claude-bridge-and-docker-verification.md)
- 貢獻與新增驅動指南（英文）：[CONTRIBUTING.md](CONTRIBUTING.md)
- 安全策略（英文）：[SECURITY.md](SECURITY.md)
- 變更紀錄（英文）：[CHANGELOG.md](CHANGELOG.md)

## 免責聲明與開源授權

**第三方免責聲明**：本專案為獨立開源 SDK，與 OpenAI、Anthropic、xAI、Google、Cursor、Anomaly 或其他任何上游廠商無官方隸屬、背書或贊助關係。本專案不打包或分發任何第三方閉源 CLI 二進位檔；使用者須自備合法帳號或 API Key 並遵守各上游廠商的服務條款。詳見 [NOTICE](NOTICE)。

**授權條款**：MIT License。詳見 [LICENSE](LICENSE)。
