#!/bin/sh
# PortixOS Adaptive Power, Thermal & Smart Battery Care Daemon (SM-G570F / Exynos 7570)
# - Plugged-in load-aware CPU/MIF/INT boosting (ECO / BALANCED / TURBO / THROTTLE / CRITICAL)
# - Reversible Smart Battery Care via Samsung sec_battery batt_slate_mode (NOT one-way store_mode!)
#   Uses battery/batt_charging_source (wire_status) so slate_mode=1 never fakes an unplug.

STATE_FILE="/run/portixos-power-state"
PAUSED_FLAG="/run/portixos-thermal-paused"
LOG_FILE="/var/log/portix/thermal.log"
BC_CONF="/etc/portix/battery-care.conf"
BC_STATE="/etc/portix/.battery-care-state"
OC_FLAG="/etc/portix/.oc-enabled"
BAT_OC_ENTER=30
BAT_OC_MAX=385         # 38.5 C max bat temp to enter 1690 MHz
SOC_OC_MAX=600         # 60.0 C max SoC temp to enter 1690 MHz
BAT_OC_DROP=400        # 40.0 C step down 1690 -> 1586 MHz
SOC_OC_DROP=680        # 68.0 C step down 1690 -> 1586 MHz

CPU_DIR="/sys/devices/system/cpu/cpu0/cpufreq"
INTER_DIR="$CPU_DIR/interactive"
SC_DIR="/sys/devices/system/cpu/cpufreq/sc-cpufreq"
MIF_MIN="/sys/class/devfreq/17000010.devfreq_mif/scaling_devfreq_min"
MIF_CUR="/sys/class/devfreq/17000010.devfreq_mif/cur_freq"
INT_MIN="/sys/class/devfreq/17000020.devfreq_int/scaling_devfreq_min"
INT_CUR="/sys/class/devfreq/17000020.devfreq_int/cur_freq"
IO_SCHED="/sys/block/mmcblk0/queue/scheduler"
SLATE_NODE="/sys/class/power_supply/battery/batt_slate_mode"
WIRE_NODE="/sys/class/power_supply/battery/batt_charging_source"
S2M_ONLINE="/sys/class/power_supply/s2mpu06-charger/online"
OTG_ONLINE="/sys/class/power_supply/otg/online"

# Thermal & load thresholds (tenths of C: 400 = 40.0 C)
BAT_TURBO_MAX=400
SOC_TURBO_MAX=650
BAT_THROTTLE_HI=430
SOC_THROTTLE_HI=740
BAT_THROTTLE_LO=400
SOC_THROTTLE_LO=660
BAT_CRIT_HI=460
SOC_CRIT_HI=820
BAT_CRIT_LO=390
SOC_CRIT_LO=600

CPU_TURBO_HI=65
CPU_TURBO_LO=35
TURBO_ENTER_TICKS=2    # 10s sustained high load
TURBO_EXIT_TICKS=4     # 20s sustained low load
BAT_ECO_ENTER=20
BAT_ECO_EXIT=25
BAT_TURBO_DROP=15
UNPLUG_RESET_SECS=120  # 2-min cable-swap grace before resetting plugged/full timers
PROBE_INTERVAL=600     # 10-min 3s probe to detect dumb-wall-charger unplug while slate=1
FULL_THRESH_CAP=95     # >=95% counts as "full" for fast Server Mode entry
INTERVAL=5
UI_HB_FILE="/run/portixos-ui.hb"
UI_WD_TIMEOUT=45
UI_WD_COOLDOWN=60
UI_WD_WINDOW=300
UI_WD_MAX=3
UI_WD_LAST=0
UI_WD_HIST=""

mkdir -p /var/log/portix /etc/portix /run

read_val() {
    if [ -r "$1" ]; then
        IFS= read -r _val < "$1" 2>/dev/null || _val=""
        [ -n "$_val" ] && printf '%s' "$_val" || printf '%s' "$2"
    else
        printf '%s' "$2"
    fi
}

write_sys() {
    if [ -w "$1" ]; then
        printf '%s\n' "$2" > "$1" 2>/dev/null || true
    fi
}

is_uint() {
    case "${1:-}" in
        ''|*[!0-9]*) return 1 ;;
        *) return 0 ;;
    esac
}

log_msg() {
    if [ -f "$LOG_FILE" ]; then
        _sz=$(wc -c < "$LOG_FILE" 2>/dev/null || echo 0)
        if is_uint "$_sz" && [ "$_sz" -gt 262144 ]; then
            tail -n 200 "$LOG_FILE" > "${LOG_FILE}.tmp" 2>/dev/null && mv -f "${LOG_FILE}.tmp" "$LOG_FILE"
        fi
    fi
    printf '%s %s\n' "$(date -Iseconds 2>/dev/null || date)" "$1" >> "$LOG_FILE"
}

fmt_dc() {
    _n="${1:-0}"
    _w=$((_n / 10))
    _f=$((_n % 10))
    [ "$_f" -lt 0 ] && _f=$((-_f))
    printf '%d.%d' "$_w" "$_f"
}

check_ui_watchdog() {
    [ -e /run/portixos-ota.lock ] && return 0
    [ -e /run/portixos-shutdown.lock ] && return 0
    [ -f "$UI_HB_FILE" ] || return 0
    _uipid="$(pidof portixos-ui 2>/dev/null || true)"
    [ -n "$_uipid" ] || return 0
    _hb_ts="$(read_val "$UI_HB_FILE" "")"
    is_uint "$_hb_ts" || return 0
    _now="$(date +%s 2>/dev/null || echo 0)"
    is_uint "$_now" || return 0
    _age=$((_now - _hb_ts))
    [ "$_age" -le "$UI_WD_TIMEOUT" ] && return 0

    # Rate-limit recoveries (60s cooldown, max 3 restarts per 5 min window)
    if [ "$UI_WD_LAST" -gt 0 ] && [ $((_now - UI_WD_LAST)) -lt "$UI_WD_COOLDOWN" ]; then
        return 0
    fi
    _kept=""
    _cnt=0
    for _t in $UI_WD_HIST; do
        if is_uint "$_t" && [ $((_now - _t)) -lt "$UI_WD_WINDOW" ]; then
            _kept="${_kept} ${_t}"
            _cnt=$((_cnt + 1))
        fi
    done
    if [ "$_cnt" -ge "$UI_WD_MAX" ]; then
        log_msg "WARN UI watchdog paused after ${_cnt} restarts in ${UI_WD_WINDOW}s (age=${_age}s)"
        return 0
    fi

    log_msg "WARN UI heartbeat stale (${_age}s > ${UI_WD_TIMEOUT}s) — sending SIGQUIT to capture deadlock stack and restarting portixos-ui"
    kill -QUIT $_uipid 2>/dev/null || true
    sleep 2
    _left="$(pidof portixos-ui 2>/dev/null || true)"
    [ -n "$_left" ] && kill -9 $_left 2>/dev/null || true
    rm -f "$UI_HB_FILE"
    if [ -x /usr/local/bin/portixos-ui ] && [ -c /dev/fb0 ]; then
        nohup /usr/local/bin/portixos-ui --mode hud >>/var/log/portixos-ui.log 2>&1 </dev/null &
        echo $! > /run/portixos-ui.pid
    fi
    UI_WD_LAST="$_now"
    UI_WD_HIST="${_kept} ${_now}"
}

init_bc_conf() {
    if [ ! -f "$BC_CONF" ]; then
        cat > "$BC_CONF" <<'EOF'
MODE=auto
PLUG_HOURS=4
FULL_MIN=60
UNPLUG_MIN=60
CAP_MIN=50
CAP_MAX=65
EOF
    fi
}

load_bc_conf() {
    BC_MODE="auto"
    BC_PLUG_HOURS=4
    BC_FULL_MIN=60
    BC_UNPLUG_MIN=60
    BC_CAP_MIN=50
    BC_CAP_MAX=65
    [ -r "$BC_CONF" ] || return 0
    while IFS='=' read -r _k _v; do
        case "$_k" in
            MODE)
                case "$_v" in auto|server|pocket) BC_MODE="$_v" ;; esac ;;
            PLUG_HOURS)
                is_uint "$_v" && [ "$_v" -ge 1 ] && [ "$_v" -le 48 ] && BC_PLUG_HOURS="$_v" ;;
            FULL_MIN)
                is_uint "$_v" && [ "$_v" -ge 5 ] && [ "$_v" -le 720 ] && BC_FULL_MIN="$_v" ;;
            UNPLUG_MIN)
                is_uint "$_v" && [ "$_v" -ge 5 ] && [ "$_v" -le 720 ] && BC_UNPLUG_MIN="$_v" ;;
            CAP_MIN)
                is_uint "$_v" && [ "$_v" -ge 30 ] && [ "$_v" -le 80 ] && BC_CAP_MIN="$_v" ;;
            CAP_MAX)
                is_uint "$_v" && [ "$_v" -ge 45 ] && [ "$_v" -le 95 ] && BC_CAP_MAX="$_v" ;;
        esac
    done < "$BC_CONF"
    if [ "$BC_CAP_MAX" -lt $((BC_CAP_MIN + 5)) ]; then
        BC_CAP_MAX=$((BC_CAP_MIN + 5))
    fi
}

load_bc_state() {
    EFF_MODE="pocket"
    PLUG_SECS=0
    FULL_SECS=0
    UNPLUG_SECS=0
    LAST_TS=0
    [ -r "$BC_STATE" ] || return 0
    while IFS='=' read -r _k _v; do
        case "$_k" in
            EFF_MODE)
                case "$_v" in server|pocket) EFF_MODE="$_v" ;; esac ;;
            PLUG_SECS)   is_uint "$_v" && PLUG_SECS="$_v" ;;
            FULL_SECS)   is_uint "$_v" && FULL_SECS="$_v" ;;
            UNPLUG_SECS) is_uint "$_v" && UNPLUG_SECS="$_v" ;;
            LAST_TS)     is_uint "$_v" && LAST_TS="$_v" ;;
        esac
    done < "$BC_STATE"
}

save_bc_state() {
    _now=$(date +%s 2>/dev/null || echo 0)
    is_uint "$_now" || _now=0
    cat > "${BC_STATE}.tmp" <<EOF
EFF_MODE=${EFF_MODE}
PLUG_SECS=${PLUG_SECS}
FULL_SECS=${FULL_SECS}
UNPLUG_SECS=${UNPLUG_SECS}
SLATE=${SLATE_CUR}
LAST_TS=${_now}
EOF
    mv -f "${BC_STATE}.tmp" "$BC_STATE"
}

set_slate() {
    _want="$1"
    _cur=$(read_val "$SLATE_NODE" 0)
    if [ "$_cur" != "$_want" ]; then
        write_sys "$SLATE_NODE" "$_want"
        SLATE_CUR="$_want"
        return 0
    fi
    SLATE_CUR="$_cur"
    return 1
}

apply_one_time_tuning() {
    write_sys "$IO_SCHED" "noop"
}

set_cpu_freq_bounds() {
    _max="$1"
    write_sys "$SC_DIR/cluster0_max_freq" "$_max"
    write_sys "$CPU_DIR/scaling_max_freq" "$_max"
    write_sys "$SC_DIR/cluster0_min_freq" "546000"
    write_sys "$CPU_DIR/scaling_min_freq" "546000"
}

oc_freq_supported() {
    if [ -r "$SC_DIR/cluster0_freq_table" ]; then
        grep -qw "1690000" "$SC_DIR/cluster0_freq_table" 2>/dev/null
        return $?
    fi
    return 1
}

oc_allowed_now() {
    [ -f "$OC_FLAG" ] || return 1
    oc_freq_supported || return 1
    [ "${PLUGGED:-0}" -eq 1 ] || return 1
    [ "${BAT_CAP:-0}" -ge "$BAT_OC_ENTER" ] || return 1
    [ "${BAT_DC:-999}" -lt "$BAT_OC_MAX" ] || return 1
    [ "${SOC_DC:-999}" -lt "$SOC_OC_MAX" ] || return 1
    return 0
}

apply_profile() {
    _p="$1"
    case "$_p" in
        ECO)
            write_sys "$CPU_DIR/scaling_governor" "interactive"
            set_cpu_freq_bounds "1144000"
            write_sys "$INTER_DIR/go_hispeed_load" "95"
            write_sys "$INTER_DIR/target_loads" "90"
            write_sys "$INTER_DIR/io_is_busy" "0"
            write_sys "$INTER_DIR/timer_rate" "20000"
            write_sys "$INTER_DIR/min_sample_time" "40000"
            write_sys "$INTER_DIR/above_hispeed_delay" "20000"
            write_sys "$INTER_DIR/boost" "0"
            write_sys "$MIF_MIN" "415000"
            write_sys "$INT_MIN" "415000"
            ;;
        BALANCED)
            write_sys "$CPU_DIR/scaling_governor" "interactive"
            set_cpu_freq_bounds "1586000"
            write_sys "$INTER_DIR/go_hispeed_load" "75"
            write_sys "$INTER_DIR/target_loads" "75"
            write_sys "$INTER_DIR/io_is_busy" "1"
            write_sys "$INTER_DIR/timer_rate" "10000"
            write_sys "$INTER_DIR/min_sample_time" "40000"
            write_sys "$INTER_DIR/above_hispeed_delay" "10000"
            write_sys "$INTER_DIR/boost" "0"
            write_sys "$MIF_MIN" "415000"
            write_sys "$INT_MIN" "415000"
            ;;
        TURBO)
            _turbo_max="1586000"
            if oc_allowed_now; then
                _turbo_max="1690000"
            fi
            CUR_TURBO_MAX="$_turbo_max"
            set_cpu_freq_bounds "$_turbo_max"
            write_sys "$CPU_DIR/scaling_governor" "performance"
            write_sys "$MIF_MIN" "666000"
            write_sys "$INT_MIN" "467000"
            ;;
        THROTTLE)
            write_sys "$CPU_DIR/scaling_governor" "interactive"
            set_cpu_freq_bounds "1040000"
            write_sys "$INTER_DIR/go_hispeed_load" "95"
            write_sys "$INTER_DIR/target_loads" "90"
            write_sys "$INTER_DIR/io_is_busy" "0"
            write_sys "$INTER_DIR/boost" "0"
            write_sys "$MIF_MIN" "415000"
            write_sys "$INT_MIN" "415000"
            ;;
        CRITICAL)
            write_sys "$CPU_DIR/scaling_governor" "interactive"
            set_cpu_freq_bounds "757000"
            write_sys "$INTER_DIR/go_hispeed_load" "99"
            write_sys "$INTER_DIR/target_loads" "95"
            write_sys "$INTER_DIR/io_is_busy" "0"
            write_sys "$INTER_DIR/boost" "0"
            write_sys "$MIF_MIN" "415000"
            write_sys "$INT_MIN" "415000"
            ;;
    esac
}

sample_cpu() {
    IFS=' ' read -r _tag _u _n _s _i _io _irq _sirq _st _rest < /proc/stat
    CUR_IDLE=$(( ${_i:-0} + ${_io:-0} ))
    CUR_TOT=$(( ${_u:-0} + ${_n:-0} + ${_s:-0} + ${_i:-0} + ${_io:-0} + ${_irq:-0} + ${_sirq:-0} + ${_st:-0} ))
}

read_sensors() {
    _wire=$(read_val "$WIRE_NODE" 1)
    _s2m=$(read_val "$S2M_ONLINE" 0)
    _otg=$(read_val "$OTG_ONLINE" 0)
    _usb_st=$(read_val /sys/class/android_usb/android0/state DISCONNECTED)
    is_uint "$_wire" || _wire=1
    REAL_PLUGGED=0
    if [ "$_wire" -gt 1 ] || [ "$_s2m" = "1" ]; then
        REAL_PLUGGED=1
    fi
    [ "$_otg" = "1" ] && REAL_PLUGGED=0

    SLATE_CUR=$(read_val "$SLATE_NODE" 0)
    if [ "$SLATE_CUR" = "1" ] && [ "${SLATE_OWNED:-0}" = "1" ]; then
        # sec_battery masks ALL power_supply online nodes while batt_slate_mode=1!
        # Detect instant PC-USB unplug via android_usb state drop; otherwise treat as plugged
        # and run a brief 3s cable probe every PROBE_INTERVAL (10 min) for dumb wall chargers.
        if [ "${SLATE_HAD_USB:-0}" = "1" ] && [ "$_usb_st" != "CONFIGURED" ]; then
            PLUGGED=0
        else
            PLUGGED=1
        fi
    else
        PLUGGED="$REAL_PLUGGED"
        if [ "$REAL_PLUGGED" = "1" ] && [ "$_usb_st" = "CONFIGURED" ]; then
            SLATE_HAD_USB=1
        else
            SLATE_HAD_USB=0
        fi
    fi

    BAT_CAP=$(read_val /sys/class/power_supply/battery/capacity 0)
    BAT_DC=$(read_val /sys/class/power_supply/battery/temp 0)
    _soc_raw=$(read_val /sys/class/thermal/thermal_zone0/temp 0)
    is_uint "$BAT_CAP" || BAT_CAP=0
    is_uint "$BAT_DC" || BAT_DC=0
    is_uint "$_soc_raw" || _soc_raw=0
    SOC_DC=$((_soc_raw / 100))
}

probe_real_cable_if_slate() {
    [ "$SLATE_CUR" = "1" ] && [ "${SLATE_OWNED:-0}" = "1" ] || return 0
    _probe_due=0
    if [ "$PLUGGED" -eq 0 ]; then
        _probe_due=1
    elif [ "${PROBE_SECS:-0}" -ge "$PROBE_INTERVAL" ]; then
        _probe_due=1
    fi
    [ "$_probe_due" -eq 1 ] || return 0

    PROBE_SECS=0
    write_sys "$SLATE_NODE" "0"
    SLATE_OWNED=0
    sleep 3
    read_sensors
    if [ "$REAL_PLUGGED" = "1" ] && [ "$EFF_MODE" = "server" ] && [ "$BAT_CAP" -gt "$BC_CAP_MIN" ]; then
        write_sys "$SLATE_NODE" "1"
        SLATE_CUR="1"
        SLATE_OWNED=1
        PLUGGED=1
    else
        log_msg "INFO BatteryCare cable probe detected unplug (real_plugged=${REAL_PLUGGED} cap=${BAT_CAP}%) — released slate=0"
    fi
}

update_battery_care() {
    _dt="$1"
    _prev_eff="$EFF_MODE"
    _dirty=0

    if [ "$PLUGGED" -eq 1 ]; then
        PLUG_SECS=$((PLUG_SECS + _dt))
        UNPLUG_SECS=0
        if [ "$BAT_CAP" -ge "$FULL_THRESH_CAP" ]; then
            FULL_SECS=$((FULL_SECS + _dt))
        else
            FULL_SECS=0
        fi
    else
        UNPLUG_SECS=$((UNPLUG_SECS + _dt))
        # Short cable swap grace: only clear plugged/full timers after 2 min unplugged
        if [ "$UNPLUG_SECS" -ge "$UNPLUG_RESET_SECS" ]; then
            PLUG_SECS=0
            FULL_SECS=0
        fi
    fi

    _plug_goal=$((BC_PLUG_HOURS * 3600))
    _full_goal=$((BC_FULL_MIN * 60))
    _unplug_goal=$((BC_UNPLUG_MIN * 60))

    case "$BC_MODE" in
        server)
            EFF_MODE="server"
            ;;
        pocket)
            EFF_MODE="pocket"
            ;;
        auto)
            if [ "$PLUGGED" -eq 1 ]; then
                if [ "$EFF_MODE" != "server" ]; then
                    if [ "$PLUG_SECS" -ge "$_plug_goal" ] || [ "$FULL_SECS" -ge "$_full_goal" ]; then
                        EFF_MODE="server"
                        _dirty=1
                    fi
                fi
            else
                if [ "$EFF_MODE" != "pocket" ] && [ "$UNPLUG_SECS" -ge "$_unplug_goal" ]; then
                    EFF_MODE="pocket"
                    _dirty=1
                fi
            fi
            ;;
    esac

    if [ "$EFF_MODE" != "$_prev_eff" ]; then
        _dirty=1
        log_msg "INFO BatteryCare ${_prev_eff}->${EFF_MODE} (mode=${BC_MODE} plugged=${PLUGGED} cap=${BAT_CAP}% ps=${PLUG_SECS}s fs=${FULL_SECS}s us=${UNPLUG_SECS}s)"
    fi

    # Foolproof charge-pause (batt_slate_mode) enforcement
    if [ "$PLUGGED" -eq 0 ] || [ "$EFF_MODE" != "server" ]; then
        SLATE_OWNED=0
        PROBE_SECS=0
        if set_slate "0"; then
            _dirty=1
            log_msg "INFO BatteryCare charge resumed (slate=0, eff=${EFF_MODE}, plugged=${PLUGGED}, cap=${BAT_CAP}%)"
        fi
    else
        if [ "$SLATE_CUR" = "1" ]; then
            PROBE_SECS=$(( ${PROBE_SECS:-0} + _dt ))
        else
            PROBE_SECS=0
        fi
        if [ "$BAT_CAP" -ge "$BC_CAP_MAX" ]; then
            SLATE_OWNED=1
            if set_slate "1"; then
                _dirty=1
                PROBE_SECS=0
                log_msg "INFO BatteryCare charge paused at ${BAT_CAP}% (slate=1, band ${BC_CAP_MIN}-${BC_CAP_MAX}%)"
            fi
        elif [ "$BAT_CAP" -le "$BC_CAP_MIN" ]; then
            SLATE_OWNED=0
            PROBE_SECS=0
            if set_slate "0"; then
                _dirty=1
                log_msg "INFO BatteryCare charge resumed at ${BAT_CAP}% (slate=0, band ${BC_CAP_MIN}-${BC_CAP_MAX}%)"
            fi
        fi
    fi

    if [ "$_dirty" -eq 1 ]; then
        save_bc_state
    fi
}

write_state() {
    _freq_khz=$(read_val "$CPU_DIR/scaling_cur_freq" 0)
    _freq_mhz=$(( ${_freq_khz:-0} / 1000 ))
    _mif_khz=$(read_val "$MIF_CUR" 0)
    _mif_mhz=$(( ${_mif_khz:-0} / 1000 ))
    _int_khz=$(read_val "$INT_CUR" 0)
    _int_mhz=$(( ${_int_khz:-0} / 1000 ))
    _line="${PROFILE}|plugged=${PLUGGED}|cpu=${CPU_PCT}|bat=$(fmt_dc "$BAT_DC")|soc=$(fmt_dc "$SOC_DC")|freq=${_freq_mhz}|mif=${_mif_mhz}|int=${_int_mhz}|cap=${BAT_CAP}|bc_mode=${BC_MODE}|bc_eff=${EFF_MODE}|slate=${SLATE_CUR}|ps=${PLUG_SECS}|fs=${FULL_SECS}|us=${UNPLUG_SECS}"
    printf '%s\n' "$_line" > "${STATE_FILE}.tmp" && mv -f "${STATE_FILE}.tmp" "$STATE_FILE"
}

if [ "${1:-}" = "--status" ]; then
    if [ -r "$STATE_FILE" ]; then
        cat "$STATE_FILE"
    else
        echo "UNKNOWN|state file missing"
    fi
    exit 0
fi

if [ "${1:-}" = "--once" ]; then
    init_bc_conf
    load_bc_conf
    load_bc_state
    sample_cpu
    PT1=$CUR_TOT; PI1=$CUR_IDLE
    sleep 1
    sample_cpu
    PT2=$CUR_TOT; PI2=$CUR_IDLE
    DT=$((PT2 - PT1))
    DI=$((PI2 - PI1))
    CPU_PCT=0
    [ "$DT" -gt 0 ] && CPU_PCT=$(( (DT - DI) * 100 / DT ))
    [ "$CPU_PCT" -lt 0 ] && CPU_PCT=0
    [ "$CPU_PCT" -gt 100 ] && CPU_PCT=100
    read_sensors
    PROFILE="BALANCED"
    if [ "$BAT_DC" -ge "$BAT_CRIT_HI" ] || [ "$SOC_DC" -ge "$SOC_CRIT_HI" ]; then
        PROFILE="CRITICAL"
    elif [ "$BAT_DC" -ge "$BAT_THROTTLE_HI" ] || [ "$SOC_DC" -ge "$SOC_THROTTLE_HI" ]; then
        PROFILE="THROTTLE"
    elif [ "$PLUGGED" -eq 0 ] || [ "$BAT_CAP" -lt "$BAT_ECO_ENTER" ]; then
        PROFILE="ECO"
    elif [ "$CPU_PCT" -ge "$CPU_TURBO_HI" ] && [ "$BAT_DC" -lt "$BAT_TURBO_MAX" ] && [ "$SOC_DC" -lt "$SOC_TURBO_MAX" ]; then
        PROFILE="TURBO"
    fi
    echo "DRYRUN ${PROFILE}|plugged=${PLUGGED}|cpu=${CPU_PCT}|bat=$(fmt_dc "$BAT_DC")|soc=$(fmt_dc "$SOC_DC")|cap=${BAT_CAP}|bc_mode=${BC_MODE}|bc_eff=${EFF_MODE}|slate=${SLATE_CUR}"
    exit 0
fi

RELOAD_REQ=0
on_hup() {
    RELOAD_REQ=1
}
cleanup() {
    trap - TERM INT EXIT HUP
    write_sys "$SLATE_NODE" "0"
    SLATE_CUR="0"
    apply_profile "BALANCED"
    save_bc_state
    log_msg "INFO portixos-powerd stopped — restored BALANCED & slate=0"
    rm -f "$STATE_FILE"
    exit 0
}
trap on_hup HUP
trap cleanup TERM INT EXIT

init_bc_conf
load_bc_conf
load_bc_state
apply_one_time_tuning
sample_cpu
PREV_TOT=$CUR_TOT; PREV_IDLE=$CUR_IDLE
read_sensors

if [ "$PLUGGED" -eq 1 ] && [ "$BAT_CAP" -ge "$BAT_ECO_ENTER" ]; then
    PROFILE="BALANCED"
else
    PROFILE="ECO"
fi
apply_profile "$PROFILE"
SLATE_OWNED=0
SLATE_HAD_USB=0
PROBE_SECS=0
CPU_PCT=0
HI_STREAK=0
LO_STREAK=0
SAVE_TICKS=0
LAST_TS=$(date +%s 2>/dev/null || echo 0)
update_battery_care 0
write_state
log_msg "INFO portixos-powerd started profile=${PROFILE} bc_mode=${BC_MODE} bc_eff=${EFF_MODE} plugged=${PLUGGED} bat=$(fmt_dc "$BAT_DC")C soc=$(fmt_dc "$SOC_DC")C cap=${BAT_CAP}% io=noop"

while true; do
    sleep "$INTERVAL" &
    _sp=$!
    wait "$_sp" 2>/dev/null || true

    _now=$(date +%s 2>/dev/null || echo 0)
    _dt_sec="$INTERVAL"
    if is_uint "$_now" && is_uint "$LAST_TS" && [ "$LAST_TS" -gt 0 ]; then
        _diff=$((_now - LAST_TS))
        if [ "$_diff" -gt 0 ] && [ "$_diff" -le 600 ]; then
            _dt_sec="$_diff"
        fi
    fi
    LAST_TS="$_now"

    if [ "$RELOAD_REQ" -eq 1 ]; then
        RELOAD_REQ=0
        load_bc_conf
        log_msg "INFO BatteryCare config reloaded mode=${BC_MODE} plug=${BC_PLUG_HOURS}h full=${BC_FULL_MIN}m unplug=${BC_UNPLUG_MIN}m band=${BC_CAP_MIN}-${BC_CAP_MAX}%"
    else
        load_bc_conf
    fi

    sample_cpu
    DT=$((CUR_TOT - PREV_TOT))
    DI=$((CUR_IDLE - PREV_IDLE))
    PREV_TOT=$CUR_TOT
    PREV_IDLE=$CUR_IDLE
    CPU_PCT=0
    if [ "$DT" -gt 0 ]; then
        CPU_PCT=$(( (DT - DI) * 100 / DT ))
        [ "$CPU_PCT" -lt 0 ] && CPU_PCT=0
        [ "$CPU_PCT" -gt 100 ] && CPU_PCT=100
    fi

    read_sensors
    probe_real_cable_if_slate
    update_battery_care "$_dt_sec"

    SAVE_TICKS=$((SAVE_TICKS + 1))
    if [ "$SAVE_TICKS" -ge 12 ]; then
        SAVE_TICKS=0
        save_bc_state
    fi

    NEXT="$PROFILE"
    if [ "$BAT_DC" -ge "$BAT_CRIT_HI" ] || [ "$SOC_DC" -ge "$SOC_CRIT_HI" ]; then
        NEXT="CRITICAL"
    elif [ "$PROFILE" = "CRITICAL" ]; then
        if [ "$BAT_DC" -le "$BAT_CRIT_LO" ] && [ "$SOC_DC" -le "$SOC_CRIT_LO" ]; then
            NEXT="THROTTLE"
        else
            NEXT="CRITICAL"
        fi
    elif [ "$BAT_DC" -ge "$BAT_THROTTLE_HI" ] || [ "$SOC_DC" -ge "$SOC_THROTTLE_HI" ]; then
        NEXT="THROTTLE"
    elif [ "$PROFILE" = "THROTTLE" ]; then
        if [ "$BAT_DC" -le "$BAT_THROTTLE_LO" ] && [ "$SOC_DC" -le "$SOC_THROTTLE_LO" ]; then
            if [ "$PLUGGED" -eq 1 ] && [ "$BAT_CAP" -ge "$BAT_ECO_ENTER" ]; then
                NEXT="BALANCED"
            else
                NEXT="ECO"
            fi
        else
            NEXT="THROTTLE"
        fi
    else
        if [ "$CPU_PCT" -ge "$CPU_TURBO_HI" ]; then
            HI_STREAK=$((HI_STREAK + 1))
            LO_STREAK=0
        elif [ "$CPU_PCT" -le "$CPU_TURBO_LO" ]; then
            LO_STREAK=$((LO_STREAK + 1))
            HI_STREAK=0
        else
            HI_STREAK=0
            LO_STREAK=0
        fi

        case "$PROFILE" in
            ECO)
                if [ "$PLUGGED" -eq 1 ] && [ "$BAT_CAP" -ge "$BAT_ECO_EXIT" ]; then
                    NEXT="BALANCED"
                    HI_STREAK=0
                    LO_STREAK=0
                fi
                ;;
            BALANCED)
                if [ "$PLUGGED" -eq 0 ] || [ "$BAT_CAP" -lt "$BAT_ECO_ENTER" ]; then
                    NEXT="ECO"
                    HI_STREAK=0
                elif [ "$HI_STREAK" -ge "$TURBO_ENTER_TICKS" ] && [ "$BAT_DC" -lt "$BAT_TURBO_MAX" ] && [ "$SOC_DC" -lt "$SOC_TURBO_MAX" ]; then
                    NEXT="TURBO"
                    LO_STREAK=0
                fi
                ;;
            TURBO)
                if [ "$PLUGGED" -eq 0 ] || [ "$BAT_CAP" -lt "$BAT_TURBO_DROP" ]; then
                    NEXT="ECO"
                    HI_STREAK=0
                    LO_STREAK=0
                elif [ "$BAT_DC" -ge "$BAT_TURBO_MAX" ] || [ "$SOC_DC" -ge "$SOC_TURBO_MAX" ]; then
                    NEXT="BALANCED"
                    HI_STREAK=0
                    LO_STREAK=0
                elif [ "$LO_STREAK" -ge "$TURBO_EXIT_TICKS" ]; then
                    NEXT="BALANCED"
                    HI_STREAK=0
                fi
                ;;
        esac
    fi

    if [ "$NEXT" != "$PROFILE" ]; then
        OLD="$PROFILE"
        PROFILE="$NEXT"
        apply_profile "$PROFILE"
        if [ "$PROFILE" = "CRITICAL" ] && [ ! -f "$PAUSED_FLAG" ]; then
            : > "$PAUSED_FLAG"
            log_msg "CRITICAL bat=$(fmt_dc "$BAT_DC")C soc=$(fmt_dc "$SOC_DC")C cap=${BAT_CAP}% — capping 757MHz & pausing Docker (nginx/panel kept online)"
            rc-service docker stop >/dev/null 2>&1 || true
        elif [ "$OLD" = "CRITICAL" ] && [ "$PROFILE" != "CRITICAL" ] && [ -f "$PAUSED_FLAG" ]; then
            rm -f "$PAUSED_FLAG"
            log_msg "INFO cooled bat=$(fmt_dc "$BAT_DC")C soc=$(fmt_dc "$SOC_DC")C — resuming Docker"
            rc-service docker start >/dev/null 2>&1 || true
        elif [ "$PROFILE" = "THROTTLE" ]; then
            log_msg "WARN ${OLD}->THROTTLE bat=$(fmt_dc "$BAT_DC")C soc=$(fmt_dc "$SOC_DC")C cpu=${CPU_PCT}%"
        elif [ "$PROFILE" = "TURBO" ]; then
            log_msg "INFO ${OLD}->TURBO cpu=${CPU_PCT}% bat=$(fmt_dc "$BAT_DC")C soc=$(fmt_dc "$SOC_DC")C cap=${BAT_CAP}% ($(( ${CUR_TURBO_MAX:-1586000} / 1000 ))MHz + MIF 666MHz + INT 467MHz)"
        else
            log_msg "INFO ${OLD}->${PROFILE} cpu=${CPU_PCT}% plugged=${PLUGGED} bat=$(fmt_dc "$BAT_DC")C soc=$(fmt_dc "$SOC_DC")C cap=${BAT_CAP}%"
        fi
    elif [ "$PROFILE" = "TURBO" ]; then
        # Live OC safety guard: drop 1690 -> 1586 MHz immediately if temps climb or .oc-enabled removed
        if [ "${CUR_TURBO_MAX:-1586000}" = "1690000" ]; then
            if [ ! -f "$OC_FLAG" ] || [ "$BAT_DC" -ge "$BAT_OC_DROP" ] || [ "$SOC_DC" -ge "$SOC_OC_DROP" ] || [ "$BAT_CAP" -lt 25 ]; then
                CUR_TURBO_MAX="1586000"
                set_cpu_freq_bounds "1586000"
                log_msg "WARN TURBO_OC step-down 1690->1586MHz bat=$(fmt_dc "$BAT_DC")C soc=$(fmt_dc "$SOC_DC")C cap=${BAT_CAP}%"
            fi
        elif oc_allowed_now; then
            CUR_TURBO_MAX="1690000"
            set_cpu_freq_bounds "1690000"
            log_msg "INFO TURBO_OC step-up 1586->1690MHz bat=$(fmt_dc "$BAT_DC")C soc=$(fmt_dc "$SOC_DC")C cap=${BAT_CAP}%"
        fi
    fi

    write_state
    check_ui_watchdog
done
