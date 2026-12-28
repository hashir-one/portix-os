package terminal

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/creack/pty"
)

var validPHPVersionRe = regexp.MustCompile(`^8\.[1-5]$`)

// ShellOptions configures an optional per-site PTY environment.
type ShellOptions struct {
	WorkDir    string // Site document root (validated absolute dir)
	PHPVersion string // e.g. "8.2", "8.3", "8.4"
	SiteName   string
	Domain     string
	RunAsUser  string // "www-data" or "root" (ignored on Android / non-root)
}

// Session holds a PTY session and any temporary shim directory to clean up on close.
type Session struct {
	PTY        *os.File
	Cmd        *exec.Cmd
	cleanupDir string
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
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

// resolvePHPBinary finds the real CLI binary for a PHP minor version (e.g. "8.4" -> "/usr/bin/php84").
func resolvePHPBinary(version string) string {
	if !validPHPVersionRe.MatchString(version) {
		return ""
	}
	short := strings.ReplaceAll(version, ".", "")
	candidates := []string{
		"/usr/bin/php" + short,
		"/usr/bin/php" + version,
		"/usr/local/bin/php" + short,
		"/usr/local/bin/php" + version,
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

// buildRCScript generates the shell init script sourced AFTER /etc/profile so PATH shims are never overwritten.
func buildRCScript(shimDir, phpBin, composerBin string, opts ShellOptions, runUser string) string {
	var b strings.Builder
	b.WriteString("[ -f /etc/profile ] && . /etc/profile >/dev/null 2>&1 || true\n")
	b.WriteString("[ -f \"$HOME/.bashrc\" ] && . \"$HOME/.bashrc\" >/dev/null 2>&1 || true\n")
	if shimDir != "" && phpBin != "" {
		b.WriteString(fmt.Sprintf("export PATH=%s:\"$PATH\"\n", shellQuote(shimDir)))
		b.WriteString(fmt.Sprintf("export PORTIX_PHP_VERSION=%s\n", shellQuote(opts.PHPVersion)))
		b.WriteString(fmt.Sprintf("export PORTIX_PHP_BIN=%s\n", shellQuote(phpBin)))
	}
	if opts.SiteName != "" {
		b.WriteString(fmt.Sprintf("export PORTIX_SITE=%s\n", shellQuote(opts.SiteName)))
	}
	if opts.Domain != "" {
		b.WriteString(fmt.Sprintf("export PORTIX_SITE_DOMAIN=%s\n", shellQuote(opts.Domain)))
	}
	if opts.WorkDir != "" {
		b.WriteString(fmt.Sprintf("cd %s 2>/dev/null || true\n", shellQuote(opts.WorkDir)))
	}
	label := opts.Domain
	if label == "" {
		label = opts.SiteName
	}
	if label != "" {
		promptTag := label
		if opts.PHPVersion != "" && phpBin != "" {
			promptTag = fmt.Sprintf("%s | php%s", label, opts.PHPVersion)
		}
		if runUser != "" && runUser != "root" {
			b.WriteString(fmt.Sprintf("export PS1=%s\n", shellQuote("["+promptTag+"] \\w $ ")))
		} else {
			b.WriteString(fmt.Sprintf("export PS1=%s\n", shellQuote("["+promptTag+"] \\w # ")))
		}
		if phpBin != "" {
			compNote := ""
			if composerBin != "" {
				compNote = "  |  composer -> " + filepath.Base(phpBin)
			}
			b.WriteString(fmt.Sprintf("printf '\\033[1;32m[Portix]\\033[0m Site: %%s  |  User: %%s  |  php -> %%s%%s\\n' %s %s %s %s\n",
				shellQuote(label),
				shellQuote(runUser),
				shellQuote(phpBin),
				shellQuote(compNote),
			))
		} else {
			b.WriteString(fmt.Sprintf("printf '\\033[1;32m[Portix]\\033[0m Site: %%s  |  User: %%s  |  dir: %%s\\n' %s %s %s\n",
				shellQuote(label),
				shellQuote(runUser),
				shellQuote(opts.WorkDir),
			))
		}
	}
	return b.String()
}

// createSiteShim creates a temporary per-session bin directory containing `php` and `composer`
// wrappers pinned to opts.PHPVersion, plus a shell rcfile that prepends it after /etc/profile.
func createSiteShim(opts ShellOptions, runUser string) (shimDir, rcFile string, phpBin string, err error) {
	dir, err := os.MkdirTemp("", "portix-term-*")
	if err != nil {
		return "", "", "", err
	}
	// 0755 so www-data can read/execute the php & composer shims and rcfile.
	_ = os.Chmod(dir, 0755)

	phpBin = resolvePHPBinary(opts.PHPVersion)
	composerBin := ""
	if phpBin != "" {
		phpLink := filepath.Join(dir, "php")
		if linkErr := os.Symlink(phpBin, phpLink); linkErr != nil {
			// Fallback wrapper script if symlinks are disallowed
			wrap := fmt.Sprintf("#!/bin/sh\nexec %s \"$@\"\n", shellQuote(phpBin))
			_ = os.WriteFile(phpLink, []byte(wrap), 0755)
		}

		// Alpine's /usr/bin/composer hardcodes `/usr/bin/php83 /usr/bin/composer.phar "$@"`.
		// Always wrap composer to invoke the site's exact PHP binary with composer.phar.
		if _, pharErr := os.Stat("/usr/bin/composer.phar"); pharErr == nil {
			composerBin = "/usr/bin/composer.phar"
		} else if _, cErr := os.Stat("/usr/bin/composer"); cErr == nil {
			composerBin = "/usr/bin/composer"
		}
		if composerBin != "" {
			cWrap := fmt.Sprintf("#!/bin/sh\nexec %s %s \"$@\"\n", shellQuote(phpBin), shellQuote(composerBin))
			_ = os.WriteFile(filepath.Join(dir, "composer"), []byte(cWrap), 0755)
		}
	}

	rcPath := filepath.Join(dir, "portix-rc.sh")
	script := buildRCScript(dir, phpBin, composerBin, opts, runUser)
	if err := os.WriteFile(rcPath, []byte(script), 0644); err != nil {
		_ = os.RemoveAll(dir)
		return "", "", "", err
	}
	return dir, rcPath, phpBin, nil
}

// SpawnShell forks the best available shell into a PTY and returns the session.
func SpawnShell() (*Session, error) {
	return SpawnShellWithOptions(ShellOptions{})
}

func setEnv(env []string, key, val string) []string {
	prefix := key + "="
	for i, e := range env {
		if strings.HasPrefix(e, prefix) {
			env[i] = prefix + val
			return env
		}
	}
	return append(env, prefix+val)
}

// SpawnShellWithOptions forks a shell into a PTY configured for an optional site, PHP version, and user.
func SpawnShellWithOptions(opts ShellOptions) (*Session, error) {
	shellPath, args := resolveShell()
	cmd := exec.Command(shellPath, args...)

	env := append([]string{}, os.Environ()...)
	env = setEnv(env, "TERM", "xterm-256color")
	env = setEnv(env, "COLORTERM", "truecolor")
	env = setEnv(env, "HISTCONTROL", "ignoredups")

	var cleanupDir string
	if opts.WorkDir != "" || opts.PHPVersion != "" || opts.Domain != "" || opts.SiteName != "" {
		home, resolvedUser, credErr := applyRunAsUser(cmd, opts.RunAsUser)
		if credErr != nil {
			return nil, credErr
		}
		if resolvedUser == "" {
			resolvedUser = "root"
		}
		shimDir, rcFile, _, shimErr := createSiteShim(opts, resolvedUser)
		if shimErr != nil {
			return nil, shimErr
		}
		cleanupDir = shimDir

		if opts.WorkDir != "" {
			cmd.Dir = opts.WorkDir
		}
		if home != "" {
			env = setEnv(env, "HOME", home)
		}
		if resolvedUser == "root" {
			env = setEnv(env, "COMPOSER_ALLOW_SUPERUSER", "1")
			env = setEnv(env, "USER", "root")
			env = setEnv(env, "LOGNAME", "root")
		} else {
			env = setEnv(env, "COMPOSER_HOME", "/tmp/.composer-"+resolvedUser)
			env = setEnv(env, "USER", resolvedUser)
			env = setEnv(env, "LOGNAME", resolvedUser)
		}

		// Survive /etc/profile PATH resets by using --rcfile (bash) or ENV (POSIX sh/ash).
		if filepath.Base(shellPath) == "bash" {
			cmd.Args = []string{shellPath, "--rcfile", rcFile}
		} else {
			env = setEnv(env, "ENV", rcFile)
		}
	}

	cmd.Env = env
	ptmx, err := pty.Start(cmd)
	if err != nil {
		if cleanupDir != "" {
			_ = os.RemoveAll(cleanupDir)
		}
		return nil, err
	}

	return &Session{
		PTY:        ptmx,
		Cmd:        cmd,
		cleanupDir: cleanupDir,
	}, nil
}

// Resize resizes the PTY to the given dimensions.
func (s *Session) Resize(rows, cols uint16) error {
	return pty.Setsize(s.PTY, &pty.Winsize{
		Rows: rows,
		Cols: cols,
	})
}

// Close terminates the PTY session and removes any temporary shim directory.
func (s *Session) Close() {
	if s.PTY != nil {
		_ = s.PTY.Close()
	}
	if s.Cmd != nil && s.Cmd.Process != nil {
		_ = s.Cmd.Process.Kill()
	}
	if s.cleanupDir != "" {
		_ = os.RemoveAll(s.cleanupDir)
	}
}
