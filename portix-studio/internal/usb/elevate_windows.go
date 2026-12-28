//go:build windows

package usb

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// FindDiskWriter locates portix-diskwriter.exe next to the running GUI exe or in build dir.
func FindDiskWriter() string {
	exe, err := os.Executable()
	if err == nil {
		dir := filepath.Dir(exe)
		for _, cand := range []string{
			filepath.Join(dir, "portix-diskwriter.exe"),
			filepath.Join(dir, "build", "bin", "portix-diskwriter.exe"),
		} {
			if st, serr := os.Stat(cand); serr == nil && !st.IsDir() {
				return cand
			}
		}
	}
	return ""
}

// LaunchElevatedBurn starts a one-shot loopback IPC server, invokes portix-diskwriter.exe
// via ShellExecuteW("runas") UAC prompt, and streams live BurnProgress events back to onProgress.
func LaunchElevatedBurn(req BurnRequest, helperPath string, onProgress func(BurnProgress)) error {
	if helperPath == "" {
		helperPath = FindDiskWriter()
	}
	if helperPath == "" {
		return fmt.Errorf("portix-diskwriter.exe not found next to Portix Studio")
	}

	tokBytes := make([]byte, 16)
	_, _ = rand.Read(tokBytes)
	token := hex.EncodeToString(tokBytes)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()

	// Write request JSON to a temp file so paths with spaces/quotes pass safely.
	reqFile, err := os.CreateTemp("", "portix-burn-*.json")
	if err != nil {
		return err
	}
	reqPath := reqFile.Name()
	defer os.Remove(reqPath)
	_ = json.NewEncoder(reqFile).Encode(req)
	_ = reqFile.Close()

	args := fmt.Sprintf(`--request "%s" --ipc-addr "%s" --ipc-token "%s"`, reqPath, ln.Addr().String(), token)
	verbPtr, _ := windows.UTF16PtrFromString("runas")
	filePtr, _ := windows.UTF16PtrFromString(helperPath)
	argsPtr, _ := windows.UTF16PtrFromString(args)

	if err := windows.ShellExecute(0, verbPtr, filePtr, argsPtr, nil, windows.SW_HIDE); err != nil {
		return fmt.Errorf("UAC launch cancelled or failed: %w", err)
	}

	doneCh := make(chan error, 1)
	go func() {
		_ = ln.(*net.TCPListener).SetDeadline(time.Now().Add(60 * time.Second))
		conn, aerr := ln.Accept()
		if aerr != nil {
			doneCh <- fmt.Errorf("elevated writer did not connect back (UAC declined or blocked): %w", aerr)
			return
		}
		defer conn.Close()
		sc := bufio.NewScanner(conn)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		// First line MUST match secret token.
		if !sc.Scan() || strings.TrimSpace(sc.Text()) != token {
			doneCh <- fmt.Errorf("IPC authentication failed")
			return
		}
		var lastErr error
		gotDone := false
		for sc.Scan() {
			var p BurnProgress
			if json.Unmarshal(sc.Bytes(), &p) == nil {
				if onProgress != nil {
					onProgress(p)
				}
				if p.Error != "" {
					lastErr = fmt.Errorf("%s", p.Error)
				}
				if p.Done {
					gotDone = true
				}
			}
		}
		if lastErr != nil {
			doneCh <- lastErr
			return
		}
		if !gotDone {
			doneCh <- fmt.Errorf("elevated writer disconnected before completion")
			return
		}
		doneCh <- nil
	}()
	return <-doneCh
}
