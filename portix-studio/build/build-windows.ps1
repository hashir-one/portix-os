$ErrorActionPreference = "Stop"
$StudioDir = Split-Path -Parent $PSScriptRoot
Set-Location $StudioDir

# Keep embedded devices.json synced with repo root
$RootManifest = Join-Path (Split-Path -Parent $StudioDir) "devices.json"
if (Test-Path $RootManifest) {
    Copy-Item -Path $RootManifest -Destination (Join-Path $StudioDir "internal\registry\devices.json") -Force
}

$OutDir = Join-Path $StudioDir "build\bin"
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

Write-Host "[1/4] Building elevated helper portix-diskwriter.exe..." -ForegroundColor Cyan
$env:GOOS = "windows"
$env:GOARCH = "amd64"
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags "-s -w -H=windowsgui" -o (Join-Path $OutDir "portix-diskwriter.exe") ./cmd/portix-diskwriter
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "[2/4] Running unit tests..." -ForegroundColor Cyan
go test -v ./internal/...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "[3/4] Building Portix Studio (Wails v2 + WebView2)..." -ForegroundColor Cyan
$wails = Join-Path $env:USERPROFILE "go\bin\wails.exe"
if (-not (Test-Path $wails)) { $wails = "wails" }
& $wails build -clean -platform windows/amd64 -ldflags "-s -w" -o "PortixStudio-windows-amd64.exe"
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "[4/4] Re-verifying portix-diskwriter.exe alongside GUI and writing SHA256SUMS.txt..." -ForegroundColor Cyan
go build -trimpath -ldflags "-s -w -H=windowsgui" -o (Join-Path $OutDir "portix-diskwriter.exe") ./cmd/portix-diskwriter
$gui = Join-Path $OutDir "PortixStudio-windows-amd64.exe"
$hlp = Join-Path $OutDir "portix-diskwriter.exe"
$sums = @(
    "$((Get-FileHash $gui -Algorithm SHA256).Hash.ToLower())  PortixStudio-windows-amd64.exe",
    "$((Get-FileHash $hlp -Algorithm SHA256).Hash.ToLower())  portix-diskwriter.exe"
)
$sums | Set-Content -Path (Join-Path $OutDir "SHA256SUMS.txt") -Encoding ascii
Get-ChildItem $OutDir | Select-Object Name,@{n='SizeMB';e={[math]::Round($_.Length/1MB,2)}}
Write-Host "[OK] Build complete in $OutDir" -ForegroundColor Green
