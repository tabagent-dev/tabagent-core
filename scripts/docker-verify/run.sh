#!/usr/bin/env bash
# Ephemeral isolated live verification runner for tabagent-core drivers.
# Host credentials are mounted read-only and staged into a container tmpfs.
set -eo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
IMAGE="tabagent-core-verify:local"
CREDS_HOME="home"

DRIVER=""
PLATFORM=""
CRED_DIR=""
BIN_DIR="${TABAGENT_AGENT_BIN_DIR:-}"
SDK_DIR="${TABAGENT_CLAUDE_SDK_DIR:-}"
REPORT_DIR=""
CACHE_DIR=""
INSTALL_CLIS=0
DRY_RUN=0
STARTED_CONTAINERS=()

usage() {
  cat <<'USAGE'
Usage: scripts/docker-verify/run.sh [flags]

Flags:
  --driver <all|codex|opencode|grok|cursor|antigravity|pi|claude|qwen|kimi|minimax|goose|mimo>
  --platform <linux/arm64|linux/amd64>
  --cred-dir <dir>      read-only credential directory (default: ~/.config/tabagent-core)
  --bin-dir <dir>       optional read-only host directory containing agent CLIs
  --sdk-dir <dir>       optional read-only directory containing @anthropic-ai/claude-agent-sdk
  --report-dir <dir>    optional host directory for sanitized JSON and Markdown reports
  --install-clis        fetch official Linux packages inside the ephemeral container
  --cache-dir <dir>     optional host cache directory for --install-clis (mounted read-write)
  --dry-run             print the planned commands without touching Docker or host state
  -h, --help            show this help
USAGE
}

detect_platform() {
  case "$(uname -m)" in
    arm64|aarch64) echo "linux/arm64" ;;
    *) echo "linux/amd64" ;;
  esac
}

model_for_driver() {
  case "$1" in
    codex) echo "gpt-6-luna" ;;
    opencode|pi) echo "opencode-go/deepseek-v4.1-flash" ;;
    claude) echo "haiku" ;;
    grok) echo "grok-4.6" ;;
    cursor) echo "default" ;;
    antigravity) echo "gemini-helium" ;;
    qwen) echo "qwen3.8-flash" ;;
    kimi) echo "kimi-k3.2-flash" ;;
    minimax) echo "custom_provider:opencode-go/minimax-m3.1-flash" ;;
    goose) echo "deepseek-v4.1-flash" ;;
    mimo) echo "opencode-go/mimo-v2.6-flash" ;;
  esac
}

effort_for_driver() {
  case "$1" in
    codex|grok|claude|antigravity|qwen|minimax) echo "medium" ;;
    opencode|pi) echo "high" ;;
    kimi) echo "low" ;;
    cursor) echo "" ;;
    goose) echo "high" ;;
    mimo) echo "" ;;
  esac
}

cred_files_for_driver() {
  case "$1" in
    codex)
      echo "opencode_go_api_key.txt:opencode_go_api_key.txt codex/auth.json:codex/auth.json auth.json:codex/auth.json"
      ;;
    opencode)
      echo "opencode_go_api_key.txt:opencode_go_api_key.txt opencode/auth.json:xdg/opencode/auth.json auth.json:xdg/opencode/auth.json"
      ;;
    grok)
      echo "grok_auth.json:${CREDS_HOME}/.grok/auth.json grok_auth.json:grok/auth.json grok/auth.json:grok/auth.json grok/auth.json:${CREDS_HOME}/.grok/auth.json auth.json:grok/auth.json"
      ;;
    cursor)
      echo "cursor_access_token.txt:cursor_access_token.txt cursor/auth.json:cursor/auth.json cursor/cli-config.json:cursor/cli-config.json auth.json:cursor/auth.json"
      ;;
    antigravity)
      echo "antigravity_auth.json:antigravity/antigravity_auth.json antigravity_auth.json:${CREDS_HOME}/.gemini/antigravity-cli/oauth_creds.json antigravity_auth.json:${CREDS_HOME}/.gemini/antigravity-cli/antigravity-oauth-token antigravity_auth.json:${CREDS_HOME}/.gemini/oauth_creds.json antigravity/oauth_creds.json:antigravity/antigravity_auth.json antigravity/oauth_creds.json:antigravity/oauth_creds.json antigravity/settings.json:antigravity/settings.json oauth_creds.json:antigravity/oauth_creds.json"
      ;;
    pi)
      echo "opencode_go_api_key.txt:opencode_go_api_key.txt pi/auth.json:pi/auth.json pi/models.json:pi/models.json auth.json:pi/auth.json"
      ;;
    claude)
      echo "opencode_go_api_key.txt:opencode_go_api_key.txt claude_settings.json:claude/settings.json claude/.credentials.json:claude/.credentials.json claude/settings.json:claude/settings.json .claude/.credentials.json:claude/.credentials.json"
      ;;
    qwen)
      echo "opencode_go_api_key.txt:opencode_go_api_key.txt qwen/settings.json:${CREDS_HOME}/.qwen/settings.json qwen_settings.json:${CREDS_HOME}/.qwen/settings.json"
      ;;
    kimi)
      echo "opencode_go_api_key.txt:opencode_go_api_key.txt kimi/config.toml:${CREDS_HOME}/.kimi-code/config.toml kimi_config.toml:${CREDS_HOME}/.kimi-code/config.toml"
      ;;
    minimax)
      echo "opencode_go_api_key.txt:opencode_go_api_key.txt minimax/config.yaml:${CREDS_HOME}/.minimax/config.yaml minimax_config.yaml:${CREDS_HOME}/.minimax/config.yaml"
      ;;
    goose)
      echo "opencode_go_api_key.txt:opencode_go_api_key.txt"
      ;;
    mimo)
      echo "opencode_go_api_key.txt:opencode_go_api_key.txt"
      ;;
  esac
}

cleanup() {
  local name
  for name in "${STARTED_CONTAINERS[@]}"; do
    docker rm -f "$name" >/dev/null 2>&1 || true
  done
}
trap cleanup EXIT INT TERM

need_value() {
  if [ "$#" -lt 2 ]; then
    echo "missing value for $1" >&2
    exit 2
  fi
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --driver)
      need_value "$@"
      DRIVER="$2"
      shift 2
      ;;
    --driver=*)
      DRIVER="${1#*=}"
      shift
      ;;
    --platform)
      need_value "$@"
      PLATFORM="$2"
      shift 2
      ;;
    --platform=*)
      PLATFORM="${1#*=}"
      shift
      ;;
    --cred-dir)
      need_value "$@"
      CRED_DIR="$2"
      shift 2
      ;;
    --cred-dir=*)
      CRED_DIR="${1#*=}"
      shift
      ;;
    --bin-dir)
      need_value "$@"
      BIN_DIR="$2"
      shift 2
      ;;
    --bin-dir=*)
      BIN_DIR="${1#*=}"
      shift
      ;;
    --sdk-dir)
      need_value "$@"
      SDK_DIR="$2"
      shift 2
      ;;
    --sdk-dir=*)
      SDK_DIR="${1#*=}"
      shift
      ;;
    --report-dir)
      need_value "$@"
      REPORT_DIR="$2"
      shift 2
      ;;
    --report-dir=*)
      REPORT_DIR="${1#*=}"
      shift
      ;;
    --cache-dir)
      need_value "$@"
      CACHE_DIR="$2"
      shift 2
      ;;
    --cache-dir=*)
      CACHE_DIR="${1#*=}"
      shift
      ;;
    --install-clis)
      INSTALL_CLIS=1
      shift
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

DRIVER="${DRIVER:-all}"
PLATFORM="${PLATFORM:-$(detect_platform)}"
CRED_DIR="${CRED_DIR:-$HOME/.config/tabagent-core}"

case "$DRIVER" in
  all|codex|opencode|grok|cursor|antigravity|pi|claude|qwen|kimi|minimax|goose|mimo) ;;
  *)
    echo "unsupported driver: $DRIVER" >&2
    exit 2
    ;;
esac

case "$PLATFORM" in
  linux/arm64|linux/amd64) ;;
  *)
    echo "unsupported platform: $PLATFORM" >&2
    exit 2
    ;;
esac

if [ -n "$BIN_DIR" ] && [ ! -d "$BIN_DIR" ]; then
  echo "bin directory not found: $BIN_DIR" >&2
  exit 2
fi
if [ -n "$SDK_DIR" ] && [ ! -d "$SDK_DIR" ]; then
  echo "sdk directory not found: $SDK_DIR" >&2
  exit 2
fi
if [ "$INSTALL_CLIS" = "1" ] && [ -n "$BIN_DIR" ]; then
  echo "cannot combine --bin-dir with --install-clis" >&2
  exit 2
fi
if [ -n "$CACHE_DIR" ]; then
  if [ "$INSTALL_CLIS" != "1" ]; then
    echo "--cache-dir requires --install-clis" >&2
    exit 2
  fi
  if [ -e "$CACHE_DIR" ] && [ ! -d "$CACHE_DIR" ]; then
    echo "cache path is not a directory: $CACHE_DIR" >&2
    exit 2
  fi
fi

if [ "$DRIVER" = "all" ]; then
  DRIVERS="codex opencode grok cursor antigravity pi claude qwen kimi minimax goose mimo"
else
  DRIVERS="$DRIVER"
fi

if [ "$DRY_RUN" = "1" ]; then
  echo "[dry-run] platform: $PLATFORM"
  echo "[dry-run] driver selection: $DRIVER"
  echo "[dry-run] credentials: $CRED_DIR mounted read-only; selected files staged to /run/creds tmpfs with mode 0600"
  if [ ! -d "$CRED_DIR" ]; then
    echo "[dry-run] note: credential directory does not exist on this host yet"
  fi
  if [ "$INSTALL_CLIS" = "1" ]; then
    if [ -n "$CACHE_DIR" ]; then
      echo "[dry-run] install-clis: enabled; host cache $CACHE_DIR mounted at /opt/agent-cache"
    else
      echo "[dry-run] install-clis: enabled; ephemeral cache /tmp/agent-cache"
    fi
  else
    echo "[dry-run] install-clis: disabled (pass --install-clis to fetch official packages inside the container)"
  fi
  echo "[dry-run] docker build --platform $PLATFORM -f scripts/docker-verify/Dockerfile -t $IMAGE ."
  for name in $DRIVERS; do
    model="$(model_for_driver "$name")"
    effort="$(effort_for_driver "$name")"
    echo "[dry-run] driver=$name model=$model effort=${effort:-none} install_clis=$INSTALL_CLIS"
    echo "[dry-run] docker run --rm --platform $PLATFORM --tmpfs /run/creds:rw,noexec,nosuid,size=16m,mode=0700 -v $CRED_DIR:/host-creds:ro -v $SCRIPT_DIR/container-run.sh:/opt/verify/container-run.sh:ro $IMAGE bash /opt/verify/container-run.sh"
  done
  echo "[dry-run] no credentials, configs, containers, or images were created or modified"
  exit 0
fi

if ! command -v docker >/dev/null 2>&1; then
  echo "docker is required for live verification" >&2
  exit 1
fi
if [ ! -d "$CRED_DIR" ]; then
  echo "credential directory not found: $CRED_DIR" >&2
  exit 1
fi
if [ -n "$REPORT_DIR" ]; then
  mkdir -p "$REPORT_DIR"
fi
if [ "$INSTALL_CLIS" = "1" ] && [ -n "$CACHE_DIR" ]; then
  mkdir -p "$CACHE_DIR"
fi

docker build --platform "$PLATFORM" -f "$SCRIPT_DIR/Dockerfile" -t "$IMAGE" "$REPO_ROOT"

for name in $DRIVERS; do
  model="$(model_for_driver "$name")"
  effort="$(effort_for_driver "$name")"
  cred_files="$(cred_files_for_driver "$name")"
  container_name="tabagent-verify-${name}-$$"

  echo "=== Verifying driver: $name (model=$model effort=${effort:-none}) ==="
  run_args=(--rm --name "$container_name" --platform "$PLATFORM"
    --tmpfs /run/creds:rw,noexec,nosuid,size=16m,mode=0700
    --tmpfs /tmp:rw,nosuid,nodev,size=512m,mode=1777
    -v "$CRED_DIR:/host-creds:ro"
    -v "$SCRIPT_DIR/container-run.sh:/opt/verify/container-run.sh:ro"
    -e "DRIVER=$name"
    -e "MODEL=$model"
    -e "EFFORT=$effort"
    -e "PLATFORM=$PLATFORM"
    -e "CRED_FILES=$cred_files"
  )

  if [ -n "$BIN_DIR" ]; then
    run_args+=(-v "$BIN_DIR:/opt/agent-bin:ro")
  fi
  if [ -n "$SDK_DIR" ]; then
    run_args+=(-v "$SDK_DIR:/opt/claude-sdk:ro" -e "SDK_PATH=/opt/claude-sdk")
  fi
  if [ "$INSTALL_CLIS" = "1" ]; then
    run_args+=(-e "INSTALL_CLIS=1"
      -v "$SCRIPT_DIR/install-clis.sh:/opt/verify/install-clis.sh:ro")
    if [ -n "$CACHE_DIR" ]; then
      run_args+=(-v "$CACHE_DIR:/opt/agent-cache:rw" -e "CACHE_DIR=/opt/agent-cache")
    else
      run_args+=(-e "CACHE_DIR=/tmp/agent-cache")
    fi
    if [ -n "$SDK_DIR" ]; then
      run_args+=(-e "SKIP_CLAUDE_SDK=1")
    else
      run_args+=(-e "SDK_PATH=/opt/claude-sdk/node_modules/@anthropic-ai/claude-agent-sdk")
    fi
  fi
  if [ -n "$REPORT_DIR" ]; then
    run_args+=(-v "$REPORT_DIR:/run/reports:rw" -e "REPORT_PATH=/run/reports/$name.json")
  else
    run_args+=(-e "REPORT_PATH=/tmp/reports/$name.json")
  fi

  for key in OPENAI_API_KEY ANTHROPIC_API_KEY ANTHROPIC_AUTH_TOKEN XAI_API_KEY GEMINI_API_KEY GOOGLE_API_KEY CURSOR_API_KEY OPENCODE_API_KEY PI_API_KEY QWEN_API_KEY KIMI_API_KEY MINIMAX_API_KEY TABAGENT_CLAUDE_MODELS_JSON TABAGENT_CLAUDE_BASE_URL TABAGENT_INSTALL_PI_HOOK TABAGENT_INSTALL_GROK_HOOK TABAGENT_INSTALL_CURSOR_HOOK TABAGENT_INSTALL_ANTIGRAVITY_HOOK TABAGENT_INSTALL_QWEN_HOOK TABAGENT_INSTALL_KIMI_HOOK TABAGENT_INSTALL_MINIMAX_HOOK TABAGENT_INSTALL_GOOSE_HOOK TABAGENT_INSTALL_MIMO_HOOK; do
    if [ -n "${!key:-}" ]; then
      run_args+=(-e "$key")
    fi
  done

  STARTED_CONTAINERS+=("$container_name")
  docker run "${run_args[@]}" "$IMAGE" bash /opt/verify/container-run.sh
done
