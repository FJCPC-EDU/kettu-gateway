# Magpie 添加供应商弹窗 / 卡片 / 路由组编辑器 字段清单（UI Fields Parity）

> 本文是 **v0.3「Kettu 的 Magpie」阶段 0** 的冻结契约之三：把 Magpie 的「添加供应商」入口、订阅登录面板、预设/自定义供应商编辑器、账号池与路由组编辑器的**每一个字段、控件和文案**对应到 Kettu Gateway 面板（`plugin/sh.kettu/ui/index.html`）与契约（`docs/contracts/config-schema.json`）里的字段。
>
> - Magpie 源码基准：`https://github.com/yetone/magpie` 本地克隆 `4a359a7a6e7172ebfb11b539c80377bd4b443ba8`。
>   - 供应商页/添加弹层/编辑器：`magpie:internal/gui/assets/app.js`（`renderAdd` 7329、`drawEditor` 9745、`renderRouting` 12591、`renderFallback` 12673、`renderModels` 11612、`headerEditor` 8607、`renderSigning` 13243、`renderAccounts` 13577、`renderKeyAccounts` 14984）。
>   - 路由组编辑器：`magpie:internal/gui/assets/plugins/routing/client.js`（`ROUTE_OPTS` 8908、`GROUP_ROUTE_OPTS` 8912、`AFF_OPTS` 8915、`SINK_OPTS` 8918、`savedOf` 9441、`editDraftOf` 9457）。
>   - 文案：`magpie:internal/gui/assets/i18n.js`（英文字符串为 key，中文翻译在 `zh`/`zh-TW` 段）。
>   - 截图：官方仓库 `magpie:docs/screenshots/` 仅含 `font-settings.png`；README 中的界面展示图来自发布页。本文以源码为唯一事实来源（文案与控件顺序均按 `app.js` 实际 `field(...)`/`segs(...)` 调用顺序）。
> - Kettu 侧现状：`plugin/sh.kettu/ui/index.html`（`PRESETS` 776、`openUpstreamEditor` 2252、`renderUpstreamModal` 2402、`openGroupEditor` 2281、`renderGroupModal` 2582、`renderUpstreamCard` 1773、`renderGroupCard` 1903、OAuth 弹窗 2360-2392）。
> - 配套：[`upstreams.md`](./upstreams.md)、[`routing.md`](./routing.md)。

---

## 1. 添加入口：Magpie「Add provider」弹层（Add Sheet）

Magpie 在 Providers 页顶部固定条（`#pvHead`）放搜索框、`Select`、`Hide accounts`、**`Add provider`**（`addfloat.js:1-15`）。点击打开 `#addSheet`（`renderAdd` `app.js:7329-7525`）。Kettu 对应「上游与订阅」Tab 的 `+ 添加 API 上游` 按钮（`index.html:1703`）与 `从 Kettu 导入`、`发现本机 CLI` 按钮。

### 1.1 弹层头部

| Magpie 控件 | 文案（key / 中文） | 行为/数据 | 源码 |
|---|---|---|---|
| `Back to added` 返回 | `Back to added providers` / 返回已添加 | 关闭添加层 | `app.js:7352-7359` |
| 搜索框 `Find a vendor, or paste a URL and key…` | 搜索预设（按 `name`、`id`、host、`note`） | 实时过滤；贴 URL+key 时 `setupPaste`（`app.js:6461`）识别后直接打开自定义编辑器并预填 | `app.js:7365-7377`；`setupPaste` 6461 |
| `Custom provider` 按钮 | `Custom provider` / 自定义供应商（悬浮提示 `any OpenAI or Anthropic compatible URL`）；无匹配时 `Add it as a custom provider` | 打开空白自定义供应商编辑器（`reEdit({custom:true})`） | `app.js:7379-7384, 7512-7516` |
| `Import…` 按钮 | `Import…` / 导入…（`Bring over providers set up in other apps`） | 从其它应用导入（`openImportApps`）；Kettu 对应 `kettu.importProvidersDraft`（`rpc-protocol.md §7.5`） | `app.js:7385-7388` |
| `More in Plugins` | `More in Plugins` | 跳 Plugins 页（Kettu 无对应，忽略） | `app.js:7539-7549` |

### 1.2 弹层分区（tiles 顺序）

| 分区标题（EN / ZH） | 副标题 | 内容来源 | 源码 |
|---|---|---|---|
| `Partners` / 赞助商 | `magpie's sponsors` | 付费赞助预设（`providers.presets` 中 `kind === "partner"`）；Kettu 不需要 | `app.js:7419-7447` |
| `Subscriptions` / 订阅 | `sign in, no key` | `SUBS` 列表（`app.js:12754-12788`）：`Claude`、`ChatGPT`、`ChatGPT API`、`Cursor`、`Grok`、`Copilot`、`ZCode`、`WorkBuddy`、`WorkBuddy AI`、`Command Code`、`Qoder`、`Qoder CN`、`Devin`、`Zed`、`Factory`、`Xiaomi MiMo`、`Kiro`、`Gemini CLI`、`Antigravity` | `app.js:7448-7456`；`SUBS` 12754 |
| `From plugins` | `signed in by an OpenCode plugin or a pi package` | 插件提供的订阅 | `app.js:7458-7464` |
| `Removed from magpie` | `still signed in` | 已移除但仍有登录的供应商，可 `Add it back` / `Sign out…` | `app.js:7467-7489` |
| `Vendors` / 厂商 | `the makers' own APIs` | `PresetDef.Kind == "vendor"`；中国区与全球版同一行（`pairTile`，`app.js:7610`） | `app.js:7492-7496`；`tile` 7653 |
| `Relays` / 中转 | `one key, many vendors` | `Kind == "relay"` | 同上 |
| `On this machine` | （无） | `Kind == "local"`（`NoKey: true`） | 同上 |
| `Another computer's magpie` | `shared on its network` | `Kind == "remote"`（`remote-magpie`） | 同上 |
| 无匹配 | `Nothing called "{q}".` + `Add it as a custom provider` / `look for a plugin` | — | `app.js:7510-7518` |

**Kettu 侧对齐要求（v0.3 添加供应商弹窗）**：

1. 弹窗顶部：标题「添加供应商」，分区按 Magpie 顺序：**Subscriptions（订阅）** → **Vendors（厂商）** → **Relays（中转）** → **On this machine（本机）** → **Custom provider（自定义供应商）** → **Import from Kettu（从 Kettu 导入）**（Kettu 已有 `openKettuDraftsModal`，`index.html:1705`）。
2. 预设卡片（tile）字段：`Icon`、`Name`、可选 `Note`（一行说明，如 `Gemini Developer API`、`Membership`），点击进入该预设的编辑器；若预设自带 `Regions`（如 `stepfun` 的 `Step Plan`/`Pay as you go`），在编辑器顶部以分段控件选区域。Kettu 的 `PRESETS`（`index.html:776-787`）当前为 10 项且无 `kind`/`note`/`regions`/`noKey`/`keysUrl`/`website`/`headerHints` 字段，需扩为 `upstreams.md §2` 的完整结构（至少覆盖 Magpie `presets.go:256-1076` 的 `KindVendor`/`KindRelay`/`KindLocal` 全量，`Decide`-only 预设隐藏）。
3. 订阅卡片字段：`Icon`、`Name`、`plans`（副标题，如 `Pro · Max · Team`）、`risk` 标记（首次添加风险提示，`app.js:12897-12899`）、`hint`（如 `For accounts on qoder.com, the international site.`）、`sites`（多站点如 ZCode）。Kettu v0.3 订阅卡片限 4 种 `authType`：`Claude`、`ChatGPT`（Codex）、`Copilot`、`Gemini CLI`（+ 本机 CLI 发现/导入 `oauth.discoverLocal`）。
4. `Import…` → Kettu `从 Kettu 导入`（`providers.list` 草稿，`rpc-protocol.md §7.5`）。

---

## 2. 订阅登录面板（Sign-in Sheet）

`renderSigning(sub)`（`app.js:13243-13340`）与状态机 `startSignIn`（`app.js:12890-12940`），状态字段见 `SignInState`（`magpie:internal/provider/signin.go:60-98`）。Kettu 对应 `startOAuthFlow` + `type: 'oauth'` 弹窗（`index.html:1350-1360, 2360-2392`）。

| 阶段 `SignInState.state` | Magpie 显示 | 字段/控件 | 源码 | Kettu 对应（`rpc-protocol §4`） |
|---|---|---|---|---|
| `risk` | 风险确认卡（厂商风控提示，如 Claude `Anthropic may suspend or ban a Claude account it sees used outside its own apps`；`google.go:118-126`） | 确认/取消 | `app.js:13247`；`signin.go:88-92` | 弹窗首屏提示（可加） |
| `where` | 选择登录位置（本机浏览器/远程页面） | — | `app.js:13247` | 不需要（Kettu 本机） |
| `site` | ZCode 等选站点 | — | `app.js:13248` | 不支持（无 ZCode） |
| `ghe` | Copilot Enterprise 站点输入（`<name>.ghe.com`） | 文本输入 | `app.js:13249`；`copilot_ghe.go:24-45` | 缺口（G5） |
| `starting`/`waiting`（浏览器 PKCE） | 「Finish signing in to {name} in your browser」/「magpie opened the sign-in page. The account shows up here as soon as you're done.」；链接 `<code>{url}</code>` + `Open again`/`Copy link` | `url`、`code?`、`pasteCallback?`（回调端口被占时 `callbackBlocked: reserved | busy` 并提示粘贴回调地址/代码，`app.js:13357-13365`；`signin.go:92-100`） | `app.js:13280-13340`；`signin.go:92-100` | `oauth.start` 返回 `kind: "browser_pkce"`, `authUrl`；`oauth.poll` 返回 `pending` 时带 `authUrl/expiresIn/interval`；Kettu 缺 `pasteCallback`/`callbackBlocked`（Codex 固定端口 1455 被占时需要，见 `upstreams.md` G6） |
| `waiting`（Device Flow） | 「magpie opened GitHub's device page. Enter this code there; the account shows up here as soon as you're done.」；`devcode` 显示 `code`（如 `ABCD-1234`）+ 自动复制一次（`copyCodeOnce` `app.js:12862-12886`）+ `Copy` 按钮；`Open again` | `url`（`verification_uri`）、`code`（`user_code`） | `app.js:13280-13325`；`signin.go:60-90` | `oauth.start` 返回 `kind: "device_code"`, `verificationUri`, `userCode`, `expiresIn`, `interval`；Kettu 弹窗已显示 `userCode` + 「复制并打开浏览器」按钮（`index.html:2370-2375`），需补自动复制与 `Open again`/`Copy link` |
| `token` | Claude setup-token 输入（`claudeTokenSheet`） | `sk-ant-oat…` | `app.js:13250`；`claude_setup_token.go:78-95` | `oauth.start` 的 `cli_claude` 走 `local_import`（读 `~/.claude/.credentials.json`）；可扩展「粘贴 setup-token」 |
| `installing` | 「Installing {cli}…」+ 进度 | — | `app.js:13268-13280` | 无（Kettu 不自动装 CLI） |
| `done` | 自动打开账号编辑器（`signedIn` `app.js:12970-12990`） | — | `app.js:12970-12990` | `event.oauth.completed` → 刷新 `upstreams.list` 并打开该上游的账号池 |
| `failed` | 「Sign-in didn't finish」+ 原因 + `Try again`/`Cancel`；`afterPage` 时「You signed in on {name}'s page, but magpie couldn't get the account」 | `error`、`afterPage` | `app.js:13252-13266` | `oauth.poll` `state: "failed"` + `reason`/`message`；Kettu 缺 `afterPage` |
| `export`/`import`/`importing`/`imported` | 从文件导入/导出账号（`renderLoginImport`） | — | `app.js:13251` | Kettu 对应 `oauth.discoverLocal` + `local_import` |

**订阅登录弹窗必须包含的控件（对齐）**：`userCode`（等宽大号）、`verificationUri`/`authUrl` 的「复制并打开浏览器」与「复制链接」、自动复制一次 device code、`Cancel`（调 `oauth.cancel`）、等待状态文案、失败重试按钮、过期倒计时（`expiresIn`）。Kettu `index.html:2360-2392` 已有 `userCode/verificationUri/authUrl` 三种展示与取消；需补：自动复制、`Open again`、倒计时、`callbackBlocked`/粘贴回调地址入口（Codex 1455）、`afterPage` 提示。

---

## 3. 供应商编辑器（Provider Editor）

`drawEditor(p, presetID)`（`app.js:9745-10890`）同时服务「新建预设」「新建自定义」「编辑已有」。字段顺序如下（`field(...)` 调用顺序）：

### 3.1 头部

| 字段 | 控件 | 行为/说明 | 源码 | Kettu 对应字段 |
|---|---|---|---|---|
| 图标 + 标题 | `icon(p.icon / pr.icon)` + 名称（新建预设显示预设名；自定义显示 `Custom provider`） | — | `app.js:9782` | `iconDataUrl`（自定义）/ `presetId`（预设，UI 渲染内置 SVG） |
| 官网链接 | `hostOf(site) ↗`，点击 `open` | 预设 `Website` / 自定义 `hostSite` | `app.js:9784-9791` | 无（UI 元数据可加 `website`） |
| 启用开关 | `providerSwitch(p)`（已有供应商） | 停用后不发给 agent | `app.js:9793` | `enabled` |
| 区域分段（预设带 Regions，新建时） | `Global` / `China`（`pair`）；或 `Regions` 组合 | 切换 `editing.preset`、重置端点 | `app.js:9808-9834` | 无（导入时取默认区，或编辑器选区域写回 `protocols`） |
| 已接入的 agents | chips（`Agents`） | 显示哪些 agent 当前指向此供应商 | `app.js:9838-9857` | 无（Kettu 侧是 `providers.register`） |
| `Name` | 文本框 | 新建预设默认 `preset.Name`；可选 `e.g. {name} · Work` | `app.js:9861-9870, 9898-9903` | `name` |
| `ID` | 文本框（已有供应商可改） | `slug(draft.id)`；下方提示「Agents pick its models as {id}/…」 | `app.js:9911-9930` | `id` |

### 3.2 端点与协议（自定义 / 预设）

| 字段 | Magpie 控件与取值 | 说明 | 源码 | Kettu 字段/控件 |
|---|---|---|---|---|
| `Base URL`（自定义） | 分段 `API`：`OpenAI compatible`（`openai`，`…/v1 — chat completions, and responses when the vendor has it`）、`OpenAI Responses`（`responses`）、`Anthropic compatible`（`anthropic`，`the root URL, what ANTHROPIC_BASE_URL would take`）、`Gemini compatible`（`gemini`，`…/v1beta — Google's Gemini API (generateContent), or one that answers as it does; the key goes in x-goog-api-key`）、`System One`（`decide`）；下方 URL 输入框 + `Detect` 按钮（`detectAPIs` 自动探测哪些协议可用，`useDetected`） | 每个协议保留自己的 URL（`draft[apiField[api]]`）；切协议不丢另一协议的 URL；`apiField` 映射见 `app.js:9875-9905` | `app.js:9871-9980`；`API_NAMES` 15553；`detectAPIs` 11259 | `protocols` 对象 `{chat, responses, anthropic, gemini}` 四个输入框（`index.html:2464-2481`）；缺 `detect` 探测；Anthropic 占位应为 `.../v1`（与 Go 一致，见 `upstreams.md` G1） |
| `Endpoint`（Azure 预设） | 单个 URL 输入（`https://{resource}.openai.azure.com/...`） | `pr.Endpoint` 提示 | `app.js:10138-10145` | 无（v0.3 可不含 Azure） |
| `Server address`（本地预设） | 地址输入（`http://localhost:11434` 等），移动各协议 URL 的 host/port 保留路径 | `pr.Kind == "local"` | `app.js:10151-10170` | 无（本机预设直接用 `protocols` 四个 URL） |
| `Endpoints` 测试行 | 每个协议一行 `code`（URL）+ 测试结果槽；`Test` 按钮「Send a tiny request through each endpoint」 | 每个协议独立测 | `app.js:10085`；`renderEndpoints` 11226-11253 | Kettu 卡片按钮 `测试` 走 `upstreams.test`（单个模型）；编辑器内无端点测试 |
| 订阅账号的来源说明 | `Endpoints` 行（只读 URL） | 订阅供应商不支持手改端点（`app.js:10085`） |  | Kettu 订阅上游的 `protocols` 可手填覆盖（`rpc-protocol §3.2`），保留 |

### 3.3 API Key / 账号池

| 字段 | Magpie 控件 | 说明 | 源码 | Kettu 字段/控件 |
|---|---|---|---|---|
| `API key` | 密码框 + 显隐眼睛 + `keyLink`（`Get a key` 跳 `KeysURL`）；占位：已有 key `{masked} · paste a new key to replace it`、预设 `pr.keyHint`、无 key 本地 `optional for local servers`、默认 `paste an API key` | 支持粘贴**多个 key**（逗号/换行分隔）：第一个为当前 key，其余自动加入该供应商的 `Keys` 账号池；粘贴 curl 命令时 `curlOf` 自动填 Base URL/协议/key/model（`fromCurl` `app.js:10186-10220`） | `app.js:10174-10224` | `apiKey` 密码框 + 清除按钮（`index.html:2455-2466`）；缺：多 key 批量粘贴、curl 解析、key 显隐、`Get a key` 链接、`apiKeyKeepHint` |
| Key 名称 | `Name (optional), e.g. Team`（第一个 key 的备注，非 local/noKey） | `draft.keyName` | `app.js:10276-10285` | 无（Kettu 用 `accounts[].label`） |
| `Key header`（第三方 Anthropic） | 分段 `Both`（默认）/ `x-api-key` / `Authorization: Bearer`；仅当有 `anthropic` 端点且非 `anthropic.com`/Bedrock/Azure 时显示 | `Provider.AuthHeader` | `app.js:10362-10372`；`authheader.go:15-21` | 无（契约新增 `authHeader`，见 `upstreams.md` G2f） |
| `Accounts`（多 key/多账号列表） | 行：`dot`（启用勾）+ 名称 + plan chip + 权重（仅 `weight` 路由时显示）+ 眼（隐藏）+ `Use`/`Make first`/`Remove`；`renderAccounts`（订阅）/ `renderKeyAccounts`（多 API key） | 订阅账号：勾选启用（`on`）、设为第一个（`active`）、暂停、移除（`Remove`/`Sign out`）、重新登录（`Sign in again`，过期/被拒时）、`Copy to…`；API key 列表：`Add key`、`Use`、`Remove`、`Weight` 数字 | `app.js:13577-13700`（账号）/ `14984-15080`（key 列表） | Kettu：卡片里只读展示 `accounts[]`（`index.html:1856-1888`），无账号增删改/启停/权重/设为第一/重新登录；编辑器无账号池编辑（`d.accounts` 原样保存）。**v0.3 需新增**：账号池行（`label`、`weight`、`enabled`、冷却状态、配额条、`quotaInfo.plan`、`cooldownUntil`、按钮：测试该账号 `upstreams.test{accountId}`、重新登录 `oauth.start{accountId}`、启用/停用、删除） |
| 订阅登录按钮 | 账号区下方「Add account」/ 对应登录入口 | 走 `renderSigning` | `app.js:13577-13700` | 卡片顶部「OAuth 登录」按钮 + `oauth.discoverLocal` 导入列表（`index.html:1709-1768`），已有；缺账号级「重新登录」 |

**账号池卡片（`renderUpstreamCard`，Kettu `index.html:1773-1890`）对齐检查表**：

| 显示项 | Magpie | Kettu 现状 | 对齐动作 |
|---|---|---|---|
| 上游名称 | `p.name` | `u.name` | ✓ |
| 上游 ID/预设 | `p.id`、图标 | `u.id`、`authType` badge | 增加 `presetId` 图标、`enabled` 徽标已 ✓ |
| 协议徽标 | `protos`（p.speaks） | `protocols` keys | ✓ |
| 当前策略 | `renderRouting(p)` 的当前 `routing` / `affinity` 文案（`app.js:12591-12672`） | 账号池策略 `u.accountStrategy`（`index.html:1857`） | 增加 strategy/affinity 人类可读文案（见 §4.2） |
| 模型数 / 模型 chips | `renderModels(p)`（chips，可右击测试单个模型、显示 images/reasoning 标记） | `models.slice(0,16)` 的 `code-pill`（`index.html:1836-1843`） | 保留；补 `reasoning`/`contextWindow` 展示；模型项支持 `name`、`maxOutputTokens` 编辑（Kettu 编辑器目前只有 id/alias/contextWindow/reasoning，缺 `name`、`maxOutputTokens`） |
| 账号/Key 池行 | `renderAccounts`：启用勾、名称、plan、权重、配额窗口条（`5h 69%` 等）、冷却倒计时、眼（隐藏）、`⋯` 菜单（Remove/Sign in again/Test/设为第一） | 只读子卡片：`label`、`weight`、`quotaInfo.plan`、`quotaInfo.windows[]` 进度条、冷却 badge（`index.html:1859-1888`） | 补齐按钮与编辑；配额窗口条已 ✓ |
| 测试/拉取模型/编辑/删除 | 卡片底部操作 | `测试`/`拉取模型`/`编辑`/`删除` 四按钮（`index.html:1801-1834`） | ✓（`upstreams.test` / `upstreams.fetchModels`） |
| 健康/冷却状态 | `Rest` 原因文案（`routing/client.js:1144-1186`） | `acc.cooldownUntil > Date.now()` → `cooling` | 增加 `cooldownReason` 展示（契约新增） |

### 3.4 模型（Models）

- Magpie `renderModels(p)`（`app.js:11612-11820`）：模型以 chips 呈现，**实心**=用户选中的（`picked`），**虚线**=供应商列表提供但未选（可点击加入），`none`/`all`/搜索过滤、`Best in family`、`Free only`、`Fetch models`（保存前也可 `addFormModels` `app.js:11266-11330` 拉取）、每模型可配置：API 选择（`modelPrefs[id].api`）、上下文窗口覆盖（`contexts`）、最大输出（`outputs`）、压缩阈值（`compacts`）、图片支持（`images`）、隐藏（`hidden`）、右键「Test this model」「Test as Codex」「Test as Claude Code」「Test on account…」。新建/自定义供应商还可在模型 chips 里手输模型 ID（`chosen/extra`）。
- Kettu 编辑器（`index.html:2472-2520`）：模型为行列表 `{id, alias, contextWindow, reasoning}` + 删除；缺 `name`、`maxOutputTokens`、`fetchModels` 在编辑器内的按钮、「测试该模型」、手输下拉/过滤；`upstreams.fetchModels` 在卡片上已有（`index.html:1814-1832`）。
- 对齐动作：编辑器模型行补 `name`、`maxOutputTokens` 字段（契约已有）；`upstreams.fetchModels` 结果按 `id` 合并去重（现卡片逻辑 ✓）；新增「测试该模型」走 `upstreams.test{id, model}`（契约已有）。

### 3.5 图标、请求头、请求体、高级

| 字段 | Magpie 控件/文案 | 源码 | Kettu 对应 |
|---|---|---|---|
| `Icon`（仅自定义） | `iconPicker(ed)`（按官网自动找 favicon，`fetchImportIcon` `app.js:11053`） | `app.js:10315`；`presets.go` `IconFrom` | `iconDataUrl` 已实现 `upstreams.fetchIcon`（`rpc-protocol §3.6`）；编辑器里需有「自动抓取图标」按钮/输入 URL 后自动调用 |
| `Headers` | `headerEditor(hints)`：每行 `Header-Name` + `value` + `{ }`（JSON 值为多行文本框）+ `×`；`+ Add header`；`Presets`；预设 `HeaderHints` 快捷按钮（如 `+ anthropic-workspace-id`） | `app.js:8607-8660, 10322-10325`；`headerEditor` 8607 | `extraHeaders` 目前是 **JSON textarea**（`index.html:2520-2526`）；对齐：改为键值行编辑器（可保留 JSON 模式切换），并支持 `+ Add header` 与预设提示 |
| `Extra body` | `extraBodyEditor()`：JSON 字段加入请求体；字段已存在则保留，写 `"!name"` 覆盖 | `app.js:10327`；`extraBodyEditor` 8723 | 无（契约新增 `extraBody`，可选） |
| `Reply headers` | 逗号分隔的响应头名（`X-Trace-Id, X-Foo`） | `app.js:10329-10332` | 无（契约新增 `replyHeaders`） |
| `Request headers to pass` | 逗号分隔的调用方请求头名（`X-Tenant-Id`） | `app.js:10333-10336` | 无（契约新增 `passHeaders`） |
| `Fallback` | `renderFallback(p)`：有序列表，可添加 `provider/model` 或 `group/<id>`（搜索建议） | `app.js:12673-12730` | 无（Kettu 无 provider 级 fallback；可后置） |
| `Proxy` | 代理选择（全局/直连/自定义 `http://127.0.0.1:7890`），及按 key/账号代理 | `app.js:10338-10340` | 无（契约可加 `proxy`，可选） |
| `Advanced` 折叠区（`advFold` `app.js:8288`） | 顶部：`Routing`（策略+Rate limited+Stays）、`Requests at once`（`maxConcurrency`）、`Accounts at once`（`maxAccounts`）、`Requests per minute`（`maxRPM`）、`Sessions at once`（`maxSessions`）、`Queue size`（`queueLimit`）、`Queue wait`（`queueWait`）、`No queue`（`noQueue`）、`Slow to start`（`firstToken`）、`Context window`（`contexts`）、`Max output`（`outputs`）、`Compaction`（`compacts`）、`Native compaction`、`WebSocket`（`socket`）、`Price rate`、`Count free`、`Billing`、`Rate windows`、`Masking`（`unredacted`）、`TLS`（`insecureTLS`/mTLS）、`HTTP/1.1`、`Strict errors`（`retryInPlaceOff`）、`Limit rest`（`limitRestOff`）等 | `app.js:10050-10090, 10342-10405`；`concurrencyField` 8100-8170 | Kettu 无高级区；v0.3 契约已新增 `retryPolicy`/`firstTokenSec`/`maxConcurrency`/`maxRPM`/`limitRest*`/`restCapMin` 等（见 `routing.md §8.4`），UI 至少暴露 `userAgent`/`passUserAgent`、`authHeader`、`extraHeaders`、`retryPolicy`（简单表单） |
| `User-Agent`（`passUserAgent`） | 勾选「Send the agent's own User-Agent」（默认开；关闭则全用 `magpie/<ver>`；`Headers` 里显式 `User-Agent` 永远覆盖） | `app.js:10376-10384`；`provider.go:614-624` | 无（契约新增 `userAgent`/`passUserAgent`，见 `upstreams.md` G2） |
| `API key`（Vertex） / `Project ID` / `Location` / `Credentials file` / `Service account` | Vertex 专用 | `app.js:10250-10270` | 不支持（v0.3 不含 Vertex） |
| `Name`/`ID`（Remote magpie） | 远程 magpie 名称/ID + 开关 | `app.js:10292-10300` | Kettu 对应「手工 custom URL + key」 |

### 3.6 保存按钮栏

- Magpie 底部：`Remove`（已有，danger；提示「{agent} stays signed in; magpie just stops offering it」）、`Cancel`、`Save`（`app.js:10090-10135`）。
- Kettu 编辑器底部：`取消`/`保存`（`index.html:2560-2575`）；补齐 `删除`（已有卡片按钮，可放编辑器内）。
- 保存校验错误：Magpie `editorError(...)` 显示表单顶部；Kettu `m.error` 提示 ✓。

---

## 4. 路由组编辑器（Routing Group Editor）

Magpie 的路由组编辑在 Routing 插件（`magpie:internal/gui/assets/plugins/routing/client.js`）：`savedOf`（9441）与 `editDraftOf`（9457）给出完整字段集合；选项常量 `ROUTE_OPTS`/`GROUP_ROUTE_OPTS`（8908-8912）、`AFF_OPTS`（8915）、`SINK_OPTS`（8918）、`LIST_OPTS`（8920）、`FIRST_OPTS`（8932）、`PATIENCE_OPTS`（8936）。Kettu 的组编辑在 `renderGroupModal`（`index.html:2582-2800`）。

### 4.1 路由组基础字段映射

| Magpie 字段（`Group`） | 编辑器控件 / 选项（EN / ZH） | 源码 | Kettu `RouteGroup` 字段（`types.go:249-261`） | v0.3 契约动作 |
|---|---|---|---|---|
| `id` | ID 输入（小写 slug） | `savedOf` 9441 | `id` | ✓ |
| `name` | 名称 | 同上 | `name` | ✓ |
| `note` | 备注（一行，≤200） | 同上；`group.go:220, 2829-2836` | 无 | 新增 `note`（`routing.md §8.2`） |
| `listedAs` | `Listed as`（对外名） | 同上；`client.js:14896-14904` | 无 | 可选新增 `listedAs` |
| `disabled`（Magpie `Disabled`） | 开关（Routing 页 `SwitchGroup`） | `group.go:535` | `enabled` | ✓（语义相反：`enabled=false` = disabled） |
| `members` | 模型成员列表（搜索、添加、拖拽排序；`provider/model[:effort]` 或 `group/<id>`） | `editDraftOf` 9457；`app.js:12673` | `members[].target` | ✓ |
| `match` | `Patterns`（通配或 `re:` 正则，动态匹配成员） | `group.go:240` | 无 | 可选（`routing.md §8.2` 未强制；v0.3 契约可加 `match: string[]`） |
| `routing` | 分段：`GROUP_ROUTE_OPTS` = `Quota first`（`""`=Smart）、`In order`（`order`）、`Until used up`（`drain`）、`Before expiry, one by one`（`pace-drain`）、`In turn`（`rotate`）、`Least used first`（`usage`）、`Use before expiry`（`pace`）、`Free first`（`free`）、`Speed first`（`fast`）、`Cheapest first`（`cheap`）、`Free quota by expiry`（`expiring`）、`Free, then cheapest`（`free-cheap`）、`Small context first`（`fit`）、`By weight`（`weight`）、`Manual`（`manual`） | `client.js:8908-8912` | `strategy`（仅 5 种：`order/weight/rotate/fast/smart`，默认 `order`） | **枚举扩展**为 Magpie 全部 15 种（`routing.md §8.1`）；UI 下拉/分段显示中文名（见 §4.2 文案表） |
| `pick` | Manual 时选中的成员 | `client.js:9441` | 无 | 新增 `pick` |
| `review` | `Advisor Gate` 复核成员 | `group.go:345` | 无 | 可选，v0.3 不做 |
| `affinity` | `AFF_OPTS`：`Auto`（`""`）、`Session`（`session`）、`Within a turn`（`turn`）、`Off`（`off`）、`Strict`（`strict`）；悬浮解释见 `app.js:12563-12570` | `client.js:8915` | `sticky`（`off/turn/session`，默认 `off`） | **枚举扩展**加 `auto`、`strict`（`routing.md §8.2`）；文案/默认见 §4.2 |
| `noReroute` | `Account gone`：Strict 下账号没了拒绝而不是重新路由 | `client.js:9457` | 无 | 可选新增 |
| `sink` / `noSink` | `Rate limited`：`Keeps its place` / `Goes to the back`（组默认 `def`，或 `Off` 覆盖全局） | `client.js:8918-8929, 14941-14948` | 无 | 新增 `sink`（+可选 `noSink`） |
| `waitFull` | `Member at its limit`：`Next member` / `Waits for it` | `client.js:14955-14962` | 无 | 新增 `waitFull` |
| `firstToken` | `Slow to start`：`FIRST_OPTS` = `Wait`(0) / `30 s` / `1 min` / `2 min`；自定义值（分钟） | `client.js:8932, 14976-14980` | 无 | 新增 `firstTokenSec`（`routing.md §8.2`） |
| `patience` | `Every member busy`：`PATIENCE_OPTS` = `Off`(-1) / `1 min`(0 默认) / `2 min`(120) / `4 min`(240) | `client.js:8936` | 无 | 新增 `patienceSec` |
| `context` | 上下文窗口（对外公布） | `group.go:394` | 无 | 新增 `context` |
| `compact` | 压缩阈值 | `group.go:400` | 无 | 可选新增 |
| `output` | 最大输出（对外公布） | `group.go:406` | 无 | 新增 `output` |
| `levels` | reasoning 级别列表 | `group.go:413` | 无 | 可选新增 |
| `fast` / `ultra` / `speed` / `standard` | 快速模式成员 | `group.go:418-434` | 无 | 不做 |
| `off` | 停用的成员（保留位置） | `client.js:9457`；`group.go:320` | 成员对象 `enabled=false` | 对齐：Kettu `members[].enabled` 已表达；Magpie 的 `off` 列表在契约中可映射为 `enabled:false`（无需新增字段） |
| `weights` / `weightTenths` | 成员权重（`By weight` 时每成员显示） | `client.js:9457`；`group.go:442` | `members[].weight` | ✓（Kettu 用成员对象字段，语义一致） |
| `caps` | 成员并发上限（`Caps`） | `group.go:450` | 无 | 可选新增 |
| `effortMaps` / `groupEfforts` | 成员 effort 映射 / 子组 effort | `group.go:455-464` | 无 | 不做 |
| `accounts` | 限定账号列表（`provider/account`） | `group.go:482` | 无 | 可选新增 |
| `keys` | 限定网关 key 列表 | `group.go:492` | 无 | 可选新增（Kettu gatewayKey 已有） |
| `unlists` | `Model lists`：`Its models too` / `The group alone`（`LIST_OPTS`） | `client.js:8920-8926` | 无 | 新增 `unlists` |
| `redact` | 脱敏开关（`RedactOn/Off`） | `group.go:503` | 无 | 不做（Kettu 无脱敏模块） |

### 4.2 下拉/分段选项文案对照（UI 必须一致）

| 值 | Magpie 英文（`app.js:12512-12533` / `client.js:8908-8912`） | 中文建议（对齐 i18n.js 中文翻译风格） |
|---|---|---|
| `""` / `smart` | `Quota first` | 配额优先（Smart） |
| `order` | `In order` | 按顺序 |
| `drain` | `Until used up` | 用到耗尽为止 |
| `pace-drain` | `Before expiry, one by one` | 到期前优先，逐个使用 |
| `rotate` | `In turn` | 轮流 |
| `usage` | `Least used first` | 用量最少优先 |
| `pace` | `Use before expiry` | 到期前用完优先 |
| `free` | `Free first` | 免费优先 |
| `fast` | `Speed first` | 速度优先 |
| `cheap` | `Cheapest first` | 最便宜优先 |
| `expiring` | `Free quota by expiry` | 免费额度到期优先 |
| `free-cheap` | `Free, then cheapest` | 免费优先，其次最便宜 |
| `fit` | `Small context first` | 小上下文优先 |
| `weight` | `By weight` | 按权重 |
| `manual` | `Manual` | 手动指定 |
| Stays `""` | `Auto` | 自动 |
| `session` | `Session` | 会话内 |
| `turn` | `Within a turn` | 单轮内 |
| `off` | `Off` | 关闭 |
| `strict` | `Strict` | 严格 |

Kettu 现有 `index.html:2618-2638` 的分段下拉只有 `['smart','order','weight','rotate','fast']` 与 `['off','turn','session']`，**需换成上述完整列表 + 中文名**；且默认值建议 UI 新建时 `strategy: 'smart'`、`sticky: 'auto'`（契约兼容说明见 `routing.md §8.6`）。

### 4.3 规则编辑器（Rules）

Magpie 路由组规则编辑器字段（`client.js:9457` `editDraftOf` 的 `rules` 映射，`grouprule.go:48-120` 字段）：

| Magpie 字段 | 编辑器控件 | 值/选项 | Kettu `RouteRule`（现） | 对齐动作 |
|---|---|---|---|---|
| `use` | 成员选择（组内成员：模型或 `group/<id>`） | — | `target` | ✓（改名文案「成员」） |
| `more` | 追加成员列表（`Use` 之后依次优先） | 可多个 | 无 | 新增 `targets`（`routing.md §8.3`） |
| `useEffort` | 命中的成员 reasoning 级别 | `low/medium/high/xhigh/max` | 无 | 新增 `useEffort` |
| `tokens` | 最小 token 数（数字） | ≥0 | `match.minTokens` | ✓ |
| `images` | 是否含图片（勾/是否） | bool | `match.hasImages *bool` | ✓（可用 `yes/no/any` 三态） |
| `effort` | agent 要求的 reasoning | `on` 或 `low/medium/high/xhigh/max` | `match.reasoning *bool` | 新增 `match.effort` |
| `agents` | 来源 agent 多选（`codex`、`claude`…） | string[] | 无 | 新增 `match.agents` |
| `intent` | 意图文本（需 `classifier`） | ≤200 字符 | 无 | 新增 `match.intent`（+ `group.classifier`） |
| `compact` | 是否压缩请求 | bool | 无 | 新增 `match.compact` |
| `time` | 时间窗：`from`–`to`（`HH:MM`，跨零点；相同=全天）+ `days`（`mon..sun`）+ `zone`（IANA） | `TimeWindow` | `match.timeRange{start,end,tz}` + `match.daysOfWeek[]` | 保留现有；补充说明「跨零点 days 指起始日」；UI 可继续用 `HH:MM-HH:MM` + `1,2,3,4,5`（Kettu 现有 `index.html:2739-2768`） |
| `folders` / `exceptFolders` | 工作目录包含/排除 | 路径列表 | 无 | 新增 |
| `where` | 条件行 `field op value` | `field ∈ tokens/effort/agent/subagent/refused/message/system/last`；`op` 按 `rulecond.go:41-51` | `match.systemRegex`（部分） | 新增 `match.where`（见 `routing.md §8.3`） |
| `pause` | 动作：`prefer`（默认）vs `pause` | bool | `action: "prefer" \| "pause"` | ✓ |
| `after` | pause 的 token 阈值 | `{tokens, cacheReads?}` | 无 | 新增 `match.afterTokens` |
| 规则开关 | `enabled` 勾选 | bool | `enabled` | ✓ |
| 规则 ID | Kettu 有 `id`；Magpie 无显式 id（按序号 `n` 定位）；`RuleHit.N` 为 1-based 序号 | — | `id` | 保留 Kettu `id`（契约要求），说明 Macpie 用序号 |

Kettu 现有规则编辑 UI（`index.html:2679-2770`）已有 `id`、`action`、`target`、`enabled`、`minTokens`、`hasImages`、`reasoning`、`modelPattern`、`systemRegex`、`timeRange`、`daysOfWeek`；**v0.3 需补**：`targets`（more）、`useEffort`、`effort`、`agents`、`compact`、`folders`/`exceptFolders`、`afterTokens`、`where` 条件行；现有 `modelPattern`/`systemRegex` 作为 Kettu 扩展保留。

---

## 5. Kettu Gateway 侧 v0.3 添加供应商弹窗 / 卡片字段清单（落地清单）

> 以下为 v0.3 面板必须提供的字段（对齐 Magpie），按「添加供应商」两步走：① Magpie 式添加弹层（选预设/订阅/自定义/导入）→ ② 供应商编辑器。

### 5.1 添加供应商弹层（新）

| 控件 | 数据字段 | 说明 |
|---|---|---|
| 分区：Subscriptions（Claude / ChatGPT / Copilot / Gemini CLI） | `authType` | 点击：已有上游则打开账号池并加账号；否则 `oauth.start{upstreamId, authType, label}` 新建（`rpc-protocol §4.1`）。Copilot 显示 `userCode`+`verificationUri`；Codex/Gemini 打开 `authUrl` |
| 分区：Vendors / Relays / On this machine / Custom | `presetId` + 预设元数据 | 点击预设 → 预填 `id`、`name`、`presetId`、`protocols`（Anthropic 自动补 `/v1`）、`headerHints`、`keysUrl`、`website`、`noKey`、`regions`、`builtinModels` |
| `Import from Kettu` | `kettu.importProvidersDraft` | 已存在（`index.html:1705, 2342-2360`） |
| `粘贴 URL/Key` 或 `从 curl 导入` | 解析后填入 `protocols`、`apiKey`、`models` | 可选增强，对齐 `setupPaste`/`fromCurl` |

### 5.2 上游编辑器字段（`renderUpstreamModal` 扩展）

| 字段（Kettu JSON） | 控件 | 必填 | 对齐 Magpie | 备注 |
|---|---|---|---|---|
| `id` | 文本（新建可改） | ✔ | `Provider.ID` | `^[a-z0-9][a-z0-9_-]{0,47}$`，保留 `group`/`auto` |
| `name` | 文本 | ✔ | `Provider.Name` | |
| `enabled` | 开关 | ✔ | `Provider.Off` 反向 | |
| `presetId` | 只读/隐藏 | — | `Provider.Preset` | 图标、默认值来源 |
| `iconDataUrl` | 自动抓取按钮 + 预览 | — | `Provider.Icon`/`IconFrom` | 调 `upstreams.fetchIcon` |
| `authType` | 选择（`api_key`/`oauth_copilot`/`oauth_openai_codex`/`oauth_gemini`/`cli_claude`） | ✔ | `Account.Agent` | 现有 UI 未暴露 `authType` 选择（只由快捷按钮设置），需加 |
| `protocols.chat/responses/anthropic/gemini` | 四个 URL 输入 + `Detect` | `api_key` 至少 1 个 | `Provider.Chat/Responses/Anthropic/Gemini` | Anthropic 提示「根地址到 /v1」 |
| `apiKey` | 密码框 + 显隐 + `Get a key` 链接 + 多 key 批量粘贴 | `api_key` 且无 accounts 时必填 | `Provider.Key` / `Keys[]` | 多 key 第一把为 `apiKey`，其余进 `accounts`（`tokenData.accessToken`，`source:"api_key"` 或 `TokenData.Extra`） |
| `accounts[]` | 账号池列表编辑器 | — | 订阅/多 key | 行字段：`id`、`label`、`enabled`、`weight`、`tokenData`（脱敏展示）、`expiresAt`、`cooldownUntil`、`quotaInfo{plan,windows[{name,usedPercent,resetsAt}]}`；操作：测试、重新登录、启用/停用、删除、设为第一（需 `Order` 约定；Kettu 用数组顺序=顺序策略顺序） |
| `accountStrategy` | 下拉 | 默认 `smart` | `Provider.Routing` | 选项/文案同 §4.2（订阅/多 key 上游）；默认保持 `smart` 一致 |
| `models[]` | 行编辑：`id`、`alias`、`name`、`contextWindow`、`maxOutputTokens`、`reasoning`；`拉取模型`、`测试模型`、按 `id` 去重合并 | 至少 1 个（建议） | `Provider.Models` / 目录 | **补 `name`、`maxOutputTokens`** |
| `extraHeaders` | 键值行编辑器（+ JSON 模式） | — | `Provider.Headers` | 提示 `${sessionId}`/`${threadId}`/`${modelProvider}`/`${modelName}`；`anthropic-beta` 为追加列表 |
| `userAgent` | 文本（可选） | — | 用户 `Headers` 里的 UA | 新增（`upstreams.md` G2） |
| `passUserAgent` | 开关（默认 false→发 `kettu-gateway/<ver>`；true→透传调用方 UA） | — | `Provider.PassesUserAgent` | 新增 |
| `passHeaders` | 逗号分隔/标签 | — | `Provider.PassHeaders` | 新增 |
| `replyHeaders` | 逗号分隔/标签 | — | `Provider.ReplyHeaders` | 新增 |
| `authHeader` | 分段 `Both` / `x-api-key` / `Bearer`（仅第三方 Anthropic 显示） | — | `Provider.AuthHeader` | 新增 |
| `firstTokenSec` | 数字（0=不启用，600 上限） | — | `Provider.FirstToken` | 新增（`routing.md §8.4`） |
| `restCapMin` / `limitRestCapMin` / `limitRestOff` / `rateRestOff` / `quotaRestMin` | 数字/勾选（高级） | — | `Provider.RestCap` 等 | 新增 |
| `retryPolicy{maxRetries, retryCodes, passCodes, retryInPlaceOff}` | 高级折叠 | — | `Provider.RetryCount` 等 | 新增 |
| `maxConcurrency` / `maxRPM` | 数字（高级） | — | `Provider.MaxConcurrency` / `MaxRPM` | 新增（可选） |
| `fallback[]` | 有序列表（高级，可选） | — | `Provider.Fallback` | v0.3 可后置 |
| `note` / `category` | 只读/高级 | — | `PresetDef.Note` / `Kind` | 预设元数据 |

### 5.3 按钮/操作清单

- 卡片：`测试`（`upstreams.test{id}`，返回 `ok/latencyMs/protocol/accountId/model/status/detail`）、`拉取模型`（`upstreams.fetchModels{id}` 合并保存）、`编辑`、`删除`（有组引用时拒绝，`-32001 data.referencedBy`）、`OAuth 登录`（订阅上游加账号）。
- 编辑器：`保存`（`upstreams.save`，脱敏合并规则见 `rpc-protocol §3.2`）、`取消`、`删除`、`拉取模型`、`测试模型`（可指定 `accountId`）。
- 订阅登录弹窗：见 §2。

### 5.4 与契约新增字段的对应（本阶段已写入 `config-schema.json`）

- `upstreams.md §6.1` 的 G1–G11 字段（`userAgent`、`passUserAgent`、`passHeaders`、`replyHeaders`、`extraBody`、`authHeader`、`quotaWindow.model/pool/lane/family`、`account.copilotHost`、`retryPolicy`、`firstTokenSec`、`restCapMin`、`limitRestCapMin`、`limitRestOff`、`rateRestOff`、`quotaRestMin`、`useFirst`、`sink`、`noStandIn`、`maxConcurrency`、`maxRPM`、`note`、`category`）与 `routing.md §8` 的组/规则/策略/粘性字段，均在 `docs/contracts/config-schema.json` 中作为可选字段给出；UI 字段名须与之一致。

---

## 6. 对照速查：Magpie 文案 → Kettu 文案

| Magpie 英文 key（`i18n.js` / `app.js`） | 中文（Magpie `i18n.js` zh） | Kettu 现有中文（`index.html` i18n） | 建议 |
|---|---|---|---|
| `Add provider` | 添加供应商 | `addApiUpstream`：添加 API 上游 | 改为「添加供应商」 |
| `Custom provider` | 自定义供应商 | 无 | 新增 |
| `Import…` | 导入… | `从 Kettu 导入` | 保留（Kettu 专属） |
| `Find a vendor, or paste a URL and key…` | 搜索供应商，或粘贴 URL 和密钥… | 无 | 新增 |
| `Name` / `ID` | 名称 / ID | `upstreamName` / `upstreamId` | ✓ |
| `Base URL` | API 地址 | `endpoints`：端点地址 | 可保留或改为「Base URL」 |
| `API key` | API 密钥 | `apiKeyLabel`：API Key | ✓ |
| `Key header` | 密钥请求头 | 无 | 新增 |
| `Models` | 模型 | `modelsList`：模型列表 | ✓ |
| `Fetch models` | 拉取模型 | `fetchModels`：拉取模型 | ✓ |
| `Headers` | 请求头 | `extraHeaders`：自定义请求头 (JSON) | 改为键值编辑器，标题「请求头」 |
| `Fallback` | 备用 | 无 | 新增 |
| `Routing` | 路由 | `strategy`：策略 | 统一为「路由」+ 选项文案 |
| `Stays` | 会话保持 | `sticky`：会话粘性 | 改为「会话保持」 |
| `Rate limited` | 限流 | 无 | 新增 |
| `Slow to start` | 慢启动 | 无 | 新增 |
| `Every member busy` | 所有成员繁忙 | 无 | 新增 |
| `Routing group` | 路由组 | `tabGroups`：路由组 | ✓ |
| `Rules` | 规则（`条件规则`） | `rules`：条件规则 | ✓ |
| `Test` / `Testing…` | 测试 | `test`/`testing` | ✓ |
| `Save` / `Cancel` / `Remove` | 保存/取消/移除 | 保存/取消/删除 | 删除→移除（若含订阅账号，提示同 Magpie） |

---

## 7. 复核入口

- 添加弹层与编辑器：`magpie:internal/gui/assets/app.js:7329-7525`（`renderAdd`）、`9745-10890`（`drawEditor`）、`12754-12788`（`SUBS`）、`12890-13340`（`startSignIn`/`renderSigning`）、`13577-13700`（`renderAccounts`）、`14984-15080`（`renderKeyAccounts`）、`8607-8660`（`headerEditor`）、`12591-12672`（`renderRouting`）、`12673-12730`（`renderFallback`）、`11226-11330`（`renderEndpoints`/`detectAPIs`/`addFormModels`）。
- 路由组编辑器：`magpie:internal/gui/assets/plugins/routing/client.js:8908-8948`（选项）、`9441-9465`（`savedOf`/`editDraftOf`）、`14890-15010`（高级区字段）。
- 中文文案：`magpie:internal/gui/assets/i18n.js`（`"Add provider": "添加供应商"` 等，可用 key 反查）。
- Kettu：`plugin/sh.kettu/ui/index.html:776-787, 1350-1360, 1703-1770, 1773-1890, 2252-2800`。
- 字段契约：`docs/contracts/config-schema.json`（`$defs.upstream`/`account`/`group`/`rule`）、`docs/contracts/rpc-protocol.md`（§3、§4、§5、§7）。
