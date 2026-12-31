#!/usr/bin/env bash
# Runs inside the ephemeral verification container. All mutable credentials and
# generated runtime configs live under /run/creds tmpfs with private modes.
set -euo pipefail

export HOME=/run/creds/home
CREDS_HOME="$HOME"
mkdir -p /run/creds/home /run/creds/codex /run/creds/opencode /run/creds/xdg/opencode \
  /run/creds/grok /run/creds/cursor /run/creds/antigravity /run/creds/pi /run/creds/claude \
  /run/creds/qwen /run/creds/kimi /run/creds/minimax /run/creds/goose /run/creds/mimo \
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

SESSION_PROXY_PID=""
SESSION_PROXY_PORT=""

cleanup_session_proxy() {
  if [ -n "$SESSION_PROXY_PID" ]; then
    kill "$SESSION_PROXY_PID" 2>/dev/null || true
    wait "$SESSION_PROXY_PID" 2>/dev/null || true
  fi
}
trap cleanup_session_proxy EXIT

# Verification-only loopback injector for CLIs that cannot add the
# x-opencode-session request header through their native config.
start_session_header_proxy() {
  local upstream="$1"
  local script="/run/creds/session-header-proxy.mjs"
  local port_file="/run/creds/session-header-proxy.port"
  if [ -n "$SESSION_PROXY_PID" ]; then
    return 0
  fi
  rm -f "$port_file"
  cat > "$script" <<'NODE'
import http from "node:http";
import https from "node:https";
import crypto from "node:crypto";
import { writeFileSync } from "node:fs";

const [portFile, upstreamRaw] = process.argv.slice(2);
const upstream = new URL(upstreamRaw);
const basePath = upstream.pathname.replace(/\/$/, "");

function sessionKey(body) {
  try {
    const parsed = JSON.parse(body.toString("utf8"));
    if (parsed && typeof parsed.prompt_cache_key === "string" && parsed.prompt_cache_key.trim() !== "") {
      return parsed.prompt_cache_key.trim();
    }
  } catch {}
  return crypto.randomUUID();
}

const server = http.createServer((req, res) => {
  const chunks = [];
  req.on("data", (chunk) => chunks.push(chunk));
  req.on("end", () => {
    const body = Buffer.concat(chunks);
    const target = new URL(upstream.toString());
    const queryIndex = req.url.indexOf("?");
    target.pathname = basePath + (queryIndex === -1 ? req.url : req.url.slice(0, queryIndex));
    target.search = queryIndex === -1 ? "" : req.url.slice(queryIndex);
    const headers = { ...req.headers };
    delete headers.host;
    headers["content-length"] = String(body.length);
    if (!headers["x-opencode-session"]) {
      headers["x-opencode-session"] = sessionKey(body);
    }
    const transport = target.protocol === "https:" ? https : http;
    const upstreamReq = transport.request(target, { method: req.method, headers }, (upstreamRes) => {
      res.writeHead(upstreamRes.statusCode ?? 502, upstreamRes.headers);
      upstreamRes.pipe(res);
    });
    upstreamReq.on("error", () => {
      res.writeHead(502, { "content-type": "text/plain" });
      res.end("upstream request failed");
    });
    upstreamReq.end(body);
  });
});

server.listen(0, "127.0.0.1", () => {
  writeFileSync(portFile, String(server.address().port), { mode: 0o600 });
});
process.on("SIGTERM", () => server.close(() => process.exit(0)));
NODE
  chmod 600 "$script"
  node "$script" "$port_file" "$upstream" &
  SESSION_PROXY_PID=$!
  local attempt
  for attempt in $(seq 1 100); do
    if [ -s "$port_file" ]; then
      SESSION_PROXY_PORT="$(cat "$port_file")"
      return 0
    fi
    sleep 0.05
  done
  echo "failed to start verification session header proxy" >&2
  return 1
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
        "name": "Qwen 3.8 Flash",
        "baseUrl": "https://opencode.ai/inference/go/openai/v1",
        "envKey": "OPENAI_API_KEY",
        "generationConfig": {
          "customHeaders": {
            "x-opencode-session": "\${session_id}"
          }
        }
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
      start_session_header_proxy "https://opencode.ai/inference/go/openai/v1"
      kimi_key="$(read_secret_file /run/creds/opencode_go_api_key.txt)"
      cat > "$CREDS_HOME/.kimi-code/config.toml" <<EOF
default_model = "$kimi_model"

[providers.opencode_go]
type = "openai"
base_url = "http://127.0.0.1:${SESSION_PROXY_PORT}"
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
  goose)
    export GOOSE_PATH_ROOT=/run/creds/goose
    mkdir -p "$GOOSE_PATH_ROOT/config" "$GOOSE_PATH_ROOT/data" "$GOOSE_PATH_ROOT/state" "$GOOSE_PATH_ROOT/.agents"
    chmod 700 "$GOOSE_PATH_ROOT" "$GOOSE_PATH_ROOT/config" "$GOOSE_PATH_ROOT/data" "$GOOSE_PATH_ROOT/state" "$GOOSE_PATH_ROOT/.agents"
    goose_key=""
    if [ -s /run/creds/opencode_go_api_key.txt ]; then
      goose_key="$(read_secret_file /run/creds/opencode_go_api_key.txt)"
    fi
    cat > "$GOOSE_PATH_ROOT/config/config.yaml" <<EOF
GOOSE_PROVIDER: opencode_go
GOOSE_MODEL: deepseek-v4.1-flash
GOOSE_DISABLE_KEYRING: true
GOOSE_TELEMETRY_ENABLED: false
GOOSE_DISABLE_SESSION_NAMING: true
GOOSE_MODE: approve
slash_commands: []
extensions:
  todo:
    enabled: true
    type: platform
    name: todo
EOF
    chmod 600 "$GOOSE_PATH_ROOT/config/config.yaml"
    if [ -n "$goose_key" ]; then
      cat > "$GOOSE_PATH_ROOT/config/secrets.yaml" <<EOF
OPENCODE_API_KEY: "$goose_key"
EOF
      chmod 600 "$GOOSE_PATH_ROOT/config/secrets.yaml"
      unset goose_key
    fi
    export GOOSE_DISABLE_KEYRING=true
    export GOOSE_TELEMETRY_OFF=1
    export GOOSE_DISABLE_SESSION_NAMING=true
    export GOOSE_MODE=approve
    ;;
  mimo)
    export MIMOCODE_HOME=/run/creds/mimo
    mkdir -p "$MIMOCODE_HOME/config" "$MIMOCODE_HOME/data" "$MIMOCODE_HOME/cache" "$MIMOCODE_HOME/state"
    chmod 700 "$MIMOCODE_HOME" "$MIMOCODE_HOME/config" "$MIMOCODE_HOME/data" "$MIMOCODE_HOME/cache" "$MIMOCODE_HOME/state"
    mimo_key=""
    if [ -s /run/creds/opencode_go_api_key.txt ]; then
      mimo_key="$(read_secret_file /run/creds/opencode_go_api_key.txt)"
    fi
    cat > "$MIMOCODE_HOME/config/mimocode.json" <<EOF
{
  "model": "opencode-go/mimo-v2.6-flash",
  "provider": {
    "opencode-go": {
      "name": "OpenCode Go",
      "npm": "@ai-sdk/openai-compatible",
      "options": {
        "baseURL": "https://opencode.ai/zen/go/v1",
        "apiKey": "{file:/run/creds/opencode_go_api_key.txt}"
      },
      "models": {
        "mimo-v2.6-flash": {
          "name": "mimo-v2.6-flash",
          "limit": {"context": 262144, "output": 32768}
        }
      }
    }
  }
}
EOF
    chmod 600 "$MIMOCODE_HOME/config/mimocode.json"
    if [ -n "$mimo_key" ]; then
      cat > "$MIMOCODE_HOME/data/auth.json" <<EOF
{"opencode-go": {"type": "api", "key": "$mimo_key"}}
EOF
      chmod 600 "$MIMOCODE_HOME/data/auth.json"
      unset mimo_key
    fi
    export MIMOCODE_DISABLE_AUTOUPDATE=1
    export MIMOCODE_ENABLE_ANALYSIS=false
    export MIMOCODE_ENABLE_QUESTION_TOOL=false
    export MIMOCODE_MCP_TOOL_SEARCH=0
    export MIMOCODE_DISABLE_CLAUDE_CODE=1
    export MIMOCODE_DISABLE_LSP_DOWNLOAD=1
    export MIMOCODE_DISABLE_PROVIDER_ENV=1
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
