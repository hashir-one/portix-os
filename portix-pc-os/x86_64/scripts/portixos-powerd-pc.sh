#!/bin/sh
# PortixOS PC adaptive x86 power, thermal & battery-care daemon
# Supports Intel Core 2 Duo (acpi-cpufreq), modern Intel/AMD (intel_pstate/amd_pstate),
# hwmon/lm-sensors thermal safety, and optional laptop battery charge thresholds.
set -u

MODE_FILE="/etc/portix/power-mode"
STATE_FILE="/run/portixos-power-state"
mkdir -p /etc/portix /run
trap 'exit 0' TERM INT

get_mode() {
    if [ -f "$MODE_FILE" ]; then
        m="$(tr -d ' \t\r\n' < "$MODE_FILE" | tr 'A-Z' 'a-z')"
        case "$m" in eco|balanced|turbo|auto) echo "$m"; return ;; esac
    fi
    echo "balanced"
}

read_max_temp_c() {
    max_t=0
    for tf in /sys/class/thermal/thermal_zone*/temp /sys/class/hwmon/hwmon*/temp*_input; do
        [ -r "$tf" ] || continue
        raw="$(cat "$tf" 2>/dev/null || echo 0)"
        case "$raw" in ""|*[!0-9]*) continue ;; esac
        t="$((raw / 1000))"
        if [ "$t" -gt "$max_t" ] && [ "$t" -lt 130 ]; then
            max_t="$t"
        fi
    done
    echo "$max_t"
}

read_cpu_pct() {
    # Quick /proc/stat delta over 1s
    read -r _ u1 n1 s1 i1 w1 q1 sq1 _ < /proc/stat
    sleep 1
    read -r _ u2 n2 s2 i2 w2 q2 sq2 _ < /proc/stat
    t1=$((u1 + n1 + s1 + i1 + w1 + q1 + sq1))
    t2=$((u2 + n2 + s2 + i2 + w2 + q2 + sq2))
    dt=$((t2 - t1))
    di=$(( (i2 + w2) - (i1 + w1) ))
    if [ "$dt" -le 0 ]; then echo 0; return; fi
    echo $(( ((dt - di) * 100) / dt ))
}

set_governor() {
    gov="$1"
    for g in /sys/devices/system/cpu/cpu*/cpufreq/scaling_governor; do
        [ -w "$g" ] || continue
        avail="$(dirname "$g")/scaling_available_governors"
        if [ -r "$avail" ] && grep -qw "$gov" "$avail"; then
            echo "$gov" > "$g" 2>/dev/null || true
        fi
    done
}

apply_battery_cap() {
    cap="$(cat /etc/portix/battery-cap 2>/dev/null || echo 80)"
    for f in /sys/class/power_supply/BAT*/charge_control_end_threshold /sys/class/power_supply/BAT*/charge_stop_threshold; do
        [ -w "$f" ] && echo "$cap" > "$f" 2>/dev/null || true
    done
}

apply_battery_cap
while true; do
    mode="$(get_mode)"
    temp="$(read_max_temp_c)"
    cpu="$(read_cpu_pct)"
    ac=0
    for af in /sys/class/power_supply/A*/online /sys/class/power_supply/ACAD/online; do
        [ -r "$af" ] && [ "$(cat "$af" 2>/dev/null)" = "1" ] && ac=1
    done

    eff="BALANCED"
    if [ "$temp" -ge 85 ]; then
        set_governor powersave
        eff="THROTTLE"
    elif [ "$mode" = "eco" ]; then
        set_governor powersave
        eff="ECO"
    elif [ "$mode" = "turbo" ]; then
        set_governor performance
        eff="TURBO"
    elif [ "$mode" = "auto" ]; then
        if [ "$ac" = "1" ] && [ "$cpu" -ge 65 ] && [ "$temp" -lt 78 ]; then
            set_governor performance
            eff="TURBO"
        elif [ "$ac" = "0" ] || [ "$cpu" -lt 15 ]; then
            set_governor powersave
            eff="ECO"
        else
            set_governor schedutil
            set_governor ondemand
            eff="BALANCED"
        fi
    else
        set_governor schedutil
        set_governor ondemand
        eff="BALANCED"
    fi

    cpu_mhz=0
    for cf in /sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq; do
        [ -r "$cf" ] && cpu_mhz="$(( $(cat "$cf" 2>/dev/null || echo 0) / 1000 ))"
    done
    bat_health=-1
    bat_mv=0
    for bd in /sys/class/power_supply/BAT*; do
        [ -d "$bd" ] || continue
        ef="$(cat "$bd/energy_full" 2>/dev/null || cat "$bd/charge_full" 2>/dev/null || echo 0)"
        ed="$(cat "$bd/energy_full_design" 2>/dev/null || cat "$bd/charge_full_design" 2>/dev/null || echo 0)"
        if [ "$ed" -gt 0 ] 2>/dev/null && [ "$ef" -gt 0 ] 2>/dev/null; then
            bat_health="$(( (ef * 100) / ed ))"
            [ "$bat_health" -gt 100 ] && bat_health=100
        fi
        uv="$(cat "$bd/voltage_now" 2>/dev/null || echo 0)"
        [ "$uv" -gt 0 ] 2>/dev/null && bat_mv="$(( uv / 1000 ))"
        break
    done
    printf '{"state":"%s","mode":"%s","cpu_pct":%s,"cpu_mhz":%s,"temp_c":%s,"ac_online":%s,"bat_health":%s,"bat_mv":%s}\n' \
        "$eff" "$mode" "$cpu" "$cpu_mhz" "$temp" "$ac" "$bat_health" "$bat_mv" > "$STATE_FILE.tmp" && mv -f "$STATE_FILE.tmp" "$STATE_FILE"
    sleep 4
done
