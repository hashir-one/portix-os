//go:build !windows

package filemanager

import (
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

var (
	webUserOnce sync.Once
	webUID      = -1
	webGID      = -1
)

func lookupWebUser() (int, int, bool) {
	webUserOnce.Do(func() {
		u, err := user.Lookup("www-data")
		if err != nil {
			u, err = user.Lookup("nginx")
			if err != nil {
				return
			}
		}
		uid, err1 := strconv.Atoi(u.Uid)
		gid, err2 := strconv.Atoi(u.Gid)
		if err1 == nil && err2 == nil {
			webUID = uid
			webGID = gid
		}
	})
	return webUID, webGID, webUID >= 0 && webGID >= 0
}

func isInsideWebRoot(p string) bool {
	clean := filepath.Clean(p)
	return clean == "/var/www" || strings.HasPrefix(clean, "/var/www/")
}

// ensureWebOwnership sets www-data:www-data on files/dirs created or extracted inside /var/www/
// when Portix runs as root on Linux/PortixOS. Uses Lchown so symlinks are never followed.
func ensureWebOwnership(target string) {
	if os.Geteuid() != 0 || !isInsideWebRoot(target) {
		return
	}
	uid, gid, ok := lookupWebUser()
	if !ok {
		return
	}
	_ = os.Lchown(target, uid, gid)
}

// ensureWebDir creates target (and any missing parent dirs inside /var/www/) owned by www-data.
func ensureWebDir(dir string, mode os.FileMode) error {
	if err := os.MkdirAll(dir, mode); err != nil {
		return err
	}
	if os.Geteuid() != 0 || !isInsideWebRoot(dir) {
		return nil
	}
	cur := filepath.Clean(dir)
	for isInsideWebRoot(cur) && cur != "/var/www" {
		ensureWebOwnership(cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return nil
}

// EnsureLaravelWritable ensures Laravel's writable directories (storage/, bootstrap/cache/)
// inside rootDir are owned by www-data:www-data and group-writable (0775 dirs / 0664 files)
// whenever Portix runs as root on Linux/PortixOS.
func EnsureLaravelWritable(rootDir string) {
	if os.Geteuid() != 0 || !isInsideWebRoot(rootDir) {
		return
	}
	uid, gid, ok := lookupWebUser()
	if !ok {
		return
	}
	writable := []string{
		filepath.Join(rootDir, "storage"),
		filepath.Join(rootDir, "bootstrap", "cache"),
	}
	for _, base := range writable {
		fi, err := os.Lstat(base)
		if err != nil || !fi.IsDir() {
			continue
		}
		_ = filepath.Walk(base, func(p string, info os.FileInfo, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return nil
			}
			_ = os.Lchown(p, uid, gid)
			if info.IsDir() {
				_ = os.Chmod(p, 0775)
			} else {
				_ = os.Chmod(p, 0664)
			}
			return nil
		})
	}
}
