package docker

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func startFakeQMPServer(t *testing.T) (string, *[]string, func()) {
	t.Helper()
	// Short path in temp dir to stay well under sun_path limit (108 bytes).
	dir, err := os.MkdirTemp("", "qmp*")
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "q.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		os.RemoveAll(dir)
		t.Fatal(err)
	}
	var mu sync.Mutex
	var cmds []string

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = c.Write([]byte(`{"QMP":{"version":{"qemu":{"major":11,"minor":1,"micro":4}},"capabilities":[]}}` + "\n"))
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					var req struct {
						Execute   string `json:"execute"`
						Arguments struct {
							CommandLine string `json:"command-line"`
						} `json:"arguments"`
					}
					if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
						return
					}
					switch req.Execute {
					case "qmp_capabilities":
						_, _ = c.Write([]byte(`{"event":"MOCK_NOOP"}` + "\n"))
						_, _ = c.Write([]byte(`{"return":{}}` + "\n"))
					case "human-monitor-command":
						mu.Lock()
						cmds = append(cmds, req.Arguments.CommandLine)
						mu.Unlock()
						_, _ = c.Write([]byte(`{"return":""}` + "\n"))
					case "system_powerdown":
						mu.Lock()
						cmds = append(cmds, "system_powerdown")
						mu.Unlock()
						_, _ = c.Write([]byte(`{"return":{}}` + "\n"))
					default:
						_, _ = c.Write([]byte(`{"error":{"class":"CommandNotFound","desc":"unknown"}}` + "\n"))
					}
				}
			}(conn)
		}
	}()

	cleanup := func() {
		_ = ln.Close()
		_ = os.RemoveAll(dir)
	}
	return sock, &cmds, cleanup
}

func TestQMPHostFwdAndPowerdown(t *testing.T) {
	sock, cmds, cleanup := startFakeQMPServer(t)
	defer cleanup()

	q := NewQMPClient(sock)
	if err := q.AddHostFwd(8865, 8865); err != nil {
		t.Fatalf("AddHostFwd failed: %v", err)
	}
	if err := q.RemoveHostFwd(8865); err != nil {
		t.Fatalf("RemoveHostFwd failed: %v", err)
	}
	if err := q.Powerdown(); err != nil {
		t.Fatalf("Powerdown failed: %v", err)
	}

	want := []string{
		"hostfwd_add net0 tcp:127.0.0.1:8865-:8865",
		"hostfwd_remove net0 tcp:127.0.0.1:8865",
		"system_powerdown",
	}
	if len(*cmds) != len(want) {
		t.Fatalf("got commands %v, want %v", *cmds, want)
	}
	for i := range want {
		if (*cmds)[i] != want[i] {
			t.Fatalf("cmd[%d] = %q, want %q", i, (*cmds)[i], want[i])
		}
	}
}

func TestValidateHostPort(t *testing.T) {
	for _, bad := range []int{0, 80, 443, 1023, 2375, 5555, 8443, 20241, 20242, 65536} {
		if err := ValidateHostPort(bad); err == nil {
			t.Errorf("expected error for port %d", bad)
		}
	}
	for _, ok := range []int{1024, 3000, 8080, 8865, 9000, 65535} {
		if err := ValidateHostPort(ok); err != nil {
			t.Errorf("unexpected error for port %d: %v", ok, err)
		}
	}
}

func TestParseUsernetHasHostFwd(t *testing.T) {
	sample := `VLAN -1 (net0):
  Protocol[State]    FD  Source Address  Port   Dest. Address  Port RecvQ SendQ
  TCP[HOST_FORWARD]  14       127.0.0.1  2375       10.0.2.15  2375     0     0
  TCP[HOST_FORWARD]  15       127.0.0.1  8865       10.0.2.15  8865     0     0
`
	if !parseUsernetHasHostFwd(sample, 8865) {
		t.Fatalf("expected 8865 to be detected")
	}
	if parseUsernetHasHostFwd(sample, 886) {
		t.Fatalf("must not substring-match port 886 against 8865")
	}
	if parseUsernetHasHostFwd(sample, 9000) {
		t.Fatalf("unexpected match for 9000")
	}
	if !parseUsernetHasHostFwd("TCP[HOST_FORWARD] 127.0.0.1:8082-:8082", 8082) {
		t.Fatalf("expected colon-format match for 8082")
	}
}
