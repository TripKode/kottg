#!/usr/bin/env bash
# Packages the Kottg VS Code extension into a .vsix ready for publishing.
#
# Usage (from the kottg project root):
#   ./scripts/package-vscode.sh
#
# Requires vsce (npm install -g @vscode/vsce) and the precompiled LSP
# binaries under vscode-kottg/bin/ (see scripts/build-lsp.sh).

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
EXT_DIR="$ROOT/vscode-kottg"
VSIX_NAME="kottg-language-1.1.0.vsix"

if [[ ! -d "$EXT_DIR/bin" ]]; then
    echo "ERROR: $EXT_DIR/bin/ not found. Run ./scripts/build-lsp.sh first." >&2
    exit 1
fi

if ! command -v vsce >/dev/null 2>&1; then
    echo "ERROR: vsce not found. Install with: npm install -g @vscode/vsce" >&2
    exit 1
fi

echo "Packaging Kottg extension..."
pushd "$EXT_DIR" >/dev/null
vsce package -o "$VSIX_NAME"
popd >/dev/null

echo "VSIX created: $EXT_DIR/$VSIX_NAME"
echo
echo "Next steps:"
echo "  1. Publish to Visual Studio Marketplace: vsce publish (publisher: kodechain)"
echo "  2. Publish to Open VSX: ovsx publish $VSIX_NAME (after ovsx login)"
