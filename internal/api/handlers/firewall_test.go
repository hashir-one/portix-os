package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/gin-gonic/gin"
)

func TestFirewallValidationAndChainParsing(t *testing.T) {
	cases := []struct {
		name    string
		rule    FirewallRule
		wantErr bool
	}{
		{"valid tcp port", FirewallRule{Action: "ACCEPT", Protocol: "tcp", Port: 8088, Iface: "wlan0"}, false},
		{"valid cidr", FirewallRule{Action: "ACCEPT", Protocol: "udp", Port: 53, Source: "192.168.1.0/24"}, false},
		{"bad port", FirewallRule{Action: "ACCEPT", Protocol: "tcp", Port: 70000}, true},
		{"bad proto", FirewallRule{Action: "ACCEPT", Protocol: "icmp", Port: 80}, true},
		{"bad iface", FirewallRule{Action: "ACCEPT", Protocol: "tcp", Port: 80, Iface: "docker0;rm"}, true},
		{"lockout ssh", FirewallRule{Action: "DROP", Protocol: "tcp", Port: 22}, true},
		{"lockout panel", FirewallRule{Action: "DROP", Protocol: "tcp", Port: 8443}, true},
		{"scoped drop ssh ok", FirewallRule{Action: "DROP", Protocol: "tcp", Port: 22, Source: "1.2.3.4"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.rule
			err := validateFirewallRule(&r)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateFirewallRule(%+v) err=%v wantErr=%v", r, err, tc.wantErr)
			}
		})
	}

	raw := `-N PORTIX_INPUT
-A PORTIX_INPUT -i lo -j ACCEPT
-A PORTIX_INPUT -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT
-A PORTIX_INPUT -i wlan0 -p tcp --dport 443 -j ACCEPT
-A PORTIX_INPUT -j DROP`
	rules, dropPos := parsePortixInputChain(raw)
	if len(rules) != 4 || dropPos != 4 {
		t.Fatalf("got len=%d dropPos=%d, want 4, 4", len(rules), dropPos)
	}
	if !rules[0].Protected || !rules[1].Protected || rules[2].Protected || !rules[3].Protected {
		t.Fatalf("unexpected protected flags: %+v", rules)
	}
}

func TestFirewallCRUDAndConfSync(t *testing.T) {
	dir := t.TempDir()
	if err := database.Init(filepath.Join(dir, "test.db")); err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	prevMode := config.Get().Mode
	config.Get().Mode = config.ModeLinux
	defer func() { config.Get().Mode = prevMode }()

	var calls []string
	h := &FirewallHandler{
		customConfPath: filepath.Join(dir, "firewall-custom.conf"),
		iptBin:         "iptables-legacy",
		runCmd: func(name string, args ...string) (string, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			if name == "iptables-legacy" && len(args) > 0 && args[0] == "-S" {
				return "-N PORTIX_INPUT\n-A PORTIX_INPUT -i lo -j ACCEPT\n-A PORTIX_INPUT -j DROP", nil
			}
			if name == "fail2ban-client" && len(args) == 1 {
				return "Status\n|- Number of jail: 1\n`- Jail list: sshd", nil
			}
			if name == "fail2ban-client" && len(args) == 2 {
				return "|- Banned IP list: 203.0.113.9", nil
			}
			return "", nil
		},
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/status", h.Status)
	r.POST("/rules", h.AddRule)
	r.DELETE("/rules/:id", h.DeleteRule)

	body := `{"action":"ACCEPT","protocol":"tcp","port":9090,"source":"192.168.1.0/24","iface":"wlan0","comment":"metrics"}`
	req := httptest.NewRequest(http.MethodPost, "/rules", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /rules status=%d body=%s", w.Code, w.Body.String())
	}

	wantInsert := "iptables-legacy -I PORTIX_INPUT 2 -s 192.168.1.0/24 -i wlan0 -p tcp --dport 9090 -j ACCEPT"
	foundInsert := false
	for _, c := range calls {
		if c == wantInsert {
			foundInsert = true
		}
	}
	if !foundInsert {
		t.Fatalf("missing insert before DROP; calls=%v", calls)
	}

	conf, err := os.ReadFile(h.customConfPath)
	if err != nil || !strings.Contains(string(conf), "ACCEPT tcp 9090 192.168.1.0/24 wlan0") {
		t.Fatalf("unexpected custom conf: %q err=%v", string(conf), err)
	}

	var resp struct {
		Data FirewallRule `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	delReq := httptest.NewRequest(http.MethodDelete, "/rules/1", nil)
	dw := httptest.NewRecorder()
	r.ServeHTTP(dw, delReq)
	if dw.Code != http.StatusOK {
		t.Fatalf("DELETE /rules/1 status=%d body=%s", dw.Code, dw.Body.String())
	}
	conf2, _ := os.ReadFile(h.customConfPath)
	if strings.Contains(string(conf2), "9090") {
		t.Fatalf("expected rule removed from conf, got %q", string(conf2))
	}
}
