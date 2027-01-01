package main

import (
	"os"
	"strconv"
	"sync"
	"time"
)

const uiHeartbeatPath = "/run/portixos-ui.hb"

var (
	hbMu   sync.Mutex
	hbLast time.Time
)

// touchUIHeartbeat writes the current Unix timestamp to RAM tmpfs at most once every 2s.
// Always call directly from the main UI/animation goroutine (outside a.mu.Lock) so a
// deadlock on the main loop stops the heartbeat immediately for portixos-powerd.
func touchUIHeartbeat() {
	now := time.Now()
	hbMu.Lock()
	if !hbLast.IsZero() && now.Sub(hbLast) < 2*time.Second {
		hbMu.Unlock()
		return
	}
	hbLast = now
	hbMu.Unlock()

	_ = os.WriteFile(uiHeartbeatPath, []byte(strconv.FormatInt(now.Unix(), 10)+"\n"), 0644)
}
