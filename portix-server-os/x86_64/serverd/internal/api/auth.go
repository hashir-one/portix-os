package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
	"golang.org/x/crypto/bcrypt"
)

var (
	safeUsernameRe   = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,32}$`)
	dummyBcryptHash  = func() []byte {
		h, _ := bcrypt.GenerateFromPassword([]byte("portix-dummy-timing-parity"), bcrypt.DefaultCost)
		return h
	}()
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
			_ = os.Chmod(secPath, 0600)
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
	for _, h := range []string{"X-Forwarded-For", "X-Real-IP", "CF-Connecting-IP", "Forwarded", "X-Forwarded-Proto", "X-Forwarded-Host", "True-Client-IP", "Via"} {
		if strings.TrimSpace(r.Header.Get(h)) != "" {
			return true
		}
	}
	return false
}

func isDirectLoopback(r *http.Request) bool {
	if r == nil {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isLoopback(r *http.Request) bool {
	if hasProxyHeaders(r) {
		return false
	}
	return isDirectLoopback(r)
}

func normalizeHostPort(host, scheme string) string {
	h, p, err := net.SplitHostPort(host)
	if err != nil {
		return strings.ToLower(host)
	}
	if (scheme == "http" && p == "80") || (scheme == "https" && p == "443") {
		return strings.ToLower(h)
	}
	return strings.ToLower(net.JoinHostPort(h, p))
}

func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	if isDirectLoopback(r) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return "https"
	}
	return "http"
}

// IsAllowedOrigin prevents CSRF & CSWSH by checking Sec-Fetch-Site, scheme, and normalized Host.
func (a *Auth) IsAllowedOrigin(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		origin = strings.TrimSpace(r.Header.Get("Referer"))
	}
	if origin == "" {
		return true
	}
	if strings.EqualFold(origin, "null") {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	reqScheme := requestScheme(r)
	if !strings.EqualFold(u.Scheme, reqScheme) {
		return false
	}
	return normalizeHostPort(u.Host, strings.ToLower(u.Scheme)) == normalizeHostPort(r.Host, reqScheme)
}

func (a *Auth) sign(user string) (string, error) {
	exp := time.Now().Add(24 * time.Hour).Format(time.RFC3339)
	jtiBuf := make([]byte, 12)
	if _, err := rand.Read(jtiBuf); err != nil {
		return "", err
	}
	jti := hex.EncodeToString(jtiBuf)
	payload := user + "|" + exp + "|" + jti
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(payload))
	return payload + "|" + hex.EncodeToString(mac.Sum(nil)), nil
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
	if isRevoked || a.st.IsTokenRevoked(parts[2]) {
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
	_ = a.st.RevokeToken(jti, exp.Unix())
}

func (a *Auth) SetSession(w http.ResponseWriter, user string) {
	a.SetSessionForRequest(w, nil, user)
}

func (a *Auth) SetSessionForRequest(w http.ResponseWriter, r *http.Request, user string) bool {
	val, err := a.sign(user)
	if err != nil {
		return false
	}
	secure := r != nil && requestScheme(r) == "https"
	http.SetCookie(w, &http.Cookie{
		Name:     "portix_session",
		Value:    val,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400,
	})
	return true
}

func (a *Auth) ClearSession(w http.ResponseWriter) {
	a.ClearSessionForRequest(w, nil)
}

func (a *Auth) ClearSessionForRequest(w http.ResponseWriter, r *http.Request) {
	secure := r != nil && requestScheme(r) == "https"
	http.SetCookie(w, &http.Cookie{
		Name:     "portix_session",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func IsLiveISO() bool {
	_, err := os.Stat("/etc/portix/.live-iso")
	return err == nil
}

func IsTryLive() bool {
	_, err := os.Stat("/etc/portix/.try-live")
	return err == nil
}

func (a *Auth) IsLiveISOLoopback(r *http.Request) bool {
	// Only actual Disk Installer mode (NOT Try Live RAM mode!) gets live installer access.
	return isLoopback(r) && IsLiveISO() && !IsTryLive()
}

func (a *Auth) IsFirstRunLoopback(r *http.Request) bool {
	if !isLoopback(r) {
		return false
	}
	if IsLiveISO() && !IsTryLive() {
		return true
	}
	hasAdmin, err := a.st.HasAdminUser()
	if err != nil {
		// Fail closed on DB error!
		return false
	}
	return !hasAdmin && !a.demo
}

func (a *Auth) CheckKioskQuery(w http.ResponseWriter, r *http.Request) bool {
	if !a.IsLiveISOLoopback(r) || a.kioskToken == "" {
		return false
	}
	got := r.URL.Query().Get("kiosk")
	if got == "" {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(a.kioskToken)) == 1 {
		return a.SetSessionForRequest(w, r, "installer-live")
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
	if !safeUsernameRe.MatchString(user) {
		return fmt.Errorf("username must be 1-32 characters (letters, digits, ., _, -)")
	}
	if len(pass) > 72 {
		return fmt.Errorf("password must be 72 bytes or fewer")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return a.st.CreateAdminUserOnce(user, string(hash))
}

func (a *Auth) VerifyLogin(user, pass string) bool {
	if a.demo {
		ok1 := subtle.ConstantTimeCompare([]byte(pass), []byte("portixos")) == 1
		ok2 := subtle.ConstantTimeCompare([]byte(pass), []byte("demo")) == 1
		return ok1 || ok2
	}
	hash, err := a.st.GetAdminHash(strings.TrimSpace(user))
	if err != nil {
		_ = bcrypt.CompareHashAndPassword(dummyBcryptHash, []byte(pass))
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pass)) == nil
}
