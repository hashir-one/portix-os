package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
	"golang.org/x/crypto/bcrypt"
)

type Auth struct {
	st         *store.Store
	secret     []byte
	kioskToken string
	demo       bool
}

func NewAuth(st *store.Store, kioskTokenFile string, demo bool) *Auth {
	sec := make([]byte, 32)
	const secPath = "/var/lib/portix-server/.session.key"
	if !demo {
		if b, err := os.ReadFile(secPath); err == nil && len(b) == 32 {
			copy(sec, b)
		} else {
			_, _ = rand.Read(sec)
			_ = os.WriteFile(secPath, sec, 0600)
		}
	} else {
		_, _ = rand.Read(sec)
	}
	tok := ""
	if kioskTokenFile != "" {
		if b, err := os.ReadFile(kioskTokenFile); err == nil {
			tok = strings.TrimSpace(string(b))
		}
	}
	return &Auth{st: st, secret: sec, kioskToken: tok, demo: demo}
}

func isLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (a *Auth) sign(user string) string {
	exp := time.Now().Add(24 * time.Hour).Format(time.RFC3339)
	payload := user + "|" + exp
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(payload))
	return payload + "|" + hex.EncodeToString(mac.Sum(nil))
}

func (a *Auth) verifyCookie(r *http.Request) (string, bool) {
	ck, err := r.Cookie("portix_session")
	if err != nil {
		return "", false
	}
	parts := strings.Split(ck.Value, "|")
	if len(parts) != 3 {
		return "", false
	}
	payload := parts[0] + "|" + parts[1]
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(payload))
	want := hex.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(parts[2]), []byte(want)) != 1 {
		return "", false
	}
	exp, err := time.Parse(time.RFC3339, parts[1])
	if err != nil || time.Now().After(exp) {
		return "", false
	}
	return parts[0], true
}

func (a *Auth) SetSession(w http.ResponseWriter, user string) {
	http.SetCookie(w, &http.Cookie{
		Name:     "portix_session",
		Value:    a.sign(user),
		Path:     "/",
		HttpOnly: true,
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
