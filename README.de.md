<!-- lang-nav:start -->
[English](README.md) | [简体中文](README.zh-CN.md) | [繁體中文](README.zh-TW.md) | [한국어](README.ko.md) | [日本語](README.ja.md) | [Français](README.fr.md) | **Deutsch** | [Русский](README.ru.md)
<!-- lang-nav:end -->

# tabagent-core

`tabagent-core` ist ein MIT-lizenziertes Go-SDK zur einheitlichen, verifikationsgetriebenen Steuerung führender AI Coding Agents. Dieses Projekt bildet die Open-Source-Adapterschicht für AI Coding Agents von [TabAgent](https://www.tabagent.dev).

## Überblick

Moderne AI Coding Agents verwenden sehr unterschiedliche Protokolle (JSON-RPC über stdio, lokale HTTP/SSE-Daemons, ACP, native stdio-RPCs und SDK-Bridges) sowie komplexe Prozess-Lebenszyklen. `tabagent-core` bündelt diese in einer klaren Drei-Schichten-Architektur:

- **Minimale Kern-API (`core`)**: Keine schweren Abhängigkeiten. Sitzungserstellung/-fortsetzung, einheitliches Streaming (Text-Deltas, Reasoning-Zusammenfassungen, Tool-Fortschritt, Endergebnisse), Freigabe- und Rückfrage-Callbacks, Turn-Abbruch, strukturierte `%w`-Fehlerketten, explizites `ErrUnsupported` und Fähigkeitsdeklarationen.
- **Optionale Ports (`port`)**: Domänenneutrale optionale Schnittstellen für cursor-paginierte Sitzungslisten, Verlaufsabrufe, Modell-/Skill-Kataloge und Laufzeiteinstellungen, Recall/Fork/Compaction, Subagent- und Hintergrundaufgaben-Beobachtung, Kontingentabfragen sowie generische Erweiterungs-/MCP-Hooks.
- **Verwaltete Prozess-Laufzeit (`runtime/process`)**: Wiederverwendbare Unterprozess-Verwaltung mit Prozessgruppen-Beendigung, Kontext-Abbruchweitergabe, sauberem Shutdown, Idle-/Pool-Rückgewinnung und Absturzdiagnose ohne verwaiste Prozesse oder Goroutine-Lecks.
- **Engineering-Leitplanken**: Öffentliche `conformance`-Testsuite, maschinelle Abhängigkeitsprüfung, Race-Detection, Komplexitätsgrenzen, Cross-Plattform-Builds und automatisierte Hygiene-Gates.

## Architektur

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

Die Abhängigkeitsrichtung ist strikt unidirektional und wird in der CI automatisch geprüft: `core` und `port` importieren niemals `driver/*` oder `internal/transport/*`, und Treiber importieren einander nicht. Details siehe [ADR-0001](docs/adr/0001-layered-sdk-architecture.md) (Englisch).

## Treiber-Unterstützungsmatrix

Alle 12 unabhängigen Treiber werden vor dem Merge gegen die öffentliche `conformance`-Suite verifiziert.

| Treiber | Protokollfamilie | Kern-API | Katalog & Verlauf | Modelle & Einstellungen | Laufzeitvoraussetzung | Status |
| --- | --- | --- | --- | --- | --- | --- |
| `codex` | JSON-RPC (`app-server`) | Vollständig | Unterstützt | Unterstützt | Reines Go + Codex CLI | Verfügbar |
| `opencode` | HTTP REST + SSE (`serve`) | Vollständig | Unterstützt | Unterstützt | Reines Go + OpenCode 2.x CLI | Verfügbar |
| `grok` | ACP (`grok acp`) | Vollständig | Unterstützt | Unterstützt | Reines Go + Grok CLI | Verfügbar |
| `cursor` | ACP (`cursor-agent acp`) | Vollständig | Unterstützt | Unterstützt | Reines Go + Cursor CLI | Verfügbar |
| `antigravity` | ACP + Headless-CLI | Vollständig | Unterstützt | Unterstützt | Reines Go + Antigravity CLI | Verfügbar |
| `pi` | Natives stdio-RPC | Vollständig | Unterstützt | Unterstützt | Reines Go + Pi CLI | Verfügbar |
| `claude` | Isolierte SDK-Bridge | Vollständig | Unterstützt | Unterstützt | Node.js >= 18.14.0 + Claude Agent SDK | Verfügbar |
| `qwen` | ACP (`qwen --acp`) | Vollständig | Unterstützt | Unterstützt | Reines Go + Qwen Code CLI (Node.js >= 22.0.0) | Verfügbar |
| `kimi` | ACP (`kimi acp`) | Vollständig | Unterstützt | Unterstützt | Reines Go + Kimi Code CLI v2 | Verfügbar |
| `minimax` | ACP (`mcode acp --no-ptc`) | Vollständig | Unterstützt | Unterstützt | Reines Go + MiniMax Code CLI (Node.js >= 22.19) | Verfügbar |
| `goose` | ACP (`goose-acp`) | Vollständig | Unterstützt | Unterstützt | Reines Go + Goose CLI (`goose-acp`, Linux glibc >= 2.28) | Verfügbar |
| `mimo` | ACP (`mimo acp --pure`) | Vollständig | Unterstützt | Unterstützt | Reines Go + MiMo Code CLI (`mimo`) | Verfügbar |

Nicht unterstützte optionale Funktionen liefern stets einen strukturierten Fehler mit umschlossenem `core.ErrUnsupported` statt stiller Rückstufung oder synthetischer Endzustände. Siehe [ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md) (Englisch).

## Schnellstart

Erfordert **Go 1.24+**. Steuern Sie einen Agenten in unter 20 Zeilen Go-Code:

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

## CLI-Nutzung

Eine kompakte Referenz-CLI (`cmd/tabagent-core`, ausgeliefert mit dem ersten Treiberpaket) demonstriert Treiber- und Fähigkeitslisten, Modell-/Einstellungsabfragen, Streaming-Dialoge, Freigabe-/Rückfrage-Antworten, Abbrüche und Verlaufsansichten:

```bash
go run ./cmd/tabagent-core drivers
go run ./cmd/tabagent-core models --driver codex
go run ./cmd/tabagent-core chat --driver opencode --workdir . --prompt "Explain the package layout"
```

## Verifikation und Engineering-Leitplanken

Lokales `Makefile` und GitHub Actions CI führen exakt dieselben Qualitätsprüfungen aus:

```bash
make check          # Alle Statik-, Hygiene-, Test-, Race- und Build-Gates ausführen
make test-race      # Komplette Testsuite mit -race und Leak-Prüfungen
make lint           # golangci-lint, go vet und Komplexitätsgrenzen prüfen
make check-arch     # Unidirektionale Paketabhängigkeiten verifizieren
make check-hygiene  # Open-Source-Hygiene, Englisch-Regeln und 8-README-Sync prüfen
make build-matrix   # Cross-Compilation für linux / darwin / windows (amd64 & arm64)
```

## Isolierte Docker-Verifikation

Live-Tests gegen reale Agent-CLIs laufen in kurzlebigen Linux-Containern (`linux/arm64` nativ oder `linux/amd64`) mit schreibgeschützten Credential-Mounts in Container-`tmpfs` (`0600`) und automatischer Bereinigung beim Beenden. Host-Konfigurationen bleiben unberührt, und proprietäre Drittanbieter-Binaries werden nicht im Repository gespeichert:

```bash
scripts/docker-verify/run.sh --driver all --install-clis --dry-run
scripts/docker-verify/run.sh --driver codex --install-clis
```

## Mitwirken und Dokumentation

- Architecture Decision Records (Englisch): [ADR-0001](docs/adr/0001-layered-sdk-architecture.md), [ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md), [ADR-0003](docs/adr/0003-process-lifecycle-and-resource-isolation.md), [ADR-0004](docs/adr/0004-isolated-claude-bridge-and-docker-verification.md)
- Mitwirken & neuen Treiber hinzufügen (Englisch): [CONTRIBUTING.md](CONTRIBUTING.md)
- Sicherheitsrichtlinie (Englisch): [SECURITY.md](SECURITY.md)
- Änderungsprotokoll (Englisch): [CHANGELOG.md](CHANGELOG.md)

## Haftungsausschluss und Lizenz

**Drittanbieter-Hinweis**: Dieses Projekt ist ein unabhängiges Open-Source-SDK und steht in keiner Verbindung zu OpenAI, Anthropic, xAI, Google, Cursor, Anomaly oder anderen Anbietern. Proprietäre Drittanbieter-CLI-Binaries werden weder gebündelt noch weiterverbreitet. Nutzer sind selbst für eigene Konten/API-Schlüssel und die Einhaltung der jeweiligen Nutzungsbedingungen verantwortlich. Siehe [NOTICE](NOTICE).

**Lizenz**: MIT-Lizenz. Siehe [LICENSE](LICENSE).
