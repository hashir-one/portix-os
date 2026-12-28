package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

//go:embed web/index.html
var webFS embed.FS

type appState struct {
	mu      sync.Mutex
	release *ReleaseInfo
	relErr  string
	busy    bool
	pct     int
	stage   string
	jobErr  string
	jobDone bool
	logs    []string
	csrf    string
}

func (s *appState) addLog(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), msg)
	s.logs = append(s.logs, line)
	if len(s.logs) > 400 {
		s.logs = s.logs[len(s.logs)-400:]
	}
}

func (s *appState) setProgress(pct int, stage string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pct = pct
	s.stage = stage
}

func main() {
	cliMode := flag.Bool("cli", false, "Run in interactive terminal CLI mode (no browser)")
	localZip := flag.String("zip", "", "Optional local PortixOS TWRP ZIP path")
	flag.Parse()

	if *cliMode {
		runCLI(*localZip)
		return
	}

	tokBytes := make([]byte, 16)
	_, _ = rand.Read(tokBytes)
	st := &appState{
		csrf:  hex.EncodeToString(tokBytes),
		stage: "Idle",
		logs:  []string{"PortixOS Flasher v" + flasherVersion + " ready."},
	}

	go func() {
		rel, err := FetchLatestRelease()
		st.mu.Lock()
		if err != nil {
			st.relErr = err.Error()
		} else {
			st.release = rel
		}
		st.mu.Unlock()
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := webFS.ReadFile("web/index.html")
		page := strings.ReplaceAll(string(raw), "__CSRF_TOKEN__", st.csrf)
		page = strings.ReplaceAll(page, "__FLASHER_VERSION__", flasherVersion)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	})

	requireCSRF := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != "POST" {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return false
		}
		if r.Header.Get("X-Flasher-Token") != st.csrf {
			http.Error(w, "forbidden", http.StatusForbidden)
			return false
		}
		return true
	}

	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}

	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		adb := FindADB()
		dev := ProbeDevice(adb)
		st.mu.Lock()
		logs := append([]string(nil), st.logs...)
		resp := map[string]any{
			"adb_path":    adb,
			"device":      dev,
			"release":     st.release,
			"release_err": st.relErr,
			"busy":        st.busy,
			"pct":         st.pct,
			"stage":       st.stage,
			"job_err":     st.jobErr,
			"job_done":    st.jobDone,
			"logs":        logs,
			"os":          runtime.GOOS,
		}
		st.mu.Unlock()
		writeJSON(w, 200, resp)
	})

	mux.HandleFunc("/api/release/refresh", func(w http.ResponseWriter, r *http.Request) {
		if !requireCSRF(w, r) {
			return
		}
		rel, err := FetchLatestRelease()
		st.mu.Lock()
		if err != nil {
			st.relErr = err.Error()
		} else {
			st.release = rel
			st.relErr = ""
		}
		st.mu.Unlock()
		if err != nil {
			writeJSON(w, 502, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "release": rel})
	})

	mux.HandleFunc("/api/adb/install", func(w http.ResponseWriter, r *http.Request) {
		if !requireCSRF(w, r) {
			return
		}
		st.mu.Lock()
		if st.busy {
			st.mu.Unlock()
			writeJSON(w, 409, map[string]any{"ok": false, "error": "another operation is running"})
			return
		}
		st.busy = true
		st.jobErr = ""
		st.jobDone = false
		st.pct = 15
		st.stage = "Downloading official Google ADB..."
		st.mu.Unlock()
		go func() {
			defer func() { st.mu.Lock(); st.busy = false; st.mu.Unlock() }()
			if _, err := DownloadPlatformTools(st.addLog); err != nil {
				st.mu.Lock()
				st.jobErr = err.Error()
				st.stage = "ADB download failed"
				st.mu.Unlock()
				st.addLog("ERROR: " + err.Error())
				return
			}
			st.mu.Lock()
			st.pct = 100
			st.stage = "ADB installed"
			st.jobDone = true
			st.mu.Unlock()
		}()
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/device/reboot-recovery", func(w http.ResponseWriter, r *http.Request) {
		if !requireCSRF(w, r) {
			return
		}
		adb := FindADB()
		dev := ProbeDevice(adb)
		if !dev.Found || dev.Serial == "" {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "no ADB device connected"})
			return
		}
		if _, err := runADB(adb, "-s", dev.Serial, "reboot", "recovery"); err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		st.addLog("Rebooting " + dev.Serial + " into recovery (TWRP)...")
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/backup", func(w http.ResponseWriter, r *http.Request) {
		if !requireCSRF(w, r) {
			return
		}
		adb := FindADB()
		dev := ProbeDevice(adb)
		if !dev.Found || dev.State != "recovery" {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "connect phone in TWRP recovery first"})
			return
		}
		st.mu.Lock()
		if st.busy {
			st.mu.Unlock()
			writeJSON(w, 409, map[string]any{"ok": false, "error": "busy"})
			return
		}
		st.busy = true
		st.jobErr = ""
		st.jobDone = false
		st.pct = 20
		st.stage = "Backing up EFS, BOOT, RECOVERY..."
		st.mu.Unlock()
		go func() {
			defer func() { st.mu.Lock(); st.busy = false; st.mu.Unlock() }()
			outDir := filepath.Join("portixos-backups", fmt.Sprintf("%s-%s", dev.Serial, time.Now().Format("20060102-150405")))
			if err := BackupPartitions(adb, dev.Serial, outDir, st.addLog); err != nil {
				st.mu.Lock()
				st.jobErr = err.Error()
				st.stage = "Backup failed"
				st.mu.Unlock()
				st.addLog("ERROR: " + err.Error())
				return
			}
			st.mu.Lock()
			st.pct = 100
			st.stage = "Backup saved to " + outDir
			st.jobDone = true
			st.mu.Unlock()
		}()
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/flash", func(w http.ResponseWriter, r *http.Request) {
		if !requireCSRF(w, r) {
			return
		}
		var req struct {
			LocalZip   string `json:"local_zip"`
			AutoReboot bool   `json:"auto_reboot"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)

		adb := FindADB()
		dev := ProbeDevice(adb)
		if !dev.Found || dev.State != "recovery" {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "connect phone in TWRP recovery first"})
			return
		}
		if !dev.Supported {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "unsupported device: " + dev.Model})
			return
		}
		st.mu.Lock()
		if st.busy {
			st.mu.Unlock()
			writeJSON(w, 409, map[string]any{"ok": false, "error": "busy"})
			return
		}
		st.busy = true
		st.jobErr = ""
		st.jobDone = false
		st.pct = 5
		st.stage = "Preparing flash..."
		rel := st.release
		st.mu.Unlock()

		go func() {
			defer func() { st.mu.Lock(); st.busy = false; st.mu.Unlock() }()
			zipPath := strings.TrimSpace(req.LocalZip)
			expectedSHA := ""
			if zipPath == "" {
				if rel == nil || rel.TWRPAsset == nil {
					var err error
					rel, err = FetchLatestRelease()
					if err != nil || rel.TWRPAsset == nil {
						msg := "could not locate latest PortixOS TWRP release"
						if err != nil {
							msg = err.Error()
						}
						st.mu.Lock()
						st.jobErr = msg
						st.stage = "Release lookup failed"
						st.mu.Unlock()
						st.addLog("ERROR: " + msg)
						return
					}
				}
				if rel.SumsAsset != nil {
					st.setProgress(10, "Fetching SHA256SUMS.txt...")
					if sums, err := FetchSHA256Sums(rel.SumsAsset.BrowserDownloadURL); err == nil {
						expectedSHA = sums[rel.TWRPAsset.Name]
					}
				}
				zipPath = filepath.Join(flasherCacheDir(), rel.TWRPAsset.Name)
				st.addLog("Downloading " + rel.TWRPAsset.Name + "...")
				if _, err := DownloadAndVerify(rel.TWRPAsset.BrowserDownloadURL, zipPath, expectedSHA, func(done, total int64) {
					if total > 0 {
						p := 10 + int((done*30)/total)
						st.setProgress(p, fmt.Sprintf("Downloading (%d / %d MB)...", done>>20, total>>20))
					}
				}); err != nil {
					st.mu.Lock()
					st.jobErr = err.Error()
					st.stage = "Download failed"
					st.mu.Unlock()
					st.addLog("ERROR: " + err.Error())
					return
				}
				st.addLog("Downloaded and SHA-256 verified " + rel.TWRPAsset.Name)
			} else {
				st.addLog("Using local ZIP: " + zipPath)
			}

			if err := PushAndFlash(adb, dev.Serial, zipPath, expectedSHA, req.AutoReboot, st.addLog, st.setProgress); err != nil {
				st.mu.Lock()
				st.jobErr = err.Error()
				st.stage = "Flash failed"
				st.mu.Unlock()
				st.addLog("ERROR: " + err.Error())
				return
			}
			st.mu.Lock()
			st.jobDone = true
			st.mu.Unlock()
		}()
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/open-panel", func(w http.ResponseWriter, r *http.Request) {
		if !requireCSRF(w, r) {
			return
		}
		openBrowser("http://172.16.42.1:8443")
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to bind local UI port: %v\n", err)
		os.Exit(1)
	}
	url := "http://" + ln.Addr().String()
	fmt.Printf("PortixOS Flasher v%s running at %s (by Muhammed Hashir M • hashir.one)\n", flasherVersion, url)
	fmt.Println("Press Ctrl+C to close when finished.")
	openBrowser(url)
	if err := http.Serve(ln, mux); err != nil {
		fmt.Fprintf(os.Stderr, "Server stopped: %v\n", err)
	}
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

func runCLI(localZip string) {
	fmt.Printf("=== PortixOS Flasher v%s (CLI) — SM-G570F / on5xelte ===\n", flasherVersion)
	if isPortixUSBAlive() {
		fmt.Println("Detected: state=portixos model=SM-G570F (PortixOS) device=on5xelte supported=true")
		fmt.Println("PortixOS is already running at http://172.16.42.1:8443")
		return
	}
	adb := FindADB()
	if adb == "" {
		fmt.Println("ADB not found — downloading official Google platform-tools...")
		var err error
		adb, err = DownloadPlatformTools(func(m string) { fmt.Println(" ", m) })
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			os.Exit(1)
		}
	}
	dev := ProbeDevice(adb)
	fmt.Printf("Detected: state=%s model=%s device=%s supported=%v battery=%d%% dataFree=%dMB\n",
		dev.State, dev.Model, dev.Device, dev.Supported, dev.BatteryPct, dev.DataFreeMB)
	if dev.State == "portixos" {
		fmt.Println("PortixOS is already running at http://172.16.42.1:8443")
		return
	}
	if dev.State != "recovery" || !dev.Supported {
		fmt.Println("Connect a supported SM-G570F in TWRP recovery mode and re-run.")
		if dev.Notes != "" {
			fmt.Println("Note:", dev.Notes)
		}
		os.Exit(1)
	}
	expectedSHA := ""
	zipPath := localZip
	if zipPath == "" {
		rel, err := FetchLatestRelease()
		if err != nil || rel.TWRPAsset == nil {
			fmt.Fprintf(os.Stderr, "ERROR fetching latest release: %v\n", err)
			os.Exit(1)
		}
		if rel.SumsAsset != nil {
			if sums, err := FetchSHA256Sums(rel.SumsAsset.BrowserDownloadURL); err == nil {
				expectedSHA = sums[rel.TWRPAsset.Name]
			}
		}
		zipPath = filepath.Join(flasherCacheDir(), rel.TWRPAsset.Name)
		fmt.Printf("Downloading %s (%d MB)...\n", rel.TWRPAsset.Name, rel.TWRPAsset.Size>>20)
		if _, err := DownloadAndVerify(rel.TWRPAsset.BrowserDownloadURL, zipPath, expectedSHA, nil); err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			os.Exit(1)
		}
	}
	if err := PushAndFlash(adb, dev.Serial, zipPath, expectedSHA, true,
		func(m string) { fmt.Println(" ", m) },
		func(p int, s string) { fmt.Printf("[%3d%%] %s\n", p, s) },
	); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		os.Exit(1)
	}
}
