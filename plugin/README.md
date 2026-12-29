<div align="center">

<p><img src="./assets/icon.png" width="96" alt="Kettu 网关"></p>

# Kettu Gateway Plugin

**Local multi-provider AI model gateway and protocol-converting router plugin for Kettu.**  
把多模型供应商登录、路由组编排与局域网 `/v1` 共享网关带进 Kettu。

<p>
  <img src="https://img.shields.io/badge/version-0.3.3-ff7b29?style=flat-square&labelColor=27272a" alt="version 0.3.3">
  <img src="https://img.shields.io/badge/license-MIT-52525b?style=flat-square&labelColor=27272a" alt="MIT License">
  <img src="https://img.shields.io/badge/Kettu-Tier%203%20native%20%2B%20Tier%202%20plugin-52525b?style=flat-square&labelColor=27272a" alt="Kettu Tier 3 native + Tier 2 plugin">
</p>

</div>

In 0.3.3, Add Provider searches across Official, Aggregators, Local and Free tier. It excludes sponsor listings and links while preserving configured providers. Free tier includes services with some free models that still require a key.

## Architecture

- **Sidebar Entry (`sidebar.page` -> `console`)**: Dedicated left-sidebar entry (`./sh.kettu/sidebar-icon.svg`) opening the full Kettu Gateway workspace, while also remaining accessible from the session side pane (`pane: true`).
- **Tier 1 UI (`./sh.kettu/ui/index.html`)**: Custom management panel rendered by Kettu (seven Magpie-style pages: Providers, Routing, Routing groups, Gateway, Usage, Masking, Plugins) expressed as one self-contained HTML page that talks to Tier 2 only through `window.kettu` (`postMessage` / `onMessage` / theme / locale).
- **Tier 2 Control Plane (`./sh.kettu/main.js`)**: QuickJS Wasm sandbox script built from `plugin/src/*`. Maps the page's `rpc` / `bridge` envelopes onto the native JSON-RPC bridge v1 (`http.request` / `http.chunk`, `bridge.exportInfo`, `bridge.uiState.*`, `bridge.icon`, `bridge.migration`, `gateway.status`), forwards coalesced native events to the page, and handles Kettu host APIs (`providers.*`, `settings.*`, `system.*`, `views.refresh`, `status.set`, `ui.setBadge`, `ui.postMessage`). It also keeps the model-provider registration flow (loopback key copy, `gatewayOrigin` check, `providers.register` / `providers.update`, auto-sync, `kettu://provider/import` links) and serves the declarative status/fallback views and Search actions.
- **Native Gateway (`./sh.kettu/bin/kettu-gateway-*`)**: Go binary rebuilt on the vendored Magpie core with the in-process Kettu bridge (`gateway/internal/kettubridge`, bridge contract v1) and line-delimited JSON-RPC 2.0 on stdin/stdout. Magpie serves all four protocols on the root base URL (`http://127.0.0.1:18425`, optional LAN binding; port/config hot reload is Magpie's own).

```mermaid
flowchart LR
    UI["Tier 1 页面<br/>ui/index.html"] -->|"kettu.postMessage<br/>rpc / bridge 封套"| T2["Tier 2 main.js<br/>QuickJS 沙箱"]
    T2 -->|"native.send / native.message<br/>JSON-RPC 2.0 每行一帧（bridge v1）"| GW["Go 网关<br/>kettugw（vendored Magpie）"]
    T2 -->|"providers.* · settings.* · system.*<br/>status.set · ui.postMessage"| Host["Kettu 宿主"]
    GW -->|"HTTP 数据面 /v1/*<br/>/v1/messages · /v1/chat/completions<br/>/v1/responses · /v1beta/models"| Clients["本机与局域网客户端"]
    GW -->|"路由组 · 故障转移 · 账号池 · 脱敏"| Up["上游供应商<br/>API Key 与 OAuth 订阅"]
```

Bridge contract v1 lives in [`gateway/README.md`](../gateway/README.md); the legacy pre-Magpie control-plane contract is kept in [`docs/contracts/rpc-protocol.md`](../docs/contracts/rpc-protocol.md) for reference, and [`docs/contracts/config-schema.json`](../docs/contracts/config-schema.json) describes the legacy config read by the migration bridge. Root overview: [`README.md`](../README.md).

## Tier 2 Bridge (page <-> Tier 2 <-> Go bridge v1)

The page sends `ui.message` envelopes and gets back matching result envelopes from Tier 2:

```json
{ "type": "rpc",    "reqId": "kg-1",  "method": "http.request", "params": { "method": "GET", "path": "/api/state" } }
{ "type": "bridge", "reqId": "kgb-2", "method": "uiState.get",  "params": {} }
```

Tier 2 replies to the originating page/frame with `{type:"rpc.result", reqId, ok, result|error}` for `rpc` envelopes and `{type:"bridge.result", reqId, ok, result|error}` for `bridge` envelopes. Native events reach the page as `{type:"event", event, data}`.

| Page method | Native bridge method | Notes |
|---|---|---|
| `http.request` | `http.request` | `{method, path, query?, body?, headers?}` -> `{status, headers, body}`; answers over 700 KiB serialized become `{chunked:true, transfer, bytes, chunks}`. 120 s Tier 2 timeout (the page itself times out at 60 s); HTTP statuses stay normal results, RPC errors are reserved for invalid params / bridge failures. |
| `http.chunk` | `http.chunk` | The page's first round is 1-based (`seq` 1..chunks) and it retries from 0 on failure; the native bridge uses 0-based `seq`. Tier 2 maps the sequence, decodes the native base64 `data` into UTF-8 text chunks (carrying a split multi-byte character into the next chunk) and answers `{transfer, seq, data, last, chunks, bytes}`; each reply stays under 1 MB. |
| `kettu.exportInfo`, `bridge.exportInfo`, `exportInfo` | `bridge.exportInfo` (fallback `kettu.exportInfo`) | Returns `{provider, loopbackKey, importLinks, lanUrls}`; the provider shape is `kettu-gateway-<protocol>` with `baseUrl`, `models[]`, `keySetting:"loopbackKey"`, `auth:"bearer"`. |
| `bridge uiState.get` / `uiState.set` | `bridge.uiState.get` / `bridge.uiState.set` | `state` is mapped to the page's `{values, updatedAt}`; key mode returns `{key, value, updatedAt}`; set answers `{ok, saved, bytes, updatedAt}`. A `null` value is sent as-is (the native store keeps it as `null`, which the page treats as absent). |
| `bridge migration` | `bridge.migration` | Native `{report}` is answered with the page's `{values:{}, migrated, ok}` plus the report. Tier 2 does not migrate data itself; legacy import stays with the bridge/legacyimport track. |
| `bridge icon` | `bridge.icon` or `http.request` | `{url}` / `http(s)` / `data:image/...` go to native `bridge.icon`; `{name}` names (Magpie built-ins like `openai.svg` or stored `api/icons/<file>`) are fetched from the in-process Magpie UI at `/icons/<name>` or `/api/icons/<name>` through `http.request` and returned as `{ok, url, dataUrl, sourceUrl}` (cached). Binary PNG/JPEG/ICO icons cannot cross `http.request`'s UTF-8 JSON string losslessly; those answer `{ok:false, detail}` and the page keeps its monogram placeholder. |
| `bridge loopbackKey` | `bridge.loopbackKey` (fallback `bridge.exportInfo`) | Normalized to `{key, loopbackKey}`; when the native build has no `bridge.loopbackKey`, the loopback key is read from `bridge.exportInfo`. |
| `kettu.openExternal`, `bridge openExternal` | Kettu host (`system.open` / `system.clipboard`) | `http`/`https`/`mailto` open in the browser; `kettu://...` import links, other schemes and failed opens are copied to the clipboard with a toast; `mode:"copy"` only copies. |
| `kettu.syncRegisteredProvider`, `kettu.importProvidersDraft` | Kettu host (`providers.*`, `settings.*`) | Keeps the existing registration flow: copy `loopbackKey` to clipboard when unset/outdated, check `gatewayOrigin` against `provider.baseUrl`, register/update `kettu-gateway-<protocol>` with up to 500 models, silently retry on `settings.changed` / `event.state` when `autoSyncProvider` is on, and turn other Kettu providers into drafts via `providers.list`. |
| `gateway.status` | `gateway.status` | Also used internally for the status line, badge, declarative views and `background.wake`; old control-plane methods (`upstreams.*`, `groups.*`, `keys.*`, `logs.*`, `stats.*`, `oauth.*`, `gateway.updateServer`) are not whitelisted and answer `-32601`. |

Native events (JSON-RPC notifications) are wrapped for the page and coalesced by name (latest payload wins) with at most one event per 100 ms slot (<= 10 per second, priority `migration.done`, `plugin.install`, `state`, `usage`):

| Native notification | Page event |
|---|---|
| `event.state` (also legacy `event.gateway.state`) | `state` |
| `event.usage` | `usage` |
| `event.plugin.install` | `plugin.install` |
| `event.migration.done` | `migration.done` |

Size and timeout limits enforced by Tier 2:

- Tier 2 -> page messages (results, chunk replies, events) are checked to stay at or below 1,000,000 serialized UTF-8 bytes; an oversized reply becomes a small `-32000` error reply.
- Page -> native JSON-RPC frames are checked to stay at or below 1,000,000 serialized UTF-8 bytes before `native.send`; oversized requests answer `-32602` without calling `native.send`.
- Default control-plane timeout is 45 s; `http.request` / `http.chunk` use 120 s. Timeouts answer `-32000` (`Gateway RPC timeout for <method>`); native JSON-RPC errors keep their `code` / `message` / `data`; `native.exited` rejects all pending calls with `-32000` (`Gateway exited (<outcome>)`) and updates status/views/badge.
- `settings.changed` for `loopbackKey` / `gatewayOrigin` (and turning `autoSyncProvider` on) retries the silent provider sync; `loopbackKey` changes also emit the page's `host.settings` event with the secret masked.

## Kettu page adaptation (0.3.0, Tier 3 native host)

- The console is a sandboxed Kettu custom view (`sandbox="allow-scripts"`, strict CSP, no downloads, no page clipboard, no native folder picker). Copy buttons use the Kettu host clipboard (`kettu.openExternal` with `mode:"copy"` -> `system.clipboard.write`).
- **Tier 3 native host bridge (0.3.0)**: the Go gateway binary now answers native host methods over the same stdin/stdout JSON-RPC line protocol. Tier 2 forwards `kettu.chooseFolder` / `kettu.saveDialog` / `kettu.openDialog` / `kettu.saveFile` / `kettu.readFile` / `kettu.openPath` / `kettu.lan` / `kettu.capabilities` (and `bridge.*` / bare aliases) to `bridge.*`. Dialog calls use a 5-minute + slack timeout (`NATIVE_DIALOG_TIMEOUT_MS = 310000`); a `{"jsonrpc":"2.0","method":"cancel","params":{"id":"<request id>"}}` notification cancels a pending request. The native program lifecycle is hardened: a `native.send` that fails because the program ended between Tier 2's start check and the send re-starts the program once and retries the call; a program Kettu keeps down answers `-32000` and nothing more is sent.
- **Restored / improved capabilities** (each falls back to the 0.2.8 route on a host without the native bridge):
  - Plugins page `.pm-browse` "choose a local folder" button is shown again: `POST /api/plugins/choose` is answered by the bridge's context-bound native picker (Windows Shell IFileOpenDialog, osascript on macOS, zenity/kdialog on Linux); the path goes into the install field. Cancelling leaves the field as typed.
  - Gateway page shows the real LAN interfaces: `bridge.lan` lists the host name, up non-loopback interfaces with their IPv4, and the usable LAN addresses (same filter as Magpie's `/api/providers`: private/shared/static-public first, proxy TUNs and container/VM host-only bridges left out) with `http://<ip>:<port>` and kind (`local`/`internet`). A "本机局域网地址" row appears under the embedded LAN settings even while LAN sharing is off (the gateway's `lanUrls` only lists addresses while sharing is on); `gateway.status` also carries the same `network` block.
  - Native "Save as": masking words export (`Save as a file`), usage requests CSV export, and request-archive download ask the system save dialog (`bridge.saveDialog`) and write to the chosen path (`bridge.saveFile`); cancelling writes nothing. Without the native bridge the gateway's Downloads export paths remain as the fallback.
  - Native "Open file": masking words import (`Choose a file…`) reads the chosen file through `bridge.openDialog` + `bridge.readFile`; otherwise a plain `<input type=file>` fallback is used.
  - `bridge.capabilities` reports `{tier:3, platform, folderPicker, saveDialog, openFileDialog, saveFile, readFile, revealPath, lanInfo, dialogs}` so the page can show or hide native buttons per host.
- Tier 2 handles `ui.message` asynchronously and returns at once. Kettu's `PluginFrames.say()` serializes a page's messages and waits for the listener promise, so one slow gateway call (plugin catalogue/GitHub/market) must never hold up masking or other buttons.
- All dead Settings entries are gone: Routing/Usage Settings buttons are removed from markup, built-in plugin rows link only to real pages, Gateway's dead "Port, allowed addresses and model ids › Settings › Network and sharing" row is deleted (the real controls stay embedded), and Masking's "Settings › Privacy & Security" links (card header, off/none cards, rules button, request detail, context text) are removed or point at the embedded Masking settings without Settings breadcrumbs. Gateway's Network and Privacy settings are embedded in the Gateway and Masking pages; the embedded privacy block also carries the Subscription accounts and Sign-in pages rows. The third-party statistics recipient fold on Masking is deleted.
- Gateway has a standing **Key management** section over `/api/caller-keys` (`caller-keys.json`): lists the built-in loopback default key `kettu` plus created gateway keys; create (name/remark, random key, plaintext shown once), explicit Show/Hide, copy through the host clipboard (`/api/copy`), inline rename, enable/disable, rotate, remove/revoke; new keys work for `/v1` auth and persist across restarts.
- Local model lookup defaults off: `kettugw` persists `redactModelOff` for configs that never explicitly enabled it (explicit on/off kept). The Masking toggle starts Off; switching it On POSTs `/api/privacy-model {do:"on"}` and starts the real download flow.
- Gateway shows one LAN sharing switch (the duplicate top card is gone); empty embedded allow/mTLS/HTTPS lists no longer draw border lines; Usage › Overview allowance cards sit in equal-height rows (equal width and height within each row, columns drop on narrow screens) and Usage › Context cards align to equal height.
- The Gateway page's Restart button restarts the process-embedded gateway through `gateway/cmd/kettugw` and keeps it as this process's gateway (`mine:true`, Restart stays available).

## Permissions

| Permission | Purpose |
|---|---|
| `native` | Launch and talk to the local Go gateway binary over JSON-RPC stdio (bridge contract v1); Tier 3 native host methods (local LAN interfaces, native folder/file dialogs, Save as, reading/writing files the user picked) |
| `background` | Start with Kettu and keep gateway status synchronized |
| `providers.read` | Import existing Kettu model providers as sanitized drafts (no secrets) |
| `providers.register` | Register and update the local gateway as a Kettu model provider |
| `network.custom` | Allow `providers.register` to target the user-configured local `gatewayOrigin` |
| `system.open` | Open OAuth sign-in and documentation URLs in the user's browser |
| `system.clipboard` | Copy loopback keys, gateway URLs, and `kettu://provider/import` links |

## Settings

- `gatewayOrigin` (`url`, default `http://127.0.0.1:18425`): Local origin allowed for registering the Kettu provider; Tier 2 checks it against the native `bridge.exportInfo` `provider.baseUrl` before registering.
- `loopbackKey` (`secret`): Internal gateway loopback key. Clicking **Sync Kettu Provider** copies the key reported by `bridge.exportInfo` to the clipboard when the secret is unset or stale; saving it completes the sync.
- `autoSyncProvider` (`boolean`, default `true`): Automatically updates registered Kettu providers (silently, for the protocols synced before, defaulting to `anthropic`) on `event.state`, `settings.changed` and when the setting is turned on.

## Build & Test

```bash
# Bundle plugin/src/* -> plugin/sh.kettu/main.js (dependency-free QuickJS Wasm compatible CJS <= 256 KiB)
node plugin/src/build.mjs

# Run plugin tests (Tier 2 sandbox bridge suite + UI regression tests present on this branch)
npm --prefix plugin test

# Build the native gateway binary as well (current platform; --all for the full compiler matrix)
node scripts/build.mjs
```

On the Go rebuilt branch, `node scripts/build.mjs` runs from the repository root and builds `./cmd/kettugw` (vendored Magpie + in-process Kettu bridge) as `plugin/sh.kettu/bin/kettu-gateway-<platform>-<arch>[.exe]` for the host target; `--all` cross-compiles the raw executables independently of the local manifest (win32-x64, linux-x64/arm64, darwin-x64/arm64). The Tier 2 bundle is produced by `plugin/src/build.mjs`, a small zero-dependency concatenating CommonJS bundler (no esbuild required in this branch).

The development manifest lists only win32-x64. Kettu validates every program, including non-host entries; a Darwin executable needs packaging as an `.app`. Build first to include the private temporary-data gateway in `node --test plugin/test/*.test.mjs`. The real picker test is interactive and requires `KETTU_TEST_REAL_DIALOG=1`; the default Go suite uses a blocking fake for cancellation.

## Known bridge gaps (to align with the Go track)

- Native `http.chunk` answers base64 `data` with **0-based** `seq`; the page expects UTF-8 text chunks and starts at **1-based** `seq`. Tier 2 adapts both, including split multi-byte UTF-8 across chunk boundaries.
- Native chunked `http.request` responses currently carry only `{chunked, transfer, bytes, chunks}` (no `status` / `headers`); the page falls back to status 200 and empty headers. Large non-200 responses would need those fields added in `kettubridge/http.go`.
- Native `bridge.icon` only fetches favicons from a URL (`{url}`); the page asks by Magpie icon name (`{name}`). Tier 2 resolves built-in/stored names through the in-process `http.request` path. `http.request` returns binary responses (non-textual `Content-Type` or non-UTF-8 body, e.g. PNG icons) as `bodyBase64`, and Tier 2 decodes that (or the raw `http.chunk` bytes) into a `data:` URL; SVG/text icons still travel as `body`.
- `bridge.loopbackKey` is not present in the current Go branch (`gateway/internal/kettubridge`); Tier 2 probes it and falls back to `bridge.exportInfo`.
- `bridge.uiState.set` with `value: null` stores JSON `null` in the Go bridge instead of deleting the key; the page treats `null` as absent so behavior matches, but the state document keeps null entries.
- `bridge.migration` returns `{report}` in Go while the page expects `{values}`; Tier 2 maps the shape and passes the report through. Data migration UX is left to the separate legacyimport track.
- 0.3.0 native host methods (`bridge.lan`, `bridge.chooseFolder`, `bridge.saveDialog`, `bridge.openDialog`, `bridge.saveFile`, `bridge.readFile`, `bridge.openPath`, `bridge.capabilities`) answer `-32601` on an older gateway; Tier 2 forwards them unchanged and the page falls back to its pre-0.3.0 paths. `bridge.chooseFolder`/`bridge.saveDialog`/`bridge.openDialog` can wait up to 5 minutes (cancel with a `cancel` notification naming the request id); a second concurrent dialog answers `-32001`.
- Windows reports `windows-shell` without launching anything. On explicit request the gateway uses in-process `IFileOpenDialog` / `IFileSaveDialog` (no script host). The existing fallback remains available if the dialog cannot be shown. Non-chunked file messages must fit the 1 MB JSON budget, including encoding and envelope.

## Credits / 参考与致谢

Kettu Gateway 的设计与实现借鉴了以下开源项目、文档与视觉标识，在此致谢：

| 项目 / 资源 | 协议 | 借鉴与参考内容 |
| --- | --- | --- |
| [yetone/magpie](https://github.com/yetone/magpie) | MIT | 路由组策略（智能 / 顺序 / 轮换 / 权重 / 速度优先、失败冷却与故障转移、多账号池）、网关架构；Go 底座在 `upstream/magpie` 原样 vendor（MIT）并以 thin entry + in-process bridge 重建；控制台七页 UI 移植自其前端资源 |
| [usemagpie.ai 文档](https://usemagpie.ai/docs/zh/start) | — | 路由组与网关交互设计参考 |
| [KettuAI/Kettu](https://github.com/KettuAI/Kettu) | AGPL-3.0（插件接口包 `@kettuai/plugin-api` 为 MIT） | 宿主插件 API 规范与 `plugin-api` 类型 / 测试框架 |
| [Kettu 品牌狐狸标识](https://www.kettu.sh/brand/fox.svg) 与 Claude 风格光芒可视化 | — | 新 Logo 设计灵感；Kettu 标识归 Kettu 项目所有 |
| 各上游模型与厂商 | — | 各上游模型的名称与标识归各自厂商所有；本项目为社区独立实现，不代表任何厂商官方产品 |

### 开源协议引用

- **本项目**：**MIT License**，`plugin/LICENSE`（与仓库根目录 `LICENSE` 一致）保留本项目版权行（`Copyright (c) 2026 FJCPC-EDU and Kettu Gateway contributors`）与上游版权行（`Copyright (c) 2026 yetone`）；`plugin/plugin.json` 与 `plugin/package.json` 声明为 MIT License。
- **yetone/magpie**：MIT License，Copyright (c) 2026 yetone。Go 底座在 `upstream/magpie/` 中逐字节 vendor 自上游 commit `4a359a7a`（来源与变更见 `upstream/README.md`），控制台七页 UI 移植自其前端资源；上游版权声明与 MIT 许可全文保留在 `plugin/LICENSE`，第三方组件声明（含 moejs 编译进二进制的 Unicode CLDR / UCD / ICU / V8 声明及上游树内 `third_party/` 等组件许可）汇总在随插件分发的 `plugin/THIRD_PARTY_NOTICES`。
- **KettuAI/Kettu**：Kettu 宿主以 AGPL-3.0 许可；`packages/plugin-api/` 是从 Kettu 安装包提取的 `@kettuai/plugin-api` 1.0.0，其 `package.json` 与 `packages/plugin-api/LICENSE` 声明为 MIT License。使用本项目插件即表示你同时遵守 Kettu 的许可条款。
- **商标与标识**：Kettu 名称与狐狸标识归 Kettu 项目所有；OpenAI、Anthropic、Google Gemini、GitHub Copilot、Claude、DeepSeek、Moonshot、Zhipu、Qwen、OpenRouter 等名称与标识归各自权利人所有，仅用于标识对应的上游服务。

---

Feedback & issues: [github.com/FJCPC-EDU/kettu-gateway/issues](https://github.com/FJCPC-EDU/kettu-gateway/issues)
