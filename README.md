# PortixOS for Samsung Galaxy J5 Prime (`SM-G570F` / `on5xelte`)

A pure headless **Alpine Linux (`aarch64`)** server OS designed specifically for **Portix** on an unbricked, display-broken **Samsung Galaxy J5 Prime (`SM-G570F`, Exynos 7570: 4× Cortex-A53, 2 GB LPDDR3 RAM)** — zero Android framework overhead, full native performance.

## Architecture
- **Kernel:** `scverhagen/android_kernel_samsung_exynos7570` (`3.18.140`, `ARCH=arm64`, built with AOSP GCC 4.9)
  - Container flags enabled: `CGROUPS`, `MEMCG`, `CGROUP_DEVICE`, `CPUSETS`, `BLK_CGROUP`, `NAMESPACES`, `USER_NS`, `OVERLAY_FS`, `VETH`, `BRIDGE_NETFILTER`, `IPTABLES`/`NAT`/`MASQUERADE`, `SECCOMP`
  - Headless networking: `USB_G_ANDROID` RNDIS USB-Ethernet gadget (`172.16.42.1/24` + DHCP) and Samsung S.LSI Maxwell Wi-Fi (`CONFIG_SCSC_WLAN`)
  - Memory: `zram` swap (`1 GiB`) tuned for 2 GB RAM
  - Note: `CONFIG_ANDROID_PARANOID_NETWORK` is disabled so normal Linux users/containers can open sockets.
- **Rootfs:** Minimal Alpine Linux `aarch64` with OpenRC, `portix` (Go `linux/arm64`), `cloudflared`, `openssh`, `wpa_supplicant`, `iptables`, `e2fsprogs`, `nginx` (optional), and OpenRC `systemctl`/`journalctl` shims.
- **Recovery safety:** Keep **TWRP** flashed on `recovery` so you can always reflash or inspect partitions even with a broken display (via `adb shell` inside TWRP!).

## Build Pipeline (WSL2 Ubuntu — ext4 native)
1. `scripts/01-setup-and-clone.sh` — installs host deps, clones AOSP GCC 4.9 (`aarch64-linux-android-4.9`) and `on5xelte` `3.18.140` kernel into `/root/portix-os/`.
2. `scripts/02-build-kernel.sh` — applies `configs/portixos_on5xelte.fragment`, compiles `Image` and `dt.img` (`scripts/dtbtool_exynos`).
3. `scripts/03-build-alpine-rootfs.sh` — builds Alpine Linux `aarch64` initramfs (`initrd.img`) + persistent rootfs tarball containing `portix`, `cloudflared`, `sshd`, `zram`, USB-Ethernet (`172.16.42.1`), and `scsc` Wi-Fi bring-up.
4. `scripts/04-pack-bootimg.sh` — packs `out/portix-os-boot.img` with Samsung `on5xelte` offsets and `dt.img`.

## Safety Checklist Before Flashing
1. Confirm exact model **`SM-G570F`** and check **`OEM Unlock`** / **`RMM State`** in Download Mode (`Vol Down + Home + Power` → `Vol Up`).
2. Back up **`efs`**, **`boot`**, and **`recovery`** partitions first!
3. Extract **`/system/etc/wifi/`** and **`/efs/wifi/.mac.info`** (needed for Samsung S.LSI Maxwell `scsc` Wi-Fi firmware & MAC calibration).
4. Inspect battery for swelling before 24/7 plugged-in operation.
