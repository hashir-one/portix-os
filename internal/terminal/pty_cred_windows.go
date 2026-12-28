//go:build windows

package terminal

import (
	"os"
	"os/exec"
)

func applyRunAsUser(_ *exec.Cmd, username string) (string, string, error) {
	return os.Getenv("USERPROFILE"), username, nil
}
