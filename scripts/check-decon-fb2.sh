#!/usr/bin/env bash
cd /root/portix-os/kernel/drivers/video/fbdev/exynos/decon_7570
echo "=== decon_fb_write ==="
sed -n '2462,2505p' decon_core.c
echo "=== decon_mmap ==="
grep -n -A 40 "int decon_mmap" decon-int_drv.c
echo "=== decon_pan_display ==="
grep -n -A 35 "int decon_pan_display" decon-int_drv.c
