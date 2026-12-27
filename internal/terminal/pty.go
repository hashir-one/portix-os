package terminal

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/creack/pty"
)

// Session holds a PTY session
type Session struct {
	PTY *os.File
	Cmd *exec.Cmd
}

func resolveShell() (string, []string) {
	candidates := []string{
		os.Getenv("SHELL"),
		"/bin/bash",
	}
	if prefix := os.Getenv("PREFIX"); prefix != "" {
		candidates = append(candidates, filepath.Join(prefix, "bin", "bash"), filepath.Join(prefix, "bin", "sh"))
	}
	candidates = append(candidates, "/system/bin/sh", "/bin/sh")

	for _, sh := range candidates {
		if sh == "" {
			continue
		}
		if info, err := os.Stat(sh); err == nil && !info.IsDir() {
			if filepath.Base(sh) == "bash" {
				return sh, []string{"-l"}
			}
			return sh, nil
		}
	}
	return "/bin/sh", nil
}

// SpawnShell forks the best available shell into a PTY and returns the session.
func SpawnShell() (*Session, error) {
	shellPath, args := resolveShell()
	cmd := exec.Command(shellPath, args...)
	cmd.Env = append(os.Environ(),
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"HISTCONTROL=ignoredups",
	)

	ptmx, err := pty.Start(cmd)
	if err != nil {
		return nil, err
	}

	return &Session{
		PTY: ptmx,
		Cmd: cmd,
	}, nil
}

// Resize resizes the PTY to the given dimensions.
func (s *Session) Resize(rows, cols uint16) error {
	return pty.Setsize(s.PTY, &pty.Winsize{
		Rows: rows,
		Cols: cols,
	})
}

// Close terminates the PTY session.
func (s *Session) Close() {
	s.PTY.Close()
	if s.Cmd.Process != nil {
		s.Cmd.Process.Kill()
	}
}

