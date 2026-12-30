package netos

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type ConntrackFlow struct {
	Proto string `json:"proto"`
	State string `json:"state"`
	Src   string `json:"src"`
	Dst   string `json:"dst"`
	DPort int    `json:"dport"`
	Bytes int64  `json:"bytes"`
}

// ParseConntrackLines parses `/proc/net/nf_conntrack` filtering for a specific client IP (original + reply tuples).
func ParseConntrackLines(raw, clientIP string) []ConntrackFlow {
	out := make([]ConntrackFlow, 0)
	for _, ln := range strings.Split(raw, "\n") {
		f := strings.Fields(ln)
		if len(f) < 6 {
			continue
		}
		var fl ConntrackFlow
		fl.Proto = f[2]
		if fl.Proto == "tcp" && len(f) > 5 && !strings.Contains(f[5], "=") && !strings.HasPrefix(f[5], "[") {
			fl.State = f[5]
		} else {
			for _, tok := range f {
				switch tok {
				case "[ASSURED]":
					fl.State = "ASSURED"
				case "[UNREPLIED]":
					fl.State = "UNREPLIED"
				}
			}
		}
		seenSrc := false
		matched := clientIP == ""
		for _, tok := range f {
			if strings.HasPrefix(tok, "src=") {
				v := strings.TrimPrefix(tok, "src=")
				if !seenSrc {
					fl.Src = v
					seenSrc = true
				}
				if v == clientIP {
					matched = true
				}
			} else if strings.HasPrefix(tok, "dst=") {
				v := strings.TrimPrefix(tok, "dst=")
				if fl.Dst == "" {
					fl.Dst = v
				}
				if v == clientIP {
					matched = true
				}
			} else if strings.HasPrefix(tok, "dport=") && fl.DPort == 0 {
				fl.DPort, _ = strconv.Atoi(strings.TrimPrefix(tok, "dport="))
			} else if strings.HasPrefix(tok, "bytes=") {
				b, _ := strconv.ParseInt(strings.TrimPrefix(tok, "bytes="), 10, 64)
				fl.Bytes += b
			}
		}
		if matched {
			out = append(out, fl)
			if len(out) >= 80 {
				break
			}
		}
	}
	return out
}

func ListClientFlows(clientIP string, demo bool) []ConntrackFlow {
	if demo {
		return []ConntrackFlow{
			{Proto: "tcp", State: "ESTABLISHED", Src: clientIP, Dst: "142.250.193.78", DPort: 443, Bytes: 4820120},
			{Proto: "udp", State: "ASSURED", Src: clientIP, Dst: "1.1.1.1", DPort: 53, Bytes: 4128},
			{Proto: "tcp", State: "ESTABLISHED", Src: clientIP, Dst: "157.240.23.174", DPort: 443, Bytes: 912340},
		}
	}
	if net.ParseIP(clientIP) == nil {
		return []ConntrackFlow{}
	}
	raw, err := os.ReadFile("/proc/net/nf_conntrack")
	if err != nil {
		return []ConntrackFlow{}
	}
	return ParseConntrackLines(string(raw), clientIP)
}

func KillFlow(srcIP, dstIP string, demo bool) error {
	if demo {
		return nil
	}
	s := net.ParseIP(strings.TrimSpace(srcIP))
	d := net.ParseIP(strings.TrimSpace(dstIP))
	if s == nil || d == nil {
		return fmt.Errorf("invalid source or destination IP")
	}
	fam := "ipv6"
	if s.To4() != nil && d.To4() != nil {
		fam = "ipv4"
	} else if (s.To4() != nil) != (d.To4() != nil) {
		return fmt.Errorf("mismatched IP address families")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	out1, err1 := exec.CommandContext(ctx, "conntrack", "-f", fam, "-D", "-s", s.String(), "-d", d.String()).CombinedOutput()
	out2, err2 := exec.CommandContext(ctx, "conntrack", "-f", fam, "-D", "-s", d.String(), "-d", s.String()).CombinedOutput()
	// Also delete reply-tuple matches for DNAT/SNAT flows
	_ = exec.CommandContext(ctx, "conntrack", "-f", fam, "-D", "-r", d.String(), "-q", s.String()).Run()
	_ = exec.CommandContext(ctx, "conntrack", "-f", fam, "-D", "-r", s.String(), "-q", d.String()).Run()
	if err1 != nil && err2 != nil {
		msg1 := strings.ToLower(string(out1))
		msg2 := strings.ToLower(string(out2))
		if strings.Contains(msg1, "0 flow entries") && strings.Contains(msg2, "0 flow entries") {
			return nil
		}
		return fmt.Errorf("conntrack kill failed: %s", strings.TrimSpace(string(out1)))
	}
	return nil
}
