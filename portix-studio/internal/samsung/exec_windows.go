//go:build windows

package samsung

import (
	"os/exec"
	"syscall"
)

func hideWin(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
