# Portix Studio — Native Windows Universal Flasher

Built by **Muhammed Hashir M (Hashir)** — [hashir.one](https://hashir.one)

Single portable native Windows desktop app (**Wails v2 + WebView2**, zero Electron bloat) unifying:

- **Extensible Device Registry (`devices.json`)**: Syncs from `hashir-one/portix-os/devices.json` with custom local profiles (`+ Add Device`) — zero rebuild required when adding future phones or PC builds.
- **Clean Unrooted Samsung Galaxy J5 Prime (`SM-G570F` / `on5xelte`) Wizard**: 6-step anti-brick flow requiring **zero root/Magisk** — model guard, FRP/OEM/RMM-KG Prenormal stop gate, Heimdall (MIT) + `WinUSB` / read-only `print-pit` check (plus Bring-Your-Own Odin3 `.tar` fallback), `--no-reboot` TWRP flash with button-combo intercept guide, mandatory PC-side `EFS`/`BOOT`/`RECOVERY` backup, Oreo `/data` encryption check, and double-SHA-256 PortixOS install.
- **Rufus-Grade Dual-Mode PC USB Burner**: Clean-room Go implementation of Rufus's Windows disk pipeline (`isohybrid`/El Torito/`install.wim` > 4 GB detection, `FSCTL_ALLOW_EXTENDED_DASD_IO`, retry `FSCTL_LOCK_VOLUME` + **Restart Manager** conflict reporting, head+tail 2 MB `ClearMBRGPT`, `IOCTL_DISK_UPDATE_PROPERTIES`, 4 MB aligned `NO_BUFFERING` writes, `.gz`/`.xz` decompression, optional quick bad-block check, read-back SHA-256, safe eject) supporting:
  - **Mode 1 — Installer USB** (`MBR BIOS + UEFI-CSM`, `Hybrid`, `GPT UEFI`)
  - **Mode 2 — Install to Pendrive (Portable Persistent OS)** (`MBR 0x80` active FAT32 P1 + auto-expanding `ext4` P2 + first-boot `portix-seed.env` injection)
- **Releases Center & Backups**: Multi-tag GitHub Releases browser (`v*`, `mobile-*`, `pc-*`, `studio-*`), atomic SHA-256 cache, and stock partition rollback commands.

## Build (Windows)

```powershell
powershell -ExecutionPolicy Bypass -File .\build\build-windows.ps1
```

Outputs `build\bin\PortixStudio-windows-amd64.exe`, `build\bin\portix-diskwriter.exe`, and `build\bin\SHA256SUMS.txt`.

## Headless Diagnostics CLI

```powershell
.\PortixStudio-windows-amd64.exe -cli
```
