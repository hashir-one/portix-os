#!/bin/sh
# PortixOS Server Xorg native GTK3 console launcher (greetd -> Xorg SWcursor -> openbox -> portix-console)
# Zero Chromium/WebKit browser engine (~15-25 MB RAM); instant SIGTERM exit on reboot/poweroff.
# Guaranteed visible mouse cursor + fullscreen across VMware (no 3D), VirtualBox, GMA 4500MHD & UEFI!
set -eu

# Only open Disk Installer in actual installer mode (never Try Live RAM mode!)
CONSOLE_MODE="console"
if [ -f /etc/portix/.live-iso ] && [ ! -f /etc/portix/.try-live ]; then
    CONSOLE_MODE="installer"
fi

# Wait up to 40s for portixosd to bind :8443 so slow CPUs never show a blank/connecting state.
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

# Cap console log size across reboots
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
export PORTIX_API_URL="http://127.0.0.1:8443"
openbox --sm-disable &
exec /usr/local/bin/portix-console --mode "${CONSOLE_MODE}" --api-url "http://127.0.0.1:8443"
EOF
chmod 0700 "$XINIT_RC"

X_PID=""
cleanup() {
    if [ -n "$X_PID" ] && kill -0 "$X_PID" 2>/dev/null; then
        kill -TERM "$X_PID" 2>/dev/null || true
        j=0
        while kill -0 "$X_PID" 2>/dev/null && [ "$j" -lt 20 ]; do
            sleep 0.1
            j=$((j + 1))
        done
        kill -KILL "$X_PID" 2>/dev/null || true
    fi
    exit 0
}
trap cleanup TERM INT

startx "$XINIT_RC" -- :0 vt1 -nolisten tcp -keeptty > "$LOG_FILE" 2>&1 &
X_PID=$!
wait "$X_PID" || true
