#!/usr/bin/env bash
# Fetches official Linux agent packages on demand inside the ephemeral
# verification container. Proprietary binaries are never committed to git.
set -euo pipefail

PREFIX="/opt/agent-bin"
SDK_PREFIX="/opt/claude-sdk"
CACHE_DIR="/tmp/agent-cache"
PLATFORM=""
DRIVER="all"
SKIP_CLAUDE_SDK=0
DRY_RUN=0

usage() {
  cat <<'USAGE'
Usage: scripts/docker-verify/install-clis.sh [flags]

Flags:
  --driver <all|codex|opencode|grok|cursor|antigravity|pi|claude|qwen|kimi|minimax|goose|mimo>
  --platform <linux/arm64|linux/amd64>
  --prefix <dir>          install prefix for agent CLIs (default: /opt/agent-bin)
  --sdk-prefix <dir>      install prefix for @anthropic-ai/claude-agent-sdk (default: /opt/claude-sdk)
  --cache-dir <dir>       download and npm cache directory (default: /tmp/agent-cache)
  --skip-claude-sdk       do not install the Claude Agent SDK package
  --dry-run               print planned install actions without network access
  -h, --help              show this help

Official package sources:
  codex       npm @openai/codex
  opencode    npm @opencode/cli
  claude      npm @anthropic-ai/claude-agent-sdk
  pi          https://github.com/earendil-works/pi/releases
  grok        https://x.ai/cli/ official Linux release archive
  cursor      https://downloads.cursor.com/lab/ official Linux release archive
  antigravity https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/
  qwen        npm @qwen-code/qwen-code
  kimi        https://code.kimi.ai/kimi-code/ or https://code.kimi.com/kimi-code/ official native binary
  minimax     npm @minimax-ai/code
  goose       https://github.com/aaif-goose/goose official Linux release archive
  mimo        https://github.com/XiaomiMiMo/MiMo-Code official Linux release archive

Official release hooks can override built-in downloads:
  TABAGENT_INSTALL_PI_HOOK
  TABAGENT_INSTALL_GROK_HOOK
  TABAGENT_INSTALL_CURSOR_HOOK
  TABAGENT_INSTALL_ANTIGRAVITY_HOOK
  TABAGENT_INSTALL_QWEN_HOOK
  TABAGENT_INSTALL_KIMI_HOOK
  TABAGENT_INSTALL_MINIMAX_HOOK
  TABAGENT_INSTALL_GOOSE_HOOK
  TABAGENT_INSTALL_MIMO_HOOK
Each hook is a shell command run inside the container with PREFIX, PLATFORM,
and CACHE_DIR exported.
USAGE
}

detect_platform() {
  case "$(uname -m)" in
    arm64|aarch64) echo "linux/arm64" ;;
    *) echo "linux/amd64" ;;
  esac
}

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
    --prefix)
      need_value "$@"
      PREFIX="$2"
      shift 2
      ;;
    --prefix=*)
      PREFIX="${1#*=}"
      shift
      ;;
    --sdk-prefix)
      need_value "$@"
      SDK_PREFIX="$2"
      shift 2
      ;;
    --sdk-prefix=*)
      SDK_PREFIX="${1#*=}"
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
    --skip-claude-sdk)
      SKIP_CLAUDE_SDK=1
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

PLATFORM="${PLATFORM:-$(detect_platform)}"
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

wants() {
  [ "$DRIVER" = "all" ] || [ "$DRIVER" = "$1" ]
}

fetch_url() {
  local url="$1"
  local dest="$2"
  if [ -s "$dest" ]; then
    return
  fi
  mkdir -p "$(dirname "$dest")"
  local partial="${dest}.part"
  rm -f "$partial"
  curl -fsSL --retry 3 --connect-timeout 20 --max-time 900 -o "$partial" "$url"
  mv "$partial" "$dest"
}

sha256_hex() {
  sha256sum "$1" | awk '{print tolower($1)}'
}

sha512_hex() {
  sha512sum "$1" | awk '{print tolower($1)}'
}

install_npm_global() {
  local pkg="$1"
  echo "[install-clis] npm global package: $pkg (platform=$PLATFORM)"
  if [ "$DRY_RUN" = "1" ]; then
    return
  fi
  mkdir -p "$PREFIX"
  npm install --global --prefix "$PREFIX" --cache "$CACHE_DIR/npm" --no-audit --no-fund "$pkg"
}

install_claude_sdk() {
  echo "[install-clis] npm SDK package: @anthropic-ai/claude-agent-sdk (platform=$PLATFORM)"
  if [ "$DRY_RUN" = "1" ]; then
    return
  fi
  mkdir -p "$SDK_PREFIX"
  npm install --prefix "$SDK_PREFIX" --cache "$CACHE_DIR/npm" --no-audit --no-fund \
    --no-save --package-lock=false @anthropic-ai/claude-agent-sdk
}

run_release_hook() {
  local name="$1"
  local env_name="$2"
  local hook_var="TABAGENT_INSTALL_${env_name}_HOOK"
  local hook="${!hook_var:-}"
  if [ -z "$hook" ]; then
    return 1
  fi
  echo "[install-clis] running official release hook for $name (platform=$PLATFORM)"
  if [ "$DRY_RUN" = "1" ]; then
    return 0
  fi
  PATH="$PREFIX/bin:$PREFIX:$PATH" PREFIX="$PREFIX" PLATFORM="$PLATFORM" CACHE_DIR="$CACHE_DIR" \
    bash -c "$hook"
  return 0
}

install_pi() {
  if run_release_hook pi PI; then
    return
  fi
  echo "[install-clis] downloading official pi Linux release (platform=$PLATFORM)"
  if [ "$DRY_RUN" = "1" ]; then
    echo "[install-clis] pi release: https://github.com/earendil-works/pi/releases"
    return
  fi
  local arch tag asset cache_sums expected actual archive
  case "$PLATFORM" in
    linux/arm64) arch="arm64" ;;
    linux/amd64) arch="x64" ;;
  esac
  tag=$(curl -fsSLI -o /dev/null -w '%{url_effective}' https://github.com/earendil-works/pi/releases/latest | sed 's#.*/tag/##')
  if [ -z "$tag" ]; then
    echo "failed to resolve latest pi release tag" >&2
    exit 1
  fi
  asset="pi-linux-${arch}.tar.gz"
  archive="$CACHE_DIR/downloads/pi-${tag}-linux-${arch}.tar.gz"
  fetch_url "https://github.com/earendil-works/pi/releases/download/${tag}/${asset}" "$archive"
  cache_sums="$CACHE_DIR/downloads/pi-${tag}-SHA256SUMS"
  fetch_url "https://github.com/earendil-works/pi/releases/download/${tag}/SHA256SUMS" "$cache_sums"
  expected=$(grep -E "[ *]${asset}$" "$cache_sums" | awk '{print tolower($1)}' | head -1)
  actual=$(sha256_hex "$archive")
  if [ -n "$expected" ] && [ "$expected" != "$actual" ]; then
    echo "pi checksum verification failed" >&2
    exit 1
  fi
  rm -rf "$PREFIX/pi"
  mkdir -p "$PREFIX/pi" "$PREFIX/bin"
  tar --strip-components=1 -xzf "$archive" -C "$PREFIX/pi"
  chmod +x "$PREFIX/pi/pi"
  ln -sf ../pi/pi "$PREFIX/bin/pi"
}

install_grok() {
  if run_release_hook grok GROK; then
    return
  fi
  echo "[install-clis] downloading official grok Linux release (platform=$PLATFORM)"
  if [ "$DRY_RUN" = "1" ]; then
    echo "[install-clis] grok release: https://x.ai/cli/"
    return
  fi
  local arch version url fallback archive
  case "$PLATFORM" in
    linux/arm64) arch="aarch64" ;;
    linux/amd64) arch="x86_64" ;;
  esac
  version=$(curl -fsSL --retry 3 --connect-timeout 20 --max-time 60 https://x.ai/cli/stable | tr -d '\r\n ')
  if [ -z "$version" ]; then
    echo "failed to resolve latest grok version" >&2
    exit 1
  fi
  url="https://x.ai/cli/grok-${version}-linux-${arch}"
  fallback="https://storage.googleapis.com/grok-build-public-artifacts/cli/grok-${version}-linux-${arch}"
  archive="$CACHE_DIR/downloads/grok-${version}-linux-${arch}"
  if ! fetch_url "$url" "$archive"; then
    fetch_url "$fallback" "$archive"
  fi
  mkdir -p "$PREFIX/bin"
  install -m 0755 "$archive" "$PREFIX/bin/grok"
  ln -sf grok "$PREFIX/bin/agent"
}

install_cursor() {
  if run_release_hook cursor CURSOR; then
    return
  fi
  echo "[install-clis] downloading official cursor-agent Linux release (platform=$PLATFORM)"
  if [ "$DRY_RUN" = "1" ]; then
    echo "[install-clis] cursor release: https://downloads.cursor.com/lab/"
    return
  fi
  local arch script template url version archive sha_file expected actual
  case "$PLATFORM" in
    linux/arm64) arch="arm64" ;;
    linux/amd64) arch="x64" ;;
  esac
  script="$CACHE_DIR/downloads/cursor-install.sh"
  fetch_url "https://cursor.com/install" "$script"
  template=$(sed -n 's/^DOWNLOAD_URL="\(.*\)"$/\1/p' "$script" | head -1)
  if [ -z "$template" ]; then
    echo "failed to resolve cursor download template" >&2
    exit 1
  fi
  url=$(printf '%s' "$template" | sed -e 's/${OS}/linux/g' -e "s/\${ARCH}/${arch}/g")
  version=$(printf '%s' "$url" | sed -E 's#.*/lab/([^/]+)/.*#\1#')
  archive="$CACHE_DIR/downloads/cursor-agent-${version}-linux-${arch}.tar.gz"
  fetch_url "$url" "$archive"
  sha_file="${archive}.sha256"
  fetch_url "${url}.sha256" "$sha_file"
  expected=$(awk '{print tolower($1)}' "$sha_file" | head -1)
  actual=$(sha256_hex "$archive")
  if [ -z "$expected" ] || [ "$expected" != "$actual" ]; then
    echo "cursor checksum verification failed" >&2
    exit 1
  fi
  rm -rf "$PREFIX/cursor-agent"
  mkdir -p "$PREFIX/cursor-agent" "$PREFIX/bin"
  tar --strip-components=1 -xzf "$archive" -C "$PREFIX/cursor-agent"
  chmod +x "$PREFIX/cursor-agent/cursor-agent"
  ln -sf ../cursor-agent/cursor-agent "$PREFIX/bin/cursor-agent"
  ln -sf ../cursor-agent/cursor-agent "$PREFIX/bin/agent"
}

install_antigravity() {
  if run_release_hook antigravity ANTIGRAVITY; then
    return
  fi
  echo "[install-clis] downloading official antigravity CLI Linux release (platform=$PLATFORM)"
  if [ "$DRY_RUN" = "1" ]; then
    echo "[install-clis] antigravity manifest: https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/"
    return
  fi
  local manifest_platform manifest manifest_file url version archive expected actual
  case "$PLATFORM" in
    linux/arm64) manifest_platform="linux_arm64" ;;
    linux/amd64) manifest_platform="linux_amd64" ;;
  esac
  manifest_file="$CACHE_DIR/downloads/antigravity-manifest-${manifest_platform}.json"
  fetch_url "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/${manifest_platform}.json" "$manifest_file"
  manifest=$(cat "$manifest_file")
  version=$(printf '%s' "$manifest" | sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -1)
  url=$(printf '%s' "$manifest" | sed -n 's/.*"url"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -1)
  if [ -z "$url" ]; then
    echo "failed to resolve antigravity download URL" >&2
    exit 1
  fi
  archive="$CACHE_DIR/downloads/antigravity-${version}-${manifest_platform}.tar.gz"
  fetch_url "$url" "$archive"
  expected=$(printf '%s' "$manifest" | sed -n 's/.*"sha512"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -1)
  if [ -n "$expected" ]; then
    actual=$(sha512_hex "$archive")
    if [ "$expected" != "$actual" ]; then
      echo "antigravity checksum verification failed" >&2
      exit 1
    fi
  fi
  mkdir -p "$PREFIX/bin"
  rm -f "$PREFIX/bin/antigravity"
  tar -xzf "$archive" -C "$PREFIX/bin"
  chmod +x "$PREFIX/bin/antigravity"
  ln -sf antigravity "$PREFIX/bin/agy"
}

install_kimi() {
  if run_release_hook kimi KIMI; then
    return
  fi
  echo "[install-clis] downloading official Kimi Code CLI Linux release (platform=$PLATFORM)"
  if [ "$DRY_RUN" = "1" ]; then
    echo "[install-clis] kimi release: https://code.kimi.ai/kimi-code/"
    return
  fi
  local manifest_platform mirror version manifest_file downloaded filename checksum url archive actual extracted
  case "$PLATFORM" in
    linux/arm64) manifest_platform="linux-arm64" ;;
    linux/amd64) manifest_platform="linux-x64" ;;
  esac
  version=""
  for mirror in code.kimi.ai code.kimi.com; do
    if version=$(curl -fsSL --retry 3 --connect-timeout 20 --max-time 60 "https://${mirror}/kimi-code/latest" | tr -d '\r\n '); then
      if [ -n "$version" ]; then
        break
      fi
    fi
    version=""
  done
  if [ -z "$version" ]; then
    echo "failed to resolve latest kimi version" >&2
    exit 1
  fi
  manifest_file="$CACHE_DIR/downloads/kimi-manifest-${version}-${manifest_platform}.json"
  downloaded=0
  for mirror in code.kimi.ai code.kimi.com; do
    if curl -fsSL --retry 3 --connect-timeout 20 --max-time 60 "https://${mirror}/kimi-code/binaries/${version}/manifest.json" -o "${manifest_file}.part"; then
      mv "${manifest_file}.part" "$manifest_file"
      downloaded=1
      break
    fi
    rm -f "${manifest_file}.part"
  done
  if [ "$downloaded" != "1" ]; then
    echo "failed to download kimi manifest" >&2
    exit 1
  fi
  filename=$(node -e 'const fs=require("fs");const m=JSON.parse(fs.readFileSync(process.argv[1],"utf8"));const a=(m.platforms||{})[process.argv[2]]||{};if(!a.filename||!a.checksum)process.exit(1);process.stdout.write(String(a.filename));' "$manifest_file" "$manifest_platform")
  checksum=$(node -e 'const fs=require("fs");const m=JSON.parse(fs.readFileSync(process.argv[1],"utf8"));const a=(m.platforms||{})[process.argv[2]]||{};if(!a.filename||!a.checksum)process.exit(1);process.stdout.write(String(a.checksum));' "$manifest_file" "$manifest_platform")
  checksum=$(printf '%s' "$checksum" | tr '[:upper:]' '[:lower:]')
  url="https://${mirror}/kimi-code/binaries/${version}/${filename}"
  archive="$CACHE_DIR/downloads/kimi-${version}-${manifest_platform}"
  fetch_url "$url" "$archive"
  actual=$(sha256_hex "$archive")
  if [ -z "$checksum" ] || [ "$checksum" != "$actual" ]; then
    echo "kimi checksum verification failed" >&2
    exit 1
  fi
  mkdir -p "$PREFIX/bin"
  if gzip -t "$archive" >/dev/null 2>&1; then
    rm -rf "$PREFIX/kimi"
    mkdir -p "$PREFIX/kimi"
    tar -xzf "$archive" -C "$PREFIX/kimi"
    extracted=$(find "$PREFIX/kimi" -type f -name kimi -print -quit)
    if [ -z "$extracted" ]; then
      echo "kimi archive missing expected executable" >&2
      exit 1
    fi
    chmod +x "$extracted"
    ln -sf "$extracted" "$PREFIX/bin/kimi"
  else
    install -m 0755 "$archive" "$PREFIX/bin/kimi"
  fi
}

install_goose() {
  if run_release_hook goose GOOSE; then
    return
  fi
  echo "[install-clis] downloading official goose-acp Linux release (platform=$PLATFORM)"
  if [ "$DRY_RUN" = "1" ]; then
    echo "[install-clis] goose release: https://github.com/aaif-goose/goose/releases"
    return
  fi
  local arch version asset url archive extracted
  case "$PLATFORM" in
    linux/arm64) arch="aarch64" ;;
    linux/amd64) arch="x86_64" ;;
  esac
  version="${GOOSE_VERSION:-1.64.0}"
  asset="goose-acp-${arch}-unknown-linux-gnu.tar.gz"
  url="https://github.com/aaif-goose/goose/releases/download/v${version}/${asset}"
  archive="$CACHE_DIR/downloads/goose-${version}-${asset}"
  fetch_url "$url" "$archive"
  rm -rf "$PREFIX/goose"
  mkdir -p "$PREFIX/goose" "$PREFIX/bin"
  tar -xzf "$archive" -C "$PREFIX/goose"
  extracted=$(find "$PREFIX/goose" -type f -name goose-acp -print -quit)
  if [ -z "$extracted" ]; then
    echo "goose archive missing expected goose-acp executable" >&2
    exit 1
  fi
  chmod +x "$extracted"
  ln -sf "$extracted" "$PREFIX/bin/goose-acp"
}

install_mimo() {
  if run_release_hook mimo MIMO; then
    return
  fi
  echo "[install-clis] downloading official MiMo Code Linux release (platform=$PLATFORM)"
  if [ "$DRY_RUN" = "1" ]; then
    echo "[install-clis] mimo release: https://github.com/XiaomiMiMo/MiMo-Code/releases"
    return
  fi
  local arch version asset filename archive extracted url fallback
  case "$PLATFORM" in
    linux/arm64) arch="linux-arm64"; asset="mimocode-linux-arm64.tar.gz" ;;
    linux/amd64) arch="linux-x64"; asset="mimocode-linux-x64.tar.gz" ;;
  esac
  version="${MIMO_VERSION:-0.1.18}"
  filename="${asset}"
  archive="$CACHE_DIR/downloads/mimo-${version}-${filename}"
  url="https://github.com/XiaomiMiMo/MiMo-Code/releases/download/v${version}/${filename}"
  fallback="https://mimocode.cnbj1.mi-fds.com/mimocode/mimocode/releases/v${version}/${filename}"
  if ! fetch_url "$url" "$archive"; then
    fetch_url "$fallback" "$archive"
  fi
  rm -rf "$PREFIX/mimo"
  mkdir -p "$PREFIX/mimo" "$PREFIX/bin"
  tar -xzf "$archive" -C "$PREFIX/mimo"
  extracted=$(find "$PREFIX/mimo" -type f -name mimo -print -quit)
  if [ -z "$extracted" ]; then
    echo "mimo archive missing expected mimo executable" >&2
    exit 1
  fi
  chmod +x "$extracted"
  ln -sf "$extracted" "$PREFIX/bin/mimo"
}

if [ "$DRY_RUN" != "1" ]; then
  if ! command -v npm >/dev/null 2>&1; then
    echo "npm is required to install official npm packages" >&2
    exit 1
  fi
  mkdir -p "$CACHE_DIR/npm" "$CACHE_DIR/downloads" "$PREFIX/bin"
fi

if wants codex; then
  install_npm_global "@openai/codex"
fi
if wants opencode; then
  install_npm_global "@opencode/cli"
fi
if wants claude && [ "$SKIP_CLAUDE_SDK" != "1" ]; then
  install_claude_sdk
fi
if wants pi; then
  install_pi
fi
if wants grok; then
  install_grok
fi
if wants cursor; then
  install_cursor
fi
if wants antigravity; then
  install_antigravity
fi
if wants qwen; then
  install_npm_global "@qwen-code/qwen-code"
fi
if wants kimi; then
  install_kimi
fi
if wants minimax; then
  install_npm_global "@minimax-ai/code"
fi
if wants goose; then
  install_goose
fi
if wants mimo; then
  install_mimo
fi
