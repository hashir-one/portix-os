#!/bin/sh
# PortixOS Server Xorg kiosk launcher (greetd -> Xorg SWCursor -> openbox -> Chromium --kiosk)
# Guaranteed visible mouse cursor + fullscreen across VMware (no 3D), VirtualBox, GMA 4500MHD & UEFI!
set -eu

# Only open Disk Installer in actual installer mode (never Try Live RAM mode!)
TARGET_URL="http://127.0.0.1:8443/"
if [ -f /etc/portix/.live-iso ] && [ ! -f /etc/portix/.try-live ]; then
    TARGET_URL="http://127.0.0.1:8443/installer"
fi

# Wait up to 40s for portixosd to bind :8443 so slow CPUs never show a connection error page.
# (Plymouth step 6 runs separately as root in portix-boot-console.service.)
i=0
while [ "$i" -lt 100 ]; do
    if curl -fsS -m 1 http://127.0.0.1:8443/api/health >/dev/null 2>&1; then
        break
    fi
    sleep 0.4
    i=$((i + 1))
done

HOME_DIR="${HOME:-/home/portix-ui}"
XINIT_RC="$HOME_DIR/.xinitrc"
LOG_FILE="$HOME_DIR/portix-kiosk.log"

# Cap kiosk log size across reboots
if [ -f "$LOG_FILE" ] && [ "$(wc -c < "$LOG_FILE" 2>/dev/null || echo 0)" -gt 1048576 ]; then
    mv -f "$LOG_FILE" "${LOG_FILE}.old" 2>/dev/null || true
fi

cat > "$XINIT_RC" <<EOF
#!/bin/sh
xset s off 2>/dev/null || true
xset -dpms 2>/dev/null || true
xset s noblank 2>/dev/null || true
xsetroot -solid "#0c0d0f" -cursor_name left_ptr 2>/dev/null || true
export XCURSOR_THEME=DMZ-White
export XCURSOR_SIZE=24
openbox --sm-disable &
sleep 0.4
exec chromium --kiosk --incognito --no-first-run --noerrdialogs \
    --disable-infobars --disable-session-crashed-bubble --disable-gpu-sandbox \
    --disable-dev-shm-usage --disable-features=TranslateUI \
    --autoplay-policy=no-user-gesture-required \
    --window-position=0,0 --start-fullscreen --start-maximized \
    "${TARGET_URL}"
EOF
chmod 0700 "$XINIT_RC"

exec startx "$XINIT_RC" -- :0 vt1 -nolisten tcp -keeptty > "$LOG_FILE" 2>&1
