package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
	"golang.org/x/crypto/bcrypt"
)

type Auth struct {
	st         *store.Store
	secret     []byte
	kioskToken string
	demo       bool
	mu         sync.Mutex
	revoked    map[string]time.Time
}

func NewAuth(st *store.Store, kioskTokenFile string, demo bool) *Auth {
	return NewAuthWithKeyDir(st, kioskTokenFile, "", demo)
}

func NewAuthWithKeyDir(st *store.Store, kioskTokenFile, dbPath string, demo bool) *Auth {
	sec := make([]byte, 32)
	secPath := "/var/lib/portix-server/.session.key"
	if dbPath != "" && dbPath != ":memory:" {
		secPath = filepath.Join(filepath.Dir(dbPath), ".session.key")
	}
	if !demo && dbPath != ":memory:" {
		if b, err := os.ReadFile(secPath); err == nil && len(b) == 32 {
			copy(sec, b)
		} else {
			if _, rerr := rand.Read(sec); rerr != nil {
				log.Fatalf("portixosd: failed generating session secret: %v", rerr)
			}
			_ = os.MkdirAll(filepath.Dir(secPath), 0750)
			if werr := os.WriteFile(secPath, sec, 0600); werr != nil {
				log.Printf("portixosd: warning persisting session key %s: %v", secPath, werr)
			}
		}
	} else {
		if _, err := rand.Read(sec); err != nil {
			log.Fatalf("portixosd: failed generating ephemeral session secret: %v", err)
		}
	}
	tok := ""
	if kioskTokenFile != "" {
		if b, err := os.ReadFile(kioskTokenFile); err == nil {
			tok = strings.TrimSpace(string(b))
		}
	}
	return &Auth{st: st, secret: sec, kioskToken: tok, demo: demo, revoked: map[string]time.Time{}}
}

func hasProxyHeaders(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, h := range []string{"X-Forwarded-For", "X-Real-IP", "CF-Connecting-IP", "Forwarded"} {
		if strings.TrimSpace(r.Header.Get(h)) != "" {
			return true
		}
	}
	return false
}

func isLoopback(r *http.Request) bool {
	if hasProxyHeaders(r) {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// IsAllowedOrigin prevents cross-site request forgery & cross-site WebSocket hijacking.
// Non-browser clients without Origin/Referer headers are permitted.
func (a *Auth) IsAllowedOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		origin = strings.TrimSpace(r.Header.Get("Referer"))
	}
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func (a *Auth) sign(user string) string {
	exp := time.Now().Add(24 * time.Hour).Format(time.RFC3339)
	jtiBuf := make([]byte, 12)
	_, _ = rand.Read(jtiBuf)
	jti := hex.EncodeToString(jtiBuf)
	payload := user + "|" + exp + "|" + jti
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(payload))
	return payload + "|" + hex.EncodeToString(mac.Sum(nil))
}

func (a *Auth) parseCookie(r *http.Request) (user, jti string, exp time.Time, ok bool) {
	ck, err := r.Cookie("portix_session")
	if err != nil {
		return "", "", time.Time{}, false
	}
	parts := strings.Split(ck.Value, "|")
	if len(parts) != 4 {
		return "", "", time.Time{}, false
	}
	payload := parts[0] + "|" + parts[1] + "|" + parts[2]
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(payload))
	want := hex.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(parts[3]), []byte(want)) != 1 {
		return "", "", time.Time{}, false
	}
	exp, err = time.Parse(time.RFC3339, parts[1])
	if err != nil || time.Now().After(exp) {
		return "", "", time.Time{}, false
	}
	a.mu.Lock()
	_, isRevoked := a.revoked[parts[2]]
	a.mu.Unlock()
	if isRevoked {
		return "", "", time.Time{}, false
	}
	return parts[0], parts[2], exp, true
}

func (a *Auth) verifyCookie(r *http.Request) (string, bool) {
	user, _, _, ok := a.parseCookie(r)
	return user, ok
}

func (a *Auth) RevokeRequest(r *http.Request) {
	_, jti, exp, ok := a.parseCookie(r)
	if !ok || jti == "" {
		return
	}
	now := time.Now()
	a.mu.Lock()
	for k, e := range a.revoked {
		if now.After(e) {
			delete(a.revoked, k)
		}
	}
	a.revoked[jti] = exp
	a.mu.Unlock()
}

func (a *Auth) SetSession(w http.ResponseWriter, user string) {
	a.SetSessionForRequest(w, nil, user)
}

func (a *Auth) SetSessionForRequest(w http.ResponseWriter, r *http.Request, user string) {
	secure := r != nil && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"))
	http.SetCookie(w, &http.Cookie{
		Name:     "portix_session",
		Value:    a.sign(user),
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400,
	})
}

func (a *Auth) ClearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     "portix_session",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func IsLiveISO() bool {
	_, err := os.Stat("/etc/portix/.live-iso")
	return err == nil
}

func (a *Auth) IsLiveISOLoopback(r *http.Request) bool {
	return isLoopback(r) && IsLiveISO()
}

func (a *Auth) IsFirstRunLoopback(r *http.Request) bool {
	if !isLoopback(r) {
		return false
	}
	if IsLiveISO() {
		return true
	}
	hasAdmin, _ := a.st.HasAdminUser()
	return !hasAdmin && !a.demo
}

func (a *Auth) CheckKioskQuery(w http.ResponseWriter, r *http.Request) bool {
	// Only the Live ISO installer uses loopback token auto-auth; installed servers boot to public
	// Tier-1 Server Status and require the admin password to unlock Network & Admin controls.
	if !a.IsLiveISOLoopback(r) || a.kioskToken == "" {
		return false
	}
	got := r.URL.Query().Get("kiosk")
	if got == "" {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(a.kioskToken)) == 1 {
		a.SetSession(w, "installer-live")
		return true
	}
	return false
}

func (a *Auth) IsAuthenticated(r *http.Request) (string, bool) {
	if a.demo && isLoopback(r) {
		return "hashir", true
	}
	if user, ok := a.verifyCookie(r); ok {
		return user, true
	}
	return "", false
}

func (a *Auth) SetupAdmin(user, pass string) error {
	user = strings.TrimSpace(user)
	if user == "" {
		user = "admin"
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return a.st.SaveAdminUser(user, string(hash))
}

func (a *Auth) VerifyLogin(user, pass string) bool {
	if a.demo {
		return pass == "portixos" || pass == "demo"
	}
	hash, err := a.st.GetAdminHash(strings.TrimSpace(user))
	if err != nil {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pass)) == nil
}
