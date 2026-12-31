<!-- lang-nav:start -->
[English](README.md) | [简体中文](README.zh-CN.md) | [繁體中文](README.zh-TW.md) | [한국어](README.ko.md) | **日本語** | [Français](README.fr.md) | [Deutsch](README.de.md) | [Русский](README.ru.md)
<!-- lang-nav:end -->

# tabagent-core

`tabagent-core` は、検証駆動（Verification-Driven）の階層アーキテクチャによって主要な AI Coding Agent を統一的に制御するための MIT ライセンス Go SDK です。本プロジェクトは [TabAgent](https://www.tabagent.dev) のオープンソース AI Coding Agent アダプター層です。

## 概要

主要な AI Coding Agent は、それぞれ異なるトランスポート（stdio JSON-RPC、ローカル HTTP/SSE サーバー、ACP、ネイティブ stdio RPC、SDK ブリッジ）とプロセス管理方式を持っています。`tabagent-core` はそれらを明確な 3 層構造に統合します：

- **最小コア API（`core`）**：重い外部依存なし。セッション作成・再開、統一ストリーミングイベント（テキスト差分、推論サマリー、ツール進捗、終了結果）、承認・動的質問コールバック、ターン中断、`%w` 原因チェーンを保持する構造化エラー、明示的な `ErrUnsupported`、機能宣言を提供します。
- **オプション拡張ポート（`port`）**：ドメイン中立な任意機能インターフェース。カーソルページングによるセッション一覧、履歴取得、モデル／Skill カタログとランタイム設定、巻き戻し・フォーク・圧縮、サブエージェント・バックグラウンドタスク観測、利用枠確認、汎用拡張／MCP フックを定義します。
- **マネージドプロセスランタイム（`runtime/process`）**：プロセスグループ単位の終了、コンテキストキャンセル伝播、グレースフルシャットダウン、アイドルプール回収、クラッシュ原因特定を備え、孤児プロセスや goroutine リークを防ぎます。
- **検証駆動エンジニアリングガードレール**：公開 `conformance` 適合性テストスイート、単方向パッケージ依存チェック、競合検出、循環的複雑度上限、クロスプラットフォームビルド、リポジトリ衛生自動ゲートを提供します。

## アーキテクチャ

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

パッケージ依存方向は厳格に単方向であり、CI で機械的に検証されます（`core` と `port` は `driver/*` や `internal/transport/*` に依存せず、ドライバー同士も相互依存しません）。詳細は英語の [ADR-0001](docs/adr/0001-layered-sdk-architecture.md) を参照してください。

## ドライバー対応マトリクス

全 12 種の独立ドライバーはマージ前に公開 `conformance` 契約テストスイートで検証されます。

| ドライバー | トランスポート方式 | コア API | 一覧と履歴 | モデルと設定 | 実行前提 | ステータス |
| --- | --- | --- | --- | --- | --- | --- |
| `codex` | JSON-RPC (`app-server`) | 完全対応 | 対応 | 対応 | 純 Go + Codex CLI | 利用可能 |
| `opencode` | HTTP REST + SSE (`serve`) | 完全対応 | 対応 | 対応 | 純 Go + OpenCode 2.x CLI | 利用可能 |
| `grok` | ACP (`grok acp`) | 完全対応 | 対応 | 対応 | 純 Go + Grok CLI | 利用可能 |
| `cursor` | ACP (`cursor-agent acp`) | 完全対応 | 対応 | 対応 | 純 Go + Cursor CLI | 利用可能 |
| `antigravity` | ACP + ヘッドレス CLI | 完全対応 | 対応 | 対応 | 純 Go + Antigravity CLI | 利用可能 |
| `pi` | ネイティブ stdio RPC | 完全対応 | 対応 | 対応 | 純 Go + Pi CLI | 利用可能 |
| `claude` | 隔離 SDK ブリッジ | 完全対応 | 対応 | 対応 | Node.js >= 18.14.0 + Claude Agent SDK | 利用可能 |
| `qwen` | ACP (`qwen --acp`) | 完全対応 | 対応 | 対応 | 純 Go + Qwen Code CLI (Node.js >= 22.0.0) | 利用可能 |
| `kimi` | ACP (`kimi acp`) | 完全対応 | 対応 | 対応 | 純 Go + Kimi Code CLI v2 | 利用可能 |
| `minimax` | ACP (`mcode acp --no-ptc`) | 完全対応 | 対応 | 対応 | 純 Go + MiniMax Code CLI (Node.js >= 22.19) | 利用可能 |
| `goose` | ACP (`goose-acp`) | 完全対応 | 対応 | 対応 | 純 Go + Goose CLI (`goose-acp`, Linux glibc >= 2.28) | 利用可能 |
| `mimo` | ACP (`mimo acp --pure`) | 完全対応 | 対応 | 対応 | 純 Go + MiMo Code CLI (`mimo`) | 利用可能 |

ネイティブランタイムが未対応のオプション機能は、暗黙にダウングレードしたり終了状態を偽装したりせず、必ず `core.ErrUnsupported` をラップした構造化エラーを返します。詳細は英語の [ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md) を参照してください。

## クイックスタート

**Go 1.24+** が必要です。20 行未満の Go コードで対応エージェントを実行できます：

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

## CLI の使い方

リファレンス CLI（`cmd/tabagent-core`、最初のドライバーバッチで導入）は、ドライバー一覧と機能マトリクス確認、モデル／設定取得、ストリーミング対話、承認・質問への応答、実行中断、履歴参照を実演します：

```bash
go run ./cmd/tabagent-core drivers
go run ./cmd/tabagent-core models --driver codex
go run ./cmd/tabagent-core chat --driver opencode --workdir . --prompt "Explain the package layout"
```

## 検証とエンジニアリングガードレール

ローカルの `Makefile` と GitHub Actions CI は同一の品質ゲートを実行します：

```bash
make check          # 静的解析・衛生検査・単体／race テスト・クロスビルドを一括実行
make test-race      # -race とリソースリーク検証付きで全テストを実行
make lint           # golangci-lint、go vet、循環的複雑度チェックを実行
make check-arch     # 単方向パッケージ依存境界を検証
make check-hygiene  # オープンソース衛生・英語規約・8 言語 README 同期を検証
make build-matrix   # linux / darwin / windows (amd64 & arm64) のクロスビルド検証
```

## Docker 隔離検証

実 CLI に対する結合検証は使い捨ての Linux コンテナ（ネイティブ `linux/arm64` または `linux/amd64`）内で実行されます。認証情報は読み取り専用マウントからコンテナ内メモリ領域（`tmpfs`、`0600`）へコピーされ、終了時に自動破棄されます。ホスト設定は変更せず、プロプライエタリなサードパーティ CLI バイナリも本リポジトリには含めません：

```bash
scripts/docker-verify/run.sh --driver all --install-clis --dry-run
scripts/docker-verify/run.sh --driver codex --install-clis
```

## コントリビュートとドキュメント

- アーキテクチャ決定記録（英語）：[ADR-0001](docs/adr/0001-layered-sdk-architecture.md)、[ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md)、[ADR-0003](docs/adr/0003-process-lifecycle-and-resource-isolation.md)、[ADR-0004](docs/adr/0004-isolated-claude-bridge-and-docker-verification.md)
- コントリビュートと新規ドライバー追加ガイド（英語）：[CONTRIBUTING.md](CONTRIBUTING.md)
- セキュリティポリシー（英語）：[SECURITY.md](SECURITY.md)
- 変更履歴（英語）：[CHANGELOG.md](CHANGELOG.md)

## 免責事項とライセンス

**サードパーティ免責事項**：本プロジェクトは独立したオープンソース SDK であり、OpenAI、Anthropic、xAI、Google、Cursor、Anomaly、その他いかなる提供元とも提携・推奨・後援関係にはありません。プロプライエタリなサードパーティ CLI バイナリの同梱・再配布は行いません。利用者は各自でアカウントや API キーを用意し、各提供元の利用規約を遵守してください。詳細は [NOTICE](NOTICE) を参照してください。

**ライセンス**：MIT License。詳細は [LICENSE](LICENSE) を参照してください。
