# PortixOS Flasher (`SM-G570F` / `on5xelte`)

Single-binary guided installer and checksum verifier for **PortixOS** on the **Samsung Galaxy J5 Prime (`SM-G570F`)** — zero Node, Python, or installer dependencies.

## Features
- **Auto-detects your phone** in TWRP recovery, booted Android (ADB), or live PortixOS over USB RNDIS (`172.16.42.1:8443`).
- **Auto-downloads official Google `platform-tools` (`adb`)** if not already installed (with zip-slip containment checks).
- **Strict hardware safety guards:** allows only `SM-G570F` / `on5xelte`, checks battery and `/data` mount/free space before flashing.
- **1-click partition backup:** pulls `EFS`, `BOOT`, and `RECOVERY` with `SHA256SUMS.txt` into `./portixos-backups/`.
- **Double SHA-256 verification:** verifies the downloaded (or local) release ZIP on your PC **and** again on the phone in `/tmp/portixos.zip` before invoking `twrp install`.
- **Auto-reboot & readiness polling:** waits for `http://172.16.42.1:8443` after reboot.
- **One-time stock phone guide:** explains Samsung Download Mode → Odin3 (Windows) or Heimdall (Linux/macOS) TWRP installation because Samsung has no `fastboot`.

## Usage
- **Guided Browser Wizard (default):** double-click `portix-flasher-windows-amd64.exe` (or run `./portix-flasher-linux-amd64`).
- **Headless CLI Mode:** `./portix-flasher-windows-amd64.exe --cli` (optional `--zip path\to\portix-os-v1.0.3-on5xelte-twrp.zip`).

## Build From Source
```bash
go test -v ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o portix-flasher-windows-amd64.exe .
CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o portix-flasher-linux-amd64 .
```

Built by **Muhammed Hashir M (Hashir)** — [hashir.one](https://hashir.one)
