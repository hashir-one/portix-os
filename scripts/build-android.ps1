$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$jni = Join-Path $root "android-app\app\src\main\jniLibs\arm64-v8a"
New-Item -ItemType Directory -Force -Path $jni | Out-Null

Write-Host "1) Running Go unit tests..." -ForegroundColor Cyan
Push-Location $root
go test ./...
if ($LASTEXITCODE -ne 0) { throw "go test failed" }

Write-Host "2) Cross-compiling libportix.so (android/arm64, CGO_ENABLED=0)..." -ForegroundColor Cyan
$env:GOOS = "android"
$env:GOARCH = "arm64"
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags="-s -w" -o (Join-Path $jni "libportix.so") ./cmd/server/
if ($LASTEXITCODE -ne 0) { throw "arm64 build failed" }
Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
Pop-Location

$cfPath = Join-Path $jni "libcloudflared.so"
if (-not (Test-Path $cfPath)) {
    Write-Host "3) Downloading cloudflared-linux-arm64..." -ForegroundColor Cyan
    $rel = Invoke-RestMethod -Uri "https://api.github.com/repos/cloudflare/cloudflared/releases/latest" -Headers @{"User-Agent"="portix-build"}
    $asset = $rel.assets | Where-Object { $_.name -eq "cloudflared-linux-arm64" } | Select-Object -First 1
    if (-not $asset) { throw "cloudflared-linux-arm64 asset not found" }
    curl.exe -L -sS --fail -o $cfPath $asset.browser_download_url
}

$qemuPath = Join-Path $jni "libqemu-system-aarch64.so"
if (Test-Path $qemuPath) {
    $qemuCount = (Get-ChildItem $jni -Filter "*.so" | Where-Object { $_.Name -notin @("libportix.so","libcloudflared.so") }).Count
    Write-Host "3b) QEMU Android native bundle present ($qemuCount .so files, preserved)." -ForegroundColor DarkGreen
} else {
    Write-Host "3b) Note: libqemu-system-aarch64.so not found (run scripts/build-qemu-android.sh in WSL for embedded Docker VM)." -ForegroundColor Yellow
}

Write-Host "4) Building Android Debug APK..." -ForegroundColor Cyan
Push-Location (Join-Path $root "android-app")
.\gradlew.bat assembleDebug
if ($LASTEXITCODE -ne 0) { throw "gradle assembleDebug failed" }
Pop-Location

$apk = Join-Path $root "android-app\app\build\outputs\apk\debug\app-debug.apk"
Write-Host "Done! APK: $apk" -ForegroundColor Green
Get-Item $apk | Select-Object FullName, @{N="SizeMB";E={[math]::Round($_.Length/1MB, 1)}}
