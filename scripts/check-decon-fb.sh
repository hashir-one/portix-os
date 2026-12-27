#!/usr/bin/env bash
set -euo pipefail
cd /root/portix-os/kernel/drivers/video/fbdev/exynos/decon_7570
ls -la
echo "=== mmap / fb_ops ==="
grep -nE "fb_mmap|decon_mmap|decon_pan_display|fb_write|decon_fb_ops|S3CFB_WIN_CONFIG|decon_set_par" decon_core.c decon_helper.c 2>/dev/null | head -n 40 || true
echo "=== decon_mmap implementation ==="
grep -n -A 35 "static int decon_mmap" decon_core.c 2>/dev/null || true
echo "=== decon_fb_ops ==="
grep -n -A 20 "static struct fb_ops" decon_core.c 2>/dev/null || true
