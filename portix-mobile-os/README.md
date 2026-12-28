# Portix Mobile OS

Headless Alpine Linux (`aarch64`) server OS builds organized by **manufacturer → model codename**:

| Brand | Model / Codename | Folder | Status |
| :--- | :--- | :--- | :--- |
| Samsung | Galaxy J5 Prime (`SM-G570F` / `on5xelte`) | [`samsung/on5xelte-sm-g570f/`](samsung/on5xelte-sm-g570f/) | Stable (`v1.0.3`) |

## Adding a New Phone Model

1. Create `portix-mobile-os/<brand>/<codename-model>/` containing `configs/`, `scripts/` (use script-relative paths via `BASH_SOURCE[0]` / `$PSScriptRoot`), `README.md`, and `INSTALL.md`.
2. Add a matching entry to root [`devices.json`](../devices.json) with `matchers`, `exclude_matchers`, `tag_prefixes`, `asset_glob`, and optional `twrp` metadata.
3. Publish a GitHub Release tagged `mobile-<codename>-v<version>` with `SHA256SUMS.txt`. Portix Studio automatically detects the new device without rebuilding.
