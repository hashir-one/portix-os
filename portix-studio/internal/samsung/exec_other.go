//go:build !windows

package samsung

import "os/exec"

func hideWin(_ *exec.Cmd) {}
