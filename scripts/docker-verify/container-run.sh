#!/usr/bin/env bash
# Runs inside the ephemeral verification container. All mutable credentials and
# generated runtime configs live under /run/creds tmpfs with private modes.
set -euo pipefail

export HOME=/run/creds/home
CREDS_HOME="$HOME"
mkdir -p /run/creds/home /run/creds/codex /run/creds/opencode /run/creds/xdg/opencode \
  /run/creds/grok /run/creds/cursor /run/creds/antigravity /run/creds/pi /run/creds/claude \
  /run/creds/qwen /run/creds/kimi /run/creds/minimax \
  /tmp/reports /tmp/work
chmod 700 /run/creds /run/creds/home

copy_secret() {
  local src="$1"
  local dest="$2"
  if [ -f "$src" ] && [ ! -e "$dest" ]; then
    mkdir -p "$(dirname "$dest")"
    chmod 700 "$(dirname "$dest")"
    install -m 600 "$src" "$dest"
  fi
}

read_secret_file() {
  local file="$1"
  if [ -s "$file" ]; then
    head -n 1 "$file" | tr -d '\r\n'
  fi
}

for pair in ${CRED_FILES:-}; do
  src="${pair%%:*}"
  dest="${pair#*:}"
  if [ -z "$src" ] || [ -z "$dest" ]; then
    continue
  fi
  copy_secret "/host-creds/$src" "/run/creds/$dest"
done

# Keep every staged credential directory private and every file user-only.
find /run/creds -type d -exec chmod 700 {} +
find /run/creds -type f -exec chmod 600 {} +

if [ -s /run/creds/opencode_go_api_key.txt ]; then
  export OPENCODE_API_KEY="$(read_secret_file /run/creds/opencode_go_api_key.txt)"
fi
if [ -s /run/creds/cursor_access_token.txt ]; then
  export CURSOR_API_KEY="$(read_secret_file /run/creds/cursor_access_token.txt)"
fi

codex_model="${MODEL:-gpt-6-luna}"
codex_effort="${EFFORT:-medium}"
opencode_model="${MODEL:-opencode-go/deepseek-v4.1-flash}"
pi_model="${MODEL:-opencode-go/deepseek-v4.1-flash}"
pi_effort="${EFFORT:-high}"
claude_effort="${EFFORT:-medium}"
qwen_model="${MODEL:-qwen3.8-flash}"
kimi_model="${MODEL:-kimi-k3.2-flash}"
minimax_model="${MODEL:-custom_provider:opencode-go/minimax-m3.1-flash}"
minimax_effort="${EFFORT:-medium}"
minimax_model_short="${minimax_model#custom_provider:opencode-go/}"

case "$DRIVER" in
  codex)
    cat > /run/creds/codex/config.toml <<EOF
model = "$codex_model"
model_provider = "opencode_go"
model_reasoning_effort = "$codex_effort"

[model_providers.opencode_go]
name = "OpenCode Go"
base_url = "https://opencode.ai/inference/go/openai/v1"
env_key = "OPENCODE_API_KEY"
wire_api = "responses"
EOF
    chmod 600 /run/creds/codex/config.toml
    export CODEX_HOME=/run/creds/codex
    ;;
  opencode)
    opencode_model_id="${opencode_model#*/}"
    cat > /run/creds/xdg/opencode/opencode.json <<EOF
{
  "\$schema": "https://opencode.ai/config.json",
  "model": "$opencode_model",
  "providers": {
    "opencode-go": {
      "name": "OpenCode Go",
      "env": ["OPENCODE_API_KEY"],
      "settings": {
        "baseURL": "https://opencode.ai/inference/go/v1",
        "apiKey": "{file:/run/creds/opencode_go_api_key.txt}"
      },
      "models": {
        "$opencode_model_id": {
          "modelID": "$opencode_model_id",
          "type": "chat",
          "name": "$opencode_model_id",
          "variants": [
            {"id": "default"},
            {"id": "low"},
            {"id": "medium"},
            {"id": "high"}
          ]
        }
      }
    }
  }
}
EOF
    chmod 600 /run/creds/xdg/opencode/opencode.json
    export XDG_CONFIG_HOME=/run/creds/xdg
    export OPENCODE_CONFIG=/run/creds/xdg/opencode/opencode.json
    ;;
  pi)
    pi_provider="opencode-go"
    pi_model_id="${pi_model#*/}"
    printf '{"$schema":"https://pi.dev/schemas/settings.schema.json","defaultProvider":"%s","defaultModel":"%s","defaultThinkingLevel":"%s"}\n' "$pi_provider" "$pi_model_id" "$pi_effort" > /run/creds/pi/settings.json
    chmod 600 /run/creds/pi/settings.json
    export PI_CODING_AGENT_DIR=/run/creds/pi
    export PI_CONFIG_DIR=/run/creds/pi
    ;;
  claude)
    if [ ! -f /run/creds/claude/settings.json ]; then
      printf '{"model":"%s","effort":"%s"}\n' "${MODEL:-haiku}" "$claude_effort" > /run/creds/claude/settings.json
      chmod 600 /run/creds/claude/settings.json
    fi
    if [ -s /run/creds/opencode_go_api_key.txt ]; then
      export ANTHROPIC_AUTH_TOKEN="$(read_secret_file /run/creds/opencode_go_api_key.txt)"
    fi
    export ANTHROPIC_BASE_URL="${TABAGENT_CLAUDE_BASE_URL:-https://opencode.ai/inference/go/anthropic}"
    export ANTHROPIC_DEFAULT_HAIKU_MODEL="claude-haiku-5-5"
    export CLAUDE_CONFIG_DIR=/run/creds/claude
    ;;
  grok)
    export GROK_CONFIG_DIR=/run/creds/grok
    if [ -f $CREDS_HOME/.grok/auth.json ]; then
      export GROK_AUTH_PATH=$CREDS_HOME/.grok/auth.json
    elif [ -f /run/creds/grok/auth.json ]; then
      export GROK_AUTH_PATH=/run/creds/grok/auth.json
    fi
    ;;
  cursor)
    export CURSOR_CONFIG_DIR=/run/creds/cursor
    if [ -s /run/creds/cursor_access_token.txt ]; then
      CURSOR_AUTH_TOKEN_VALUE="$(read_secret_file /run/creds/cursor_access_token.txt)"
      export CURSOR_AUTH_TOKEN="$CURSOR_AUTH_TOKEN_VALUE"
    fi
    ;;
  antigravity)
    mkdir -p $CREDS_HOME/.gemini/antigravity-cli
    chmod 700 $CREDS_HOME/.gemini $CREDS_HOME/.gemini/antigravity-cli
    if [ ! -f $CREDS_HOME/.gemini/antigravity-cli/settings.json ]; then
      printf '{"model":"%s","trustedWorkspaces":["/tmp/work","/tmp/work/antigravity"]}\n' "${MODEL}-${EFFORT}" > $CREDS_HOME/.gemini/antigravity-cli/settings.json
      chmod 600 $CREDS_HOME/.gemini/antigravity-cli/settings.json
    fi
    export AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1
    export AGY_UNIFIED_LOGINS=1
    ;;
  qwen)
    mkdir -p "$CREDS_HOME/.qwen"
    chmod 700 "$CREDS_HOME/.qwen"
    if [ ! -f "$CREDS_HOME/.qwen/settings.json" ]; then
      cat > "$CREDS_HOME/.qwen/settings.json" <<EOF
{
  "security": {"auth": {"selectedType": "openai"}},
  "model": {"name": "$qwen_model"},
  "outboundCorrelation": {"allowDynamicHeaderValues": true},
  "modelProviders": {
    "openai": [
      {
        "id": "$qwen_model",
        "name": "$qwen_model",
        "baseUrl": "https://opencode.ai/inference/go/openai/v1",
        "envKey": "OPENAI_API_KEY"
      }
    ]
  }
}
EOF
      chmod 600 "$CREDS_HOME/.qwen/settings.json"
    fi
    if [ -s /run/creds/opencode_go_api_key.txt ]; then
      export OPENAI_API_KEY="$(read_secret_file /run/creds/opencode_go_api_key.txt)"
    fi
    export OPENAI_BASE_URL="https://opencode.ai/inference/go/openai/v1"
    export OPENAI_MODEL="$qwen_model"
    export QWEN_DISABLE_AUTOMATIC_MEMORY=1
    ;;
  kimi)
    mkdir -p "$CREDS_HOME/.kimi-code"
    chmod 700 "$CREDS_HOME/.kimi-code"
    if [ ! -f "$CREDS_HOME/.kimi-code/config.toml" ] && [ -s /run/creds/opencode_go_api_key.txt ]; then
      kimi_key="$(read_secret_file /run/creds/opencode_go_api_key.txt)"
      cat > "$CREDS_HOME/.kimi-code/config.toml" <<EOF
default_model = "$kimi_model"

[providers.opencode_go]
type = "openai"
base_url = "https://opencode.ai/inference/go/openai/v1"
api_key = "$kimi_key"

[models."$kimi_model"]
provider = "opencode_go"
protocol = "openai"
model = "$kimi_model"
max_context_size = 262144
capabilities = ["thinking", "image_in", "tool_use"]
support_efforts = ["low", "high", "max"]
off_effort = "none"
EOF
      chmod 600 "$CREDS_HOME/.kimi-code/config.toml"
      unset kimi_key
    fi
    ;;
  minimax)
    mkdir -p "$CREDS_HOME/.minimax"
    chmod 700 "$CREDS_HOME/.minimax"
    if [ ! -f "$CREDS_HOME/.minimax/config.yaml" ] && [ -s /run/creds/opencode_go_api_key.txt ]; then
      minimax_key="$(read_secret_file /run/creds/opencode_go_api_key.txt)"
      cat > "$CREDS_HOME/.minimax/config.yaml" <<EOF
defaultModel: "$minimax_model"
offline: true
dataContribution:
  enabled: false
custom_provider:
  opencode-go:
    name: "OpenCode Go"
    api: "openai-completions"
    options:
      baseURL: "https://opencode.ai/inference/go/openai/v1"
      apiKey: "$minimax_key"
    models:
      $minimax_model_short:
        name: "$minimax_model_short"
        limit:
          context: 1000000
          output: 512000
        modalities:
          input:
            - text
            - image
        thinking:
          effortOptions:
            - none
            - low
            - medium
            - high
            - xhigh
          defaultEffort: "$minimax_effort"
EOF
      chmod 600 "$CREDS_HOME/.minimax/config.yaml"
      unset minimax_key
    fi
    export MCODE_OFFLINE=1
    export MCODE_DISABLE_TELEMETRY=1
    ;;
esac

if [ "${INSTALL_CLIS:-0}" = "1" ]; then
  install_args=(--platform "${PLATFORM:-linux/arm64}" --driver "$DRIVER"
    --prefix /opt/agent-bin --sdk-prefix /opt/claude-sdk
    --cache-dir "${CACHE_DIR:-/tmp/agent-cache}")
  if [ "${SKIP_CLAUDE_SDK:-0}" = "1" ]; then
    install_args+=(--skip-claude-sdk)
  fi
  bash /opt/verify/install-clis.sh "${install_args[@]}"
fi

export PATH="/opt/agent-bin/bin:/opt/agent-bin:$PATH"

cd /tmp/work
args=(--driver "$DRIVER" --workdir "/tmp/work/$DRIVER" --model "$MODEL" --report "$REPORT_PATH")
if [ -n "${EFFORT:-}" ]; then
  args+=(--effort "$EFFORT")
fi
if [ "$DRIVER" = "claude" ]; then
  args+=(--sdk-path "${SDK_PATH:-/opt/claude-sdk}")
fi
tabagent-liveverify "${args[@]}"
