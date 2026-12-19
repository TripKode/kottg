# Packages the Kottg VS Code extension into a .vsix ready for publishing.
#
# Usage (from the kottg project root):
#   .\scripts\package-vscode.ps1
#
# Requires vsce (npm install -g @vscode/vsce) and the precompiled LSP
# binaries under vscode-kottg/bin/ (see scripts/build-lsp.ps1).

$ErrorActionPreference = "Stop"

$extDir = Join-Path (Resolve-Path ".") "vscode-kottg"
$vsixName = "kottg-language-1.1.0.vsix"

if (-not (Test-Path (Join-Path $extDir "bin"))) {
    Write-Host "ERROR: vscode-kottg/bin/ not found. Run .\scripts\build-lsp.ps1 first." -ForegroundColor Red
    exit 1
}

# Verify vsce is available.
$vsce = Get-Command vsce -ErrorAction SilentlyContinue
if (-not $vsce) {
    Write-Host "ERROR: vsce not found. Install with: npm install -g @vscode/vsce" -ForegroundColor Red
    exit 1
}

Write-Host "Packaging Kottg extension..." -ForegroundColor Cyan
Push-Location $extDir
try {
    vsce package -o $vsixName
    if ($LASTEXITCODE -ne 0) {
        Write-Host "vsce package failed." -ForegroundColor Red
        exit 1
    }
    Write-Host "VSIX created: $extDir\$vsixName" -ForegroundColor Green
}
finally {
    Pop-Location
}

Write-Host "`nNext steps:" -ForegroundColor Cyan
Write-Host "  1. Publish to Visual Studio Marketplace: vsce publish (publisher: kodechain)"
Write-Host "  2. Publish to Open VSX: ovsx publish $vsixName (after ovsx login)"
