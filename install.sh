#!/usr/bin/env bash
set -euo pipefail

# One-command installer for agy-byom on Linux and macOS.
# Builds the binary, installs the background service + Antigravity desktop hook,
# installs the BYOM Studio Antigravity plugin, and verifies gateway health.

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BIN_DIR="${HOME}/.local/bin"
BIN_PATH="${BIN_DIR}/agy-byom"

if ! command -v go >/dev/null 2>&1; then
  echo "Error: Go 1.26+ is required to build agy-byom from source." >&2
  exit 1
fi

echo "==> Syncing embedded plugin & building agy-byom..."
mkdir -p "${BIN_DIR}"
(
  cd "${REPO_DIR}"
  rm -rf internal/plugin/dist
  mkdir -p internal/plugin/dist
  cp -r plugin/. internal/plugin/dist/
  go build -trimpath -ldflags="-s -w" -o "${BIN_PATH}" ./cmd/agy-byom
)
chmod 755 "${BIN_PATH}"
echo "✓ Installed binary: ${BIN_PATH}"

echo "==> Installing background service & Antigravity integration..."
"${BIN_PATH}" install --sync

echo "==> Installing Antigravity plugin (BYOM Studio, MCP, Hooks)..."
"${BIN_PATH}" install-plugin --source "${REPO_DIR}/plugin"

echo "==> Running diagnostics..."
"${BIN_PATH}" doctor || true

echo ""
echo "Ready!"
echo "  1. Open Antigravity IDE -> right pane -> BYOM Studio"
echo "  2. Add a provider, paste your Base URL & API key, pick or fetch models, and click Save & Apply."
if [[ ":${PATH}:" != *":${BIN_DIR}:"* ]]; then
  echo ""
  echo "Note: Add ${BIN_DIR} to your PATH if you want to run \`agy-byom\` from a terminal:"
  echo "  export PATH=\"\$HOME/.local/bin:\$PATH\""
fi
