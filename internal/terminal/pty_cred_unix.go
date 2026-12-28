//go:build !windows

package terminal

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

// applyRunAsUser drops privileges on Linux/Unix when Portix runs as root and a site terminal requests www-data.
func applyRunAsUser(cmd *exec.Cmd, username string) (string, string, error) {
	if username == "" || username == "root" || os.Geteuid() != 0 {
		if os.Geteuid() == 0 {
			return "/root", "root", nil
		}
		return os.Getenv("HOME"), username, nil
	}
	u, err := user.Lookup(username)
	if err != nil {
		return "", "", fmt.Errorf("user %q not found: %w", username, err)
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return "", "", fmt.Errorf("invalid uid for %q: %w", username, err)
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return "", "", fmt.Errorf("invalid gid for %q: %w", username, err)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{
			Uid: uint32(uid),
			Gid: uint32(gid),
		},
	}
	// Ensure Composer cache dir is writable by www-data without needing write access to /var/www root.
	composerHome := "/tmp/.composer-" + username
	_ = os.MkdirAll(composerHome, 0755)
	_ = os.Chown(composerHome, uid, gid)

	home := u.HomeDir
	if home == "" || home == "/nonexistent" || home == "/sbin/nologin" {
		home = composerHome
	}
	return home, u.Username, nil
}
