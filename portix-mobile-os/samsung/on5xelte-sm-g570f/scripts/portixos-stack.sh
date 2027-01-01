#!/bin/sh
# portixos-stack — First-time Web/PHP/Database Stack Manager for PortixOS (Alpine Linux aarch64)
# Usage: portixos-stack {status|install-web|install-db|install-pma|install-all}
set -eu

ACTION="${1:-status}"

ensure_www_data() {
  getent group www-data >/dev/null 2>&1 || addgroup -S www-data
  id www-data >/dev/null 2>&1 || adduser -S -D -H -G www-data -s /sbin/nologin www-data
  addgroup nginx www-data >/dev/null 2>&1 || true
  addgroup www-data nginx >/dev/null 2>&1 || true
}

install_web() {
  echo "[portixos-stack] Installing Nginx + PHP 8.3 FPM + extensions + Composer..."
  ensure_www_data
  apk update
  apk add --no-cache \
    nginx \
    php83 php83-fpm php83-common php83-cli php83-opcache \
    php83-mysqli php83-pdo php83-pdo_mysql php83-pdo_sqlite php83-sqlite3 \
    php83-mbstring php83-xml php83-dom php83-simplexml php83-xmlwriter php83-xmlreader \
    php83-zip php83-curl php83-gd php83-bcmath php83-intl \
    php83-openssl php83-session php83-ctype php83-fileinfo php83-tokenizer \
    php83-iconv php83-phar php83-zlib php83-pecl-redis \
    composer 2>&1 || \
  apk add --no-cache \
    nginx php83 php83-fpm php83-common php83-cli php83-opcache \
    php83-mysqli php83-pdo php83-pdo_mysql php83-pdo_sqlite php83-sqlite3 \
    php83-mbstring php83-xml php83-dom php83-simplexml php83-xmlwriter php83-xmlreader \
    php83-zip php83-curl php83-gd php83-bcmath php83-intl \
    php83-openssl php83-session php83-ctype php83-fileinfo php83-tokenizer \
    php83-iconv php83-phar php83-zlib

  # Symlinks for Portix Linux mode compatibility
  [ -x /usr/bin/php83 ] && ln -sf /usr/bin/php83 /usr/bin/php
  [ -x /usr/bin/php83 ] && ln -sf /usr/bin/php83 /usr/bin/php8.3
  [ -x /etc/init.d/php-fpm83 ] && ln -sf /etc/init.d/php-fpm83 /etc/init.d/php8.3-fpm

  # Prepare PHP-FPM socket dir & nginx runtime dir matching /var/run/php/php8.3-fpm.sock
  mkdir -p /var/run/php /run/nginx /var/log/nginx /etc/nginx/sites-enabled /etc/nginx/sites-available /var/www
  chown -R www-data:www-data /var/run/php /var/www 2>/dev/null || true

  # Ensure /var/run/php & /run/nginx exist on every boot (tmpfs /run)
  cat > /etc/local.d/01-portixos-stack.start <<'ST'
#!/bin/sh
mkdir -p /var/run/php /run/nginx /var/log/nginx
chown www-data:www-data /var/run/php 2>/dev/null || true
chmod 0775 /var/run/php
[ -S /var/run/php/php8.3-fpm.sock ] && ln -sf /var/run/php/php8.3-fpm.sock /var/run/php/php8.2-fpm.sock || true
ST
  chmod 0755 /etc/local.d/01-portixos-stack.start

  WWWCONF="/etc/php83/php-fpm.d/www.conf"
  if [ -f "$WWWCONF" ]; then
    sed -i 's|^listen = .*|listen = /var/run/php/php8.3-fpm.sock|' "$WWWCONF"
    sed -i 's|^;*listen.owner = .*|listen.owner = nginx|' "$WWWCONF"
    sed -i 's|^;*listen.group = .*|listen.group = www-data|' "$WWWCONF"
    sed -i 's|^;*listen.mode = .*|listen.mode = 0660|' "$WWWCONF"
    sed -i 's|^user = .*|user = www-data|' "$WWWCONF"
    sed -i 's|^group = .*|group = www-data|' "$WWWCONF"
    # Conservative memory tuning for 1.8 GB RAM device
    sed -i 's|^pm.max_children = .*|pm.max_children = 8|' "$WWWCONF"
    sed -i 's|^pm.start_servers = .*|pm.start_servers = 2|' "$WWWCONF"
    sed -i 's|^pm.min_spare_servers = .*|pm.min_spare_servers = 1|' "$WWWCONF"
    sed -i 's|^pm.max_spare_servers = .*|pm.max_spare_servers = 3|' "$WWWCONF"
  fi
  # Ensure sensible upload limits in php.ini
  if [ -f /etc/php83/php.ini ]; then
    sed -i 's|^upload_max_filesize = .*|upload_max_filesize = 64M|' /etc/php83/php.ini
    sed -i 's|^post_max_size = .*|post_max_size = 64M|' /etc/php83/php.ini
    sed -i 's|^memory_limit = .*|memory_limit = 128M|' /etc/php83/php.ini
  fi

  # Wire /etc/nginx/sites-enabled/*.conf into Alpine's /etc/nginx/nginx.conf
  if ! grep -q "sites-enabled" /etc/nginx/nginx.conf; then
    sed -i 's|include /etc/nginx/http.d/\*.conf;|include /etc/nginx/http.d/*.conf;\n\tinclude /etc/nginx/sites-enabled/*.conf;|' /etc/nginx/nginx.conf
  fi
  # Remove default port-80 conflict if present or move to harmless loopback test? Keep clean!
  nginx -t

  rc-update add php-fpm83 default 2>/dev/null || true
  rc-update add nginx default 2>/dev/null || true
  rc-service php-fpm83 restart 2>/dev/null || rc-service php-fpm83 start
  sleep 1
  # Optional compat symlink so default 8.2 selection also hits PHP 8.3 cleanly
  [ -S /var/run/php/php8.3-fpm.sock ] && ln -sf /var/run/php/php8.3-fpm.sock /var/run/php/php8.2-fpm.sock || true
  rc-service nginx restart 2>/dev/null || rc-service nginx start
  echo "[portixos-stack] OK: Nginx + PHP 8.3 FPM active."
}

install_db() {
  echo "[portixos-stack] Installing MariaDB 11.4 (tuned for 1.8 GB RAM)..."
  apk update
  apk add --no-cache mariadb mariadb-client
  [ -x /usr/bin/mariadb ] && ln -sf /usr/bin/mariadb /usr/bin/mysql
  [ -x /etc/init.d/mariadb ] && ln -sf /etc/init.d/mariadb /etc/init.d/mysql
  [ -x /etc/init.d/mariadb ] && ln -sf /etc/init.d/mariadb /etc/init.d/mysqld

  # Bind IPv4 0.0.0.0:3306 so Docker bridge (172.17.0.1) can reach MariaDB; PORTIX_INPUT drops wlan0/public :3306
  MYCNF="/etc/my.cnf.d/mariadb-server.cnf"
  if [ -f "$MYCNF" ]; then
    sed -i 's|^skip-networking|#skip-networking|' "$MYCNF"
  fi
  cat > /etc/my.cnf.d/portixos.cnf <<'CNF'
[mariadbd]
bind-address = 0.0.0.0
innodb_buffer_pool_size = 64M
max_connections = 40
performance_schema = OFF
CNF

  # Ensure /var/run/mysqld exists for MariaDB unix socket
  mkdir -p /run/mysqld /var/lib/mysql
  chown -R mysql:mysql /run/mysqld /var/lib/mysql 2>/dev/null || true
  if [ ! -d /var/lib/mysql/mysql ]; then
    /etc/init.d/mariadb setup
  fi
  rc-update add mariadb default 2>/dev/null || true
  rc-service mariadb restart 2>/dev/null || rc-service mariadb start
  sleep 2
  # Verify local root socket auth works for Portix dbmanager
  mysql --user=root --execute="SELECT VERSION();" --batch --skip-column-names
  echo "[portixos-stack] OK: MariaDB active on 127.0.0.1:3306."
}

install_pma() {
  echo "[portixos-stack] Installing phpMyAdmin..."
  ensure_www_data
  apk update
  apk add --no-cache phpmyadmin
  if [ -f /usr/share/webapps/phpmyadmin/index.php ]; then
    if [ ! -f /usr/share/phpmyadmin/index.php ]; then
      rm -rf /usr/share/phpmyadmin
      ln -sfn /usr/share/webapps/phpmyadmin /usr/share/phpmyadmin
    fi
  fi
  # Ensure writable temp dir & random blowfish_secret for sessions
  mkdir -p /var/lib/phpmyadmin/tmp /usr/share/webapps/phpmyadmin/tmp
  chown -R www-data:www-data /var/lib/phpmyadmin/tmp /usr/share/webapps/phpmyadmin/tmp 2>/dev/null || true
  chmod 0770 /var/lib/phpmyadmin/tmp /usr/share/webapps/phpmyadmin/tmp 2>/dev/null || true
  if [ -f /etc/phpmyadmin/config.inc.php ]; then
    chown root:www-data /etc/phpmyadmin/config.inc.php 2>/dev/null || true
    chmod 0640 /etc/phpmyadmin/config.inc.php 2>/dev/null || true
    if grep -q "blowfish_secret'\] = '';" /etc/phpmyadmin/config.inc.php; then
      SECRET="$(head -c 24 /dev/urandom | base64 | tr -d '/+=\n' | cut -c1-32)"
      sed -i "s|\['blowfish_secret'\] = '';|['blowfish_secret'] = '${SECRET}';|" /etc/phpmyadmin/config.inc.php
    fi
    if ! grep -q "TempDir" /etc/phpmyadmin/config.inc.php; then
      echo "\$cfg['TempDir'] = '/var/lib/phpmyadmin/tmp';" >> /etc/phpmyadmin/config.inc.php
    fi
  fi
  echo "[portixos-stack] OK: phpMyAdmin available at /usr/share/phpmyadmin."
}

show_status() {
  echo "=== PortixOS Stack Status ==="
  for svc in nginx php-fpm83 mariadb docker portix; do
    if rc-service "$svc" status >/dev/null 2>&1; then
      st="active"
    else
      st="stopped"
    fi
    printf "  %-14s %s\n" "$svc" "$st"
  done
  [ -S /var/run/php/php8.3-fpm.sock ] && echo "  php8.3-sock    OK (/var/run/php/php8.3-fpm.sock)" || echo "  php8.3-sock    MISSING"
  [ -f /usr/share/phpmyadmin/index.php ] && echo "  phpmyadmin     INSTALLED (/usr/share/phpmyadmin)" || echo "  phpmyadmin     not installed"
  command -v composer >/dev/null 2>&1 && echo "  composer       OK" || echo "  composer       not installed"
}

case "$ACTION" in
  status)      show_status ;;
  install-web) install_web ;;
  install-db)  install_db ;;
  install-pma) install_pma ;;
  install-all) install_web; install_db; install_pma; show_status ;;
  *) echo "Usage: portixos-stack {status|install-web|install-db|install-pma|install-all}" >&2; exit 1 ;;
esac
