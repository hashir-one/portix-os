#!/bin/sh
# PortixOS Backup Utility (SQLite + MariaDB + Configs + optional /var/www sites)
# Usage: portixos-backup [--with-sites] [--label manual|auto|pre-restore]
set -eu

WITH_SITES=0
LABEL="auto"
while [ $# -gt 0 ]; do
  case "$1" in
    --with-sites) WITH_SITES=1 ;;
    --label) shift; LABEL="${1:-auto}" ;;
  esac
  shift
done

STAMP="$(date +%Y%m%d-%H%M%S)"
DIR="/var/backups/portixos/${STAMP}"
BACKUP_LOG="/var/log/portixos-backup.log"
BACKUP_LOCK="/run/portixos-backup.lock"
mkdir -p /var/log /run
if [ -x /usr/local/bin/portixos-storage ] && /usr/local/bin/portixos-storage is-protected backups; then
  echo "$(date -Iseconds) backup SKIPPED: backups target is SD card but drive is not mounted" >> "$BACKUP_LOG"
  exit 1
fi
if ! mkdir "$BACKUP_LOCK" 2>/dev/null; then
  echo "$(date -Iseconds) backup SKIPPED: another backup is already running" >> "$BACKUP_LOG"
  exit 1
fi
trap 'rmdir "$BACKUP_LOCK" 2>/dev/null || true' EXIT INT TERM
mkdir -p "$DIR"
chmod 700 /var/backups/portixos "$DIR" 2>/dev/null || true

HAS_SQLITE=0
HAS_MARIADB=0
HAS_SITES=0
WARN=""

# 1. SQLite safe online backup
if [ -f /etc/portix/panel.db ]; then
  if command -v sqlite3 >/dev/null 2>&1; then
    sqlite3 /etc/portix/panel.db ".backup '$DIR/panel.db'"
  else
    cp -f /etc/portix/panel.db "$DIR/panel.db"
  fi
  [ -s "$DIR/panel.db" ] && HAS_SQLITE=1
fi

# 2. MariaDB dump — check REAL socket (not OpenRC status alone!)
if [ -S /run/mysqld/mysqld.sock ]; then
  if mariadb-dump --user=root --all-databases --single-transaction --routines --triggers 2>/dev/null | gzip -6 > "$DIR/mariadb-all.sql.gz"; then
    if [ -s "$DIR/mariadb-all.sql.gz" ]; then
      HAS_MARIADB=1
    else
      rm -f "$DIR/mariadb-all.sql.gz"
      WARN="mariadb dump empty"
    fi
  else
    rm -f "$DIR/mariadb-all.sql.gz"
    WARN="mariadb-dump failed"
  fi
else
  WARN="mariadb socket missing — DB dump skipped"
fi

# 3. Configs & PortixOS prefs (never stores rotated logs/dbs)
tar -czf "$DIR/configs.tar.gz" \
  /etc/portix/config.json /etc/portix/portix-*.yml /etc/portix/tunnel-*-creds.json \
  /etc/portix/wpa_supplicant.conf /etc/portix/battery-care.conf /etc/portix/storage.conf /etc/portix/.ui-prefs \
  /etc/nginx/sites-enabled /etc/docker/daemon.json /etc/my.cnf.d/portixos.cnf \
  /etc/local.d /etc/sysctl.d/99-portix.conf 2>/dev/null || true

# 4. Optional websites tarball
if [ "$WITH_SITES" -eq 1 ] && [ -d /var/www ]; then
  tar -czf "$DIR/sites.tar.gz" -C /var www 2>/dev/null || true
  [ -s "$DIR/sites.tar.gz" ] && HAS_SITES=1
fi

cat > "$DIR/manifest.json" <<EOF
{"name":"${STAMP}","label":"${LABEL}","created_at":"$(date -Iseconds)","sqlite":${HAS_SQLITE},"mariadb":${HAS_MARIADB},"sites":${HAS_SITES},"warning":"${WARN}"}
EOF

chmod 600 "$DIR"/* 2>/dev/null || true

# Prune old automatic backups (>7 days), always keeping newest 2
COUNT="$(find /var/backups/portixos -mindepth 1 -maxdepth 1 -type d | wc -l)"
if [ "$COUNT" -gt 2 ]; then
  find /var/backups/portixos -mindepth 1 -maxdepth 1 -type d -mtime +7 -exec rm -rf {} + 2>/dev/null || true
fi

SZ="$(du -sh "$DIR" | cut -f1)"
if [ -n "$WARN" ]; then
  echo "$(date -Iseconds) backup WARN: $DIR ($SZ) [$WARN]" >> "$BACKUP_LOG"
else
  echo "$(date -Iseconds) backup OK: $DIR ($SZ) [sqlite=$HAS_SQLITE mariadb=$HAS_MARIADB sites=$HAS_SITES]" >> "$BACKUP_LOG"
fi
echo "$DIR"
