package sites

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Muhammedhashirm009/portix/internal/svc"
)

// PHPInfo holds info about an installed PHP version
type PHPInfo struct {
	Version   string `json:"version"`
	FPMSocket string `json:"fpm_socket"`
	Active    bool   `json:"active"`
}

var phpVerRe = regexp.MustCompile(`^8\.[1-5]$`)

// CoreAlpinePHPExtensions returns the Alpine suffix list installed alongside a PHP runtime.
func CoreAlpinePHPExtensions() []string {
	return []string{
		"fpm", "common", "cli", "curl", "mbstring", "openssl", "pdo", "pdo_mysql",
		"mysqli", "mysqlnd", "pdo_sqlite", "sqlite3", "zip", "gd", "intl", "bcmath",
		"xml", "simplexml", "dom", "xmlreader", "xmlwriter", "iconv", "ctype",
		"tokenizer", "fileinfo", "phar", "session", "sockets", "opcache", "bz2",
	}
}

// InstallPHP installs a PHP version (e.g. "8.2", "8.3", "8.4") via Alpine apk (or apt fallback).
func InstallPHP(version string) error {
	_, err := InstallPHPWithLog(version)
	return err
}

// InstallPHPWithLog installs a PHP version using Alpine apk, configures its Unix socket pool, and starts php-fpm.
func InstallPHPWithLog(version string) (string, error) {
	if !phpVerRe.MatchString(version) {
		return "", fmt.Errorf("unsupported PHP version %q (expected 8.1–8.5)", version)
	}
	short := strings.ReplaceAll(version, ".", "")
	if _, err := exec.LookPath("apk"); err == nil {
		pkgs := []string{"php" + short}
		for _, ext := range CoreAlpinePHPExtensions() {
			if ext == "cli" {
				continue
			}
			pkgs = append(pkgs, fmt.Sprintf("php%s-%s", short, ext))
		}
		args := append([]string{"add", "--no-cache"}, pkgs...)
		out, err := exec.Command("apk", args...).CombinedOutput()
		logStr := string(out)
		if err != nil {
			// Fallback to minimal runtime + fpm if an optional extension isn't in this Alpine branch
			minOut, minErr := exec.Command("apk", "add", "--no-cache", "php"+short, "php"+short+"-fpm").CombinedOutput()
			logStr += "\n" + string(minOut)
			if minErr != nil {
				return logStr, fmt.Errorf("apk install failed for PHP %s: %w", version, minErr)
			}
		}
		if cfgErr := ConfigureAlpinePHPFPM(version); cfgErr != nil {
			logStr += "\n[warn] fpm config: " + cfgErr.Error()
		}
		svcName := "php-fpm" + short
		if _, rcErr := exec.LookPath("rc-update"); rcErr == nil {
			rcOut, _ := exec.Command("rc-update", "add", svcName, "default").CombinedOutput()
			logStr += "\n" + string(rcOut)
		}
		if _, rcErr := exec.LookPath("rc-service"); rcErr == nil {
			rcOut, _ := exec.Command("rc-service", svcName, "restart").CombinedOutput()
			logStr += "\n" + string(rcOut)
		}
		return strings.TrimSpace(logStr), nil
	}

	// Legacy Debian/Ubuntu fallback
	packages := []string{
		fmt.Sprintf("php%s-fpm", version),
		fmt.Sprintf("php%s-cli", version),
		fmt.Sprintf("php%s-common", version),
		fmt.Sprintf("php%s-mysql", version),
		fmt.Sprintf("php%s-zip", version),
		fmt.Sprintf("php%s-gd", version),
		fmt.Sprintf("php%s-mbstring", version),
		fmt.Sprintf("php%s-curl", version),
		fmt.Sprintf("php%s-xml", version),
		fmt.Sprintf("php%s-bcmath", version),
		fmt.Sprintf("php%s-intl", version),
		fmt.Sprintf("php%s-sqlite3", version),
	}
	args := append([]string{"install", "-y"}, packages...)
	out, err := exec.Command("apt-get", args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("failed to install PHP %s: %w", version, err)
	}
	svcName := fmt.Sprintf("php%s-fpm", version)
	if svc.Default().Mode() != "supervisor" {
		_ = exec.Command("systemctl", "enable", svcName).Run()
	}
	_ = svc.Default().Start(svcName)
	return strings.TrimSpace(string(out)), nil
}

// ConfigureAlpinePHPFPM configures /etc/phpXX/php-fpm.d/www.conf to listen on /var/run/php/phpX.Y-fpm.sock
// with nginx:www-data ownership and low-RAM ondemand workers suitable for PortixOS devices.
func ConfigureAlpinePHPFPM(version string) error {
	short := strings.ReplaceAll(version, ".", "")
	sock := fmt.Sprintf("/var/run/php/php%s-fpm.sock", version)
	_ = os.MkdirAll("/var/run/php", 0775)
	// Remove stale compatibility symlink (e.g. php8.2-fpm.sock -> php8.3-fpm.sock) before real FPM starts
	if fi, err := os.Lstat(sock); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		_ = os.Remove(sock)
	}
	poolDir := filepath.Join("/etc", "php"+short, "php-fpm.d")
	if _, err := os.Stat(poolDir); err != nil {
		return err
	}
	confPath := filepath.Join(poolDir, "zz-portix.conf")
	conf := fmt.Sprintf(`[www]
user = www-data
group = www-data
listen = %s
listen.owner = nginx
listen.group = www-data
listen.mode = 0660
pm = ondemand
pm.max_children = 6
pm.process_idle_timeout = 20s
pm.max_requests = 300
`, sock)
	return os.WriteFile(confPath, []byte(conf), 0644)
}

// GetInstalledPHP returns details of all genuinely installed PHP versions.
func GetInstalledPHP() []PHPInfo {
	versions := GetAvailablePHPVersions()
	var result []PHPInfo
	for _, v := range versions {
		socket := fmt.Sprintf("/var/run/php/php%s-fpm.sock", v)
		fi, err := os.Stat(socket)
		active := err == nil && fi != nil
		result = append(result, PHPInfo{
			Version:   v,
			FPMSocket: socket,
			Active:    active,
		})
	}
	return result
}
