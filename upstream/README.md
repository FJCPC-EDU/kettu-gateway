# Pinned upstream: yetone/magpie

`upstream/magpie/` is the unmodified Magpie Git submodule used to build the Kettu Gateway core.

| Field | Value |
|---|---|
| Source | <https://github.com/yetone/magpie> |
| Commit | `4a359a7a6e7172ebfb11b539c80377bd4b443ba8` (short `4a359a7a`) |
| Originally pinned on | 2026-12-25 |
| License | MIT — see [`magpie/LICENSE`](magpie/LICENSE) |
| Third-party notices | [`magpie/THIRD_PARTY_NOTICES`](magpie/THIRD_PARTY_NOTICES) |

The superproject stores only a mode `160000` gitlink to this exact commit.
Initialize it before generating the console or compiling the gateway:

```sh
git -c core.longpaths=true submodule update --init --recursive
git -C upstream/magpie rev-parse HEAD
npm ci --prefix plugin
node scripts/ui-port.mjs upstream/magpie
node scripts/build.mjs
```

For a fresh checkout use `git -c core.longpaths=true clone --recurse-submodules https://github.com/FJCPC-EDU/kettu-gateway.git`.
The source and its own licenses remain in the upstream repository. This project
also retains `LICENSE`, `plugin/LICENSE` and `plugin/THIRD_PARTY_NOTICES`.

## Rules

- **Do not edit files under `upstream/magpie/`.** Data-directory redirection,
  the thin entry point and the in-process bridge live in `gateway/` instead.
- Keep `upstream/magpie/go.mod`'s module path `github.com/yetone/magpie`:
  upstream's `internal/` packages must be importable from the nested
  `github.com/yetone/magpie/gateway` module.
- `gateway/go.mod` requires `github.com/yetone/magpie v0.0.0` and replaces it
  with `../upstream/magpie`. Build from `gateway/`; it resolves the initialized
  submodule by relative path. Other Go dependencies may require a network.
- Built-in Magpie plugins (routing groups, redact, usage, tools, …) are
  registered by importing `_ "github.com/yetone/magpie/plugins/all"` in
  `gateway/cmd/kettugw`. Without that import `provider.Catalog()` has no user
  routing groups.

## Build tags

`gateway/cmd/kettugw` is built with:

```
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -tags nogui,grpcnotrace -ldflags="-s -w -X main.Version=<version>" \
  -o ../plugin/sh.kettu/bin/kettu-gateway-win32-x64.exe ./cmd/kettugw
```

- `nogui` — compile the headless core without Wails/GUI native windows;
  the bridge mounts `gui.Handler` in process.
- `grpcnotrace` — upstream Makefile's `LEAN` tag; drops gRPC request tracing
  that Magpie never serves (~10 MB smaller binary).
- Not used: `production`, `comlauncher`, `packedassets`, `conptypair`. The
  desktop app's asset packing (`packedassets`) and window/launcher features
  are not part of the Kettu plugin's headless process.

The full build (including bundling the Tier 2 `plugin/sh.kettu/main.js`) is
driven by `node scripts/build.mjs` from the repository root.

## Updating the gitlink

1. Check out a reviewed upstream commit in `upstream/magpie` and stage
   the gitlink. Recheck `LICENSE` and `THIRD_PARTY_NOTICES`.
2. Update this file, `ui/port.config.mjs` and the plugin notices.
3. From `gateway/`, run `go mod tidy` with `GOFLAGS=-tags=nogui` and
   `GOPROXY` reachable, then rebuild and run tests:
   `go test -tags nogui ./...` in `gateway/`, and the upstream package tests
   listed in the delivery report (`provider`, `routes`, `gateway`, `usage`,
   `redact`, `masking`, `plugin`, `pluginrt`).
