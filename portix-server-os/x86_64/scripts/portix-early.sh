#!/bin/sh
# PortixOS Server early-boot service (systemd oneshot)
# Handles: portix-seed.env (CRLF-safe + multi-Wi-Fi via NetworkManager + secret scrubbing),
# P2 ext4 auto-resize on Portable USB, SSH host keys, kiosk token, keymap, lid & Wi-Fi unblock.
set -eu

mkdir -p /etc/portix /var/lib/portix-server /var/log/portix /var/backups/portixos /mnt/boot /run
chmod 0755 /etc/portix

# Live ISO / Try-Live markers driven directly from kernel cmdline (mutually exclusive!)
if grep -q 'portix_installer=1' /proc/cmdline 2>/dev/null; then
    touch /etc/portix/.live-iso
    rm -f /etc/portix/.try-live
elif grep -q 'portix_try=1' /proc/cmdline 2>/dev/null; then
    rm -f /etc/portix/.live-iso
    touch /etc/portix/.try-live
fi
mkdir -p /run/portix-boot-steps
chmod 0755 /run/portix-boot-steps
command -v /usr/local/bin/portix-boot-step >/dev/null 2>&1 && /usr/local/bin/portix-boot-step kernel >/dev/null 2>&1 || true

# Generate ephemeral local loopback kiosk token with strict 0640 from creation (never 0644 window)
if [ ! -s /run/portixos-kiosk.token ]; then
    install -m 0640 -o root -g portix-ui /dev/null /run/portixos-kiosk.token 2>/dev/null || (umask 027 && : > /run/portixos-kiosk.token)
    head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n' > /run/portixos-kiosk.token
fi

# 1. Import FAT32 BOOT partition portix-seed.env (written by Portix Studio or user; never on Live/Try ISO!)
if [ ! -f /etc/portix/.live-iso ] && [ ! -f /etc/portix/.try-live ]; then
    BOOT_DEV="$(blkid -L BOOT 2>/dev/null | head -n1 || true)"
    BOOT_MP=""
    BOOT_MOUNTED_HERE=0
    if [ -n "$BOOT_DEV" ]; then
        EXISTING_MP="$(findmnt -n -o TARGET "$BOOT_DEV" 2>/dev/null | head -n1 || true)"
        if [ -n "$EXISTING_MP" ]; then
            BOOT_MP="$EXISTING_MP"
        elif mount -t vfat -o rw "$BOOT_DEV" /mnt/boot 2>/dev/null; then
            BOOT_MP="/mnt/boot"
            BOOT_MOUNTED_HERE=1
        fi
    fi

    if [ -n "$BOOT_MP" ] && [ -f "$BOOT_MP/portix-seed.env" ] && [ ! -f /etc/portix/.seed-applied ]; then
        # Run seed parsing inside a subshell so umask 077 NEVER leaks to the rest of early boot!
        (
            umask 077
            SEED_CLEAN="$(mktemp /run/portix-seed.XXXXXX)"
            trap 'rm -f "$SEED_CLEAN"' EXIT
            tr -d '\r' < "$BOOT_MP/portix-seed.env" > "$SEED_CLEAN"
            # Strict key=value parser (never executes arbitrary shell commands!)
            while IFS= read -r line || [ -n "$line" ]; do
                case "$line" in ''|\#*) continue ;; esac
                case "$line" in *=*) ;; *) continue ;; esac
                key="${line%%=*}"
                val="${line#*=}"
                case "$val" in
                    \"*\") val="${val#\"}"; val="${val%\"}" ;;
                    \'*\') val="${val#\'}"; val="${val%\'}" ;;
                esac
                case "$key" in
                    PORTIX_HOSTNAME) PORTIX_HOSTNAME="$val" ;;
                    PORTIX_TIMEZONE) PORTIX_TIMEZONE="$val" ;;
                    PORTIX_KEYMAP) PORTIX_KEYMAP="$val" ;;
                    PORTIX_LID_POLICY) PORTIX_LID_POLICY="$val" ;;
                    PORTIX_ROOT_PASS) PORTIX_ROOT_PASS="$val" ;;
                    PORTIX_WIFI_SSID) PORTIX_WIFI_SSID="$val" ;;
                    PORTIX_WIFI_PSK) PORTIX_WIFI_PSK="$val" ;;
                    PORTIX_WIFI_SSID2) PORTIX_WIFI_SSID2="$val" ;;
                    PORTIX_WIFI_PSK2) PORTIX_WIFI_PSK2="$val" ;;
                esac
            done < "$SEED_CLEAN"

            if [ -n "${PORTIX_HOSTNAME:-}" ]; then
                CLEAN_HN="$(printf '%s' "$PORTIX_HOSTNAME" | tr -cd 'A-Za-z0-9-' | cut -c1-32)"
                [ -n "$CLEAN_HN" ] && {
                    echo "$CLEAN_HN" > /etc/hostname
                    hostname "$CLEAN_HN" 2>/dev/null || true
                    sed -i "s|portix-server|$CLEAN_HN|g" /etc/hosts 2>/dev/null || true
                }
            fi
            if [ -n "${PORTIX_TIMEZONE:-}" ]; then
                case "$PORTIX_TIMEZONE" in
                    *..*|/*) ;;
                    *)
                        if [ -f "/usr/share/zoneinfo/$PORTIX_TIMEZONE" ] && [ ! -d "/usr/share/zoneinfo/$PORTIX_TIMEZONE" ]; then
                            ln -sf "/usr/share/zoneinfo/$PORTIX_TIMEZONE" /etc/localtime
                            echo "$PORTIX_TIMEZONE" > /etc/timezone
                        fi
                        ;;
                esac
            fi
            if [ -n "${PORTIX_KEYMAP:-}" ]; then
                case "$PORTIX_KEYMAP" in
                    us|gb|de|fr|es|in) echo "$PORTIX_KEYMAP" > /etc/portix/keymap ;;
                esac
            fi
            if [ -n "${PORTIX_LID_POLICY:-}" ]; then
                case "$PORTIX_LID_POLICY" in server|ignore|suspend) echo "$PORTIX_LID_POLICY" > /etc/portix/lid-policy ;; esac
            fi
            PW_OK=1
            if [ -n "${PORTIX_ROOT_PASS:-}" ]; then
                if printf 'root:%s\n' "$PORTIX_ROOT_PASS" | chpasswd; then
                    mkdir -p /etc/ssh/sshd_config.d
                    cat > /etc/ssh/sshd_config.d/99-portix.conf <<'SSHCONF'
PermitRootLogin yes
PasswordAuthentication yes
SSHCONF
                else
                    PW_OK=0
                fi
            fi
            # Save pending multi-Wi-Fi seed networks for portixosd to enroll in NetworkManager (strip tabs/newlines)
            if [ -n "${PORTIX_WIFI_SSID:-}" ] || [ -n "${PORTIX_WIFI_SSID2:-}" ]; then
                S1="$(printf '%s' "${PORTIX_WIFI_SSID:-}" | tr -d '\t\r\n')"
                P1="$(printf '%s' "${PORTIX_WIFI_PSK:-}" | tr -d '\t\r\n')"
                S2="$(printf '%s' "${PORTIX_WIFI_SSID2:-}" | tr -d '\t\r\n')"
                P2="$(printf '%s' "${PORTIX_WIFI_PSK2:-}" | tr -d '\t\r\n')"
                {
                    [ -n "$S1" ] && printf '%s\t%s\t100\n' "$S1" "$P1"
                    [ -n "$S2" ] && printf '%s\t%s\t50\n' "$S2" "$P2"
                } > /etc/portix/.seed-wifi.tsv
                chmod 0600 /etc/portix/.seed-wifi.tsv
            fi
            if [ "$PW_OK" = "1" ]; then
                if sed -i 's/^PORTIX_WIFI_PSK=.*/PORTIX_WIFI_PSK=""/; s/^PORTIX_WIFI_PSK2=.*/PORTIX_WIFI_PSK2=""/; s/^PORTIX_ROOT_PASS=.*/PORTIX_ROOT_PASS=""/' "$BOOT_MP/portix-seed.env"; then
                    touch /etc/portix/.seed-applied
                fi
            fi
        )
    fi
    if [ "$BOOT_MOUNTED_HERE" = "1" ]; then
        umount "$BOOT_MP" 2>/dev/null || true
    fi
fi

# Apply saved console keymap if configured
if [ -r /etc/portix/keymap ]; then
    KM="$(tr -cd 'a-z' < /etc/portix/keymap | cut -c1-4)"
    if [ -n "$KM" ] && command -v loadkeys >/dev/null 2>&1; then
        loadkeys "$KM" >/dev/null 2>&1 || true
    fi
fi

# 2. Portable USB P2 auto-expand on first boot (supports sd*, nvme*, vd*, mmcblk*, xvd*; verifies growth before clearing marker!)
if [ -f /etc/portix/.needs-resize ]; then
    ROOT_DEV="$(findmnt -n -o SOURCE / 2>/dev/null || true)"
    case "$ROOT_DEV" in
        /dev/sd[a-z]*[0-9]|/dev/nvme[0-9]*p[0-9]*|/dev/vd[a-z]*[0-9]|/dev/xvd[a-z]*[0-9]|/dev/mmcblk[0-9]*p[0-9]*)
            PARENT="$(lsblk -no PKNAME "$ROOT_DEV" 2>/dev/null | head -n1)"
            PARTNUM="$(printf '%s' "$ROOT_DEV" | grep -oE '[0-9]+$')"
            if [ -n "$PARENT" ] && [ -n "$PARTNUM" ]; then
                RESIZE_LOG="/var/log/portix/resize.log"
                BEFORE_SZ="$(blockdev --getsize64 "$ROOT_DEV" 2>/dev/null || echo 0)"
                if {
                    echo "[$(date -Is)] Resizing $ROOT_DEV (/dev/$PARENT part $PARTNUM, before=${BEFORE_SZ}B)..."
                    # Handle GPT backup table Fix prompt cleanly if present
                    printf 'Fix\nYes\n' | parted ---pretend-input-tty "/dev/$PARENT" resizepart "$PARTNUM" 100%
                    partprobe "/dev/$PARENT"
                    udevadm settle --timeout=5 || true
                    resize2fs "$ROOT_DEV"
                } >> "$RESIZE_LOG" 2>&1; then
                    AFTER_SZ="$(blockdev --getsize64 "$ROOT_DEV" 2>/dev/null || echo 0)"
                    if [ "$AFTER_SZ" -ge "$BEFORE_SZ" ] && [ "$AFTER_SZ" -gt 0 ]; then
                        echo "[$(date -Is)] Resize succeeded (after=${AFTER_SZ}B)." >> "$RESIZE_LOG"
                        rm -f /etc/portix/.needs-resize
                    else
                        echo "[$(date -Is)] Resize verification failed (before=${BEFORE_SZ}B after=${AFTER_SZ}B); will retry." >> "$RESIZE_LOG"
                    fi
                else
                    echo "[$(date -Is)] Resize did not complete; will retry next boot." >> "$RESIZE_LOG"
                fi
            fi
            ;;
    esac
fi

# 3. Ensure unique non-empty SSH host keys
[ -s /etc/ssh/ssh_host_ed25519_key ] || ssh-keygen -A >/dev/null 2>&1 || true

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
