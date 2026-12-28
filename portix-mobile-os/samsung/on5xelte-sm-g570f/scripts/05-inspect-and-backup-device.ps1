param(
    [string]$Serial = "",
    [string]$AdbPath = "C:\Users\Hashir M\AppData\Local\Android\Sdk\platform-tools\adb.exe",
    [string]$BackupDir = (Join-Path (Split-Path -Parent $PSScriptRoot) "device-backup")
)

$ErrorActionPreference = "Continue"
New-Item -ItemType Directory -Force -Path $BackupDir | Out-Null
$adbArgs = if ($Serial) { @("-s", $Serial) } else { @() }

Write-Host "=== Connected ADB Devices ===" -ForegroundColor Cyan
& $AdbPath devices -l

$devs = & $AdbPath devices | Select-String -Pattern "^\S+\s+(device|recovery)$"
if (-not $devs) {
    Write-Host "No ADB/recovery device found. Check Download Mode via PnP:" -ForegroundColor Yellow
    Get-PnpDevice -PresentOnly | Where-Object { $_.InstanceId -match 'VID_04E8' -or $_.FriendlyName -match 'Samsung|SM-G570|Odin' } | Select-Object Status, Class, FriendlyName, InstanceId | Format-Table -AutoSize
    exit 1
}

Write-Host "=== Device Info ===" -ForegroundColor Cyan
& $AdbPath @adbArgs shell "getprop ro.product.model; getprop ro.product.device; getprop ro.bootloader; getprop ro.build.version.release; getprop ro.boot.hw_rev; getprop sys.oem_unlock_allowed; uname -a"

Write-Host "=== Partition Layout ===" -ForegroundColor Cyan
& $AdbPath @adbArgs shell "ls -la /dev/block/platform/*/by-name/ 2>/dev/null || cat /proc/partitions"

Write-Host "=== Saving Wi-Fi Firmware Listing & Blobs (if readable) ===" -ForegroundColor Cyan
& $AdbPath @adbArgs shell "ls -la /system/etc/wifi /vendor/etc/wifi /efs/wifi 2>/dev/null"
& $AdbPath @adbArgs pull /system/etc/wifi "$BackupDir\system-etc-wifi" 2>&1
& $AdbPath @adbArgs pull /efs/wifi "$BackupDir\efs-wifi" 2>&1

Write-Host "=== If in TWRP / Root: Run full EFS, boot, recovery backup ===" -ForegroundColor Yellow
$isRoot = (& $AdbPath @adbArgs shell "id -u" 2>$null).Trim()
if ($isRoot -eq "0") {
    Write-Host "Root/TWRP detected! Backing up BOOT, RECOVERY, EFS..." -ForegroundColor Green
    & $AdbPath @adbArgs shell 'BY=$(ls -d /dev/block/platform/*/by-name 2>/dev/null | head -n1); echo "BY=$BY"; [ -n "$BY" ] && dd if="$BY/BOOT" of=/tmp/stock-boot.img bs=4096 2>/dev/null && dd if="$BY/RECOVERY" of=/tmp/stock-recovery.img bs=4096 2>/dev/null && dd if="$BY/EFS" of=/tmp/stock-efs.img bs=4096 2>/dev/null; ls -lh /tmp/stock-*.img'
    & $AdbPath @adbArgs pull /tmp/stock-boot.img "$BackupDir\stock-boot.img"
    & $AdbPath @adbArgs pull /tmp/stock-recovery.img "$BackupDir\stock-recovery.img"
    & $AdbPath @adbArgs pull /tmp/stock-efs.img "$BackupDir\stock-efs.img"
} else {
    Write-Host "Not root (normal Android). Boot to TWRP or root later to dump EFS/BOOT/RECOVERY." -ForegroundColor DarkGray
}
Write-Host "Backup directory: $BackupDir" -ForegroundColor Green
