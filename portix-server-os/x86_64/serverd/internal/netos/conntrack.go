package netos

import (
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

type ConntrackFlow struct {
	Proto string `json:"proto"`
	State string `json:"state"`
	Src   string `json:"src"`
	Dst   string `json:"dst"`
	DPort int    `json:"dport"`
	Bytes int64  `json:"bytes"`
}

// ParseConntrackLines parses `/proc/net/nf_conntrack` filtering for a specific client IP.
func ParseConntrackLines(raw, clientIP string) []ConntrackFlow {
	out := make([]ConntrackFlow, 0)
	for _, ln := range strings.Split(raw, "\n") {
		f := strings.Fields(ln)
		if len(f) < 6 {
			continue
		}
		var fl ConntrackFlow
		fl.Proto = f[2]
		if len(f) > 3 && !strings.Contains(f[3], "=") {
			fl.State = f[3]
		}
		seenSrc := false
		for _, tok := range f {
			if strings.HasPrefix(tok, "src=") && !seenSrc {
				fl.Src = strings.TrimPrefix(tok, "src=")
				seenSrc = true
			} else if strings.HasPrefix(tok, "dst=") && fl.Dst == "" {
				fl.Dst = strings.TrimPrefix(tok, "dst=")
			} else if strings.HasPrefix(tok, "dport=") && fl.DPort == 0 {
				fl.DPort, _ = strconv.Atoi(strings.TrimPrefix(tok, "dport="))
			} else if strings.HasPrefix(tok, "bytes=") {
				b, _ := strconv.ParseInt(strings.TrimPrefix(tok, "bytes="), 10, 64)
				fl.Bytes += b
			}
		}
		if clientIP == "" || fl.Src == clientIP || fl.Dst == clientIP {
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
	if net.ParseIP(srcIP) == nil || net.ParseIP(dstIP) == nil {
		return nil
	}
	return exec.Command("conntrack", "-D", "-s", srcIP, "-d", dstIP).Run()
}
