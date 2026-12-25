# Vendored upstream: yetone/magpie

`upstream/magpie/` is a pristine, unmodified copy of the upstream Magpie
source tree used to build the Kettu Gateway core.

| Field | Value |
|---|---|
| Source | <https://github.com/yetone/magpie> |
| Commit | `4a359a7a6e7172ebfb11b539c80377bd4b443ba8` (short `4a359a7a`) |
| Vendored on | 2026-12-25 |
| License | MIT — see [`magpie/LICENSE`](magpie/LICENSE) |
| Third-party notices | [`magpie/THIRD_PARTY_NOTICES`](magpie/THIRD_PARTY_NOTICES) |

Every file was verified byte-for-byte against the upstream tree manifest
(git blob SHA-1) at that commit. There is no `.git` directory inside
`upstream/magpie/`.

## Rules

- **Do not edit files under `upstream/magpie/`.** Data-directory redirection,
  the thin entry point and the in-process bridge live in `gateway/` instead.
- Keep `upstream/magpie/go.mod`'s module path `github.com/yetone/magpie`:
  upstream's `internal/` packages must be importable from the nested
  `github.com/yetone/magpie/gateway` module.
- `gateway/go.mod` requires `github.com/yetone/magpie v0.0.0` and replaces it
  with `../upstream/magpie`. Build from `gateway/`; it resolves the vendored
  tree by relative path and needs no network.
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

## Updating the vendored tree

1. Replace `upstream/magpie/` with the new upstream tree (keep `LICENSE` and
   `THIRD_PARTY_NOTICES`).
2. Update the commit in this file.
3. From `gateway/`, run `go mod tidy` with `GOFLAGS=-tags=nogui` and
   `GOPROXY` reachable, then rebuild and run tests:
   `go test -tags nogui ./...` in `gateway/`, and the upstream package tests
   listed in the delivery report (`provider`, `routes`, `gateway`, `usage`,
   `redact`, `masking`, `plugin`, `pluginrt`).
