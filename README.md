<div align="center">

<p><img src="./plugin/assets/icon.png" width="128" alt="Kettu 网关"></p>

# Kettu 网关（kettu-gateway）

[更新日志](./CHANGELOG.md) · 添加供应商时可点击 **OpenAI Chat / Responses / Anthropic** 快捷按钮，组合筛选协议；也可输入「免费 OpenRouter」或「proto:responses 官方」组合搜索。面板显示匹配的 API 预设数量，支持一键重置。多个条件需同时满足；筛选依据为预设地址，无需联网检测。[使用说明](./docs/provider-filters-036.md)

<p><b>把多模型供应商登录、路由组编排与局域网 <code>/v1</code> 共享网关带进 Kettu，做 Kettu 的 Magpie。</b></p>

<p>
  <a href="https://github.com/FJCPC-EDU/kettu-gateway"><img src="https://img.shields.io/badge/version-0.3.6-ff7b29?style=flat-square&labelColor=27272a" alt="version 0.3.6"></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/license-MIT-52525b?style=flat-square&labelColor=27272a" alt="MIT License"></a>
  <a href="./plugin/plugin.json"><img src="https://img.shields.io/badge/Kettu-Tier%203%20native%20%2B%20Tier%202%20plugin-52525b?style=flat-square&labelColor=27272a" alt="Kettu Tier 3 native + Tier 2 plugin"></a>
  <a href="#安装与快速开始"><img src="https://img.shields.io/badge/platform-Windows%20x64-52525b?style=flat-square&labelColor=27272a" alt="Windows x64"></a>
</p>

<p>
  <a href="#架构总览"><b>架构</b></a> &nbsp;·&nbsp;
  <a href="#功能一览"><b>功能</b></a> &nbsp;·&nbsp;
  <a href="#安装与快速开始"><b>安装</b></a> &nbsp;·&nbsp;
  <a href="#客户端接入"><b>接入</b></a> &nbsp;·&nbsp;
  <a href="#开发与测试"><b>开发</b></a> &nbsp;·&nbsp;
  <a href="#参考与致谢--开源协议引用"><b>致谢</b></a>
</p>

</div>

---

Kettu 网关是一个运行在本机的 **多上游 AI 模型路由与协议转换网关**：它把 API Key 供应商和订阅账号（GitHub Copilot、ChatGPT / Codex、Google Gemini、Claude Code）统一接进一个 Go 单进程网关，对外暴露 Anthropic、OpenAI Chat、OpenAI Responses 与 Google Gemini 四种协议端点，并通过 Kettu 插件的一键同步能力直接注册为 Kettu 模型服务商——本机和局域网设备都可以用同一个 `/v1` 地址访问。

- **七页控制台**：左侧边栏与会话侧栏共用供应商、路由、路由组、网关、用量、脱敏、插件七页。
- **单进程网关**：Go 入口嵌入 Magpie 引擎与控制面，编译为单个原生程序。第三方依赖见 `gateway/go.mod` 与 `plugin/THIRD_PARTY_NOTICES`。
- **本机存储**：请保护插件数据目录、请求存档、导出文件及剪贴板中的敏感信息。

## 目录

- [架构总览](#架构总览)
- [功能一览](#功能一览)
- [路由与故障转移](#路由与故障转移)
- [安装与快速开始](#安装与快速开始)
- [客户端接入](#客户端接入)
- [面板与设置](#面板与设置)
- [目录结构](#目录结构)
- [开发与测试](#开发与测试)
- [安全与隐私](#安全与隐私)
- [参考与致谢 / 开源协议引用](#参考与致谢--开源协议引用)

---

## 架构总览

<p align="center">
  <img src="./docs/assets/architecture.svg" alt="Kettu 网关架构总览：Kettu 侧边栏、模型供应商、局域网客户端 → Go 网关（协议入口、鉴权配额、协议编解码、路由引擎、JSON-RPC 控制面）→ 上游供应商（API Key 与 OAuth 订阅）" width="100%">
</p>

```mermaid
flowchart LR
    subgraph Clients["入口与客户端"]
        A["Kettu 左侧边栏<br/>Kettu 网关面板"]
        B["Kettu 模型服务商<br/>kettu-gateway-anthropic / chat /<br/>responses / gemini"]
        C["局域网 / 本机客户端<br/>Claude Code · OpenAI SDK · curl"]
    end

    subgraph Gateway["Go 网关（单二进制 · 127.0.0.1 或 0.0.0.0:18425）"]
        P["协议入口<br/>/v1/messages · /v1/chat/completions<br/>/v1/responses · /v1beta/models/…"]
        Auth["访问密钥与配额<br/>网关密钥管理"]
        Codec["协议编解码<br/>4 协议流式互转 · 同协议快速透传"]
        Router["路由组与故障转移<br/>5 策略 · 嵌套组 · 规则分流<br/>粘性会话 · 冷却 · 账号池"]
        RPC["JSON-RPC 2.0 控制面<br/>gateway.status · bridge.*<br/>http.request · http.chunk"]
    end

    subgraph Upstreams["上游供应商"]
        U1["API Key 上游<br/>49+ 个内置预设 + 自定义端点"]
        U2["OAuth 订阅上游<br/>Copilot · Codex · Gemini · Claude"]
    end

    A -->|"Tier 1 页面 → Tier 2 main.js<br/>ui.postMessage / RPC"| RPC
    B -->|"HTTP · loopback key"| P
    C -->|"HTTP · 网关密钥"| P
    P --> Auth --> Codec --> Router --> U1
    Router --> U2
    RPC -->|"配置 / 状态 / 日志事件"| P
    RPC -->|"管理控制面"| Router
```

> 分层与传输：Kettu 插件页面（Tier 1，`plugin/sh.kettu/ui/index.html`）没有网络访问能力，只能通过 `kettu.postMessage` 与 Tier 2 沙箱脚本（`plugin/sh.kettu/main.js`）通信；Tier 2 把 JSON-RPC 2.0 请求按行写入 Go 网关的 stdin，并从 stdout 读取响应与事件（`event.gateway.state`、`event.log.entry`、`event.oauth.completed`）。纯 HTTP 数据面（`/v1/*`）与 RPC 控制面相互独立，互不阻塞。完整协议契约见 [`docs/contracts/rpc-protocol.md`](./docs/contracts/rpc-protocol.md) 与 [`docs/contracts/config-schema.json`](./docs/contracts/config-schema.json)。

## 功能一览

| 模块 | 能力 |
| --- | --- |
| **上游供应商** | 内置 **49+ 个供应商预设**（覆盖订阅、模型厂商、中转与本地推理四类），包括 OpenAI、Anthropic、Google Gemini、Vertex AI、DeepSeek、xAI、Kimi、Zhipu GLM、MiniMax、Qwen、OpenRouter、SiliconFlow、Groq、Mistral、Together AI、Fireworks、Ollama、LM Studio、vLLM、llama.cpp 等；也支持任意自定义端点、额外请求头、模型别名与上下文/推理标记。 |
| **OAuth 订阅登录** | GitHub Copilot（Device Flow，浏览器输入授权码）、ChatGPT / Codex（浏览器 PKCE，本机临时回调）、Google Gemini（浏览器 PKCE）、**本机 CLI 凭证扫描导入**（Codex `~/.codex/auth.json`、Claude Code `~/.claude/.credentials.json`、Gemini `~/.gemini/oauth_creds.json`、Copilot `hosts.json` / `apps.json`、PATH 上的 `claude`）、Claude CLI 适配器；扫描只读元数据不返回令牌，令牌到期自动刷新并回写。 |
| **账号池** | 同一订阅上游可挂多个账号，支持 `smart`（综合冷却 / 额度 / 权重 / 延迟）、`order`、`rotate`、`weight` 四种账号选择策略，感知 5h / 7d 配额窗口。 |
| **路由组** | 把多个上游模型聚合为 `group/<id>`、`auto/<model>` 或 `<upstream>/<model>`；**5 种策略**：顺序 `order`、加权 `weight`（Nginx 平滑加权轮询）、轮换 `rotate`、速度优先 `fast`（EWMA 延迟）、智能 `smart`（配额 + 健康 + 权重 + 延迟）；支持**嵌套路由组**（最多 8 层、防环）、**粘性会话** `turn` / `session`（LRU 2048）、**规则分流**（`prefer` / `pause`，条件覆盖长上下文、图片、推理、时段、星期、模型通配、系统提示词正则）。 |
| **故障转移** | 任一候选返回 429 / 5xx / 408 或超时即写入冷却（默认 60 秒）并自动切到下一个候选；流式请求在首个事件发出前同样可切换；每次尝试都记录进路由日志。 |
| **自定义图标** | 自定义上游可一键抓取网站 Favicon / Icon（5 秒超时、≤ 32 KB、校验图片类型并转成 `data:` URL 缓存），内置预设显示品牌图标，抓取失败回退到字母徽标。 |
| **网关密钥** | 在网关页新建、复制、重命名、停用或移除访问密钥。 |
| **局域网共享** | 默认只监听 `127.0.0.1:18425`，可在面板开启 `0.0.0.0` 局域网监听、修改端口与 CORS 来源，**热切换无需重启进程**；面板列出本机与局域网接入地址。 |
| **用量** | 通过用量页查看请求、会话和统计；可以导出请求 CSV 与已保存的存档。 |
| **4 协议流式互转** | Anthropic Messages、OpenAI Chat Completions、OpenAI Responses、Google Gemini 四种协议任意入任意出，统一归一化工具调用、推理内容、图片与缓存 Token；同协议请求走快速透传路径。 |
| **消息预算** | JSON 消息上限为 1,000,000 字节；大响应分片，存档和 CSV 在 Go 内部保存。 |

## 路由与故障转移

<p align="center">
  <img src="./docs/assets/routing-flow.svg" alt="路由决策与故障转移流程：解析模型 ID → 展开路由组 → 规则分流 → 策略排序 → 生成候选链 → 逐个尝试，失败冷却并回退到下一个候选" width="100%">
</p>

**支持的模型 ID 形式**

| 形式 | 含义 | 示例 |
| --- | --- | --- |
| `group/<id>` | 路由组，按策略在成员间选择并故障转移 | `group/main` |
| `auto/<model>` | 自动聚合组：所有提供同名模型的已启用上游 | `auto/gpt-5.2-codex` |
| `<upstream>/<model>` | 指定上游的指定模型（模型 ID 或别名） | `codex/gpt-5.2-codex` |

**策略与规则速查**

| 策略 | 选路方式 | 适用场景 |
| --- | --- | --- |
| `order` 顺序 | 严格按成员顺序，失败依次回退 | 主力 + 兜底 |
| `weight` 加权 | 平滑加权轮询（SWRR），按权重交错分配 | 多账号或多供应商按比例分流 |
| `rotate` 轮换 | 按会话轮流切换起始成员 | 均衡消耗多份订阅额度 |
| `fast` 速度优先 | 按 EWMA 延迟排序，未测速成员会先被探索 | 追求最低延迟 |
| `smart` 智能 | 综合配额是否耗尽、健康状态、剩余额度、延迟与权重打分 | 多订阅账号池 |

- **规则动作**：`prefer` 把命中目标提到候选链最前；`pause` 临时跳过命中目标（会覆盖粘性会话）。规则条件是“全部满足”，空字段不参与匹配。
- **冷却与恢复**：失败目标进入冷却，冷却期内被其他请求跳过；成功请求会清空该目标冷却并更新延迟样本。

## 安装与快速开始

### 1. 获取网关二进制并安装插件

原生二进制不入库。Go 网关和 UI 都依赖 `upstream/magpie` 子模块；普通源码 ZIP 不包含它。
Windows 建议用较短的检出路径，并在克隆和子模块初始化时使用 `git -c core.longpaths=true`。

```bash
# 需要 Git、Node.js >= 22 与 Go 1.27+
git -c core.longpaths=true clone --recurse-submodules https://github.com/FJCPC-EDU/kettu-gateway.git
cd kettu-gateway
# 已有检出或切换版本后，从仓库根目录初始化锁定版本：
git -c core.longpaths=true submodule update --init --recursive
npm ci --prefix plugin
node scripts/ui-port.mjs upstream/magpie
node scripts/build.mjs          # 打包 Tier 2 main.js，并构建当前平台的 Go 网关二进制
# 可选：node scripts/build.mjs --all 交叉编译 win32-x64、linux-x64/arm64、darwin-x64/arm64 的裸程序，不改清单。
```

0.3.5 的本地开发清单只声明 Windows x64 可执行文件。Kettu 在所有系统上校验每一项；跨平台构建不等于可安装包，macOS 需要先制作 `.app`，不能声明裸程序。

然后在 Kettu 中安装插件：打开「市场 → 已安装 → 从文件夹安装」，选择本仓库的 `plugin/` 目录；也可以把 `plugin/` 目录复制到 Kettu 的插件目录后重启。安装后 Kettu 会自动启动后台网关进程，左侧边栏出现 **Kettu 网关** 入口。

> 本机调试：`plugin/sh.kettu/bin/kettu-gateway-win32-x64.exe --data <数据目录>`。设置与供应商保存在 `magpie/` 下；旧 `config.json` 只作迁移源。

### 2. 打开左侧边栏「Kettu 网关」

1. 在 **网关** 页确认运行状态与监听地址，默认 `http://127.0.0.1:18425`。
2. 在 **供应商** 页添加供应商并选择模型。
3. 可在 **路由组** 页新建路由组并选择成员和策略。

### 3. 同步注入 Kettu 供应商

回到 **网关 → 网关设置 → Kettu 模型服务商**，选择协议（`anthropic` / `chat` / `responses` / `gemini`），点击 **同步注册到 Kettu**。首次同步时：

- 仅在提示复制成功时，将密钥粘贴到插件设置的 **本机回环密钥（loopbackKey）**；复制失败请检查剪贴板权限并重试。
- 若来源不匹配，将 **网关监听地址（gatewayOrigin）** 设为实际的本机网关地址，不带 `/v1`。

保存后再次点击同步，注册 `kettu-gateway-<protocol>`。开启自动同步时，模型或路由组变化会触发静默更新。

### 4. 开启局域网共享

在 **网关 → 网关设置** 中：

1. 打开 **允许局域网访问 (0.0.0.0)** 开关（必要时修改端口，默认 `18425`，或填写 CORS 允许来源）；
2. 保存后核实实际监听地址和状态；端口被占用时，请改用空闲端口。
3. 面板会列出 `http://<LAN_IP>:18425/v1` 地址，局域网设备用同一份网关密钥访问即可。

### 5. 用 curl 验证

```bash
# 在「网关」页创建访问密钥，下文使用占位值
export KGW_KEY="sk-kgw-..."

# 查看对外模型目录（group/main、auto/…、上游/模型）
curl http://127.0.0.1:18425/v1/models \
  -H "Authorization: Bearer $KGW_KEY"

# Anthropic 协议
curl http://127.0.0.1:18425/v1/messages \
  -H "x-api-key: $KGW_KEY" \
  -H "anthropic-version: 2023-06-01" \
  -H "Content-Type: application/json" \
  -d '{"model":"group/main","max_tokens":256,"messages":[{"role":"user","content":"你好"}]}'

# OpenAI Chat 协议（可加 "stream": true）
curl http://127.0.0.1:18425/v1/chat/completions \
  -H "Authorization: Bearer $KGW_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"group/main","messages":[{"role":"user","content":"你好"}]}'

# 健康检查（无需密钥）
curl http://127.0.0.1:18425/health
```

## 客户端接入

网关对四种协议提供以下 HTTP 端点（`<m>` 为模型 ID，如 `group/main`）：

| 协议 | 方法与路径 | 鉴权头 |
| --- | --- | --- |
| Anthropic | `POST /v1/messages` | `x-api-key: <key>` 或 `Authorization: Bearer <key>`，另带 `anthropic-version: 2023-06-01` |
| OpenAI Chat | `POST /chat/completions`、`POST /v1/chat/completions` | `Authorization: Bearer <key>` |
| OpenAI Responses | `POST /responses`、`POST /v1/responses` | `Authorization: Bearer <key>` |
| Google Gemini | `POST /v1beta/models/<m>:generateContent`、`POST /v1beta/models/<m>:streamGenerateContent` | `x-goog-api-key: <key>`（也接受 `?key=` 查询参数） |
| 模型列表 | `GET /v1/models`、`GET /v1beta/models` | 同对应协议 |
| 健康检查 | `GET /health` | 无需鉴权 |

**环境变量示例**（将 `http://192.168.1.23:18425` 换成面板显示的本机或局域网地址，密钥换成你的网关密钥）：

```bash
# Claude Code / Anthropic SDK
export ANTHROPIC_BASE_URL="http://192.168.1.23:18425"
export ANTHROPIC_API_KEY="sk-kgw-..."

# OpenAI SDK / Codex
export OPENAI_BASE_URL="http://192.168.1.23:18425/v1"
export OPENAI_API_KEY="sk-kgw-..."

# Google Gemini CLI / SDK
export GEMINI_API_BASE="http://192.168.1.23:18425/v1beta"
export GEMINI_API_KEY="sk-kgw-..."
```

**SDK 示例（OpenAI 兼容 Python）**

```python
from openai import OpenAI

client = OpenAI(
    base_url="http://192.168.1.23:18425/v1",
    api_key="sk-kgw-...",
)

resp = client.chat.completions.create(
    model="group/main",  # 路由组，自动按策略选择并故障转移
    messages=[{"role": "user", "content": "用一句话介绍自己"}],
)
print(resp.choices[0].message.content)
```

**模型 ID 切换**：客户端只需要固定使用 `group/main`；要更换上游、调整权重或故障转移顺序时，在面板里修改路由组即可，无需改客户端配置。Kettu 自身的模型服务商会在路由组变化时自动同步（关闭自动同步时可在面板手动点击同步）。

## 面板与设置

左侧边栏入口与会话侧边面板打开的是同一个**七页单文件控制台**（`plugin/sh.kettu/ui/index.html`，由 `ui/` 源码与 `upstream/magpie` 前端资源经 `scripts/ui-port.mjs` 生成，≤ 5,000,000 B）。Tier 1 页面只通过 `window.kettu` 与 Tier 2 通信，Tier 2 再经 JSON-RPC 转发到同进程内嵌的 Magpie GUI API 与 Go 网关。

| 页面 | 主要能力 |
| --- | --- |
| 供应商 Providers | 添加 / 编辑 / 移除 / 启停供应商，自定义 OpenAI/Anthropic/Gemini/System One 地址与密钥，拉取/测试模型、图标、高级路由项，从其他应用（Claude Code、Codex、Alma、OpenCode、CC Switch）导入草稿，按预设添加订阅或 API 厂商 |
| 路由 Routing | 实时路由决策、请求追踪、路由组入口、账号打码、路由展开深度 |
| 路由组 Groups | 新建 / 编辑路由组、成员与权重、策略选择、自动成组与模板、导入、智能创建、路由组市场（usemagpie.ai） |
| 网关 Gateway | 四协议注册与同步、状态与聊天页/重启网关、密钥管理（默认 `kettu` 本机密钥与网关密钥的新建、显示/隐藏、复制、重命名、启停、移除）、局域网共享、接入地址、端口切换、允许来源网页（CORS）、实例名称、隧道接入、本机访问也需密钥、不带供应商的模型 ID、模型与接入示例 |
| 用量 Usage | 概览 / 请求 / 会话 / 上下文页签、时间范围、刷新周期、请求详情与请求存档下载、导出 CSV、年度回顾、清除用量 |
| 脱敏 Masking | 打开 / 关闭脱敏、按请求/按值列表、脱敏词与永不打码词（导入/导出/复制/添加）、自定义脱敏规则、试一试、脱敏开关与本地模型、订阅账号与登录页设置 |
| 插件 Plugins | 内置插件开关、发现（社区插件目录、npm/GitHub/本机路径安装、国内镜像）、已安装 |

**Kettu 自定义页（沙箱）适配要点（0.2.8）**

- Kettu 自定义页运行在 `sandbox="allow-scripts"` + 严格 CSP 中，没有浏览器下载、页面剪贴板、`window.confirm`、原生文件夹选择器。**复制**改走 Kettu 宿主 `system.clipboard.write`（`kettu.openExternal` 的 `copy` 模式）；**脱敏词、请求存档和用量 CSV** 通过原生「另存为」选择保存位置，仅在不支持原生对话框时回退到「下载」目录（见下文 `bridge.saveExport` 说明）。**分享图片**仍由网关保存到「下载」目录或复制到剪贴板。
- Tier 2 对 `ui.message` 立即返回、按 `reqId` 异步回包：Kettu 宿主会串行投递同一页面的消息并等待监听器 Promise，慢的网关 API（插件目录、市场、GitHub 检查）不再阻塞脱敏页加载和后续按钮点击。
- 未迁移进七页控制台的 Settings 子页入口在 0.2.8 全部清除：Routing / Usage 的「设置 ›」按钮从标记与页面移除，供应商编辑器的「在设置中修改」保持隐藏，内置插件行只链接到真实页面；Gateway 的「端口、允许的地址和模型 id › 设置 › 网络与共享」行删除（真实输入项保留在页内嵌设置），Masking 的「设置 › 隐私与安全」入口（开启/关闭脱敏后、无请求卡片、规则按钮、请求详情、上下文文本）改为无死链文案或页内「脱敏设置」锚点。构建期同时清理词典中的旧设置页面包屑（`设置 › 隐私与安全`、`设置 › 网络与共享` 等）。脱敏页的「统计数据接收方（第三方）」折叠块已整体删除。
- **密钥管理**：Gateway 页常驻显示，直接复用上游 `/api/caller-keys` 密钥库（`caller-keys.json`）：列出内置本机回环默认密钥 `kettu` 与已创建密钥；「新建密钥」填写名称/备注后由网关随机生成 key，明文仅在创建时显示一次（也可在行内点「显示密钥」按需查看），复制通过现有 `/api/copy` → Kettu 宿主剪贴板；支持行内重命名、启停、轮换与移除/吊销，新密钥可用于 `/v1` 鉴权，重启后列表保留。
- **本地模型查找**：`kettugw` 启动时把旧配置中未显式开启的 `redactModel` 默认写为关闭（`redactModelOff`）；用户显式开启或关闭的值保留。掩码页的「用本地模型查找」初始为关闭，点击开启立即 POST `/api/privacy-model {do:"on"}` 触发真实下载流程。
- **布局整理**：Gateway 顶部重复的「局域网共享」卡片移除，只保留页内嵌设置中的唯一开关；内嵌设置里空的允许列表 / mTLS / HTTPS 列表不再显示 2px 空边框线（原「3 条线」）；Usage › 概览的额度卡片按等高行排列（同一行等高、等宽，非挤压式瀑布流，窄屏自动减列），Usage › 上下文「为你调优」与「经网关」卡片按网格等高对齐。
- 网关页「重启网关」由 `gateway/cmd/kettugw` 的 runner 停止并重新启动进程内网关，重启后仍由当前进程提供服务（不会出现「由另一个网关提供」或按钮消失）。
- 聊天页、局域网共享、允许来源网页、端口切换、实例名称、脱敏与用量导出等均对接网关真实 API；社区插件「安装」会下载 Bun 并运行第三方插件代码，自动化测试未执行真实安装，但调用链与错误提示为上游真实实现。

**Tier 3 原生宿主补齐（0.3.0）**

原生 Go 网关二进制 `kettu-gateway-win32-x64.exe`（`native` 权限 + `plugin.json` `native` 块，`start: "demand"`、`headless: true`、`source` 为仓库地址）在原来的网关后端之外新增一组 `bridge.*` 方法，通过同一条 stdin/stdout JSON-RPC 行协议与 Tier 2 通信，专门补齐 0.2.7/0.2.8 因 Kettu 沙箱而隐藏或妥协的功能。所有原生对话框只由用户的点击触发，用户可随时取消，且只写入用户在原生「另存为」里选中的路径。

| 原生方法 | 能力 | 补回/改进的旧妥协 | 安全边界 |
| --- | --- | --- | --- |
| `bridge.capabilities` | 报告 `tier:3`、平台与可用对话框（`windows-shell`/`osascript`/`zenity`/`kdialog`） | 页面按能力显示原生按钮，不再假设宿主一定有 | 只读、无参数 |
| `bridge.lan` | 本机主机名、上线的非回环网卡（名称 + IPv4）、可用局域网 IPv4 列表（与 Magpie `/api/providers` 同一过滤：私网/共享/静态公网优先，代理 TUN、容器/VM 虚拟网桥排除），带 `http://<ip>:<端口>` 与类型（`local`/`internet`） | Gateway 页新增「本机局域网地址」行：即使局域网共享关闭也显示真实网卡 IP、所属网卡与主机名（旧版 `lanURLs` 只在共享开启时返回，关闭时只看到 127.0.0.1）；`gateway.status` 也带 `network` 字段 | 只读本机网络接口，不探测、不外发 |
| `bridge.chooseFolder` | 原生文件夹选择对话框，回答 `{path, canceled}` | 插件页 `.pm-browse`「选择本机文件夹」按钮恢复显示并可用（`POST /api/plugins/choose` 也改走同一带上下文的原生选择器）；旧版 `ChooseFolder` 是空操作，只能手填路径 | 只回答用户选中的路径；请求的 `cancel` 帧或 5 分钟超时可关闭对话框；同一时间只允许一个对话框（并发 `-32001`） |
| `bridge.saveDialog` | 原生「另存为」对话框 | 仅选择路径 | 取消不写 |
| `bridge.saveWords` | 一次原生调用选择目标并写入词表 | 脱敏词另存为 | 取消或目标变化时不覆盖 |
| `bridge.saveExport` | 原生对话框确认后直接保存请求存档或 CSV | 不让大文件跨越页面消息通道 | 只允许两个导出端点；检查状态、类型与内容后原子替换 |
| `bridge.openDialog` | 原生「打开文件」对话框，回答 `{path, canceled}` | 脱敏词「导入 › 选择文件」等文件选择可用原生打开对话框 | 仅返回用户选中的路径 |
| `bridge.saveFile` | `{path, text\|base64, overwrite}` 写文件，回答 `{ok, path, bytes, overwritten}` | 原生另存为的实际写盘；旧版页面无法下载 | 仅接受绝对文件路径；父目录必须存在（否则 `-32002`）；同名文件默认拒绝覆盖（`-32001`），只有对话框确认后的 `overwrite:true` 才替换；单次 ≤ 24 MiB 文本/二进制 |
| `bridge.readFile` | `{path, as}` 读文件（UTF-8 文本或 base64） | 原生打开对话框选中的文件内容回传页面（如脱敏词导入、证书导入） | 仅绝对文件路径、≤ 8 MiB，不存在 `-32002`、目录 `-32602` |
| `bridge.openPath` | 在系统文件管理器中定位已存在的文件/文件夹 | 导出完成后的「在文件夹中显示」 | 路径必须存在；空路径/相对路径 `-32602`、不存在 `-32002` |

页面经 Tier 2 将 `kettu.saveExport` 等原生方法转发为 `bridge.*`。目录选择超时依次为 Go 300 秒、Tier 2 310 秒、页面 320 秒。只有明确不支持原生对话框时才回退到 Downloads；取消、超时和实际读写失败不会改存其他目录。

Tier 2 原生生命周期健壮性（0.3.0）：`native.send` 在程序已退出但 `native.exited` 尚未到达时失败，Tier 2 会重置运行标记并 `native.start` 重试该调用一次；程序被 Kettu 连续 3 次后「保持停止」（`down`）时 `native.start` 被拒绝，调用得到 `-32000` 且不再继续发送。`bridge.saveDialog`/`bridge.chooseFolder` 期间发送 `{"jsonrpc":"2.0","method":"cancel","params":{"id":"<请求 id>"}}` 通知可取消该请求。0.3.1 起 Windows 在点击后通过进程内 Shell COM 调用 `IFileOpenDialog`（文件夹模式 `FOS_PICKFOLDERS`）和 `IFileSaveDialog`（确认覆盖），不启动脚本宿主；启动、刷新和能力探测不打开对话框。macOS 用 `osascript`、Linux 用 `zenity`/`kdialog`；Go 侧使用无界面模拟验证取消。

**插件设置**（Kettu「插件设置 → Kettu 网关」）

| 设置键 | 类型 | 说明 |
| --- | --- | --- |
| `gatewayOrigin` | `url` | 允许注册为 Kettu 模型服务商的本机网关地址，默认 `http://127.0.0.1:18425` |
| `loopbackKey` | `secret` | 本机回环密钥；点击同步时自动复制到剪贴板，由用户粘贴保存 |
| `autoSyncProvider` | `boolean` | 路由组或模型变化时自动静默更新已注册的 Kettu 服务商，默认开启 |

**插件权限**

| 权限 | 用途 |
| --- | --- |
| `native` | 启动 Go 网关二进制并通过 JSON-RPC stdio 通信；Tier 3 原生宿主方法（本机局域网接口、原生文件夹/文件对话框、另存为、读写用户选中的文件） |
| `background` | 随 Kettu 启动并保持网关状态同步 |
| `providers.read` | 读取已有 Kettu 模型供应商作为脱敏草稿 |
| `providers.register` | 把本机网关注册 / 更新为 Kettu 模型服务商 |
| `network.custom` | 允许把 `providers.register` 的目标指向用户配置的本机网关地址 |
| `system.open` | 在浏览器中打开 OAuth 授权页面 |
| `system.clipboard` | 复制回环密钥、接入地址、`kettu://provider/import` 链接与页面复制按钮 |

## 目录结构

```text
kettu-gateway/
├── plugin/                       # Kettu 插件（可整体作为本地插件安装）
│   ├── plugin.json               # 插件清单：作者 / 主页 / 仓库 / 侧边栏入口 / 设置 / 权限
│   ├── assets/icon.png           # 256×256 插件主图标
│   ├── sh.kettu/
│   │   ├── main.js               # Tier 2 沙箱脚本（由 plugin/src 构建）
│   │   ├── sidebar-icon.svg      # 左侧边栏单色图标（24×24 currentColor）
│   │   └── ui/index.html         # Tier 1 管理面板（自包含 HTML）
│   ├── src/                      # Tier 2 源码与打包脚本
│   └── test/tier2.test.mjs       # Tier 2 沙箱测试（@kettuai/plugin-api 测试框架）
├── gateway/                      # Go 原生网关
│   ├── cmd/kettugw/              # 入口、数据目录与监听生命周期
│   └── internal/kettubridge/     # 进程内 HTTP、JSON-RPC、导出与迁移
├── upstream/magpie/              # 固定版本的上游引擎与界面资源，不在此直接修改
├── ui/                           # 控制台桥、页面适配与主题
├── docs/
│   ├── assets/                   # README 图示（architecture.svg、routing-flow.svg）
│   └── contracts/                # rpc-protocol.md 与 config-schema.json 契约
├── packages/plugin-api/          # 从 Kettu 提取的 @kettuai/plugin-api 类型与测试框架
├── scripts/build.mjs             # 一键构建插件脚本与网关二进制
└── tools/extract-plugin-api.mjs  # 重新提取宿主 plugin-api
```

## 开发与测试

`ui/mock/golden.json` 为完全合成的离线测试数据。使用 `node scripts/generate-fixture.mjs` 可从零重建；脚本不读取本机设置、凭据或历史记录。仅测试工具加载此文件。

```bash
# 安装插件测试依赖（链接 packages/plugin-api）
npm.cmd --prefix plugin ci

node scripts/ui-port.mjs upstream/magpie
node scripts/build.mjs
node --test plugin/test/*.test.mjs

# 运行 Go 网关测试（含 kettubridge）
go -C gateway test -tags nogui -count=1 ./...
go -C gateway vet -tags nogui ./...
gofmt -l gateway

# 重建单文件控制台（≤ 5,000,000 B）
node scripts/ui-port.mjs upstream/magpie

# 只打包 Tier 2 脚本：plugin/src/* → plugin/sh.kettu/main.js（≤ 256 KiB）
node plugin/src/build.mjs

# 完整构建：Tier 2 脚本 + 当前平台 Go 网关二进制 → plugin/sh.kettu/bin/
node scripts/build.mjs
```

默认套件通过模拟选择器覆盖完整 RPC 取消流程。仅在需要人工验证、允许弹窗的 Windows 桌面，显式设置 `KETTU_TEST_REAL_DIALOG=1` 后运行 `node --test plugin/test/ui-live.test.mjs`。文件方法的大小上限不替代 Kettu 单条 JSON 1 MB 限制，超限时直接返回错误。

当前桥协议见 [gateway/README.md](./gateway/README.md) 和 [ui/README.md](./ui/README.md)。`docs/contracts/` 保留重建前的协议和旧配置迁移参考。

## 安全与隐私

- **数据目录**：`magpie/settings.json`、`magpie/providers.json`、`magpie/caller-keys.json` 与 `internal.key` 等文件可能包含敏感内容，不要公开。
- **迁移**：导入旧 `config.json` 前先原子写入进行中标记，完成后更新 `migration-report.json`。成功、未完成或部分写入的导入不会自动重放。`bridge.migration` 的 `force:true` 会重新导入并可能覆盖改动。
- **导出**：请求存档可能包含请求和响应正文。仅保存到可信位置。
- **最小权限**：插件仅申请上表所列 7 项权限；页面在沙箱中运行，无网络访问能力；OAuth 回调只监听本机临时端口。
- **上游直连**：请求只发往你在上游配置中填写的端点，不经过任何第三方中转；`kettu://provider/import` 导入链接含密钥，请按机密对待。

## 参考与致谢 / 开源协议引用

Kettu 网关的设计与实现借鉴了以下开源项目、文档与视觉标识，在此致谢：

| 项目 / 资源 | 协议 | 借鉴与参考内容 |
| --- | --- | --- |
| [yetone/magpie](https://github.com/yetone/magpie) | MIT | Go 网关核心在 `upstream/magpie/` 以子模块固定（来源与变更见 `upstream/README.md`）并以 thin entry + in-process bridge 重建；控制台七页 UI 移植自其前端资源；路由组策略（智能 / 顺序 / 轮换 / 权重 / 速度优先、失败冷却与故障转移、多账号池）与四协议设计参考 |
| [usemagpie.ai 文档](https://usemagpie.ai/docs/zh/start) | — | 路由组与网关交互设计参考 |
| [KettuAI/Kettu](https://github.com/KettuAI/Kettu) | AGPL-3.0（插件接口包 `@kettuai/plugin-api` 为 MIT） | 宿主插件 API 规范与 `plugin-api` 类型 / 测试框架 |
| [Kettu 品牌狐狸标识](https://www.kettu.sh/brand/fox.svg) 与 Claude 风格光芒可视化 | — | 新 Logo 设计灵感；Kettu 标识归 Kettu 项目所有 |
| 各上游模型与厂商 | — | 各上游模型的名称与标识归各自厂商所有；本项目为社区独立实现，不代表任何厂商官方产品 |

### 开源协议引用

- **本项目**：**MIT License**，仓库根目录 [`LICENSE`](./LICENSE) 与随插件分发的 [`plugin/LICENSE`](./plugin/LICENSE) 均保留本项目版权行（`Copyright (c) 2026 FJCPC-EDU and Kettu Gateway contributors`）与上游版权行（`Copyright (c) 2026 yetone`）；`plugin/plugin.json` 与 `plugin/package.json` 声明为 MIT License。随插件分发的第三方声明见 [`plugin/THIRD_PARTY_NOTICES`](./plugin/THIRD_PARTY_NOTICES)。
- **yetone/magpie**：MIT License，Copyright (c) 2026 yetone。Go 网关核心在 `upstream/magpie/` 中以子模块固定到上游 commit `4a359a7a`（来源与变更见 `upstream/README.md`，上游许可见 `upstream/magpie/LICENSE` 与 `upstream/magpie/THIRD_PARTY_NOTICES`），控制台七页 UI 移植自其前端资源；上游版权声明与 MIT 许可全文已保留在根 `LICENSE` 与 `plugin/LICENSE`，第三方组件声明（含 moejs 编译进二进制的 Unicode CLDR / UCD / ICU / V8 声明及上游树内 `third_party/` 等组件许可）汇总于 `plugin/THIRD_PARTY_NOTICES`。
- **KettuAI/Kettu**：Kettu 宿主以 AGPL-3.0 许可；`packages/plugin-api/` 是从 Kettu 安装包提取的 `@kettuai/plugin-api` 1.0.0，其 `package.json` 与 `packages/plugin-api/LICENSE` 声明为 MIT License。使用本项目插件即表示你同时遵守 Kettu 的许可条款。
- **商标与标识**：Kettu 名称与狐狸标识归 Kettu 项目所有；OpenAI、Anthropic、Google Gemini、GitHub Copilot、Claude、DeepSeek、Moonshot、Zhipu、Qwen、OpenRouter 等名称与标识归各自权利人所有，仅用于标识对应的上游服务。

<p align="center"><sub>如果这个项目对你有帮助，欢迎到 <a href="https://github.com/FJCPC-EDU/kettu-gateway/issues">GitHub Issues</a> 反馈问题或提交想法。</sub></p>
