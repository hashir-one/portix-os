# PortixOS

**PortixOS** is a lightweight, self-hosted server operating system ecosystem built by **Muhammed Hashir M (Hashir)** — [hashir.one](https://hashir.one) — designed to turn spare smartphones and PC hardware into silent, resilient Linux hosting servers.

---

## Repository Structure

This repository uses a clean **branch-wise folder layout** mirrored across GitHub and local development:

```text
portix-os/
├── devices.json                          # Remote/local device catalog read by Portix Studio
├── portix-mobile-os/                     # Mobile device builds (OEM -> model codename)
│   ├── README.md
│   └── samsung/
│       └── on5xelte-sm-g570f/            # Samsung Galaxy J5 Prime (SM-G570F / Exynos 7570)
├── portix-pc-os/                         # Desktop/Server PC & x86_64 builds
│   ├── README.md
│   └── x86_64/                           # Installer ISO & Portable Persistent USB targets
└── portix-studio/                        # Native Windows Universal Flasher (Wails v2 + WebView2)
```

## Branches

| Branch | Contents |
| :--- | :--- |
| **`main`** | Complete organized monorepo tree (`devices.json`, `portix-mobile-os/`, `portix-pc-os/`, `portix-studio/`) |
| **[`mobile`](https://github.com/hashir-one/portix-os/tree/mobile)** | Mobile OS builds (`portix-mobile-os/samsung/on5xelte-sm-g570f/`) |
| **[`pc`](https://github.com/hashir-one/portix-os/tree/pc)** | PC OS builds & scaffolds (`portix-pc-os/x86_64/`) |
| **[`studio`](https://github.com/hashir-one/portix-os/tree/studio)** | Portix Studio native Windows flasher source (`portix-studio/`) |
| **[`panel`](https://github.com/hashir-one/portix-os/tree/panel)** | Portix Control Panel (Go backend + mobile-first web UI) |

*(Looking for the non-root Android companion app? See [`hashir-one/portix-mobile`](https://github.com/hashir-one/portix-mobile).)*

---

## Quick Links

- **Install on Samsung Galaxy J5 Prime (`SM-G570F`):** [INSTALL.md](portix-mobile-os/samsung/on5xelte-sm-g570f/INSTALL.md)
- **Portix Studio (Native Windows Flasher):** [portix-studio/README.md](portix-studio/README.md)
- **Releases & Checksums:** [github.com/hashir-one/portix-os/releases](https://github.com/hashir-one/portix-os/releases)
- **PC OS (`x86_64`) Roadmap:** [portix-pc-os/x86_64/README.md](portix-pc-os/x86_64/README.md)

## Release Tag Convention

- Mobile SM-G570F: `mobile-on5xelte-v*` *(legacy `v1.0.3` remains live & supported)*
- PC `x86_64`: `pc-x86_64-v*`
- Portix Studio: `studio-v*`

## Author

Built by **Muhammed Hashir M (Hashir)** — *Cloud, AI & Systems Engineer, Kerala, India*
[hashir.one](https://hashir.one) • [hi@hashir.one](mailto:hi@hashir.one) • [@hashir-one](https://github.com/hashir-one)
