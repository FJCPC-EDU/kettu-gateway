# Kettu Gateway Plugin

Local multi-provider AI model gateway and protocol-converting router plugin for Kettu.

## Architecture

- **Sidebar Entry (`sidebar.page` -> `console`)**: Dedicated left-sidebar entry (`./sh.kettu/sidebar-icon.svg`) opening the full Kettu Gateway workspace, while also remaining accessible from the session side pane (`pane: true`).
- **Tier 1 UI (`./sh.kettu/ui/index.html`)**: Custom management panel rendered by Kettu (communicates solely via `kettu.postMessage` / `kettu.onMessage`).
- **Tier 2 Control Plane (`./sh.kettu/main.js`)**: QuickJS Wasm sandbox script built from `plugin/src/*`. Manages the native Go gateway process, bridges JSON-RPC 2.0 over stdin/stdout (including `upstreams.fetchIcon`), updates the sidebar badge on runtime status changes, handles Kettu host APIs (`providers.*`, `settings.*`, `system.*`), and serves declarative fallback/status views and Search actions.
- **Native Gateway (`./sh.kettu/bin/kettu-gateway-*`)**: Go standard-library HTTP gateway + JSON-RPC control plane running on `127.0.0.1` (optional LAN binding).

## Permissions

| Permission | Purpose |
|---|---|
| `native` | Launch and communicate with the local Go gateway binary over JSON-RPC stdio |
| `background` | Start with Kettu and keep gateway status synchronized |
| `providers.read` | Import existing Kettu model providers as sanitized drafts (no secrets) |
| `providers.register` | Register and update the local gateway as a Kettu model provider |
| `network.custom` | Allow `providers.register` to target the user-configured local `gatewayOrigin` |
| `system.open` | Open OAuth sign-in URLs in the user's browser |
| `system.clipboard` | Copy loopback keys, gateway URLs, and `kettu://provider/import` links |

## Settings

- `gatewayOrigin` (`url`, default `http://127.0.0.1:18425`): Local origin allowed for registering the Kettu provider.
- `loopbackKey` (`secret`): Internal gateway loopback key. Clicking **Sync Kettu Provider** copies it to the clipboard automatically if unset or outdated.
- `autoSyncProvider` (`boolean`, default `true`): Automatically updates registered Kettu providers whenever route groups or models change.

## Build & Test

```bash
# Bundle plugin/src/* -> plugin/sh.kettu/main.js (QuickJS Wasm compatible CJS <= 256 KiB)
node plugin/src/build.mjs

# Run Tier 2 sandbox unit tests
npm --prefix plugin test
```
