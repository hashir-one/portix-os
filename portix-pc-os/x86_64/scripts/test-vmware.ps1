param(
    [ValidateSet("bios", "uefi")]
    [string]$Firmware = "bios",
    [ValidateSet("portable", "installer")]
    [string]$Mode = "portable"
)

$ErrorActionPreference = "Stop"
$PcRoot = Split-Path -Parent $PSScriptRoot
$OutDir = Join-Path $PcRoot "out"
$RelDir = Join-Path $OutDir "release"
$VmDir  = Join-Path $OutDir "vmware-$Mode-$Firmware"
New-Item -ItemType Directory -Force -Path $VmDir | Out-Null

$vdiskMgr = "C:\Program Files (x86)\VMware\VMware Workstation\vmware-vdiskmanager.exe"
$vmware   = "C:\Program Files (x86)\VMware\VMware Workstation\vmware.exe"
if (-not (Test-Path $vmware)) { throw "VMware Workstation not found at $vmware" }

$vmxPath = Join-Path $VmDir "PortixOS-PC-$Mode-$Firmware.vmx"
$lines = @(
    '.encoding = "windows-1252"',
    'config.version = "8"',
    'virtualHW.version = "19"',
    'memsize = "4096"',
    'numvcpus = "2"',
    'guestOS = "otherlinux-64"',
    "displayName = `"PortixOS PC ($Mode / $Firmware - A505 Profile)`"",
    'ethernet0.present = "TRUE"',
    'ethernet0.connectionType = "nat"',
    'ethernet0.virtualDev = "e1000"',
    'svga.autodetect = "TRUE"',
    'usb.present = "TRUE"',
    'ehci.present = "TRUE"',
    'scsi0.present = "TRUE"',
    'scsi0.virtualDev = "lsilogic"',
    'sound.present = "FALSE"'
)
if ($Firmware -eq "uefi") {
    $lines += 'firmware = "efi"'
} else {
    $lines += 'firmware = "bios"'
}

if ($Mode -eq "portable") {
    $img = Get-ChildItem $OutDir -Filter "portix-os-pc-x86_64-portable-*.img" | Sort-Object LastWriteTime -Descending | Select-Object -First 1
    if (-not $img) { throw "No raw portable .img found in $OutDir — run 03-build-portable-img.sh first." }
    # Grow a test copy to 8 GB so auto-resize on first boot is exercised cleanly!
    $testImg = Join-Path $VmDir "portable-test.img"
    Copy-Item $img.FullName $testImg -Force
    $sectors = [int64]((Get-Item $testImg).Length / 512)
    $cyl = [int64][math]::Floor($sectors / (255 * 63))
    $vmdk = Join-Path $VmDir "portable-test.vmdk"
    @(
        '# Disk DescriptorFile',
        'version=1',
        'CID=504f5254',
        'parentCID=ffffffff',
        'createType="monolithicFlat"',
        '',
        "RW $sectors FLAT `"portable-test.img`" 0",
        '',
        'ddb.virtualHWVersion = "19"',
        'ddb.adapterType = "lsilogic"',
        'ddb.geometry.heads = "255"',
        'ddb.geometry.sectors = "63"',
        "ddb.geometry.cylinders = `"$cyl`""
    ) | Set-Content -Path $vmdk -Encoding ascii
    $lines += 'sata0.present = "TRUE"'
    $lines += 'sata0:0.present = "TRUE"'
    $lines += 'sata0:0.fileName = "portable-test.vmdk"'
} else {
    $iso = Get-ChildItem $RelDir -Filter "portix-os-pc-x86_64-*.iso" | Sort-Object LastWriteTime -Descending | Select-Object -First 1
    if (-not $iso) { throw "No installer ISO found in $RelDir — run 02-build-iso.sh first." }
    $hdd = Join-Path $VmDir "target-disk.vmdk"
    if (-not (Test-Path $hdd)) {
        & $vdiskMgr -c -s 20GB -a lsilogic -t 0 $hdd
    }
    $lines += 'sata0.present = "TRUE"'
    $lines += 'sata0:0.present = "TRUE"'
    $lines += 'sata0:0.fileName = "target-disk.vmdk"'
    $lines += 'sata0:1.present = "TRUE"'
    $lines += 'sata0:1.deviceType = "cdrom-image"'
    $lines += "sata0:1.fileName = `"$($iso.FullName)`""
    $lines += 'bios.bootOrder = "CDROM,HDD"'
}

$lines | Set-Content -Path $vmxPath -Encoding ascii
Write-Host "[OK] Created VMware VM: $vmxPath" -ForegroundColor Green
Write-Host "Launch with: & `"$vmware`" `"$vmxPath`""
