# Kettu Gateway 协议契约（RPC / 消息桥）

> 本文仅说明协议与流程。OAuth 客户端标识、密钥及相关编号均使用占位符，不是可用配置。接入时请使用经授权的应用配置，勿将实际凭据写入仓库。

本文冻结网关（Go）与插件 Tier 2 脚本（`plugin/sh.kettu/main.js`）、插件页面（`plugin/sh.kettu/ui/*.html`）之间的全部通信格式。
`docs/contracts/config-schema.json` 定义配置数据；本文定义**方法、参数、返回值与事件**。两条轨道都不得偏离本文；需要变更时先改本文再改实现。

宿主行为依据本机 Kettu 0.1.101 的 `app.asar` 与随附的 `@kettuai/plugin-api` 1.0.0（已提取到 `packages/plugin-api/`），下文凡标注「宿主」的句子都是核实过的事实。

---

## 1. 分层与传输

| 层 | 位置 | 职责 |
|---|---|---|
| Tier 1 页面 | `plugin/sh.kettu/ui/*.html` | 插件自己的 HTML 面板（`custom` 视图）。页面里只有一个全局 `kettu`：没有网络、没有 `kettu.call`。 |
| Tier 2 脚本 | `plugin/sh.kettu/main.js` | Kettu 沙盒脚本，持有 `kettu.call` / `kettu.on`。负责与宿主和网关通信。 |
| 网关 | `gateway/`（Go 标准库） | 本机 HTTP 网关 + JSON-RPC 控制面。作为插件的 `native` 程序运行（Windows x64 二进制名：`kettu-gateway-win32-x64.exe`）。 |

```
页面  ── kettu.postMessage ──▶  Tier 2  ── native.send ──▶  网关 stdin   (JSON-RPC 请求，每行一个 JSON)
页面  ◀─ kettu.onMessage  ───  Tier 2  ◀─ native.message ──  网关 stdout  (JSON-RPC 响应 / 事件通知，每行一个 JSON)
                                  ▲
                                  └── kettu.call / kettu.on ──▶ Kettu 宿主（providers.*、system.*、settings.* …）
```

### 1.1 宿主对 Tier 2 ↔ 网关通道的硬约束

- `native.send(message)`：把一个 JSON 值作为**一行**写到网关标准输入；超过 1 MB 的 JSON 失败。
- `native.message` 事件：网关在标准输出写了**一行 JSON**，其值为 `message`。宿主会跳过超长行。0.3.1 起，桥接两侧保守按 1,000,000 字节（含 JSON 转义与封套，不含分隔换行）检查。HTTP 大响应继续用 `http.chunk`，页面拒绝字节数不符的结果；其余超限响应返回同 id 的小型 `-32000` 错误，超限通知仅记录固定告警，不写内容。
- 网关的**标准错误不是通道**：`stderr` 只写日志，Tier 2 永远不读它。
- `native.send` 按调用顺序写入；`native.message` 按网关输出顺序到达。
- 网关自己退出时宿主发 `native.exited`（`outcome`：`stopped` / `ended` / `restarting` / `down`）。Tier 2 只把 `gateway.state` 事件转发给页面，不自行重启网关。

### 1.2 JSON-RPC 2.0 帧

- 编码 UTF-8，**每行一个 JSON 对象**（`\n` 分隔，不使用 `\r\n`），不跨行、不带前导空白、不带 BOM。
- **请求**（Tier 2 → 网关 stdin）：

```json
{"jsonrpc":"2.0","id":"r-17","method":"gateway.status","params":{}}
```

- **成功响应**（网关 stdout → Tier 2）：

```json
{"jsonrpc":"2.0","id":"r-17","result":{"running":true}}
```

- **错误响应**：

```json
{"jsonrpc":"2.0","id":"r-17","error":{"code":-32602,"message":"port must be 1024..65535","data":{"field":"port"}}}
```

- **事件通知**（无 `id`，网关主动推送）：

```json
{"jsonrpc":"2.0","method":"event.gateway.state","params":{"running":true,"port":18425}}
```

- `id`：Tier 2 生成的字符串（页面给的 `reqId` 原样透传即可），在同一连接内唯一；网关原样回传。
- `params` 省略等价于 `{}`。未知方法返回 `-32601`。
- 网关**不得**把任何密钥、令牌、`Authorization` 值写进 stdout 或日志；`kettu.exportInfo` 的 loopback key 是唯一例外（见 §4.9）。

### 1.3 标准错误码

| code | 含义 |
|---|---|
| `-32700` | JSON 解析失败 |
| `-32600` | 不是合法的 JSON-RPC 2.0 请求 |
| `-32601` | 方法不存在 |
| `-32602` | 参数无效（`data.field` 指出字段，`data.issues[]` 给出全部校验问题） |
| `-32000` | 内部错误 |
| `-32001` | 冲突（如 ID 重复、删除仍被路由组引用的上游） |
| `-32002` | 未找到（如 ID 不存在） |
| `-32003` | 上游错误（测试/抓取模型时上游返回失败，`data` 带 `status`、`body` 摘要） |
| `-32004` | OAuth 流程错误（`data.reason`：`expired` / `denied` / `cancelled` / `state_mismatch` / `port_busy` / `no_local_credentials` / `upstream`） |

### 1.4 工作目录与文件

宿主启动网关时把工作目录设为插件自己的数据目录（`<Kettu 用户数据>/marketplace/kettu-plugins/<插件ID>/data`，安装插件时创建）。网关只在这个目录里读写：

| 文件 | 内容 |
|---|---|
| `config.json` | 完整配置（结构见 config-schema.json），UTF-8，原子写入（先写临时文件再改名） |
| `internal.key` | 内部 loopback key 的明文，只有 `kettu.exportInfo` 会读出它 |

网关启动时文件不存在就创建默认配置。开发或测试时用 `--data <目录>` 覆盖工作目录。网关不读环境变量里的凭证，也不写到工作目录以外的地方。

---

## 2. 系统与状态

### 2.1 `gateway.status`

无参数。返回网关当前状态（`gateway.state` 事件载荷相同）：

```json
{
  "running": true,
  "version": "0.1.0",
  "startedAt": 1766500000000,
  "port": 18425,
  "lanEnabled": false,
  "listenHost": "127.0.0.1",
  "lanAddresses": ["192.168.1.23"],
  "baseUrl": "http://127.0.0.1:18425",
  "corsOrigins": [],
  "activeRequests": 0,
  "uptimeSec": 3721
}
```

- `listenHost`：`lanEnabled` 为 `false` 时是 `127.0.0.1`，为 `true` 时是 `0.0.0.0`。
- `lanAddresses`：本机全部局域网 IPv4/IPv6 地址（不含回环）；无论 `lanEnabled` 与否都返回。
- `baseUrl`：给本机客户端用的地址，恒为 `http://127.0.0.1:<port>`。
- 网关刚启动、尚未收到任何请求时也返回 `running: true`。

### 2.2 `gateway.updateServer`

热切换监听端口与局域网开关，不重启网关进程，不断开已有连接以外的任何状态。

- 参数：`{ port?: number, lanEnabled?: boolean, corsOrigins?: string[] }`，至少给出一项；省略的字段保持不变。
- 行为：先尝试绑定新地址，成功后再关闭旧监听；绑定失败返回 `-32001`（`data.reason: "port_busy"`），旧监听保持不变。
- 返回：完整的 `gateway.status` 载荷。
- 成功后网关推送 `event.gateway.state`。

---

## 3. 上游与模型

### 3.1 `upstreams.list`

无参数。返回 `{ "upstreams": Upstream[] }`。**脱敏规则**：每个账号的 `tokenData` 只保留 `accountId`、`projectId`、`source`、`tokenType`、`scope`、`copilotExpiresAt`；`accessToken` / `refreshToken` / `idToken` / `copilotToken` 存在时为 `"***"`、不存在时省略（合并保存时据此保留原值，见 §3.2）。`tokenData` 中未列出的字段一律省略。`apiKey` 存在时为 `"***"`、不存在时省略。其余字段（`expiresAt`、`cooldownUntil`、`quotaInfo` 等）原样返回。

### 3.2 `upstreams.save`

- 参数：单个 `Upstream` 对象（结构见 config-schema.json）。**全量保存**：给出的对象替换同 `id` 的上游；`id` 不存在则新增。
- 凭证合并（避免脱敏值覆盖真实凭证；以「字段在原始 JSON 中是否存在」为准，`null` 视为缺失）：
  - `apiKey`：字段缺失或值为 `"***"` 时保留原值；为空字符串 `""` 时清除；其它值覆盖。
  - 按 `accounts[].id` 匹配既有账号。新账号的 `"***"` 占位符一律置空。既有账号：
    - `tokenData` 整体缺失（或 `null`）时，整个 `tokenData`（含未命名的 `extra` 字段）保留原值；
    - `tokenData` 存在时，`accessToken` / `refreshToken` / `idToken` / `copilotToken` 字段缺失或为 `"***"` 时保留原值；为 `""` 时清除；其它值覆盖；其余字段（`tokenType`、`scope`、`accountId`、`projectId`、`copilotExpiresAt`、`source` 等）按传入值覆盖；
    - `tokenData` 里契约未命名的字段（各鉴权类型特有）保存时原样保留：既有账号的未命名字段以旧值为底，新传入的同名键覆盖、不同名的旧键保留；新传入的未命名键写入。
  - 说明：`upstreams.list` / `upstreams.save` 的返回中 `tokenData` **不含**未命名字段（见 §3.1），这只影响读回，不影响落盘；调用方回传时可以原样省略它们。
  - 账号数组中未出现在新传入里的既有账号会被删除（全量保存）；`tokenData` 以外的账号字段（`label`、`enabled`、`weight`、`expiresAt`、`cooldownUntil`、`quotaInfo`、`copilotHost`、`cooldownReason`、`cooldownFailures`）按传入值覆盖。
- 校验：按 config-schema.json；`id` 与已有上游或路由组冲突时返回 `-32001`。`upstreams.save` 只做结构校验，不做连通性检查（连通性用 `upstreams.test`）。
- 返回：`{ upstream: Upstream（脱敏后）, created: boolean }`。
- 成功后推送 `event.gateway.state`（含新的模型目录摘要，见 §6.1）。

### 3.3 `upstreams.delete`

- 参数：`{ id: string }`。仍被任何路由组的 `members[].target` 或 `rules[].target` 引用时返回 `-32001`（`data.referencedBy: string[]` 列出路由组 ID）。
- 返回：`{ deleted: true }`。

### 3.4 `upstreams.test`

对上游做一次连通性检查。

- 参数：`{ id: string, accountId?: string, model?: string }`。`accountId` 省略时从 `accounts` 中按 `accountStrategy` 选一个可用账号（当前实现取第一个 `enabled` 且不在冷却中的账号，无则回退第一个 `enabled` 账号）；`accounts` 为空时用上游自身的 `apiKey`。`model` 省略时取 `models[0].id`。
- 返回（字段固定如下；`accountId` 在 `apiKey` 上游或未选出账号时省略；`model` 始终给出）：

```json
{
  "ok": true,
  "latencyMs": 412,
  "protocol": "responses",
  "accountId": "plus",
  "model": "gpt-5.2-codex",
  "status": 200,
  "detail": "ok"
}
```

| 字段 | 类型 | 含义 |
|---|---|---|
| `ok` | boolean | 上游是否在协议层返回成功（2xx 且响应可解析） |
| `latencyMs` | integer | 从发出到收到上游响应的毫秒数（失败时为到失败为止的毫秒数） |
| `protocol` | `chat \| responses \| anthropic \| gemini` | 实际使用的出口协议（上游 `protocols` 中按适配器优先级取第一个；订阅类用适配器首选协议） |
| `accountId` | string? | 实际使用的账号 ID；用 `apiKey` 时省略 |
| `model` | string | 测试用的模型 ID |
| `status` | integer | 上游 HTTP 状态；连接失败/超时/无路由为 `0` |
| `detail` | string | 成功固定为 `"ok"`；失败为脱敏后的原因摘要（最多 500 字符） |

- 上游本身失败**不是** JSON-RPC 错误（仍返回 `result.ok: false`，`protocol`/`model` 仍给出）；只有 `id` 不存在才是 `-32002`；`accountId` 指定了不存在的账号时返回 `result.ok: false, status: 0, detail` 说明账号不存在（不是 `-32002`）。
- 本方法不做冷却记录，也不改变账号状态。

### 3.5 `upstreams.fetchModels`

向上游查询可用模型列表。

- 参数：`{ id: string, accountId?: string }`。`accountId` 省略时的选择规则同 §3.4。
- 返回：`{ models: Model[], source: "upstream" | "builtin" }`。`source: "upstream"` 表示列表来自上游接口；`source: "builtin"` 表示订阅登录类上游没有列表接口（或请求失败）回退到适配器内置清单。`Model` 结构同 config-schema.json；`alias` 在这里总是省略；`id` 去掉 `models/` 前缀（Gemini）；结果按 `id` 去重并保持上游返回顺序。
- 按 `authType` 的对齐拉取规则（Magpie 对齐，详见 `docs/parity/upstreams.md §5.1`）：
  - `api_key`：依次尝试 `<端点>/models`、`<端点>/v1/models`（Anthropic 端点 `.../v1` 时试 `<端点>/models`；OpenAI 兼容 base 已带 `/v1` 时不重复拼 `/v1`），命中即用；OpenAI 分页 `has_more` + `last_id`（或 `?after=`）最多 20 页；Anthropic 分页 `has_more` + `last_id`。
  - `oauth_gemini`：`GET <gemini 端点>/models?pageSize=1000`，翻页 `pageToken`（最多 20 页）；失败回退内置清单。
  - `oauth_openai_codex`：`GET https://chatgpt.com/backend-api/codex/models?client_version=<ver>`；失败回退内置清单。
  - `oauth_copilot`：`GET https://api.githubcopilot.com/models`（GHE：`https://copilot-api.<host>/models`）；失败回退内置清单。
  - `cli_claude`：不请求上游，直接返回内置清单（`source: "builtin"`）。
- 失败时返回 `-32003`（`data.status`、`data.body` 摘要）；内置回退不视为失败。

### 3.6 `upstreams.fetchIcon`

根据供应商的 API `baseUrl` 或官网地址自动抓取网站 Favicon/Icon 并转为 `data:` URL 返回，供 UI 渲染和缓存在 `Upstream.iconDataUrl` 中（因 Kettu UI 的 CSP 为 `connect-src 'none'` 且 `img-src data: blob:`，无法由前端直接拉取外链图标）。

- 参数：`{ url: string }`（例如 `https://api.example.com/v1` 或 `https://example.com`）。
- 返回：

```json
{
  "ok": true,
  "iconDataUrl": "data:image/png;base64,iVBORw0KGgo...",
  "sourceUrl": "https://example.com/favicon.ico",
  "detail": ""
}
```

- 语义与约束：
  - 由 Go 网关发起带 5 秒总超时的轻量 HTTP 请求；解析输入 URL 的 origin 及其主域名（父域名），依次尝试：
    1. `<origin>/favicon.ico`
    2. 请求官网 HTML 并解析 `<link rel="icon">` / `<link rel="shortcut icon">` / `<link rel="apple-touch-icon">`
    3. 主域名 `<rootOrigin>/favicon.ico`
  - 限制单次下载体积 ≤ 32 KB（32768 字节），校验合法图片 MIME（`image/png`、`image/x-icon`、`image/vnd.microsoft.icon`、`image/svg+xml`、`image/webp`、`image/jpeg`）后编码为 `data:<mime>;base64,...`。
  - 抓取失败或图标不合规时仍返回正常 JSON-RPC 结果 `{ ok: false, detail: "..." }`（不返回 JSON-RPC 错误）；仅当 `url` 缺失或非法时返回 `-32602`。

---

## 4. OAuth 订阅登录流

三种流程类型（`kind`）：

| kind | 用于 | 说明 |
|---|---|---|
| `device_code` | `oauth_copilot` | GitHub Device Flow：用户在浏览器输入 `userCode`。 |
| `browser_pkce` | `oauth_openai_codex`、`oauth_gemini` | PKCE：网关在本机起临时回调监听，用户在浏览器完成授权。 |
| `local_import` | 全部 | 导入本机已登录的 CLI 凭证（见 §4.5）。 |

### 4.1 `oauth.start`

- 参数：`{ upstreamId: string, authType?: UpstreamAuthType, accountId?: string, label?: string, path?: string, projectId?: string, site?: string }`
  - `site`：只用于 `oauth_copilot`，GitHub Enterprise 的站点（如 `acme.ghe.com`）；省略为 `github.com`。落在账号的 `copilotHost`，不落盘到 tokenData。
  - `path`：只用于 `local_import`，即 `oauth.discoverLocal` 给出的凭证文件路径；给了它就不走浏览器流程。
  - `projectId`：只用于 `oauth_gemini`，Cloud Project ID；省略时由适配器选用账号下可用的项目。
  - `upstreamId` 不存在且给了 `authType` → 新建上游（`name` 取 `label` 或 `authType`）；已存在 → 追加账号（`accountId` 已存在则替换该账号）。
  - `authType` 省略时取该上游已配置的 `authType`。
  - 隐含创建时上游的 `models` 先用适配器内置清单，之后由 `upstreams.fetchModels` 更新。
- 返回：

```json
{
  "flowId": "f-3f9a1c2e",
  "kind": "browser_pkce",
  "authUrl": "https://auth.openai.com/oauth/authorize?...",
  "verificationUri": "https://github.com/login/device",
  "userCode": "ABCD-1234",
  "expiresIn": 900,
  "interval": 5
}
```

  - `verificationUri` / `userCode` 仅 `device_code` 返回；`authUrl` 仅 `browser_pkce` 返回；`local_import` 三者都不返回。
  - `expiresIn`（秒）与 `interval`（建议轮询间隔秒数）总是返回。
- 网关在流程结束后推送 `event.oauth.completed`（见 §6.3）。
- `browser_pkce` 回调端口被占用 → `-32004`（`reason: "port_busy"`）；Codex 固定回调 `http://localhost:1455/auth/callback`，端口被占用时网关不中断流程：`oauth.poll` 的 `pending` 附 `callbackBlocked: "reserved" | "busy"`，页面提示用户改为粘贴浏览器最终跳转到的回调地址（`http://localhost:1455/auth/callback?code=…&state=…`）或 `code#state`（后续实现用一个 RPC 方法提交，方法名待定，本阶段只冻结流程语义）；Gemini 回调 `http://127.0.0.1:<port>/oauth2callback`（随机端口）。

三种流程与 Magpie 的对齐参数（详见 `docs/parity/upstreams.md §3.4`）：

| 流程 | 端点 / Client | 关键参数 | 回调 |
|---|---|---|---|
| Copilot（`device_code`） | `https://github.com/login/device/code`、`https://github.com/login/oauth/access_token`；client `{GITHUB_OAUTH_CLIENT_ID}` | `scope=read:user`，`grant_type=urn:ietf:params:oauth:grant-type:device_code`；轮询状态 `authorization_pending` 继续、`slow_down` 间隔 +5s、`expired_token`/`access_denied` 失败；连续 5 次轮询失败终止；拿到 GitHub token 后查 `GET https://api.github.com/user` 与 `GET https://api.github.com/copilot_internal/user` 得账号/plan，再 `GET https://api.github.com/copilot_internal/v2/token`（`Authorization: token <gh>` + Copilot 头）换短期 `copilotToken` | GHE：`https://<name>.ghe.com/login/device/code` 等（`site`） |
| Codex（`browser_pkce`） | `https://auth.openai.com/oauth/authorize`、`https://auth.openai.com/oauth/token`；client `{OAUTH_APPLICATION_ID}` | `response_type=code`、`scope=openid profile email offline_access api.connectors.read api.connectors.invoke`、`code_challenge`(S256)、`code_challenge_method=S256`、`id_token_add_organizations=true`、`codex_cli_simplified_flow=true`、`originator=codex_cli_rs`、`state`；token 交换带 `code_verifier` 且请求头带 `originator: codex_cli_rs`、`User-Agent: codex_cli_rs/<ver> (...)`；刷新用 JSON `{client_id, grant_type:"refresh_token", refresh_token, refresh_reason}`；`accountId` 取 ID token 的 `chatgpt_account_id`，`plan` 取 `chatgpt_plan_type` | `http://localhost:1455/auth/callback`；被占用时提示粘贴回调地址或 `code#state`（见上） |
| Gemini（`browser_pkce`） | `https://accounts.google.com/o/oauth2/v2/auth`、`https://oauth2.googleapis.com/token`；client `{GOOGLE_OAUTH_CLIENT_ID}` + CLI 内置 secret | `response_type=code`、`scope=https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/userinfo.profile`、`access_type=offline`、`prompt=consent`、`code_challenge`(S256)、`state` | `http://127.0.0.1:<port>/oauth2callback`；换取 token 时带 `client_secret` + `code_verifier`；用户信息 `GET https://www.googleapis.com/oauth2/v2/userinfo?alt=json` |
| Claude（`local_import` / `cli_claude`） | 不发起 Anthropic OAuth：运行本机 `claude auth login --claudeai`（或读取 `~/.claude/.credentials.json` / `claude setup-token` 输出的 `sk-ant-oat…`） | 账号凭证为 `claudeAiOauth.accessToken/refreshToken/expiresAt/subscriptionType` | — |

### 4.2 `oauth.poll`

- 参数：`{ flowId: string }`。
- 返回：

```json
{ "flowId": "f-3f9a1c2e", "state": "pending", "message": "waiting for the browser" }
```

| state | 含义 | 附带字段 |
|---|---|---|
| `pending` | 等待用户操作 | `userCode`、`verificationUri`、`authUrl`、`expiresIn`（剩余秒数）、`interval`；Codex 回调端口不可用时附 `callbackBlocked: "reserved" \| "busy"`（此时页面提示粘贴回调地址或 `code#state`） |
| `completed` | 成功，账号已写入配置 | `upstreamId`、`accountId`、`account`（脱敏后的 `Account`） |
| `failed` | 失败 | `reason`（见 `-32004` 的 `data.reason`）、`message`、可选 `afterPage: true`（用户已在厂商页面完成，但换取账号失败） |
| `expired` | 超时未完成 | — |

- `flowId` 不存在返回 `-32002`。流程结束后再轮询，状态保持不变。

### 4.3 `oauth.status`

- 参数：`{ flowId?: string }`。返回当前流程（未结束的在前）：`{ flows: [{ flowId, kind, upstreamId, state, startedAt, expiresIn }] }`。给了 `flowId` 时只返回该流程（已结束的也返回，`state` 为 `completed` / `failed` / `expired`）；省略时返回全部未结束流程。

### 4.4 `oauth.cancel`

- 参数：`{ flowId: string }`。关闭回调监听、丢弃流程；`flowId` 不存在也返回成功。
- 返回：`{ cancelled: true }`。

### 4.5 `oauth.discoverLocal`

扫描本机已登录的 CLI 凭证，供一键导入。**只读取存在性与元数据，不返回任何令牌**。

- 无参数。返回：

```json
{
  "found": [
    { "authType": "oauth_openai_codex", "path": "C:\\Users\\me\\.codex\\auth.json", "label": "plus@example.com", "plan": "plus", "expiresAt": 1766668800000, "importable": true },
    { "authType": "cli_claude", "path": "C:\\Users\\me\\.claude\\.credentials.json", "label": "Claude Code", "importable": true },
    { "authType": "cli_claude", "path": "C:\\Users\\me\\.local\\bin\\claude", "label": "claude CLI", "importable": false, "reason": "no_credential_file" }
  ]
}
```

- 网关检查以下位置（宿主 `files.*` 读不到保存密钥与登录信息的位置，见 §7.6，所以由网关自己读）；读不到或无法解析的条目 `importable: false` 并给出 `reason`：
  - `oauth_openai_codex`：`$CODEX_HOME/auth.json`，否则 `~/.codex/auth.json`。
  - `cli_claude`：`~/.claude/.credentials.json`、`~/.claude/credentials.json`；以及 PATH 上的 `claude` 可执行文件（无凭证文件时 `importable: false, reason: "no_credential_file"`；当前实现 `discover.go:86-95` 把它列为 `importable: true`，对齐 Magpie 时应改为仅在可读取凭证时导入）。
  - `oauth_gemini`：`~/.gemini/oauth_creds.json`、`~/.gemini/google_accounts.json`。
  - `oauth_copilot`：`%LOCALAPPDATA%\github-copilot\{hosts,apps}.json`（Windows）/ `~/.config/github-copilot/{hosts,apps}.json`；以及 Copilot CLI `~/.copilot/config.json`（Magpie 对齐新增，见 `docs/parity/upstreams.md §6.2 D7`）。
- `importable: false` 的条目带 `reason`，页面据此决定是否仍提供导入按钮。
- 导入动作：页面拿 `authType` + `path` 调 `oauth.start`（`kind` 为 `local_import`），网关读取并写入账号。

---

## 5. 路由组与网关 Key

客户端每次请求网关都要带网关 key，位置与 §7.3 的鉴权头一致（anthropic：`x-api-key` 或 `Authorization: Bearer`；chat / responses：`Authorization: Bearer`；gemini：`x-goog-api-key`）。key 不存在、已停用或哈希不符返回 401；模型不在 `allowedModels` 内返回 403；超出 `rpmLimit`（按自然分钟）或 `dailyTokenLimit` 返回 429。`internal` key 不受限额约束。`usedTokensToday` 在每次请求结束后累加，`usageDay` 是网关所在主机的本地日期，日期变化时清零；`lastUsedAt` 是最近一次使用的时间。

### 5.1 `groups.list`

无参数。返回路由组配置与运行态，两者分开：

```json
{
  "groups": [ { "id": "main", "…": "…RouteGroup 字段…" } ],
  "states": {
    "main": {
      "strategy": "smart",
      "sticky": "auto",
      "memberStates": {
        "codex/gpt-5.2-codex": { "cooldownUntil": 0, "lastLatencyMs": 412, "lastError": "", "healthy": true }
      }
    }
  }
}
```

`states` 以路由组 ID 为键；`memberStates` 以成员 `target` 为键；没有运行态记录的成员不出现在 `memberStates` 里。`memberStates[].healthy`：最近一次尝试成功为 `true`；`cooldownUntil > now` 期间恒为 `false`。`MemberState` 可选新增运行态字段（向后兼容，均为可选）：`cooldownReason`（string，冷却分类，见 `docs/parity/routing.md §4.2`）、`cooldownFailures`（integer，连续失败次数）、`resting`（boolean，当前是否在冷却）、`model`（string，**模型级**冷却时被冷却的模型 ID；账号/上游级冷却省略）。`states[<id>].strategy` / `states[<id>].sticky` 可选回显实际生效的策略（未实现新策略时等于 `"order"` / `"off"`）。

### 5.2 `groups.save`

- 参数：单个 `RouteGroup`（全量保存）。`strategy`、`sticky`、`cooldownSec` 省略或为空时取默认值（`order`、`off`、`60`；对齐说明见 `docs/parity/routing.md §8.6`：Magpie 默认 smart/auto，契约暂保持 order/off，UI 新建组建议 smart/auto）。新增可选字段（`firstTokenSec`、`patienceSec`、`note`、`listedAs`、`pick`、`sink`、`noSink`、`waitFull`、`first`、`off`、`weights`、`accounts`、`keys`、`unlists`、`context`、`output`、`levels`、`match`、`noReroute`、`classifier`）结构见 config-schema.json；本阶段 Go 实现尚未读取时，`groups.save` 必须原样保存并回读这些字段，validation 对未知可选字段不报错。`strategy` 允许 Magpie 对齐枚举（`order/weight/rotate/fast/smart/usage/pace/free/cheap/drain/pace-drain/expiring/free-cheap/fit/manual`），未实现前按 `order` 兜底执行并在 `states` 的 `strategy` 注记。`sticky` 允许 `off/turn/session/auto/strict`。校验（全部问题一次性放在 `data.issues[]` 里返回，每项 `{ path, message }`；`data.reason` 在成环/超深时给出）：
  - `members[].target`、`rules[].target`、`rules[].targets[]`、`pick`、`first`、`classifier`：`<upstreamId>/<model>` 的上游与模型（`id` 或 `alias`）必须存在；`group/<id>` 必须指向已存在的路由组；`auto/<model>` 至少要有一个上游提供该模型。
  - `rules[]`：`target` 与 `targets` 至少给出一个；`action: "prefer"` 的规则最多 `target` + `targets` 共 16 个成员；`action: "pause"` 的规则只允许单个目标（`targets` 不得多于 1 个）。
  - `members` 与 `match` 至少一个非空；`strategy: "manual"` 时 `pick` 必须是非空成员。
  - 嵌套路由组不得成环，展开深度最多 8 层（`group` 成员链上组层数 ≤ 8，第 9 层拒绝）；成环或超深返回 `-32602`（`data.reason: "cycle" | "too_deep"`，`data.issues[0].path` 指向出问题的 `members[i].target` / `rules[i].target`）。
- 返回：`{ group: RouteGroup, created: boolean }`。
- 成功后推送 `event.gateway.state`。

### 5.3 `groups.delete`

- 参数：`{ id: string }`。仍被其他组引用时 `-32001`（`data.referencedBy`）。
- 返回：`{ deleted: true }`。

### 5.4 `keys.list`

无参数。返回 `{ "keys": GatewayKey[] }`（原样；`keyHash` 是 SHA-256，不是明文）。

### 5.5 `keys.create`

- 参数：`{ name: string, allowedModels: string[], rpmLimit?: number, dailyTokenLimit?: number }`。
- 返回 `{ key: "sk-kgw-…", gatewayKey: GatewayKey }`。**明文 `key` 只在这一次返回**，之后任何方法都不再给出明文；`gatewayKey` 是落盘的记录，只含哈希。
- 明文格式：`sk-kgw-` + 32 位小写字母数字（`[0-9a-z]`），由 `crypto/rand` 生成。

### 5.6 `keys.update`

- 参数：`{ id: string, name?: string, enabled?: boolean, allowedModels?: string[], rpmLimit?: number | null, dailyTokenLimit?: number | null }`。
- `rpmLimit` / `dailyTokenLimit` 传 `null` 表示取消限制。**不允许**修改 `keyHash`、`prefix`、`plainHint`、`usedTokensToday`。
- 返回 `{ key: GatewayKey }`。

### 5.7 `keys.revoke`

- 参数：`{ id: string }`。`id: "internal"` 不可撤销（`-32001`），否则插件注册的 Kettu 供应商会失去 key。
- 返回：`{ revoked: true }`（该 key 从配置中删除）。

---

## 6. 实时日志与统计

### 6.1 `logs.recent`

- 参数：`{ limit?: number }`（1–200，默认 200）。
- 返回 `{ entries: LogEntry[] }`，按时间**倒序**（最新在前），来自内存 RingBuffer（容量 200）。

`LogEntry`：

```json
{
  "id": "l-1042",
  "ts": 1766500123456,
  "level": "info",
  "kind": "route",
  "requestId": "req-8a1f",
  "model": "group/main",
  "inProtocol": "anthropic",
  "outProtocol": "responses",
  "decision": { "...": "…RouteDecision…", "attempts": [ { "target": "codex/gpt-5.2-codex", "accountId": "plus", "status": 429, "latencyMs": 318, "error": "rate limited", "outcome": "cooldown" } ] },
  "latencyMs": 1204,
  "tokens": { "input": 1820, "output": 640, "cacheRead": 0, "cacheWrite": 0, "total": 2460 },
  "message": ""
}
```

- `level`：`debug | info | warn | error`。
- `kind`：`route`（一次路由决策与结果）| `convert`（协议转换）| `failover`（故障转移）| `auth`（网关 key / 上游鉴权）| `oauth` | `system`。
- `decision`：仅 `kind` 为 `route` / `failover` 时出现。`attempts[].outcome` 取 `ok | cooldown | failover | skipped`；Magpie 对齐后可选附 `restMs`（本次冷却毫秒数）、`restBy`（`credit | quota | rate | cooldown | backoff | retry-after | resets | window | overloaded | restricted | disabled | verify | off | rate-off`）、`restWhy`（`failCredit | failQuota | failRate | failOther | failSlow | ...`），供 UI 展示冷却原因（见 `docs/parity/routing.md §4.2`）。
- `decision` 新增可选 `affinity` 字段（Magpie 对齐，见 `docs/parity/routing.md §6.2`）：`{ mode, why, kept, last?, turn? }`，`why` 如 `off | first | gone | strict | resting | spent | session | turn | cache | cold | no-cache | order | back | hours | probe | measured | share | main | credits | busy`；不改变现有字段。
- 日志里**不得**出现任何凭证、上游响应正文全文（只留最多 500 字符的脱敏摘要）。

### 6.2 `stats.summary`

- 参数：`{ window?: "hour" | "day" | "all" }`（默认 `"day"`）。
- 返回：

```json
{
  "window": "day",
  "requests": 128,
  "errors": 3,
  "inputTokens": 412000,
  "outputTokens": 98000,
  "avgLatencyMs": 842,
  "byModel": [ { "model": "group/main", "requests": 120, "errors": 2, "totalTokens": 500000 } ],
  "byUpstream": [ { "upstreamId": "codex", "requests": 96, "errors": 1, "avgLatencyMs": 790 } ],
  "byKey": [ { "keyId": "internal", "requests": 120, "totalTokens": 500000 } ]
}
```

### 6.3 网关事件通知

| method | 触发 | `params` |
|---|---|---|
| `event.gateway.state` | 启动完成、监听变更、上游/路由组/密钥增删改 | `gateway.status` 载荷 + `modelCount` + `models`（对外模型 ID 列表） |
| `event.log.entry` | 每产生一条 `LogEntry` | 该 `LogEntry` |
| `event.oauth.completed` | OAuth 流程结束（成功或失败） | `{ flowId, upstreamId, accountId?, state: "completed" | "failed" | "expired", reason?, message? }` |

---

## 7. Kettu 供应商导出辅助

### 7.1 `kettu.exportInfo`

返回插件把网关注册成 Kettu 模型供应商所需的全部数据。

- 参数：`{ protocol?: "anthropic" | "chat" | "responses" | "gemini" }`（省略时取 `anthropic`）。
- 返回：

```json
{
  "provider": {
    "id": "kettu-gateway-anthropic",
    "name": "Kettu Gateway",
    "protocol": "anthropic",
    "baseUrl": "http://127.0.0.1:18425",
    "models": [ { "id": "group/main", "name": "主力组", "contextWindow": 400000, "reasoning": true } ],
    "keySetting": "loopbackKey",
    "auth": "bearer"
  },
  "loopbackKey": "sk-kgw-…",
  "importLinks": {
    "anthropic": "kettu://provider/import?data=…",
    "chat": "kettu://provider/import?data=…",
    "responses": "kettu://provider/import?data=…",
    "gemini": "kettu://provider/import?data=…"
  },
  "lanUrls": [ "http://192.168.1.23:18425" ]
}
```

字段约定：

- `provider.id`：`kettu-gateway-<protocol>`（示例为 `kettu-gateway-anthropic`）。每个协议一个供应商，ID 注册后不再改变。
- `loopbackKey`：内部专用网关 key（配置中 `id: "internal"`）的**明文**。网关启动时若不存在则生成。`allowedModels: ["*"]`，不受 `rpmLimit` / `dailyTokenLimit` 限制。
- `provider.keySetting` 恒为 `"loopbackKey"`：插件清单必须声明一个 `key: "loopbackKey"`、`type: "secret"` 的设置（见 §7.3）。
- `provider.models`：网关对外暴露的全部模型，**元素是 `ProviderModel` 对象**（不是裸 ID 字符串）：`{ id, name?, contextWindow?, maxOutputTokens?, reasoning? }`（`types.ProviderModel`，见 `gateway/internal/types/rpc.go` 与 `packages/plugin-api/index.d.ts` 的 `ProviderModelInput`），最多 500 个。顺序固定为：① 启用的路由组 `group/<id>`（`name` = 组 `name`，`contextWindow` = 组 `context` 或成员最大窗口，`maxOutputTokens` = 组 `output` 或成员最大输出，`reasoning` = 任一成员 `reasoning`）；② 启用上游的自动聚合 `auto/<model>`（按 `alias` 优先去重，取首个上游的模型元数据）；③ 启用上游直连 `<upstreamId>/<model>`（`id` 取 `alias` 优先、`name` 取 `m.Name` 或该 key）。同一 `id` 只出现一次；达到 500 个后截断。**当前 Go 实现**（`gateway/internal/proxy/network.go:63-149`）已按上述顺序输出对象，但 `group/<id>` 与 `auto/<model>` 仅填 `id`/`name`（`reasoning`/`contextWindow`/`maxOutputTokens` 待补，见 `docs/parity/routing.md §7.2`）；Tier 2 与宿主对缺省字段按「未知」处理。
- `importLinks.<protocol>`：`kettu://provider/import` 链接，供不带插件的环境（如另一台设备上的 Kettu）手动导入；含 loopback key，**按机密对待**（不要写日志、不要进剪贴板历史以外的任何地方）。
- `lanUrls`：仅当 `lanEnabled` 为 `true` 时非空。

`importLinks.<protocol>` 的精确格式（与 `buildImportLink` 一致）：

1. `data`：`base64url(无填充, UTF-8 JSON)`，JSON 为
   ```json
   { "name": "Kettu Gateway", "auth": "bearer", "baseUrl": "http://127.0.0.1:18425",
     "endpoints": { "<protocol>": "http://127.0.0.1:18425" },
     "models": ["group/main", "auto/gpt-5.2", "openai/gpt-5.2"],
     "key": "sk-kgw-…" }
   ```
   其中 `endpoints` 只含该链接对应的一个协议键；`models` 是 `provider.models[].id` 的字符串数组（最多 500 个）。
2. 查询串（与 `data` 同时给出，供不解析 `data` 的宿主直接读取）：`name`、`auth`（恒 `"bearer"`）、`<protocol>`（= `baseUrl`）、`models`（逗号分隔的模型 ID；为空时省略）、`data`（上述编码）。`key` 不放查询串和 fragment（宿主按 §7.2 读 `data.key` 即可），以免明文出现在 URL 副本中。
3. 四个协议（`anthropic`、`chat`、`responses`、`gemini`）各生成一条，`baseUrl` 相同（均为网关 origin，无路径）。Tier 2 注册时每个协议调用一次 `providers.register`，`id = kettu-gateway-<protocol>`。

`provider.models` 与 `providers.register` 的模型映射规则（Kettu 宿主 `ProviderRegistration.models: (string | ProviderModelInput)[]`）：

- `ProviderModelInput = { id: string; name?: string; contextWindow?: number; maxOutputTokens?: number; reasoning?: boolean }`，与 `types.ProviderModel` 同形；Tier 2 原样透传 `exportInfo.provider.models`（≤500），不做改名。
- Kettu 模型选择器显示 `name ?? id`，按 `id` 调用网关；`contextWindow`/`maxOutputTokens`/`reasoning` 用于显示与推理级别提示。
- 网关 `GET /v1/models` 返回的每个元素应至少含 `id`、`object: "model"`、`created`、`owned_by`、`display_name`（可选 `type`、`created_at`、`reasoning`、`context_window`/`context_length`/`max_input_tokens`、`max_output_tokens`）；外壳 `{ "object": "list", "data": [...] }`，可选 `has_more: false`、`first_id`、`last_id`。

### 7.2 导入链接格式（宿主）

宿主只接受 `kettu://provider/import?<query>`（主机名 `provider`，路径 `/import`，大小写不敏感，尾部 `/` 忽略，整条不超过 16384 字符）。识别以下参数：

| 参数 | 含义 |
|---|---|
| `name` | 供应商名称 |
| `auth` | `bearer` / `x-api-key` / `none` |
| `baseUrl`（或 `url`） | 单一端点地址 |
| `anthropic` / `chat`（或 `openai`）/ `responses` / `gemini` | 各协议端点地址 |
| `models` | 逗号分隔的模型 ID 列表 |
| `headers` | 自定义请求头（JSON 对象） |
| `key`（或 `apiKey` / `api_key`） | API Key |
| `data` | 以上各项的 base64url JSON 兜底（`{name, auth, baseUrl, endpoints:{…}, models:[…], headers, key}`） |

- 端点必须是 `http` / `https`，**不能含用户名密码**。
- `key` 也可以放在 `#fragment`（`#key=…`），宿主优先读 fragment。
- 模型 ID 会去掉 `models/` 前缀、去重、最多 500 个。

网关生成的链接把全部内容放在 `data`（base64url），并**同时**带上 `name`、`auth`、对应协议端点与 `models` 查询参数。

### 7.3 Tier 2 → 宿主：`kettu.syncRegisteredProvider`

把网关注册为 Kettu 模型供应商。Tier 2 先调 `kettu.exportInfo`，再依次：

1. 确保 loopback key 已写入插件的 `secret` 设置：
   - `settings.get("loopbackKey")`（宿主：`settings.get` 对 secret 失败）→ 直接 `settings.secret("loopbackKey")` 读取当前值。
   - 值为空时，用 `system.clipboard.write(loopbackKey)` + `ui.toast` 提示用户到插件设置里粘贴保存；用户保存后宿主发 `settings.changed`（`{ key: "loopbackKey", secret: true }`），Tier 2 收到后再重试。
   - **宿主没有 `settings.set`**：脚本不能替用户写设置。
2. `providers.register(provider)`（已注册过则 `providers.update`）。宿主返回 `{ provider: "<pluginId>-kettu-gateway-<protocol>" }`（宿主用 `<pluginId>-<id>` 作为供应商 ID）。

宿主对 `providers.register` 的校验（Tier 2 必须满足，否则调用失败）：

- `id`：`^[a-z0-9][a-z0-9_-]{0,47}$`，且此后不可更改。
- `protocol`：`anthropic | chat | responses | gemini` 之一；**一次只能注册一个协议**（一个供应商一条 `baseUrl`）。要同时支持多种协议，就注册多个不同 `id` 的供应商（如 `kettu-gateway-anthropic`、`kettu-gateway-chat`）。
- `baseUrl`：不能带用户名密码、`?`、`#`；**必须是公网 https，或者与用户在插件 `url` 设置里填写的某个来源完全一致**（需要 `network.custom` 权限）。本机 `http://127.0.0.1:<port>` 只有在用户把该地址填进插件的 `url` 设置后才被接受——所以插件清单要有一个 `type: "url"` 的设置（建议 `key: "gatewayOrigin"`），页面在首次同步失败时引导用户填入 `http://127.0.0.1:<port>`。
- `models`：1–500 个，ID 不得重复（≤256 字符）。
- `keySetting`：必须是插件清单里 `type: "secret"` 的设置的 key；密钥值只来自用户填写的设置，宿主不提供写入接口。
- `auth`：`bearer`（默认）或 `x-api-key`。

宿主如何拼接请求地址（网关必须按此提供路由）：

| protocol | 请求 | 路径 |
|---|---|---|
| `anthropic` | `POST` | `<baseUrl>/v1/messages`（`baseUrl` 以 `/v1` 结尾时为 `<baseUrl>/messages`） |
| `chat` | `POST` | `<baseUrl>/chat/completions` |
| `responses` | `POST` | `<baseUrl>/responses` |
| `gemini` | `POST` | `<baseUrl>/<version>/models/<model>:generateContent`（`<version>` 取 `baseUrl` 末段，缺省 `v1beta`） |

其中 `<baseUrl>` 是 Kettu 规范化后的地址（去掉尾部 `/`，去掉误粘的操作后缀如 `/messages`、`/chat/completions`、`/responses`、`/models`）。网关注册的 `baseUrl` 是 `http://127.0.0.1:<port>`（无路径）。

网关对外的 HTTP 路由（与上表逐一对应，`<m>` 为模型 ID）：

| 方法与路径 | 协议 | 说明 |
|---|---|---|
| `POST /v1/messages` | anthropic | |
| `POST /chat/completions`、`POST /v1/chat/completions` | chat | |
| `POST /responses`、`POST /v1/responses` | responses | |
| `POST /v1beta/models/<m>:generateContent` | gemini | 非流式 |
| `POST /v1beta/models/<m>:streamGenerateContent` | gemini | 流式（`?alt=sse`），按 SSE 返回 |
| `GET /v1/models` | — | `{ "data": [ { "id": "<m>", … } ] }` |
| `GET /v1beta/models` | — | `{ "models": [ { "name": "models/<m>", … } ] }` |

网关对其他客户端同样接受带 `/v1` 前缀的 chat / responses 路径。

鉴权头（网关据此校验 loopback key）：

| protocol | 头 |
|---|---|
| `anthropic` | `x-api-key: <key>`（`auth: "x-api-key"`）或 `Authorization: Bearer <key>`；另带 `anthropic-version: 2023-06-01` |
| `chat` / `responses` | `Authorization: Bearer <key>` |
| `gemini` | `x-goog-api-key: <key>` |

「测试供应商」时宿主还会 `GET <baseUrl>/v1/models`（anthropic / chat / responses；`baseUrl` 以 `/v\d+` 结尾时为 `<baseUrl>/models`）或 `GET <baseUrl>/<version>/models?pageSize=1000`（gemini），响应为 `{ "data": [...] }` 或 `{ "models": [...] }`（gemini 的 `name` 形如 `models/<id>`）。网关必须实现 `GET /v1/models`。

### 7.4 Tier 2 → 宿主：`kettu.openExternal`

打开外部链接或复制链接。

- 输入（页面 → Tier 2）：`{ url: string, mode: "open" | "copy" }`。
- `mode: "open"`：调 `system.open(url)`。**宿主 `system.open` 只接受 `http` / `https` / `mailto`**（且必须在用户点击后 5 秒内、每次点击一次）。因此：
  - OAuth 登录页（`authUrl` / `verificationUri`）可以直接打开。
  - `kettu://provider/import?...` **不能**用 `system.open` 打开。`mode: "open"` 遇到 `kettu:` 链接时，Tier 2 改为 `system.clipboard.write(url)` + `ui.toast`（提示已复制，请到 Kettu「添加供应商」粘贴导入），并在结果里返回 `{ opened: false, copied: true, reason: "scheme_not_openable" }`。
- `mode: "copy"`：`system.clipboard.write(url)`，返回 `{ opened: false, copied: true }`。
- 返回：`{ opened: boolean, copied: boolean, reason?: string }`。

### 7.5 Tier 2 → 宿主：`kettu.importProvidersDraft`

读取 Kettu 已有的模型供应商，作为新建上游的预填草稿。

- Tier 2 调 `providers.list`（需要 `providers.read` 权限）。宿主返回的是**脱敏摘要**（无 key、无自定义头）：

```ts
{ id, name, kind: 'preset' | 'custom' | 'local' | 'plugin', presetId: string | null, isLocal: boolean,
  endpoints: Partial<Record<'anthropic' | 'chat' | 'responses' | 'gemini', string>>, models: string[] }
```

- Tier 2 转成草稿返回页面：

```json
{ "drafts": [ { "name": "OpenAI", "presetId": "openai", "isLocal": false, "protocols": { "chat": "https://api.openai.com/v1", "responses": "https://api.openai.com/v1" }, "models": ["gpt-5.2"], "authType": "api_key" } ] }
```

- 草稿**不含** API Key：用户必须自己粘贴。`kind: "plugin"` 且属于本插件的供应商（宿主 ID 形如 `<pluginId>-kettu-gateway-<protocol>`）从草稿中排除。

### 7.6 宿主能力对实现的限制

| 宿主能力 | 约束 | 影响 |
|---|---|---|
| `files.*` | 读不到「Kettu 自己的数据与其他插件、仓库 `.git`、系统和各工具保存密钥与登录信息的位置」 | 读取 `~/.codex/auth.json` 等凭证只能由网关做（§4.5） |
| `settings.*` | 只有 `settings.get` / `settings.secret`；没有写入 | loopback key 必须由用户粘贴到设置里 |
| `system.open` | 仅 `http` / `https` / `mailto` | `kettu://` 链接只能复制 |
| `providers.register` | 一次一个协议；`baseUrl` 须公网 https 或用户填写的 `url` 来源 | 需要 `url` 设置；多协议要注册多个供应商 |
| 页面 | 无网络、无 `kettu.call`；只能 `postMessage` / `onMessage` | 一切宿主与网关调用都经 Tier 2 |
| `ui.postMessage` | 单条 ≤ 1 MB；瞬时总量 ≤ 8 MB；返回送达的页面数 | `logs.recent` 一次最多 200 条，Tier 2 可按需分批 |

---

## 8. UI ↔ Tier 2 消息桥

### 8.1 页面 → Tier 2

页面用 `kettu.postMessage(msg)`；Tier 2 在 `kettu.on('ui.message', …)` 收到 `{ view, params, locale, context?, subject?, frame, message }`。

```json
{ "type": "rpc", "reqId": "p-41", "method": "groups.save", "params": { "id": "main", "…": "…" } }
```

| 字段 | 约定 |
|---|---|
| `type` | 固定 `"rpc"` |
| `reqId` | 页面生成的字符串，页面内唯一（建议自增序号 `"p-<n>"`） |
| `method` | 下列之一 |
| `params` | 与该方法对应；可省略 |

Tier 2 支持的方法：

| method | 去向 | 说明 |
|---|---|---|
| `gateway.status`、`gateway.updateServer`、`upstreams.*`、`oauth.*`、`groups.*`、`keys.*`、`logs.recent`、`stats.summary`、`kettu.exportInfo` | 原样转发给网关 JSON-RPC | Tier 2 不改写 `params`，不解释 `result` |
| `kettu.importProvidersDraft` | Tier 2 调 `providers.list` | §7.5 |
| `kettu.syncRegisteredProvider` | Tier 2 调 `kettu.exportInfo` + `providers.register/update` | §7.3；参数 `{ protocol?: string }` |
| `kettu.openExternal` | Tier 2 调 `system.open` / `system.clipboard.write` | §7.4 |

Tier 2 对每个 `type: "rpc"` 的消息**必须**恰好回一条 `rpc.result`（即使失败）。宿主要求监听器在 115 秒内作答，每个页面最多 100 条未作答的消息；所以耗时的事（OAuth 登录、测试上游）都走异步流程，由页面轮询或等待事件，不在一次 `rpc` 里等到底。

### 8.2 Tier 2 → 页面

Tier 2 用 `kettu.call('ui.postMessage', msg, { frame })`（回答某个页面时带 `frame`；主动广播时用 `{ view }` 或省略）。页面用 `kettu.onMessage(listener)` 接收。

**RPC 结果**：

```json
{ "type": "rpc.result", "reqId": "p-41", "ok": true, "result": { "group": { "…": "…" }, "created": false } }
```

```json
{ "type": "rpc.result", "reqId": "p-41", "ok": false, "error": { "code": -32602, "message": "…", "data": { "field": "members[0].target" } } }
```

**服务端推送事件**：

```json
{ "type": "event", "event": "gateway.state", "data": { "running": true, "port": 18425, "…": "…" } }
```

| event | data | 来源 |
|---|---|---|
| `gateway.state` | §6.3 的 `event.gateway.state` 载荷 | 网关 |
| `log.entry` | 一条 `LogEntry` | 网关 |
| `oauth.completed` | §6.3 的载荷 | 网关 |
| `host.settings` | `{ key, secret, value }` | 宿主 `settings.changed`（仅 `loopbackKey` 相关时转发） |

### 8.3 通用约定

- 所有消息都是 JSON 对象，`type` 字段区分种类；未知 `type` 静默忽略。
- 页面在 `onMessage` 注册之前收到的消息由宿主保留，注册后补发；页面启动后应先发一次 `gateway.status` 拉全量状态。
- 页面不得假设事件的到达顺序与请求顺序一致；状态以 `gateway.state` 为准。
- 单条消息 ≤ 1 MB。
- 错误文案面向用户，用中文（`locale` 为 `zh-CN` 时）或英文。
