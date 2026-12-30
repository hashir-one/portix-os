#!/bin/sh
# PortixOS Server early-boot service (systemd oneshot)
# Handles: portix-seed.env (CRLF-safe + multi-Wi-Fi via NetworkManager + secret scrubbing),
# P2 ext4 auto-resize on Portable USB, SSH host keys, kiosk token, lid & Wi-Fi unblock.
set -eu

mkdir -p /etc/portix /var/lib/portix-server /var/log/portix /var/backups/portixos /mnt/boot /run

# Live ISO marker driven directly from kernel cmdline
if grep -q 'portix_installer=1' /proc/cmdline 2>/dev/null; then
    touch /etc/portix/.live-iso
elif grep -q 'portix_try=1' /proc/cmdline 2>/dev/null; then
    touch /etc/portix/.live-iso
    touch /etc/portix/.try-live
fi
mkdir -p /run/portix-boot-steps
chown root:portix-ui /run/portix-boot-steps 2>/dev/null || true
chmod 0775 /run/portix-boot-steps
command -v /usr/local/bin/portix-boot-step >/dev/null 2>&1 && /usr/local/bin/portix-boot-step kernel >/dev/null 2>&1 || true

# Generate ephemeral local loopback kiosk token (read-only for portix-ui user; NEVER exposed to LAN!)
if [ ! -s /run/portixos-kiosk.token ]; then
    head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n' > /run/portixos-kiosk.token
    chown root:portix-ui /run/portixos-kiosk.token 2>/dev/null || true
    chmod 0640 /run/portixos-kiosk.token
fi

# 1. Import FAT32 BOOT partition portix-seed.env (written by Portix Studio or user; never on Live ISO!)
if [ ! -f /etc/portix/.live-iso ]; then
BOOT_DEV="$(blkid -L BOOT 2>/dev/null || true)"
if [ -n "$BOOT_DEV" ] && mount -t vfat -o rw "$BOOT_DEV" /mnt/boot 2>/dev/null; then
    if [ -f /mnt/boot/portix-seed.env ] && [ ! -f /etc/portix/.seed-applied ]; then
        umask 077
        SEED_CLEAN="$(mktemp /run/portix-seed.XXXXXX)"
        tr -d '\r' < /mnt/boot/portix-seed.env > "$SEED_CLEAN"
        # Safe key=value parser (never executes arbitrary shell commands!)
        while IFS= read -r line || [ -n "$line" ]; do
            case "$line" in ''|\#*) continue ;; esac
            key="${line%%=*}"
            val="${line#*=}"
            val="${val#\"}" ; val="${val%\"}"
            val="${val#\'}" ; val="${val%\'}"
            case "$key" in
                PORTIX_HOSTNAME) PORTIX_HOSTNAME="$val" ;;
                PORTIX_TIMEZONE) PORTIX_TIMEZONE="$val" ;;
                PORTIX_LID_POLICY) PORTIX_LID_POLICY="$val" ;;
                PORTIX_ROOT_PASS) PORTIX_ROOT_PASS="$val" ;;
                PORTIX_WIFI_SSID) PORTIX_WIFI_SSID="$val" ;;
                PORTIX_WIFI_PSK) PORTIX_WIFI_PSK="$val" ;;
                PORTIX_WIFI_SSID2) PORTIX_WIFI_SSID2="$val" ;;
                PORTIX_WIFI_PSK2) PORTIX_WIFI_PSK2="$val" ;;
            esac
        done < "$SEED_CLEAN"
        rm -f "$SEED_CLEAN"
        if [ -n "${PORTIX_HOSTNAME:-}" ]; then
            CLEAN_HN="$(printf '%s' "$PORTIX_HOSTNAME" | tr -cd 'A-Za-z0-9-' | cut -c1-32)"
            [ -n "$CLEAN_HN" ] && {
                echo "$CLEAN_HN" > /etc/hostname
                hostname "$CLEAN_HN" 2>/dev/null || true
                sed -i "s|portix-server|$CLEAN_HN|g" /etc/hosts 2>/dev/null || true
            }
        fi
        if [ -n "${PORTIX_TIMEZONE:-}" ] && [ -f "/usr/share/zoneinfo/$PORTIX_TIMEZONE" ]; then
            ln -sf "/usr/share/zoneinfo/$PORTIX_TIMEZONE" /etc/localtime
            echo "$PORTIX_TIMEZONE" > /etc/timezone
        fi
        if [ -n "${PORTIX_LID_POLICY:-}" ]; then
            case "$PORTIX_LID_POLICY" in server|ignore|suspend) echo "$PORTIX_LID_POLICY" > /etc/portix/lid-policy ;; esac
        fi
        if [ -n "${PORTIX_ROOT_PASS:-}" ]; then
            printf 'root:%s\n' "$PORTIX_ROOT_PASS" | chpasswd 2>/dev/null || true
        fi
        # Save pending multi-Wi-Fi seed networks for portixosd to enroll in NetworkManager
        if [ -n "${PORTIX_WIFI_SSID:-}" ] || [ -n "${PORTIX_WIFI_SSID2:-}" ]; then
            umask 077
            {
                [ -n "${PORTIX_WIFI_SSID:-}" ] && printf '%s\t%s\t100\n' "$PORTIX_WIFI_SSID" "${PORTIX_WIFI_PSK:-}"
                [ -n "${PORTIX_WIFI_SSID2:-}" ] && printf '%s\t%s\t50\n' "$PORTIX_WIFI_SSID2" "${PORTIX_WIFI_PSK2:-}"
            } > /etc/portix/.seed-wifi.tsv
            chmod 0600 /etc/portix/.seed-wifi.tsv
        fi
        touch /etc/portix/.seed-applied
        sed -i 's/^PORTIX_WIFI_PSK=.*/PORTIX_WIFI_PSK=""/; s/^PORTIX_WIFI_PSK2=.*/PORTIX_WIFI_PSK2=""/; s/^PORTIX_ROOT_PASS=.*/PORTIX_ROOT_PASS=""/' /mnt/boot/portix-seed.env 2>/dev/null || true
    fi
    umount /mnt/boot 2>/dev/null || true
fi
fi

# 2. Portable USB P2 auto-expand on first boot (supports sd*, nvme*, vd*, mmcblk*; logs errors; clears marker ONLY on success!)
if [ -f /etc/portix/.needs-resize ]; then
    ROOT_DEV="$(findmnt -n -o SOURCE / 2>/dev/null || true)"
    case "$ROOT_DEV" in
        /dev/sd[a-z][0-9]*|/dev/nvme[0-9]*p[0-9]*|/dev/vd[a-z][0-9]*|/dev/mmcblk[0-9]*p[0-9]*)
            PARENT="$(lsblk -no PKNAME "$ROOT_DEV" 2>/dev/null | head -n1)"
            PARTNUM="$(printf '%s' "$ROOT_DEV" | grep -oE '[0-9]+$')"
            if [ -n "$PARENT" ] && [ -n "$PARTNUM" ]; then
                RESIZE_LOG="/var/log/portix/resize.log"
                {
                    echo "[$(date -Is)] Resizing $ROOT_DEV (/dev/$PARENT part $PARTNUM)..."
                    printf 'Yes\n' | parted ---pretend-input-tty "/dev/$PARENT" resizepart "$PARTNUM" 100% || true
                    partprobe "/dev/$PARENT" || true
                    udevadm settle --timeout=5 || true
                    resize2fs "$ROOT_DEV"
                } >> "$RESIZE_LOG" 2>&1 && rm -f /etc/portix/.needs-resize || echo "[$(date -Is)] Resize did not complete; will retry next boot." >> "$RESIZE_LOG"
            fi
            ;;
    esac
fi

# 3. Ensure unique SSH host keys
[ -f /etc/ssh/ssh_host_ed25519_key ] || ssh-keygen -A >/dev/null 2>&1 || true

# 4. Unblock Wi-Fi radio, apply lid policy & saved CPU power-mode governor
command -v rfkill >/dev/null 2>&1 && rfkill unblock wifi 2>/dev/null || true
/usr/local/bin/portix-lid 2>/dev/null || true
if [ -r /etc/portix/power-mode ]; then
    PM="$(cat /etc/portix/power-mode 2>/dev/null || echo balanced)"
    case "$PM" in
        eco) G_LIST="powersave conservative ondemand" ;;
        turbo) G_LIST="performance schedutil" ;;
        *) G_LIST="schedutil ondemand powersave" ;;
    esac
    for cpud in /sys/devices/system/cpu/cpu*/cpufreq; do
        [ -r "$cpud/scaling_available_governors" ] && [ -w "$cpud/scaling_governor" ] || continue
        AVAIL="$(cat "$cpud/scaling_available_governors" 2>/dev/null || true)"
        for g in $G_LIST; do
            case " $AVAIL " in
                *" $g "*) echo "$g" > "$cpud/scaling_governor" 2>/dev/null || true; break ;;
            esac
        done
    done
fi
command -v /usr/local/bin/portix-boot-step >/dev/null 2>&1 && /usr/local/bin/portix-boot-step early >/dev/null 2>&1 || true

exit 0
