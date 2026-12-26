# Kettu 网关控制台

`plugin/sh.kettu/ui/index.html` 由仓库内 `upstream/magpie`（yetone/magpie，MIT，
`4a359a7a6e7172ebfb11b539c80377bd4b443ba8`）与本目录的适配层构建。七页复用
上游组件、操作与协议，使用网关插件的狐狸标识、Kettu 主题和响应式导航。
修改 `ui/` 或构建期适配后重新生成单文件，不手改产物或上游副本。
页面通过 `kettu.postMessage` 连接 Tier 2，没有直接网络访问、iframe、原生
`localStorage`/`cookie` 访问、`eval`/`new Function` 或外链导航。

## 目录

| 路径 | 作用 |
|---|---|
| `ui/port.config.mjs` | 移植清单：上游 commit、核心脚本/懒模块入口、导航三组七页、排除列表、样式与 runtime 文件、5 MB 上限 |
| `ui/runtime/guard.js` | 导航守卫（最先执行）：`window.__kgNoop`、运行时中和 `Location.reload/replace/assign`、捕获阶段拦截 `a[href]` 点击 |
| `ui/runtime/bridge.js` | 页面运行时：`window.kettu` 桥、`fetch` shim（`http.request` + `http.chunk`）、限流队列、host 事件节流/隐藏页延迟、`localStorage` 内存 shim + uiState 白名单、图标、外链、主题/语言、Trusted Types、mock host 与 golden 夹具；`history.replaceState/pushState` 为纯 no-op |
| `ui/runtime/relocate.js` | 启动与错误态、窄屏菜单和开源许可；把网络和隐私设置搬进 Gateway / Masking 页面（`#kgGatewaySettings` / `#kgMaskSettings`） |
| `ui/runtime/boot.js` | 启动顺序：`bridge.ready()`（uiState 水合）→ `__kgApp()` → `__kgRelocate()` → 导出 `window.*` → `ui/adapt/start.js` |
| `ui/runtime/app-helpers.js` | 注入 `__kgApp`：响应式导航、标题、图标、插件来源、脱敏演示及已移除页面重定向 |
| `ui/adapt/start.js` | 首屏、语言切换、供应商选择器与错误重试、按需展开的用量明细 |
| `ui/adapt/extra-i18n.js` | 所有内置插件词典加载后、`app.js` 首次 `setLocale` 前应用中英界面文案；不扫描用户数据 |
| `ui/theme/kettu.css` | Kettu 宿主色彩、字体、缩放、圆角令牌与插件图标（不引用宿主样式表） |
| `ui/theme/shell.css` | 三种导航布局、控件、七页内容及弹窗的适配样式 |
| `ui/mock/golden.json` | 从真实 `/api` 录制的 golden 响应（Go 网关/宿主未就绪时供 mock host 使用） |
| `scripts/ui-port.mjs` | 构建脚本：读取上游 checkout → 改写/装配/压缩 → 5,000,000 B 门禁 → 写出 `plugin/sh.kettu/ui/index.html` |

## 导航与页面

严格三组七页（上游中文翻译）：**我的模型**［供应商、路由、路由组、网关］、
**观测**［用量、脱敏］、**扩展**［插件］。Agents / Library / Sessions /
Settings 不作为独立页面。

| 页面 | 上游来源 | 迁入的设置块 |
|---|---|---|
| 供应商 `providers` | `app.js` Providers 视图 | — |
| 路由 `routing` | `plugins/routing` | — |
| 路由组 `groups` | `plugins/routing` 路由组视图 | — |
| 网关 `gateway` | `plugins/gateway` | 端口、局域网、允许地址、mTLS/HTTPS、CORS、高级等（原 Settings › 网络）；常驻密钥管理（内置 `kettu` 默认密钥 + `caller-keys` 密钥） |
| 用量 `usage` | `plugins/usage/page.js`（概览 / 请求 / 会话 / 上下文） | — |
| 脱敏 `masking` | `plugins/redact` | 全部脱敏设置（原 Settings › 隐私）；第三方统计接收方块已删除 |
| 插件 `plugins` | `plugins.js`（内置 / 发现 / 已安装） | 内置插件行只链接真实页面（不再有设置链接） |

## 构建

```bash
# 在仓库根目录执行。build.mjs 构建宿主脚本和网关，不生成控制台。
npm --prefix plugin ci
node scripts/ui-port.mjs upstream/magpie
node scripts/build.mjs
node --test plugin/test/*.test.mjs

# 可选：快速预览或调试，调试版本超过 5 MB 时以退出码 3 结束。
node scripts/ui-port.mjs upstream/magpie --out /tmp/kg-out --minify esbuild
node scripts/ui-port.mjs upstream/magpie --out /tmp/kg-out --no-minify
```

构建脚本要求 `<upstream>` 下存在 `internal/gui/assets`。输出
`plugin/sh.kettu/ui/index.html`（单文件：一个 `<style>` + 一个内联
`<script>`，无 `<link>`/`<script src>`/外部字体图片）。文件/目录总大小超过
**5,000,000 B** 时以退出码 `3` 失败（输出仍会写出，便于排查）。正式产物使用
默认的 terser；可用 `--minify esbuild` 加快本地预览。

### 构建期改写摘要

- **单一函数作用域**：上游 28 个 classic script 按原顺序写进
  `window.__kgApp = function () { ... }`，脚本间以 `;\n` 连接；懒模块
  `import("./x.js")` 改写为 `__kgImport("x.js")` → `__kgModDefs` 工厂（保留
  原模块导出名，返回 `__kgExports`）。被排除模块的 `import` 返回 rejected
  promise（上游自带降级）。
- **排除的插件/模块**：`plugins/library`、`plugins/sessions`、`plugins/otel`、
  `plugins/skydive`、`plugins/search`、`pluginpages.js`（会创建 iframe）、
  `mdmath.js`/`mdmermaid.js`（会创建 `<script>`/`<iframe>` 并加载网络引擎）、
  agents-only 懒模块、`tray*.js`。对应顶层函数以 no-op 桩补位（`libWay`
  返回 `[]`）。
- **core 补丁**（`patchCore`）：
  - 导航中和（`rewriteImports`，覆盖 core 脚本与懒模块）：所有
    `location.reload()` / `location.replace(...)` / `location.assign(...)`
    改写成 `window.__kgNoop(...)`（返回 `undefined`）；`window.__kgNoop`
    由最先执行的 `ui/runtime/guard.js` 定义。Kettu 会把插件页的任何导航/
    重载当作越界并停止页面，`history.replaceState`/`pushState` 在
    `bridge.js` 中是纯 no-op（不改 URL、不调用真实方法），导航状态仍存
    uiState（`magpie.lastView` / `magpie.nav`）。
  - `plugins/gateway/client.js`：`prefs` 在 app.js 之前读取时改走
    `window.prefs`（上游是 `#prefs` named property，此处避免 TDZ）。
  - `app.js`：去掉 `NAV_SUBS.library`（`#view-library` 不存在）。
  - `i18n.js`：`translateStatic()` 对首次扫描时既无 `data-tt` 文案又无
    `title` 的元素（如 `#usageReload`，标题由页面稍后写入）记入
    `WeakSet` 永久跳过，避免每次状态刷新把动态标题清空或写回旧时间。
  - `plugins/usage/page.js`：`renderUsageEvery()` 在 `#view-usage` 隐藏时直接
    返回（读取完成晚于离开页面时不再写隐藏页；重新打开时 `open()` 会重绘）。
  - `plugins/redact/settings.js`：`saveWords` 去掉 web Blob 下载。Tier 3（0.3.0）
    先弹原生「另存为」对话框（`__kgNativeSaveAs` → `kettu.saveDialog` +
    `kettu.saveFile`）写到用户选中的路径，取消则不写；宿主没有原生对话框时回退到
    网关 `POST /api/masking/words/export` 写入用户 Downloads。词表导入的
    「Choose a file…」同样先走原生打开对话框（`__kgNativeOpenText` →
    `kettu.openDialog` + `kettu.readFile`），不可用时回退上游隐藏 `<input type=file>`。
  - `plugins/usage/page.js`：`downloadArchive` 与 `#ledExport` 去掉浏览器直链
    下载。Tier 3（0.3.0）先弹原生「另存为」（`__kgNativeSavePath`），
    存档经 `__kgNativeReadArchive`（`GET /api/archive/file` 的原始字节，
    `nativeFileBase64`）写入选中的路径，CSV 经 `__kgNativeReadCsv`
    （`GET /api/usage/requests.csv` 文本）写入；取消不写，没有原生对话框时回退
    网关 `archive/export`、`usage/requests/export` 导出到 Downloads；
    `#usageToSet` 标记直接删除（Settings › Allowances 不存在）。`packUsage`
    改为按行分带（`grid-row` 自动高度、`/ auto / span 1`，`usagePlace` 返回
    列/行带/卡片高度），同一行的额度卡片等高、等宽；`shell.css` 把
    `.subscription-usage.packed` 的 `grid-auto-rows` 恢复为 `auto` 并拉伸卡片，
    拖拽排序 `usageLayout` 按行带计算落点。
  - `plugins/usage/client.js` / `plugins/routing/client.js`：`#usageToSet` /
    `#rtToSet` 的「设置 ›」按钮标记整体删除，避免初始化前闪现死链。
  - `plugins/gateway/client.js`：`gwKeysShown()` 恒为真（密钥管理常驻）；密钥管理
    标题/按钮改为「密钥管理 / 新建密钥」，隐藏旧的「密钥已关闭」说明与账号分组
    按钮；移除重复的顶部局域网卡片渲染；删除 `#gwOwn` 死行（端口、允许地址、
    模型 ID 的真实控件在下方内嵌设置中）；移除「设置 › 网络与共享」「设置 ›
    隐私与安全」等死链，改为页内「脱敏设置」锚点。
  - `plugins/gateway/keys.js`：新增内置 `kettu` 默认密钥行（本机回环标签 +
    复制）、创建后一次性明文面板（`add-key` / `rotate-key` 返回的 `secret`
    仅内存保存）、按需「显示密钥 / 隐藏密钥」（调用 `caller-keys/copy-key`）、
    复制按钮继续走 `/api/copy` 宿主剪贴板；隐藏可选的「自己的密钥」输入。
  - `plugins/redact/page.js`：删除脱敏卡片头、关闭卡片、无记录提示、请求详情等
    处的「设置 › 隐私与安全」按钮/链接；「在设置里看规则」改为「脱敏规则」，
    仍跳转到页内嵌 `#maskActList`/`#maskMasterRow`；请求内容关闭文案去掉
    Settings 面包屑。
  - `i18n.js`（`trimMainI18n` / `trimPluginI18n`）：内嵌词典裁到 zh 后，把旧
    Settings 页面包屑改写为「脱敏设置 / 网关设置 / 模型设置」并删除独立的旧
    标签键，产物不再含 `设置 › 隐私与安全`、`设置 › 网络与共享`。
  - `extra-i18n.js`：路由轨迹、隐藏提示、会话读取关闭等仍在内联英文键里的旧
    Settings 面包屑也改为扁平的「模型设置 / 脱敏设置 / 网关设置」说法，或只
    保留结果（如「已隐藏这一行」），不改调用点。
  - `ctxtext.js`（懒模块）：请求文本缺失说明与按钮改为页内脱敏设置入口。
  - `plugins/routing/sharecard.js`：`hand()` 去掉 `pageshare.js` 分支，保存走
    网关 `POST /api/image` 写 Downloads、复制走宿主剪贴板。
- **app.js 补丁**（`patchAppJs`）：图标改走 `__kgSetIcon` / `__kgMaskSpan`；
  `paintTheme` 在 `system` 时跟随 `window.__kgThemeMode`；去掉
  `modulepreload`；`show()` 先过 `__kgRedirectView`；`openSettingsAt` 打开
  Gateway/Masking；移除 `location.href = SPONSOR_MAIL` 分支；内置插件行
  `featGo` 不再生成任何 Settings 链接（只保留真实页面链接）；供应商编辑器
  「Change in Settings」按钮隐藏；供应商页订阅关闭提示、登录弹窗里的设置
  按钮改为「脱敏设置」并跳转页内嵌行；以及隐藏页面写入防护：
  - `renderProviders` / `renderProvidersLoading`：`#view-providers` 隐藏时
    跳过（注意函数内有同名局部 `const view = $("#view-providers")`，防护
    直接查 DOM 节点）。
  - `loadProvidersNow`：Providers 以外页面只置 `providersBehind = true`。
  - `renderArchive`：仅 `view === "usage"` 时写入。
  - `redrawNoNames` / `redrawSuffix`：跳过位于隐藏 `.view` 内的节点。
  - `markUpstream`：跳过位于隐藏 `.view` 内的行/卡片（Usage 的额度重绘会
    调用它，否则会写隐藏的 Providers 行）。
  - `renderAgents`：`#view-agents` 隐藏（Kettu 已移除 Agents 页）时直接返回。
- **导航外壳**（`buildNavHtml`）：保留 `#nav` 中三组 `.nav-gl` 与七个
  `button[data-view]`（原标记/图标不动），其余项与子导航删去。
- **样式**：上游 `app.css`、`routing.css`、`plugins.css`、`redact.css`、
  `context.css` 去掉 `url(xq_*.jpg)`/`@import`，再附加 `ui/theme/*.css`；
  由 esbuild 压缩 CSS。

## 运行协议 v1（页面 ↔ Tier 2 / Kettu 宿主）

页面通过 `window.kettu` 与宿主通信（无 `window.kettu` 时进入 mock 模式）：

```js
window.kettu = {
  postMessage(msg),          // 页面 → 宿主
  onMessage(cb),             // 宿主 → 页面：cb(msg)
  onTheme(cb), theme,        // 可选：{mode:'dark'|'light', tokens:{'--bg-app':...}}
  onLocale(cb), locale,      // 可选：'zh-CN' / 'en-US' ...
}
```

页面发出的消息只有两种封套，均带唯一 `reqId`：

```json
{ "type": "rpc",    "reqId": "kg-1",  "method": "http.request", "params": { ... } }
{ "type": "bridge", "reqId": "kgb-2", "method": "uiState.get", "params": { ... } }
```

宿主用同 `reqId` 回复：

```json
{ "type": "rpc.result",    "reqId": "kg-1",  "ok": true,  "result": { ... } }
{ "type": "rpc.result",    "reqId": "kg-1",  "ok": false, "error": { "code": -32000, "message": "..." } }
{ "type": "bridge.result", "reqId": "kgb-2", "ok": true,  "result": { ... } }
```

（`rpc.result`/`bridge.result` 按封套类型区分；页面也接受 `{message:{...}}`
包裹。）

### 限流

页面所有出站消息经同一个滑动窗口队列：**任意 1000 ms 内最多 48 条**
（Kettu 硬上限 50/s，留 2 条余量），按 FIFO 排队、不丢弃、不合并
（`stats().dropped` 应始终为 0）。`stats()` 暴露 `sent`（窗口内时间戳）、
`sentTotal`、`queued`、`dropped`、`mockCalls`。

### `http.request` / `http.chunk`

页面的 `fetch('/api/...')` 被 `bridge.js` 接管，`/api/open`、`/api/page-away`
本地处理；`/api/copy` 经 `kettu.openExternal`（`mode:'copy'`）写入宿主剪贴板
（Kettu 沙箱无页面剪贴板权限），成功返回 204、失败 501。其余转为：

```json
{ "type":"rpc", "method":"http.request",
  "params": { "method":"GET", "path":"/api/providers",
              "query": { "last": "1" },            // 可选，对象；重复键为数组
              "body": "...",                        // 可选，字符串
              "headers": { ... } } }                // 可选
```

`result` 为 `{ status, headers, body }`（`body` 字符串）。若响应体超过
**700 KB**（`CHUNK_LIMIT = 700 * 1024`），宿主可返回分片元数据：

```json
{ "status": 200, "headers": { ... },
  "chunked": true, "transfer": "t-123", "bytes": 812345, "chunks": 4 }
```

页面随后以最多 4 个并发 worker 发：

```json
{ "type":"rpc", "method":"http.chunk", "params": { "transfer":"t-123", "seq": 1 } }
```

- `seq` 约定为 **1 起始**（`1..chunks`）；若第一轮任意分片失败，页面会从
  `seq: 0`（`0..chunks-1`）整体重试一次，以兼容 0 起始的实现。
- `http.chunk` 的 `result` 可以是字符串，或 `{data}` / `{body}` / `{chunk}`。
- 页面按 `bytes` 校验 UTF-8 字节数，不一致时 `console.warn`（不丢数据）。
- `http.request` 超时 60 s，`http.chunk` 同样 60 s。
- RPC 失败/超时/错误时，页面的 `fetch` 返回 HTTP `502`（正文为错误消息），
  走上游自己的错误提示；外部绝对 URL（非同源）直接以 `TypeError` 拒绝。
- 请求支持 `AbortSignal`（分片阶段会停止后续请求）。

### `bridge` 方法

| method | params | result |
|---|---|---|
| `uiState.get` | `{}` 或 `{key}` | `{values:{k:v,...}}`（或 `{value}`） |
| `uiState.set` | `{key, value}`（`value:null` 表示删除） | `{saved:true}` |
| `migration` | `{}` | `{values:{...}}`（仅首次启动尽力迁移旧控制台状态） |
| `icon` | `{name}` 或 `{name, mask:true}` | `data:`/`blob:` URL 字符串，或 `{url}`/`{dataUrl}`/`{icon}` |
| `loopbackKey` | `{}` | 回环密钥结构（透传 `__kgBridge.loopbackKey()`） |
| `openExternal` | `{url, mode:'open'\|'copy'}` | `{opened, copied}`（`kettu.openExternal` rpc 失败时的回退） |

`rpc` 方法：

| method | params | result |
|---|---|---|
| `http.request` | 见上 | 见上 |
| `http.chunk` | `{transfer, seq}` | 见上 |
| `kettu.openExternal` | `{url, mode:'open'\|'copy'}` | 任意；页面忽略结果 |
| `kettu.exportInfo` | `{protocol}` | 经 `__kgBridge.exportInfo(protocol)` 调用方使用 |
| `kettu.lan` | `{}` | 本机主机名、上线网卡（名称 + IPv4）、可用局域网 IPv4（带 `http://<ip>:<端口>`、`kind`、所属网卡）；Tier 2 转发到原生 `bridge.lan`（0.3.0） |
| `kettu.capabilities` | `{}` | 原生宿主能力 `{tier:3, platform, folderPicker, saveDialog, openFileDialog, saveFile, readFile, revealPath, lanInfo, dialogs}`；旧网关 `-32601` |
| `kettu.chooseFolder` | `{title?, defaultPath?}` | `{path, canceled}`，原生文件夹选择对话框（由用户点击触发，可取消） |
| `kettu.saveDialog` | `{title?, defaultName?, defaultDir?}` | `{path, canceled}`，原生「另存为」对话框 |
| `kettu.openDialog` | `{title?, defaultDir?}` | `{path, canceled}`，原生「打开文件」对话框 |
| `kettu.saveFile` | `{path, text\|base64, overwrite?}` | `{ok, path, bytes, overwritten}`，只写用户在原生对话框里选中的路径 |
| `kettu.readFile` | `{path, as?}` | `{ok, path, bytes, text?\|base64?}`，读原生打开对话框选中的文件 |
| `kettu.openPath` | `{path, mode?}` | 在系统文件管理器中定位已存在的文件/文件夹 |

以上 `kettu.*`（以及 `bridge.*`/裸名别名）在 Tier 2 转发为原生 `bridge.*`。原生调用不可用（旧网关 `-32601`、宿主无对话框、用户取消或失败）时，页面回退到 0.2.8 的路径（手填路径、网关导出到 Downloads）；原生对话框超时 5 分钟 + 余量（Tier 2 `NATIVE_DIALOG_TIMEOUT_MS = 310000`）。

### Tier 3 原生宿主（0.3.0）

页面通过 `window.__kgBridge` 上的原生辅助函数调用上述 RPC（均由用户点击触发）：

- `__kgBridge.nativeFolder` / `nativeSavePath` / `nativeOpenFile`：对话框，返回路径、`''`（取消）或 `null`（原生对话框不可用）。
- `__kgBridge.nativeSaveFile(path, data, overwrite)` / `nativeReadFile(path, as)` / `nativeReveal(path)`。
- `__kgBridge.nativeLan()`：真实局域网接口列表（Gateway 页「本机局域网地址」行、局域网地址下拉）。
- `__kgBridge.nativeCapabilities()`：宿主能力。
- `__kgBridge.nativeFileBase64(path, query)` / `nativeReadCsv(query)`：原生导出读取网关响应原始字节/CSV 文本。

`ui/runtime/app-helpers.js` 在 `__kgApp` 作用域内注入：
`__kgNativeFolder`、`__kgNativeSavePath`、`__kgNativeSaveAs`、`__kgNativeSaveFile`、
`__kgNativeOpenFiles`、`__kgNativeOpenText`、`__kgNativeReadArchive`、`__kgNativeReadCsv`；
并包装 `renderLAN` 在 `#lanList` 上方绘制 `#kgNativeLanRow`（主机名、网卡数、
每个可用 IPv4 + 所属网卡；共享关闭时也显示），把 `bridge.lan` 的地址并进
`providers.gateway.lanURLs` / `prefs.lanURLs`，并在 Gateway 页面可见时最多每
30 秒刷新一次。插件页 `.pm-browse` 在 `shell.css` 中恢复显示（原生网关经
`POST /api/plugins/choose` 打开系统选择器）。

### 宿主事件

宿主可发：

```json
{ "type": "event", "event": "state", "data": { ... } }
{ "type": "event", "event": "usage" }
{ "type": "event", "event": "plugin.install" }
```

别名：`gateway.state` / `event.gateway.state` → `state`；`plugins.install` →
`plugin.install`。同类型事件合并（保留最新 payload），首个立即处理，后续至少
间隔 **100 ms**（≤10 次/秒）。`document.hidden` 为真时完全不出队、不触碰 DOM；
回到可见时（`visibilitychange`）每种待处理事件补发一次。未知事件忽略。
页面另把 `setInterval` 包装为隐藏时跳过回调、可见时恢复。

### `localStorage` / uiState

页面的 `localStorage` 与 `sessionStorage` 都是内存 shim（不碰原生存储/网络）：

- 仅白名单前缀（`magpie.lastView`、`magpie.nav`、`magpie.pluginTab`、
  `magpie.usage`、`magpie.ctx`、`magpie.mask`、`magpie.routing`、
  `magpie.gw`、`magpie.sort.`、`magpie.col`、`magpie.table`、`magpie.quota`、
  `magpie.plugin`、`magpie.modelOrder`、`magpie.favorites`、`magpie.plainNames`、
  `magpie.unheardWheels` 等）且键名不含
  `secret|token|key|auth|password|cookie`、长度 ≤120、值 ≤8192 字符的项会被
  持久化；`setItem`/`removeItem` 变化 180 ms 防抖后发 `bridge uiState.set`。
- 启动时 `bridge.ready()` 先 `uiState.get` 水合白名单值，再后台尽力
  `migration`（不阻塞启动；已有内存值优先）。

### 图标

`__kgSetIcon` / `__kgMaskSpan` 先把缓存或占位 SVG（`data:image/svg+xml`）同步
写入 `<img src>` / `--i` 变量，再调 `bridge icon`；返回 URL 仅接受
`data:`/`blob:`，否则回退占位图。占位图：彩色图标是带首字母的圆角色块；蒙版
图标（`mask:true`，用于 CSS `mask-image`）是透明底 + 黑色首字母（不会把整块
矩形涂实）。收到蒙版图标 URL 后会先用 `Image` 探针加载再上屏。

### 外链

`window.open` 被替换为 `openExternal(url,'open')`（返回 `null`，不导航）；
`/api/open` 表单统一走同一路径；拒绝 `javascript:`、`data:`、`file:`。上游
`<a href="https://...">`（插件写插件、npm/GitHub/Homepage 等）自带
`preventDefault()` + `api("open")`，不会触发页面导航。`guard.js` 还在捕获
阶段拦截所有 `a[href]` 点击并 `preventDefault()`：无自有 `onclick` 的
http(s) 外链走 `bridge.openExternal`，`#` 锚点及其它 scheme 只阻止默认；
`button`、`summary`、`label` 与表单控件不拦截（带自有 `onclick` 的链接不
重复打开）。

### 主题 / 语言 / Trusted Types

- Kettu 主题 tokens 同时写成原变量与映射变量：
  `--bg-app→--bg`、`--bg-surface→--card`、`--bg-surface-2→--card-2`、
  `--bg-elevated/--bg-subtle→--pill`、`--text-primary→--fg`、
  `--text-secondary→--fg-2`、`--text-muted→--muted`、`--text-tertiary→--faint`、
  `--border/--border-color→--line`、`--border-subtle→--line-2`、
  `--primary-from/--primary/--accent→--accent`、
  `--primary-soft/--accent-soft→--accent-soft`、`--success→--green`、
  `--danger/--error→--red`、`--warning→--amber`。同时设置
  `documentElement.dataset.theme` 与 `window.__kgThemeMode`；空 token 跳过。
- 语言：`zh*` → `zh`，其余 → `en`；写入 `window.__kgLocale` 并调用上游
  `setLocale`。
- 若页面被注入 Trusted Types（`require-trusted-types-for 'script'`），
  `bridge.js` 安装宽松的 `default` 策略（`createHTML/createScript/
  createScriptURL` 原样返回字符串），宿主已有默认策略时让位。

### mock 模式与 golden 夹具

没有 `window.kettu` 时（本地打开、jsdom 测试）`__kgBridge.isMock === true`：
`__KG_GOLDEN`（`ui/mock/golden.json` 内联）提供 `/api` 响应；未录制的 GET/POST
返回 `{}`（`/api/context`、`/api/tune`、`/api/sessions*` 有安全的空结构默认值，
保证 Usage 的上下文/会话标签页显示空态而不是报错）。`window.__kgTraceDelay`
控制 `/api/gateway/trace?wait=1` 的 mock 延迟（测试里设小值以加速）。
`__kgBridge.mock.setTraceDelay(ms)`、`mock.state.calls`、`stats().mockCalls`
可用于断言。mock 图标是本地生成的占位 SVG；真实图标由 Tier 2 `bridge.icon`
提供。

## 性能门禁

| 门禁 | 实现 | 测试 |
|---|---|---|
| 隐藏页面 DOM 写入 = 0 | 见「构建期改写摘要」的隐藏写入防护；host 事件合并/节流；隐藏时停 `setInterval`；路由长轮询上游只在页面可见时进行 | `ui-pages.test.mjs`：Providers / Gateway / 隐藏文档 / 空闲四组观察（监视七页 + `#view-agents`、`#view-settings` 等被移除页面） |
| 隐藏文档零写入、事件延迟补发 | `handleHostEvent` 在 `document.hidden` 时只记 pending，`visibilitychange` 时补发；`setInterval` 包装 | `ui-bridge.test.mjs` + `ui-pages.test.mjs` |
| 页内切页 < 50 ms | 懒模块已打包为内存工厂；切页同步开销仅 `show()` + 该页绘制 | `ui-pages.test.mjs` 预热后二次遍历的同步 click 计时（jsdom 下阈值放宽到 150 ms 防并行测试抖动）；headless Edge 实测同步 click 6.5–30 ms（两帧绘制 29–93 ms） |
| 无 >10 Hz 常驻定时器 | 宿主事件 ≥100 ms 间隔；路由 trace 只在页面可见时长轮询；Usage 秒级检查只在 `#view-usage` 可见时存在；`setInterval` 隐藏跳过 | `ui-bridge.test.mjs` 事件间隔断言；空闲 1.6 s 零写入断言 |
| 大列表分页/虚拟化 | 沿用上游分页：请求账本每页 `LED_PAGE = 100` 条、脱敏记录 `limit=40` + `before` 游标增量加载；页面切换时懒加载各页模块 | 静态/运行时测试验证分页与增量行为不回归 |
| 图标懒加载 | 同步占位 + `bridge icon` 按需异步 + 进程内缓存（同名只请求一次）；列表滚动懒加载沿用上游 `icon(name, lazy)` / `loading="lazy"` | `ui-bridge.test.mjs`（缓存、`data:`/`blob:` 限制、蒙版）、`ui-pages.test.mjs`（页面内图标均为 `data:`/`blob:`） |

## 测试

`plugin/test/` 下新增（旧的 `ui-perf.test.mjs` 针对旧版控制台，已删除）：

```bash
cd plugin
node --test test/ui-port.test.mjs     # 静态门禁：体积、单文件、无 iframe/eval/XHR、导航结构、导航守卫、夹具
node --test test/ui-bridge.test.mjs   # bridge 运行时（纯 vm + 假宿主，无需 jsdom；含 history 纯 no-op）
node --test test/ui-guard.test.mjs    # guard.js 单元测试：Location 中和、a[href] 捕获拦截、控件不拦截
node --test test/ui-pages.test.mjs    # jsdom 假 DOM 冒烟：七页渲染、内嵌设置、隐藏写入、切页、URL 不变
node --test test/ui-live.test.mjs     # 真实网关集成：临时数据目录启动网关，经 http.request 验证脱敏/供应商/组/用量导出/重启
```

- **`ui-port.test.mjs`**：`plugin/sh.kettu/ui/**` 只有 `index.html` 且
  ≤5,000,000 B；唯一内联 script（无 src）、无 `<link>`/`<iframe>`/`@import`/
  外部 URL；无 `eval`/`new Function`/`new XMLHttpRequest`/`new WebSocket`/
  `new EventSource`/`sendBeacon`/`serviceWorker`/`modulepreload`/
  `/wails/runtime.js`/`location.href = SPONSOR_MAIL`；`#nav` 正好三组七页且
  移除页面不在其中；`port.config.mjs` 声明上游 commit / 上限 / 导航 / 排除项；
  构建脚本无参数时打印 usage 并失败；`golden.json` 字段完整且无 `{{`
  模板残留；`kettu.css` 不存在自引用变量。
- **`ui-bridge.test.mjs`**：`rpc`/`bridge` 封套与 `http.request` 参数形状、
  同源绝对 URL 归一化、外部 URL 拒绝；112 条消息突发限流（滑动 1 s 窗口
  ≤50、≤48、无丢弃/乱序/重排）；800 KB 响应经 `http.chunk` 重组（1 起始与
  0 起始回退各自的 `seq` 断言、小响应不触发 chunk）；`uiState.get` 水合 +
  `migration` + 白名单/长度/防抖/删除；`icon` 的 `data:`/`blob:` 过滤、
  蒙版 `mask:true` 提示、缓存、占位图；外链
  `kettu.openExternal` / `window.open` / `/api/open` / `/api/copy` / 危险
  scheme 拒绝 / `openExternal` 回退；host 事件合并、≤10/s、隐藏延迟与
  `visibilitychange` 补发、`setInterval` 隐藏暂停；主题 token 映射、语言
  归一化、Trusted Types 默认策略；mock 模式水合与占位图标。
- **`ui-pages.test.mjs`**（jsdom 加载生产构建 `index.html`，mock host）：
  三组七页导航文案/顺序、被移除页面隐藏、零 boot/console 错误；
  `#kgGatewaySettings` / `#kgMaskSettings` 位置与迁移的控件 id 完整；逐页
  渲染上游内容（供应商卡片、路由统计、路由组、网关状态+网关设置、用量
  KPI、脱敏记录+脱敏设置、插件内置/发现/已安装）；二次遍历切页同步耗时
  受控（jsdom 阈值 150 ms，真实浏览器 <50 ms）与页面图标均为
  `data:`/`blob:`；在 Providers 与 Gateway 上触发
  `state`/`usage`/`plugin.install` 时隐藏页面（含 `#view-agents`、
  `#view-settings`）零 MutationObserver 记录；空闲 1.6 s 零写入；隐藏文档
  零写入且可见后补发一次；打开/关闭供应商编辑弹窗无错误；守卫已安装且
  `history.replaceState/pushState` 不改变页面 URL。
- **导航守卫回归**：`ui-port.test.mjs` 断言产物不含 `location.reload(` /
  `location.replace(` / `location.assign(` 与 `location.href =`；守卫
  marker 与 `window.__kgNoop` 定义出现在 `window.__kgApp`（core 脚本）之前；
  `bridge.js` 的 `history.replaceState/pushState` 包装体不调用真实方法；
  `ui-guard.test.mjs` 断言外链走 `openExternal`、`#`/其它 scheme 仅
  `preventDefault`、带自有 `onclick` 的链接不重复打开、控件不被拦截。
- **Tier 3 原生宿主回归（0.3.0）**：`ui-pages.test.mjs` 用一个支持原生能力的
  离线夹具（`offlineHost(data, 60, native)` 回答 `kettu.lan` / `chooseFolder` /
  `saveDialog` / `saveFile` / `readFile`）验证：Gateway 页 `#kgNativeLanRow`
  列出真实网卡地址（共享关闭时也显示）；插件页 `.pm-browse` 显示且点击后
  `POST /api/plugins/choose` 返回的文件夹写入安装输入框；脱敏词「存为文件」先问
  `kettu.saveDialog` 再经 `kettu.saveFile` 写入选中路径、不走网关 Downloads 导出。
  没有原生能力的离线夹具对 `kettu.*` 回答 `-32601`，页面按 0.2.8 的回退路径
  工作。`tier2.test.mjs` 覆盖原生方法名转发/别名、5 分钟对话框超时、旧网关
  `-32601`、`native.send` 失败后重启一次重试、程序被「保持停止」时 `-32000`。
  `ui-live.test.mjs` 对真实 exe 验证 `bridge.capabilities`、`bridge.lan` 真实
  IPv4、`bridge.saveFile`/`readFile`/`openPath` 的错误边界，以及
  `/api/plugins/choose` 打开后经 `cancel` 帧取消返回 `{"dir":""}`。

## 与上游 DOM 的差异

保留上游的页面 ID、业务操作和桥接协议。主题和布局由 `ui/theme` 覆盖；
`--kg-fox` 是 `plugin/assets/icon.png` 的 56 × 56 WebP 缩略图，顶栏、侧栏、
路由和脱敏图共用。界面文案与用户数据、安装目标分开处理：保留原包名、
作者、外链和开源声明；本机回环连接示例使用任意占位值 `kettu`，不改实际网关密钥。

1. **外壳**：HTML 标题改为「Kettu 网关」；`<html lang="zh-CN"
   data-theme="dark">`；上游外链的样式/脚本合并为一个内联 `<style>` +
   一个内联 `<script>`；脚本包在 `window.__kgApp` 内，懒模块从 ES module
   改为 `__kgModDefs` 工厂；去掉 `modulepreload` 链接。
2. **`#nav`**：只保留三组 `.nav-gl[data-gl]`（`models`/`insights`/`extend`）
   与七个 `button[data-view]`（`providers`、`routing`、`groups`、`gateway`、
   `usage`、`masking`、`plugins`），按钮内部图标/span 标记原样；其余上游
   导航按钮、子导航项全部移除。`#nav` 仅有一份：宽屏侧栏（可收起）、
   704–1023 px 横排标签、更窄时由标题打开的菜单。三种可见导航都能直接
   选中「路由组」。用量和插件的子标签留在内容区。
3. **被移除页面的宿主**：`#view-agents`、`#view-settings` 等仍留在 DOM（上游
   脚本按 id 绑定），统一加 `hidden` 且永不显示；`body` 增加 `kg-port`
   类；`show()` 把 `settings` 重定向到 `gateway`，`agents`/`sessions`/
   `library`/`artifacts` 重定向到 `providers`。
4. **内嵌设置**：新增两个
   `<section class="kg-embed" id="kgGatewaySettings">` /
   `<section class="kg-embed" id="kgMaskSettings">`，头部是
   `.row-head.kg-embed-head > .label[data-t]`（文案 `Gateway settings` /
   `Masking settings`，经 `extra-i18n` 译为「网关设置」/「脱敏设置」）。
   - Gateway：从 `#setPage-network` 切出 `#portList` 起、`#webPageHead`
     之前（含 `#netMore`）的全部节点，按原顺序搬到 `#view-gateway` 的
     `#gwOwn` 之后；保留原 id/class（`#portList`、`#lanList`、
     `#allowList`、`#mtlsList`、`#httpsList`、`#corsList`、`#netMore` 等）。
     顶部重复的局域网卡片与 `#gwOwn` 死行删除；`#gwOwn`/`#gwOwnHead` 为空时
     由样式隐藏；空的 `.list`（允许地址、mTLS、HTTPS）折叠边框，不再画出
     「3 条线」。
   - Masking：从 `#setPage-privacy` 切出 `#maskMasterList` 起、到
     `#signInOpenList`（含 `#shareList`、`#discoveryList`、`#signInOpenList`、
     `#privacyMore`）的全部节点，搬到 `#view-masking` 的 `#maskOne` 之后；
     保留原 id/class（`#maskMasterList`、`#findList`、`#redactList`、
     `#maskActList`、`#maskTryList` 等）。内嵌脱敏页时额外调用
     `renderSkillCheck` 与 `renderDiscovery`，让订阅账号/登录页行显示真实控件。
   - 未搬走的设置内容仍在隐藏的 `#view-settings` 中，由上游原函数按 id
     继续更新（与搬走的节点仍共享上游 `renderSettings` 逻辑）。
5. **图标**：上游 `<img src="icons/...">` / `api/icons/...` 与蒙版
   `<span class="mask">` 的 `--i` 改为 `data:`/`blob:`（由
   `__kgSetIcon` / `__kgMaskSpan` 写入）；DOM 结构仍是 `<img>` /
   `<span class="mask">`，首次绘制为内联占位 SVG，bridge 返回后替换。
6. **外链与导航**：`<a href="https://...">` 的 `href` 属性仍保留（帮助/hover
   显示），点击由原有 `onclick` 的 `preventDefault()` + `api("open")` 接管，
   并由 `guard.js` 在捕获阶段兜底 `preventDefault()`（无自有 `onclick` 的
   http(s) 外链走 `openExternal`）；`location.href = SPONSOR_MAIL` 分支改成
   `api("open")`（不触发导航）；`location.reload/replace/assign` 统一改写成
   `window.__kgNoop(...)`，`history.replaceState/pushState` 为纯 no-op。
7. **状态/错误呈现**：无 `window.kettu` 时为 mock 模式；有宿主时失败请求以
   HTTP 502 进入上游错误处理。启动异常时 `#kgBootError` 显示本地化提示；
   首次读取供应商失败时可原地重试。`#usageReload` 等动态标题不会再被空值覆盖。
8. **被排除的插件页面**（Library / Sessions / OTel / Skydive / Search）不
   注册、不渲染；上游依赖它们的函数点用 no-op 桩替代；Markdown 代码块的
   mermaid/math 渲染不加载（原始代码块保留）。

## 体积报告

以 `node scripts/ui-port.mjs upstream/magpie` 末尾输出与
`plugin/test/ui-port.test.mjs` 的实测为准。门禁按整个 `plugin/sh.kettu/ui/`
目录的字节数计算，图标也包含在单文件中。

## 未决问题 / 对接假设

- **Tier 2 轨道需实现协议 v1**：`http.request` / `http.chunk`（700 KB 阈值由
  宿主判断并返回 `chunked` 元数据；`seq` 推荐 1 起始，页面兼容 0 起始回退）、
  `bridge uiState.get/set/migration`、`icon`（推荐接受 `mask:true`；不传时页面
  仍会请求蒙版并在收到非蒙版图后按原逻辑显示）、`kettu.openExternal`（或
  `bridge openExternal`）、`kettu.exportInfo`/`loopbackKey`（如页面调用）、
  host 事件 `state` / `usage` / `plugin.install`。页面 TXT 白名单等
  `ui/runtime/bridge.js` 是实现基线。
- **mock 图标**：mock host 只生成字母占位 SVG，不包含上游真实品牌图标；真实
  图标需 Tier 2 `bridge.icon` 返回 `data:`/`blob:` URL。
- **mock `/api` 覆盖**：已录制七页主要响应与 Usage 的 context/tune/sessions
  空态默认值；其它未录制的接口返回 `{}`，可能在对应交互中只显示空态。真实
  环境由网关/宿主响应决定。
- **布局验收**：`ui-pages.test.mjs` 检查加载后控件样式、脱敏演示、插件
  安装目标和语言切换；jsdom 不做排版。改字号、表头或面板布局时还要用
  浏览器在窄屏与 `--ui-scale: 1.5` 下确认 `.mo-cap` 在两列 `.mo-col`
  下方，`.pm-manual` 不覆盖 `.pm-card`，且整页无横向溢出。
- **跨页并发刷新**：已为 `renderArchive`、`redrawNoNames`、`redrawSuffix`、
  `markUpstream`、`renderProviders(Loading)`、`renderAgents`、
  `renderUsageEvery` 加隐藏页防护；若 Tier 2 接了新的高频事件或其它上游页
  被重新启用，需要复核这些防护仍覆盖所有会跨页写入的刷新函数。
- **切页计时的口径**：同步 click 处理在 headless Edge 上最大 30 ms（<50 ms）；
  若按「点击 → 两帧绘制完成」计，headless Edge 上 masking（~93 ms）、
  providers（~63 ms）、usage（~56 ms）超过 50 ms，其余页面 29–45 ms。当前
  门禁按同步处理计；若要求把首帧绘制也压到 50 ms 内，需要把 Masking/Usage
  的首屏列表改为分批/空闲绘制。
- **内置插件行**：`featGo` 不再生成任何 Settings 深链，只保留真实页面链接；
  各插件设置行仍由上游 `plugins/*/settings.js` 渲染，未逐项改写。
- **本地模型默认值**：由 `gateway/cmd/kettugw` 的 `applyKettuDefaults` 在启动
  时写入 `redactModelOff`（显式 `redactModel` / `redactModelOff` 保留）；
  单元测试见 `gateway/cmd/kettugw/defaults_test.go`，真实网关持久化见
  `ui-live.test.mjs`。
