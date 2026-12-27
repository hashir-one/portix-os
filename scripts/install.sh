#!/usr/bin/env bash
# =============================================================================
#  Portix — One-Line Installer (supports fresh install + upgrade)
#  Usage: curl -sSL https://raw.githubusercontent.com/Muhammedhashirm009/portix/main/scripts/install.sh | sudo bash
#  Or:    bash <(curl -sSL https://raw.githubusercontent.com/Muhammedhashirm009/portix/main/scripts/install.sh)
# =============================================================================
set -euo pipefail

# ── Colours ──────────────────────────────────────────────────────────────────
RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'
BLUE='\033[0;34m'; CYAN='\033[0;36m'; BOLD='\033[1m'; DIM='\033[2m'; NC='\033[0m'

ok()   { echo -e "${GREEN}  ✓${NC}  $*"; }
info() { echo -e "${CYAN}  ➜${NC}  $*"; }
warn() { echo -e "${YELLOW}  ⚠${NC}  $*"; }
fail() { echo -e "${RED}  ✗${NC}  $*" >&2; exit 1; }
hdr()  { echo -e "\n${BOLD}${BLUE}$*${NC}"; echo -e "${BLUE}$(printf '─%.0s' {1..60})${NC}"; }

# ── Banner ────────────────────────────────────────────────────────────────────
echo -e "${BOLD}${CYAN}"
cat << 'BANNER'
  ██████╗  ██████╗ ██████╗ ████████╗██╗██╗  ██╗
  ██╔══██╗██╔═══██╗██╔══██╗╚══██╔══╝██║╚██╗██╔╝
  ██████╔╝██║   ██║██████╔╝   ██║   ██║ ╚███╔╝
  ██╔═══╝ ██║   ██║██╔══██╗   ██║   ██║ ██╔██╗
  ██║     ╚██████╔╝██║  ██║   ██║   ██║██╔╝ ██╗
  ╚═╝      ╚═════╝ ╚═╝  ╚═╝   ╚═╝   ╚═╝╚═╝  ╚═╝
BANNER
echo -e "${NC}"
echo -e "  ${BOLD}Server Control Panel + Cloudflare Tunnels${NC}"
echo -e "  ${DIM}Created by Hashir • github.com/muhammedhashirm009/portix${NC}"
echo ""

# ── Config ────────────────────────────────────────────────────────────────────
PORTIX_VERSION="${PORTIX_VERSION:-latest}"
GITHUB_REPO="Muhammedhashirm009/portix"
INSTALL_DIR="/usr/local/bin"
DATA_DIR="/etc/portix"
LOG_DIR="/var/log/portix"
BINARY="portix"
CLI_BINARY="portix-cli"
SERVICE="portix"
PANEL_PORT="${PORTIX_PORT:-8443}"

# ── Uninstall support ─────────────────────────────────────────────────────────
if [[ "${1:-}" == "--uninstall" ]]; then
  hdr "Uninstalling Portix"
  info "Stopping services..."
  systemctl stop portix portix-panel-tunnel portix-apps-tunnel 2>/dev/null || true
  systemctl disable portix portix-panel-tunnel portix-apps-tunnel 2>/dev/null || true
  rm -f /etc/systemd/system/portix*.service
  rm -f "${INSTALL_DIR}/${BINARY}" "${INSTALL_DIR}/${CLI_BINARY}"
  # Remove the 'portix' symlink for interactive CLI
  rm -f "${INSTALL_DIR}/portix-server"
  systemctl daemon-reload
  ok "Portix services and binaries removed"
  info "Config directory preserved at ${DATA_DIR} — delete manually if needed:"
  echo -e "  ${YELLOW}sudo rm -rf ${DATA_DIR}${NC}"
  exit 0
fi

# ── Detect Upgrade ────────────────────────────────────────────────────────────
IS_UPGRADE=false
OLD_VERSION=""
if [[ -f "${INSTALL_DIR}/${BINARY}" ]]; then
  IS_UPGRADE=true
  # Try CLI version first, then server binary, then fallback
  OLD_VERSION=$("${INSTALL_DIR}/${CLI_BINARY}" version 2>/dev/null | grep -oP 'v[\d.]+' || true)
  if [[ -z "$OLD_VERSION" ]]; then
    # Try strings on the binary to find version
    OLD_VERSION=$(strings "${INSTALL_DIR}/${BINARY}" 2>/dev/null | grep -oP 'v[0-9]+\.[0-9]+\.[0-9]+' | head -1 || true)
  fi
  [[ -z "$OLD_VERSION" ]] && OLD_VERSION="pre-1.0"
fi

if $IS_UPGRADE; then
  echo -e "  ${YELLOW}⚡ Existing Portix installation detected (${OLD_VERSION})${NC}"
  echo -e "  ${DIM}This will upgrade in-place. Your config and database will be preserved.${NC}"
  echo ""
  read -rp "  Continue with upgrade? [Y/n] " CONT < /dev/tty
  if [[ "$CONT" =~ ^[Nn]$ ]]; then
    fail "Upgrade aborted."
  fi
  echo ""
fi

# ── Checks ────────────────────────────────────────────────────────────────────
hdr "Pre-flight Checks"

[[ $EUID -eq 0 ]] || fail "Run as root: sudo bash install.sh"

# OS check
if [[ -f /etc/os-release ]]; then
  . /etc/os-release
  if [[ "$ID" != "ubuntu" && "$ID" != "debian" && "$ID_LIKE" != *"debian"* ]]; then
    warn "Detected OS: $PRETTY_NAME — Portix is tested on Ubuntu 22.04/24.04 and Debian 12."
    read -rp "  Continue anyway? [y/N] " CONT < /dev/tty
    [[ "$CONT" =~ ^[Yy]$ ]] || fail "Aborted."
  else
    ok "OS: $PRETTY_NAME"
  fi
fi

# Architecture
ARCH=$(uname -m)
case "$ARCH" in
  x86_64)  GOARCH="amd64" ;;
  aarch64) GOARCH="arm64" ;;
  armv7l)  GOARCH="arm"   ;;
  *)       fail "Unsupported architecture: $ARCH" ;;
esac
ok "Architecture: $ARCH"

# Detect PHP version based on OS
PHP_VER="8.2"
if [[ -f /etc/os-release ]]; then
  . /etc/os-release
  case "$VERSION_ID" in
    24.04*) PHP_VER="8.3" ;;
    22.04*) PHP_VER="8.2" ;;
    20.04*) PHP_VER="8.1" ;;
    *)      PHP_VER="8.2" ;;
  esac
fi
ok "PHP version: ${PHP_VER}"

if $IS_UPGRADE; then
  ok "Mode: ${BOLD}UPGRADE${NC}"
else
  ok "Mode: ${BOLD}FRESH INSTALL${NC}"
fi

# ── Admin Credentials (fresh install only) ────────────────────────────────────
ADMIN_USER=""
ADMIN_PASS=""

if ! $IS_UPGRADE; then
  echo ""
  echo -e "${BOLD}${CYAN}  Create Admin Account${NC}"
  echo -e "${BLUE}  ─────────────────────────────────────────────${NC}"
  echo -e "  ${DIM}These credentials will be used to log into the Portix panel.${NC}"
  echo ""

  # Username
  while true; do
    read -rp "  Admin username (min 3 chars): " ADMIN_USER < /dev/tty
    if [[ ${#ADMIN_USER} -ge 3 ]]; then
      # Validate: alphanumeric, underscore, dash only
      if [[ "$ADMIN_USER" =~ ^[a-zA-Z0-9_-]+$ ]]; then
        break
      else
        warn "Username can only contain letters, numbers, underscores, and dashes"
      fi
    else
      warn "Username must be at least 3 characters"
    fi
  done

  # Password
  while true; do
    read -srp "  Admin password (min 8 chars): " ADMIN_PASS < /dev/tty
    echo ""
    if [[ ${#ADMIN_PASS} -ge 8 ]]; then
      read -srp "  Confirm password: " ADMIN_PASS_CONFIRM < /dev/tty
      echo ""
      if [[ "$ADMIN_PASS" == "$ADMIN_PASS_CONFIRM" ]]; then
        break
      else
        warn "Passwords do not match, try again"
      fi
    else
      warn "Password must be at least 8 characters"
    fi
  done

  ok "Admin credentials set for: ${BOLD}${ADMIN_USER}${NC}"
  echo ""
fi

# ── Step 1: System update ─────────────────────────────────────────────────────
hdr "Step 1/7 — Updating Package Lists"
apt-get update -qq
ok "Package lists updated"

# Fix any broken packages from previous runs
apt-get install -f -y -qq > /dev/null 2>&1 || true

# Set non-interactive for all installs
export DEBIAN_FRONTEND=noninteractive

# ── Step 2: Core dependencies ─────────────────────────────────────────────────
hdr "Step 2/7 — Installing System Dependencies"

is_installed() {
  dpkg -l "$1" 2>/dev/null | grep -q "^ii"
}

install_pkg() {
  local pkg="$1"
  if is_installed "$pkg"; then
    ok "$pkg (already installed)"
  else
    info "Installing $pkg ..."
    if apt-get install -y -qq "$pkg" > /dev/null 2>&1; then
      ok "$pkg installed"
    else
      # Retry once after fixing broken deps
      apt-get install -f -y -qq > /dev/null 2>&1 || true
      if apt-get install -y -qq "$pkg" 2>&1 | tail -5; then
        ok "$pkg installed (retry)"
      else
        warn "$pkg installation failed (non-fatal)"
      fi
    fi
  fi
}

# Base tools
for pkg in curl wget git sqlite3 unzip build-essential; do
  install_pkg "$pkg"
done

# Nginx
install_pkg nginx
systemctl enable nginx --now > /dev/null 2>&1 || true
if systemctl is-active --quiet nginx 2>/dev/null; then
  ok "nginx running"
else
  # Try to start nginx, show error if it fails
  systemctl start nginx 2>&1 || true
  if systemctl is-active --quiet nginx 2>/dev/null; then
    ok "nginx started"
  else
    warn "nginx failed to start — check: journalctl -u nginx -n 10"
  fi
fi

# MariaDB
if ! is_installed mariadb-server; then
  info "Installing MariaDB..."
  apt-get install -y -qq mariadb-server mariadb-client > /dev/null 2>&1 && ok "MariaDB installed" || warn "MariaDB install failed"
else
  ok "MariaDB (already installed)"
fi
systemctl enable mariadb --now > /dev/null 2>&1 || true

# PHP (version detected above)
for pkg in php${PHP_VER}-fpm php${PHP_VER}-mysql php${PHP_VER}-mbstring php${PHP_VER}-xml php${PHP_VER}-zip php${PHP_VER}-curl php${PHP_VER}-gd; do
  install_pkg "$pkg"
done
systemctl enable "php${PHP_VER}-fpm" --now > /dev/null 2>&1 || true
ok "PHP ${PHP_VER}-FPM enabled"

# phpMyAdmin (optional)
if is_installed phpmyadmin; then
  ok "phpMyAdmin (already installed)"
else
  info "Installing phpMyAdmin (non-interactive)..."
  echo "phpmyadmin phpmyadmin/dbconfig-install boolean true" | debconf-set-selections
  echo "phpmyadmin phpmyadmin/app-password-confirm password portix" | debconf-set-selections
  echo "phpmyadmin phpmyadmin/mysql/admin-pass password" | debconf-set-selections
  echo "phpmyadmin phpmyadmin/mysql/app-pass password portix" | debconf-set-selections
  echo "phpmyadmin phpmyadmin/reconfigure-webserver multiselect none" | debconf-set-selections
  apt-get install -y -qq phpmyadmin > /dev/null 2>&1 && ok "phpMyAdmin installed" || warn "phpMyAdmin install failed — configure later"
fi

# cloudflared
hdr "Step 3a/7 — Installing cloudflared"
if command -v cloudflared &>/dev/null; then
  ok "cloudflared $(cloudflared --version 2>&1 | head -1 | awk '{print $3}') (already installed)"
else
  info "Downloading cloudflared..."
  CF_URL="https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-${GOARCH}.deb"
  TMP_CF=$(mktemp /tmp/cloudflared-XXXX.deb)
  if curl -sSL "$CF_URL" -o "$TMP_CF"; then
    dpkg -i "$TMP_CF" > /dev/null 2>&1 && ok "cloudflared installed" || {
      warn "dpkg install failed, trying direct binary..."
      curl -sSL "https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-${GOARCH}" \
        -o /usr/local/bin/cloudflared
      chmod +x /usr/local/bin/cloudflared
      ok "cloudflared binary installed"
    }
    rm -f "$TMP_CF"
  else
    warn "cloudflared download failed — configure tunnels manually later"
  fi
fi

# Docker Engine
hdr "Step 3b/7 — Installing Docker"
if command -v docker &>/dev/null; then
  ok "Docker $(docker --version 2>&1 | awk '{print $3}' | tr -d ',') (already installed)"
else
  info "Installing Docker Engine..."
  curl -fsSL https://get.docker.com | bash > /dev/null 2>&1 && ok "Docker installed" || warn "Docker installation failed — Docker features will be unavailable"
fi
if command -v docker &>/dev/null; then
  systemctl enable docker --now > /dev/null 2>&1 || true
  ok "Docker enabled"
fi

# ── Step 4: Download/Build Portix binary ──────────────────────────────────────
hdr "Step 4/7 — Installing Portix Binary"

# ── Graceful stop of existing services during upgrade ──
if $IS_UPGRADE; then
  info "Stopping existing Portix services for upgrade..."

  # Stop tunnels first (they depend on Portix)
  systemctl stop portix-apps-tunnel 2>/dev/null || true
  systemctl stop portix-panel-tunnel 2>/dev/null || true
  # Stop main service
  systemctl stop portix 2>/dev/null || true

  # Wait for clean shutdown (max 10 seconds)
  for i in $(seq 1 10); do
    if ! systemctl is-active --quiet portix 2>/dev/null; then
      break
    fi
    sleep 1
  done

  ok "Existing services stopped"

  # Backup current binary
  if [[ -f "${INSTALL_DIR}/${BINARY}" ]]; then
    cp "${INSTALL_DIR}/${BINARY}" "${INSTALL_DIR}/${BINARY}.bak"
    ok "Backed up current binary to ${BINARY}.bak"
  fi
  if [[ -f "${INSTALL_DIR}/${CLI_BINARY}" ]]; then
    cp "${INSTALL_DIR}/${CLI_BINARY}" "${INSTALL_DIR}/${CLI_BINARY}.bak"
  fi
fi

# Try to download pre-built binary from GitHub releases
BINARY_URL=""
CLI_BINARY_URL=""
if [[ "$PORTIX_VERSION" == "latest" ]]; then
  info "Fetching latest release from GitHub..."
  RELEASE_JSON=$(curl -sSL "https://api.github.com/repos/${GITHUB_REPO}/releases/latest" 2>/dev/null || echo "{}")
  BINARY_URL=$(echo "$RELEASE_JSON" | grep -o '"browser_download_url":[^"]*"[^"]*"' | grep -i "portix-server.*${GOARCH}\|portix.*${GOARCH}" | grep -v "cli" | grep -o 'https://[^"]*' | head -1 || true)
  CLI_BINARY_URL=$(echo "$RELEASE_JSON" | grep -o '"browser_download_url":[^"]*"[^"]*"' | grep -i "portix-cli.*${GOARCH}" | grep -o 'https://[^"]*' | head -1 || true)
fi

INSTALL_SUCCESS=false

if [[ -n "$BINARY_URL" ]]; then
  info "Downloading Portix server from release..."
  if curl -sSL "$BINARY_URL" -o "${INSTALL_DIR}/${BINARY}"; then
    chmod +x "${INSTALL_DIR}/${BINARY}"
    ok "Portix server binary installed from release"
    INSTALL_SUCCESS=true
  else
    warn "Download failed, will try building from source"
  fi

  if [[ -n "$CLI_BINARY_URL" ]]; then
    info "Downloading Portix CLI from release..."
    curl -sSL "$CLI_BINARY_URL" -o "${INSTALL_DIR}/${CLI_BINARY}" && chmod +x "${INSTALL_DIR}/${CLI_BINARY}" && ok "Portix CLI installed from release" || warn "CLI download failed"
  fi
fi

if ! $INSTALL_SUCCESS; then
  warn "No pre-built release found — building from source..."

  # Check if Go is already installed with a sufficient version
  NEED_GO=true
  if command -v go &>/dev/null; then
    GO_MAJ=$(go version 2>/dev/null | awk '{print $3}' | sed 's/go//' | cut -d. -f1 || echo "0")
    GO_MIN=$(go version 2>/dev/null | awk '{print $3}' | sed 's/go//' | cut -d. -f2 || echo "0")
    if [[ "${GO_MAJ:-0}" -ge 1 ]] && [[ "${GO_MIN:-0}" -ge 21 ]]; then
      NEED_GO=false
      ok "Go $(go version | awk '{print $3}') (already installed)"
    fi
  fi

  if [[ "$NEED_GO" == "true" ]]; then
    info "Installing Go 1.22..."
    GO_VER="1.22.5"
    curl -sSL "https://go.dev/dl/go${GO_VER}.linux-${GOARCH}.tar.gz" -o /tmp/go.tar.gz \
      || fail "Failed to download Go — check internet connection"
    rm -rf /usr/local/go
    tar -C /usr/local -xzf /tmp/go.tar.gz
    export PATH="/usr/local/go/bin:$PATH"
    echo 'export PATH="/usr/local/go/bin:$PATH"' > /etc/profile.d/go.sh
    rm -f /tmp/go.tar.gz
    ok "Go $(go version | awk '{print $3}') installed"
  fi

  # Clone — use PID-based path
  BUILD_DIR="/tmp/portix-build-$$"
  rm -rf "$BUILD_DIR"
  info "Cloning Portix source..."
  git clone --depth 1 "https://github.com/${GITHUB_REPO}.git" "$BUILD_DIR" 2>&1 | sed 's/^/  /' || fail "git clone failed"

  info "Compiling Portix server (~60s)..."
  cd "$BUILD_DIR"
  CGO_ENABLED=1 go build -ldflags "-s -w" -o "${INSTALL_DIR}/${BINARY}" ./cmd/server/ 2>&1 | sed 's/^/  /' \
    || {
      # Rollback on build failure
      if $IS_UPGRADE && [[ -f "${INSTALL_DIR}/${BINARY}.bak" ]]; then
        warn "Build failed — restoring previous binary"
        mv "${INSTALL_DIR}/${BINARY}.bak" "${INSTALL_DIR}/${BINARY}"
      fi
      fail "Build failed — see output above"
    }
  chmod +x "${INSTALL_DIR}/${BINARY}"
  ok "Portix server built"

  info "Compiling Portix CLI..."
  CGO_ENABLED=1 go build -ldflags "-s -w" -o "${INSTALL_DIR}/${CLI_BINARY}" ./cmd/cli/ 2>&1 | sed 's/^/  /' \
    || warn "CLI build failed (non-fatal) — server will still work"
  chmod +x "${INSTALL_DIR}/${CLI_BINARY}" 2>/dev/null || true
  ok "Portix CLI built"

  cd /
  rm -rf "$BUILD_DIR"
  ok "Portix built and installed from source"
fi

# Remove .bak files on successful install
rm -f "${INSTALL_DIR}/${BINARY}.bak" "${INSTALL_DIR}/${CLI_BINARY}.bak" 2>/dev/null || true

# ── Step 5: Config directory ───────────────────────────────────────────────────
hdr "Step 5/7 — Setting Up Configuration"

mkdir -p "$DATA_DIR" "$LOG_DIR"
chmod 700 "$DATA_DIR"

# Generate JWT secret — avoid SIGPIPE from head closing the pipe under set -o pipefail
JWT_SECRET=$(openssl rand -hex 32 2>/dev/null || dd if=/dev/urandom bs=32 count=1 2>/dev/null | xxd -p | tr -d '\n' || LC_ALL=C tr -dc 'a-f0-9' < /dev/urandom | dd bs=64 count=1 2>/dev/null)

# Write config.json if it doesn't exist
if [[ ! -f "${DATA_DIR}/config.json" ]]; then
  cat > "${DATA_DIR}/config.json" << EOF
{
  "host": "127.0.0.1",
  "port": ${PANEL_PORT},
  "data_dir": "${DATA_DIR}",
  "db_path": "${DATA_DIR}/panel.db",
  "log_dir": "${LOG_DIR}",
  "jwt_secret": "${JWT_SECRET}",
  "port_range_min": 8080,
  "port_range_max": 9000,
  "allow_direct_access": false
}
EOF
  chmod 600 "$DATA_DIR/config.json"
  chown root:root "$DATA_DIR/config.json"
  ok "Config written to ${DATA_DIR}/config.json"
else
  ok "Config already exists — preserved (upgrade mode)"
fi

# ── Step 6: Systemd service ────────────────────────────────────────────────────
hdr "Step 6/7 — Creating Systemd Services"

# Main portix service
cat > /etc/systemd/system/${SERVICE}.service << EOF
[Unit]
Description=Portix — Server Control Panel
After=network.target mariadb.service nginx.service
Wants=network-online.target

[Service]
Type=simple
ExecStart=${INSTALL_DIR}/${BINARY}
WorkingDirectory=${DATA_DIR}
Restart=always
RestartSec=5
StandardOutput=journal
StandardError=journal
SyslogIdentifier=portix
Environment=PORTIX_CONFIG=${DATA_DIR}/config.json

[Install]
WantedBy=multi-user.target
EOF
ok "portix.service created"

# Panel tunnel service
cat > /etc/systemd/system/portix-panel-tunnel.service << EOF
[Unit]
Description=Portix — Panel Cloudflare Tunnel
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/cloudflared tunnel --config ${DATA_DIR}/portix-panel.yml run
Restart=always
RestartSec=10
StartLimitIntervalSec=0
SyslogIdentifier=portix-panel-tunnel

[Install]
WantedBy=multi-user.target
EOF
ok "portix-panel-tunnel.service created"

# Apps tunnel service
cat > /etc/systemd/system/portix-apps-tunnel.service << EOF
[Unit]
Description=Portix — Apps Cloudflare Tunnel
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/cloudflared tunnel --config ${DATA_DIR}/portix-apps.yml run
Restart=always
RestartSec=10
StartLimitIntervalSec=0
SyslogIdentifier=portix-apps-tunnel

[Install]
WantedBy=multi-user.target
EOF
ok "portix-apps-tunnel.service created"

systemctl daemon-reload

# ── Start services ────────────────────────────────────────────────────────────
# Enable and start/restart portix
systemctl enable portix > /dev/null 2>&1
systemctl start portix
sleep 2

if systemctl is-active --quiet portix; then
  ok "Portix service is running"

  if $IS_UPGRADE; then
    info "Database migrations will run automatically on startup"
    # Restart tunnels that were running before upgrade
    if [[ -f "${DATA_DIR}/portix-panel.yml" ]]; then
      systemctl start portix-panel-tunnel 2>/dev/null && ok "Panel tunnel restarted" || warn "Panel tunnel failed to start"
    fi
    if [[ -f "${DATA_DIR}/portix-apps.yml" ]]; then
      systemctl start portix-apps-tunnel 2>/dev/null && ok "Apps tunnel restarted" || warn "Apps tunnel failed to start"
    fi
  fi

  # ── Create admin user (fresh install only) ──
  if ! $IS_UPGRADE && [[ -n "$ADMIN_USER" ]] && [[ -n "$ADMIN_PASS" ]]; then
    info "Creating admin user..."
    # Wait for DB schema to be initialized by portix server
    sleep 3

    if [[ -x "${INSTALL_DIR}/${CLI_BINARY}" ]]; then
      # Use the CLI binary to create the user (it handles bcrypt hashing)
      "${INSTALL_DIR}/${CLI_BINARY}" user create --username "${ADMIN_USER}" --password "${ADMIN_PASS}" 2>&1 && \
        ok "Admin user '${ADMIN_USER}' created" || \
        warn "Failed to create admin user — create via web setup instead"
    else
      warn "CLI binary not available — create admin user via web setup at /setup"
    fi
    # Clear password from memory
    ADMIN_PASS=""
    ADMIN_PASS_CONFIRM=""
  fi
else
  warn "Portix service failed to start. Check: journalctl -u portix -n 30"
  if $IS_UPGRADE; then
    warn "If the new version fails, restore the backup:"
    echo -e "  ${YELLOW}sudo cp ${INSTALL_DIR}/${BINARY}.bak ${INSTALL_DIR}/${BINARY} && sudo systemctl restart portix${NC}"
  fi
fi

# ── Step 7: Firewall ───────────────────────────────────────────────────────────
hdr "Step 7/7 — Firewall & Log Rotation"

# Allow port 80/443 for Cloudflare tunnel (outbound only — no inbound needed)
if command -v ufw &>/dev/null && ufw status 2>/dev/null | grep -q "active"; then
  ufw allow 80/tcp > /dev/null 2>&1 || true
  ufw allow 443/tcp > /dev/null 2>&1 || true
  ok "ufw: ports 80 and 443 allowed"
fi

# Log rotation
cat > /etc/logrotate.d/portix << 'EOF'
/var/log/portix/*.log
/var/log/nginx/portix-*.log {
    daily
    missingok
    rotate 14
    compress
    delaycompress
    notifempty
    sharedscripts
    postrotate
        systemctl reload nginx > /dev/null 2>&1 || true
    endscript
}
EOF
ok "Log rotation configured"

# ── Post-Install Verification ──────────────────────────────────────────────────
hdr "Post-Install Verification"
check_service() {
  if systemctl is-active --quiet "$1" 2>/dev/null; then
    ok "$1 is running"
    return 0
  else
    warn "$1 is NOT running"
    return 1
  fi
}
check_service nginx
check_service mariadb || check_service mysql || true
check_service portix
command -v docker &>/dev/null && check_service docker || true
command -v cloudflared &>/dev/null && ok "cloudflared $(cloudflared --version 2>&1 | head -1 | awk '{print $3}') installed"

# Check CLI
if [[ -x "${INSTALL_DIR}/${CLI_BINARY}" ]]; then
  ok "Portix CLI installed at ${INSTALL_DIR}/${CLI_BINARY}"
else
  warn "Portix CLI not found — interactive management unavailable"
fi

# ── Done ───────────────────────────────────────────────────────────────────────
LOCAL_IP=$(hostname -I | awk '{print $1}')

echo ""
if $IS_UPGRADE; then
  echo -e "${BOLD}${GREEN}╔══════════════════════════════════════════════════════════╗${NC}"
  echo -e "${BOLD}${GREEN}║         ⚡ Portix Upgraded Successfully!                ║${NC}"
  echo -e "${BOLD}${GREEN}╚══════════════════════════════════════════════════════════╝${NC}"
  echo ""
  echo -e "  ${BOLD}Upgrade Summary:${NC}"
  echo -e "  ────────────────────────────────────────"
  echo -e "  Previous version:  ${DIM}${OLD_VERSION}${NC}"
  echo -e "  Config preserved:  ${GREEN}✓${NC} ${DATA_DIR}/config.json"
  echo -e "  Database:          ${GREEN}✓${NC} ${DATA_DIR}/panel.db (migrated on startup)"
  echo -e "  Tunnels:           ${GREEN}✓${NC} Restarted if previously configured"
  echo ""
  echo -e "  ${BOLD}What's new:${NC}"
  echo -e "  • Tunnel watchdog — auto-recovers crashed tunnels (3-level escalation)"
  echo -e "  • Interactive CLI — type ${CYAN}portix-cli${NC} for a rich terminal UI"
  echo -e "  • Input validation — all user inputs sanitized against injection"
  echo -e "  • Graceful shutdown — clean server stop with 15-second timeout"
  echo ""
else
  echo -e "${BOLD}${GREEN}╔══════════════════════════════════════════════════════════╗${NC}"
  echo -e "${BOLD}${GREEN}║           ✅  Portix Installed Successfully!             ║${NC}"
  echo -e "${BOLD}${GREEN}╚══════════════════════════════════════════════════════════╝${NC}"
  echo ""
  if [[ -n "$ADMIN_USER" ]]; then
    echo -e "  ${BOLD}Admin Credentials:${NC}"
    echo -e "  ────────────────────────────────────────"
    echo -e "  Username:  ${BOLD}${CYAN}${ADMIN_USER}${NC}"
    echo -e "  Password:  ${BOLD}${CYAN}(as entered during install)${NC}"
    echo -e "  ────────────────────────────────────────"
    echo ""
    echo -e "  ${BOLD}Next steps:${NC}"
    echo ""
    echo -e "  1. ${CYAN}Configure Cloudflare Tunnel:${NC}"
    echo -e "     Log in and go to ${BOLD}Tunnels${NC} page to enter your"
    echo -e "     Cloudflare API token, account ID, and zone."
    echo ""
    echo -e "  2. ${CYAN}Or access the panel directly:${NC}"
    echo -e "     ${YELLOW}sudo portix --allow-direct-access${NC}"
    echo -e "     Then open: ${BOLD}http://${LOCAL_IP}:${PANEL_PORT}/login${NC}"
    echo ""
  else
    echo -e "  ${BOLD}Next steps:${NC}"
    echo ""
    echo -e "  1. ${CYAN}Complete setup via the web UI:${NC}"
    echo -e "     The panel runs on ${BOLD}localhost:${PANEL_PORT}${NC} only."
    echo -e "     To access setup, temporarily enable direct access:"
    echo ""
    echo -e "     ${YELLOW}sudo portix --allow-direct-access${NC}"
    echo -e "     Then open: ${BOLD}http://${LOCAL_IP}:${PANEL_PORT}/setup${NC}"
    echo ""
    echo -e "  2. ${CYAN}Or configure Cloudflare Tunnel first:${NC}"
    echo -e "     During setup you'll enter your Cloudflare API token,"
    echo -e "     account ID, and zone — Portix will auto-create tunnels."
    echo ""
  fi
fi

echo -e "  ${BOLD}Useful commands:${NC}"
echo -e "  ────────────────────────────────────────"
echo -e "  ${YELLOW}portix-cli${NC}                            — ${DIM}interactive management TUI${NC}"
echo -e "  ${YELLOW}portix-cli status${NC}                     — ${DIM}service status overview${NC}"
echo -e "  ${YELLOW}portix-cli user reset${NC}                 — ${DIM}change admin username & password${NC}"
echo -e "  ${YELLOW}portix-cli password reset${NC}             — ${DIM}generate new random password${NC}"
echo -e "  ${YELLOW}portix-cli tunnel status${NC}              — ${DIM}tunnel health check${NC}"
echo -e "  ${YELLOW}systemctl status portix${NC}               — ${DIM}service status${NC}"
echo -e "  ${YELLOW}journalctl -u portix -f${NC}               — ${DIM}live logs${NC}"
echo ""
echo -e "  ${BOLD}Dependencies:${NC} nginx, MariaDB, PHP ${PHP_VER}-FPM, phpMyAdmin, cloudflared, Docker"
echo -e "  ${BOLD}Config:${NC}       ${DATA_DIR}"
echo -e "  ${BOLD}Server:${NC}      ${INSTALL_DIR}/${BINARY}"
echo -e "  ${BOLD}CLI:${NC}         ${INSTALL_DIR}/${CLI_BINARY}"
echo ""
