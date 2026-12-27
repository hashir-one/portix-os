package docker

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// reservedHostPorts cannot be overwritten by dynamic container port forwards.
var reservedHostPorts = map[int]bool{
	2375:  true, // guest dockerd API
	5555:  true, // local wireless ADB
	8443:  true, // Portix web panel
	20241: true, // cloudflared panel tunnel metrics
	20242: true, // cloudflared apps tunnel metrics
}

// ValidateHostPort ensures dynamic SLIRP hostfwds stay unprivileged and avoid Portix ports.
func ValidateHostPort(hostPort int) error {
	if hostPort < 1024 || hostPort > 65535 {
		return fmt.Errorf("host port %d must be between 1024 and 65535 on Android", hostPort)
	}
	if reservedHostPorts[hostPort] {
		return fmt.Errorf("host port %d is reserved by Portix", hostPort)
	}
	return nil
}

// QMPClient speaks QEMU Machine Protocol over a private Unix socket.
type QMPClient struct {
	sockPath string
	timeout  time.Duration
}

func NewQMPClient(sockPath string) *QMPClient {
	return &QMPClient{
		sockPath: sockPath,
		timeout:  5 * time.Second,
	}
}

func (q *QMPClient) execute(cmd string, args map[string]any) (string, error) {
	conn, err := net.DialTimeout("unix", q.sockPath, q.timeout)
	if err != nil {
		return "", fmt.Errorf("qmp connect %s: %w", q.sockPath, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(q.timeout))

	reader := bufio.NewReader(conn)
	// Read QMP greeting line
	if _, err := reader.ReadBytes('\n'); err != nil {
		return "", fmt.Errorf("qmp greeting: %w", err)
	}

	send := func(payload map[string]any) (json.RawMessage, error) {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		b = append(b, '\n')
		if _, err := conn.Write(b); err != nil {
			return nil, err
		}
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				return nil, err
			}
			var msg struct {
				Return json.RawMessage `json:"return"`
				Error  *struct {
					Class string `json:"class"`
					Desc  string `json:"desc"`
				} `json:"error"`
				Event string `json:"event"`
			}
			if err := json.Unmarshal(line, &msg); err != nil {
				return nil, fmt.Errorf("qmp decode: %w", err)
			}
			if msg.Event != "" {
				continue // skip async QMP events
			}
			if msg.Error != nil {
				return nil, fmt.Errorf("qmp error (%s): %s", msg.Error.Class, msg.Error.Desc)
			}
			return msg.Return, nil
		}
	}

	if _, err := send(map[string]any{"execute": "qmp_capabilities"}); err != nil {
		return "", fmt.Errorf("qmp_capabilities: %w", err)
	}

	req := map[string]any{"execute": cmd}
	if args != nil {
		req["arguments"] = args
	}
	ret, err := send(req)
	if err != nil {
		return "", err
	}
	var str string
	if err := json.Unmarshal(ret, &str); err == nil {
		return strings.TrimSpace(str), nil
	}
	return strings.TrimSpace(string(ret)), nil
}

// AddHostFwd binds 127.0.0.1:hostPort on Android to guestPort inside the QEMU VM.
func (q *QMPClient) AddHostFwd(hostPort, guestPort int) error {
	if err := ValidateHostPort(hostPort); err != nil {
		return err
	}
	if guestPort < 1 || guestPort > 65535 {
		return fmt.Errorf("invalid guest port: %d", guestPort)
	}
	hmp := fmt.Sprintf("hostfwd_add net0 tcp:127.0.0.1:%d-:%d", hostPort, guestPort)
	out, err := q.execute("human-monitor-command", map[string]any{"command-line": hmp})
	if err != nil {
		return err
	}
	if out != "" {
		low := strings.ToLower(out)
		if strings.Contains(low, "already") || strings.Contains(low, "in use") {
			return nil
		}
		if strings.Contains(low, "error") || strings.Contains(low, "could not") || strings.Contains(low, "invalid") {
			return fmt.Errorf("hostfwd_add failed: %s", out)
		}
	}
	return nil
}

// RemoveHostFwd removes a dynamic loopback TCP forward rule.
func (q *QMPClient) RemoveHostFwd(hostPort int) error {
	if err := ValidateHostPort(hostPort); err != nil {
		return err
	}
	hmp := fmt.Sprintf("hostfwd_remove net0 tcp:127.0.0.1:%d", hostPort)
	out, err := q.execute("human-monitor-command", map[string]any{"command-line": hmp})
	if err != nil {
		return err
	}
	if out != "" {
		low := strings.ToLower(out)
		if strings.Contains(low, "not found") || strings.Contains(low, "invalid") {
			return nil // idempotent removal
		}
		if strings.Contains(low, "error") {
			return fmt.Errorf("hostfwd_remove failed: %s", out)
		}
	}
	return nil
}

// HasHostFwd reports whether 127.0.0.1:hostPort is already forwarded in QEMU usernet.
func (q *QMPClient) HasHostFwd(hostPort int) (bool, error) {
	out, err := q.execute("human-monitor-command", map[string]any{"command-line": "info usernet"})
	if err != nil {
		return false, err
	}
	return parseUsernetHasHostFwd(out, hostPort), nil
}

func parseUsernetHasHostFwd(out string, hostPort int) bool {
	portStr := strconv.Itoa(hostPort)
	for _, line := range strings.Split(out, "\n") {
		if !strings.Contains(line, "HOST_FORWARD") {
			continue
		}
		if strings.Contains(line, "127.0.0.1:"+portStr) {
			return true
		}
		fields := strings.Fields(line)
		for i := 0; i+1 < len(fields); i++ {
			if fields[i] == "127.0.0.1" && fields[i+1] == portStr {
				return true
			}
		}
	}
	return false
}

// Powerdown asks QEMU to send ACPI powerdown to the guest OS.
func (q *QMPClient) Powerdown() error {
	_, err := q.execute("system_powerdown", nil)
	return err
}
