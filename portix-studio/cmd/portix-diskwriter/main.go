//go:build windows

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/hashir-one/portix-os/portix-studio/internal/usb"
)

func main() {
	reqPath := flag.String("request", "", "Path to BurnRequest JSON")
	ipcAddr := flag.String("ipc-addr", "", "Loopback IPC TCP address")
	ipcToken := flag.String("ipc-token", "", "One-shot IPC secret token")
	flag.Parse()

	if *reqPath == "" || *ipcAddr == "" || *ipcToken == "" {
		fmt.Fprintln(os.Stderr, "portix-diskwriter: missing required flags")
		os.Exit(2)
	}

	conn, err := net.DialTimeout("tcp", *ipcAddr, 5*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "IPC connect failed: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()
	_, _ = fmt.Fprintf(conn, "%s\n", *ipcToken)
	enc := json.NewEncoder(conn)

	send := func(p usb.BurnProgress) {
		_ = enc.Encode(p)
	}

	raw, err := os.ReadFile(*reqPath)
	if err != nil {
		send(usb.BurnProgress{Error: "failed to read request: " + err.Error(), Done: true})
		os.Exit(1)
	}
	var req usb.BurnRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		send(usb.BurnProgress{Error: "invalid request JSON: " + err.Error(), Done: true})
		os.Exit(1)
	}

	if err := usb.ExecuteRawBurn(req, send); err != nil {
		send(usb.BurnProgress{Error: err.Error(), Done: true})
		os.Exit(1)
	}
	send(usb.BurnProgress{Pct: 100, Stage: "Complete", Done: true})
}
