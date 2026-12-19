# Builds the Kottg LSP server for all target platforms and places the
# binaries under vscode-kottg/bin/<platform>/ so the VS Code extension can
# ship a precompiled executable for every operating system.
#
# Usage (from the kottg project root):
#   .\scripts\build-lsp.ps1
#
# Requires Go. Cross-compilation works out of the box because kottg-lsp is
# pure Go (CGO_ENABLED=0).

$ErrorActionPreference = "Stop"

$root = Resolve-Path "."
$outDir = Join-Path (Join-Path $root "vscode-kottg") "bin"
$src = Join-Path (Join-Path $root "cmd") "kottg-lsp"

$platforms = @(
    @{ os = "windows"; arch = "amd64"; suffix = "exe"; dir = "win32-x64" },
    @{ os = "linux";   arch = "amd64"; suffix = "";       dir = "linux-x64" },
    @{ os = "darwin";  arch = "amd64"; suffix = "";       dir = "darwin-x64" },
    @{ os = "darwin";  arch = "arm64"; suffix = "";       dir = "darwin-arm64" }
)

if (-not (Test-Path $outDir)) {
    New-Item -ItemType Directory -Path $outDir -Force | Out-Null
}

Write-Host "Building kottg-lsp for $( $platforms.Count ) platforms..." -ForegroundColor Cyan

foreach ($p in $platforms) {
    $targetDir = Join-Path $outDir $p.dir
    if (-not (Test-Path $targetDir)) {
        New-Item -ItemType Directory -Path $targetDir -Force | Out-Null
    }
    $exeName = if ($p.suffix) { "kottg-lsp." + $p.suffix } else { "kottg-lsp" }
    $outPath = Join-Path $targetDir $exeName

    $env:GOOS = $p.os
    $env:GOARCH = $p.arch
    $env:CGO_ENABLED = "0"

    Write-Host "  $($p.os)/$($p.arch) -> $outPath" -ForegroundColor Yellow
    go build -o $outPath $src
    if ($LASTEXITCODE -ne 0) {
        Write-Host "  FAILED for $($p.os)/$($p.arch)" -ForegroundColor Red
        exit 1
    }
}

Write-Host "All LSP binaries built under vscode-kottg/bin/" -ForegroundColor Green
Get-ChildItem $outDir -Recurse -File | Select-Object Name, Directory, Length
