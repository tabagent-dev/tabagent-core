<!-- lang-nav:start -->
[English](README.md) | [简体中文](README.zh-CN.md) | [繁體中文](README.zh-TW.md) | **한국어** | [日本語](README.ja.md) | [Français](README.fr.md) | [Deutsch](README.de.md) | [Русский](README.ru.md)
<!-- lang-nav:end -->

# tabagent-core

`tabagent-core`는 검증 주도형(Verification-Driven) 계층 아키텍처를 통해 주요 AI Coding Agent를 일관되게 제어하는 MIT 라이선스 Go SDK입니다. 이 프로젝트는 [TabAgent](https://www.tabagent.dev)의 오픈소스 AI Coding Agent 어댑터 계층입니다.

## 개요

주요 AI Coding Agent는 서로 다른 전송 방식(stdio JSON-RPC, 로컬 HTTP/SSE 데몬, ACP, 네이티브 stdio RPC, SDK 브리지)과 프로세스 수명 주기를 사용합니다. `tabagent-core`는 이를 명확한 3계층 구조로 통합합니다:

- **최소 핵심 API (`core`)**: 무거운 외부 의존성이 없습니다. 세션 생성/재개, 통합 스트리밍 이벤트(텍스트 델타, 추론 요약, 도구 진행률, 종료 결과), 승인 및 동적 질의 콜백, 턴 취소, `%w` 원인 체인을 보존하는 구조화 오류, 명시적 `ErrUnsupported`, 런타임 기능 선언을 제공합니다.
- **선택적 확장 포트 (`port`)**: 도메인 중립적인 선택 인터페이스로 커서 기반 세션 목록, 히스토리 조회, 모델/스킬 카탈로그 및 런타임 설정, 되돌리기/포크/압축, 서브에이전트 및 백그라운드 작업 관측, 사용량 한도 조회, 범용 확장/MCP 훅을 정의합니다.
- **관리형 프로세스 런타임 (`runtime/process`)**: 프로세스 그룹 정리, 컨텍스트 취소 전파, 정상 종료 및 유휴 풀 회수, 크래시 원인 분석을 제공하여 고아 프로세스 및 고루틴 누수를 방지합니다.
- **검증 주도 엔지니어링 가드레일**: 공개 `conformance` 적합성 테스트 스위트, 단방향 패키지 의존성 검사, 레이스 검출, 순환 복잡도 상한, 크로스 플랫폼 빌드 및 오픈소스 위생 자동 게이트를 제공합니다.

## 아키텍처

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

패키지 의존성 방향은 단방향으로 엄격히 제한되며 CI에서 기계적으로 검증됩니다(`core`와 `port`는 `driver/*`나 `internal/transport/*`를 참조하지 않으며 드라이버 간 상호 참조도 금지됩니다). 자세한 내용은 영문 [ADR-0001](docs/adr/0001-layered-sdk-architecture.md)을 참고하세요.

## 드라이버 지원 매트릭스

12개의 독립 드라이버는 모두 병합 전 공개 `conformance` 계약 테스트 스위트를 통과해야 합니다.

| 드라이버 | 전송 계열 | 핵심 API | 카탈로그 및 히스토리 | 모델 및 설정 | 런타임 전제 조건 | 상태 |
| --- | --- | --- | --- | --- | --- | --- |
| `codex` | JSON-RPC (`app-server`) | 전체 지원 | 지원 | 지원 | 순수 Go + Codex CLI | 사용 가능 |
| `opencode` | HTTP REST + SSE (`serve`) | 전체 지원 | 지원 | 지원 | 순수 Go + OpenCode 2.x CLI | 사용 가능 |
| `grok` | ACP (`grok acp`) | 전체 지원 | 지원 | 지원 | 순수 Go + Grok CLI | 사용 가능 |
| `cursor` | ACP (`cursor-agent acp`) | 전체 지원 | 지원 | 지원 | 순수 Go + Cursor CLI | 사용 가능 |
| `antigravity` | ACP + 헤드리스 CLI | 전체 지원 | 지원 | 지원 | 순수 Go + Antigravity CLI | 사용 가능 |
| `pi` | 네이티브 stdio RPC | 전체 지원 | 지원 | 지원 | 순수 Go + Pi CLI | 사용 가능 |
| `claude` | 격리된 SDK 브리지 | 전체 지원 | 지원 | 지원 | Node.js >= 18.14.0 + Claude Agent SDK | 사용 가능 |
| `qwen` | ACP (`qwen --acp`) | 전체 지원 | 지원 | 지원 | 순수 Go + Qwen Code CLI (Node.js >= 22.0.0) | 사용 가능 |
| `kimi` | ACP (`kimi acp`) | 전체 지원 | 지원 | 지원 | 순수 Go + Kimi Code CLI v2 | 사용 가능 |
| `minimax` | ACP (`mcode acp --no-ptc`) | 전체 지원 | 지원 | 지원 | 순수 Go + MiniMax Code CLI (Node.js >= 22.19) | 사용 가능 |
| `goose` | ACP (`goose-acp`) | 전체 지원 | 지원 | 지원 | 순수 Go + Goose CLI (`goose-acp`, Linux glibc >= 2.28) | 사용 가능 |
| `mimo` | ACP (`mimo acp --pure`) | 전체 지원 | 지원 | 지원 | 순수 Go + MiMo Code CLI (`mimo`) | 사용 가능 |

네이티브 런타임이 지원하지 않는 선택 기능은 조용히 저하하거나 종료 상태를 위조하지 않고 항상 `core.ErrUnsupported`를 감싼 구조화 오류를 반환합니다. 자세한 내용은 영문 [ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md)을 참고하세요.

## 빠른 시작

**Go 1.24+**가 필요합니다. 20줄 미만의 Go 코드로 지원되는 에이전트를 실행할 수 있습니다:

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

## CLI 사용법

참조 CLI(`cmd/tabagent-core`, 첫 드라이버 배치와 함께 제공)는 드라이버 및 기능 매트릭스 조회, 모델/설정 확인, 스트리밍 대화, 승인 및 질의 응답, 실행 취소, 히스토리 조회를 시연합니다:

```bash
go run ./cmd/tabagent-core drivers
go run ./cmd/tabagent-core models --driver codex
go run ./cmd/tabagent-core chat --driver opencode --workdir . --prompt "Explain the package layout"
```

## 검증 및 엔지니어링 가드레일

로컬 `Makefile`과 GitHub Actions CI는 동일한 품질 게이트를 실행합니다:

```bash
make check          # 전체 정적 검사, 위생 검사, 단위/레이스 테스트, 크로스 빌드 실행
make test-race      # -race 및 리소스 누수 검증으로 전체 테스트 실행
make lint           # golangci-lint, go vet 및 순환 복잡도 검사
make check-arch     # 단방향 패키지 의존성 경계 검증
make check-hygiene  # 오픈소스 위생, 영문 규칙 및 8개 언어 README 동기화 검증
make build-matrix   # linux / darwin / windows (amd64 & arm64) 크로스 컴파일
```

## Docker 격리 검증

실제 에이전트 CLI를 대상으로 한 검증은 임시 Linux 컨테이너(`linux/arm64` 네이티브 또는 `linux/amd64`)에서 수행됩니다. 자격 증명은 읽기 전용으로 마운트되어 컨테이너 메모리 디렉터리(`tmpfs`, `0600`)로 복사되며 종료 시 자동 삭제됩니다. 호스트 설정은 절대 수정하지 않으며 독점 서드파티 CLI 바이너리도 저장소에 포함하지 않습니다:

```bash
scripts/docker-verify/run.sh --driver all --install-clis --dry-run
scripts/docker-verify/run.sh --driver codex --install-clis
```

## 기여 및 문서

- 아키텍처 결정 기록(영문): [ADR-0001](docs/adr/0001-layered-sdk-architecture.md), [ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md), [ADR-0003](docs/adr/0003-process-lifecycle-and-resource-isolation.md), [ADR-0004](docs/adr/0004-isolated-claude-bridge-and-docker-verification.md)
- 기여 및 새 드라이버 추가 가이드(영문): [CONTRIBUTING.md](CONTRIBUTING.md)
- 보안 정책(영문): [SECURITY.md](SECURITY.md)
- 변경 이력(영문): [CHANGELOG.md](CHANGELOG.md)

## 면책 조항 및 라이선스

**서드파티 면책 조항**: 이 프로젝트는 독립적인 오픈소스 SDK이며 OpenAI, Anthropic, xAI, Google, Cursor, Anomaly 또는 기타 상위 제공업체와 제휴, 보증 또는 후원 관계가 없습니다. 독점 서드파티 CLI 바이너리를 포함하거나 재배포하지 않으며, 사용자는 직접 계정/API 키를 준비하고 각 제공업체의 서비스 약관을 준수해야 합니다. 자세한 내용은 [NOTICE](NOTICE)를 참고하세요.

**라이선스**: MIT License. 자세한 내용은 [LICENSE](LICENSE)를 참고하세요.
