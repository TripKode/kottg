#!/usr/bin/env bash
# Builds the Kottg LSP server for all target platforms and places the
# binaries under vscode-kottg/bin/<platform>/ so the VS Code extension can
# ship a precompiled executable for every operating system.
#
# Usage (from the kottg project root):
#   ./scripts/build-lsp.sh
#
# Requires Go. Cross-compilation works out of the box because kottg-lsp is
# pure Go (CGO_ENABLED=0).

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT_DIR="$ROOT/vscode-kottg/bin"
SRC="$ROOT/cmd/kottg-lsp"

mkdir -p "$OUT_DIR"

platforms=(
    "windows amd64 win32-x64 exe"
    "linux   amd64 linux-x64   "
    "darwin  amd64 darwin-x64  "
    "darwin  arm64 darwin-arm64"
)

echo "Building kottg-lsp for ${#platforms[@]} platforms..."

for spec in "${platforms[@]}"; do
    read -r goos goarch dir suffix <<< "$spec"
    target_dir="$OUT_DIR/$dir"
    mkdir -p "$target_dir"

    if [[ -n "$suffix" ]]; then
        exe="kottg-lsp.$suffix"
    else
        exe="kottg-lsp"
    fi
    out_path="$target_dir/$exe"

    echo "  $goos/$goarch -> $out_path"
    GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0 go build -o "$out_path" "$SRC"
done

echo "All LSP binaries built under vscode-kottg/bin/"
find "$OUT_DIR" -type f -exec ls -lh {} \;
