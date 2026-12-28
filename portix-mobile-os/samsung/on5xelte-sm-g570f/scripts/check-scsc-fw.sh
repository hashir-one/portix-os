#!/usr/bin/env bash
set -euo pipefail
cd /root/portix-os/kernel
echo "=== SCSC CONFIG ==="
grep -E "CONFIG_SCSC" .config
echo "=== FW LOAD CODE ==="
grep -rnE "FW_LOCATION|mx140|request_firmware|mx140\.bin|mac\.info" drivers/misc/samsung/scsc/ drivers/net/wireless/scsc/ 2>/dev/null | head -n 40 || true
echo "=== CHECK KERNEL MACROS FOR /system/etc/wifi ==="
grep -rnE "/system/etc/wifi|/vendor/etc/wifi" drivers/misc/samsung/scsc/ drivers/net/wireless/scsc/ 2>/dev/null | head -n 20 || true
