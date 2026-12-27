# Magpie 上游供应商 1:1 对齐清单（Upstreams Parity）

> 本文仅说明协议与流程。OAuth 客户端标识、密钥及相关编号均使用占位符，不是可用配置。接入时请使用经授权的应用配置，勿将实际凭据写入仓库。

> 本文是 **v0.3「Kettu 的 Magpie」阶段 0** 的冻结契约之一：描述 Magpie 如何建模一个上游供应商（预设、API Key、订阅 OAuth 账号、本机模型、自定义请求头/伪装头、模型列表来源、OAuth 流程），以及每一项映射到 Kettu Gateway 的 `types.Upstream` / `types.Account` 字段的精确规则。
>
> - **Magpie 源码基准**：`https://github.com/yetone/magpie`，本地只读克隆 `4a359a7a6e7172ebfb11b539c80377bd4b443ba8`（2026-12-25，`gateway: the Routing page says why an image, video or embedding request went where it did (#11426)`）。
> - **Kettu Gateway 基准**：本仓库 `docs/contracts/config-schema.json`、`docs/contracts/rpc-protocol.md`、`gateway/internal/types/types.go`、`packages/plugin-api/index.d.ts`。
> - 文中 `magpie:internal/provider/presets.go:256` 表示 Magpie 克隆仓库里的相对路径与行号；`gateway/internal/...:N` 表示本仓库的 Go 网关实现位置。
> - 配套文档：[`routing.md`](./routing.md)（路由组）、[`ui-fields.md`](./ui-fields.md)（弹窗/卡片字段）。

---

## 1. Magpie 的数据模型：一个 Provider 是什么

Magpie 只有两种「供应商」形态，都由 `provider.Provider`（`magpie:internal/provider/provider.go:55`）一个结构体承载：

| 形态 | Magpie 来源 | 标识 | Kettu Gateway 对应 |
|---|---|---|---|
| **API Key 供应商**（预设或自定义 URL） | `Provider{Key, Chat, Responses, Anthropic, Gemini, BaseAPI, Headers, ...}`（`provider.go:55-174`） | `Provider.ID`（预设 ID 或用户自定义 slug，如 `openai`） | `types.Upstream{AuthType: "api_key", Protocols, APIKey, ExtraHeaders, ...}`（`types.go:118`） |
| **订阅账号供应商**（OAuth 登录 / 本机 CLI） | `Provider{Account: &Account{Agent, User, ...}}`，由 `account.go` 的 `claudeProvider` / `codexProvider` / `copilotProvider` / `googleProvider` 构造（`account.go:1267,1489,2064`；`google.go:1654`） | `Provider.ID` = `claude` / `codex` / `copilot` / `gemini` / `antigravity` 等 agent id | `types.Upstream{AuthType: "oauth_copilot" | "oauth_openai_codex" | "oauth_gemini" | "cli_claude", Accounts: []}` |

**关键事实**：

1. 一个 Magpie `Provider` 同时最多持有 4 个协议端点（`chat` / `responses` / `anthropic` / `gemini`，均为「根地址」，不含路径后缀）：`provider.go:115-148`。Magpie 在发请求时才拼路径：
   - Chat：`base + "/chat/completions"`（`pathOf(Chat)` `magpie:internal/gateway/gateway.go:14380`）
   - Responses：`base + "/responses"`
   - Anthropic：`base + "/v1/messages"`；`anthropicBase` 会把用户误填的尾部 `/v1`、`/v1/messages` 剪掉（`magpie:internal/provider/provider.go:2724-2740`）
   - Gemini：`base + "/models/<model>:generateContent"` 或 `:streamGenerateContent?alt=sse`（`magpie:internal/provider/gemini_api.go:105-112`）
   - `openAIBase` 会剪掉尾部 `/chat/completions`、`/responses`（`magpie:internal/provider/provider.go:2711-2722, 2680`）。
2. 订阅供应商的端点不是用户填的，而是内置常量：
   - `claude`：`Anthropic: https://api.anthropic.com`（`account.go:473,1284`）
   - `codex`：`Responses: https://chatgpt.com/backend-api/codex`（`account.go:1438,1503`）
   - `copilot`：`Chat/Responses/Anthropic` 全部是 `https://api.githubcopilot.com`（或 GHE：`https://copilot-api.<name>.ghe.com`，`account.go:1750,2064`；`copilot_ghe.go:111-117`）
   - `gemini` / `antigravity`：Code Assist 后端 `https://cloudcode-pa.googleapis.com`（Antigravity 为 `https://daily-cloudcode-pa.googleapis.com`），请求走 `POST <base>/v1internal:<method>`（`magpie:internal/provider/google.go:68-69, 527-533`）
3. **API Key 协议头**（`magpie:internal/provider/test.go:1353-1384` `AuthHeaders`，`account.go:251-315` `Sign`）：
   - 规则总表：

| 协议 | 发送的头 | 源码 |
|---|---|---|
| Chat / Responses | `Authorization: Bearer <key>` | `test.go:1383` |
| Anthropic（`anthropic.com` 或 Bedrock） | `x-api-key: <key>` 仅一个 | `test.go:1372-1373` |
| Anthropic（第三方） | 默认 **同时**发 `x-api-key` 与 `Authorization: Bearer`；`Provider.AuthHeader` 可限定为 `x-api-key`（`AuthXAPIKey`）或 `bearer`（`AuthBearer`） | `test.go:1374-1382`；`authheader.go:15-21`；401 拒绝同时发送时 `RetryOneAuth` 自动重试并学习（`authheader.go:40-83, 86-100`） |
| Gemini | `x-goog-api-key: <key>`；relay 返回 401 时自动改 `Authorization: Bearer` 重试并记住（`gemini_relay.go:75-121`） | `test.go:1364-1368` |

   - 用户自定义 `Provider.Headers` 在鉴权头之后应用，**可以覆盖默认头**（`account.go:296-312`）。头名按用户原样大小写发送（`PutUserHeader`）；`anthropic-beta` 是逗号列表，用户值**追加**在请求自身 beta 之后（`account.go:307-310` `ListHeader`）。
   - 头值里的占位符：`${sessionId}`、`${threadId}`、`${subagentId}`（无 agent 会话时用 `magpie-<12随机字母>` 的自有会话 ID），以及 `${modelProvider}` / `${modelName}`（按上游模型名的第一个 `/` 切分，见 `conversation.go:5-28, 33-37, 145-186`；`modelparts.go`）。
   - 已鉴权账号（订阅）**忽略**用户 `Headers`（`account.go:255-260`：有 `p.Account.sign` 时提前返回）。

---

## 2. Magpie 预设清单（Preset Inventory）

预设定义在 `magpie:internal/provider/presets.go:256-1076`（`var presets = []PresetDef{...}`），共 **80** 个顶层 `PresetDef`（另有 `Region` 变体，合计 120+ 可选项）。`FromPreset`（`presets.go:1279-1299`）把预设拷贝为 `Provider{Preset: pr.ID, Chat, Responses, Anthropic, ...}`。

### 2.1 字段映射：`PresetDef` → `types.Upstream`

| Magpie `PresetDef` 字段（`presets.go:24-103`） | Kettu `types.Upstream` 字段（`gateway/internal/types/types.go:118-139`） | 说明 |
|---|---|---|
| `ID` | `presetId`（+ 新建时默认 `id`） | 例：`openai`、`anthropic`。`config-schema.json` 对 `presetId` 限 `^[a-z0-9][a-z0-9_-]{0,63}$` |
| `Name` | `name`（新建默认值） | 用户可改名 |
| `Icon` | 无直接字段；由 UI 按 `presetId` 渲染内置品牌图标，自定义抓取图标存 `iconDataUrl` | `types.go:124-130` |
| `Kind`（`vendor` / `relay` / `local` / `remote`） | 契约缺口：仅用于 UI 分组（「Vendors / Relays / On this machine / Another computer's magpie」） | 见 `ui-fields.md` §2 |
| `Chat` / `Responses` / `Anthropic` | `protocols.chat` / `protocols.responses` / `protocols.anthropic` | **地址形态不同**：Magpie 的 Chat/Responses 根是 `.../v1`；Anthropic 是**根地址**（`https://api.anthropic.com`，不含 `/v1`）。Kettu 当前对 Anthropic 约定「根到版本段」（`types.go:83-84` 注释：`https://api.openai.com/v1`），但 `ApiKeyAdapter` 的 `Send` 用 `joinBasePath(base, "/messages")`（`gateway/internal/upstream/registry.go:174-183`，`protocol/anthropic.go:304` 返回 `/messages`），即 Kettu 期望 Anthropic 端点为 `https://api.anthropic.com/v1`。**对齐规则**：从 Magpie 预设导入时，`protocols.anthropic = magpie.anthropic + "/v1"`（若不带 `/v1`）。见 §6.1 缺口 G1 |
| `Gemini`（`provider.go:128-134`） | `protocols.gemini` | 预设在 `presets.go` 里几乎不写 `Gemini`；`provider.aiStudioNative()`（`gemini_api.go:121-135`）在 `Chat` 是 AI Studio 兼容地址（`generativelanguage.googleapis.com/v1beta/openai`）时**自动补** `Gemini = https://generativelanguage.googleapis.com/v1beta` |
| `Decide` / `Decisions` | 无（v0.3 不包含决策模型路由组） | 忽略，但 `presetId` 保留 |
| `KeyHint` / `NoKey` | 无（UI 提示用；可在预设元数据里带） | `NoKey` 用于本地服务（key 可空） |
| `HeaderHints` | 无（自定义头提示） | 如 `anthropic` 预设提示 `anthropic-workspace-id`（`presets.go:260`） |
| `Regions[]`（`ID`, `Name`, `Chat`, `Responses`, `Anthropic`, `Models`, ...） | 无；导入时取默认（数组第一个）或让用户在弹窗选区域后写回 `protocols` | 例：`zhipu`/`zai` 的 `api`/`coding`（`presets.go:333-356`）、`xiaomi` 4 个 plan（`387-403`）、`baidu-qianfan` 3 个（`426-455`）、`siliconflow` cn/intl（`861-871`）、`modelscope` cn/intl（`880-889`） |
| `Models[]` / `NoList` | `models[]`（仅内置清单 `NoList: true` 的预设需要；其余预设应由 `upstreams.fetchModels` 拉取） | 例：`google-vertex` 24 个、`teleai` 3 个、`baidu-qianfan` 12 个、`bedrock` 24 个、`volcengine` 由 `arkPlanModels`/`arkAgentPlanModels` 给出（`presets.go:162-195`） |
| `Website` / `KeysURL` | 无；弹窗「获取 Key / 官网」按钮用 | 见 `ui-fields.md` |

### 2.2 默认端点：Vendor / Relay 预设（节选 + 完整表在仓库可复核）

> 下表每个 `presets.go:L` 指向该预设的 `{ID: ...}` 行；一个预设若有多行（区域/计划），首行是默认值。完整 80 项逐行可从 `presets.go:256-1076` 复核；下面列出 Kettu 侧需要内置到 `PRESETS` 的主干清单。

**Vendor（`KindVendor`）**

| presetId | 名称 | Chat | Responses | Anthropic | 备注（源码行） |
|---|---|---|---|---|---|
| `anthropic` | Anthropic | — | — | `https://api.anthropic.com` | `presets.go:257`；`HeaderHints: ["anthropic-workspace-id"]` |
| `openai` | OpenAI | `https://api.openai.com/v1` | `https://api.openai.com/v1` | — | `presets.go:262` |
| `google` | Google Gemini | `https://generativelanguage.googleapis.com/v1beta/openai` | — | — | `presets.go:265`；`aiStudioNative` 自动补 `gemini=https://generativelanguage.googleapis.com/v1beta` |
| `deepseek` | DeepSeek | `https://api.deepseek.com/v1` | `https://api.deepseek.com/v1` | `https://api.deepseek.com/anthropic` | `presets.go:292` |
| `xai` | xAI | `https://api.x.ai/v1` | `https://api.x.ai/v1` | `https://api.x.ai` | `presets.go:295` |
| `meta` | Meta Model API | `https://api.meta.ai/v1` | `https://api.meta.ai/v1` | — | `presets.go:311` |
| `moonshot` | Kimi | `https://api.moonshot.ai/v1` | — | `https://api.moonshot.ai/anthropic` | `presets.go:317` |
| `moonshot-cn` | Kimi (China) | `https://api.moonshot.cn/v1` | — | `https://api.moonshot.cn/anthropic` | `presets.go:320` |
| `kimi-code` | Kimi Code | `https://api.kimi.ai/coding/v1` | — | `https://api.kimi.ai/coding` | `presets.go:325` |
| `kimi-code-cn` | Kimi Code (China) | `https://api.kimi.com/coding/v1` | — | `https://api.kimi.com/coding` | `presets.go:329` |
| `zhipu` | Zhipu GLM | `https://open.bigmodel.cn/api/paas/v4` | —（coding 区域有 `https://open.bigmodel.cn/api/v1`） | `https://open.bigmodel.cn/api/anthropic` | `presets.go:333-348`，区域 `api`/`coding` |
| `zai` | Z.ai | `https://api.z.ai/api/paas/v4` | —（coding 区域 `https://api.z.ai/api/v1`） | `https://api.z.ai/api/anthropic` | `presets.go:349-356` |
| `minimax` / `minimax-cn` | MiniMax | `https://api.minimax.io/v1` / `https://api.minimaxi.com/v1` | — | `.../anthropic` | `presets.go:357,360` |
| `stepfun` / `stepfun-cn` | StepFun | `https://api.stepfun.ai/step_plan/v1`（plan）/ `.../v1`（api） | — | `.../step_plan` 或根 | `presets.go:365-379` |
| `xiaomi` | Xiaomi MiMo | `https://token-plan-cn.xiaomimimo.com/v1` 等 4 个 plan | 同 Chat | `.../anthropic` | `presets.go:387-400` |
| `longcat` | LongCat | `https://api.longcat.chat/openai/v1` | 同 Chat | `https://api.longcat.chat/anthropic` | `presets.go:404` |
| `teleai` | TeleAI | `https://api-maas.teleai.com.cn/v1` | 同 Chat | `https://api-maas.teleai.com.cn` | `presets.go:413`；`NoList` 3 个内置模型 |
| `baidu-qianfan` | Baidu Qianfan | `https://qianfan.baidubce.com/v2/tokenplan/personal` 等 | 同 Chat | `.../anthropic/tokenplan/personal` | `presets.go:426-437`；`NoList` 12 个内置模型 |
| `tencent-cloud` | Tencent Cloud | `https://tokenhub.tencentmaas.com/plan/v3` 等 4 plan | 同 Chat | `.../plan/anthropic` 等 | `presets.go:474-500` |
| `huaweicloud` | Huawei Cloud MaaS | `https://api.modelarts-maas.com/plan/v2` / `.../openai/v1` | — | `.../plan/anthropic` / `.../anthropic` | `presets.go:503-518` |
| `volcengine` | Volcengine Ark | `https://ark.cn-beijing.volces.com/api/coding/v3`（plan）等 | 同 Chat | `.../api/coding` 等 | `presets.go:521-543`；`arkPlanModels` / `arkAgentPlanModels` |
| `qwen` / `qwen-cn` | Qwen | `https://dashscope-intl.aliyuncs.com/compatible-mode/v1` / `https://dashscope.aliyuncs.com/compatible-mode/v1` | — | `.../apps/anthropic` | `presets.go:547,551` |
| `qwen-token-plan` / `bailian-token-plan` / `alibaba-token-plan` / `qwencloud-token-plan` | 各 Token Plan | `https://token-plan...maas.*.com/compatible-mode/v1` | `bailian-token-plan` 有 | `.../apps/anthropic` | `presets.go:565-608` |
| `qwencloud` | Qwen Cloud | `https://<region>.maas.qwencloudapi.com/compatible-mode/v1` | — | `.../apps/anthropic` | `presets.go:608,1098-1104` |
| `mistral` | Mistral | `https://api.mistral.ai/v1` | 同 Chat | — | `presets.go:613`；`mistral_responses.go:29` |
| `voyage` | Voyage AI | `https://api.voyageai.com/v1`（仅 embedding/rerank） | — | — | `presets.go:627` |
| `groq` | Groq | `https://api.groq.com/openai/v1` | 同 Chat | — | `presets.go:634` |
| `bedrock` | Amazon Bedrock | `https://bedrock-runtime.<region>.amazonaws.com/openai/v1` | 同 Chat | `https://bedrock-runtime.<region>.amazonaws.com/anthropic` | `presets.go:657,1078-1086`；`NoList` |
| `bedrock-mantle` | Bedrock Mantle | `https://bedrock-mantle.<region>.api.aws/v1` | 同 Chat | `https://bedrock-mantle.<region>.api.aws/anthropic` | `presets.go:681,1118-1127` |
| `azure` | Azure OpenAI | 用户填 endpoint | — | — | `presets.go:693`；`azure.go:24` |
| `ollama-cloud` | Ollama Cloud | `https://ollama.com/v1` | — | `https://ollama.com` | `presets.go:701` |
| `nous` | Nous Portal | `https://inference-api.nousresearch.com/v1` | — | — | `presets.go:713` |
| `perplexity` | Perplexity | `https://api.perplexity.ai/orchestrator/v1` | — | `https://api.perplexity.ai/orchestrator` | `presets.go:726` |
| `google-vertex` | Google Vertex AI | 用户 GCP 项目（`vertex.go:65`） | — | — | `presets.go:282`；`NoList` 24 内置 |
| `typesafe` / `vercel-jev` / `cloudflare-jev` / `bailian-decision` / `qwen-decision` / `volcengine-decision` / `perplexity-decision` | 决策模型（`Decide` only） | — | — | — | `presets.go:934-996`；v0.3 不支持，可隐藏 |

**Relay（`KindRelay`）**

| presetId | 名称 | 主要端点 | 源码行 |
|---|---|---|---|
| `openrouter` | OpenRouter | Chat `https://openrouter.ai/api/v1`；Anthropic `https://openrouter.ai/api` | `presets.go:731` |
| `vercel` | Vercel AI Gateway | Chat/Responses `https://ai-gateway.vercel.sh/v1`；Anthropic `https://ai-gateway.vercel.sh` | `presets.go:745` |
| `gmicloud` / `nebius` / `together` / `fireworks` / `nvidia` | GMI / Nebius / Together / Fireworks / NVIDIA NIM | Chat `.../v1` | `presets.go:752-880` |
| `synthetic` | Synthetic | Chat `https://api.synthetic.new/openai/v1`；Anthropic `https://api.synthetic.new/anthropic` | `presets.go:773` |
| `aiand` | ai& | Chat `https://api.aiand.com/v1`；Anthropic `https://api.aiand.com` | `presets.go:785` |
| `opencode-go` | OpenCode Go | Chat/Responses `https://opencode.ai/inference/go/openai/v1`；Anthropic `https://opencode.ai/inference/go/anthropic` | `presets.go:788`；`opencode_endpoints.go:119-120` |
| `clinepass` | ClinePass | Chat `https://api.cline.bot/api/v1` | `presets.go:800` |
| `opencode-zen` | OpenCode Zen | Chat/Responses `https://opencode.ai/zen/v1`；Anthropic `https://opencode.ai/zen` | `presets.go:808` |
| `kilo` | Kilo Gateway | Chat `https://api.kilo.ai/api/openrouter` | `presets.go:822` |
| `commandcode` | Command Code | Chat/Responses `https://api.commandcode.ai/provider/v1`；Anthropic `https://api.commandcode.ai/provider` | `presets.go:829` |
| `fireworks-nexus` | Fireworks Nexus | Chat/Responses `https://api.fireworks.ai/inference/v1`；Anthropic `https://api.fireworks.ai/inference` | `presets.go:853`；`NoList` |
| `siliconflow` / `modelscope` | SiliconFlow / ModelScope | 见区域 | `presets.go:861,880` |
| `aihubmix` / `pipellm` / `302ai` / `cherryin` / `yylx` / `aigocode` / `packyapi` | 其它中转 | 见 `presets.go:889-933` |  |
| `ollama-cloud` 之外本地见下 | | | |

**Local（`KindLocal`，`NoKey: true` 表示 key 可空）**

| presetId | 名称 | 端点 | 源码行 |
|---|---|---|---|
| `ollama` | Ollama | Chat `http://localhost:11434/v1`；Anthropic `http://localhost:11434` | `presets.go:997` |
| `lmstudio` | LM Studio | Chat `http://localhost:1234/v1` | `presets.go:1001` |
| `omlx` | oMLX | `http://localhost:8000/v1`、`http://localhost:8000` | `presets.go:1006` |
| `gpustack` | GPUStack | `http://localhost/v1` | `presets.go:1015` |
| `mlx-serve` | MLX-Serve | `http://localhost:11234/v1`、`http://localhost:11234` | `presets.go:1020` |
| `llamacpp` | llama.cpp | `http://localhost:9931/v1`、`http://localhost:9931` | `presets.go:1034` |
| `strata` | Strata | `http://localhost:8080/v1`、`http://localhost:8080` | `presets.go:1048` |
| `magnitude` | Magnitude | `http://localhost:10100/inference/v1`、`http://localhost:10100/inference/anthropic` | `presets.go:1064` |

**Remote（`KindRemote`）**：`remote-magpie`（另一台电脑的 magpie，`presets.go:1071`，`remote_magpie.go:101`）——Kettu 侧对应「导入 Kettu 供应商草稿」（`rpc-protocol.md §7.5`）或手工填 URL+Key。

**Kettu 现有 `PRESETS`（`plugin/sh.kettu/ui/index.html:776-787`）只有 10 个**（`openai/anthropic/gemini/deepseek/moonshot/zhipu/qwen/openrouter/ollama/custom`），且 Anthropic 写的是 `https://api.anthropic.com`（缺 `/v1`，与 `ApiKeyAdapter` 不匹配，见 G1）。

---

## 3. 订阅账号（OAuth / 本机 CLI）与字段映射

### 3.1 Magpie 订阅来源

| authType（Kettu） | Magpie agent | Magpie 登录方式 | 源码 |
|---|---|---|---|
| `oauth_copilot` | `copilot`（`copilotProvider` `account.go:2064`） | GitHub **Device Flow**（OAuth App `{GITHUB_OAUTH_CLIENT_ID}`，scope `read:user`） | `copilot_signin.go:31-40, 74, 106` |
| `oauth_openai_codex` | `codex`（`codexProvider` `account.go:1489-1503`） | ChatGPT **PKCE**（`codex login` 同款 client `{OAUTH_APPLICATION_ID}`）或 **Device Code**（`codex_device_signin.go:26, 66-160`） | `signin.go:39-45, 382-394` |
| `oauth_gemini` | `gemini`（`googleProvider` `google.go:1654-1688`，`geminiApp` `google.go:73-82`） | Google **PKCE**（Gemini CLI 的 OAuth client） | `google.go:64-82, 1784-1799` |
| `cli_claude` | `claude`（`claudeProvider` `account.go:1267-1285`） | 跑本机 `claude auth login --claudeai`（Claude Code 自己登录，magpie 只读回账号） | `claude_signin.go:3-6, 130, 184` |
| —（Magpie 专有） | `antigravity` | Google PKCE（Antigravity 的 OAuth client） | `google.go:84-92`；Kettu 暂无对应 authType |

重复账号在 Magpie 里按 `Agent + User`（账号名，常为邮箱/登录名）唯一（`logins.go` / `accounts`；`copilot_accounts.go:362-402`），而 Kettu 用 `types.Account.ID` + `label` + `TokenData`。

### 3.2 字段映射：Magpie 账号 ↔ Kettu `types.Account`

| Magpie 来源 | Kettu 字段 | 说明 |
|---|---|---|
| `Account.Agent`（`codex`/`copilot`/`gemini`/`claude`） | `Upstream.AuthType`（`oauth_openai_codex`/`oauth_copilot`/`oauth_gemini`/`cli_claude`） | 一个上游一个 authType；同一 Magpie 里一个 agent 的多个账号 → 同一 Kettu 上游的多个 `accounts[]` |
| 账号名 `User`（email / GitHub login / `login@host`） | `Account.Label` | 展示用；`label` 最大 128 字符 |
| — | `Account.ID` | Kettu 生成（`id` 规则 `^[a-z0-9][a-z0-9_-]{0,47}$`）；稳定键 |
| 登录/停用状态（`Account.on` / `off`） | `Account.Enabled` | |
| 账号权重 `Provider.AccountWeights`（`provider.go:304-311`） | `Account.Weight` | Magpie 默认 1 |
| 账号固定一个 key/账号（`Group.Accounts` / `Member.Account`） | 无（Kettu 用成员/账号池策略） | 见 `routing.md` |
| 配额窗口 `provider.QuotaWindow`（`subscription_usage.go:31-129`：`Name`, `Used`(0–100), `ResetsAt`(RFC3339), `Span`, `Model`, `Pool`, `Lane`, `Free`...） | `Account.QuotaInfo.Plan` + `windows[]{name, usedPercent, resetsAt}`（`types.go:235-247`） | `Used`(float) → `usedPercent`(int 0–100，四舍五入/截断)；`ResetsAt` RFC3339 → Unix 毫秒；`Plan` ← `SubscriptionQuota.Plan`（`subscription_usage.go:287`）。Magpie 的 `Model`/`Pool`/`Lane`/`Family` 字段 Kettu 无 → 缺口 G3 |
| 账号过期时间 | `Account.ExpiresAt`（Unix 毫秒） | Codex/Gemini：access token 到期；Copilot：`tokenData.copilotExpiresAt` |
| 冷却/休息 `Rest`（`routing.go:1527-1572`） | `Account.CooldownUntil`（Unix 毫秒） | Kettu 只保存「冷却结束时间」，不保存 Magpie 的 `Why`/`By`/`Failures`/`Key` → 缺口 G4 |

### 3.3 `TokenData` 映射

| Magpie 凭证字段 | Kettu `types.TokenData`（`types.go:174-183`） | 来源 |
|---|---|---|
| Codex `auth.json`：`tokens.access_token` / `refresh_token` / `id_token` / `account_id` | `accessToken` / `refreshToken` / `idToken` / `accountId` | `signin.go:926-973`；`codex` 登录后写回 `~/.codex/auth.json` 形状（`signin.go:957-965`） |
| Codex 登录方式（browser PKCE / device） | `source`：`browser_pkce` / `device_code`；本机导入 `local_import` | `signin.go:382-394`；`codex_device_signin.go:28-32` |
| Copilot：GitHub OAuth token | `accessToken` | `copilot_signin.go:106-140` |
| Copilot：换取的短期 Copilot session token | `copilotToken` + `copilotExpiresAt`（Unix 毫秒） | `account.go:1783-1790, 2141-2165`；token 端点 `https://api.github.com/copilot_internal/v2/token`（`account.go:1748`），GHE：`https://api.<name>.ghe.com/copilot_internal/v2/token`（`copilot_ghe.go:90-95`） |
| Copilot Enterprise host（`<name>.ghe.com`） | 无字段（缺口 G5） | `copilot_ghe.go:24-45`；`copilotHostOf` |
| Gemini：`access_token` / `refresh_token` / `expiry_date` / `project_id` | `accessToken` / `refreshToken` / `ExpiresAt` / `projectId` | `google.go:1801-1830`；`~/.gemini/oauth_creds.json` 同名字段（`discover.go:323-352`） |
| Claude：`claudeAiOauth.accessToken` / `refreshToken` / `expiresAt` / `subscriptionType` | `accessToken` / `refreshToken` / `ExpiresAt` / `quotaInfo.plan` | `~/.claude/.credentials.json`；Claude Code 自己维护刷新（`magpie:internal/provider/account.go:465-475`） |
| setup token `sk-ant-oat01-…`（`claude setup-token`） | `accessToken`（前缀 `sk-ant-oat`） | `claude_setup_token.go:37-95`；`account.go:1207` |
| 未识别字段 | `TokenData.Extra`（JSON 原样保留回写，`types.go:186-228`） | 契约要求不丢字段 |

### 3.4 OAuth 流程细节（1:1 对齐）

#### 3.4.1 Copilot：GitHub Device Flow（`kind: "device_code"`）

| 项 | Magpie 值 | 源码 |
|---|---|---|
| Device code 端点 | `POST https://github.com/login/device/code`（form：`client_id={GITHUB_OAUTH_CLIENT_ID}`, `scope=read:user`；`Accept: application/json`） | `copilot_signin.go:36, 74` |
| Token 端点 | `POST https://github.com/login/oauth/access_token`（form：`client_id`, `device_code`, `grant_type=urn:ietf:params:oauth:grant-type:device_code`） | `copilot_signin.go:37, 106-107` |
| 校验页 | `verification_uri`（通常 `https://github.com/login/device`） | `copilot_signin.go:84-87` |
| 轮询状态 | `authorization_pending` 继续；`slow_down` 间隔 +5s；`expired_token` 失败；`access_denied` 失败 | `copilot_signin.go:117-126` |
| GHE | host 取 `<name>.ghe.com`：device `https://<name>.ghe.com/login/device/code`、token `https://<name>.ghe.com/login/oauth/access_token`、页面 `https://<name>.ghe.com/login/device` | `copilot_ghe.go:69-88`；`CopilotHost` `28-45` |
| 登录后查询账号 | `GET https://api.github.com/user`（`Authorization: token <gh_token>`） + `GET https://api.github.com/copilot_internal/user` 得 plan | `copilot_accounts.go:362-402` |
| 换取 Copilot 会话 token | `GET <copilotTokenURL>`（`Authorization: token <gh_token>`，带 `copilotHeaders`）→ `{token, expires_at(Unix 秒), endpoints.api}` | `account.go:2141-2165` |
| 错误容忍 | 连续 5 次轮询失败终止（`copilotPollMisses=5`） | `copilot_signin.go:23, 113-116` |

Kettu 现状：`oauth.DefaultEndpoints`（`gateway/internal/oauth/refresher.go:40-58`）已对齐 client id / scope / 两个 URL；**差异**：`exchangeCopilotToken`（`refresher.go:354-393`）仍带旧伪装头 `Editor-Version: vscode/1.96.0`、`Editor-Plugin-Version: copilot-chat/0.24.0`、`User-Agent: GitHubCopilotChat/0.24.0`，而 Magpie 是 `vscode/1.140.0`、`copilot-chat/0.68.0`、`GitHubCopilotChat/0.68.0`（`account.go:1752-1757`）；另缺 GHE host 字段。

#### 3.4.2 Codex / ChatGPT（`kind: "browser_pkce"` 或 `device_code`）

| 项 | Magpie 值 | 源码 |
|---|---|---|
| Authorize URL | `https://auth.openai.com/oauth/authorize` | `signin.go:39` |
| Client ID | `{OAUTH_APPLICATION_ID}` | `account.go:1422` |
| Token URL | `https://auth.openai.com/oauth/token` | `account.go:1426` |
| 回调地址 | **固定** `http://localhost:1455/auth/callback`（OpenAI 只回调 1455；被占用时不阻止，提示粘贴回调地址/代码） | `signin.go:40-42, 382-386, 536-629` |
| query 参数 | `response_type=code`、`client_id`、`redirect_uri`、`scope=openid profile email offline_access api.connectors.read api.connectors.invoke`、`code_challenge`（S256，verifier 48 字节 base64url）、`code_challenge_method=S256`、`id_token_add_organizations=true`、`codex_cli_simplified_flow=true`、`state`（24 字节 base64url）、`originator=codex_cli_rs` | `signin.go:45, 385-393, 277`；`randomToken` `signin.go:242-246` |
| Token 交换 | `POST auth.openai.com/oauth/token`（form：`grant_type=authorization_code`, `code`, `redirect_uri`, `client_id`, `code_verifier`）+ `codexClientHeaders`（`originator: codex_cli_rs`、`User-Agent: codex_cli_rs/<ver> (...)`） | `signin.go:926-943` |
| Refresh | `POST https://auth.openai.com/oauth/token`，**JSON** body：`{client_id, grant_type:"refresh_token", refresh_token, refresh_reason}`，需 30s 等完（旋转 refresh token） | `account.go:1692-1742`；`codex_request.go:162-170` |
| Device Flow（备选） | `POST https://auth.openai.com/api/accounts/deviceauth/usercode` `{client_id}` → 用户页 `https://auth.openai.com/codex/device`；轮询 `POST /api/accounts/deviceauth/token` `{device_auth_id, user_code}`（403/404=未输入；200 返回 `{authorization_code, code_verifier}`）→ `codexExchange(..., base+"/deviceauth/callback")`；等待 15 分钟，连续 5 次失败终止 | `codex_device_signin.go:26-37, 66-160` |
| account_id 提取 | ID token 的 `https://api.openai.com/auth` claim 里的 `chatgpt_account_id`；plan 取 `chatgpt_plan_type` | `signin.go:948-970`；`codex_projects.go:99,125` |
| 刷新返回字段 | `{id_token, access_token, refresh_token}` | `account.go:1725-1739` |

Kettu 现状：`refresher.go:47-51` 的 authorize/token/client 一致，但 `CodexScope` 只有 `openid profile email offline_access`（缺 `api.connectors.read api.connectors.invoke`），`CodexCallback` 为 `"127.0.0.1:0"`（随机端口）而 Magpie 固定 `localhost:1455`，PKCE 请求缺 `id_token_add_organizations`、`codex_cli_simplified_flow`、`originator`；refresh 用 form 而非 JSON；token 交换不带 Codex 头。缺口 G6。

#### 3.4.3 Gemini CLI（`kind: "browser_pkce"`）

| 项 | Magpie 值 | 源码 |
|---|---|---|
| Authorize | `https://accounts.google.com/o/oauth2/v2/auth` | `google.go:64` |
| Token | `https://oauth2.googleapis.com/token` | `google.go:66` |
| Client | `{GOOGLE_OAUTH_CLIENT_ID}`；secret `{GOOGLE_OAUTH_CLIENT_SECRET}`（CLI 内置） | `google.go:77-78` |
| Scopes | `cloud-platform`, `userinfo.email`, `userinfo.profile` | `google.go:79-80` |
| 回调 | `http://127.0.0.1:<port>/oauth2callback`（随机端口） | `google.go:81, 1784-1785` |
| query 参数 | `client_id`, `redirect_uri`, `response_type=code`, `scope`, `access_type=offline`, `prompt=consent`, `state`, `code_challenge`, `code_challenge_method=S256` | `google.go:1786-1796` |
| 交换 | form：`grant_type=authorization_code`, `code`, `redirect_uri`, `client_id`, `client_secret`, `code_verifier` | `google.go:1801-1806` |
| 查询用户 | `GET https://www.googleapis.com/oauth2/v2/userinfo?alt=json` | `google.go:67` |
| Refresh | form：`grant_type=refresh_token`, `refresh_token`, `client_id`, `client_secret`；提前 2 分钟刷新 | `google.go:430-446` |
| 项目/额度 | 用 Code Assist `loadCodeAssist` 找 Cloud Project（`project` 字段）；模型列表 `fetchAvailableModels` | `google.go:589-622, 1051-1103` |
| Antigravity（扩展，不在 Kettu authType） | client `{REFERENCE_NUMBER}-…`、callback `http://localhost:<port>/oauth-callback`、scope 增加 `cclog` 与 `experimentsandconfigs`、端点 `daily-cloudcode-pa.googleapis.com`、UA `antigravity/hub/<ver> <os>/<arch>` | `google.go:84-92, 471-476` |

Kettu 现状：`refresher.go:53-57` 的 client id / auth / token URL 一致但 **缺 client secret**（`GeminiClientSecret` 未设默认，`refresher.go:54-56`），scope 只有 `cloud-platform userinfo.email`，回调路径是 `/auth/callback` 而非 `/oauth2callback`。缺口 G7。

#### 3.4.4 Claude（`cli_claude`）：`claude auth login`

Magpie 不自己发起 Anthropic OAuth；它运行本机 `claude` CLI 的 `auth login --claudeai`，用 `BROWSER` 环境变量截获打开的链接（`claude_signin.go:3-6, 161-200`），用户完成后读取 Claude Code 写入的凭证（`~/.claude/.credentials.json` 的 `claudeAiOauth`），也支持 `claude setup-token` 印出的 `sk-ant-oat…`（`claude_setup_token.go`）。Kettu 的 `cli_claude` 走 `oauth.discoverLocal` + `local_import`（`rpc-protocol.md §4.5`），`CLIClaudeAdapter` 在有 `accessToken` 时直接用 `Authorization: Bearer <token>` + `anthropic-beta: oauth-2025-04-20` 调 `https://api.anthropic.com/v1`（`gateway/internal/upstream/cli_claude.go:18, 66-75`）；无 token 时走本机 `claude` CLI 子进程。**注意**：Magpie 对 Claude 订阅账号根本不把 OAuth token 重放给 HTTP API，而是驱动真实 Claude Code 二进制（`magpie:internal/gateway/claude_subscription.go:3-8`）；Kettu 现有的「Bearer + oauth beta」直连属于非对齐路径，需在 v0.3 决定是否保留（见 §6.2 差距 D2）。

---

## 4. 请求头伪装与注入规则（Headers / UA / Session）

### 4.1 默认 User-Agent 与透传规则

- Magpie 自身 UA：`magpie/<Version>`（`magpie:internal/gateway/user_agent.go:12`）。
- `Provider.PassesUserAgent()`（`magpie:internal/provider/user_agent.go:9-14`）：`key + URL` 且未设 `magpieUserAgent` 且不是 `OwnClient` 的供应商，**默认透传调用方 agent 的 User-Agent**（agent 没给时用 `magpie/<ver>`）。`OwnClient`（`user_agent.go:17-20`）= OpenCode / Cline / Kilo / remote-magpie，它们发自己固定的客户端身份：
  - OpenCode：`User-Agent: opencode/latest/<ver>/cli`，并带 `b3`, `traceparent`, `x-opencode-client: cli`, `x-opencode-project`, `x-opencode-session-id`（`opencode_client.go:45-47, 168-195`）
  - Cline：`Cline/0.0.51` + `HTTP-Referer: https://cline.bot`, `X-Title: Cline`, `X-IS-MULTIROOT: false`, `X-CLIENT-TYPE: cline-desktop`, `X-CLIENT-VERSION`, `X-PLATFORM: Cline Desktop`, `X-PLATFORM-VERSION: 0.0.51`, `X-CORE-VERSION: 0.2.2`（`cline.go:25-49, 77-81`）
  - Kilo：`Kilo-Code/7.8.3`, `HTTP-Referer: https://kilocode.ai`, `X-Title: Kilo Code`, `X-KILOCODE-EDITORNAME: Kilo CLI 7.8.3`；会话时另带 `x-kilocode-mode: code`, `X-KILOCODE-TASKID`, `x-session-affinity`, `X-Session-Id`（`kilo.go:18, 33-49`）
- `Provider.MagpieUserAgent: true` 强制所有请求用 `magpie/<Version>`（`provider.go:614-624`）。
- 用户 `Headers` 里若写了 `User-Agent`，永远最后覆盖（`gateway.go:9664-9668` 注释）。
- 请求头透传白名单 `PassHeaders` / 响应头回传 `ReplyHeaders`：`requestheaders.go:8-32, 125-153`；禁止透传 `Authorization`, `X-Api-Key`, `X-Goog-Api-Key`, `Api-Key`, `Cookie`, `Content-*`, `Proxy-*`, `Sec-*`, `X-Magpie-*`。

**Kettu Gateway 当前**：`applyExtraHeaders` 对每个 adapter 的 `Send/Stream/FetchModels` 应用 `u.ExtraHeaders`（`gateway/internal/upstream/registry.go:68,136,186-192,222`）；**没有** `userAgent` / `magpieUserAgent` / `passHeaders` 字段，也**没有**设置任何默认 `User-Agent` 头（Go `http.Client` 默认 `Go-http-client/1.1` 会被收到）。缺口 G2。

### 4.2 各订阅/协议的具体头（Magpie 事实）

| 供应商 | 头 | 源码 |
|---|---|---|
| **Codex（ChatGPT 账号）** | `Authorization: Bearer <access_token>`；`chatgpt-account-id: <account_id>`；`version: <codex ver>`；`originator: codex_cli_rs`；`User-Agent: codex_cli_rs/<ver> (<OS>; <arch>) <term>`（mac `Apple_Terminal/455`、win `WindowsTerminal`、linux `xterm-256color`；OS 版本如 `Mac OS 26.6.0` / `Windows 10.0.26100` / `Linux 6.8.0`；arch `x86_64`/`arm64`）；`Accept: text/event-stream`；**不发 `OpenAI-Beta`**（Codex HTTP 从不发）；从 body 的 `prompt_cache_key` 派生 `session-id` 和 `thread-id` 头（删除旧 `session_id`/`conversation_id`）；`X-Codex-Routing-Hint: model=<m>[;tier=<t>]`（`service_tier` 为 `priority`/`ultrafast` 时带 tier；`X-Codex-Guardian: reviewer` 跳过）；`X-Codex-Turn-Metadata` 里的 `model` 改写为实际上游模型 | `codex_request.go:39-70, 94-113, 162-170, 255-288, 297-306, 329-365`；`codex_models.go:37`（`codexClientVersion = "0.169.1"`） |
| Codex Desktop 客户端模式（`CodexClient()=="desktop"`） | `originator: Codex Desktop`；`User-Agent: Codex Desktop/<ver> (<os>; <arch>) unknown (Codex Desktop; 26.1026.10807)` | `codex_request.go:162-167, 218-238` |
| Codex 请求体改写 `codexBody` | 删除 `max_output_tokens`, `max_completion_tokens`, `temperature`, `top_p`, `previous_response_id`, `user`, `safety_identifier`, `prompt_cache_options`；`service_tier: fast`→`priority`，非 `priority/ultrafast` 删除；`input` 字符串包成 `[{type:"message",role:"user",content:[{type:"input_text",text}]}]`；补 `prompt_cache_key`；`store=false` | `codex_request.go:559-660` |
| **Copilot（编辑器登录）** | `Authorization: Bearer <copilot_session_token>`；`Editor-Version: vscode/1.140.0`；`Editor-Plugin-Version: copilot-chat/0.68.0`；`Copilot-Integration-Id: vscode-chat`；`User-Agent: GitHubCopilotChat/0.68.0`；`X-GitHub-Api-Version: 2026-01-09`（聊天）；`/models` 请求用 `X-GitHub-Api-Version: 2026-08-01`；`Openai-Intent: conversation-panel`；`X-Initiator: user`（最后一条消息 role=user）否则 `agent`；含图片时 `Copilot-Vision-Request: true` | `account.go:1750-1781, 1997-2025, 2270-2286` |
| Copilot CLI（`copilot/1.0.88` 直发） | `Editor-Version: copilot/1.0.88`；`Copilot-Integration-Id: copilot-developer-cli`；`X-GitHub-Api-Version: 2026-07-01`；`User-Agent: copilot/1.0.88`（不换 session token） | `copilot_cli.go:32-37` |
| **Gemini CLI（Code Assist）** | `Authorization: Bearer <access_token>`；`User-Agent: GeminiCLI/0.61.0/<model> (<platform>; <arch>; terminal)`（platform: `darwin`/`win32`/`linux`；arch `x64`/`arm64`；无模型时 `gemini-2.5-pro`）；请求体是 Code Assist envelope `{model, project, user_prompt_id, request}`；列表/引导头 `User-Agent: GeminiCLI/... google-api-nodejs-client/10.3.0`, `X-Goog-Api-Client: gl-node/22.21.1`（Antigravity 引导）；请求不带 `Accept` | `google.go:127-128, 471-482, 1696-1725, 823-826` |
| Antigravity（扩展） | `User-Agent: antigravity/hub/<ver> <os>/<arch>`；envelope 增 `userAgent: antigravity`, `requestType: agent`, `requestId: agent-<rand>`, `request.sessionId` | `google.go:471-476, 1704-1712` |
| **API Key 透传 Claude Code 请求头** | 仅当 `p.Account == nil && claudeCodeUA(ua)`（`User-Agent` 以 `claude-cli/` 开头）且目标为 Anthropic：把来源请求的 `User-Agent`, `x-app`, `anthropic-*`, `x-stainless-*`, `x-claude-code-*` 原样带上（绝不带 `x-api-key`） | `gateway.go:9674-9690, 10064-10087` |
| API Key 透传 Codex 请求头 | `p.Account == nil` 且目标 Chat/Responses 且来源是 Codex 回合：带 `user-agent`, `originator`, `session-id`, `thread-id`, `x-codex-*` 原样 | `gateway.go:9696-9725, 10161-10167`；`codexHeader` |
| Anthropic 版本头 | 任何 Anthropic 上游请求都设 `anthropic-version: 2023-06-01`；若来源请求带了 `anthropic-version` / `anthropic-beta` 则沿用；用户 `Headers` 的 `anthropic-beta` 追加合并 | `gateway.go:9672-9695`；`account.go:307-310` |
| OpenAI 兼容 | `Content-Type: application/json`, `Accept: application/json, text/event-stream`（流式）/ `application/json`（非流式）；`User-Agent` 见上 | `gateway.go:9650-9664` |
| 会话头（Magpie 读取的客户端会话 ID） | 列表 `sessionHeaders`：`x-opencode-session`, `x-session-affinity`, `x-session-id`, `session_id`, `session-id`, `x-claude-code-session-id`, `x-conversation-id`, `x-deepseek-harness-session-id`, `agent-session-id`, `x-mavis-session-id`, `x-grok-session-id`, `x-magpie-claude-session`；优先 `X-Magpie-Session`（`gateway.go:15152-15157, 15208-15226`） |  |
| 其他 | OpenAI 兼容请求的 `prompt_cache_key`（`chat.go:1447-1466`；`responses.go:2158`）；模型列表/测试请求的 UA 是 `magpie`（`catalog/gemini_list.go:134`） | |

### 4.3 Kettu Gateway 侧对应的缺口

- 现有 adapter 头：
  - `APIKeyAdapter`：Anthropic 只发 `x-api-key`（不发 `Authorization: Bearer`，而 Magpie 对第三方 Anthropic 默认两个都发且 `authHeader` 可调）；没有 `authHeader` / `anthropic-version` 透传/`anthropic-beta` 合并；`gateway/internal/upstream/apikey.go:87-102`。
  - `CodexAdapter`：`Authorization` + `ChatGPT-Account-Id` + `OpenAI-Beta: responses=experimental`（Magpie **不发** `OpenAI-Beta`），无 `originator`/`User-Agent`/`version`/`session-id`/`thread-id`/`X-Codex-Routing-Hint`；`gateway/internal/upstream/codex.go:72-79`。
  - `CopilotAdapter`：`Editor-Version: vscode/1.96.0`、`Editor-Plugin-Version: copilot-chat/0.24.0`、`Openai-Intent: conversation-panel`；缺 `User-Agent`/`X-GitHub-Api-Version`/`X-Initiator`/`Copilot-Vision-Request`/`Copilot-Integration-Id` 已有但版本旧；`gateway/internal/upstream/copilot.go:79-88`。
  - `GeminiOAuthAdapter`：`Authorization` + `x-goog-user-project`，无 Code Assist envelope、无 `User-Agent`；`gateway/internal/upstream/gemini.go:68-74`。
  - `CLIClaudeAdapter`：`anthropic-version`；`sk-ant-oat*` 走 `Authorization: Bearer` + `anthropic-beta: oauth-2025-04-20`；`gateway/internal/upstream/cli_claude.go:66-75`。
  - `registry.go:178-183` 的 `base + path` 拼接：Anthropic `path=/messages`（需要端点在 `.../v1`），Chat `/chat/completions`，Responses `/responses`，Gemini `/models/<m>:generateContent`（与 Magpie `GeminiPath` 一致）。
- 计划在契约中新增字段（不要求本阶段改 Go）：`userAgent`、`magpieUserAgent`（或 `passUserAgent`）、`passHeaders`、`extraBody`、`replyHeaders`、`authHeader`、`sessionHeaders`（或内置会话头列表）、`timeoutMs`、`firstTokenSec`、`retryPolicy`、`active`（停用/启用已在 `enabled`）。见 §5 与 `config-schema.json`。

---

## 5. 模型列表与模型来源（Model Sources）

### 5.1 `upstreams.fetchModels` 的来源规则（按 authType）

| authType | Magpie 模型列表来源 | 请求细节（URL / 头） | 源码 |
|---|---|---|---|
| `api_key`（Chat/Responses/Anthropic） | `GET <base>/v1/models` 或 `<base>/models`（按 base 形态）：`listURLs(base, anthropic)` 会依次探测 `<base>/models`、`<base>/v1/models`、去尾缀后的 `<root>/v1/models` 等，命中即用（`FetchAtListed` 去重并记住） | `Accept: application/json`；Bearer（OpenAI）/ `x-api-key`+`anthropic-version: 2023-06-01`（Anthropic）；解析 OpenAI `{data:[{id, name, context_length, max_tokens?, supported_parameters?, ...}]}` 或 Anthropic `{data:[{id, display_name, ...}]}` | `catalog/live.go:762-812, 910-939`；`gateway.go:9664-9675` |
| `api_key`（Gemini） | `GET <Gemini base>/models?pageSize=1000`（翻页 `pageToken`，最多 20 页；429/400 降 pageSize 重试；401 时改 Bearer 重试） | 头 `x-goog-api-key` 或 `Authorization: Bearer`，`User-Agent: magpie`；响应 `models/{name}` 去掉 `models/` 前缀 | `catalog/gemini_list.go:43-93, 126-150`；`provider/models.go:1156-1170` |
| `oauth_openai_codex` | `GET https://chatgpt.com/backend-api/codex/models?client_version=<codexVersion>`；响应 `{models:[...]}`；`parseCodexModels`/`parseCodexHidden` | Codex 头（Bearer、chatgpt-account-id、originator、UA、version）；失败时保留上次列表 | `provider/codex_models.go:65-97, 117, 372, 436` |
| `oauth_copilot` | `GET https://api.githubcopilot.com/models`（GHE：`https://copilot-api.<name>.ghe.com/models`） | `Authorization: Bearer <copilot_token>` + Copilot 头 + `X-GitHub-Api-Version: 2026-08-01`（CLI 直连 token 时不额外发版本头）；响应 `data[]` 取 `id`, `name`, `vendor`, `capabilities`（`limits.max_context_window_tokens` 等） | `provider/account.go:2270-2298, 1750-1781` |
| `oauth_gemini`（Gemini CLI） | Code Assist `POST <cloudcode-pa>/v1internal:fetchAvailableModels`（`{project}`）；无结果回退内置 `geminiModels` 清单 | `Authorization: Bearer <token>`，`User-Agent: GeminiCLI/...`；请求前先用 `loadCodeAssist` 获取 project | `provider/google.go:1051-1103, 1243-1306, 880` |
| `cli_claude` | 不请求 Anthropic：模型列表来自 models.dev 目录（`claudeModels()`）+ Claude Code 自己抓取的清单（`claude_code_models.go`） | — | `provider/account.go:1272-1283`；`provider/claude_code_models.go` |
| 决策模型（`Decide`） | 单独目录（不入 chat 列表） | — | `presets.go` 中 `Decide` |

**Kettu 现状**：`upstreams.fetchModels` 对 `api_key` 只用第一个协议端点 `joinBasePath(ep.BaseURL, "/models")`（`gateway/internal/upstream/apikey.go:67-78`），不探测 `<root>/v1/models`、不翻页、Gemini 不识别 `models/` 前缀；订阅类型走 adapter 的 `FetchModels`（Copilot `/models`、Codex 仅当 `u.Protocols.Chat != ""` 时请求 `/models`，否则内置清单；Gemini 拉 `.../v1beta/models` 而非 Code Assist；Claude 内置清单）。`oauth.BuiltinModelsFor`（`gateway/internal/oauth/manager.go:880-906`）的内置清单与 Magpie 不一致（如 Codex 内置 `gpt-5.2-codex/gpt-5.2/o4-mini`，Copilot `gpt-4o/claude-sonnet-4/o3-mini`），对齐后应改为「订阅拉取失败时才回退内置」，并同步 Magpie 的内置回退清单（`google.go:880-1020`、`antigravityModels`、`catalog.Codex`、`claudeModels`）。

### 5.2 模型别名与对外 ID

Magpie 没有独立的「模型 alias」字段：它用 `provider/model` 全名作为模型 ref（`Provider.ID + "/" + model`），`/v1/models` 的 `id` 即 `provider/model`；路由组的 `id` 是 `group/<id>`（`group.go:42-51`, `autoref.go:143-151`）；自动发现组是 `auto/<model>`（`autoref.go:159-177`）。`Group.ListedAs`（`group.go:226-234`）允许路由组用另一个对外名（`group/<ListedAs>`）。

Kettu Gateway 的 `types.Model`（`types.go:141-149`）有 `id`, `alias`, `name`, `contextWindow`, `maxOutputTokens`, `reasoning`；`alias` 是 Kettu 侧扩展（Magpie 无），保持 Kettu 语义：同一上游内 `id` 与 `alias` 不能重复（`config/validate.go:120-138`）；`/v1/models` 的 `id` 使用 `alias` 优先（`gateway/internal/proxy/network.go:98-120`）。

**模型注入（Kettu 模型列表）** 的 1:1 规则见 `docs/parity/routing.md` §5 与 `docs/contracts/rpc-protocol.md` §7.1/§7.3：网关的 `ExposedModels`（`gateway/internal/proxy/network.go:63-149`）顺序固定为 `group/<id>` → `auto/<model>` → `<upstreamId>/<model>`，与 Magpie `/v1/models` 列表形态（`listModels` `gateway.go:2707-2996`，模型行 `modelObject` `gateway.go:2045-2105`）的字段对应如下：

| Magpie `/v1/models` 行字段（`gateway.go:2059-2105, 2119-2142`） | Kettu `ProviderModel`（`types/rpc.go:602-608`）/ `GET /v1/models` | 说明 |
|---|---|---|
| `id`（`group/<id>`、`auto/<model>`、`provider/model`） | `id` | 一致 |
| `object: "model"`, `type: "model"`, `created: 0`, `created_at: "2025-01-01T00:00:00Z"` | `object: "model"`, `created`（网关启动时间戳） | Kettu 缺 `type`/`created_at`；`created` 固定 0 更贴近 Magpie |
| `owned_by`（provider id；组为首个成员的 provider id，`group.go:2517`） | `owned_by: "kettu-gateway"` | 对齐可改为上游 id / 组 id（非破坏性新增可选字段） |
| `display_name` / `magpie_label` | `display_name`（= `ProviderModel.Name`） | 一致；`magpie_label` 是 Magpie 专有 |
| `reasoning`（`Thinks()` = `Reasoning || len(Efforts)>0`，`modelprefs.go:1383`） | —（`ProviderModel` 未暴露） | 缺口 G8：`ProviderRegistration.models[]` 的 `ProviderModelInput` 有 `reasoning`（`packages/plugin-api/index.d.ts:4393-4402`），但 `types.ProviderModel` JSON 无 `reasoning`；`kettu.exportInfo` 的 `provider.models` 实际只含 `id/name/contextWindow/maxOutputTokens/reasoning`（`rpc.go:602-608` 已含 `reasoning`，只是当前 `ExposedModels` 未赋值给组/自动模型） |
| `context_window` / `context_length` / `max_input_tokens` | —（`ProviderModel.ContextWindow` 未在 `/v1/models` 输出） | `/v1/models` 响应（`proxy/server.go:352-379`）只输出 `id/object/created/owned_by/display_name`；缺口 G9 |
| `max_output_tokens`（`PublishedOutput` `models.go:6108`） | — | 同上 |
| `supported_reasoning_levels` / `reasoning_levels` | — | Kettu 无 reasoning levels；`Model.reasoning` bool 足够 |
| `tool_call: true` / `supported_parameters` | — | 可选对齐 |
| `description`（路由组 `note`） | — | Kettu 无 `note`（缺口 G10，可选） |
| `native_endpoints` | — | Kettu 无 |
| 列表外壳 `{object:"list", data:[...], has_more:false, first_id, last_id}`（`gateway.go:2989-2995`） | `{object:"list", data:[...]}`（`server.go:375-378`） | Kettu 无 `has_more/first_id/last_id` |
| Gemini 列表 `{models:[{name:"models/<id>", displayName, supportedGenerationMethods, inputTokenLimit, outputTokenLimit}]}`（`gateway.go:3689-3697`；`geminiModel`） | `{models:[{name:"models/<id>", displayName, supportedGenerationMethods, inputTokenLimit, outputTokenLimit}]}`（`server.go:381-411`） | 已对齐 |

---

## 6. 需要补充的契约字段与差距清单

> 本节字段将写入 `docs/contracts/config-schema.json`（`types.Upstream` / `types.Account` / `types.RouteGroup`）与 `docs/contracts/rpc-protocol.md`；Go 实现留待后续阶段。

### 6.1 字段缺口（按 `types.Upstream`）

| 编号 | 建议字段（JSON） | 类型 / 约束 | 对应 Magpie | 说明 |
|---|---|---|---|---|
| G1 | `protocols.anthropic` 归一化约定 | 约定：根到版本段（`.../v1`）；若以裸根保存，adapter 应像 `anthropicBase` 一样自动补 `/v1` | `provider.go:2724-2740` | 现有 `PRESETS` 与 `ApiKeyAdapter` 不一致，契约明确「`Protocols` 均为版本段根」+ 预设导入时补 `/v1` |
| G2 | `userAgent` | string, ≤512 | `Provider.MagpieUserAgent`（反向）、`PassesUserAgent`、用户 `Headers` 里的 UA | 可选：显式固定 User-Agent（空则按 `passUserAgent` 规则） |
| G2b | `passUserAgent` | boolean, default `false` | `Provider.PassesUserAgent()`（默认 true） | Kettu 网关的调用方是 Kettu 自身（不是 agent），默认应发固定 UA（建议 `kettu-gateway/<version>`），`passUserAgent: true` 时透传调用方 UA（对齐 Magpie 对 key+URL 默认透传的行为） |
| G2c | `passHeaders` | string[]（header 名） | `Provider.PassHeaders` | 透传调用方头；禁止 `Authorization`/`Cookie`/`Content-*` 等（`requestheaders.go:16-32`） |
| G2d | `replyHeaders` | string[] | `Provider.ReplyHeaders` | 回传上游响应头 |
| G2e | `extraBody` | object（JSON 字段 → 值，`!name` 覆盖） | `Provider.ExtraBody` | 可选；v0.3 可先入契约 |
| G2f | `authHeader` | `"" \| "x-api-key" \| "bearer"`（默认 `""` = 两者都发） | `Provider.AuthHeader`（`authheader.go:15-21`） | 仅第三方 Anthropic 生效；`anthropic.com`/Bedrock 永远只 `x-api-key` |
| G2g | `magpieUserAgent` | boolean（可选，兼容名） | `Provider.MagpieUserAgent` | 与 `passUserAgent` 二选一；建议契约只用 `passUserAgent` |
| G3 | `quotaWindow.scope` / `model` / `pool` / `lane` / `family` | string（可选） | `provider.QuotaWindow{Model, Pool, Lane, Family}`（`subscription_usage.go:31-129`） | 用于 Smart 的「窗口只计某模型」判断（`windowModel`）与免费池 |
| G4 | `account.rest`（运行态） / `account.cooldownUntil` 已存在；新增 `account.cooldownWhy` / `cooldownBy` | 可选对象或 string | `Rest{Why, By, Failures, Key, Model}`（`routing.go:1527-1572`） | 临时运行态可不入 config，仅 `groups.list.states` 展示；如需持久化可加 |
| G5 | `account.copilotHost`（或 `tokenData.enterpriseHost`） | string, `^[a-z0-9-]+\.ghe\.com$` | `copilotApp.Host` / `copilot_ghe.go:24-45` | GHE Copilot 端点与登录 |
| G6 | Codex OAuth 参数对齐 | 非 schema 字段，写入 rpc-protocol §4 | `signin.go:382-394`；`codex_device_signin.go` | scope 加 `api.connectors.read api.connectors.invoke`；回调 `http://localhost:1455/auth/callback`；`id_token_add_organizations=true`、`codex_cli_simplified_flow=true`、`originator=codex_cli_rs`；token 刷新改 JSON body |
| G7 | Gemini OAuth 参数对齐 | 同上 | `google.go:77-81, 1784-1806` | 加 `client_secret`、callback `/oauth2callback`、scope 补 `userinfo.profile`、`prompt=consent`、`access_type=offline` |
| G8 | `ProviderModel.reasoning` 填充 | 已有类型字段，`ExposedModels` 未填 | `modelprefs.go:1383` | 组/自动模型的 `reasoning` 取成员并集；供 Kettu `providers.register` 使用 |
| G9 | `upstream.userAgent` 等 §4 伪装头默认值 | 见 G2 | 见 §4.2 | 每个 authType 的默认头在 adapter 内实现；契约列出精确值 |
| G10 | `group.note` | string ≤200 | `Group.Note`（`group.go:220, 2829-2836`） | 路由组描述；`/v1/models` 的 `description` |
| G11 | `upstream.note` / `category`（vendor/relay/local/remote） | 可选 string | `PresetDef.Kind` | 仅 UI 分组用；写入契约可选 |

### 6.2 行为差距（本阶段仅记录，不改 Go）

| 编号 | 差距 | 说明 |
|---|---|---|
| D1 | `fetchModels` 的 URL 探测/翻页 | Magpie `FetchAtListed` 多 URL 探测 + Anthropic/OpenAI 分页 `has_more`/`last_id`（`catalog/live.go:788-939, 1268`）；Kettu 单 URL 一次请求 |
| D2 | Claude 订阅直连 token | Magpie 从不把 Claude 订阅 OAuth token 直接打给 Anthropic HTTP API（靠 Claude Code 二进制）；Kettu `CLIClaudeAdapter` 直连。v0.3 需明确保留「直连（OAuth token）」还是只走 CLI（对齐 Magpie） |
| D3 | Copilot 编辑器头版本、`X-Initiator`、`Copilot-Vision-Request`、`Openai-Intent` | Kettu 现有值旧且缺头；以 §4.2 为准 |
| D4 | Codex `OpenAI-Beta` 头 | Kettu 现发 `OpenAI-Beta: responses=experimental`，Magpie **不发**（只在 WebSocket 握手时 Codex 自己发） |
| D5 | Codex 请求体 `codexBody` 改写 | Kettu 原样转发（`rewriteModelInRawJSON`），未删 `temperature`/`max_output_tokens` 等、未补 `store:false`、未补 `prompt_cache_key` |
| D6 | Gemini 订阅的 Code Assist envelope | Kettu `GeminiOAuthAdapter` 把请求直接发到 `generativelanguage.googleapis.com/v1beta/models/<m>:generateContent`；Magpie 订阅账号走 `cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse` + `{model, project, user_prompt_id, request}` envelope |
| D7 | OAuth 本地发现路径 | Magpie 读取 `~/.codex/auth.json`、`~/.claude/.credentials.json`（或 keychain）、`~/.gemini/oauth_creds.json`、`~/.gemini/google_accounts.json`、`~/.config/github-copilot/{hosts,apps}.json`（`%LOCALAPPDATA%\github-copilot\`）、Copilot CLI `~/.copilot/config.json`；Kettu `discover.go` 已覆盖前几种+Windows Copilot 路径，缺 `google_accounts.json`/Copilot CLI（`gateway/internal/oauth/discover.go:18-100`） |

---

## 7. 不确定性与复核方式

- 所有行号以 Magpie commit `4a359a7a…` 为准；Magpie 上游更新频繁，若行号漂移请以函数名搜索（如 `AuthHeaders`、`codexSign`、`copilotAPIHeaders`、`buildGroupEntries`）。
- `presets.go` 中 `Regions` 默认项为数组第一个；预设的 `Model` 列表多数由 models.dev 目录与厂商接口提供，不硬编码在 `presets.go`（仅 `NoList` 预设硬编码）。
- Magpie 的 `Antigravity`、`ChatGPT API`（Sign in with ChatGPT）、`Remote magpie`、各插件订阅（ZCode、Qoder、WorkBuddy、Kiro、Devin、Cursor、Grok、Kimi 等，见 `app.js:12754-12788` `SUBS`）不在 Kettu v0.3 的 5 种 `authType` 内；契约保留扩展位，不在本次对齐范围。
