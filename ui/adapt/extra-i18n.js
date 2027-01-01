/* Installed once, after the plugin dictionaries. Only bundled UI templates
 * are adapted, before interpolation. No scanning the DOM or runtime data. */
function __kgStrings() {
  I18N.en = Object.create(null)
  function copy(key, en, zh) {
    I18N.en[key] = en
    I18N.zh[key] = zh
  }
  // The long-tail routing explanations and error messages use the product
  // name as a noun. Exclude identifiers, file paths, URLs and commands.
  const product = /(?<![\w./@:-])magpie(?![\w/:-]|\.\w| (?:serve|daemon)\b)/gi
  for (const key in I18N.zh) {
    if (key === 'magpie' || !/\bmagpie\b/i.test(key)) continue
    const en = key.replace(product, 'Kettu Gateway')
    if (en !== key) copy(key, en, I18N.zh[key].replace(product, 'Kettu 网关'))
  }
  Object.assign(I18N.zh, {
    'Filter API presets by protocol': '按协议筛选 API 预设',
    'Select multiple protocols to require all of them.': '可多选；仅显示同时支持所选协议的 API 预设。',
    'API presets: {n}': 'API 预设：{n}',
    'Reset filters': '重置筛选',
    'Kettu provider': 'Kettu 模型服务商',
    'Sync to Kettu': '同步注册到 Kettu',
    'Kettu provider synced': '已同步 Kettu 模型服务商',
    'Could not sync Kettu provider': '同步失败，请检查网关运行状态和插件设置',
    'Could not save the file': '文件保存失败',
    'Could not read the word list': '读取脱敏词表失败，请检查文件大小和编码',
    'Native dialog unavailable. Choose a file manually.': '原生对话框不可用，请手动选择文件',
    'Word import cancelled': '已取消导入脱敏词表',
    'Gateway settings': '网关设置',
    'Masking settings': '脱敏设置',
    'Kettu Gateway': 'Kettu 网关',
    'Switch page': '切换页面',
    'Open source': '开源许可',
    'Publisher and package': '发布者与包名',
    'Community publisher': '社区作者',
    'Community package': '社区插件',
    'Masking settings': '脱敏设置',
    'Available providers': '已启用',
    'Account or key': '账号或密钥',
    'Add a provider': '添加供应商',
    'Manage provider': '管理供应商',
    'No providers yet. Choose a service below or use a custom URL.': '尚未添加供应商。请选择下方服务，或使用自定义地址。',
    'Loading providers…': '正在加载供应商…',
    'Could not load providers': '无法加载供应商',
    'Retry': '重试',
    'Running': '运行中',
    'Stopped': '已停止',
    'Token activity': 'Token 趋势',
    'Token counts by time': '分时用量',
    'Time period': '时段',
    'Input tokens': '输入 Token',
    'Output tokens': '输出 Token',
    'View details': '查看明细',
    'Masking example': '脱敏示例',
    'Rotation': '轮换',
    'Budgets': '预算',
    'Warm-ups': '预热',
    'Decides which provider answers each request, by the rules you set.': '按规则为每个请求选择供应商。',
    'Named groups of models agents ask for as one.': '将多个模型编为一组，使用同一个名称调用。',
    'Used by {n} routing group': '{n} 个路由组正在使用',
    'Serving {n} agents': '已接入 {n} 个 Agent',
    'One local address and key for every provider.': '使用同一个本地地址和密钥访问不同供应商。',
    'Counts tokens, costs and allowance windows.': '统计 Token、费用和额度周期。',
    'Masks keys, passwords and personal data before requests leave this computer.': '请求离开本机前，遮盖密钥、密码和个人信息。',
    'Rewrites requests and replies on their way through.': '转发时改写请求和响应。',
    'Moves accounts and keys along as they run low.': '额度不足时轮换账号和密钥。',
    'Caps what a provider or an account may spend.': '限制供应商或账号的开支。',
    'Searches the web through your providers.': '通过供应商联网搜索。',
    'Sends traces of each call to an OTLP endpoint.': '将调用跟踪数据发送到 OTLP 端点。',
    'Keeps provider sessions warm before agents ask.': '在 Agent 发出请求前预热会话。',
    'Reads agents’ own session files and continues them.': '读取并继续 Agent 的本地会话。',
    'Skills, prompts and MCP servers for agents.': '管理 Agent 的技能、提示词和 MCP 服务器。',
    'A group chat with several models at once.': '在一个会话中与多个模型对话。',
  })

  copy('Main navigation', 'Gateway navigation', '网关导航')
  copy('Search plugins', 'Find plugins', '查找插件')
  copy('Filter…', 'Find…', '查找…')
  copy('Filter models…', 'Find models…', '查找模型…')
  copy('Filter groups and models', 'Find groups and models', '查找路由组和模型')
  copy('Filter agents…', 'Find agents…', '查找 Agent…')
  copy('Search agents…', 'Find agents…', '查找 Agent…')
  copy('Search providers…', 'Find providers…', '查找供应商…')
  copy('Search plugins and npm…', 'Find plugins and npm packages…', '查找插件和 npm 包…')
  copy('Filter by name, author or description', 'Find by name, author or description', '按名称、作者或简介查找')
  copy('Filter the plugins on GitHub', 'Find plugins on GitHub', '查找 GitHub 上的插件')
  copy('Filter {field}…', 'Find {field}…', '查找{field}…')
  copy('Search {n}…', 'Find in {n} items…', '在 {n} 项中查找…')
  copy('Filter, or type any model id…', 'Find or enter a model ID…', '查找或输入模型 ID…')
  copy('{field} — filter, or type any model id…', '{field} — find or enter a model ID…', '{field} — 查找或输入模型 ID…')
  copy('add a model or routing group: filter, or type provider/model…', 'Find a model or group, or enter provider/model…', '查找模型或路由组，或输入 provider/model…')
  copy('Filter {n} keys — name, key, off, resting…', 'Find in {n} keys by name, key or status…', '在 {n} 个密钥中按名称、密钥或状态查找…')
  copy('filter {n} models…', 'Find in {n} models…', '在 {n} 个模型中查找…')
  copy('Pick those shown', 'Select results', '选中查找结果')
  copy('Pick every model listed that this provider can serve (those the filter shows)', 'Select all matching models this provider serves', '选中此供应商可用的所有匹配模型')
  copy('Filter the request list by purpose', 'Find requests by purpose', '按调用用途查找请求')
  copy('Filter routing by purpose', 'Find routes by purpose', '按调用用途查找路由')
  copy('Filter, or type an agent\'s name…', 'Find or enter an agent name…', '查找或输入 Agent 名称…')
  copy('Clear filter', 'Clear search', '清除查找条件')
  copy('No requests match these filters.', 'No matching requests.', '没有匹配的请求。')
  copy('Filter sessions', 'Find sessions', '查找会话')
  copy('{n} more — type to narrow', '{n} more — type to find', '还有 {n} 项，输入关键词查找')
  copy('Nothing masked matches these filters', 'No matching masking records', '没有匹配的脱敏记录')
  copy('Only the requests these filters show were searched', 'Searched the matching requests only', '仅在匹配的请求中查找')
  copy('Only the values these filters show were searched', 'Searched the matching values only', '仅在匹配的值中查找')

  copy('Parts of magpie not everyone needs. Switched off, a part leaves the sidebar, its pages and Settings; magpie works the same either way.', 'Manage built-in gateway features. Turning a feature off also hides its pages and settings.', '管理网关内置功能。关闭后，对应页面和设置也会隐藏。')
  copy('Extra tools magpie offers to agents.', 'Additional gateway tools for agents.', '为 Agent 提供额外的网关工具。')
  copy('Send one from any agent routed through magpie and it plays here as it happens: who routing put first and why, each try, and what each answered.', 'Send a request through the gateway to see the routing decision, attempts and responses here.', '通过网关发出请求后，这里会显示选路原因、每次尝试和响应。')
  copy('Add a routing group someone shared from their magpie', 'Import a shared routing group', '导入他人分享的路由组')
  copy('Say what you want and magpie drafts the group from your models', 'Describe the group to draft it with your models', '描述需求，使用现有模型拟定路由组')
  copy('This magpie', 'This gateway', '本网关')
  copy('Through magpie', 'Via gateway', '经网关')
  copy('through magpie', 'Via gateway', '经网关')
  copy('not through magpie', 'Direct', '直连')
  copy("The agents' own sessions, through magpie or not, and calls through magpie that carry a session ID.", 'Agent sessions and gateway calls with a session ID.', '统计 Agent 自身的会话，以及带有会话 ID 的网关调用。')
  copy("What each agent's prompts hold, as magpie's gateway read them: the score and tags are worked out from the requests of the range.", 'Prompt contents by agent. Scores and tags reflect the selected period.', '按 Agent 查看网关读取的提示词。评分和标签根据所选时段的请求计算。')
  copy('Requests your agents send through magpie show here.', 'Requests sent through the gateway appear here.', '这里会显示 Agent 通过网关发出的请求。')
  copy("magpie's own", 'Internal', '网关自身')
  copy('List it on usemagpie.ai/groups', 'List in the public group directory', '在社区路由组目录公开展示')
  copy('Paste a usemagpie.ai/g/… link, or a group copied as text', 'Paste a shared link or a group copied as text', '粘贴分享链接或复制的路由组文本')
  copy('What goes to usemagpie.ai: no key or account, and a provider you added yourself is named custom.', 'Sent to the upstream community without keys or accounts. Your own providers are named custom.', '将发送至上游社区，不含密钥或账号，自定义供应商统一标为 custom。')
  copy("Couldn't reach usemagpie.ai: {error}", 'Could not reach the community service: {error}', '无法连接社区服务：{error}')
  copy("Calls through magpie and agents' own session files are counted here.", 'Includes gateway calls and calls in local agent sessions.', '统计网关和 Agent 本地会话中的调用。')
  copy("Calls through magpie are counted here. Agents' own calls are under Requests › not through magpie.", 'Gateway calls only. See Requests for direct calls.', '这里只统计网关调用。直连调用见「请求」。')
  copy("Calls through magpie, and those reported by apps. Agents' own calls are under {link}. Local rejections are excluded from totals.", 'Gateway and app-reported calls, excluding local rejections. Direct calls: {link}.', '含网关和应用上报的调用，不计本地拒绝。直连调用见{link}。')
  copy('Not through magpie', 'Direct', '直连')
  copy('Calls through magpie or not; local rejections excluded from totals.', 'Gateway and direct calls, excluding local rejections.', '含网关和直连调用，不计本地拒绝的请求。')
  copy('Calls through magpie in this period', 'Gateway calls in this period', '本时段的网关调用')
  copy('Calls through magpie in this period: the provider tells no balance magpie can read', 'Gateway calls in this period. Balance unavailable from this provider.', '本时段的网关调用。此供应商未提供可读取的余额。')
  copy('Calls through magpie or not, as Usage › Requests counts them', 'Gateway and direct calls, as counted in Usage › Requests', '统计网关和直连调用，与「用量 › 请求」一致')
  copy('Web pages that may call magpie', 'Allowed web origins', '允许调用网关的网页')
  copy('Only the port is set here, 1024 to 65535; MAGPIE_ADDR=host:port sets the whole address instead. Agents magpie connected move with it. Now {url}', 'Port range: 1024–65535. The host and port can also be set in the environment. Current address: {url}', '端口范围为 1024–65535。也可通过环境变量指定完整地址。当前地址：{url}')
  copy('MAGPIE_ADDR={addr} sets the gateway’s whole address, host:port: unset it to set the port here', 'The environment sets the address to {addr}. Remove that override to edit the port here.', '当前地址由环境变量指定为 {addr}。取消该设置后可在此修改端口。')
  copy('MAGPIE_ALLOW_IPS sets this list; change it there', 'Update this list in the environment.', '此列表由环境变量指定，请在环境中修改。')
  copy('Set by MAGPIE_ALLOW_IPS. Other computers reach magpie only from these addresses, even with a gateway key; this computer always can', 'Only these addresses can reach the gateway, even with a key. The list comes from the environment. This computer always has access.', '此列表由环境变量指定。即使有密钥，其他设备也只能从这些地址访问网关；本机不受限制。')
  copy('{env}=magpie. The gateway trusts everything on loopback, so any value works.', '{env}=kettu. Any value works for local loopback requests.', '{env}=kettu。本机回环请求可使用任意值。')
  copy("Put these in the shell (or the tool's settings) and the tool talks to magpie instead of the vendor.", 'Use these values in your shell or client settings to connect through the gateway.', '将这些值填入终端或客户端设置，即可通过网关连接。')
  copy('start it with magpie serve, or open magpie at login', 'Start the gateway to accept local requests.', '启动网关后即可接收本机请求。')
  copy("This key connects the Magpie Browser extension and nothing else. It can't use models, MCP servers or stats.", 'For the companion browser extension only. No access to models, MCP servers or statistics.', '仅供配套浏览器扩展连接，不能访问模型、MCP 服务器或统计数据。')
  copy('Agents on other computers on this network, or through a tunnel to this one such as Cloudflare Tunnel, can use magpie’s models with a gateway key from Gateway', 'Agents on the local network or connected through a tunnel can use models with a gateway key.', '局域网内或经隧道连接的 Agent 可凭网关密钥使用模型。')
  copy('magpie masked these on this computer', 'Masked on this computer', '在本机完成脱敏')
  copy("Once a day, a random id for this computer with magpie's version and system", 'Send the upstream statistics service a random device ID, gateway version and operating system once a day.', '每天向上游统计服务发送一次本机随机 ID、网关内核版本和操作系统。')
  copy("With it, by magpie's own ids: which and how many (your own provider is “custom”), and Plugins page and partner counts. To usemagpie.ai: which of Discover's plugins and market MCP servers are here, and shared groups, rules and instructions you imported. No names, addresses, accounts, keys or usage", 'Also send built-in IDs and counts, Plugins and partner counts, installed community plugins and MCP servers, and imported groups, rules and instructions to the upstream service. Custom providers are reported as “custom”. No names, addresses, accounts, keys or usage.', '一并向上游服务发送内置 ID 和数量、插件页及合作伙伴访问次数、已安装的社区插件和 MCP 服务器，以及导入的共享路由组、规则和指令。自定义供应商记为 custom。不含名称、地址、账号、密钥或用量。')
  copy("Secrets magpie doesn't know, such as a gateway's own keys: what they start with, or a regular expression. Masked while Mask secrets is on", 'Match other secrets by prefix or regular expression when secret masking is on.', '开启密钥脱敏后，按前缀或正则表达式匹配其他密钥。')
  copy('She reads it through', 'Identify private values', '识别敏感信息')
  copy('Tearing out what\'s private', 'Keep values locally', '在本机保留原值')
  copy('Sticking on placeholders', 'Replace with placeholders', '替换为占位符')
  copy("You ask the agent to sign in to github.com with a password. The letter goes to Little Magpie first and hasn't left your computer yet.", 'The example request contains an email and password. It reaches the local gateway first.', '示例请求包含邮箱和密码，先交给本地网关处理。')
  copy("Little Magpie opens the letter and reads it line by line for what shouldn't be sent: emails, passwords.", 'The gateway identifies the email and password before sending the request.', '网关在转发前识别出请求中的邮箱和密码。')
  copy('The real values are torn out and written in her notebook. The notebook stays on your computer.', 'The gateway keeps a temporary mapping on this computer.', '网关在本机临时保留原值与占位符的对应关系。')
  copy('When the answer comes, Little Magpie opens her notebook and turns each placeholder back into its value.', 'When the response arrives, the gateway restores the original values locally.', '收到回复后，网关在本机将占位符换回原值。')
  copy('Kept in ~/.config/magpie/providers.json, readable by you alone. Nothing is read from your shell.', 'Stored in providers.json in the gateway data directory. Shell variables are not read.', '保存在网关数据目录的 providers.json 中。不读取终端环境变量。')
  copy('From the link. Kept in ~/.config/magpie/providers.json, readable by you alone.', 'Imported from the link into providers.json in the gateway data directory.', '由链接导入，保存在网关数据目录的 providers.json 中。')
  copy('magpie handles', 'Handled by the gateway', '由网关处理')
  copy('Stream only: non-streaming requests are asked streamed and gathered back into JSON. Whole replies only: every reply is asked whole and streamed to the agent.', 'Stream only: combine streamed output into JSON for non-streaming requests. Whole replies only: stream the completed response to the agent.', '仅流式：非流式请求改为流式发送，汇总为 JSON 后返回。仅非流式：获取完整回复后再流式返回给 Agent。')
  copy('No spend cap: magpie sends this key requests whatever they cost. Click to set how much it may spend, a day, a month or in all; past it, magpie goes on to the provider\'s other keys and its fallbacks', 'Set a daily, monthly or total spend limit for this key. Once reached, the gateway tries other keys and fallback providers.', '可为此密钥设置每日、每月或累计消费上限。超出后，网关改用其他密钥或备用供应商。')
  copy('No budget: magpie sends this provider requests whatever they cost. Click to set how much it may spend, or how many tokens it may use, a day, a week or a month, every key and model of it together', 'Set a daily, weekly or monthly spending or token limit across all models and keys of this provider.', '可为该供应商设置每日、每周或每月的费用或 Token 上限。所有密钥和模型合并计算。')
  copy('Adds a page to the sidebar', 'Includes a plugin page, not embedded in this console.', '提供独立插件页面，本控制台不嵌入该页面。')
  copy('Adds a page of its own to the sidebar. It runs shut off from the rest of magpie and can read only what its row lists', 'An isolated plugin page with the listed permissions only. Not embedded here.', '独立插件页面仅能读取列出的内容。本控制台不嵌入该页面。')
  copy('Adds a page to the sidebar, which can read {reads}', 'Plugin page with access to {reads}. Not embedded here.', '独立插件页面可读取{reads}。本控制台不嵌入该页面。')
  copy("Adds a page to the sidebar, which reads nothing of magpie's", 'Plugin page with no data access. Not embedded here.', '独立插件页面无数据读取权限。本控制台不嵌入该页面。')
  copy("Gives every agent tools of its own, through magpie's MCP server", 'Provides tools to agents via the gateway MCP server.', '通过网关的 MCP 服务器向 Agent 提供工具。')
  copy("Runs in magpie's privacy filter on the prompts and replies it masks", 'Processes prompts and responses in the masking pipeline', '在脱敏流程中处理提示词和回复')
  copy('magpie community', 'Plugin community', '插件社区')
  copy('Written for magpie by its community, in github.com/magpie-community/plugins', 'Published by the upstream plugin community.', '由上游插件社区发布。')
  copy('Copy a link that opens this plugin in magpie', 'Copy plugin link', '复制插件链接')
  copy("repositories their authors tagged {topic} — magpie doesn't review them; read the code before you install one", 'Self-listed GitHub repositories. Not reviewed. Inspect the code before installing.', '由作者自行标记的 GitHub 仓库，未经审核。请先查看代码再安装。')
  copy("Unofficial: {owner} tagged it {topic} on GitHub, and magpie doesn't review it. It is installed from the repository as it stands, and runs with your sign-in or your requests.", 'Unofficial, self-listed on GitHub and not reviewed. Installed directly from the repository. The plugin can access your sign-in or requests.', '作者在 GitHub 自行标记的非官方插件，未经审核。直接从仓库安装，可接触你的登录信息或请求。')
  copy("Unofficial: {owner} tagged it {topic} on GitHub, and magpie doesn't review it. It is installed from npm, as its author published it from the repository, and runs with your sign-in or your requests.", 'Unofficial, self-listed on GitHub and not reviewed. Installed from npm as published by the author. The plugin can access your sign-in or requests.', '作者在 GitHub 自行标记的非官方插件，未经审核。从 npm 安装作者发布的版本，可接触你的登录信息或请求。')
  copy('Copy them here and import them on another magpie, so both mask alike', 'Copy these settings to another gateway to apply the same masking rules.', '复制设置并在另一台网关导入，使用相同的脱敏规则。')
  copy('What the last requests said, on the Routing and Gateway pages, kept in memory only. Off, magpie keeps none of it', 'Recent request content on Routing and Gateway is held in memory only. Turn off to keep none.', '路由和网关页的最近请求内容只保存在内存中。关闭后不再保留。')
  copy('Little Magpie walks one request through: passwords become placeholders before it leaves, and come back on your computer with the answer', 'See how the gateway replaces private values before forwarding a request and restores them locally.', '查看网关如何在转发前替换敏感内容，并在本地还原。')
  copy("Subscriptions magpie doesn't sign in to itself: install a plugin for one in the Plugins tab", 'Install a community plugin to connect additional subscriptions', '安装社区插件，接入更多订阅服务')
  copy("magpie's list · Fetch models asks the vendor", 'Built-in list · Fetch models to check the provider', '内置模型列表 · 点击「获取模型」向供应商查询')
  copy("Just want accounts switched? {agent} needn't be connected to magpie.", 'For account switching alone, {agent} need not use the gateway.', '仅切换账号时，{agent} 无需接入网关。')
  copy("When an account is used up, magpie signs {agent} in to the next one. Requests on these accounts don't go through magpie.", 'Switch {agent} to the next account when its allowance runs out. Requests go directly to the provider.', '额度用完时，将 {agent} 切换到下一个账号。请求直连供应商。')
  copy("magpie never reads or switches Claude Code's own sign-in: each account is signed in in magpie, and the order only says which the gateway uses first.", 'The gateway uses its own sign-ins in this order and does not read or switch the Claude Code sign-in.', '网关按顺序使用单独登录的账号，不读取或切换 Claude Code 自己的登录。')
  copy('{agent} stays signed in; magpie just stops offering it', '{agent} stays signed in, but the gateway stops offering it', '{agent} 保持登录，网关不再提供该服务')
  copy('Once a Claude account has used up its plan, Anthropic bills further requests as extra usage. Off, magpie sends the account nothing until its plan renews, and your other accounts take the requests', 'Anthropic bills requests over the plan limit as extra usage. Turn off to use other accounts until the plan renews.', '套餐用完后，Anthropic 会按额外用量计费。关闭后，将改用其他账号直至套餐恢复。')

  // Kettu Gateway: key management, embedded settings and reworded dead links.
  copy('Masking settings', 'Masking settings', '脱敏设置')
  copy('Key management', 'Key management', '密钥管理')
  copy('New key', 'New key', '新建密钥')
  copy('Default key', 'Default key', '默认密钥')
  copy('Loopback', 'Loopback', '本机回环')
  copy('Key created', 'Key created', '密钥已创建')
  copy('Key value', 'Key value', '密钥值')
  copy('Hide', 'Hide', '隐藏')
  copy('Show key', 'Show key', '显示密钥')
  copy('Hide key', 'Hide key', '隐藏密钥')
  copy('Copy key', 'Copy key', '复制密钥')
  copy('This is the only time the full key is shown. Store it somewhere safe.', 'This is the only time the full key is shown. Store it somewhere safe.', '完整密钥只显示这一次，请妥善保存。')
  copy('Shown until you hide it. It is never stored on this page.', 'Shown until you hide it. It is never stored on this page.', '密钥会保留显示直到你隐藏，不会保存在页面存储中。')
  copy('Default key kettu works on this computer only. Create a key for each client or device; the full key is shown once, when created.', 'Default key kettu works on this computer only. Create a key for each client or device; the full key is shown once, when created.', '默认密钥 kettu 仅适用于本机回环请求。可为每个客户端或设备新建密钥，完整密钥仅在创建时显示一次。')
  copy('Gateway key created. Use Copy on its row to connect a client.', 'Gateway key created. Copy it now; it will not be shown in full again.', '网关密钥已创建。请立即复制保存，关闭后将不再完整显示。')
  copy('Key name, e.g. Laptop', 'Name or note, e.g. Laptop', '名称或备注，例如：笔记本电脑')
  copy('Gateway key name', 'Key name or note', '密钥名称或备注')
  copy('Create a gateway key for each client. Usage is counted separately for each key.', 'Create a key for each client or device. The full key is shown only once, when created.', '为每个客户端或设备创建一个密钥。完整密钥仅在创建时显示一次。')
  copy('No gateway keys yet', 'No keys created yet', '尚未新建密钥')
  copy('See the rules in Settings', 'Masking rules', '脱敏规则')
  copy('Masking rules', 'Masking rules', '脱敏规则')
  copy('Only keys, passwords and tokens are masked now, and a request that carries one shows here as it goes. Emails and phone numbers are masked once Mask personal data is on, in', 'Only keys, passwords and tokens are masked now. Emails and phone numbers are masked once Mask personal data is on in Masking settings.', '当前只遮盖密钥、密码和令牌；开启「遮盖个人数据」后，邮箱和手机号也会被遮盖。可在下方脱敏设置中调整。')

  // Prose that used to point at the removed Settings pages now names the
  // embedded sections. The original keys stay so every call site keeps
  // working without touching upstream.
  copy('Show request content is off: Kettu Gateway keeps none of what requests said', 'Show request content is off: Kettu Gateway keeps none of what requests said', '「显示请求内容」已关闭：Kettu 网关不保留请求内容。')
  copy('Show request content is off in Settings › Privacy & Security: magpie keeps none of what requests said', 'Show request content is off: Kettu Gateway keeps none of what requests said', '「显示请求内容」已关闭：Kettu 网关不保留请求内容。')
  copy("This key's requests are masked as Settings › Privacy & Security says", "This key's requests are masked as set in Masking settings", '这个密钥的请求按脱敏设置中的规则处理。')
  copy("subscription accounts are off in magpie (Settings › Privacy & Security, or `magpie accounts discovery on`)", 'Subscription accounts are off in Kettu Gateway (Masking settings, or `magpie accounts discovery on`)', 'Kettu 网关里的订阅账号已关闭（脱敏设置，或 `magpie accounts discovery on`）')
  copy('The other magpie gets requests as written and masks them by its own Settings › Privacy & Security. Off, they are masked here first.', 'The other gateway gets requests as written and masks them by its own Masking settings. Off, they are masked here first.', '另一台网关收到原样的请求，按它自己的脱敏设置处理。关闭时先在这里脱敏。')
  copy('Off for all agents in Settings › Privacy & Security', 'Off for all agents in Masking settings', '已在脱敏设置中为所有 Agent 关闭')
  copy('GitHub allows 60 requests an hour without a token, used up until {time}. Add a GitHub token in Settings › Network and sharing to raise it to 5,000.', 'GitHub allows 60 requests an hour without a token, used up until {time}. Add a GitHub token in Gateway settings to raise it to 5,000.', 'GitHub 不带令牌每小时仅允许 60 次请求，已用完，{time} 恢复。在网关设置中添加 GitHub 令牌可提高到 5000 次。')
  copy('GitHub allows 60 requests an hour without a token, used up for now. Add a GitHub token in Settings › Network and sharing to raise it to 5,000.', 'GitHub allows 60 requests an hour without a token, used up for now. Add a GitHub token in Gateway settings to raise it to 5,000.', 'GitHub 不带令牌每小时仅允许 60 次请求，暂时已用完。在网关设置中添加 GitHub 令牌可提高到 5000 次。')
  copy('GitHub refused the GitHub token in Settings › Network and sharing: it may have expired or been revoked', 'GitHub refused the GitHub token in Gateway settings: it may have expired or been revoked', 'GitHub 拒绝了网关设置中的 GitHub 令牌：它可能已过期或被撤销')
  copy("magpie got no answer from {host}, going direct with no proxy, so the sign-in couldn't start. The server's sign-in isn't the problem: the network between this computer and {host} is. Give magpie a proxy in Settings › Network and sharing, or try another network, then click Sign in again ({detail})", "Kettu Gateway got no answer from {host}, going direct with no proxy, so the sign-in couldn't start. The server's sign-in isn't the problem: the network between this computer and {host} is. Give the gateway a proxy in Gateway settings, or try another network, then click Sign in again ({detail})", 'Kettu 网关直连（未用代理）{host} 没有得到回应，所以登录没能开始。问题不在服务器的登录，而在这台电脑到 {host} 的网络。请在网关设置中为网关设置代理，或换个网络，再点登录（{detail}）')
  copy("magpie got no answer from {host} through the proxy {proxy}, so the sign-in couldn't start. The server's sign-in isn't the problem: the way to {host} is. Check that the proxy reaches {host}, or pick another in Settings › Network and sharing, then click Sign in again ({detail})", "Kettu Gateway got no answer from {host} through the proxy {proxy}, so the sign-in couldn't start. The server's sign-in isn't the problem: the way to {host} is. Check that the proxy reaches {host}, or pick another in Gateway settings, then click Sign in again ({detail})", 'Kettu 网关通过代理 {proxy} 访问 {host} 没有得到回应，所以登录没能开始。问题不在服务器的登录，而在到 {host} 的线路。请确认该代理能访问 {host}，或在网关设置中换一个代理，再点登录（{detail}）')
  copy("The address and API key the other computer's magpie shows in Settings › Network and sharing, under Share on local network. Its models and routing groups are listed here; each request goes on in the API the agent spoke.", "The address and API key the other computer's gateway shows in Gateway settings, under Share on local network. Its models and routing groups are listed here; each request goes on in the API the agent spoke.", '另一台电脑的网关在「网关设置 › 局域网共享」中显示的地址和 API 密钥。其模型和路由组会列在这里；请求按 Agent 所用的 API 原样转发。')
  copy("That computer's magpie isn't shared — turn on Settings › Network and sharing › Share on local network there", "That computer's gateway isn't shared — turn on Local network sharing in Gateway settings there", '那台电脑的网关没有共享 — 请在那台电脑上打开「网关设置 › 局域网共享」')
  copy("magpie didn't open the sign-in page, as set in Settings. Copy the link below into the browser you sign in with.", "Kettu Gateway didn't open the sign-in page, as set in Masking settings. Copy the link below into the browser you sign in with.", 'Kettu 网关未自动打开登录页（由脱敏设置决定）。请复制下方链接，在用于登录的浏览器中打开。')
  // Routing traces, toasts and provider hints that named the removed Settings
  // tabs: keep the advice, name the gateway's own sections instead.
  copy('magpie is masking this request before routing it (Settings › Privacy & Security), so who takes it isn\'t picked yet.', "Kettu Gateway is masking this request before routing it (Masking settings), so who takes it isn't picked yet.", 'Kettu 网关正在给这个请求脱敏（脱敏设置），脱敏完才路由，所以还没选出由谁处理。')
  copy('Masking would have changed this request, so magpie sent it as written to {to}, the model set for that in Settings › Privacy & Security.', 'Masking would have changed this request, so Kettu Gateway sent it as written to {to}, the model set for that in Masking settings.', '脱敏会改动这个请求，所以 Kettu 网关把它原样发给了 {to}，即在脱敏设置里为此设定的模型。')
  copy("{failed}, the searcher picked in Settings › Models › Web search, didn't search for {whom}: {why}. So magpie had {searcher}, the next searcher it can use, search in its place. Not a turn of the conversation.", "{failed}, the searcher picked in Models settings › Web search, didn't search for {whom}: {why}. So Kettu Gateway had {searcher}, the next searcher it can use, search in its place. Not a turn of the conversation.", '{failed} 是在 模型设置 › 联网搜索 里选的代搜模型，但它没能为 {whom} 搜索：{why}。所以 Kettu 网关改让下一个可用的代搜模型 {searcher} 来搜。不属于对话轮次。')
  copy("{agent} called magpie's web_fetch MCP tool: {reader}, picked under Read pages with in Settings › Models › Web search, read the page for it. Not a turn of the conversation.", "{agent} called Kettu Gateway's web_fetch MCP tool: {reader}, picked under Read pages with in Models settings › Web search, read the page for it. Not a turn of the conversation.", '{agent} 调用了 Kettu 网关的 web_fetch MCP 工具：由 模型设置 › 联网搜索 里「网页读取方式」选的 {reader} 代为读取网页。不属于对话轮次。')
  copy('{reader}, picked under Read pages with in Settings › Models › Web search, read a page for magpie. Not a turn of the conversation.', '{reader}, picked under Read pages with in Models settings › Web search, read a page for Kettu Gateway. Not a turn of the conversation.', '模型设置 › 联网搜索 里「网页读取方式」选的 {reader} 为 Kettu 网关读取了一个网页。不属于对话轮次。')
  copy("{failed}, the Image recognition model picked in Settings › Models, couldn't describe an image for {whom}: {why}. So magpie had {describer}, the next model it can use that sees, describe it in its place. Not a turn of the conversation.", "{failed}, the Image recognition model picked in Models settings, couldn't describe an image for {whom}: {why}. So Kettu Gateway had {describer}, the next model it can use that sees, describe it in its place. Not a turn of the conversation.", '{failed} 是在 模型设置 里选的识图模型，但它没能为 {whom} 描述图片：{why}。所以 Kettu 网关改让下一个可用的识图模型 {describer} 来描述。不属于对话轮次。')
  copy("{picked}, the Image recognition model picked in Settings, isn't set up any more, so magpie had {describer}, its automatic choice, describe an image for {agent}'s {model} in its place. Pick another in Settings › Models › Image recognition. Not a turn of the conversation.", "{picked}, the Image recognition model picked in Models settings, isn't set up any more, so Kettu Gateway had {describer}, its automatic choice, describe an image for {agent}'s {model} in its place. Pick another in Models settings › Image recognition. Not a turn of the conversation.", '设置里选的识图模型 {picked} 已不可用，所以 Kettu 网关让自动选择的 {describer} 代为给 {agent} 的 {model} 描述图片。请在 模型设置 › 识图模型 里另选一个。不属于对话轮次。')
  copy("magpie had {describer} describe an image for {agent}'s {model}: nothing magpie knows says {model} can see images, so it is counted as text-only and given the description in the image's place. If it does see them, tick “Accepts images” for it in its provider's models. Settings › Models › Image recognition picks the model that describes. Not a turn of the conversation.", "Kettu Gateway had {describer} describe an image for {agent}'s {model}: nothing it knows says {model} can see images, so it is counted as text-only and given the description in the image's place. If it does see them, tick “Accepts images” for it in its provider's models. Models settings › Image recognition picks the model that describes. Not a turn of the conversation.", 'Kettu 网关让 {describer} 为 {agent} 的 {model} 描述图片：Kettu 网关所知的信息都没有说 {model} 能看图，所以把它当作只收文本，在图片位置给它这段描述。如果它其实能看图，请在它的服务商的模型里勾选“支持图片输入”。描述图片的模型在 模型设置 › 识图模型 里选。不属于对话轮次。')
  copy("magpie had {describer} describe an image for {agent}'s {model}, which its provider's list or its own setting says takes text only: {model} is given the description in the image's place. Settings › Models › Image recognition picks the model that describes. Not a turn of the conversation.", "Kettu Gateway had {describer} describe an image for {agent}'s {model}, which its provider's list or its own setting says takes text only: {model} is given the description in the image's place. Models settings › Image recognition picks the model that describes. Not a turn of the conversation.", 'Kettu 网关让 {describer} 为 {agent} 的 {model} 描述图片：它的服务商的模型列表或它自己的设置说它只收文本，{model} 在图片位置收到这段描述。描述图片的模型在 模型设置 › 识图模型 里选。不属于对话轮次。')
  copy('Line hidden; Savings on group cards in Settings › General › Advanced brings it back', 'Line hidden', '已隐藏这一行')
  copy('Tokens hidden; Tokens on group cards in Settings › General › Advanced brings them back', 'Tokens hidden', '已隐藏 Token 行')
  copy('Card hidden; Routing savings in Settings › General brings it back', 'Card hidden', '已隐藏这张卡片')
  copy('Panel hidden; Routing savings in Settings › General brings it back', 'Panel hidden', '已隐藏这个面板')
  copy('Artifacts hidden; Settings › General brings them back', 'Artifacts hidden', '已隐藏 Artifacts')
  copy('Get started hidden; Settings › General brings it back', 'Get started hidden', '已隐藏快速上手')
  copy('Settings › General › Ask before quitting turns it back on', 'Ask before quitting turns it back on', '可在退出前询问里重新打开')
  copy('Disabled in Settings › Models ({pattern}): refused on every route', 'Disabled in Models settings ({pattern}): refused on every route', '已在模型设置中停用（{pattern}）：所有路由都会拒绝')
  copy('Model exclusion rules in Settings › Models: {n}', 'Model exclusion rules in Models settings: {n}', '模型设置里有 {n} 条停用规则')
  copy('Settings › Models › Images lists the ticked ones. Agents don\'t chat with these, so they aren\'t among its models.', "Image models lists the ticked ones. Agents don't chat with these, so they aren't among its models.", '图像模型只列出已勾选的。Agent 不与它们对话，故不在模型列表中。')
  copy('No model here matches “{q}”. Image, embedding and speech models aren\'t listed, as agents can\'t chat with them: pick an image model in Settings › Models › Images.', 'No model here matches “{q}”. Image, embedding and speech models aren\'t listed, as agents can\'t chat with them.', '没有匹配“{q}”的模型。图像、嵌入和语音模型无法对话，不在此列出。')
  // Drop the removed Settings page names from the dictionaries entirely.
  delete I18N.zh['Settings › Privacy & Security']
  delete I18N.zh['Show request content is off in Settings › Privacy & Security: magpie keeps none of what requests said']
}
__kgStrings()
