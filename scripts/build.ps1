$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
Set-Location $Root

Write-Host "[1/3] Building React WebUI..." -ForegroundColor Cyan
Set-Location (Join-Path $Root "web")
pnpm build
if ($LASTEXITCODE -ne 0) { throw "WebUI build failed" }

Set-Location $Root
New-Item -ItemType Directory -Force -Path (Join-Path $Root "dist") | Out-Null

$env:CGO_ENABLED = "0"
$targets = @(
  @{ os = "windows"; arch = "amd64"; ext = ".exe" },
  @{ os = "linux";   arch = "amd64"; ext = "" },
  @{ os = "linux";   arch = "arm64"; ext = "" }
)

Write-Host "[2/3] Cross-compiling Go binaries..." -ForegroundColor Cyan
foreach ($t in $targets) {
  $env:GOOS = $t.os
  $env:GOARCH = $t.arch
  $out = Join-Path $Root ("dist\mtt-{0}-{1}{2}" -f $t.os, $t.arch, $t.ext)
  Write-Host ("  -> {0}" -f $out)
  go build -trimpath -ldflags="-s -w" -o $out ./cmd/mtt
  if ($LASTEXITCODE -ne 0) { throw ("Build failed for " + $t.os + "/" + $t.arch) }
}

Write-Host "[3/3] Running test suite..." -ForegroundColor Cyan
Remove-Item Env:GOOS, Env:GOARCH -ErrorAction SilentlyContinue
go test ./...
if ($LASTEXITCODE -ne 0) { throw "Tests failed" }

Write-Host "All builds & tests succeeded!" -ForegroundColor Green
