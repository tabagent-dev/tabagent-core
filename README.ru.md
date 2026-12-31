<!-- lang-nav:start -->
[English](README.md) | [简体中文](README.zh-CN.md) | [繁體中文](README.zh-TW.md) | [한국어](README.ko.md) | [日本語](README.ja.md) | [Français](README.fr.md) | [Deutsch](README.de.md) | **Русский**
<!-- lang-nav:end -->

# tabagent-core

`tabagent-core` — это открытый Go SDK под лицензией MIT для унифицированного управления ведущими AI Coding Agents на базе верификационно-ориентированной слоистой архитектуры. Проект является открытым слоем адаптеров AI Coding Agents проекта [TabAgent](https://www.tabagent.dev).

## Обзор

Современные AI Coding Agents используют несовместимые транспорты (JSON-RPC поверх stdio, локальные HTTP/SSE-демоны, ACP, нативный stdio RPC и SDK-мосты) и сложные жизненные циклы дочерних процессов. `tabagent-core` объединяет их в три чётких слоя:

- **Минимальное ядро (`core`)**: без тяжёлых зависимостей. Создание/возобновление сессий, единый поток событий (дельты текста, сводки рассуждений, прогресс инструментов, финальные результаты), колбэки подтверждений и динамических вопросов, отмена хода, структурированные ошибки с цепочкой `%w`, явная `ErrUnsupported` и декларации возможностей.
- **Опциональные порты (`port`)**: нейтральные опциональные интерфейсы для курсорной пагинации каталога сессий, чтения истории, каталогов моделей/навыков и настроек, отката/ветвления/сжатия, наблюдения за субагентами и фоновыми задачами, чтения квот и универсальных хуков расширений/MCP.
- **Управляемый рантайм процессов (`runtime/process`)**: переиспользуемое управление дочерними процессами с завершением по группе процессов, пробросом отмены контекста, корректным завершением, освобождением простаивающих пулов и диагностикой падений без процессов-сирот и утечек горутин.
- **Инженерные предохранители**: публичный набор тестов соответствия (`conformance`), автоматическая проверка однонаправленных зависимостей пакетов, детектор гонок (`-race`), лимит цикломатической сложности, кросс-компиляция и проверка чистоты репозитория.

## Архитектура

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

Направление зависимостей строго однонаправленное и проверяется в CI автоматически: `core` и `port` никогда не импортируют `driver/*` или `internal/transport/*`, а драйверы не зависят друг от друга. Подробнее см. [ADR-0001](docs/adr/0001-layered-sdk-architecture.md) (на английском).

## Матрица поддержки драйверов

Все 12 независимых драйверов перед слиянием проходят публичный набор контрактных тестов `conformance`.

| Драйвер | Семейство транспорта | Ядро API | Каталог и история | Модели и настройки | Требования среды | Статус |
| --- | --- | --- | --- | --- | --- | --- |
| `codex` | JSON-RPC (`app-server`) | Полная | Поддерживается | Поддерживается | Чистый Go + Codex CLI | Доступно |
| `opencode` | HTTP REST + SSE (`serve`) | Полная | Поддерживается | Поддерживается | Чистый Go + OpenCode 2.x CLI | Доступно |
| `grok` | ACP (`grok acp`) | Полная | Поддерживается | Поддерживается | Чистый Go + Grok CLI | Доступно |
| `cursor` | ACP (`cursor-agent acp`) | Полная | Поддерживается | Поддерживается | Чистый Go + Cursor CLI | Доступно |
| `antigravity` | ACP + headless CLI | Полная | Поддерживается | Поддерживается | Чистый Go + Antigravity CLI | Доступно |
| `pi` | Нативный stdio RPC | Полная | Поддерживается | Поддерживается | Чистый Go + Pi CLI | Доступно |
| `claude` | Изолированный SDK-мост | Полная | Поддерживается | Поддерживается | Node.js >= 18.14.0 + Claude Agent SDK | Доступно |
| `qwen` | ACP (`qwen --acp`) | Полная | Поддерживается | Поддерживается | Чистый Go + Qwen Code CLI (Node.js >= 22.0.0) | Доступно |
| `kimi` | ACP (`kimi acp`) | Полная | Поддерживается | Поддерживается | Чистый Go + Kimi Code CLI v2 | Доступно |
| `minimax` | ACP (`mcode acp --no-ptc`) | Полная | Поддерживается | Поддерживается | Чистый Go + MiniMax Code CLI (Node.js >= 22.19) | Доступно |
| `goose` | ACP (`goose-acp`) | Полная | Поддерживается | Поддерживается | Чистый Go + Goose CLI (`goose-acp`, Linux glibc >= 2.28) | Доступно |
| `mimo` | ACP (`mimo acp --pure`) | Полная | Поддерживается | Поддерживается | Чистый Go + MiMo Code CLI (`mimo`) | Доступно |

Неподдерживаемые нативной средой опциональные функции всегда возвращают структурированную ошибку с обёрнутой `core.ErrUnsupported`, без скрытой деградации или подделки финальных состояний. Подробнее см. [ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md) (на английском).

## Быстрый старт

Требуется **Go 1.24+**. Запустите любого поддерживаемого агента менее чем в 20 строках Go:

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

## Использование CLI

Эталонная CLI (`cmd/tabagent-core`, добавляется с первой партией драйверов) демонстрирует список драйверов и матрицу возможностей, просмотр моделей/настроек, потоковый диалог, ответы на подтверждения и вопросы, отмену выполнения и чтение истории:

```bash
go run ./cmd/tabagent-core drivers
go run ./cmd/tabagent-core models --driver codex
go run ./cmd/tabagent-core chat --driver opencode --workdir . --prompt "Explain the package layout"
```

## Проверка и инженерные предохранители

Локальный `Makefile` и GitHub Actions CI запускают одинаковый набор проверок качества:

```bash
make check          # Запуск всех статических проверок, чистоты, тестов -race и кросс-сборки
make test-race      # Полный набор тестов с -race и проверкой отсутствия утечек
make lint           # golangci-lint, go vet и проверка цикломатической сложности
make check-arch     # Проверка однонаправленных границ зависимостей пакетов
make check-hygiene  # Проверка чистоты open-source, английского языка и 8 README
make build-matrix   # Кросс-компиляция под linux / darwin / windows (amd64 & arm64)
```

## Изолированная проверка в Docker

Живые проверки с реальными CLI выполняются в эфемерных Linux-контейнерах (нативный `linux/arm64` или `linux/amd64`) с монтированием учётных данных только для чтения, копированием в `tmpfs` (`0600`) и автоматическим удалением контейнера после завершения. Конфигурация хоста не затрагивается, проприетарные бинарники сторонних CLI в репозиторий не включаются:

```bash
scripts/docker-verify/run.sh --driver all --install-clis --dry-run
scripts/docker-verify/run.sh --driver codex --install-clis
```

## Участие и документация

- Архитектурные решения (англ.): [ADR-0001](docs/adr/0001-layered-sdk-architecture.md), [ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md), [ADR-0003](docs/adr/0003-process-lifecycle-and-resource-isolation.md), [ADR-0004](docs/adr/0004-isolated-claude-bridge-and-docker-verification.md)
- Руководство участника и добавление драйвера (англ.): [CONTRIBUTING.md](CONTRIBUTING.md)
- Политика безопасности (англ.): [SECURITY.md](SECURITY.md)
- Журнал изменений (англ.): [CHANGELOG.md](CHANGELOG.md)

## Отказ от ответственности и лицензия

**Уведомление о сторонних продуктах**: Данный проект является независимым открытым SDK и не аффилирован, не одобрен и не спонсируется OpenAI, Anthropic, xAI, Google, Cursor, Anomaly или иными поставщиками. Проект не включает и не распространяет проприетарные сторонние CLI-бинарники; пользователи самостоятельно обеспечивают свои учётные записи/API-ключи и соблюдают условия использования соответствующих сервисов. Подробнее см. [NOTICE](NOTICE).

**Лицензия**: MIT License. Подробнее см. [LICENSE](LICENSE).
