#!/bin/sh
# PortixOS Server Wayland kiosk launcher (greetd -> cage -> cog / WPEWebKit)
# Includes automatic pixman software renderer fallback for legacy Intel GMA 4500MHD!
set -eu

export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/tmp/portix-ui-runtime}"
mkdir -p "$XDG_RUNTIME_DIR"
chmod 0700 "$XDG_RUNTIME_DIR"

export WLR_LIBINPUT_NO_DEVICES=1
export LIBINPUT_QUIRKS_DIR=/usr/share/libinput

TOKEN=""
if [ -r /run/portixos-kiosk.token ]; then
    TOKEN="$(cat /run/portixos-kiosk.token)"
fi

TARGET_URL="http://127.0.0.1:8443/?kiosk=${TOKEN}"
if [ -f /etc/portix/.live-iso ]; then
    TARGET_URL="http://127.0.0.1:8443/installer?kiosk=${TOKEN}"
fi

# Wait briefly for portixosd to bind :8443 so user never sees a connection error page
i=0
while [ "$i" -lt 25 ]; do
    if curl -fsS -m 1 http://127.0.0.1:8443/api/health >/dev/null 2>&1; then
        break
    fi
    sleep 0.4
    i=$((i + 1))
done

if grep -q 'portix_pixman=1' /proc/cmdline 2>/dev/null || [ -f /run/portix-force-pixman ]; then
    export WLR_RENDERER=pixman
    export LIBGL_ALWAYS_SOFTWARE=1
    export WEBKIT_DISABLE_COMPOSITING_MODE=1
    exec cage -s -- cog --platform=wl "$TARGET_URL"
fi

START_TS="$(date +%s)"
cage -s -- cog --platform=wl "$TARGET_URL" || true
END_TS="$(date +%s)"

# If hardware GLES compositor exited within 6 seconds (e.g., GMA 4500MHD quirk), retry with pixman!
if [ $((END_TS - START_TS)) -lt 6 ]; then
    echo "1" > /run/portix-force-pixman 2>/dev/null || true
    export WLR_RENDERER=pixman
    export LIBGL_ALWAYS_SOFTWARE=1
    export WEBKIT_DISABLE_COMPOSITING_MODE=1
    exec cage -s -- cog --platform=wl "$TARGET_URL"
fi
