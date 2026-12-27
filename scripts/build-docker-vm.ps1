param(
    [switch]$BuildQemu,
    [switch]$PushToDevice,
    [string]$AdbPath = "C:\Users\Hashir M\AppData\Local\Android\Sdk\platform-tools\adb.exe"
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$wslRoot = "/mnt/" + $root.Substring(0, 1).ToLower() + ($root.Substring(2) -replace '\\', '/')

if ($BuildQemu) {
    Write-Host "1) Packaging Termux Bionic QEMU native libs in WSL..." -ForegroundColor Cyan
    wsl -d Ubuntu -u root -- bash "$wslRoot/scripts/build-qemu-android.sh" "$wslRoot"
    if ($LASTEXITCODE -ne 0) { throw "build-qemu-android.sh failed" }
}

Write-Host "2) Building Alpine 3.25 ARM64 Docker VM bundle in WSL..." -ForegroundColor Cyan
wsl -d Ubuntu -u root -- bash "$wslRoot/scripts/build-docker-vm.sh" "$wslRoot"
if ($LASTEXITCODE -ne 0) { throw "build-docker-vm.sh failed" }

$distDir = Join-Path $root "dist\docker-vm"
Get-ChildItem $distDir | Select-Object Name, @{N="SizeMB";E={[math]::Round($_.Length/1MB, 1)}}

if ($PushToDevice) {
    Write-Host "3) Pushing VM bundle to com.portix.server via ADB..." -ForegroundColor Cyan
    & $AdbPath shell "run-as com.portix.server mkdir -p files/portix/docker-vm"
    foreach ($f in @("vmlinuz-virt", "initramfs-docker.cpio.gz", "alpine-rootfs.sqfs", "manifest.json")) {
        $src = Join-Path $distDir $f
        & $AdbPath push $src "/data/local/tmp/$f"
        & $AdbPath shell "run-as com.portix.server cp /data/local/tmp/$f files/portix/docker-vm/$f && rm -f /data/local/tmp/$f"
    }
    Write-Host "Done! Bundle pushed to files/portix/docker-vm/." -ForegroundColor Green
}
