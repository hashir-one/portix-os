#!/bin/sh
# PortixOS Signed In-Place OTA Updater (Zero Reflash / Zero Wipe)
# Pure POSIX sh (BusyBox ash + Alpine curl/tar/openssl compatible)
# Installed at: /usr/local/bin/portixos-ota
#
# Config  : /etc/portix/ota.conf
# Pubkey  : /etc/portix/ota-pubkey.pem   (Ed25519; private key stays offline!)
# State   : /etc/portix/ota-state        (persisted last check/apply result for HUD)
# Cache   : /var/cache/portixos-ota
# Rollback: /var/lib/portixos-ota/rollback
# Log     : /var/log/portix/ota.log
#
# Never touches: /etc/portix/* user configs/DBs/keys, /var/www, /var/lib/mysql,
#                /var/backups/portixos, /var/lib/docker, /var/lib/containerd*,
#                /mnt/portix-data, /efs, /root/.ssh, BOOT, RECOVERY.
#
# Subcommands:
#   status [--json]
#   check [--json]
#   apply [--version vX.Y.Z] [--bundle <local.tar.gz> --manifest <manifest.json> [--sig <manifest.json.sig>]] [--yes] [--allow-unsigned]
#   rollback [--yes]
#   channel <stable|beta>
#   help

set -eu

CONF="${PORTIX_OTA_CONF:-/etc/portix/ota.conf}"
RELEASE_FILE="${PORTIX_OTA_RELEASE:-/etc/portixos-release}"
STATE_FILE="${PORTIX_OTA_STATE:-/etc/portix/ota-state}"
PUBKEY_FILE="${PORTIX_OTA_PUBKEY:-/etc/portix/ota-pubkey.pem}"
CACHE_DIR="${PORTIX_OTA_CACHE:-/var/cache/portixos-ota}"
ROLLBACK_BASE="${PORTIX_OTA_ROLLBACK:-/var/lib/portixos-ota/rollback}"
LOCK_DIR="${PORTIX_OTA_LOCK:-/run/portixos-ota.lock}"
LOG_FILE="${PORTIX_OTA_LOG:-/var/log/portix/ota.log}"
PROGRESS_FILE="${PORTIX_OTA_PROGRESS:-/run/portixos-ota-progress}"
ROOT_PREFIX="${PORTIX_OTA_ROOT:-}"   # Empty on real device; temp dir in sandbox tests
DEFAULT_REPO="hashir-one/portix-os"
VARIANT_WANT="mobile-on5xelte"
MIN_FREE_KB=262144  # 256 MiB free required before staging
OWNS_LOCK=0
BUNDLE_SIZE=0

write_progress() {
    _ph="$1"
    _pct="$2"
    _dl="${3:-0}"
    _tot="${4:-0}"
    _det="${5:-}"
    mkdir -p "$(dirname "$PROGRESS_FILE")" 2>/dev/null || true
    _ptmp="${PROGRESS_FILE}.tmp.$$"
    cat > "$_ptmp" <<EOF
PHASE=${_ph}
PCT=${_pct}
DL_BYTES=${_dl}
TOTAL_BYTES=${_tot}
DETAIL=$(printf '%s' "$_det" | tr '\r\n' '  ')
UPDATED_AT=$(date +%s 2>/dev/null || echo 0)
EOF
    chmod 0644 "$_ptmp" 2>/dev/null || true
    mv -f "$_ptmp" "$PROGRESS_FILE" 2>/dev/null || true
}

fmt_mb() {
    _b="${1:-0}"
    is_uint "$_b" || _b=0
    awk -v b="$_b" 'BEGIN { printf "%.1f MB", b/1048576 }'
}

log_msg() {
    mkdir -p "$(dirname "$LOG_FILE")" 2>/dev/null || true
    printf '%s %s\n' "$(date -Iseconds 2>/dev/null || date)" "$1" >> "$LOG_FILE" 2>/dev/null || true
}

say() {
    printf '%s\n' "$1" 2>/dev/null || true
    log_msg "$1"
}

die() {
    printf 'ERROR: %s\n' "$1" >&2
    log_msg "ERROR: $1"
    if [ "${OWNS_LOCK:-0}" -eq 1 ]; then
        write_progress "error" "${LAST_PCT:-0}" "${LAST_DL:-0}" "${BUNDLE_SIZE:-0}" "$1"
    fi
    exit 1
}

is_uint() {
    case "${1:-}" in
        ''|*[!0-9]*) return 1 ;;
        *) return 0 ;;
    esac
}

json_escape() {
    printf '%s' "${1:-}" | tr '\r\n\t' '   ' | sed 's/\\/\\\\/g; s/"/\\"/g'
}

acquire_lock() {
    mkdir -p "$(dirname "$LOCK_DIR")" 2>/dev/null || true
    if ! mkdir "$LOCK_DIR" 2>/dev/null; then
        _old_pid="$(cat "${LOCK_DIR}/pid" 2>/dev/null || true)"
        if is_uint "${_old_pid:-}" && ! kill -0 "$_old_pid" 2>/dev/null; then
            log_msg "WARN: Recovering stale OTA lock from dead PID $_old_pid"
            rm -rf "$LOCK_DIR" 2>/dev/null || true
            if ! mkdir "$LOCK_DIR" 2>/dev/null; then
                die "Another OTA operation is already running ($LOCK_DIR)."
            fi
        else
            die "Another OTA operation is already running ($LOCK_DIR)."
        fi
    fi
    printf '%s\n' "$$" > "${LOCK_DIR}/pid" 2>/dev/null || true
    OWNS_LOCK=1
    trap 'rm -f "${LOCK_DIR}/pid" 2>/dev/null || true; rmdir "$LOCK_DIR" 2>/dev/null || true; OWNS_LOCK=0' EXIT INT TERM
}

release_lock() {
    OWNS_LOCK=0
    rm -f "${LOCK_DIR}/pid" 2>/dev/null || true
    rmdir "$LOCK_DIR" 2>/dev/null || true
    trap - EXIT INT TERM
}

prune_old_bundles() {
    _keep_ver="${1:-}"
    [ -d "$CACHE_DIR" ] || return 0
    for _f in "$CACHE_DIR"/bundle-*.tar.gz; do
        [ -f "$_f" ] || continue
        _bn="$(basename "$_f")"
        if [ -n "$_keep_ver" ] && [ "$_bn" = "bundle-${_keep_ver}.tar.gz" ]; then
            continue
        fi
        rm -f "$_f" 2>/dev/null || true
    done
    rm -rf "$CACHE_DIR"/stage.* "$CACHE_DIR"/list.* "$CACHE_DIR"/curl-err.* 2>/dev/null || true
}

# Fetch small metadata files (GitHub API JSON, manifest, signature) with connect timeout & IPv4/IPv6 fallback
curl_fetch_meta() {
    _out="$1"
    _url="$2"
    _maxt="${3:-20}"
    _connt="${PORTIX_OTA_CONNECT_TIMEOUT:-10}"
    _attempt=0
    for _fam in "" "-4" "-6"; do
        _attempt=$((_attempt + 1))
        rm -f "$_out"
        if [ -n "$_fam" ]; then
            curl "$_fam" -fsSL -H "User-Agent: portixos-ota" --connect-timeout "$_connt" --max-time "$_maxt" -o "$_out" "$_url" 2>/dev/null && return 0
        else
            curl -fsSL -H "User-Agent: portixos-ota" --connect-timeout "$_connt" --max-time "$_maxt" -o "$_out" "$_url" 2>/dev/null && return 0
        fi
        rm -f "$_out"
        [ "$_attempt" -lt 3 ] && sleep 1
    done
    return 1
}

# Download OTA bundle with strict connect/stall timeouts, live progress, and automatic IPv4/IPv6 retry
curl_download_bundle() {
    _out="$1"
    _url="$2"
    _ver="$3"
    _tot="$4"
    _connt="${PORTIX_OTA_CONNECT_TIMEOUT:-10}"
    _spd_lim="${PORTIX_OTA_SPEED_LIMIT:-4096}"
    _spd_time="${PORTIX_OTA_SPEED_TIME:-15}"
    _maxt="${PORTIX_OTA_MAX_TIME:-180}"
    _cerr="${CACHE_DIR}/curl-err.$$"
    _size_lbl=""
    [ "$_tot" -gt 0 ] && _size_lbl=" ($(fmt_mb "$_tot"))"

    _attempt=0
    for _fam in "" "-4" "-6"; do
        _attempt=$((_attempt + 1))
        _fam_lbl="auto"
        [ "$_fam" = "-4" ] && _fam_lbl="IPv4"
        [ "$_fam" = "-6" ] && _fam_lbl="IPv6"
        rm -f "$_out" "$_cerr"
        if [ "$_attempt" -eq 1 ]; then
            write_progress "downloading" 15 0 "$_tot" "Connecting to release server (${_ver}${_size_lbl})..."
        else
            write_progress "downloading" 15 0 "$_tot" "Retrying ${_ver} via ${_fam_lbl} (${_attempt}/3)..."
        fi
        if [ -n "$_fam" ]; then
            curl "$_fam" -fsSL -H "User-Agent: portixos-ota" \
                --connect-timeout "$_connt" \
                --speed-limit "$_spd_lim" --speed-time "$_spd_time" \
                --max-time "$_maxt" \
                -o "$_out" "$_url" 2>"$_cerr" &
        else
            curl -fsSL -H "User-Agent: portixos-ota" \
                --connect-timeout "$_connt" \
                --speed-limit "$_spd_lim" --speed-time "$_spd_time" \
                --max-time "$_maxt" \
                -o "$_out" "$_url" 2>"$_cerr" &
        fi
        _curl_pid=$!
        _last_milestone=0
        _t_start="$(date +%s 2>/dev/null || echo 0)"
        while kill -0 "$_curl_pid" 2>/dev/null; do
            if [ -f "$_out" ]; then
                _dl="$(wc -c < "$_out" 2>/dev/null | tr -d ' \t\r\n' || echo 0)"
            else
                _dl=0
            fi
            is_uint "$_dl" || _dl=0
            LAST_DL="$_dl"
            _t_now="$(date +%s 2>/dev/null || echo 0)"
            _elap=$((_t_now - _t_start))
            [ "$_elap" -lt 0 ] && _elap=0
            if [ "$_dl" -eq 0 ]; then
                if [ "$_attempt" -eq 1 ]; then
                    write_progress "downloading" 15 0 "$_tot" "Connecting for ${_ver} (${_elap}s)..."
                else
                    write_progress "downloading" 15 0 "$_tot" "Retrying ${_ver} via ${_fam_lbl} (${_attempt}/3 · ${_elap}s)..."
                fi
            elif [ "$_tot" -gt 0 ]; then
                _dp=$((_dl * 100 / _tot))
                [ "$_dp" -gt 100 ] && _dp=100
                _pct=$((15 + _dp * 50 / 100))
                LAST_PCT="$_pct"
                if [ "$_attempt" -eq 1 ]; then
                    write_progress "downloading" "$_pct" "$_dl" "$_tot" "Downloading ${_ver}: $(fmt_mb "$_dl") / $(fmt_mb "$_tot") (${_dp}%)"
                else
                    write_progress "downloading" "$_pct" "$_dl" "$_tot" "Downloading ${_ver} (${_fam_lbl}): $(fmt_mb "$_dl") / $(fmt_mb "$_tot") (${_dp}%)"
                fi
                _m=$((_dp / 25 * 25))
                if [ "$_m" -ge 25 ] && [ "$_m" -gt "$_last_milestone" ] && [ "$_m" -lt 100 ]; then
                    _last_milestone="$_m"
                    log_msg "Download ${_ver}: ${_m}% ($(fmt_mb "$_dl") / $(fmt_mb "$_tot")) [${_fam_lbl}]"
                fi
            else
                write_progress "downloading" 35 "$_dl" 0 "Downloading ${_ver}: $(fmt_mb "$_dl")..."
            fi
            sleep 0.5 2>/dev/null || sleep 1
        done
        set +e
        wait "$_curl_pid"
        _rc=$?
        set -e
        if [ "$_rc" -eq 0 ] && [ -s "$_out" ]; then
            rm -f "$_cerr"
            return 0
        fi
        _emsg="$(tr '\r\n' '  ' < "$_cerr" 2>/dev/null | cut -c1-160 || true)"
        rm -f "$_cerr" "$_out"
        log_msg "WARN: Download attempt ${_attempt}/3 (${_fam_lbl}) failed (rc=${_rc}${_emsg:+: $_emsg})"
        [ "$_attempt" -lt 3 ] && sleep 1
    done
    return 1
}

load_conf() {
    OTA_REPO="$DEFAULT_REPO"
    OTA_CHANNEL="stable"
    OTA_AUTO_CHECK="1"
    OTA_REQUIRE_SIG="1"
    OTA_MANIFEST_URL=""
    [ -r "$CONF" ] || return 0
    while IFS='=' read -r _k _v; do
        case "$_k" in ''|'#'*) continue ;; esac
        _k="$(printf '%s' "$_k" | tr -d ' \t\r')"
        _v="$(printf '%s' "$_v" | tr -d '\r' | sed 's/^[[:space:]]*//; s/[[:space:]]*$//')"
        case "$_k" in
            OTA_REPO)         [ -n "$_v" ] && OTA_REPO="$_v" ;;
            OTA_CHANNEL)      case "$_v" in stable|beta) OTA_CHANNEL="$_v" ;; esac ;;
            OTA_AUTO_CHECK)   case "$_v" in 0|1) OTA_AUTO_CHECK="$_v" ;; esac ;;
            OTA_REQUIRE_SIG)  case "$_v" in 0|1) OTA_REQUIRE_SIG="$_v" ;; esac ;;
            OTA_MANIFEST_URL) OTA_MANIFEST_URL="$_v" ;;
        esac
    done < "$CONF"
}

save_conf() {
    mkdir -p "$(dirname "$CONF")"
    _tmp="${CONF}.tmp.$$"
    cat > "$_tmp" <<EOF
# PortixOS OTA Configuration (managed by portixos-ota)
OTA_REPO=${OTA_REPO}
OTA_CHANNEL=${OTA_CHANNEL}
OTA_AUTO_CHECK=${OTA_AUTO_CHECK}
OTA_REQUIRE_SIG=${OTA_REQUIRE_SIG}
OTA_MANIFEST_URL=${OTA_MANIFEST_URL}
EOF
    chmod 0644 "$_tmp" 2>/dev/null || true
    mv -f "$_tmp" "$CONF"
}

read_release_field() {
    _field="$1"
    _rf="$RELEASE_FILE"
    if [ -n "$ROOT_PREFIX" ] && [ -r "${ROOT_PREFIX}/etc/portixos-release" ]; then
        _rf="${ROOT_PREFIX}/etc/portixos-release"
    fi
    [ -r "$_rf" ] || return 0
    awk -F= -v f="$_field" '$1 == f { sub(/^[^=]*=/, ""); gsub(/^[[:space:]]*"|"[[:space:]]*$/, ""); gsub(/\\"/, "\""); print; exit }' "$_rf" 2>/dev/null || true
}

read_current_version() {
    _v="$(read_release_field VERSION)"
    [ -n "$_v" ] && printf '%s' "$_v" || printf 'unknown'
}

read_current_codename() {
    read_release_field CODENAME
}

read_current_pretty() {
    read_release_field PRETTY_NAME
}

read_state_kv() {
    _key="$1"
    _def="${2:-}"
    [ -r "$STATE_FILE" ] || { printf '%s' "$_def"; return 0; }
    _val="$(awk -F= -v k="$_key" '$1 == k { sub(/^[^=]*=/, ""); print; exit }' "$STATE_FILE" 2>/dev/null || true)"
    [ -n "$_val" ] && printf '%s' "$_val" || printf '%s' "$_def"
}

write_state() {
    mkdir -p "$(dirname "$STATE_FILE")" 2>/dev/null || true
    _tmp="${STATE_FILE}.tmp.$$"
    cat > "$_tmp" <<EOF
CURRENT=${CUR_VER}
CODENAME=${CUR_CODE:-}
LATEST=${LAT_VER}
LATEST_CODENAME=${LAT_CODE:-}
AVAILABLE=${UPD_AVAIL}
BUNDLE_URL=${BUNDLE_URL}
SHA256=${BUNDLE_SHA}
SIZE_BYTES=${BUNDLE_SIZE:-0}
NOTES=${UPD_NOTES}
CHANNEL=${OTA_CHANNEL}
CHECKED_AT=$(date -Iseconds 2>/dev/null || date)
EOF
    chmod 0644 "$_tmp" 2>/dev/null || true
    mv -f "$_tmp" "$STATE_FILE"
}

# Normalize v1.2.3 -> "1 2 3" and compare: returns 0 if $1 > $2
ver_gt() {
    _a="$(printf '%s' "$1" | sed 's/^v//; s/-.*$//')"
    _b="$(printf '%s' "$2" | sed 's/^v//; s/-.*$//')"
    _a1="$(printf '%s' "$_a" | cut -d. -f1)"; _a2="$(printf '%s' "$_a" | cut -d. -f2)"; _a3="$(printf '%s' "$_a" | cut -d. -f3)"
    _b1="$(printf '%s' "$_b" | cut -d. -f1)"; _b2="$(printf '%s' "$_b" | cut -d. -f2)"; _b3="$(printf '%s' "$_b" | cut -d. -f3)"
    is_uint "${_a1:-}" || _a1=0; is_uint "${_a2:-}" || _a2=0; is_uint "${_a3:-}" || _a3=0
    is_uint "${_b1:-}" || _b1=0; is_uint "${_b2:-}" || _b2=0; is_uint "${_b3:-}" || _b3=0
    [ "$_a1" -gt "$_b1" ] && return 0
    [ "$_a1" -lt "$_b1" ] && return 1
    [ "$_a2" -gt "$_b2" ] && return 0
    [ "$_a2" -lt "$_b2" ] && return 1
    [ "$_a3" -gt "$_b3" ] && return 0
    return 1
}

# Extract top-level JSON string value cleanly (works with python3 if working, else sed)
json_str() {
    _file="$1"
    _key="$2"
    _out=""
    if command -v python3 >/dev/null 2>&1; then
        if _out="$(python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); v=d.get(sys.argv[2],""); print("" if v is None else v)' "$_file" "$_key" 2>/dev/null)"; then
            printf '%s' "$_out"
            return 0
        fi
    fi
    sed -n "s/.*\"${_key}\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p" "$_file" | head -n 1
}

# Extract top-level JSON integer value cleanly (defaults to 0)
json_num() {
    _file="$1"
    _key="$2"
    _out=""
    if command -v python3 >/dev/null 2>&1; then
        if _out="$(python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); v=d.get(sys.argv[2],0); print(int(v) if isinstance(v,(int,float)) else 0)' "$_file" "$_key" 2>/dev/null)"; then
            is_uint "$_out" && printf '%s' "$_out" || printf '0'
            return 0
        fi
    fi
    _out="$(sed -n "s/.*\"${_key}\"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p" "$_file" | head -n 1)"
    is_uint "$_out" && printf '%s' "$_out" || printf '0'
}

free_kb_root() {
    _target="${ROOT_PREFIX:-/}"
    [ -e "$_target" ] || _target="/"
    _v="$(df -Pk "$_target" 2>/dev/null | awk 'NR==2 { idx=NF-2; if (idx>=1) print $idx }' || echo 0)"
    is_uint "$_v" && printf '%s' "$_v" || printf '0'
}

has_rollback() {
    [ -f "${ROLLBACK_BASE}/latest/meta.txt" ]
}

rollback_ver() {
    [ -r "${ROLLBACK_BASE}/latest/meta.txt" ] || return 0
    awk -F= '/^PREV_VERSION=/{ print $2; exit }' "${ROLLBACK_BASE}/latest/meta.txt" 2>/dev/null || true
}

# Strict allowlist: OTA bundles may ONLY overwrite OS binaries, init scripts, release file & post-install hook
is_allowed_relpath() {
    _rp="$1"
    # Reject traversal, absolute paths, leading ./../, and protected user paths
    case "$_rp" in
        ''|/*|*..*|*\\*) return 1 ;;
        etc/portix/*|var/www*|var/lib/mysql*|var/backups*|var/lib/docker*|var/lib/containerd*|var/lib/portix*|mnt/*|efs/*|root/.ssh*|etc/ssh/ssh_host_*|etc/nginx/sites-enabled*)
            return 1 ;;
        usr/local/bin/portixos-*|usr/local/bin/portix|usr/local/bin/containerd-fuse-overlayfs-grpc|usr/local/bin/fuse-overlayfs)
            return 0 ;;
        etc/init.d/portixos-*|etc/init.d/containerd-fuse-overlayfs)
            return 0 ;;
        etc/local.d/00-portixos-init.start|etc/local.d/01-portixos-stack.start|etc/local.d/02-portixos-firewall.start)
            return 0 ;;
        etc/udhcpc/post-bound/99-portixos-dns|etc/udhcpc/post-renew/99-portixos-dns)
            return 0 ;;
        etc/periodic/daily/portixos-backup|etc/periodic/daily/portixos-ota-check|etc/periodic/15min/portixos-thermal)
            return 0 ;;
        etc/portixos-release|post-install.sh)
            return 0 ;;
        *)
            return 1 ;;
    esac
}

verify_signature() {
    _manifest="$1"
    _sig="$2"
    _allow_unsigned="$3"

    if [ "$_allow_unsigned" -eq 1 ]; then
        log_msg "WARN: Signature check bypassed via --allow-unsigned"
        return 0
    fi
    if [ ! -r "$PUBKEY_FILE" ]; then
        if [ "$OTA_REQUIRE_SIG" = "1" ]; then
            die "Pinned OTA public key missing ($PUBKEY_FILE). Refusing unsigned update."
        fi
        log_msg "WARN: No pinned pubkey ($PUBKEY_FILE) and OTA_REQUIRE_SIG=0 — verifying SHA-256 only"
        return 0
    fi
    [ -r "$_sig" ] || die "Signature file missing ($_sig). Refusing unsigned update."
    command -v openssl >/dev/null 2>&1 || die "openssl is required to verify Ed25519 OTA signature."
    if ! openssl pkeyutl -verify -pubin -inkey "$PUBKEY_FILE" -rawin -in "$_manifest" -sigfile "$_sig" >/dev/null 2>&1; then
        die "Ed25519 signature verification FAILED for $_manifest!"
    fi
    say "Signature verified (Ed25519 OK)."
}

verify_sha256() {
    _file="$1"
    _want="$(printf '%s' "$2" | tr 'A-F' 'a-f')"
    [ -n "$_want" ] || die "Manifest missing sha256 checksum."
    _got="$(sha256sum "$_file" | awk '{print $1}' | tr 'A-F' 'a-f')"
    [ "$_got" = "$_want" ] || die "SHA-256 mismatch (expected=$_want got=$_got)."
    say "SHA-256 verified OK ($_got)."
}

fetch_manifest_remote() {
    _out_manifest="$1"
    _out_sig="$2"
    mkdir -p "$CACHE_DIR"

    _murl="$OTA_MANIFEST_URL"
    _surl=""
    if [ -z "$_murl" ]; then
        if [ "$OTA_CHANNEL" = "beta" ]; then
            _api="https://api.github.com/repos/${OTA_REPO}/releases?per_page=10"
            _rel_json="${CACHE_DIR}/releases.json"
            curl_fetch_meta "$_rel_json" "$_api" 20 || return 1
            if command -v python3 >/dev/null 2>&1; then
                _murl="$(python3 -c '
import json, sys
for r in json.load(open(sys.argv[1])):
    for a in r.get("assets", []):
        if a.get("name") == "ota-manifest.json":
            print(a.get("browser_download_url", ""))
            raise SystemExit(0)
' "$_rel_json" 2>/dev/null || true)"
                _surl="$(python3 -c '
import json, sys
for r in json.load(open(sys.argv[1])):
    for a in r.get("assets", []):
        if a.get("name") == "ota-manifest.json.sig":
            print(a.get("browser_download_url", ""))
            raise SystemExit(0)
' "$_rel_json" 2>/dev/null || true)"
            fi
            [ -n "$_murl" ] || _murl="$(grep -o 'https://[^"]*ota-manifest\.json' "$_rel_json" | head -n 1 || true)"
            [ -n "$_surl" ] || _surl="$(grep -o 'https://[^"]*ota-manifest\.json\.sig' "$_rel_json" | head -n 1 || true)"
        else
            _api="https://api.github.com/repos/${OTA_REPO}/releases/latest"
            _rel_json="${CACHE_DIR}/release-latest.json"
            curl_fetch_meta "$_rel_json" "$_api" 20 || return 1
            if command -v python3 >/dev/null 2>&1; then
                _murl="$(python3 -c '
import json, sys
r = json.load(open(sys.argv[1]))
for a in r.get("assets", []):
    if a.get("name") == "ota-manifest.json":
        print(a.get("browser_download_url", ""))
        break
' "$_rel_json" 2>/dev/null || true)"
                _surl="$(python3 -c '
import json, sys
r = json.load(open(sys.argv[1]))
for a in r.get("assets", []):
    if a.get("name") == "ota-manifest.json.sig":
        print(a.get("browser_download_url", ""))
        break
' "$_rel_json" 2>/dev/null || true)"
            fi
            [ -n "$_murl" ] || _murl="$(grep -o 'https://[^"]*ota-manifest\.json' "$_rel_json" | head -n 1 || true)"
            [ -n "$_surl" ] || _surl="$(grep -o 'https://[^"]*ota-manifest\.json\.sig' "$_rel_json" | head -n 1 || true)"
        fi
    else
        _surl="${_murl}.sig"
    fi

    [ -n "$_murl" ] || return 2
    curl_fetch_meta "$_out_manifest" "$_murl" 20 || return 1
    if [ -n "$_surl" ]; then
        curl_fetch_meta "$_out_sig" "$_surl" 15 || rm -f "$_out_sig"
    fi
    return 0
}

cmd_status() {
    _json=0
    [ "${1:-}" = "--json" ] && _json=1

    CUR_VER="$(read_current_version)"
    CUR_CODE="$(read_current_codename)"
    CUR_PRETTY="$(read_current_pretty)"
    LAT_VER="$(read_state_kv LATEST "$CUR_VER")"
    LAT_CODE="$(read_state_kv LATEST_CODENAME "")"
    if [ -z "$LAT_CODE" ] && [ "$LAT_VER" = "$CUR_VER" ]; then
        LAT_CODE="$CUR_CODE"
    fi
    UPD_AVAIL="$(read_state_kv AVAILABLE 0)"
    BUNDLE_SIZE="$(read_state_kv SIZE_BYTES 0)"
    is_uint "$BUNDLE_SIZE" || BUNDLE_SIZE=0
    UPD_NOTES="$(read_state_kv NOTES "")"
    CHECKED_AT="$(read_state_kv CHECKED_AT "")"
    _rb=0; _rb_ver=""
    if has_rollback; then
        _rb=1
        _rb_ver="$(rollback_ver)"
    fi
    _sig_pin=0
    [ -r "$PUBKEY_FILE" ] && _sig_pin=1

    if [ "$_json" -eq 1 ]; then
        printf '{"version":"%s","codename":"%s","pretty_name":"%s","latest":"%s","latest_codename":"%s","available":%s,"channel":"%s","repo":"%s","notes":"%s","size_bytes":%s,"checked_at":"%s","has_rollback":%s,"rollback_version":"%s","sig_pinned":%s}\n' \
            "$(json_escape "$CUR_VER")" "$(json_escape "$CUR_CODE")" "$(json_escape "$CUR_PRETTY")" \
            "$(json_escape "$LAT_VER")" "$(json_escape "$LAT_CODE")" \
            "$([ "$UPD_AVAIL" = "1" ] && printf true || printf false)" \
            "$(json_escape "$OTA_CHANNEL")" "$(json_escape "$OTA_REPO")" \
            "$(json_escape "$UPD_NOTES")" "$BUNDLE_SIZE" "$(json_escape "$CHECKED_AT")" \
            "$([ "$_rb" -eq 1 ] && printf true || printf false)" \
            "$(json_escape "$_rb_ver")" \
            "$([ "$_sig_pin" -eq 1 ] && printf true || printf false)"
    else
        printf '=== PortixOS OTA Status ===\n'
        if [ -n "$CUR_PRETTY" ]; then
            printf 'Installed   : %s\n' "$CUR_PRETTY"
        elif [ -n "$CUR_CODE" ]; then
            printf 'Installed   : %s "%s"\n' "$CUR_VER" "$CUR_CODE"
        else
            printf 'Installed   : %s\n' "$CUR_VER"
        fi
        if [ -n "$LAT_CODE" ]; then
            printf 'Latest      : %s "%s" (%s)\n' "$LAT_VER" "$LAT_CODE" "$([ "$UPD_AVAIL" = "1" ] && printf 'UPDATE AVAILABLE' || printf 'up to date')"
        else
            printf 'Latest      : %s (%s)\n' "$LAT_VER" "$([ "$UPD_AVAIL" = "1" ] && printf 'UPDATE AVAILABLE' || printf 'up to date')"
        fi
        [ "$BUNDLE_SIZE" -gt 0 ] && printf 'Package Size: %s\n' "$(fmt_mb "$BUNDLE_SIZE")"
        printf 'Channel     : %s (%s)\n' "$OTA_CHANNEL" "$OTA_REPO"
        printf 'Sig Verify  : %s\n' "$([ "$_sig_pin" -eq 1 ] && printf 'Ed25519 pinned' || printf 'no pubkey pinned')"
        printf 'Rollback    : %s\n' "$([ "$_rb" -eq 1 ] && printf "available (%s)" "$_rb_ver" || printf 'none')"
        [ -n "$CHECKED_AT" ] && printf 'Last Check  : %s\n' "$CHECKED_AT"
    fi
}

cmd_check() {
    _json=0
    [ "${1:-}" = "--json" ] && _json=1

    CUR_VER="$(read_current_version)"
    CUR_CODE="$(read_current_codename)"
    LAT_CODE=""
    mkdir -p "$CACHE_DIR"
    _mf="${CACHE_DIR}/ota-manifest.json"
    _sf="${CACHE_DIR}/ota-manifest.json.sig"
    rm -f "$_mf" "$_sf"
    write_progress "checking" 20 0 0 "Contacting GitHub Releases..."

    set +e
    fetch_manifest_remote "$_mf" "$_sf"
    _rc=$?
    set -e
    if [ "$_rc" -eq 2 ]; then
        LAT_VER="$CUR_VER"; UPD_AVAIL="0"; BUNDLE_URL=""; BUNDLE_SHA=""; BUNDLE_SIZE=0; UPD_NOTES="No OTA release published yet"
        write_state
        write_progress "idle" 0 0 0 "No OTA release published yet"
        cmd_status $([ "$_json" -eq 1 ] && printf '%s' '--json')
        return 0
    elif [ "$_rc" -ne 0 ]; then
        write_progress "error" 0 0 0 "Could not reach GitHub Releases ($OTA_REPO)"
        die "Could not reach GitHub Releases ($OTA_REPO)."
    fi
    write_progress "checking" 80 0 0 "Validating release manifest..."

    _variant="$(json_str "$_mf" variant)"
    [ "$_variant" = "$VARIANT_WANT" ] || die "Manifest variant mismatch (got=$_variant want=$VARIANT_WANT)."

    LAT_VER="$(json_str "$_mf" version)"
    LAT_CODE="$(json_str "$_mf" codename)"
    BUNDLE_URL="$(json_str "$_mf" url)"
    BUNDLE_SHA="$(json_str "$_mf" sha256)"
    BUNDLE_SIZE="$(json_num "$_mf" size_bytes)"
    UPD_NOTES="$(json_str "$_mf" notes | tr '\r\n' '  ' | cut -c1-240)"
    UPD_AVAIL="0"
    _lat_lbl="$LAT_VER"
    [ -n "$LAT_CODE" ] && _lat_lbl="${LAT_VER} \"${LAT_CODE}\""
    if [ -n "$LAT_VER" ] && ver_gt "$LAT_VER" "$CUR_VER"; then
        UPD_AVAIL="1"
        write_progress "idle" 0 0 "$BUNDLE_SIZE" "Update ${_lat_lbl} ready ($(fmt_mb "$BUNDLE_SIZE"))"
    else
        write_progress "idle" 0 0 "$BUNDLE_SIZE" "System is up to date (${CUR_VER})"
    fi
    write_state
    cmd_status $([ "$_json" -eq 1 ] && printf '%s' '--json')
}

restore_from_rollback() {
    _rbdir="$1"
    [ -d "$_rbdir/files" ] || return 1
    say "Rolling back files from $_rbdir..."
    while IFS= read -r _rel; do
        [ -n "$_rel" ] || continue
        _dst="${ROOT_PREFIX}/${_rel}"
        if [ -e "$_rbdir/files/$_rel" ]; then
            mkdir -p "$(dirname "$_dst")"
            cp -a "$_rbdir/files/$_rel" "$_dst"
        elif [ -e "$_dst" ]; then
            rm -f "$_dst"
        fi
    done < "$_rbdir/manifest-paths.txt"
    sync
    return 0
}

restart_updated_services() {
    [ -z "$ROOT_PREFIX" ] || return 0
    _ui_changed="$1"
    _panel_changed="$2"

    if [ "$_panel_changed" -eq 1 ] && command -v rc-service >/dev/null 2>&1 && [ -x /etc/init.d/portix ]; then
        say "Restarting Portix panel..."
        rc-service portix restart >/dev/null 2>&1 || return 1
        sleep 2
        rc-service portix status >/dev/null 2>&1 || return 1
    fi

    if [ "$_ui_changed" -eq 1 ] && [ -x /usr/local/bin/portixos-ui ] && [ -c /dev/fb0 ]; then
        say "Restarting PortixOS HUD..."
        _old="$(pidof portixos-ui 2>/dev/null || true)"
        if [ -n "$_old" ]; then
            kill $_old 2>/dev/null || true
            sleep 1
        fi
        nohup /usr/local/bin/portixos-ui --mode hud >>/var/log/portixos-ui.log 2>&1 </dev/null &
        echo $! > /run/portixos-ui.pid
        sleep 1
        pidof portixos-ui >/dev/null 2>&1 || return 1
    fi
    return 0
}

expected_mode() {
    case "$1" in
        etc/portixos-release) printf '0644' ;;
        *) printf '0755' ;;
    esac
}

cmd_apply() {
    _bundle=""
    _manifest=""
    _sig=""
    _confirmed=0
    _allow_unsigned=0
    while [ $# -gt 0 ]; do
        case "$1" in
            --bundle)         shift; _bundle="${1:-}" ;;
            --manifest)       shift; _manifest="${1:-}" ;;
            --sig)            shift; _sig="${1:-}" ;;
            --yes)            _confirmed=1 ;;
            --allow-unsigned) _allow_unsigned=1 ;;
            --version)        shift ;; # Reserved for future pinned version selection
            *) die "Unknown option: $1" ;;
        esac
        shift
    done

    acquire_lock
    mkdir -p "$CACHE_DIR" "$ROLLBACK_BASE"

    _free_kb="$(free_kb_root)"
    if [ "$_free_kb" -lt "$MIN_FREE_KB" ]; then
        die "Need at least ${MIN_FREE_KB} KB free on / before updating (have ${_free_kb} KB)."
    fi

    CUR_VER="$(read_current_version)"
    CUR_CODE="$(read_current_codename)"
    LAT_CODE=""

    LAST_PCT=5
    LAST_DL=0
    BUNDLE_SIZE=0
    write_progress "checking" 5 0 0 "Checking manifest & free space..."

    # Remote fetch mode if no local --bundle provided
    if [ -z "$_bundle" ]; then
        _manifest="${CACHE_DIR}/ota-manifest.json"
        _sig="${CACHE_DIR}/ota-manifest.json.sig"
        fetch_manifest_remote "$_manifest" "$_sig" || die "Failed to fetch OTA manifest from $OTA_REPO."
        LAST_PCT=12
        write_progress "verifying" 12 0 0 "Verifying Ed25519 signature..."
        verify_signature "$_manifest" "$_sig" "$_allow_unsigned"
        _variant="$(json_str "$_manifest" variant)"
        [ "$_variant" = "$VARIANT_WANT" ] || die "Manifest variant mismatch: $_variant"
        LAT_VER="$(json_str "$_manifest" version)"
        LAT_CODE="$(json_str "$_manifest" codename)"
        BUNDLE_URL="$(json_str "$_manifest" url)"
        BUNDLE_SHA="$(json_str "$_manifest" sha256)"
        BUNDLE_SIZE="$(json_num "$_manifest" size_bytes)"
        UPD_NOTES="$(json_str "$_manifest" notes | tr '\r\n' '  ' | cut -c1-240)"
        [ -n "$BUNDLE_URL" ] || die "Manifest missing bundle URL."
        if ! ver_gt "$LAT_VER" "$CUR_VER" && [ "$_confirmed" -ne 1 ]; then
            say "Already on latest version ($CUR_VER)."
            write_progress "done" 100 0 "$BUNDLE_SIZE" "Already on latest version ($CUR_VER)"
            release_lock
            return 0
        fi
        _bundle="${CACHE_DIR}/bundle-${LAT_VER}.tar.gz"
        rm -f "$_bundle"
        _size_lbl=""
        [ "$BUNDLE_SIZE" -gt 0 ] && _size_lbl=" ($(fmt_mb "$BUNDLE_SIZE"))"
        say "Downloading ${LAT_VER}${_size_lbl}..."
        LAST_PCT=15
        write_progress "downloading" 15 0 "$BUNDLE_SIZE" "Downloading ${LAT_VER}${_size_lbl}..."
        if ! curl_download_bundle "$_bundle" "$BUNDLE_URL" "$LAT_VER" "$BUNDLE_SIZE"; then
            rm -f "$_bundle"
            die "Bundle download failed after 3 attempts (auto/IPv4/IPv6)."
        fi
        _final_dl="$(wc -c < "$_bundle" 2>/dev/null | tr -d ' \t\r\n' || echo 0)"
        is_uint "$_final_dl" || _final_dl=0
        LAST_DL="$_final_dl"
        [ "$BUNDLE_SIZE" -eq 0 ] && BUNDLE_SIZE="$_final_dl"
        say "Downloaded ${LAT_VER} ($(fmt_mb "$_final_dl"))."
    else
        [ -r "$_bundle" ] || die "Bundle not readable: $_bundle"
        [ -r "$_manifest" ] || die "Local --bundle requires --manifest."
        LAST_PCT=12
        write_progress "verifying" 12 0 0 "Verifying Ed25519 signature..."
        verify_signature "$_manifest" "${_sig:-${_manifest}.sig}" "$_allow_unsigned"
        _variant="$(json_str "$_manifest" variant)"
        [ "$_variant" = "$VARIANT_WANT" ] || die "Manifest variant mismatch: $_variant"
        LAT_VER="$(json_str "$_manifest" version)"
        LAT_CODE="$(json_str "$_manifest" codename)"
        BUNDLE_URL="local"
        BUNDLE_SHA="$(json_str "$_manifest" sha256)"
        BUNDLE_SIZE="$(json_num "$_manifest" size_bytes)"
        [ "$BUNDLE_SIZE" -eq 0 ] && BUNDLE_SIZE="$(wc -c < "$_bundle" 2>/dev/null | tr -d ' \t\r\n' || echo 0)"
        LAST_DL="$BUNDLE_SIZE"
        UPD_NOTES="$(json_str "$_manifest" notes | tr '\r\n' '  ' | cut -c1-240)"
    fi

    LAST_PCT=70
    write_progress "verifying_sha" 70 "$LAST_DL" "$BUNDLE_SIZE" "Verifying SHA-256 checksum..."
    verify_sha256 "$_bundle" "$BUNDLE_SHA"

    # Pre-extract tarball member check (reject absolute paths & traversal before extracting)
    LAST_PCT=76
    write_progress "extracting" 76 "$LAST_DL" "$BUNDLE_SIZE" "Extracting & auditing package..."
    _tar_list="$(tar -tzf "$_bundle" 2>/dev/null || true)"
    [ -n "$_tar_list" ] || die "Failed to list OTA bundle contents."
    _bad_tar="$(printf '%s\n' "$_tar_list" | while IFS= read -r _e; do
        _norm="${_e#./}"
        _norm="${_norm%/}"
        [ -z "$_norm" ] && continue
        case "$_norm" in
            /*|*..*|*\\*) printf '%s\n' "$_e"; break ;;
        esac
    done)"
    [ -z "$_bad_tar" ] || die "SECURITY BLOCK: Unsafe tarball path in OTA bundle: $_bad_tar"

    # Extract into staging and strictly validate EVERY single archive member path
    _stage="${CACHE_DIR}/stage.$$"
    rm -rf "$_stage"
    mkdir -p "$_stage"
    tar -C "$_stage" -xzf "$_bundle" || { rm -rf "$_stage"; die "Failed to extract OTA bundle."; }

    # Reject symlinks, FIFOs, sockets, or device nodes anywhere inside staging
    _nonreg="$(find "$_stage" -mindepth 1 ! -type d ! -type f | head -n 1 || true)"
    if [ -n "$_nonreg" ]; then
        rm -rf "$_stage"
        die "SECURITY BLOCK: Non-regular file/symlink not allowed in OTA bundle: ${_nonreg#${_stage}/}"
    fi

    _list_file="${CACHE_DIR}/list.$$"
    find "$_stage" -mindepth 1 -type f | sed "s|^${_stage}/||" | sort > "$_list_file"
    if [ ! -s "$_list_file" ]; then
        rm -rf "$_stage" "$_list_file"
        die "OTA bundle is empty."
    fi

    while IFS= read -r _rel; do
        is_allowed_relpath "$_rel" || {
            rm -rf "$_stage" "$_list_file"
            die "SECURITY BLOCK: Disallowed path in OTA bundle: $_rel"
        }
        # Pre-flight POSIX shell syntax validation for scripts before touching live system
        case "$_rel" in
            *.sh|*.initd|etc/init.d/*|etc/local.d/*|usr/local/bin/portixos-storage|usr/local/bin/portixos-ota|usr/local/bin/portixos-backup|usr/local/bin/portixos-shutdown|usr/local/bin/portixos-powerd|usr/local/bin/portixos-firewall|usr/local/bin/portixos-stack|usr/local/bin/portixos-tunnel-run|usr/local/bin/portixos-status|usr/local/bin/fuse-overlayfs)
                sh -n "$_stage/$_rel" || {
                    rm -rf "$_stage" "$_list_file"
                    die "Syntax check failed for staged script: $_rel"
                }
                ;;
        esac
    done < "$_list_file"

    # Snapshot rollback backup of every target path (new or existing)
    _rbnew="${ROLLBACK_BASE}/latest.new.$$"
    rm -rf "$_rbnew"
    mkdir -p "$_rbnew/files"
    : > "$_rbnew/manifest-paths.txt"
    printf 'PREV_VERSION=%s\nNEW_VERSION=%s\nCREATED_AT=%s\n' "$CUR_VER" "$LAT_VER" "$(date -Iseconds 2>/dev/null || date)" > "$_rbnew/meta.txt"

    _ui_changed=0
    _panel_changed=0
    while IFS= read -r _rel; do
        [ "$_rel" = "post-install.sh" ] && continue
        printf '%s\n' "$_rel" >> "$_rbnew/manifest-paths.txt"
        _dst="${ROOT_PREFIX}/${_rel}"
        if [ -f "$_dst" ]; then
            mkdir -p "$_rbnew/files/$(dirname "$_rel")"
            cp -a "$_dst" "$_rbnew/files/$_rel"
        fi
        [ "$_rel" = "usr/local/bin/portixos-ui" ] && _ui_changed=1
        [ "$_rel" = "usr/local/bin/portix" ] && _panel_changed=1
    done < "$_list_file"

    # Swap files atomically per path
    LAST_PCT=86
    write_progress "installing" 86 "$LAST_DL" "$BUNDLE_SIZE" "Installing ${LAT_VER} system files..."
    say "Applying OTA update ${CUR_VER} -> ${LAT_VER}..."
    while IFS= read -r _rel; do
        [ "$_rel" = "post-install.sh" ] && continue
        _dst="${ROOT_PREFIX}/${_rel}"
        mkdir -p "$(dirname "$_dst")"
        _tmp="${_dst}.ota.$$"
        cp -a "$_stage/$_rel" "$_tmp" || {
            rm -f "$_tmp"
            restore_from_rollback "$_rbnew" || true
            rm -rf "$_stage" "$_rbnew" "$_list_file"
            die "Failed staging $_rel — rolled back."
        }
        [ -z "$ROOT_PREFIX" ] && chown 0:0 "$_tmp" 2>/dev/null || true
        chmod "$(expected_mode "$_rel")" "$_tmp" || {
            rm -f "$_tmp"
            restore_from_rollback "$_rbnew" || true
            rm -rf "$_stage" "$_rbnew" "$_list_file"
            die "Failed setting permissions on $_rel — rolled back."
        }
        mv -f "$_tmp" "$_dst" || {
            rm -f "$_tmp"
            restore_from_rollback "$_rbnew" || true
            rm -rf "$_stage" "$_rbnew" "$_list_file"
            die "Failed installing $_rel — rolled back."
        }
    done < "$_list_file"
    sync

    # Optional idempotent post-install hook (only on live device when ROOT_PREFIX empty)
    if [ -z "$ROOT_PREFIX" ] && [ -f "$_stage/post-install.sh" ]; then
        LAST_PCT=92
        write_progress "migrating" 92 "$LAST_DL" "$BUNDLE_SIZE" "Running post-install migrations..."
        say "Running post-install migrations..."
        chmod 0755 "$_stage/post-install.sh"
        if ! sh "$_stage/post-install.sh" >>"$LOG_FILE" 2>&1; then
            log_msg "ERROR: post-install.sh failed — rolling back"
            restore_from_rollback "$_rbnew" || true
            rm -rf "$_stage" "$_rbnew" "$_list_file"
            die "post-install.sh failed — rolled back to $CUR_VER."
        fi
    fi

    # Ignore SIGHUP/SIGPIPE so restarting portixos-ui when invoked from the UI cannot abort state commit
    trap '' HUP PIPE

    # Commit rollback snapshot and updated state BEFORE restarting portixos-ui
    rm -rf "${ROLLBACK_BASE}/latest.prev"
    [ -d "${ROLLBACK_BASE}/latest" ] && mv "${ROLLBACK_BASE}/latest" "${ROLLBACK_BASE}/latest.prev"
    mv "$_rbnew" "${ROLLBACK_BASE}/latest"
    rm -rf "${ROLLBACK_BASE}/latest.prev" "$_stage" "$_list_file"

    CUR_VER="$(read_current_version)"
    CUR_CODE="$(read_current_codename)"
    [ -z "$LAT_CODE" ] && LAT_CODE="$CUR_CODE"
    UPD_AVAIL="0"
    write_state

    _prev_ver_done="$(awk -F= '/^PREV_VERSION=/{ print $2; exit }' "${ROLLBACK_BASE}/latest/meta.txt" 2>/dev/null || true)"
    if [ "$_ui_changed" -eq 1 ] && [ -z "$ROOT_PREFIX" ] && [ -n "$CUR_VER" ] && [ "$CUR_VER" != "$_prev_ver_done" ]; then
        _pu_tmp="/run/portixos-post-update.tmp.$$"
        printf 'PREV=%s\nNEW=%s\nCODENAME=%s\n' "$_prev_ver_done" "$CUR_VER" "${CUR_CODE:-}" > "$_pu_tmp"
        chmod 0644 "$_pu_tmp" 2>/dev/null || true
        mv -f "$_pu_tmp" /run/portixos-post-update 2>/dev/null || true
    fi
    LAST_PCT=96
    write_progress "restarting" 96 "$LAST_DL" "$BUNDLE_SIZE" "Restarting Portix panel & HUD..."
    if ! restart_updated_services "$_ui_changed" "$_panel_changed"; then
        rm -f /run/portixos-post-update 2>/dev/null || true
        log_msg "ERROR: Service health check failed after OTA — rolling back"
        restore_from_rollback "${ROLLBACK_BASE}/latest" || true
        restart_updated_services "$_ui_changed" "$_panel_changed" || true
        CUR_VER="$(read_current_version)"
        write_state
        die "Post-update service health check failed — rolled back to $CUR_VER."
    fi

    prune_old_bundles "$LAT_VER"
    write_progress "done" 100 "$LAST_DL" "$BUNDLE_SIZE" "Updated cleanly to ${CUR_VER}"
    release_lock
    say "OK: Updated cleanly to $CUR_VER (rollback kept at ${ROLLBACK_BASE}/latest)."
}

cmd_rollback() {
    has_rollback || die "No rollback snapshot available."
    acquire_lock
    _prev="$(rollback_ver)"
    LAST_PCT=40
    LAST_DL=0
    BUNDLE_SIZE=0
    write_progress "rolling_back" 40 0 0 "Restoring previous files (${_prev:-snapshot})..."
    _rb_ui=0
    _rb_panel=0
    grep -qx 'usr/local/bin/portixos-ui' "${ROLLBACK_BASE}/latest/manifest-paths.txt" 2>/dev/null && _rb_ui=1
    grep -qx 'usr/local/bin/portix' "${ROLLBACK_BASE}/latest/manifest-paths.txt" 2>/dev/null && _rb_panel=1
    restore_from_rollback "${ROLLBACK_BASE}/latest" || die "Rollback copy failed."
    trap '' HUP PIPE
    CUR_VER="$(read_current_version)"
    CUR_CODE="$(read_current_codename)"
    LAT_VER="$(read_state_kv LATEST "$CUR_VER")"
    LAT_CODE="$(read_state_kv LATEST_CODENAME "")"
    UPD_AVAIL="0"
    BUNDLE_URL=""
    BUNDLE_SHA=""
    UPD_NOTES="Rolled back to ${_prev:-$CUR_VER}"
    write_state
    LAST_PCT=85
    write_progress "restarting" 85 0 0 "Restarting Portix panel & HUD..."
    restart_updated_services "$_rb_ui" "$_rb_panel" || true
    write_progress "done" 100 0 0 "Rolled back to ${_prev:-$CUR_VER}"
    release_lock
    say "OK: Rolled back to ${_prev:-$CUR_VER}."
}

cmd_channel() {
    _ch="${1:-}"
    case "$_ch" in
        stable|beta)
            OTA_CHANNEL="$_ch"
            save_conf
            say "OK: OTA channel set to $_ch."
            ;;
        *) die "Usage: portixos-ota channel <stable|beta>" ;;
    esac
}

cmd_help() {
    cat <<'EOF'
Usage: portixos-ota <command> [args]

Commands:
  status [--json]                     Show installed/latest version, channel, rollback state
  check [--json]                      Check GitHub Releases for a newer signed OTA update
  apply [--yes] [--allow-unsigned]    Download, verify (Ed25519 + SHA-256), and install atomically
        [--bundle <tar.gz> --manifest <json> [--sig <sig>]]
  rollback                            Restore previous OS binaries/scripts snapshot
  channel <stable|beta>               Switch release channel
EOF
}

load_conf

ACTION="${1:-status}"
[ $# -gt 0 ] && shift

case "$ACTION" in
    status)         cmd_status "$@" ;;
    check)          cmd_check "$@" ;;
    apply)          cmd_apply "$@" ;;
    rollback)       cmd_rollback ;;
    channel)        cmd_channel "$@" ;;
    -h|--help|help) cmd_help ;;
    *) die "Unknown command: $ACTION (run 'portixos-ota help')" ;;
esac
