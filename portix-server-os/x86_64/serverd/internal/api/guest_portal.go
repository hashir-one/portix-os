package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/netos"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

type guestRateLimiter struct {
	mu      sync.Mutex
	hits    map[string][]time.Time
	limit   int
	window  time.Duration
	lastGC  time.Time
}

func newGuestRateLimiter(limit int, window time.Duration) *guestRateLimiter {
	return &guestRateLimiter{hits: map[string][]time.Time{}, limit: limit, window: window}
}

func (rl *guestRateLimiter) allow(key string) bool {
	now := time.Now()
	cutoff := now.Add(-rl.window)
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.hits == nil {
		rl.hits = map[string][]time.Time{}
	}
	if rl.lastGC.IsZero() || now.Sub(rl.lastGC) > rl.window || len(rl.hits) > 2048 {
		for k, list := range rl.hits {
			fresh := list[:0]
			for _, ts := range list {
				if ts.After(cutoff) {
					fresh = append(fresh, ts)
				}
			}
			if len(fresh) == 0 {
				delete(rl.hits, k)
			} else {
				rl.hits[k] = fresh
			}
		}
		rl.lastGC = now
	}
	prev := rl.hits[key]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= rl.limit {
		rl.hits[key] = kept
		return false
	}
	rl.hits[key] = append(kept, now)
	return true
}

func canonicalClientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	if addr, err := netip.ParseAddr(strings.TrimSpace(host)); err == nil {
		return addr.Unmap().String()
	}
	return strings.TrimSpace(host)
}

func cleanGuestText(s string, maxRunes int) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsControl(r) && r != ' ' {
			continue
		}
		if n >= maxRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

func addPortalSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src 'self' data:; form-action 'self'; frame-ancestors 'none'")
}

// GuestPortalHandler serves the completely ISOLATED captive portal on :8088.
// It exposes ZERO admin, config, firewall, tunnel, or server control APIs!
func (s *Server) GuestPortalHandler() http.Handler {
	mux := http.NewServeMux()
	reqRL := newGuestRateLimiter(5, 60*time.Second)
	statusRL := newGuestRateLimiter(60, 60*time.Second)
	auditRL := newGuestRateLimiter(20, 60*time.Second)

	renderPage := func(w http.ResponseWriter, r *http.Request) {
		addPortalSecurityHeaders(w)
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		gc, err := s.st.GetGuestConfig()
		if err != nil {
			gc = store.DefaultGuestConfig()
		}
		if !gc.Enabled && !s.demo {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `<!doctype html><html><body style="background:#0C0D0F;color:#F4F5F7;font-family:system-ui;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0"><div style="background:#16191E;border:1px solid #23272F;padding:24px;border-radius:10px;text-align:center"><h2>Guest Wi-Fi Disabled</h2><p style="color:#9CA3AF">The host has turned off Portix-Guest access.</p></div></body></html>`)
			return
		}
		quotaText := "Unlimited"
		if gc.DefaultQuotaMB > 0 {
			quotaText = fmt.Sprintf("%.1f GB", float64(gc.DefaultQuotaMB)/1024.0)
		}
		modeText := "Instant access after registering."
		if gc.ApprovalMode == "manual" {
			modeText = "Host approval required before internet unlocks."
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, guestPortalHTML,
			html.EscapeString(gc.SSID),
			gc.DefaultDLMbps, gc.DefaultULMbps, html.EscapeString(quotaText), gc.DefaultMins,
			html.EscapeString(modeText),
		)
	}

	mux.HandleFunc("GET /", renderPage)
	for _, probe := range []string{"/hotspot-detect.html", "/generate_204", "/connecttest.txt", "/ncsi.txt", "/canonical.html", "/success.txt"} {
		mux.HandleFunc("GET "+probe, func(w http.ResponseWriter, r *http.Request) {
			addPortalSecurityHeaders(w)
			gc, _ := s.st.GetGuestConfig()
			if !gc.Enabled && !s.demo {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			ip := canonicalClientIP(r.RemoteAddr)
			if mac := lookupMACByIP(ip, gc.Iface, s.demo); mac != "" && mac != "00:00:00:00:00:00" {
				if open, ok := s.st.FindOpenGuestByMAC(mac); ok && open.Status == "active" {
					if r.URL.Path == "/generate_204" {
						w.WriteHeader(http.StatusNoContent)
						return
					}
					w.Header().Set("Content-Type", "text/plain; charset=utf-8")
					_, _ = w.Write([]byte("Success"))
					return
				}
			}
			http.Redirect(w, r, "/", http.StatusFound)
		})
	}

	mux.HandleFunc("POST /api/guest/request", func(w http.ResponseWriter, r *http.Request) {
		addPortalSecurityHeaders(w)
		if !s.auth.IsAllowedOrigin(r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request blocked"})
			return
		}
		gc, err := s.st.GetGuestConfig()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "portal unavailable"})
			return
		}
		if !gc.Enabled && !s.demo {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "guest portal is disabled"})
			return
		}
		ip := canonicalClientIP(r.RemoteAddr)
		if !reqRL.allow(ip) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many requests — wait a minute and retry"})
			return
		}
		if !s.demo {
			parsedIP := net.ParseIP(ip)
			_, ipn, cerr := net.ParseCIDR(strings.TrimSpace(gc.SubnetCIDR))
			if parsedIP == nil || cerr != nil || !ipn.Contains(parsedIP) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "guest portal is only accessible from the Guest Wi-Fi subnet"})
				return
			}
		}
		ct := r.Header.Get("Content-Type")
		mediaType, _, merr := mime.ParseMediaType(ct)
		if merr != nil || mediaType != "application/json" {
			writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Content-Type must be application/json"})
			return
		}
		var req struct {
			Name   string `json:"name"`
			Reason string `json:"reason"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
			return
		}
		name := cleanGuestText(req.Name, 64)
		reason := cleanGuestText(req.Reason, 160)
		if utf8.RuneCountInString(name) < 2 || utf8.RuneCountInString(reason) < 3 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Please enter both your name and reason to connect."})
			return
		}
		mac := lookupMACByIP(ip, gc.Iface, s.demo)
		if mac == "" || mac == "00:00:00:00:00:00" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "could not verify device MAC address — reconnect to Guest Wi-Fi and retry"})
			return
		}
		if existing, ok := s.st.FindOpenGuestByMAC(mac); ok {
			writeJSON(w, http.StatusOK, map[string]any{
				"id":           existing.ID,
				"status":       existing.Status,
				"status_token": existing.StatusToken,
				"expires_at":   existing.ExpiresAt,
			})
			return
		}
		mins := gc.DefaultMins
		if mins <= 0 || mins > 10080 {
			mins = 120
		}
		status := "active"
		exp := time.Now().Add(time.Duration(mins) * time.Minute).Unix()
		if gc.ApprovalMode == "manual" {
			status = "pending"
			exp = 0
		}
		sess := store.GuestSession{
			Name:      name,
			Reason:    reason,
			MAC:       mac,
			IP:        ip,
			Status:    status,
			DLMbps:    gc.DefaultDLMbps,
			ULMbps:    gc.DefaultULMbps,
			QuotaMB:   gc.DefaultQuotaMB,
			ExpiresAt: exp,
		}
		id, err := s.st.CreateGuestSession(sess)
		if err != nil {
			log.Printf("guest portal: create session failed: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed creating guest session"})
			return
		}
		created, gerr := s.st.GetGuestByID(id)
		if gerr != nil {
			log.Printf("guest portal: load session %d failed: %v", id, gerr)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed loading guest session"})
			return
		}
		if auditRL.allow("global") {
			_ = s.st.AddAudit("GUEST", fmt.Sprintf("Guest %s (%s) requested Wi-Fi — %s [%s]", name, ip, reason, status))
			if ac, aerr := s.st.GetAlertsConfig(); aerr == nil {
				s.dispatchWebhook(ac, "guest", "Guest Wi-Fi "+status, fmt.Sprintf("%s (%s): %s", name, ip, reason))
			}
		}
		if status == "active" {
			s.reapplyPolicyAsync()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":           id,
			"status":       status,
			"status_token": created.StatusToken,
			"expires_at":   exp,
		})
	})

	mux.HandleFunc("GET /api/guest/status", func(w http.ResponseWriter, r *http.Request) {
		addPortalSecurityHeaders(w)
		ip := canonicalClientIP(r.RemoteAddr)
		if !statusRL.allow(ip) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
			return
		}
		id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		if err != nil || id <= 0 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
			return
		}
		tok := strings.TrimSpace(r.URL.Query().Get("token"))
		g, err := s.st.GetGuestByID(id)
		if err != nil || g.StatusToken == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(g.StatusToken)) != 1 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": g.Status, "expires_at": g.ExpiresAt, "end_reason": g.EndReason})
	})

	return mux
}

func lookupMACByIP(ip, guestIFace string, demo bool) string {
	if demo {
		return "de:ad:be:ef:77:01"
	}
	if !netos.IsSafeIFace(guestIFace) {
		return "00:00:00:00:00:00"
	}
	if net.ParseIP(ip) == nil {
		return "00:00:00:00:00:00"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ip", "neigh", "show", ip, "dev", guestIFace).Output()
	if err == nil {
		f := strings.Fields(string(out))
		for i := 0; i < len(f)-1; i++ {
			if f[i] == "lladdr" && f[i+1] != "00:00:00:00:00:00" {
				return strings.ToLower(f[i+1])
			}
		}
	}
	if raw, err := os.ReadFile("/proc/net/arp"); err == nil {
		for _, ln := range strings.Split(string(raw), "\n")[1:] {
			f := strings.Fields(ln)
			if len(f) >= 6 && f[0] == ip && f[5] == guestIFace && f[2] != "0x0" && f[3] != "00:00:00:00:00:00" {
				return strings.ToLower(f[3])
			}
		}
	}
	nowUnix := time.Now().Unix()
	if raw, err := os.ReadFile("/var/lib/misc/dnsmasq-guest.leases"); err == nil {
		for _, ln := range strings.Split(string(raw), "\n") {
			f := strings.Fields(ln)
			if len(f) < 3 || f[2] != ip {
				continue
			}
			exp, _ := strconv.ParseInt(f[0], 10, 64)
			if exp > 0 && exp <= nowUnix {
				continue
			}
			if f[1] != "00:00:00:00:00:00" {
				return strings.ToLower(f[1])
			}
		}
	}
	return "00:00:00:00:00:00"
}

const guestPortalHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>PortixOS Guest Wi-Fi</title>
<style>
  *{box-sizing:border-box}
  body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#0C0D0F;color:#F4F5F7;font-family:Inter,system-ui,-apple-system,sans-serif;padding:20px}
  .card{width:100%%;max-width:400px;background:#16191E;border:1px solid #23272F;border-radius:10px;padding:24px}
  .brand{display:flex;align-items:center;gap:12px;margin-bottom:18px}
  h1{margin:0;font-size:18px;font-weight:600}
  .sub{font-size:12px;color:#9CA3AF;margin-top:2px;font-family:ui-monospace,monospace}
  .caps{background:#0C0D0F;border:1px solid #23272F;border-radius:6px;padding:10px 12px;font-size:12px;color:#9CA3AF;margin-bottom:16px;font-family:ui-monospace,monospace}
  label{display:block;font-size:12px;color:#9CA3AF;margin-bottom:6px}
  input,textarea{width:100%%;background:#0C0D0F;border:1px solid #23272F;border-radius:6px;padding:10px 12px;color:#F4F5F7;font-size:14px;outline:none;margin-bottom:14px}
  input:focus,textarea:focus{border-color:#3B82F6}
  button{width:100%%;background:#2563EB;color:#fff;border:0;border-radius:6px;padding:11px;font-size:14px;font-weight:600;cursor:pointer}
  button:disabled{opacity:.5}
  .msg{margin-top:14px;padding:12px;border-radius:6px;font-size:13px;display:none}
  .ok{display:block;background:rgba(16,185,129,.12);border:1px solid rgba(16,185,129,.4);color:#34D399}
  .wait{display:block;background:rgba(245,158,11,.12);border:1px solid rgba(245,158,11,.4);color:#FBBF24}
  .err{display:block;background:rgba(239,68,68,.12);border:1px solid rgba(239,68,68,.4);color:#F87171}
  .foot{text-align:center;font-size:11px;color:#6B7280;margin-top:16px;font-family:ui-monospace,monospace}
</style>
</head>
<body>
<div class="card">
  <div class="brand">
    <svg width="36" height="36" viewBox="-64 -68 128 136" fill="none">
      <polygon points="0,-58 50,-29 50,29 0,58 -50,29 -50,-29" stroke="#F4F5F7" stroke-width="10" stroke-linejoin="round"/>
      <polyline points="-20,-20 0,0 -20,20" stroke="#F4F5F7" stroke-width="10" stroke-linecap="round" stroke-linejoin="round"/>
      <line x1="8" y1="20" x2="26" y2="20" stroke="#3B82F6" stroke-width="10" stroke-linecap="round"/>
    </svg>
    <div><h1>%s</h1><div class="sub">PortixOS Guest Access</div></div>
  </div>
  <div class="caps">Limit: %dM &#8595; / %dM &#8593; &middot; %s &middot; %d min<br>%s</div>
  <form id="f">
    <label for="name">Your Name</label>
    <input id="name" name="name" placeholder="e.g. Rahul" required minlength="2" maxlength="64" />
    <label for="reason">Reason to connect</label>
    <textarea id="reason" name="reason" rows="2" placeholder="e.g. Visiting / studying" required minlength="3" maxlength="160"></textarea>
    <button id="btn" type="submit">Request Internet Access</button>
  </form>
  <div id="msg" class="msg"></div>
  <div class="foot">Isolated Guest Network &middot; PortixOS Server</div>
</div>
<script>
const f=document.getElementById('f'),btn=document.getElementById('btn'),msg=document.getElementById('msg');
let poll=null;
function show(cls,txt){msg.className='msg '+cls;msg.textContent=txt;}
async function check(id,tok){
  try{
    const r=await fetch('/api/guest/status?id='+encodeURIComponent(id)+'&token='+encodeURIComponent(tok||''));
    if(!r.ok){return;}
    const d=await r.json();
    if(d.status==='active'){clearInterval(poll);show('ok','Connected! You can browse the internet now.');btn.disabled=true;}
    else if(d.status==='denied'||d.status==='kicked'||d.status==='expired'){clearInterval(poll);show('err','Access was '+d.status+(d.end_reason?' ('+d.end_reason+')':'')+'.');btn.disabled=false;}
  }catch(_){}
}
f.onsubmit=async(e)=>{
  e.preventDefault();btn.disabled=true;
  if(poll){clearInterval(poll);poll=null;}
  try{
    const r=await fetch('/api/guest/request',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({name:f.name.value,reason:f.reason.value})});
    const d=await r.json();
    if(!r.ok){show('err',d.error||'Failed');btn.disabled=false;return;}
    if(d.status==='active'){show('ok','Connected! Welcome, '+f.name.value+'. You now have internet access.');}
    else{show('wait','Waiting for host approval... keep this page open.');poll=setInterval(()=>check(d.id,d.status_token),2500);}
  }catch(err){show('err','Connection error.');btn.disabled=false;}
};
</script>
</body>
</html>`
