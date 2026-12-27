#!/usr/bin/env bash
cd /root/portix-os/kernel/drivers/video/fbdev/exynos/decon_7570
echo "=== decon_pan_display full ==="
sed -n '529,611p' decon-int_drv.c
echo "=== decon_set_par ==="
grep -n -A 45 "int decon_set_par" decon-int_drv.c
echo "=== decon_blank ==="
grep -n -A 35 "int decon_blank" decon_core.c
