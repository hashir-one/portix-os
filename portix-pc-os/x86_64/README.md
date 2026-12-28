# PortixOS PC (`x86_64`)

Scaffold workspace for PortixOS PC (`x86_64`) releases supporting **two boot targets** compatible with both **old Legacy BIOS / MBR PCs** and modern **UEFI / GPT** machines:

1. **Mode 1 — Installer ISO (`portix-os-pc-x86_64.iso`):** Hybrid `isohybrid` BIOS + UEFI installer ISO for installing PortixOS onto internal HDD/SSD storage.
2. **Mode 2 — Portable Persistent USB (`portix-os-pc-x86_64-portable.img.xz`):** Dual-partition disk image:
   - **MBR (DOS) partition table** aligned at `1 MiB` (LBA `2048`)
   - **P1 (`BOOT`, FAT32, 512 MB, Active `0x80`):** SYSLINUX/GRUB `i386-pc` (Legacy BIOS) + `\EFI\BOOT\BOOTX64.EFI` (UEFI) + optional `portix-seed.env` written by Portix Studio
   - **P2 (`PORTIX_DATA`, `ext4`):** Persistent OS/data partition that auto-expands to fill the entire pendrive on first boot

See [`image.json`](image.json) for the release artifact contract read by build scripts and Portix Studio.
