<div align="center">

<p><img src="./assets/icon.png" width="96" alt="Kettu 网关"></p>

# Kettu Gateway Plugin

**Local multi-provider AI model gateway and protocol-converting router plugin for Kettu.**  
把多模型供应商登录、路由组编排与局域网 `/v1` 共享网关带进 Kettu。

<p>
  <img src="https://img.shields.io/badge/version-0.2.2-ff7b29?style=flat-square&labelColor=27272a" alt="version 0.2.2">
  <img src="https://img.shields.io/badge/license-MIT-52525b?style=flat-square&labelColor=27272a" alt="MIT License">
  <img src="https://img.shields.io/badge/Kettu-Tier%203%20native%20%2B%20Tier%202%20plugin-52525b?style=flat-square&labelColor=27272a" alt="Kettu Tier 3 native + Tier 2 plugin">
</p>

</div>

## Architecture

- **Sidebar Entry (`sidebar.page` -> `console`)**: Dedicated left-sidebar entry (`./sh.kettu/sidebar-icon.svg`) opening the full Kettu Gateway workspace, while also remaining accessible from the session side pane (`pane: true`).
- **Tier 1 UI (`./sh.kettu/ui/index.html`)**: Custom management panel rendered by Kettu (communicates solely via `kettu.postMessage` / `kettu.onMessage`). Uses a persistent shell with regional incremental updates: catalog search filters cached tiles in place (IME-safe, input never rebuilt) and live logs append rows incrementally.
- **Tier 2 Control Plane (`./sh.kettu/main.js`)**: QuickJS Wasm sandbox script built from `plugin/src/*`. Manages the native Go gateway process, bridges JSON-RPC 2.0 over stdin/stdout (including `upstreams.fetchIcon`), updates the sidebar badge on runtime status changes, handles Kettu host APIs (`providers.*`, `settings.*`, `system.*`), and serves declarative fallback/status views and Search actions.
- **Native Gateway (`./sh.kettu/bin/kettu-gateway-*`)**: Go standard-library HTTP gateway + JSON-RPC control plane running on `127.0.0.1` (optional LAN binding on `0.0.0.0:18425`, hot-switchable).

```mermaid
flowchart LR
    UI["Tier 1 页面<br/>ui/index.html"] -->|"kettu.postMessage"| T2["Tier 2 main.js<br/>QuickJS 沙箱"]
    T2 -->|"native.send / native.message<br/>JSON-RPC 2.0 每行一帧"| GW["Go 网关<br/>kettu-gateway-win32-x64.exe"]
    T2 -->|"providers.* · settings.* · system.*"| Host["Kettu 宿主"]
    GW -->|"HTTP 数据面 /v1/*<br/>/v1/messages · /chat/completions<br/>/responses · /v1beta/models"| Clients["本机与局域网客户端"]
    GW -->|"路由组 · 故障转移 · 账号池"| Up["上游供应商<br/>API Key 与 OAuth 订阅"]
```

Full protocol contract: [`docs/contracts/rpc-protocol.md`](../docs/contracts/rpc-protocol.md) and [`docs/contracts/config-schema.json`](../docs/contracts/config-schema.json). Root overview: [`README.md`](../README.md).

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

# Run plugin tests (Tier 2 sandbox + Tier 1 incremental rendering regression)
npm --prefix plugin test

# Build the Go gateway binary as well (current platform; --all for declared targets)
node scripts/build.mjs
```

## Credits / 参考与致谢

Kettu Gateway 的设计与实现借鉴了以下开源项目、文档与视觉标识，在此致谢：

| 项目 / 资源 | 协议 | 借鉴与参考内容 |
| --- | --- | --- |
| [yetone/magpie](https://github.com/yetone/magpie) | MIT | 路由组策略（智能 / 顺序 / 轮换 / 权重 / 速度优先、失败冷却与故障转移、多账号池）与网关架构灵感，四协议设计参考 |
| [usemagpie.ai 文档](https://usemagpie.ai/docs/zh/start) | — | 路由组与网关交互设计参考 |
| [KettuAI/Kettu](https://github.com/KettuAI/Kettu) | AGPL-3.0（插件接口包 `@kettuai/plugin-api` 为 MIT） | 宿主插件 API 规范与 `plugin-api` 类型 / 测试框架 |
| [Kettu 品牌狐狸标识](https://www.kettu.sh/brand/fox.svg) 与 Claude 风格光芒可视化 | — | 新 Logo 设计灵感；Kettu 标识归 Kettu 项目所有 |
| 各上游模型与厂商 | — | 各上游模型的名称与标识归各自厂商所有；本项目为社区独立实现，不代表任何厂商官方产品 |

### 开源协议引用

- **本项目**：`plugin/plugin.json` 声明为 **MIT License**（仓库根目录暂无独立 `LICENSE` 文件，如需引用请以该声明为准）。
- **yetone/magpie**：MIT License，Copyright (c) yetone 及其贡献者。本项目参考其路由组策略与网关思路，未复制其源代码。
- **KettuAI/Kettu**：Kettu 宿主以 AGPL-3.0 许可；`packages/plugin-api/` 是从 Kettu 安装包提取的 `@kettuai/plugin-api` 1.0.0，其 `package.json` 与 `packages/plugin-api/LICENSE` 声明为 MIT License。使用本项目插件即表示你同时遵守 Kettu 的许可条款。
- **商标与标识**：Kettu 名称与狐狸标识归 Kettu 项目所有；OpenAI、Anthropic、Google Gemini、GitHub Copilot、Claude、DeepSeek、Moonshot、Zhipu、Qwen、OpenRouter 等名称与标识归各自权利人所有，仅用于标识对应的上游服务。

---

Feedback & issues: [github.com/FJCPC-EDU/kettu-gateway/issues](https://github.com/FJCPC-EDU/kettu-gateway/issues)
