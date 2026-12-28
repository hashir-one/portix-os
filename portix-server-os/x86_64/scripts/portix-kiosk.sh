#!/bin/sh
# PortixOS Server Wayland kiosk launcher (greetd -> cage -> cog / WPEWebKit)
# Includes automatic pixman software renderer fallback for legacy Intel GMA 4500MHD!
set -eu

export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/tmp/portix-ui-runtime}"
mkdir -p "$XDG_RUNTIME_DIR"
chmod 0700 "$XDG_RUNTIME_DIR"

export WLR_LIBINPUT_NO_DEVICES=1
export WLR_NO_HARDWARE_CURSORS=1
export LIBINPUT_QUIRKS_DIR=/usr/share/libinput

PIXMAN_FLAG="$XDG_RUNTIME_DIR/portix-force-pixman"

TOKEN=""
if [ -r /run/portixos-kiosk.token ]; then
    TOKEN="$(cat /run/portixos-kiosk.token)"
fi

TARGET_URL="http://127.0.0.1:8443/?kiosk=${TOKEN}"
if [ -f /etc/portix/.live-iso ]; then
    TARGET_URL="http://127.0.0.1:8443/installer?kiosk=${TOKEN}"
fi

LOG_FILE="${HOME:-/tmp}/portix-kiosk.log"

# Wait up to 24s for portixosd to bind :8443 so slow CPUs never show a connection error page
i=0
while [ "$i" -lt 60 ]; do
    if curl -fsS -m 1 http://127.0.0.1:8443/api/health >/dev/null 2>&1; then
        break
    fi
    sleep 0.4
    i=$((i + 1))
done

run_pixman() {
    echo "[portix-kiosk] launching cage+cog with pixman software rendering" >> "$LOG_FILE" 2>/dev/null || true
    export WLR_RENDERER=pixman
    export LIBGL_ALWAYS_SOFTWARE=1
    export WEBKIT_DISABLE_COMPOSITING_MODE=1
    export WEBKIT_DISABLE_DMABUF_RENDERER=1
    exec cage -s -- cog --platform=wl "$TARGET_URL" >> "$LOG_FILE" 2>&1
}

if grep -q 'portix_pixman=1' /proc/cmdline 2>/dev/null || [ -f "$PIXMAN_FLAG" ]; then
    run_pixman
fi

START_TS="$(date +%s)"
cage -s -- cog --platform=wl "$TARGET_URL" >> "$LOG_FILE" 2>&1 || true
END_TS="$(date +%s)"

# If hardware GLES compositor exited within 6 seconds (e.g., VMware no-3D or GMA 4500MHD), retry with pixman!
if [ $((END_TS - START_TS)) -lt 6 ]; then
    touch "$PIXMAN_FLAG" 2>/dev/null || true
    sleep 0.5
    run_pixman
fi
