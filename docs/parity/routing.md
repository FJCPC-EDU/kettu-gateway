# Magpie 路由组 / 冷却 / 故障转移 / 会话粘性 1:1 对齐清单（Routing Parity）

> 本文是 **v0.3「Kettu 的 Magpie」阶段 0** 的冻结契约之二：把 Magpie 的**路由组策略、规则、嵌套、冷却窗口、首帧前故障转移、会话粘性、账号池选择**以及**模型注入（`/v1/models` → Kettu `providers.register`）**的精确语义逐条固化，并给出 Kettu Gateway 的对齐目标与现有差距。
>
> - Magpie 源码基准：`https://github.com/yetone/magpie`，本地克隆 `4a359a7a6e7172ebfb11b539c80377bd4b443ba8`。
> - Kettu Gateway 基准：`docs/contracts/config-schema.json`、`docs/contracts/rpc-protocol.md`、`gateway/internal/router/*.go`、`gateway/internal/proxy/*.go`。
> - 配套：[`upstreams.md`](./upstreams.md)、[`ui-fields.md`](./ui-fields.md)。

---

## 1. 两层模型：Magpie 的「路由组」与「账号池」

Magpie 的单个请求路径是：

```
请求 model（group/<id> | auto/<model> | provider/model | bare）
  └─（若是路由组）展开 members：group/<id> 递归展开、provider/model 是成员、可选匹配 pattern
       └─ 每个成员 → 其 provider 的 keys/accounts（池）按 Routing 策略排序
            └─ 池内每个 key/account = candidate（seats）
  └─ restLast（可用/忙碌/休息/… 分层）
  └─ affinity（会话粘滞：Stays/Affinity）把上次应答者提前
  └─ 规则命中（Rule）把 Use/More 提前、Pause 剔除
  └─ 按顺序尝试；失败 pre-first-content 时换下一个；记录 rest（冷却）
```

**核心事实**：

1. Magpie 的路由组（`provider.Group`）和 provider 的 key/account 池**共用同一套 `routes.Strategy`**（`magpie:internal/routes/routes.go:1-20`；`internal/gateway/routing.go:4405-4610` `weighRouted`）。组的 `Routing` 取值为 `""`（Smart，默认）/`order`/`rotate`/`usage`/`pace`/`weight`/`free`/`fast`/`cheap`/`drain`/`pace-drain`/`expiring`/`free-cheap`/`fit`/`manual`（`magpie:internal/provider/routing.go:26-80`；`group.go:91,252`）。
2. **Magpie 没有 Kettu 的 `sticky: off|turn|session` 字段**；它的会话粘性叫 `Affinity`（`""` auto / `session` / `turn` / `off` / `strict`，`group.go:53-73`；`provider.go:204-208`），语义见 §6。
3. **冷却不是统一的 `cooldownSec`**：Magpie 为每种失败类型维护不同的冷却时长（见 §4）；`Provider.RestCap` / `LimitRestCap` 只是上限。
4. **首帧前故障转移**：Magpie 的 `FirstToken`（按 provider / 按组，秒）控制「流式回答多久没有首内容就换下一个成员」（见 §4.3 与 §8.2），这是 Kettu 当前完全没有的。
5. Magpie 路由组的成员就是字符串数组 `Members []string`（`"provider/model[:effort]"` 或 `"group/<id>"`，`group.go:221`），**权重、开关、置顶等都在独立字段**（`Weights map[string]int`、`Off []string`、`First`、`Fast`… `group.go:317-443`）；Kettu 是 `members[]` 对象数组 `{target, weight, enabled}`（`types.go:263-267`）。字段映射见 `config-schema.json` 与 §8。

---

## 2. 策略排序精确规则

Kettu 的 `types.Strategy` 目前只有 5 种：`order`、`weight`、`rotate`、`fast`、`smart`（`gateway/internal/types/types.go:98-106`）。下表逐一给出 Magpie 精确算法与 Kettu 现状。Magpie 所有策略实现都在 `magpie:internal/routes/strategies.go`、`fastest.go`、`round.go`。

### 2.1 `smart`（Magpie 默认 `""`；Kettu `smart`）

Magpie `Smart`（`routes/strategies.go:160-212`）：

1. 用 `seatTier(s)` 把每个 seat 分成三档（`strategies.go:32-66`）：
   - `tier(share)`：`Used >= SpentShare(98)` → 2（spent）；`Used >= LowShare(90)` → 1（low）；否则 0（fine）。
   - `seatTier`：`First`（用户设置为优先花 credits 的账号）→ 0；`Trial && Known && Used>=98` → 0；若 `tier==1` 且 `WeekLow`（只有周/更长窗口 ≥90%，而 5 小时限额没满）→ 0。
2. `fine` 组内按 `sort.SliceStable`（`strategies.go:173-208`）依次比较：
   1. `Learns`（「未知但有学习能力的账号」）优先（true 在前）。
   2. `Soon`（各窗口续期时间，最大窗口在前）逐项比较，**截断到整小时**（`Truncate(time.Hour)`），早者在前；未知（零值）排在已知之后。
   3. `Unreached`（`Soon` 中前 `Unreached` 个窗口「已不可能在续期前用完」，跳过它们，改由下一个窗口决定，`strategies.go:178-181`）。
   4. `Lapse`（最早会因到期而丢失的额度时刻，截断到小时），早者在前；未知在后。
   5. `byLeft`（预付钱包 `Left`）：同一 `LeftIn`（provider+单位）内余额多者在前（`strategies.go:79-117, 199-202`）。
   6. 否则保持原顺序（稳定排序，保持供应商 prompt cache 温热）。
3. `low` 组按 `Used` 升序（`strategies.go:209`）。
4. `spent` 组按 `spentBefore`（`strategies.go:210, 236-265`）：
   - `spentFirst(a,b)` 的 rank：`First || (Used<100 && Credits)` → 0；`Used<100` → 1；`Credits` → 2；否则 3。同 rank 再按 `Used` 升序。
5. `leadFirst`（`strategies.go:211, 219-232`）：`Lead`（`Provider.UseFirst`）且 `seatTier<2` 的 seat 整体提到最前，各组内保持原顺序。

Kettu 现状（`gateway/internal/router/router.go:657-703, 721-783`）：用「综合分」`score = remainingRatio*100 + urgencyBonus + weightBonus - latencyPenalty`（`urgencyBonus = 25/(1+hours/6)`，`weightBonus = min(weight,10)*2`，`latencyPenalty = min(ewmaMs/200, 20)`），按 `(exhausted, unhealthy, score desc, earliestResetMs asc, origIdx)` 排序。**排序维度不同**：Kettu 用 `exhausted`（任一窗口 ≥100%）+ 综合分；Magpie 用 Soon（最大窗口续期时间）+ Lapse + Left，不使用 latency/weight 评分。对齐任务：按 §2.1 重写 smart（保留 Kettu `quotaInfo.windows[].usedPercent/resetsAt` 作为数据来源）。

### 2.2 `order`（In order）

- Magpie `Ordered`（`strategies.go:268`）：`identity(n)`，严格按列表顺序；第一个不行才试下一个。`Exact: true`。
- `SpentShareOf(Ordered) = 100`（`codex_switch.go:191-196`）：顺序策略下，98% 不算 spent，直到 100% 或被厂商拒绝。
- Kettu `StrategyOrder`（`router.go:552-558`）：按列表顺序，一致。**Kettu 的 `SpentShare` 概念要加入**（当前 `evaluateQuota` 只要 `used>=100` 就 `exhausted`，与 100 一致，但 smart 的 98 阈值缺失）。

### 2.3 `rotate`（In turn）

- Magpie `Rotate`（`strategies.go:408-417`）：按 pool 维护 `turns[pool]++`，返回 `identity[n:] + identity[:n]`，每个请求前进一格。
- 语义细节：
  - 路由组里 `Rotate` 是「每条用户消息前进一格」而非「每个请求」：网关的 `Turn` 标记与 Affinity 的 `rotate` 配合（`affinity.go:1220-1370`；`fallback.go:1100-1180` `w.Turn`；`gateway.go:5-10`）。工具调用回合（within turn）留在同一成员；用户新消息才前进（除非 `Affinity=session/strict`）。
  - 对 DeepSeek 自建 API：`Affinity=auto` 时，若上次成员缓存仍温（`cacheRead+cacheWrite >= cacheWorth(1024)` 且 `since <= coldAfter`），`rotate` 也保持原成员（`affinity.go:1354-1360`，`cacheOutlastsTurns` `affinity.go:119-123`）。
  - `rotate`/`weight` 时不做 Sink（`goesRound` `routing.go:4399-4402`；`sinks` 条件）。
- Kettu `StrategyRotate`（`router.go:592-631`）：按 `convKey`（`s:<session>` 或 `t:<turn>`）判断是否换了会话再前进；同一会话保持 offset；无会话头时每个请求前进。基本对齐，但缺「within turn 保持」判定（Kettu 的 turn key 来自 `X-Kettu-Turn` 头而非从消息推断，`router.go:1342-1353`）。

### 2.4 `weight`（By weight）

- Magpie `Weighted`（`strategies.go:585-600`）：权重取 `tenths(w) = max(round(w*10), 1)`（`0` 或未设 → 10 即 1.0；`strategies.go:595-600`）；`resting` 的 seat 本轮跳过（不参与 `cur += weight` 与 `total`）。
- 轮转算法 `Round`（`round.go:39-77`）：NGINX 平滑加权轮询（SWRR）：
  1. 清理已不在 pool 的 key 的 `cur`；
  2. 每个非 resting 的 key `cur[k] += weight[k]`，`total += weight[k]`；
  3. 取 `cur` 最大者（`>` 严格比较，先出现者胜）为 `best`，`cur[best] -= total`。
  - 3:1 的序列：a, a, b, a, a, a, b, a…（`round.go:8-14`）。
  - 返回 `First(best, n)` = `[best, 0,1,…,n-1 去掉 best]`（`strategies.go:604-610`），其余成员作为 failover 顺序。
  - `MoveRound`（`round.go:82-95`）：当 affinity 把会话保持到 `kept` 时，把本轮计费从 `picked` 改记到 `kept`（`MoveRound(pool, picked, kept)`），所以按会话计费的轮次不乱。
- Kettu `StrategyWeight`（`router.go:560-590`）：组内 SWRR 使用 `swrrPool.nextOrder`（`router.go` 69-103）：primary 走持久 SWRR，failover 尾部用模拟 SWRR 生成，逻辑一致；但 Kettu 的冷却尾部排序是权重降序且不推进 SWRR（`router.go:562-570`），与 Magpie 的「resting 不参与轮次、放在最后」一致。Kettu 对 account 池的 weight 走 `accountSWRR`（`router.go:1016-1028`），一致。

### 2.5 `fast`（Magpie `fast`；Kettu `fast`）

Magpie `Fastest`（`magpie:internal/routes/fastest.go:147-203`）：

1. 每个 seat 的 `TTFT`（ms，首 token）与 `TPS`（输出 tok/s）是**衰减平均**：半衰期 `speedHalfLife = 20 * time.Minute`（`gateway/speed.go:26-29`）；`speedStale = 1 * time.Hour` 之后算「未测」；最多 4096 条（`speedMost`）。
2. `kinds`（`fastest.go:78-92`）把 seat 分成：`resting`（休息）→ 最后；`seatTier==2`（spent）→ 次后；`TTFT>0`（fast，近期有测）；否则 `unmeasured`。
3. `est = TTFT + RefTokens*1000/TPS`，`RefTokens = 200`（`fastest.go:55, 207-215`）；`TPS<=0` 时用 fast 组内 TPS 中位数 `mid`；`mid` 也为 0 则 `est = TTFT`。
4. fast 组按 est 稳定升序（`fastest.go:167`）。
5. **分带**：从最快开始，`est > alike(1.1) * 当前带顶` 则新开一带（`fastest.go:62-64, 170-179`）；最终先按 band 升序，同 band 内按原始顺序（`fastest.go:180-185`）。
6. **探测**：`ProbeEvery = 5`（`fastest.go:60`）。当存在「已测」与「未测」混合，或全未测且 `unmeasured>1`，每 `ProbeEvery` 个请求把 `unmeasured` 中的一个（轮转，剔除 `Untimed`）暂时提到最前（`fastest.go:97-109, 186-202`）。`peek`（预览）不推进状态。被 affinity 保持的请求不计入（`ProbeKept` `fastest.go:127-144`）。
7. 输出：`awake(fast+unmeasured) → resting → spent`（`fastest.go:202`）。

Kettu `StrategyFast` / `sortFastIndices`（`gateway/internal/router/strategies.go:195-230`）：EWMA 延迟（`ewmaAlpha=0.3`，按成功样本更新 `strategies.go:121-138`），探索规则 `callCounter%4==0`（25% 而非 1/5）、**没有 TTFT/TPS 拆分、没有 band、没有区分 resting/spent**。对齐任务：重写为 §2.5 的精确实现（字段来源：流式首内容时间与 output tokens/时长。

### 2.6 Magpie 额外策略（Kettu v0.3 契约保留枚举，可按需实现）

Magpie 路由组还支持（`provider/routing.go:26-80`；`routes/strategies.go:832-848` `Builtin`）：

| id | UI 名 | 语义（精确规则见源码） | 源码 |
|---|---|---|---|
| `usage` | Least used first | 按已用份额 `Used`（订阅）或近期 token（key，`Tokens`，半衰期 1h `gateway/routing.go:44-46, 72-73`）排序；`place()` 分层：Learns→有共享份额且有余额→无份额→低→spent；`Lapsing`（即将过期且未用完的额度，`lapsingMin=0.1`）优先；`byLeft` 钱包余额；`spentFirst`；`Tokens` | `routes/strategies.go:436-506` |
| `pace` | Use before expiry | 按「每周剩余额度/距离续期的小时数」`Pace` 降序（`FreshPace = 100/(7*24)`，`routing.go:1064`）；分带：相差 `<0.9*top` 归同一带（`strategies.go:528-580`）；`seatTier`、`spentFirst`、`Learns`、`byLeft`、`Tokens` 次序 | `routes/strategies.go:528-580` |
| `free` | Free first | `Free`（该模型在此 seat 免费）在前，其余按原顺序 | `strategies.go:630-640` |
| `cheap` | Cheapest first | 已知价格的按 `Cost` 升序、再 `CacheCost` 升序（`sameCost` 1e-6 视为相同），未知价格在后且保持原序 | `strategies.go:759-783, 822-830` |
| `drain` | Until used up | 停留在当前 seat 直到「used up」（窗口到 100%/`Spent`/被拒绝），再按列表顺序移到下一个；不因续期回到前一个；`Exact` | `strategies.go:298-335` |
| `pace-drain` | Before expiry, one by one | 先按 Pace 选中，再像 Drain 一样停留，直至 used up/失败/resting；`Exact` | `strategies.go:358-405` |
| `expiring` | Free quota by expiry | 免费（`Free` 或 `FreePlan`）且有余量者按 `Expires`（最晚丢失时间）最早优先；付费按 Smart；用尽（`Spent`/`seatTier==2`）最后 | `strategies.go:660-717` |
| `free-cheap` | Free, then cheapest | FreeExpiring 的免费部分 + Cheapest 的付费部分 | `strategies.go:672-717` |
| `fit` | Small context first | 按 `Window`（上下文窗口）升序，`seatTier==2` 最后；同窗口用 Smart 序；未知窗口最后 | `strategies.go:793-820` |
| `manual` | Manual（仅路由组） | 只发往 `Group.Pick`（未设则 `Members[0]`）；规则暂不生效 | `group.go:86-127` |

> 对齐建议：Kettu `Strategy` 枚举在 `config-schema.json` 中扩展为 Magpie 的完整列表（`usage`/`pace`/`free`/`cheap`/`drain`/`pace-drain`/`expiring`/`free-cheap`/`fit`/`manual`），v0.3 阶段实现 §2.1–2.5 五种即可，其余按同表实现；`accountStrategy` 同样扩展。

---

## 3. 路由组规则（Rules）精确语义

### 3.1 Magpie `Rule` 字段（`magpie:internal/provider/grouprule.go:48-120`）

| Magpie 字段 | 类型 | 含义 | Kettu 对应 |
|---|---|---|---|
| `use` | string | 命中的成员（`"provider/model"` 或 `"group/<id>"`），或 pause 的目标 | `target` |
| `more` | string[] | `use` 之后依次优先的成员 | 无（缺口：可加 `targets[]` 或保留单 target） |
| `useEffort` | string | 命中后对该成员要求的 reasoning effort（`low/medium/high/xhigh/max`） | 无 |
| `tokens` | int | 请求 token 数 ≥ 此值 | `match.minTokens` |
| `images` | bool | 请求（本轮或历史）含图片 | `match.hasImages`（Kettu 是 `*bool`；Magpie 只表示「有」；对齐：`hasImages: true` ⇔ `images: true`；`hasImages: false` 是 Kettu 扩展） |
| `effort` | string | agent 要求的 reasoning：`"on"`（任一推理）或 `low/medium/high/xhigh/max`（≥ 该级） | `match.reasoning`（Kettu 布尔，无级别） |
| `agents` | string[] | 来自哪些 agent（`usage.AgentOf` 的 id，小写） | 无（缺口） |
| `intent` | string | 用户消息意图（需 `classifier` 模型判断） | 无 |
| `compact` | bool | agent 正在压缩上下文（`/compact` 等） | 无 |
| `time` | `TimeWindow{from,to,days[],zone}` | 时间窗（`HH:MM`，跨零点 `to<from`；`from==to` 全天；days 英文 `mon…sun`；`zone` IANA） | `match.timeRange{start,end,tz}` + `match.daysOfWeek`（Kettu 拆分两字段，数值 0=周日；需兼容映射） |
| `folders` / `exceptFolders` | string[] | 工作目录匹配 / 排除 | 无 |
| `where` | `Cond[]{field,op,value}` | 通用条件：`tokens`(gte/gt/lt/lte), `effort`(is/not/gte/lte), `agent`(is/not), `subagent`, `refused`, `message`/`system`/`last`(contains/excludes/starts/matches)；全部 AND | 仅 `systemRegex` 对应 `where: system matches` 的子集 |
| `pause` | bool | 不提前目标而是把 `use` 成员在整个组里剔除（不参与路由、不参与 failover、不接粘滞） | `action: "pause"` |
| `after` | `PauseAfter{tokens, cacheReads}` | pause 只有在「该模型在窗口内已用 token ≥ N」时才生效 | 无 |

### 3.2 匹配与生效流程（1:1）

1. **每轮用户消息开始时**评估一次：`ruleFor` → `ruleIn`（`magpie:internal/gateway/rules.go:518-700`）。规则列表按顺序找**第一条匹配**（`MatchRule` `grouprule.go:678-684`）。
   - `Matches`（`grouprule.go:627-676`）：`intent` 相等（大小写不敏感）且 `MatchesBesidesIntent`：`pause`/`after` 规则不匹配（它们是每请求检查的 pause 条件）；`tokens>0` 要求 `q.Tokens >= tokens`；`images` 要求 `q.Images`；`compact` 要求 `q.Compact`；`time` 要求 `TimeWindow.Holds(q.At)`；`folders`/`exceptFolders` 按工作目录；`effort`（`on` 要求正在思考；否则 `Efforts` 序号 ≥）；`agents` 包含当前 agent（小写）；所有 `where` 条件成立；且至少有一个条件（`len(Conditions())>0`）。空条件规则不匹配。
   - `q.Tokens`：取「对 body 字节数估算（`estimate` 近似 4 字节/token，`gateway.go:3699-3711`）」与「上次该对话供应商实际计数的 `input`」的较大值（`rules.go:593-596`）。
2. **`use`/`more` 生效**：命中的规则的 `use` + `more` 依次排在候选最前，后面是同一轮中其它匹配规则的 `use`（`ThenUses`，`grouprule.go:686-704`），再是组里其它成员（failover）。`ruleOver` 实现见 `rules.go:1564-1640`。
   - 规则的 `use` 必须在组的 `members` 里（含嵌套组展开后的成员）；否则保存时报 `RuleGone`（`grouprule.go:489-491, 493-615`）。
   - 规则只在「用户回合开始」决定，工具调用回传（同一 turn 的后续请求）**保持**该决定（`rules.go:10-14, 546-700` 的 `within`/`held` 逻辑）；除非触发 `outgrown`（对话超过当前模型窗口时重新评估一次）或 `stepUp`/`stepDown`（分类器升/降级；`rules.go:960-1035`）。
3. **pause 规则**：每个请求都检查（`PausedOut`，`grouprule.go:895-946`）：若命中（`TimeWindow.Holds`/`agents`/`folders`/`where` 的 agent 条件；且若带 `after` 则用量达到阈值），把 `use` 指定的成员从组里移除（不可作为 failover、不可作粘滞目标）。Kettu 当前 `rules[]` 在请求时评估，语义相同（`router.go:266-296`），但 Kettu 的 pause 只按 `match`，没有 `agents`/`folders`/`where`/`after`。
4. **Kettu 现有规则评估差异**（`gateway/internal/router/rules.go:42-108`）：
   - Kettu `RuleMatch` 为 `minTokens`, `hasImages *bool`, `reasoning *bool`, `timeRange{start,end,tz}`, `daysOfWeek[]`, `modelPattern`（对请求模型 ID 通配 `*`/`?`）, `systemRegex`（RE2）；全部条件 AND；至少一个（`config/validate.go:408-463`）。
   - `minTokens` 用 `features.EstimatedTokens`（`messages.go:150-205`：文本 4 字节/token + 每图 1000）；Magpie 用「估算与上次实数取大」。
   - `reasoning` 是 `r.Reasoning != nil`；Magpie `effort` 支持级别。
   - `timeRange` 结束点排他 `[start,end)`、`start>end` 跨零点、`start==end` 全天（`rules.go:110-127`），与 Magpie `TimeWindow.Holds`（`grouprule.go:352-378`）一致；但 Kettu 的 `daysOfWeek` 与 `timeRange` 分开判定，Magpie 的「跨零点窗口属于起始日」（`grouprule.go:371-372`，`day = (day+6)%7`）需对齐。
   - `modelPattern` / `systemRegex` 是 Kettu 扩展（Magpie 无直接字段；可用 `where` `system matches` 近似）。
   - **规则优先级**：Kettu `router.go:286-291` 只取第一条 `prefer` 规则；Magpie 取第一条匹配规则，并串接后续匹配规则的 `use`（`ThenUses`）。
   - **粘滞 vs 规则顺序**：Kettu 先 sticky 再 prefer（`router.go:386-445`），prefer 覆盖 sticky；Magpie 规则在会话粘性之后覆盖（`gateway.go:4946-4951`「the rule's member first, over whoever answered last」），对同一 turn 内保持上次应答者。两者结果一致：prefer 优先于 sticky。

### 3.3 规则字段对齐缺口（写入 `config-schema.json`）

建议 `types.RuleMatch` 增量新增（可选字段，向后兼容）：

| 新字段 | 类型 | 对应 Magpie |
|---|---|---|
| `effort` | `"on" \| "low" \| "medium" \| "high" \| "xhigh" \| "max"` | `Rule.effort` |
| `agents` | string[] | `Rule.agents` |
| `compact` | boolean | `Rule.compact` |
| `folders` / `exceptFolders` | string[] | `Rule.folders` / `exceptFolders` |
| `maxTokens` | integer | `Cond{tokens, lt, v}`（`tokens` 上限） |
| `intent` | string（需 `classifier`） | `Rule.intent` |
| `afterTokens` | integer（仅 `action: "pause"`） | `Rule.after.tokens` |
| `where` | `Cond[]` | `Rule.where` |
| `targets`（在 `RouteRule` 上） | string[] | `Rule.more` |
| `useEffort`（在 `RouteRule` 上） | string | `Rule.useEffort` |

并扩展 `types.Strategy` 枚举（见 §2.6）。

---

## 4. 冷却（Rest）、重试（Retry）与故障转移（Failover）

### 4.1 故障转移的前提：**首内容之前**

- Magpie 只在「还没有任何回复内容到达 agent」时切换候选（`holdWriter` 缓冲首内容；`fallback.go:4186-4300`；`gateway.go:5216-5300, 8040-8400`）。一旦任何内容/状态输出给客户端，立即停止 failover（`gateway.go:7800-8400`）。
- Kettu 同样在此前提切换：非流式 `Complete` 失败换下一个（`gateway/internal/proxy/pipeline.go:58-176`）；流式 `Stream` 在 `sentAny == false` 时换下一个、一旦发出第一个事件就不再切换（`pipeline.go:248-352`）；`TryPassthrough` 仅在 `res.HeaderWritten` 前 failover（`passthrough.go:31-33, 100-150`）。**一致**。

### 4.2 Magpie 每次失败的分类与 `restAfter`（`routing.go:2403-3140`）

Magpie 用 `failure(status, body)`（`routing.go:960-1087`）把失败归类为：`failCredit`（余额用尽）、`failQuota`（额度用尽）、`failRate`（限流）、`failRestricted`（封锁）、`failVerify`（验证）、`failSuspended`、`failRefused`（内容拒绝）、`failOther`、`failProxy`、`failCut`、`failOffline`、`failUnreached`… 然后按类型决定 rests（`Rest{Why, By, Until, Failures, Key, Model}`）：

| 失败类型 | 冷却时长（首/后续） | `By` | 源码 |
|---|---|---|---|
| `failCredit`（钱/credit 用尽） | 默认 `creditRest = 30m`；再次被拒按 `creditLadder = [30m, 2h, 8h, 24h, 3d, 7d]` 递增；vendor 给了重置时间取 `min(时间, longestMonthly(35d))`；ChatGPT 账号用 `chatgptCreditRest = 5h`（有窗口取窗口重置，否则 `retryAfter > 5h` 取 retry-after，否则 5h，`cap=longestMonthly`） | `credit` / `resets` / `window` / `retry-after` | `routing.go:284-367, 2674-2714`；`creditBackoff` `383-405` |
| `failQuota`（额度用尽） | 默认 `quotaRest = 15m`；若失败体/头给出 `resetsAt`（RFC3339 或 `"try again in ..."`）用真实时间；否则窗口读数 `full()` 的续期时间（`used>=SeatSpentShare(98)`，`routing.go:3661-3682`）；否则 `Retry-After`（≤1h 才信，`longestWait`）；上限 `longestQuota = 8d`（月度额度 `monthlyWords` 时 `longestMonthly = 35d`）；Codex 账号有 credits 且未耗尽时用 `fallbackCooldown (1m)` | `quota` / `resets` / `window` / `retry-after` / `credits` | `routing.go:2715-2800`；`rateRest` |
| `failRate`（429 限流） | `rateRest`（`routing.go:3613-3650`）：默认 `fallbackCooldown = 1m`（`fallback.go:47`），连续限流按 `min(1m<<min(n-1,10), RestCapOr(longestRateRest(30m)))` 递增；`n` 规则：上次同一 id 的 `failRate` 仍在 rest 中（被提前再试）不递增；rest 结束后 30 分钟内（`rateForget`）再限流 +1；已逝去更多则从 1 开始。若 `Retry-After` / `resetsNoted` / body `resetsAt` 给出更晚时间（≥ 计算值）取之（`resets` 上限 `longestQuota`） | `cooldown` / `backoff` / `retry-after` / `resets` | `routing.go:3613-3650` |
| `failOther`（其他失败/5xx/超时/连接错误） | `routing.go:2845-2955`：连续失败计数 `n`（同 id 且上次失败在 rest 中则不递增，`backingOff`），`d = min(fallbackCooldown << min(n-1, 11), RestCapOr(capAt))`；`capAt` 默认 `longestRetry = 10m`；**API key + 401** 时 `capAt = longestKeyAuth = 24h`（前 4 次 1m/2m/4m/8m，之后爬到 24h，`routing.go:298-305`）；若账户有已知满窗口 `full()` 取窗口重置（`longestQuota` 上限）；`RestCapOff`（`RestCap=-1`）时 `failOther` 不休息（`By="off"`） | `backoff` / `window` / `off` | `routing.go:2845-2955`；`fallback.go:47-53` |
| `failSlow`（首帧超时） | 第一次不休息；连续 `slowRests=2` 次后 `min(1m<<min(n-2,10), RestCapOr(10m))`，`slowForget=30m` 重置计数 | `cooldown`/`backoff` | `routing.go:3452-3490` |
| vendor overloaded（529/503 server_is_overloaded 等） | `restOverload`：首次 `overloadRest() = 30s`，每轮翻倍到 `20*30s=10m`，随机 ±20%（`overloadJitter 0.8..1.2`），不短于 vendor `Retry-After`（上限 10m）；`overloadForget=30m` 重置 | `overloaded` | `routing.go:3510-3550`；`overloadRestMost` |
| `failRestricted` | `restrictedRest = 2h`；Google 封禁/违规：`disabledRest = 30d`（直到用户 Unrest）；供应商 suspended：`disabledRest` | `restricted` / `disabled` | `routing.go:2805-2844` |
| `failVerify` | `verifyRest = 30m` | `verify` | `routing.go:327` |
| `failSuspended`（Azure 等） | 后台探测直到恢复 | `suspended` | `routing.go:324, 2830` |
| 全局上限 | `Provider.RestCap`（分钟，默认 0 用内置）；`LimitRestCap`（限制类冷却上限）；`LimitRestOff`（额度/限流永不休息）；`RateRestOff`（仅当窗口满时才休息）；`NoFailRest`（`RestCap=-1`，未知失败不休息） |  | `provider.go:354-393`；`routing.go:2966-2972` |

**Kettu 现状**（对齐目标）：

- Kettu 只有单一 `cooldownSec`（组级，默认 60，`types.go:14, 255-257`；`router.go:1232-1254` 取**第一个包含该成员 target 的组**的 `cooldownSec`），`Report` 对所有 `OutcomeCooldown` 一律 `cdUntil = now + cooldownSec*1000`；`OutcomeFailover` 仅对 `Status==0 || 408 || 429 || >=500` 也写 `cooldownSec`（`router.go:1119-1151`）。
- 错误可重试判定 `UpstreamError.Retryable()`：`Status==0 || 408 || 429 || >=500`（`types/rpc.go:94-99`）；`classifyError` 把 429/5xx/0 记为 `OutcomeCooldown`，其余可重试的记为 `OutcomeFailover`（`pipeline.go:625-641`）。**没有 Retry-After/resets 解析、没有分级冷却、没有失败计数退避、没有 overload 抖动、没有 98% 阈值的窗口判定**。
- Kettu 没有「同一账号/模型冷却」与「账号级冷却」的区分：`targetStats`（按 `upstream/model`）与 `accountStats`（按 `upstream#accountId`）用同一 `cooldownSec`。Magpie 区分 `restKey`（账号级 `provider@user`）与 `restID`（`restKey + "/" + model`，模型级）——模型级冷却只在「窗口只计该模型」「模型被 vendor 拒」「OpenRouter free 池」等情况下使用（`fallback.go:315-341`；`routing.go:3070-3125`）。

### 4.3 重试（同候选重试 / patience）

- **同候选重试 `passing`**（`fallback.go:3521-3615`）：最后一个候选失败且错误可能短时恢复时，按 `retryPause=1s` 指数退避（`wait = 1s << again`，或 `Retry-After` 值），`longestPause=8s` 上限；`busyStatus` 状态（408/500/502/503/504/529/520-524）最多 `lastRetries = 2` 次；`429` 限流最多 `rateRetries = 3` 次（`fallback.go:3462-3484`）。`Provider.RetryCount`/`RetryCodes`/`PassCodes` 可覆盖（`retry_rules.go:37-79`）。
- **组 patience（`Group.Patience`）**（`patience.go:15-60`）：当所有成员都以「可恢复」方式失败（busy/overloaded/429 等）且尚未向客户端写出任何内容时，在 `Patience` 秒内（默认 `PatienceDefault=60`，最大 `PatienceLongest=240`，`-1` 关闭；`group.go:149-174`）反复轮询重试：暂停序列 2s、4s、8s、16s、30s…（`replanLongest = 30s`，最多 `replanRounds = 12` 轮），不超过各成员的 `Retry-After`。单 provider（非组）用 `singlePatience`（默认 60s）。
- **Kettu 现状**：没有同候选重试、没有 patience；失败即换下一个候选，所有候选失败返回最后错误。Kettu 契约新增 `retryPolicy`（见 §8）与组级 `patienceSec`、`firstTokenSec`。

### 4.4 `restLast`：候选用尽时的排序（`fallback.go:1881-1928`）

Magpie 在规划的最后，把候选按状态分组重排：

`ready` → `busy`（插件报告负载 > `BusyLoad`）→ `resting`（休息中）→ `last`（`creditsLast` 的 Codex 账号）→ `lack`（模型不存在于该账号）→ `lackResting` → `gone`（已登出）。

Kettu 的 `applyGroupStrategy` 只把 `cooldown` 成员分到尾部（`router.go:507-531`），没有 busy/lack/gone 分层，没有「只探测一个最早恢复的 resting 成员」（Magpie `probeOne`：多个 resting 时只保留最早恢复的那一个，`fallback.go:1947-2010`）。对齐建议：在 `router` 中增加 resting 成员的 `probeOne` 规则——每请求最多尝试一个在冷却中的成员（最早恢复者），除非它是唯一候选。

### 4.5 可用候选的剔除（`roomy` / `withRoom` / 模型窗口）

- Magpie 会剔除上下文窗口小于请求估算的成员（`roomy`，`fallback.go:3683-3743`）；Kettu 没有。Kettu 已有 `Model.ContextWindow` 数据（`types.go:141-149`），可作为后续对齐点。
- Magpie 图片/视频模态不匹配的成员会被跳过（`gateway.go:4990-5050`）；Kettu 无模态字段。

---

## 5. 嵌套路由组与防环

### 5.1 深度与环检查

- Magpie `maxNest = 8`（`magpie:internal/provider/group.go:665`）。`groupsInGroup`（`group.go:3245-3275`）在保存时校验：
  - `group/<self>` 直接拒绝：`"%s can't be in itself"`；
  - `wayTo(...)`（`group.go:3277-3297`）DFS 检查子组是否已包含当前组（环），报错并给出链条；
  - `depthOf(...)`（`group.go:3299-3314`）递归求深度，`d+1 > maxNest` 拒绝："a group in a group goes at most 8 deep"。
- 运行时展开 `membersFound` 的 `walk`（`group.go:2065-2110`）：`slices.Contains(in, gid) || slices.Contains(in, sub.ID) || len(via) >= maxNest` 时跳过该子组（手写进文件成环/过深的组被截断而不是崩溃）。
- Kettu 现状：`types.MaxGroupDepth = 8`（`types.go:15`）；`checkGroupGraph`（`gateway/internal/rpc/handlers.go:1307-1350`）用 DFS，`depth > MaxGroupDepth` 报 `too_deep`，`visiting[id]` 报 `cycle`，返回 `-32602` 且 `data.reason`/`data.issues`（`rpc-protocol.md §5.2`）；展开时 `expandTarget` 也检查 `depth+1 > MaxGroupDepth || visited[parsed.GroupID]`（`router.go:466-480`）。
- **对齐差异**：
  1. 深度计数起点：Magpie `depthOf` 统计「组内还有几层组」，`maxNest=8`；Kettu `checkGroupGraph(startID, depth=1)`，深度 8 允许（`store_test.go:173-201` 测 d1..d8 通过、d9 拒绝）。两者在「8 层组嵌套」这一边界一致，但**契约应写明**：根组为第 0 层或 1 层不影响结果——`levels of group members ≤ 8`。
  2. Kettu `checkGroupGraph` 还遍历 `rules[].target` 中的 `group/<id>` 引用（`handlers.go:1343-1349`）；Magpie 的 `groupsInGroup` 只检查 `Members`（规则 target 必须是成员）。Kettu 更严格，保留。
  3. Kettu `groups.save` 校验规则 target 必须指向已存在上游/模型/组/auto（`handlers.go:1221-1305`）；Magpie 在 `cleanRules` 中要求 `Use` 是组成员（`grouprule.go:542-543` `RuleGone`）。对齐：Kettu 允许规则 target 指向「非组成员」并额外展开（`router.go:338-365` `extraPreferCands`），Magpie 不允许。**建议 v0.3 按 Magpie 收紧**：规则 target 必须是本组成员（或保留 Kettu 扩展并记入契约）。

### 5.2 嵌套组的展开与排序语义（Magpie）

- `Group.Within(in)`（`group.go:136-141`、`pools` `145-147`）：嵌套组如果自己没设 `Routing`（默认 Smart），而外层组的路由是「池式」（非 `order`/`weight`/`manual`），则继承外层路由；自己设了路由就按自己的；在 `order` / `weight` / `manual` 外层组里，嵌套组作为整体按自身顺序尝试（`fallback.go:1100-1270` `planLevel`）。
- `planLevel`（`fallback.go:1036-1270`）：
  - 外层路由非 `ordered` 时：把每个成员（或嵌套组的「头候选」）视为一个 unit；嵌套组先用自己的路由+规则规划（`planLevel(root, m.Via[depth], …, depth+1, …)`），其头候选参与外层池排序，整组随后按自身顺序展开；
  - `weight` 时每个成员整个作为权重单位（`weightedUnits`）；`manual` 时只发往 `Group.Pick`；
  - `ordered` 时逐个成员/子组整组按顺序展开。
- 嵌套规则（`nestedRules`，`rules.go:1480-1524`）：外层规则决定哪个成员/子组领先；若领先者是 `group/<id>`，该子组自己的规则继续在其内部生效（外层决定优先，`#4358`）。
- Kettu 现状：`expandGroup`（`router.go:252-448`）递归展开每个成员（`group/<id>` 展开为子组候选列表），把子组候选按外层策略排序（「展开后打平」），**不是** Magpie 的「子组头候选参与外层排序、整个子组块跟随」。对于 `order` 策略二者等价；对于 `smart/weight/rotate` 有差异（Kettu 会把子组成员与外层成员混在一起排，Magpie 保留子组连续性）。契约对齐：在 `routing.md` 明确「嵌套组作为一个整体，其头候选参与外层排序」；Kettu 的 `expandGroup` 在 `order/weight` 下已近似（`resolvedMember` 以成员为单位，子组为一个 `resolvedMember`），在 `smart/fast/rotate` 下需改为「子组头候选」参与评分。

---

## 6. 会话粘性（Affinity / Stays）

### 6.1 Magpie `Affinity` 模式（`magpie:internal/provider/group.go:53-73`；`provider.go:204-208`）

| 值 | UI 名 | 语义 |
|---|---|---|
| `""` | Auto | 自动：回合内（within turn）保持；跨回合当「上次测得的缓存读写 token ≥ `cacheWorth`（1024）」且未「冷」（`since ≤ coldAfter(p)`）时保持；`coldAfter`：默认 `cacheCold=5m`，ChatGPT 账号 `chatGPTCold=1h`，DeepSeek 自建 `deepseekCold=1h`（`gateway/affinity.go:53-110`） |
| `session` | Session | 整个会话（同一 session id）保持在同一成员，只要该成员还能应答 |
| `turn` | Within a turn | 只在 agent 回传工具结果期间（同一轮）保持；用户再说一句话即重新路由 |
| `off` | Off | 每次请求重新路由（不粘） |
| `strict` | Strict | 始终保持在上次应答者；即使它休息/额度用尽/超 cap 也仍尝试它，错误返回给 agent；新会话照常路由（`affinity.go:1232-1245`）；安全过滤拒绝时例外允许换（`group.go:64-72`） |

### 6.2 粘滞键与记忆（1:1 细节）

- 会话 ID 提取顺序（`gateway.go:15152-15226` `sessionOf`）：`X-Magpie-Session` → `sessionHeaders` 列表（`x-opencode-session`, `x-session-affinity`, `x-session-id`, `session_id`, `session-id`, `x-claude-code-session-id`, `x-conversation-id`, `x-deepseek-harness-session-id`, `agent-session-id`, `x-mavis-session-id`, `x-grok-session-id`, `x-magpie-claude-session`）。
- `stickKey = scope + "|" + affinityID + "|agent:" + subagent`（`affinity.go:1159-1170`），scope 是 provider id 或 `group/<id>`；没有会话 ID 时 `affinityID` 由首条用户消息哈希派生（`gateway.go:15265-15295`；`affinity.go:5-14`）。
- 存储：内存 + `affinity.json`（`affinity.go:24-27, 410`）；`stickKeep = 30d` 过期（`affinity.go:89`），最多 `sticksKept = 4096` 保留、内存上限 `sticksMost = 8192`（`affinity.go:90-97`）。
- 保持条件（`affineAt`，`affinity.go:1185-1400`）：按顺序判断 `off`→`first`→`gone`→`strict`→`resting`→`reserve`→`credits`→`busy`→`main`→`order`→`back`→`hours`→`probe`→`measured`→`spent`→`share`→`session`→`turn`→`cache policy`→`cache cold/no-cache`；`Kept=true` 时把上次应答者提到最前。
- 典型行为：
  - `order` 组：若上次因前面成员失败而落到后面的成员，下一回合前面成员恢复则回到前面（`backToFirst`，`affinity.go:1277-1290`）。
  - `weight`/`rotate`：粘滞的请求要「归还」轮次（`MoveRound` / `weightedKept` / `speedKept`），使轮转/权重公平。
  - 用户改了顺序/路由/把别的成员提前后，Auto 模式 `reorderedSince`/`reroutedSince` 会让粘滞失效（`affinity.go:1204-1211`）。
- Kettu 现状：`RouteGroup.Sticky` = `off`（默认）/`turn`/`session`（`types.go:109-115`；`router.go:1325-1340`）：
  - key = `group:<id>:session:<sid>`（来自 `X-Kettu-Session`）或 `group:<id>:turn:<tid>`（来自 `X-Kettu-Turn`，`types.go:127-132`）；
  - 仅在 `Report` 收到 `OutcomeOK` 时保存成功 target；`OutcomeCooldown`/`OutcomeFailover` 时删除（`router.go:1106-1160`）；
  - 命中时若该 target 仍在候选列表且未冷却，则提到最前（`router.go:386-410`）；`RulePause` 会逐出粘滞（`router.go:329-335`）；
  - 容量 `defaultMaxStickySessions = 2048` 的 LRU（`lru.go:8`）。
  - **差距**：无 `auto`/`strict` 模式、无「回合内/跨回合」消息形态判定、无缓存 token 判定（Kettu 的 `Usage.CacheRead/CacheWrite` 已有，可接入）、无 30 天持久化、无 `session` 时从消息哈希派生 ID。对齐建议：`StickyMode` 枚举扩展为 `auto | session | turn | off | strict`，`auto` 为默认（`config-schema.json`）；兼容保留 `off/turn/session`。

---

## 7. 模型列表与注入（`/v1/models` → Kettu `providers.register`）

### 7.1 对外模型 ID 与排序

Magpie `listModels`（`gateway.go:2707-2996`）与目录 `catalogFor(r)` 产出 `[]provider.Entry`；根据 `catalogFor`（`gateway.go:2592-2670`）的顺序：路由组（`group/<id>`，`Group.Ref()` 允许 `Group.ListedAs`）、自动发现组（`auto/<model>`）、各 provider 的模型（`provider/model`）——与 Kettu `ExposedModels`（`gateway/internal/proxy/network.go:63-149`）一致：1) 启用的路由组 `group/<id>`；2) 启用上游的自动聚合 `auto/<model>`（每个 `m.Alias ? Alias : ID` 去重取首）；3) 启用的上游直连 `<upstreamId>/<model>`（`Alias` 优先）；总数上限 `MaxExportModels = 500`（`types.go:32`，仅 Kettu 有上限；Magpie 无）。

### 7.2 `/v1/models` 字段对齐

见 `upstreams.md` §5.2 的字段表。要点：

- Magpie 每个模型行（`modelObject` `gateway.go:2059-2105`）：`id`, `object:"model"`, `type:"model"`, `created:0`, `created_at:"2025-01-01T00:00:00Z"`, `owned_by`（provider id；组为首成员 provider id `group.go:2517`）, `display_name`, `reasoning`, `supported_reasoning_levels`, `reasoning_levels`；可选 `description`（组 `note`）, `context_window`/`context_length`/`max_input_tokens`, `max_output_tokens`, `native_endpoints`, `modalities`, `tool_call`, `supported_parameters`, `rate`/`rateWas`/`free`, `magpie_label`, pricing 等。
- Kettu 当前 `/v1/models`（`proxy/server.go:352-379`）只输出 `id/object/created/owned_by:"kettu-gateway"/display_name`。补齐：`type`, `created:0`, `created_at`, `owned_by`（= 上游 id 或组 id）, `reasoning`, `context_window`/`context_length`/`max_input_tokens`, `max_output_tokens`, `has_more:false`, `first_id`, `last_id`。
- Kettu `ProviderModel`（`types/rpc.go:602-608`）已含 `reasoning/contextWindow/maxOutputTokens`，但 `ExposedModels` 给组/auto 未填 `Reasoning`（组应为成员 `Reasoning` 的并集、`ContextWindow` 为成员最大窗口或组覆盖值、`MaxOutputTokens` 最大；对应 Magpie `buildGroupEntries` `group.go:2517-2696`：组 `Reasoning` 任一成员思考即 true；`Context` 取成员最大；`Output` 取成员最大；`Inputs` 并集；`Note`→description）。
- Gemini 列表 `GET /v1beta/models` 已对齐（`server.go:381-411` vs `gateway.go:3689-3697`，响应 `{models:[{name, displayName, supportedGenerationMethods, inputTokenLimit, outputTokenLimit}]}`）。

### 7.3 模型别名映射规则

- Magpie：没有 alias 字段；`provider/model` 是完整 ref；模型可被「重命名」仅限用户展示名（`SetModelName` / `provider.ShownNames`），不影响 id。路由组的 `ListedAs` 允许对外用 `group/<ListedAs>`。
- Kettu：`Model.Alias` 为对外别名（`config-schema.json:110`）；注册到 Kettu 时 `ExposedModels` 的 `id` 用 `Alias` 优先（`network.go:98-120`），`ProviderModel.ID` 即 Kettu 模型 ID；`name` 取 `m.Name` 或 alias。保留该 Kettu 扩展，不需要 Magpie 对齐改动。

### 7.4 供应商到 Agent 配置的写入方式（Magpie 参考实现，Kettu 侧用 `providers.register`）

- Magpie 写入各 agent 配置的那个 provider id 是固定 `"magpie"`（`magpie:internal/agent/agents.go:318`），`base_url` 是网关 URL 的 `/v1`（`gw + "/v1"`，`agents.go:968`），模型列表来自网关目录（`magpieModels(catalog)`，`agents.go:884-980`），并写入 `api_key`（每网关的 loopback key，`keyAt(gw)`）。
- Kettu 的宿主 API 是 `providers.register` / `providers.update` / `providers.unregister`（`packages/plugin-api/index.d.ts:1680-1687`；`ProviderRegistration` `4374-4402`；`ProviderModelInput` `4393-4402`）：
  - `id`：`kettu-gateway-<protocol>`（`types.go:42` `ProviderID`，`rpc-protocol.md §7.1`），协议后不可改；
  - `protocol`：`anthropic | chat | responses | gemini` 一次一个；
  - `baseUrl`：`http://127.0.0.1:<port>`（无路径）；须与插件 `url` 设置 `gatewayOrigin` 一致（`rpc-protocol.md §7.3`）；
  - `models`：`ProviderModelInput[]`（`{id, name?, contextWindow?, maxOutputTokens?, reasoning?}`）1–500 个，id 唯一 ≤256 字符；
  - `keySetting`：`"loopbackKey"`（插件清单的 secret 设置）；`auth`：`"bearer"`（Kettu 的 `ProviderRegistration.auth` 仅接受 `bearer`/`x-api-key`，`index.d.ts:4389-4390`）。
- 网关的模型映射：`ExposedModels`（`network.go:63-149`）→ `types.ProviderModel`（`rpc.go:602-608`）→ `kettu.exportInfo` 的 `provider.models`（`handlers.go:969-1012`）→ Tier 2 `providers.register(registration)`（`plugin/sh.kettu/main.js:333-535`）。`importLinks` 格式见 `rpc-protocol.md §7.1-7.2`（`buildImportLink` `handlers.go:1033-1068`）；`importLinks` 对四个协议都生成（`exportProtocols` `handlers.go:26-31`），每个链接只带**该协议**端点：`data`（base64url JSON）里 `endpoints = {<protocol>: baseUrl}`，查询串同时带 `name`、`auth`、`<protocol>=baseUrl`、`models`（逗号分隔）、`data`。核对结果：与 `rpc-protocol.md §7.1-7.2` 一致，无缺口。

### 7.5 `upstreams.save` 脱敏合并规则核对（`rpc-protocol.md §3.2`）

已核对 Go 实现 `gateway/internal/rpc/handlers.go:79-163, 1094-1189` 与 `gateway/internal/config/store.go:546-625`：

- `apiKey`：字段缺失（`rawMap["apiKey"]` 不存在）或值为 `"***"` → 保留原值；`""` → 清除；其它 → 覆盖。**一致**。
- 账号 `tokenData`：按 `accounts[].id` 匹配既有账号：
  - 整体 `tokenData` 缺失 → 保留整个旧 `tokenData`（含 `Extra`）；
  - 存在时：`accessToken/refreshToken/idToken/copilotToken` 字段缺失或 `"***"` → 保留旧值；`""` → 清除；新值 → 覆盖；其它非密钥字段按传入（未命名字段进 `Extra`，旧 `Extra` 中未被新键覆盖的保留）。
- **一处文档与实现的细微差异**：`rpc-protocol.md §3.2` 说「`TokenData` 中未列出的字段…`tokenData` 里契约未命名的字段保存时原样保留」——`types.Redacted()` 会丢弃 `Extra`（`types.go:533-545` 注释「Extra is dropped because it may hold secrets」），在 `upstreams.list` 返回中未命名字段一律省略，**符合 §3.1**；保存时 `mergeUpstreamCredentials` 会从旧账号恢复 `Extra` 中未在新传入里出现的键（`handlers.go:1158-1166`），但如果调用方传入了同名键则以新值为准。契约中可补一句：「`upstreams.list` 返回的 `tokenData` 不含未命名字段；合并保存时以旧值为底、新传入的同名键覆盖」。
- `upstreams.test` 返回字段：`UpstreamTestResult` = `{ok, latencyMs, protocol, accountId?, model, status, detail}`（`types/rpc.go:456-465`；`handlers.go:213-327`）与 `rpc-protocol.md §3.4` 一致；核对无误。`accountId` 省略时 `selectUpstreamAccount` 取第一个 enabled 且不在冷却的账号（`handlers.go:1354-1383`）——与「用账号池选一个可用账号」一致，但未走 Smart/Weight 策略；契约可补一句「按 `accountStrategy` 选（当前实现取首个可用）」。
- `kettu.exportInfo` 的 `importLinks` 格式与 `providers.register` 模型映射：见 §7.4 核对结果，无缺口；需要补的是 `config-schema.json` 的字段扩展（§8）。

---

## 8. 需要补充的契约字段清单（Routing 相关）

写入 `docs/contracts/config-schema.json`（只改契约，不改 Go；全部为可选字段，保持向后兼容）：

### 8.1 `$defs.strategy`（新枚举）

`order | weight | rotate | fast | smart | usage | pace | free | cheap | drain | pace-drain | expiring | free-cheap | fit | manual`

- `group.strategy` 默认仍为 `order`（保持 Kettu 现有契约默认，避免破坏现有配置；Magpie 的组默认是 Smart 空串，`config-schema.json` 可注明对齐时建议 UI 默认选 `smart`；见 §8.6 兼容说明）。
- `upstream.accountStrategy` 可扩展同一枚举（去掉 `manual`）。

### 8.2 `$defs.group` 新增字段

| 字段 | 类型 | 默认 | 对应 Magpie | 说明 |
|---|---|---|---|---|
| `sticky` 枚举扩展 | `off \| turn \| session \| auto \| strict` | `off` | `Group.Affinity` | 新增 `auto`（缓存驱动）、`strict` |
| `firstTokenSec` | integer [0,600] 或 -1 | `0`（不启用） | `Group.FirstToken` / `-1`=Wait / `Provider.FirstToken` | 首内容等待秒数；超时换下一个成员（见 §4.3） |
| `patienceSec` | integer [-1,240] | `0`（默认 60） | `Group.Patience` | 所有成员可恢复失败时的重试窗口 |
| `note` | string ≤200 | — | `Group.Note` | 组描述，`/v1/models` `description` |
| `listedAs` | string | — | `Group.ListedAs` | 对外名（`group/<listedAs>`） |
| `pick` | string | — | `Group.Pick` | `manual` 策略发往的成员 |
| `sink` | boolean | `false` | `Group.Sink` | 限流但有额度时移到队尾 |
| `waitFull` | boolean | `false` | `Group.WaitFull` | 选中的成员满速时等待而非换成员 |
| `weights` | object<string, number> | — | `Group.Weights` | 按成员名的权重 |
| `off` | string[] | — | `Group.Off` | 停用成员列表（保留在 Members 中） |
| `first` | string | — | `Group.First` | 置顶指定的账号/成员 |
| `accounts` | string[] | — | `Group.Accounts` | 组限定账号 |
| `unlists` | boolean | `false` | `Group.Unlists` | 组模型不单独列出 |
| `context` | integer | — | `Group.Context` | 对外公布的上下文窗口 |
| `output` | integer | — | `Group.Output` | 对外公布的最大输出 |
| `rules` 条目扩展 | 见 §8.3 | — | `Rule` | |

### 8.3 `$defs.rule` / `$defs.ruleMatch` 新增

- `rule.targets`：`string[]`（`rule.target` 之后依次优先的成员；对应 `Rule.more`），可替代或补充 `rule.target`；至少一个。
- `rule.useEffort`：`low | medium | high | xhigh | max`。
- `rule.pauseTargets`：若想一个 pause 规则停多个目标（Magpie 是每条规则一个 `use`）；可不加，保留单目标。
- `ruleMatch.effort`：`on | low | medium | high | xhigh | max`。
- `ruleMatch.agents`：`string[]`。
- `ruleMatch.compact`：`boolean`。
- `ruleMatch.folders` / `ruleMatch.exceptFolders`：`string[]`。
- `ruleMatch.maxTokens`：`integer`。
- `ruleMatch.intent`：`string`（需 `group.classifier`）。
- `ruleMatch.afterTokens`：`integer`（仅 `action:"pause"`）。
- `ruleMatch.where`：`Cond[]`（`{field, op, value}`，field ∈ `tokens|effort|agent|subagent|refused|message|system|last`；op 按 Magpie `rulecond.go:41-51`）。
- `timeRange` 与 `daysOfWeek` 保持不变；补充说明「跨零点窗口的 days 指起始日（Magpie `TimeWindow.Holds`）」。

### 8.4 `$defs.upstream` / `$defs.account`（冷却与账号池相关）

- `Account.CooldownUntil` 已有；新增可选 `cooldownReason`（string）、`cooldownFailures`（integer）用于展示。
- `Account.QuotaInfo.Windows[]` 新增可选 `model` / `pool` / `lane` / `family`。
- `Upstream` 新增 `retryPolicy`：`{maxRetries?: integer, retryCodes?: string, passCodes?: string, retryInPlaceOff?: boolean}`（对应 `Provider.RetryCount/RetryCodes/PassCodes/RetryInPlaceOff`）。
- `Upstream` 新增 `firstTokenSec`（`Provider.FirstToken`）、`restCapMin`（`Provider.RestCap`）、`limitRestCapMin`（`Provider.LimitRestCap`）、`limitRestOff`（`Provider.LimitRestOff`）、`rateRestOff`（`Provider.RateRestOff`）、`quotaRestMin`（`Provider.QuotaRest`）、`useFirst`（`Provider.UseFirst`）、`sink`（`Provider.Sink`）、`noStandIn`（`Provider.NoStandIn`）、`maxConcurrency`、`maxRPM`（`Provider.MaxConcurrency/MaxRPM`）。
- `Upstream.head` 相关（见 `upstreams.md` G2）与 `routing` 无直接冲突。

### 8.5 `$defs.group.state`（`groups.list.states` 运行态）

`MemberState` 新增可选 `restBy`（string）、`restFailures`（integer）、`restReason`（string）、`resting`（boolean）、`model`（string，模型级冷却时）；均向后兼容。

### 8.6 兼容性说明（重要）

- 现有契约默认 `group.strategy = "order"`、`sticky = "off"`（`types.go:360-370`），Magpie 默认是 Smart/Auto。**本阶段不改默认值**，以免破坏现有配置/测试；在 `config-schema.json` 的 description 中注明「Magpie 对齐建议：新建路由组默认 strategy=smart、sticky=auto，待 Go 实现阶段统一切换」。
- `Group.CooldownSec`（Kettu 现有）在 Magpie 无对应「统一秒数」；保留字段作为「无更具体规则时的兜底冷却秒数」，并注明对齐后它只用于 `failOther` 的基础冷却（Magpie `fallbackCooldown=60s` 恰等于 Kettu 默认 60）。
- 所有新增字段可选，原有 `additionalProperties: false` 下新增到 `properties` 即合法。
- `types.Upstream` 的 `userAgent`/`passUserAgent` 等（`upstreams.md` G2）与本文的 `retryPolicy` 不冲突。

---

## 9. Kettu 现有实现差距总表（供后续阶段排期）

| # | 领域 | Magpie 事实 | Kettu 现状 | 差距级别 |
|---|---|---|---|---|
| R1 | Smart 排序 | 续期时间（整小时）+ Lapse + Left + Learns + 三档 tier，无 latency/weight | 综合分 `remaining*100+urgency+weight*2-latency/200`，按 exhausted/unhealthy 排序 | 高（需重写） |
| R2 | Fast 排序 | TTFT/TPS 衰减平均（20m 半衰期）、`est=TTFT+200*1000/TPS`、10% 分带、1/5 探测、resting/spent 分层 | EWMA 延迟（α=0.3）、25% 探测、无 TTFT/TPS/band | 高 |
| R3 | 额外策略 | usage/pace/free/cheap/drain/pace-drain/expiring/free-cheap/fit/manual | 无 | 中（枚举+实现） |
| R4 | 冷却 | 按失败类型分级（credit/quota/rate/backoff/overload/restricted/slow），退避，Retry-After/resets 解析，账号级 vs 模型级 restKey/restID | 统一 `cooldownSec`（组级单值），无退避、无解析 | 高 |
| R5 | 重试 | passing 同候选 1s/2s/4s 退避（lastRetries=2, rateRetries=3），组 patience 2s→30s 最多 12 轮 | 无 | 中 |
| R6 | 首帧超时故障转移 | `FirstToken` 秒内无首内容换下一个；最后一个只放行一次再等 | 无 | 高 |
| R7 | 候选分层/探测 | `restLast` 7 档 + `probeOne` 只试最早恢复的 resting 成员 | 只分 healthy/cooling 两档，冷却成员全部保留在尾部 | 中 |
| R8 | 规则 | use/more/useEffort/tokens/images/effort/agents/intent/compact/time/folders/where/pause/after；回合内保持；ThenUses 串联 | minTokens/hasImages/reasoning/timeRange/daysOfWeek/modelPattern/systemRegex(prefer/pause)，单 target，只取首条 prefer | 高 |
| R9 | 嵌套 | 子组按自身路由+规则整体参与外层排序；继承外层池式路由；深度 ≤8；环检测 | 展开后扁平混排；深度 8；环检测；规则 target 可为非成员 | 中 |
| R10 | 粘性 | auto/session/turn/off/strict；缓存 token≥1024 且未冷；30d 持久化；会话头列表；MoveRound/ProbeKept 归还轮次 | off/turn/session；仅 OK 保存；2048 LRU 内存；X-Kettu-Session/Turn | 高 |
| R11 | `/v1/models` 字段 | 完整行字段（见 §7.2） | 精简字段；`reasoning`/窗口/输出未输出 | 中 |
| R12 | 账号池策略 | `Provider.Routing` + `AccountWeights` + 冷却分层 | `accountStrategy` 4 种（smart 用同一综合分） | 高（随 R1/R4 改） |
| R13 | 挂起/模型缺失/登录失效 | busy/lack/gone 分层、creditsLast | 无 | 低 |
| R14 | 模型窗口剔除 | `roomy` 按 `contextWindow` 过滤成员 | 无 | 低 |

---

## 10. 复核入口

- 路由策略：`magpie:internal/routes/strategies.go`（Smart/Ordered/Rotate/Weighted/LeastUsed/Pace/FreeFirst/Cheapest/Drain/PaceDrain/FreeExpiring/FreeCheapest/SmallFirst）、`routes/fastest.go`、`routes/round.go`。
- 组与规则：`magpie:internal/provider/group.go`、`grouprule.go`、`routing.go`（常量与注释）。
- 规划与故障转移：`magpie:internal/gateway/fallback.go`（`planFor`/`planGroupFor`/`planLevel`/`restLast`/`passing`/`probeOne`）、`gateway/routing.go`（`restAfterMarked`/`rateRest`/`restSlow`/`restOverload`/`weighRouted`）、`gateway/affinity.go`、`gateway/rules.go`、`gateway/patience.go`、`gateway/retry_rules.go`。
- 模型列表：`magpie:internal/gateway/gateway.go`（`modelObject`/`listModels`/`geminiModels`）。
- Kettu 现状：`gateway/internal/router/router.go`、`router/strategies.go`、`router/rules.go`、`router/lru.go`、`proxy/pipeline.go`、`proxy/passthrough.go`、`proxy/network.go`、`rpc/handlers.go`。
