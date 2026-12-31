<!-- lang-nav:start -->
[English](README.md) | [简体中文](README.zh-CN.md) | [繁體中文](README.zh-TW.md) | [한국어](README.ko.md) | [日本語](README.ja.md) | **Français** | [Deutsch](README.de.md) | [Русский](README.ru.md)
<!-- lang-nav:end -->

# tabagent-core

`tabagent-core` est un SDK Go sous licence MIT conçu pour piloter les principaux AI Coding Agents via une architecture en couches unifiée et pilotée par la vérification. Ce dépôt constitue la couche d'adaptation open-source d'AI Coding Agents de [TabAgent](https://www.tabagent.dev).

## Présentation

Les AI Coding Agents modernes exposent des transports incompatibles (JSON-RPC sur stdio, serveurs HTTP/SSE locaux, ACP, RPC natifs et ponts SDK) ainsi que des cycles de vie de processus délicats. `tabagent-core` les unifie en trois couches claires :

- **API minimale (`core`)** : zéro dépendance lourde. Création/reprise de session, flux d'événements unifié (deltas de texte, résumés de raisonnement, progression des outils, résultats terminaux), callbacks d'approbation et de questions dynamiques, annulation de tour, chaînes d'erreurs structurées `%w`, `ErrUnsupported` explicite et déclarations de capacités.
- **Ports optionnels (`port`)** : interfaces optionnelles neutres pour la pagination du catalogue de sessions, la lecture d'historique à froid, les catalogues de modèles/compétences et paramètres d'exécution, l'annulation/fork/compaction, l'observation des sous-agents et tâches en arrière-plan, la lecture de quotas et les hooks génériques d'extensions/MCP.
- **Runtime de processus gérés (`runtime/process`)** : gestion réutilisable du cycle de vie des sous-processus avec arrêt par groupe de processus, propagation de l'annulation de contexte, arrêt gracieux, recyclage des pools inactifs et attribution des plantages sans processus orphelins ni fuites de goroutines.
- **Garde-fous d'ingénierie** : suite publique de conformité (`conformance`), contrôle mécanique des dépendances de paquets, détection de courses (`-race`), plafond de complexité cyclomatique, compilation croisée et contrôles automatisés d'hygiène du dépôt.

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

Le sens des dépendances est strictement unidirectionnel et vérifié automatiquement en CI : `core` et `port` n'importent jamais `driver/*` ni `internal/transport/*`, et les pilotes ne s'importent jamais entre eux. Voir [ADR-0001](docs/adr/0001-layered-sdk-architecture.md) (en anglais).

## Matrice de prise en charge des pilotes

Les 12 pilotes indépendants sont vérifiés par la suite publique `conformance` avant fusion.

| Pilote | Famille de transport | API core | Catalogue & Historique | Modèles & Paramètres | Prérequis d'exécution | Statut |
| --- | --- | --- | --- | --- | --- | --- |
| `codex` | JSON-RPC (`app-server`) | Complet | Pris en charge | Pris en charge | Go pur + Codex CLI | Disponible |
| `opencode` | HTTP REST + SSE (`serve`) | Complet | Pris en charge | Pris en charge | Go pur + OpenCode 2.x CLI | Disponible |
| `grok` | ACP (`grok acp`) | Complet | Pris en charge | Pris en charge | Go pur + Grok CLI | Disponible |
| `cursor` | ACP (`cursor-agent acp`) | Complet | Pris en charge | Pris en charge | Go pur + Cursor CLI | Disponible |
| `antigravity` | ACP + CLI headless | Complet | Pris en charge | Pris en charge | Go pur + Antigravity CLI | Disponible |
| `pi` | RPC natif stdio | Complet | Pris en charge | Pris en charge | Go pur + Pi CLI | Disponible |
| `claude` | Pont SDK isolé | Complet | Pris en charge | Pris en charge | Node.js >= 18.14.0 + Claude Agent SDK | Disponible |
| `qwen` | ACP (`qwen --acp`) | Complet | Pris en charge | Pris en charge | Go pur + Qwen Code CLI (Node.js >= 22.0.0) | Disponible |
| `kimi` | ACP (`kimi acp`) | Complet | Pris en charge | Pris en charge | Go pur + Kimi Code CLI v2 | Disponible |
| `minimax` | ACP (`mcode acp --no-ptc`) | Complet | Pris en charge | Pris en charge | Go pur + MiniMax Code CLI (Node.js >= 22.19) | Disponible |
| `goose` | ACP (`goose-acp`) | Complet | Pris en charge | Pris en charge | Go pur + Goose CLI (`goose-acp`, Linux glibc >= 2.28) | Disponible |
| `mimo` | ACP (`mimo acp --pure`) | Complet | Pris en charge | Pris en charge | Go pur + MiMo Code CLI (`mimo`) | Disponible |

Les capacités optionnelles non prises en charge par un runtime natif retournent toujours une erreur structurée encapsulant `core.ErrUnsupported`, sans dégradation silencieuse ni état terminal fabriqué. Voir [ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md) (en anglais).

## Démarrage rapide

Nécessite **Go 1.24+**. Pilotez un agent en moins de 20 lignes de Go :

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

## Utilisation de la CLI

Une CLI de référence (`cmd/tabagent-core`, introduite avec le premier lot de pilotes) illustre la liste des pilotes et capacités, l'inspection des modèles/paramètres, le dialogue en streaming, les réponses d'approbation/question, l'annulation et la lecture d'historique :

```bash
go run ./cmd/tabagent-core drivers
go run ./cmd/tabagent-core models --driver codex
go run ./cmd/tabagent-core chat --driver opencode --workdir . --prompt "Explain the package layout"
```

## Vérification et garde-fous d'ingénierie

Les contrôles locaux (`Makefile`) et GitHub Actions CI exécutent exactement les mêmes portes qualité :

```bash
make check          # Exécute tous les contrôles statiques, d'hygiène, tests -race et builds
make test-race      # Exécute la suite de tests avec -race et assertions anti-fuite
make lint           # Exécute golangci-lint, go vet et le contrôle de complexité
make check-arch     # Vérifie les frontières unidirectionnelles des paquets
make check-hygiene  # Vérifie l'hygiène open-source, l'anglais et les 8 README
make build-matrix   # Compilation croisée linux / darwin / windows (amd64 & arm64)
```

## Vérification isolée avec Docker

Les tests réels contre les CLI s'exécutent dans des conteneurs Linux éphémères (`linux/arm64` natif ou `linux/amd64`) avec montage en lecture seule des identifiants copiés en mémoire (`tmpfs`, `0600`) et destruction automatique à la sortie. Aucune configuration hôte n'est modifiée et aucun binaire propriétaire tiers n'est inclus dans le dépôt :

```bash
scripts/docker-verify/run.sh --driver all --install-clis --dry-run
scripts/docker-verify/run.sh --driver codex --install-clis
```

## Contribuer et documentation

- Décisions d'architecture (anglais) : [ADR-0001](docs/adr/0001-layered-sdk-architecture.md), [ADR-0002](docs/adr/0002-error-contract-and-capability-declarations.md), [ADR-0003](docs/adr/0003-process-lifecycle-and-resource-isolation.md), [ADR-0004](docs/adr/0004-isolated-claude-bridge-and-docker-verification.md)
- Guide de contribution et d'ajout de pilote (anglais) : [CONTRIBUTING.md](CONTRIBUTING.md)
- Politique de sécurité (anglais) : [SECURITY.md](SECURITY.md)
- Journal des modifications (anglais) : [CHANGELOG.md](CHANGELOG.md)

## Avertissement et licence

**Avertissement tiers** : Ce projet est un SDK open-source indépendant et n'est ni affilié, ni approuvé, ni sponsorisé par OpenAI, Anthropic, xAI, Google, Cursor, Anomaly ou tout autre fournisseur tiers. Il n'inclut ni ne redistribue de binaires propriétaires tiers. Les utilisateurs doivent fournir leurs propres comptes/clés API et respecter les conditions de service de chaque fournisseur. Voir [NOTICE](NOTICE).

**Licence** : Licence MIT. Voir [LICENSE](LICENSE).
