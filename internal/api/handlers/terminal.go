package handlers

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/sites"
	"github.com/Muhammedhashirm009/portix/internal/terminal"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin: func(r *http.Request) bool {
		// Allow same-origin and configured panel domain
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true // No origin header (non-browser client)
		}
		host := r.Host
		// Check if origin matches the request host
		if strings.Contains(origin, host) {
			return true
		}
		return false
	},
}

// TerminalHandler handles WebSocket PTY terminal sessions
type TerminalHandler struct{}

// NewTerminalHandler creates a new TerminalHandler
func NewTerminalHandler() *TerminalHandler {
	return &TerminalHandler{}
}

// resizeMsg is sent from the client to resize the terminal
type resizeMsg struct {
	Type string `json:"type"`
	Rows uint16 `json:"rows"`
	Cols uint16 `json:"cols"`
}

// HandleWebSocket upgrades the connection and bridges it to a PTY (optionally scoped to a website & PHP version)
func (h *TerminalHandler) HandleWebSocket(c *gin.Context) {
	conn, err := wsUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		log.Printf("[terminal] WebSocket upgrade failed: %v", err)
		return
	}
	defer conn.Close()

	var opts terminal.ShellOptions
	siteIDStr := strings.TrimSpace(c.Query("site_id"))
	if siteIDStr != "" {
		siteID, parseErr := strconv.Atoi(siteIDStr)
		if parseErr != nil || siteID <= 0 {
			_ = conn.WriteMessage(websocket.TextMessage, []byte("\r\n\x1b[31mInvalid site_id parameter.\x1b[0m\r\n"))
			return
		}
		site, lookupErr := sites.NewManager(nil).GetSite(siteID)
		if lookupErr != nil || site == nil {
			_ = conn.WriteMessage(websocket.TextMessage, []byte("\r\n\x1b[31mWebsite not found.\x1b[0m\r\n"))
			return
		}
		if info, statErr := os.Stat(site.DocumentRoot); statErr != nil || !info.IsDir() {
			_ = conn.WriteMessage(websocket.TextMessage, []byte("\r\n\x1b[31mSite document root not found: "+site.DocumentRoot+"\x1b[0m\r\n"))
			return
		}
		opts.WorkDir = site.DocumentRoot
		opts.SiteName = site.Name
		opts.Domain = site.Domain
		if site.PHPVersion != "static" && site.PHPVersion != "proxy" && site.PHPVersion != "redirect" {
			opts.PHPVersion = site.PHPVersion
		}
		if config.Get().Mode != config.ModeAndroid {
			asUser := strings.ToLower(strings.TrimSpace(c.DefaultQuery("as", "www-data")))
			if asUser != "root" {
				asUser = "www-data"
			}
			opts.RunAsUser = asUser
		}
	}

	sess, err := terminal.SpawnShellWithOptions(opts)
	if err != nil {
		log.Printf("[terminal] Failed to spawn shell: %v", err)
		_ = conn.WriteMessage(websocket.TextMessage, []byte("\r\n\x1b[31mFailed to start shell: "+err.Error()+"\x1b[0m\r\n"))
		return
	}
	defer sess.Close()

	log.Printf("[terminal] Session started (PID: %d, site=%q, php=%q, user=%q)", sess.Cmd.Process.Pid, opts.Domain, opts.PHPVersion, opts.RunAsUser)

	done := make(chan struct{})

	// PTY → WebSocket: forward shell output to browser
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, err := sess.PTY.Read(buf)
			if err != nil {
				if err != io.EOF {
					log.Printf("[terminal] PTY read error: %v", err)
				}
				return
			}
			if err := conn.WriteMessage(websocket.BinaryMessage, buf[:n]); err != nil {
				return
			}
		}
	}()

	// WebSocket → PTY: forward browser input/resize to shell
	for {
		msgType, data, err := conn.ReadMessage()
		if err != nil {
			break
		}

		select {
		case <-done:
			return
		default:
		}

		if msgType == websocket.TextMessage {
			// Try to parse as a control message (resize)
			var ctrl resizeMsg
			if json.Unmarshal(data, &ctrl) == nil && ctrl.Type == "resize" && ctrl.Rows > 0 && ctrl.Cols > 0 {
				if err := sess.Resize(ctrl.Rows, ctrl.Cols); err != nil {
					log.Printf("[terminal] Resize error: %v", err)
				}
				continue
			}
			// Otherwise treat as raw input
			if _, err := sess.PTY.Write(data); err != nil {
				log.Printf("[terminal] PTY write error: %v", err)
				return
			}
		} else if msgType == websocket.BinaryMessage {
			if _, err := sess.PTY.Write(data); err != nil {
				log.Printf("[terminal] PTY write error: %v", err)
				return
			}
		}
	}

	<-done
	log.Printf("[terminal] Session ended (PID: %d)", sess.Cmd.Process.Pid)
}
