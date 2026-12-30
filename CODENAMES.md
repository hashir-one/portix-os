# PortixOS Release Codenames

Every PortixOS edition uses a **major.minor series codename** alongside its semantic version, matching the established Server OS format:

```text
PortixOS <Edition> <Series> "<Codename>" (<Version>)
```

Patch releases (for example `v1.1.2` → `v1.1.3`) share their series codename. A new codename is assigned when the `Major.Minor` series advances.

---

## Edition Naming Themes

### PortixOS Server (`x86_64`) — Birds of Prey
*(Established in release `server-x86_64-v1.0.0-alpha.6-beta`)*

| Series | Codename | Status |
|---|---|---|
| `1.0` | **Kestrel** | Active |
| `1.1` | Harrier | Planned |
| `1.2` | Peregrine | Planned |
| `1.3` | Osprey | Planned |
| `2.0` | Albatross | Planned |

Example release title: `PortixOS Server 1.0 "Kestrel" (v1.0.0-alpha.6-beta)`

### PortixOS Mobile (`on5xelte` / ARM64) — Celestial Objects

| Series | Codename | Status |
|---|---|---|
| `1.1` | **Nova** | Active |
| `1.2` | Pulse | Planned |
| `1.3` | Vega | Planned |
| `1.4` | Orion | Planned |
| `2.0` | Lyra | Planned |

Example release title: `PortixOS Mobile 1.1 "Nova" (v1.1.3)`

### PortixOS PC (`x86_64`) — Stars *(Proposed)*

| Series | Codename | Status |
|---|---|---|
| `0.2` | **Polaris** | Proposed |
| `0.3` | Sirius | Proposed |
| `0.4` | Rigel | Proposed |
| `1.0` | Altair | Proposed |
| `1.1` | Deneb | Proposed |

Example release title: `PortixOS PC 0.2 "Polaris" (v0.2.x)`

---

## `/etc/portixos-release` Schema

```sh
NAME="PortixOS"
EDITION="Mobile"
SERIES="1.1"
CODENAME="Nova"
VERSION="v1.1.3"
PRETTY_NAME="PortixOS Mobile 1.1 \"Nova\" (v1.1.3)"
VARIANT="mobile-on5xelte"
CHANNEL="stable"
```

## OTA Manifest Field

`ota-manifest.json` includes optional `"codename"` (e.g. `"codename": "Nova"`) so `portixos-ota`, `portixos-ui`, and the Web Panel can display incoming release names while remaining backwards compatible with older manifests.
