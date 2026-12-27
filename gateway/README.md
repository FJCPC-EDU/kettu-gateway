# Kettu Gateway Go core (pinned Magpie submodule + thin entry + in-process bridge)

This directory is a nested Go module (`github.com/yetone/magpie/gateway`) that
builds one binary, `kettu-gateway-win32-x64.exe`, used as Kettu plugin
`sh.kettu`'s native gateway. The gateway engine is the pinned Magpie submodule at `../upstream/magpie` (`yetone/magpie` @ `4a359a7a`); the old
standalone Go gateway (`auth/config/oauth/obs/protocol/proxy/router/rpc/types/upstream`
and `cmd/gateway`) has been removed.

## Layout

```
gateway/
  cmd/kettugw/main.go        thin entry: --data / KETTU_GATEWAY_DATA, data-dir redirect,
                             seeds port 18425, starts Magpie, mounts gui.Handler in-process,
                             serves the JSON-RPC bridge on stdin/stdout, clean shutdown
  internal/kettubridge/
    bridge.go                bridge state, New/Serve glue, gateway status, state fingerprint
    rpc.go                   line-delimited JSON-RPC 2.0 loop (4 MiB frame limit, 32 concurrent)
    http.go                  http.request / http.chunk via in-process gui.Handler
    export.go                bridge.exportInfo (Kettu provider registration + loopback key)
    events.go                event emitter (<=10/s, coalesced) + usage/file watchers
    uistate.go               bridge.uiState.get/set (<data>/ui-state.json, <=256 KiB)
    icon.go                  bridge.icon favicon fetch + LRU cache (<=512 KiB data URL)
    migration.go             bridge.migration from old <data>/config.json
    windows.go               minimal gui.Windows implementation (no desktop window);
                             ChooseFolder opens the system folder picker (0.3.0)
    native.go                Tier 3 native host methods (0.3.0): bridge.lan,
                             bridge.capabilities, bridge.chooseFolder,
                             bridge.saveDialog, bridge.openDialog,
                             bridge.saveFile, bridge.readFile, bridge.openPath
    choosefolder_windows.go  Windows Shell COM (IFileOpenDialog/IFileSaveDialog)
    choosefolder.go          macOS osascript, Linux zenity/kdialog
```

The module path of `gateway/` is `github.com/yetone/magpie/gateway` and its
`go.mod` has:

```
require github.com/yetone/magpie v0.0.0
replace github.com/yetone/magpie => ../upstream/magpie
```

That module path and the `_ "github.com/yetone/magpie/plugins/all"` import in
`cmd/kettugw` are required: Magpie's built-in plugins (routing `groups`, redact,
usage, tools, …) and `internal/` packages only resolve under that path.

## Build

From the repository root:

```
node scripts/build.mjs
```

which bundles `plugin/sh.kettu/main.js` and runs, from `gateway/` (host target
shown; `node scripts/build.mjs --all` cross-compiles the five raw binaries):

```
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -tags nogui,grpcnotrace \
  -ldflags="-s -w -X main.Version=<plugin.json version>" \
  -o plugin/sh.kettu/bin/kettu-gateway-win32-x64.exe ./cmd/kettugw
```

The local development manifest declares only win32-x64. The build matrix also
includes linux-x64/arm64 and darwin-x64/arm64. Cross-compiling does not edit the
manifest or package a Mac app; Kettu requires a .app even for a non-host Darwin
entry. The Windows dialogs reuse go-ole and x/sys/windows with CGO_ENABLED=0.

The root build supplies a temporary Go overlay for the pinned provider store:
background model-list commits and group pinning share the provider transaction,
without editing `upstream/magpie/`. The overlay and its synthetic regression are
created under the system temp directory and removed after each target build.

See `../upstream/README.md` for what the build tags mean. The binary is a
console process (not `-H windowsgui`) because the Kettu host talks JSON-RPC
over its stdin/stdout; stderr carries logs only.

Tests and vet from `gateway/`:

```
go vet -tags nogui ./...
gofmt -l .
go test -tags nogui -count=1 ./...            # kettubridge unit tests; uses loopback ports 19425+
```

## Runtime and data directory

`kettugw --data <dir>` (or `KETTU_GATEWAY_DATA`) is the plugin's data
directory. Before anything reads Magpie settings the process sets
`XDG_CONFIG_HOME=<dir>`, `XDG_CACHE_HOME=<dir>`, `XDG_STATE_HOME=<dir>`, so
Magpie writes inside it (no upstream file is modified):

```
<data>/magpie/settings.json     Magpie settings (port, LAN, model aliases)
<data>/magpie/providers.json    Magpie providers (API keys, accounts, models)
<data>/magpie/models.json       Magpie model catalog overrides
<data>/magpie/gateway.json      Magpie gateway state
<data>/cache/                   Magpie cache
<data>/internal.key             loopback key sk-kgw-<32 chars>, persisted on first use
<data>/ui-state.json            bridge.uiState document + updatedAt
<data>/migration-report.json    last bridge.migration report
<data>/config.json              legacy gateway config read by bridge.migration (left in place)
```

- Default port remains **18425**; settings are seeded with it only when no
  port was chosen yet. `MAGPIE_ADDR` disables the seeding.
- Loopback requests without a key are allowed (Magpie's loopback exemption),
  the same as Magpie itself.
- The gateway listens on `127.0.0.1` by default; LAN exposure is Magpie's own
  `lan` setting (not migrated from the old config).

## Bridge contract v1

Wire format is the existing line-delimited JSON-RPC 2.0 frame (`\n`, one JSON
object per line on stdout; logs on stderr). Error codes match the old
contract: `-32700` parse, `-32600` invalid request, `-32601` method not found,
`-32602` invalid params (`data.field`), `-32000` internal, `-32001` conflict,
`-32002` not found. A request without an `id` is a notification (runs, no
response). Input lines over 4 MiB get a parse error. Kettu messages in either direction
are budgeted at 1,000,000 serialized UTF-8 bytes. Oversized non-chunked replies
(including encoded file reads) become a small -32000 error with the request id;
oversized notifications are omitted with a content-free warning.

### Methods

| Method | Params | Result |
|---|---|---|
| `http.request` | `{method, path, query?, body?, headers?}` | `{status, statusText?, headers, body}`; above 700 KiB the same status and headers accompany `{chunked:true, transfer, bytes, chunks}` |
| `http.chunk` | `{transfer, seq}` (seq 0-based) | `{transfer, seq, data, last, chunks, bytes}`; `data` is base64 of <=384 KiB raw (= <=512 KiB base64) |
| `bridge.exportInfo` (alias `kettu.exportInfo`) | `{protocol?}` (`anthropic` default, `chat`, `responses`, `gemini`) | `{provider, loopbackKey, importLinks, lanUrls}` |
| `bridge.uiState.get` | `{}` or `{key}` | `{state, updatedAt, bytes}` or `{key, value, updatedAt}` |
| `bridge.uiState.set` | `{state}` or `{key, value}` | `{ok, bytes, updatedAt}` |
| `bridge.icon` | `{url}` | `{ok, dataUrl, sourceUrl?, detail?}` |
| `bridge.migration` | `{force?:boolean}` | `{report, skipped?}`; completed or interrupted legacy imports are not replayed unless forced; parse failures before live writes can retry |
| `bridge.saveWords` | `{text, defaultName?, title?, defaultDir?}` | One native Save As call. The destination never comes from the page. Cancellation or a destination change prevents replacement. |
| `bridge.saveExport` | `{route, query?, defaultName?, title?}` | Native Save As, then GET `/api/archive/file` or `/api/usage/requests.csv` only. Returns `{ok, path, bytes}` or `{canceled:true, path:""}`. Validate before replacing the confirmed destination. |
| `gateway.status` | `{}` | current state snapshot `{running, version, startedAt, port, baseUrl, lanEnabled, listenHost, lanAddresses, lanUrls, modelCount, models, uptimeSec, network}` (0.3.0: `network` carries the same block as `bridge.lan`) |
| `bridge.lan` | `{}` | `{hostname, interfaces:[{name, addresses}], addresses:[{address, url, kind, interface}], primary, primaryUrl, gatewayPort, lanEnabled}` — every up non-loopback interface and the usable LAN IPv4 addresses on the current gateway port (same filter as Magpie's `gateway.LANHosts`: private first, shared/Tailscale next, static public last; proxy TUNs and container/VM host-only bridges left out), regardless of LAN sharing |
| `bridge.capabilities` | `{}` | `{tier:3, version, platform, folderPicker, saveDialog, openFileDialog, saveFile, readFile, revealPath, lanInfo, dialogs:[...]}` — what native host features this build and computer have |
| `bridge.chooseFolder` | `{title?, defaultPath?}` | `{path, canceled}` — system folder picker (Windows: IFileOpenDialog with FOS_PICKFOLDERS, macOS: osascript, Linux: zenity/kdialog). `""` + `canceled:true` when the user cancels (or the caller cancels); `-32000` when no picker is available; `-32001` when another dialog is open; capped at 5 minutes |
| `bridge.saveDialog` | `{title?, defaultName?, defaultDir?}` | `{path, canceled}` — system "Save as" dialog (Windows: SaveFileDialog). Defaults are passed to the dialog through the environment, never interpolated into a script. `defaultName` must be a file name, not a path (`-32602`) |
| `bridge.openDialog` | `{title?, defaultDir?}` | `{path, canceled}` — system "Open file" dialog (Windows: OpenFileDialog) |
| `bridge.saveFile` | `{path, text \| base64, overwrite?}` | `{ok, path, bytes, overwritten}` — writes the content to the absolute file path the user chose. The parent folder must exist (`-32002`); an existing file is refused without `overwrite:true` (`-32001`); content ≤ 24 MiB; both `text` and `base64` or neither is `-32602` |
| `bridge.readFile` | `{path, as?: "text"\|"base64"}` | `{ok, path, bytes, text? \| base64?}` — reads an absolute file path (≤ 8 MiB; a missing file `-32002`, a folder or relative path `-32602`). UTF-8 files default to text |
| `bridge.openPath` | `{path, mode?: "reveal"\|"open"}` | `{ok, path, mode}` — reveals an existing file/folder in the system file manager; a missing path `-32002` |

### Request cancellation and native dialogs (0.3.0)

A request with a JSON-RPC `id` can be cancelled mid-flight by a notification:

```json
{"jsonrpc":"2.0","method":"cancel","params":{"id":"<the request id>"}}
```

The request's context is cancelled; `bridge.chooseFolder` / `bridge.saveDialog` / `bridge.openDialog` close their dialog and answer `{path:"", canceled:true}`, and the same applies to `POST /api/plugins/choose` (answered by the bridge directly with the request's context, `{dir}` shape as the vendored route). The `cancel` notification itself has no response. Only one system dialog runs at a time (`-32001` conflict for a second one). Windows reports `windows-shell` without invoking COM. An explicit picker request creates the Shell dialog on a locked STA thread. Its modal loop handles cancellation via IFileDialog::Close; names and paths are UTF-16 and Save As requests overwrite confirmation. No script interpreter is involved. The default tests never show a picker: TestServePickerCancellation injects a fake and exercises the HTTP route over stdio. Set KETTU_TEST_REAL_DIALOG=1 only for the interactive Node integration test.

Details worth knowing when wiring the Tier 2 script:

- **http.request** runs in process against `gui.Handler` (no loopback socket
  for the panel API): `httptest.NewRequest` + recording `ResponseWriter`, with
  `Origin: http://127.0.0.1:<port>`, `Referer`, `Sec-Fetch-Site: same-origin`,
  `Sec-Fetch-Mode: cors`, `Sec-Fetch-Dest: empty` so Magpie's `apiFramed` guard
  accepts it. `path` must be an absolute path starting with `/` (no scheme, no
  CR/LF/NUL); `query` may be a query string or an object (string or string
  array values); `body` as a JSON string is sent verbatim, any other JSON
  value is sent as compact JSON. `headers` is optional.
- **Response headers** are a single `map[string]string` with lowercase keys;
  repeated header values are joined with `", "`.
- **Errors vs HTTP status**: any HTTP status (404/500/…) is a successful RPC
  result whose `status` is that code. RPC errors are reserved for invalid
  params/impossible requests, handler panics (`-32000`), a response over
  64 MiB (`-32000`), etc. The HTTP request timeout is 10 minutes.
- **Chunk transfers** expire after 10 minutes even when idle. At most 32 transfers
  and 128 MiB of backing storage are kept (oldest evicted). For the body,
  request `http.chunk` until `last` is true.
- **exportInfo**: `provider` is `{id:"kettu-gateway-<protocol>", name:"Kettu
  Gateway", protocol, baseUrl, models, keySetting:"loopbackKey", auth:"bearer"}`
  where `baseUrl` is the gateway root `http://127.0.0.1:<port>` (no `/v1`).
  Models are ordered routing groups (`group/<id>`), then auto/grouped entries,
  then `provider/model`, deduplicated by id and capped at 500. Each model is
  `{id, name?, contextWindow?, maxOutputTokens?, reasoning?}`. `importLinks` is
  a map protocol -> `kettu://provider/import?name=…&auth=bearer&<proto>=…&models=…&data=<base64url JSON>`
  deep link carrying the registration payload; `lanUrls` is populated only
  when Magpie's LAN setting is on.
- **uiState** is one JSON document <=256 KiB in memory; `key` mode merges top
  level keys of the object. Writes are atomic (temp file + rename).
- **icon** fetches `<url>/favicon.ico` (then `favicon.png`, `/favicon.svg`,
  HTML `<link rel="icon">`, root-domain fallback), accepts `data:image/`
  input, rejects non-images and results over 512 KiB, caches up to 128 URLs
  (16 MB LRU).

### Events

Events are JSON-RPC notifications with no `id`:

```json
{"jsonrpc":"2.0","method":"event.state","params":{...GatewayState...}}
{"jsonrpc":"2.0","method":"event.usage","params":{"at":1798210950367,"record":{...usage.Record...}}}
{"jsonrpc":"2.0","method":"event.plugin.install","params":{"at":...,"count":2,"plugins":[{"spec":"...","package":"...","off":false}]}}
{"jsonrpc":"2.0","method":"event.migration.done","params":{...MigrationReport...}}
```

The Tier 2 script wraps them for the page as
`{type:"event", event:"<name>", data:<params>}` (the same event envelope as
the old `gateway.state` page message).

- The initial `event.state` is emitted synchronously when the bridge starts.
- Later `event.state` notifications fire only when the snapshot changes
  (port, settings/providers/plugins files, exposed model list); `uptimeSec`
  is excluded from the change check.
- `event.usage` observes Magpie's usage ledger; `event.plugin.install` watches
  Magpie's plugin list files; `event.migration.done` fires once per migration.
- Coalescing/rate: pending events are keyed by name (newer replaces older)
  and one event is flushed per 100 ms slot, so total emissions never exceed
  10/s. Priority in a slot: `migration.done`, `plugin.install`, `state`,
  `usage`.

### Migration (`bridge.migration`)

Reads the old gateway's `<data>/config.json` (schema in
`../docs/contracts/config-schema.json`) and maps it into Magpie's own stores
(`provider.Save` / `provider.SaveGroup`, `settings.Save`):

- `authType: "api_key"` upstreams -> Magpie provider with slug id; API key and
  enabled accounts become Magpie keys (accounts not migrated are counted);
  `protocols.chat/responses/anthropic/gemini` -> provider endpoints (Magpie
  normalizes Anthropic to the root URL); `extraHeaders` -> headers,
  `extraBody`, `passHeaders`, `replyHeaders`, `authHeader`, `userAgent`/
  `passUserAgent`, `maxConcurrency`, `maxRPM`, first-token/rest limits ->
  corresponding Magpie fields; models are written as provider models
  (`listOff: true`, contexts from `contextWindow`); model `alias` becomes
  `settings.ModelNames` (`<provider>/<model>` -> alias).
- Non-API-key upstreams (OAuth subscriptions) are skipped with a reason in
  `items` and a count in `counts.upstreamsSkipped`.
- Routing groups are migrated as Magpie routing groups (`order`, `weight`,
  `rotate`, `fast`, `smart`/`usage`, `pace`, `free`, `cheap`, `drain`,
  `pace-drain`, `expiring`, `free-cheap`, `fit`, `manual` map as applicable);
  member targets are rewritten (`group/<id>`, `auto/<model>`,
  `<provider>/<model>`), `weights`, `off`, `first`, `pick`, `affinity`/sticky
  slot mapping. Member rules are not migrated; `gatewayKeys` are stored only
  as SHA-256 hashes and cannot be migrated (counted in `keysSkipped`); LAN is
  not migrated. These show up in `warnings`.
- Port: the old `server.port` (1024..65535) is written to
  `magpie/settings.json`; otherwise the existing Magpie port is kept, else
  18425. The settings watcher reloads asynchronously. `port.hotReload` is an
  immediate observation; use `gateway.status` for the current local listener.
- A successful import leaves `config.json` untouched and prevents automatic replay. Failed imports can retry. No legacy file means no repeated writes. The report
  is persisted to `<data>/migration-report.json` and emitted as
  `event.migration.done`.

### Protocol routes

Magpie already serves all four protocols on the root base URL:

- Anthropic: `POST /v1/messages` (also `?beta=true`, count_tokens)
- OpenAI Chat: `POST /v1/chat/completions` and the root alias `/chat/completions`
- OpenAI Responses: `POST /v1/responses` and the root alias `/responses`
- Gemini: `POST /v1beta/models/<provider>/<model>:generateContent` (and stream/countTokens), `GET /v1beta/models`

The old gateway's `baseUrl` (`http://127.0.0.1:18425/v1`) is replaced by the
gateway root `http://127.0.0.1:18425`; Anthropic clients append `/v1/messages`
and Gemini clients append `/v1beta/...` themselves. `/chat/completions` and
`/responses` at the root exist upstream and need no extra route.

## Differences from the pre-rebuild gateway control plane

The old `gateway.*` / `upstreams.*` / `groups.*` / `keys.*` / `logs.*` /
`stats.*` / `oauth.*` RPC methods are gone. The plugin UI now reads and
mutates Magpie through the in-process HTTP API (`http.request` →
`/api/state`, `/api/...`) and the CLI/API Magpie exposes; the bridge adds only
the Kettu-specific surface above. `http.request` carries no user headers into
the handler except an optional `headers` map; auth for the in-process API is
the loopback origin headers described above.

`bridge.exportInfo` keeps the old `kettu.exportInfo` result shape (same field
names and ordering) so Tier 2's `providers.register` call does not change.
