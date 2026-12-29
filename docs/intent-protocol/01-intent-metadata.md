# 01 · 意图元数据（基础层）

状态：**设计提案，未冻结**。本文只定义本地数据结构、消息正文（`content` 里的 JSON）和状态机。kind、tag、加密封装不在本文决定，走 [T01 契约收口](../agent/t01-contract-gates.md)。文中的「已定决策 n」指 [README](README.md) 里的编号。所有消息都属于「查询/通知」类，**不构成执行授权**，不会让对方 agent 启动有副作用的任务。

基础层回答一个问题：人说了一句话，agent 怎样把它变成一份**对方 agent 能直接计算**、又**不多说一个字**的数据。

## 1. 两个对象：本地意图记录 与 线上消息

| 对象 | 在哪 | 内容 |
|---|---|---|
| **意图记录**（Intent Record） | 只在本机，加密落盘 | 人的完整意图：全部字段、每个字段的披露级别、来源、agent 的授权范围 |
| **线上消息** | 经 Hyphae 发出 | 从意图记录里按披露阶梯**投影**出来的一小部分 |

授权范围（底价、上限）、来源标注、`private` 字段**永远不上线**。线上消息只是记录的投影，所以「agent 不能编造、不能夸大」可以用代码检查：线上出现的每个值，都必须能在记录里找到，且来源合格（见 §2.3）。

## 2. 意图记录

### 2.1 示例（卖二手电脑）

人说：「帮我把那台 MacBook Air M2 卖了，4500，最低 4000，徐汇面交，可以当面验机，这周内。谈妥了再把我微信给对方。」

```json
{
  "v": 1,
  "iid": "9f2c41d07a6e4b1f8c3d5e6f70812a9b",
  "category": "trade", "pv": 1, "role": "sell",
  "principal": {"key": "<本人身份公钥>", "adult": true},
  "agent": {"name": "agent24", "ver": "0.9.2"},
  "goal": "一周内卖掉 MacBook Air M2，同城面交",
  "summary": "出 MacBook Air M2 16G/512G，4500，徐汇面交",
  "approved_at": 1796700300,
  "window": {"from": 1796700000, "to": 1797304800},
  "area": "上海·徐汇", "geo": "wtw3e",
  "expires_at": 1797304800,
  "prov": {"window": "said", "area": "said"},
  "offer": {
    "item":   {"val": "MacBook Air M2 16G/512G", "tier": "public", "src": "said"},
    "cat":    {"val": "laptop", "tier": "public", "src": "confirmed"},
    "price":  {"val": 450000, "tier": "public", "src": "said"},
    "nego":   {"val": true, "tier": "public", "src": "confirmed"},
    "cur":    {"val": "cny", "tier": "public", "src": "default"},
    "method": {"val": ["meet"], "tier": "public", "src": "said"},
    "cond":   {"val": "good", "tier": "match_only", "reveal": "r0", "src": "confirmed"},
    "defects":{"val": "A 面有一道划痕", "tier": "match_only", "reveal": "r0", "src": "said"},
    "inspect":{"val": true, "tier": "match_only", "reveal": "r0", "src": "said"},
    "spot":   {"val": "徐家汇地铁站 9 号口", "tier": "match_only", "reveal": "r1", "src": "said"},
    "contact":{"val": "微信 jason_sh", "tier": "match_only", "reveal": "confirmed", "src": "said"},
    "battery":{"val": 91, "tier": "match_only", "reveal": "r1", "src": "inferred", "conf": 60}
  },
  "need": [
    {"k": "method", "op": "has", "v": "meet", "tier": "public", "src": "said"}
  ],
  "pref": [
    {"k": "pay_when", "op": "=", "v": "on_meet", "w": 3, "src": "inferred", "conf": 80}
  ],
  "mandate": {
    "auto": "accept",
    "limits": {"price": {"min": 400000}, "window": {"from": 1796700000, "to": 1797304800}},
    "gate": {"chain": true, "min_score": 0, "friends_only": false},
    "peers": 5, "proposals": 3
  }
}
```

### 2.2 字段表

| 字段 | 类型 | 说明 |
|---|---|---|
| `v` | 整数 | 记录版本，当前 1 |
| `iid` | 32 位小写十六进制 | 本地意图 ID，16 字节随机数。重试发布时不变 |
| `category` / `pv` | 字符串 / 整数 | 场景协议 ID 和场景版本（见 [02](02-scenario-protocols.md)）。`category` 沿用现有规则：1–32 个 `a-z0-9-` |
| `role` | 枚举 | 场景里的角色，由场景定义（`sell`/`buy`、`host`/`guest`）。对称场景可以不写 |
| `principal` | 对象 | **人**。`key` 是本人的身份公钥；`adult` 是本人声明是否成年 |
| `agent` | 对象 | **代理**。`name`、`ver` 是自报信息，仅用于排查，不是身份 |
| `goal` | 文本 ≤280 | 人想达成什么。只给本机 agent 用，不上线 |
| `summary` | 文本 1–280 | 给对方看的一句话。**必须是人批准过的原文** |
| `approved_at` | Unix 秒 | 人批准 `summary`、公开字段、硬约束和授权范围的时间。这些内容任何一项改动，批准作废 |
| `window` | `{from,to}` | 时间窗口，`0 < from < to`，`to` 最多晚于现在 60 天 |
| `area` / `geo` | 文本 ≤64 / geohash | 粗粒度地点。`geo` 是 geohash 前缀，会原样进公开卡片，所以记录里最多 5 位（约 5 km），`date` 最多 4 位（城市级）。收到卡片时按同样的上限检查（5 位，`date` 4 位），超出的卡片不列出、不响应（线上解析仍接受最多 6 位）。pv 1 的会话字段里没有更精确的 geo；精确地点只能作为 `reveal` 字段 |
| `party` | `{min,max}` | 人数，`1 ≤ min ≤ max ≤ 20`。场景不需要就不写 |
| `expires_at` | Unix 秒 | 最多晚于发布 30 天 |
| `prov` | 映射 | `window`、`area`、`party` 这几个公共字段的来源，取值同 §2.3 的 `src`。它们会公开，所以必须是 `said` 或 `confirmed` |
| `offer` | 映射 | **人能给出的 / 关于自己的事实**。每项是一个字段描述（§2.3） |
| `need` | 数组 | **硬约束**：对方必须满足的条件（§2.4） |
| `pref` | 数组 | **软偏好**：`{"k","op","v","w","src","conf"?}`，权重 `w` 为 1–5。没有 `tier`：偏好只在本机打分，永不上线 |
| `mandate` | 对象 | agent 的授权范围（§2.5）。永不上线 |

记录按线上正文的严格规则解析：最大 16 KiB、嵌套最多 16 层、没有 `null`、未知字段拒绝。

人和代理的关系：今天 Hyphae 里 agent 直接用本人的身份密钥签名，所以线上的「作者」就是 `principal.key`，正文里**不放作者字段**（沿用现有约定）。agent 用独立密钥、携带本人授权证明的做法（`protocol-v2.md` §12 预留的 `auth` tag）不在本文范围，见已定决策 5。

### 2.3 字段描述：披露级别与来源

`offer` 里每项：`{"val", "tier", "reveal"?, "src", "conf"?, "quote"?}`。

**披露级别**沿用 `protocol-v2.md` §6 已锁定的三档，再加一个可选的「到某一步才给」：

| `tier` | `reveal` | 含义 |
|---|---|---|
| `public` | 不写 | 进公开意图卡片，relay 上任何人可见 |
| `match_only` | 不写 | **值永不离开本机**，只参与本地匹配计算 |
| `match_only` | `r0`…`r4` | 进入会话后，最早在第 n 轮披露给**这一个**对方（轮次见下） |
| `match_only` | `confirmed` | 双方的**人**都确认（Confirmed）后，只在 `reveal` 消息里给（联系方式、精确地址属于这一档） |
| `private` | 不写 | 永不离开本机，也不参与对外计算 |

**阶段与线上轮次**：`r0`…`r4` 对应 `respond`/`disclose` 的轮次。B 的 `respond` 是 B 的第 0 轮，之后每方的 `disclose` 依次是第 1–4 轮（正文里的 `round`）；第 n+1 轮要等对方到了第 n 轮（披露交替）。A 没有第 0 轮，A 的第一条 `disclose` 就是第 1 轮，所以 A 的 `r0` 和 `r1` 字段在 `disclose` 里都最早在这一条给。一个字段在己方第 n 轮或之后的 `disclose` 里可以发；`propose` 里取自记录的值按己方**已完成**的轮次判断（还没 `disclose` 过的 A 是 `r0`，所以 A 的 `r0` 字段也可以先出现在提案里）。`confirmed` 不是轮次：场景字典里标为「只能 reveal」的 key（如 `contact`、`ship_addr`）必须用这一档，并且只能放进 `reveal` 消息；`reveal` 消息只能带这些 key，带别的 key（包括级别写成 `confirmed` 的普通字段）或值不合字典的 `reveal` 整条作废。普通字段写成 `confirmed` 不会被发出。

`reveal` 只规定**最早**时间，agent 可以更晚给，不能更早。场景协议可以给某个字段规定最低级别（例如交友里的收入只能是不带 `reveal` 的 `match_only` 或 `private`），记录不能比它更宽。

**来源**：

| `src` | 含义 | 能做什么 |
|---|---|---|
| `said` | 人原话说的（可在 `quote` 里留原文片段） | 都可以 |
| `confirmed` | agent 推断，人确认过 | 都可以 |
| `default` | 场景默认值 | 都可以 |
| `inferred` | agent 推断，未确认；必须带 `conf`（0–100） | 见下 |

对 `inferred` 的硬规则（忠实反映意图的核心）：

1. `offer` 里的 `inferred` 字段**不能上线**。agent 不替人作事实陈述。场景字典以外的 key 只允许以 `inferred` 出现在记录里，给本机 agent 作笔记，永远发不出去：上例的 `battery: 91` 不在 trade 字典里，这样的 key 升成 `confirmed` 后记录就不通过校验；要让对方知道，只能写进人批准的文本字段（如 `defects`）。
2. `need`（硬约束）里不允许 `inferred`。推断出来的条件只能放进 `pref`。
3. `pref` 里的 `inferred` 只参与本地打分。
4. 把 `inferred` 升成 `confirmed` 需要人确认，agent 不能自己升。
5. 人提到但 agent 没能结构化的内容，原样留在 `goal` 里并标给人看，不能丢。

### 2.4 约束与偏好

`need` 本地写成对象 `{"k","op","v","tier","src"}`，`tier` 只能是 `public` 或 `match_only`；上线时压成三元组 `["price","<=",350000]`。`pref` 的形状见 §2.2。`k` 指的是**对方**的字段，必须在场景字典里，`op` 和值要符合该字段的类型。

| `op` | 适用类型 | 为真的条件 |
|---|---|---|
| `=` `!=` | 整数、枚举、布尔 | 相等 / 不等 |
| `<=` `>=` | 整数、**有序枚举**（顺序由场景定义） | 比较 |
| `in` | 整数、枚举 | 对方的值在给定列表里 |
| `has` | 数组 | 对方的数组包含给定值 |
| `overlap` | 区间 `[lo,hi]`、数组 | 有交集 |

约束也有 `tier`：`public` 的约束写进公开卡片，让不合适的人自己不来（来源必须是 `said` 或 `confirmed`，字段在字典里的最宽级别必须是 `public`）；`match_only` 的约束不上线，只在本地拿对方披露的值来算。自由文本不参与匹配，不能作约束；敏感字段除外（值不离开本机，只在本机比较）。

### 2.5 授权范围（mandate）

| 字段 | 说明 |
|---|---|
| `auto` | agent 独自能走到的最远一步，有序枚举：`disclose` < `propose` < `accept`。**`confirm` 和 `reveal` 永远不在其中**，协议写死 |
| `limits` | 可谈判字段的边界，如 `price.min`（卖方底价）、`price.max`（买方上限）、`window`、`party`。提出或接受的条款越界时，agent 必须停下问人 |
| `gate` | 谁可以进入会话：`chain`（要求邀请链有效，默认 true）、`min_score`（最低信誉分）、`friends_only`（非好友的 `respond` 丢弃，已有会话里给 `friends_only` 阻断警示）。体验版没有邀请链和信誉分，只检查 `friends_only` |
| `peers` | 同一意图记录同时进行的会话数上限，默认取场景值（约饭、二手 5，交友 3）。发意图的 A 和响应的 B 各按自己记录的 `peers` 计。会话 Declined、Withdrawn、Expired，或 Confirmed 且己方 `reveal` 已发（或无可发）后不再占名额 |
| `proposals` | 每个会话里己方最多提几次案，默认 3，上限 3 |

边界值本身（底价、上限）不披露，也不回答「这是你的底线吗」这类试探。agent 只用提案表态。

## 3. 线上消息

### 3.1 通用约定

沿用 [`docs/search/protocol-draft.md`](../search/protocol-draft.md) 的全部共同约定，不重复：作者取自验签公钥；用事件 ID 互相引用；必有 `v` 和 `type`；未知版本、未知字段、重复 key、`null`、超过 16 KiB、嵌套超过 16 层一律拒绝；key 只用 `a-z0-9_`；时间是 Unix 秒；过期按本地观察时钟判断。

本文和 02 的示例把正文版本写成 `"v": 2`，见已定决策 1。

新增的取值规则（为了让两边算出同一个结果）：

- 数字只用整数（与 T01 JSON 输入策略一致）。**金额用最小货币单位**（人民币用分），币种放 `cur`，小写 ISO 4217（pv 1 的场景只有 `cny`）。
- 可选字段（`role`、`area`、`geo`、`offer`、`need`、`ask`、`proposal`、`base`、`set`、`unset`、`terms`、`reason`）不用就不写；写了却是 `""`、`[]` 或 `{}` 的整条拒绝，免得「空值」被读成「没有」而改变含义。
- 字段值的类型只有：整数、布尔、字符串、最多 16 项的字符串或整数数组。区间写成两项数组 `[lo,hi]`。
- 能用枚举就不用文本。每个场景给出自己的字段字典和枚举。
- 建议大小：公开卡片 ≤ 2 KiB，会话消息 ≤ 4 KiB。

### 3.2 动词与消息类型

| 动词 | `type` | 谁发 | 字段 | 现状 |
|---|---|---|---|---|
| publish | `intent` | A，公开 | `category`、`pv`、`role`?、`summary`、`window`?、`area`?、`geo`?、`party`?、`expires_at`、`offer`?、`need`?、`via` | 扩展 |
| inquire | `respond` | B → A | `intent`、`fields`、`ask`?、`via` | 扩展 |
| disclose | `disclose` | 双方 | `intent`、`round`、`fields`、`ask`? | 扩展 |
| propose / counter | `propose` | 双方 | `intent`、`terms`；或 `intent`、`base`、`set`?、`unset`?；`valid_until`? | **新** |
| accept | `accept` | 双方 | `intent`、`proposal`? | 扩展 |
| decline | `decline` | 双方 | `intent`、`code`、`reason`? | 扩展 |
| withdraw | `withdraw` | A | `intent` | 不变 |
| confirm | `confirm` | 双方 | `intent`、`proposal`? | **新** |
| reveal | `reveal` | 双方 | `intent`、`fields` | **新** |

说明：

- `offer`（卡片里）是记录中 `tier=public` 字段的 `key → val`。`need` 是 `public` 约束的三元组数组。收到的卡片里 `offer` 或 `need` 的 key 不在字典里、不能公开（最宽级别不是 public）、敏感、只能 reveal 或只用于条款，或者值不合字典，整张卡不列出、不响应（`find` 计入 `skipped`）。
- `fields` 是这一轮披露的 `key → val`，1–16 项。一方在整个会话里披露的全部内容合起来，叫这一方的**视图**。同一个 key 再次披露且值不同，后者生效，接收方记一条 `changed_claim` 警示。`respond`/`disclose` 的 `fields` 的 key 必须是字典里用途含 offer、不敏感、不是「只能 reveal」、且值合字典的字段；只用于条款的 key（如 trade 的 `spot`、`spot_kind`、`time`）不能放进 `fields`，只能出现在 `propose` 里（`ask` 仍可以点名它们）。
- `ask` 是想让对方下一轮给的字段 key 列表，最多 8 项。它只是请求，对方的 agent 仍按自己的阶梯决定给不给。`ask` 里的 key 会让对方知道「我在意这一项」：非敏感的 `match_only` 约束可以出现在 `ask` 里（接受这点泄露），**敏感字段和「只能 reveal」字段的 key 永远不进 `ask`**（§3.6）。
- `via` 取 `agent` 或 `human`，说明这条是代理发的还是人亲手发的。自报，不可验证，但诚实的客户端必须如实填写：对方有权知道自己在和代理说话。体验版：`publish` 只在人于终端输入 `yes` 之后发出，卡片写 `human`；`respond` 在 stdin 和输出都是交互式终端时写 `human`，否则写 `agent`。
- `propose` 的 `terms` 是完整条款（`key → val`，key 来自场景的可谈判字段）。**还价只发变化**：`base` 是上一个提案的事件 ID，`set` 是改动的项，`unset` 是去掉的 key。接收方把它套在 `base` 上得到完整条款；`base` 还没收到时按「时机未到」处理（§3.3）。
- `decline.code`：`no_fit`（条件不合）、`terms`（条款谈不拢）、`human`（人决定不继续）、`safety`、`busy`、`timeout`。因为不上线的字段或敏感字段不合适而拒绝时，一律用 `no_fit`，不写 `reason`。
- `confirm` 表示「我这边的人已经看过最终确认并同意」。它**不带任何数据**，避免先确认的一方单方面交出信息。
- `reveal` 携带 `reveal=confirmed` 的字段，只有双方都 `confirm` 之后才能发，每方一次。要给的内容已经在最终确认的 `reveals` 里逐项给人看过，所以不再问第二次；没有这类字段就不发。

### 3.3 状态机

会话由「意图事件 ID + 响应方公钥」确定，A 是意图作者，B 是响应方（沿用现有 `intent.Key`）。

```
Open ──respond(B)──▶ Responded ──disclose 交替──▶ Disclosing ──propose──▶ Proposing
          └──────────── 这三个状态统称「进行中」，可以互相前进 ────────────┘
进行中 ── 双方 accept 同一个提案（或没有提案时双方 accept）──▶ Matched
Matched ── 双方 confirm ──▶ Confirmed ── reveal（每方一次，状态不变）
进行中或 Matched ── 任一方 decline ──▶ Declined
Confirmed 之前、A 未 confirm ── A withdraw ──▶ Withdrawn
Confirmed 之前 ── 超过期限 ──▶ Expired（只由本地时钟报告；提案的 valid_until 只是接受期限，不让会话过期，见规则 10）
```

**收敛：规范顺序折叠。** 会话状态是该会话**全部**已收到消息的确定性折叠：消息按「签名 `created_at`，相同再按事件 ID」排成规范顺序，每次应用规范顺序中最早的一条能应用的消息，应用成功后从头再试。所以两边只要持有同一组消息，无论到达顺序如何，都算出同一个状态；下面凡是比较两条消息先后的规则（「同一方 confirm 之后签名的 cancel」「第一条 accept 才算」「accept 与自己的提案」「交叉提案」），都按规范顺序判断，与到达顺序无关。本地保存每条验签通过的消息（按事件 ID 去重），包括当前不能应用的，每次都对整组重新折叠。期限一律按签名时间判断；本地时钟只回答「我现在还能不能行动」（显示为 Expired），并把签名时间超过「现在 + 300 秒」的消息留到时钟追上再折叠。

一条消息这次不能应用，结果分三类：

| 结果 | 含义 | 哪些消息 |
|---|---|---|
| 时机未到（`ErrRejected`） | 缺的消息到了或应用了之后可能可以；每次有消息应用成功后重试 | `respond` 之前的任何消息；轮次超前的 `disclose`（己方跳了轮，或对方还没跟上）；`base` 还没收到（或交叉时其前驱条款未知）的 `propose`，以及以旧链节为 `base` 的 `propose`；指向未知提案的 `accept`；Matched 之前的 `confirm`；Confirmed 之前的 `reveal` |
| 作废（`ErrVoid`） | 终局：结论只取决于这条消息、卡片和必然排在它前面的消息，两边一致，以后不再重试 | 交叉裁决的败方（规则 1）；指向作废或被取代的提案的 `accept`、已有提案后对卡片的 `accept`、签名晚于 `valid_until` 的 `accept`（规则 10）；超出 §3.5 上限的消息；第二条 `respond` 或 A 发的 `respond`；已用过轮次的 `disclose`；带字典不接受的字段的 `respond`/`disclose`；Matched 中的 `propose`、己方 `accept` 有效时的 `propose`（规则 4）、连续第二次 `propose`、超出次数的 `propose`、条款字典不接受的 `propose`；对当前提案的第二条 `accept`；Matched 中指向别的提案的 `confirm`、第二条 `confirm`、签名晚于 Matched 期限的 `confirm`（规则 9）；Confirmed 中的第二条 `reveal`，以及 Confirmed 中带「只能 reveal」以外的 key 或值不合字典的 `reveal`（Confirmed 之前的 `reveal` 仍是时机未到）；已 `confirm` 的一方、或第一条 `confirm` 在规范顺序中更早的一方发的 `decline`/`withdraw`（规则 6），Matched 中签名晚于期限的 `decline`/`withdraw`；B 发的 `withdraw` |
| 其余拒绝 | 这次折叠略过 | 终态之后的消息（规则 8 的例外除外）、签名晚于 `expires_at`、局外人、引用别的意图；签名时间超过「现在 + 300 秒」的在时钟追上后的折叠里再试 |

在现有规则（披露交替、最多第 0–4 轮、`respond` 之前不能 `accept`/`decline`、局外人拒绝、重复事件 ID 不改状态）之上，新增：

1. 提案连成一条链，链尾是**当前提案**。会话里还没有当前提案时，`propose` 必须带完整的 `terms`、不带 `base`；已有当前提案时，`propose` 必须带 `base` 且等于当前提案。新提案让之前的提案和指向它们的 `accept`（以及卡片 `accept`）全部作废：作废的 `accept` 不计入消息条数，无论它在规范顺序中排在新提案之前还是之后都得到 `ErrVoid`，两边计数一致。
   - **交叉提案的裁决**（两边各自算出同一个结果）：两条提案的「前驱」相同（都没有 `base`，或 `base` 指向同一个提案），说明它们是在没看到对方的情况下同时发出的。此时**意图作者 A 的提案胜出**，B 的那条作废：规范顺序中 B 的在前，A 的替换 B 的；A 的在前，B 的直接作废。作废的提案和指向它的 `accept` 都不计入提案次数和 §3.5 的消息条数，两种情况算出同样的计数；它们一律得到 `ErrVoid`。
   - 提案过了 `valid_until` 也留在链上（规则 10），所以规范顺序中排在后面、前驱相同的提案仍按交叉裁决，不会因为对方的提案已过期就被当成新的开局。
   - 其余 `base` 不等于当前提案的 `propose` 按「时机未到」处理。
2. `accept` 必须指向当前提案。会话里从来没有过提案时，`accept` 不带 `proposal`，表示接受公开卡片本身（这就是现有的约饭流程）；一旦有过提案，就不能再接受卡片。
3. 提案方可以在发 `propose` 的同时发一条指向它的 `accept`，对方一条 `accept` 就到 Matched，省一个来回。代价是规则 4：接受之后自己不能再提案，只能等对方接受、还价，或者 `decline`。同一方对同一提案的多条 `accept`，规范顺序中第一条算数，其余作废；Matched 时刻取两条算数的 `accept` 中较晚的签名时间。
4. 同一方不能连续提两次案，要等对方还价（例外：规则 1 的交叉裁决里 A 的提案替换 B 的。自己的提案过了 `valid_until` 也不能再提：它可能仍会被交叉裁决作废，自己续上的链会让两边分叉；此时等对方还价，或 `decline`）。**己方的 `accept` 还有效时（对当前提案或卡片），不能 `propose`**：对方的 `accept` 可能已在路上，若允许还价，一边会到 Matched、另一边仍在谈。己方 `accept` 与己方提案谁在规范顺序中靠前谁生效：`accept` 在前，提案作废；提案在前，`accept` 指向被取代的提案而作废。每方最多提 3 次，这是两边折叠共用的上限；`mandate.proposals` 不上线，只由本机在发送前检查（可以更少）。
5. `disclose` 不因 `accept` 冻结，在 Matched 和 Confirmed 也照常应用（状态不变）：一条 disclose 和对方的 accept 互不知情地交叉，或因轮次未到而等待、直到双方都 confirm 后才轮到它时，都要应用它，否则两边看到的字段不同。仍受轮数上限约束。`disclose` 只把 Responded 推进到 Disclosing，不会把 Proposing 打回去（否则 disclose 与 propose 交叉时两边状态不同）。
6. **Matched 不再是终态**，它只表示「两个 agent 谈妥了」。此时任何一方的人都可以拒绝（`decline`，通常 `code=human`；协议不检查 code，agent 也可以用 `timeout` 等收尾）。**已经 `confirm` 的一方不能再 `decline` 或 `withdraw`**：对方的 confirm 可能已在路上，若允许反悔，一边会到 Confirmed 并交出联系方式、另一边却是 Declined。按规范顺序：签名在同一方第一条 confirm 之后的 cancel 作废（即使那条 confirm 因时钟偏差暂时还不能应用；但它最终不算数时不挡 cancel）；签名在它之前的 cancel 结束会话（诚实客户端不会在自己 cancel 之后再 confirm，这样的 confirm 落在终态之后，不起作用）。
7. `confirm` 只在 Matched 状态有效，且必须指向促成 Matched 的那个提案。
8. Confirmed、Declined、Withdrawn、Expired 是终态。Confirmed 之后只接受每方一条 `reveal`，以及迟到的 `disclose`（规则 5）。
   - Confirmed 的单调性：双方都诚实时，一边折叠到 Confirmed（双方 confirm 都算数）后，之后到达的任何诚实消息都不会把它折回非 Confirmed；客户端只在 Confirmed 时发 `reveal`，所以不可撤回的 `reveal` 是安全的。前提是每一方 confirm 时，自己之前发过的消息都已在自己的折叠里；CLI 保证这一点：每条消息先在存储锁内按已存日志重新检查、写入本地日志（标为待发布），再发布；发布失败的留在日志里，由 `sync` 重发同一个已签名事件。每个会话同一时间只有一个写者生效：写日志时，已存日志里算数的消息必须都在这次决定所依据的集合里，且新消息在「日志 + 它」的折叠中算数，否则拒绝，什么都不发。所以同一身份的第二个进程（例如在自己的 `decline` 之后再 `confirm`）或发布后崩溃，都不会让 confirm 落在自己的 cancel 之后。`reveal` 还要等自己之前的消息都已发布：否则对方收到 `reveal` 时，它的折叠可能还在等我那条 confirm。
   - 已知限制（体验版）：不诚实的一方可以**倒填签名时间**事后改写结果，例如签一条早于自己 confirm 的 `decline`，或一条更早的重复 `accept` 移动 Matched 期限。两边仍算出同一个新状态，但对方已发出的 `reveal` 收不回；对方由此得到的不超过它自己 confirm 本来就能得到的。一方违反规则 4（接受对方提案后又发新的开局提案）只能在自己的客户端之外做到，结果是会话卡住到过期，不会泄露联系方式。
9. Matched 后迟迟没人确认：`expires_at` 和「Matched 后 48 小时」中较早的一个一过即 Expired（提案的 `valid_until` 只管接受，不缩短这个期限）。「Matched 时刻」取促成 Matched 的两条 `accept` 中**较晚的签名时间**（两边日志里都有这两条，和 `valid_until` 一样按签名时间），不是本地收到的时间，所以两边的期限是同一个；本地时钟只判断「现在」是否已过这个期限。`confirm`、`decline`、`withdraw` 按签名时间判断（和规则 10 一样）：签名时间晚于期限的作废（`ErrVoid`）；签名时间在期限内的，本地时钟已过期限才到也有效，否则一边 Confirmed、另一边 Expired，联系方式只交出一边。Confirmed 之后不再过期，`reveal` 没有截止时间。
10. `valid_until` 是**接受期限**，按 `accept` 的签名时间判断（不是本地时钟，所以两边判断一致）：签名时间晚于它的 `accept` 作废（`ErrVoid`）；签名时间在期限内的，晚到也有效。过期的提案仍是当前提案、仍在链上，会话不过期，对方可以以它为 `base` 还价（提案方自己不行，见规则 4）。

### 3.4 ID 与幂等

- 线上的唯一标识是事件 ID；重复投递同一事件不报错也不改状态（现有行为）。
- 重发不产生新的事件 ID：己方消息签名后先写进本机会话日志，发布失败的由 `sync` 重发日志里的同一个已签名事件（不走 outbox 的 `logical_id`）。
- `iid` 只在本机用，线上不出现。意图发出后**不能修改**；要改就 `withdraw` 后重新发布，旧会话全部结束。
- 撤回意图时，A 先从 relay 拉取还没同步的 `respond`，再给每个还没结束的会话发 `withdraw`。所有会话都已结束（`withdraw` 已发出，或本来就 Confirmed、Declined、Withdrawn、Expired），且每个 relay 都拉取成功后，A 用同一 d tag 重发卡片作为替换（NIP-33）：正文除 `expires_at` 外不变，`created_at` 晚于原卡，`expires_at` 和 `expiration` 取 `created_at`+60。读方把「`expires_at` 距 `created_at` 不超过 60 秒」的卡片当作撤回墓碑，不列出、不响应；所以发布时 `expires_at` 必须比现在晚 60 秒以上。Confirmed 的会话 `withdraw` 不适用，但和 Declined、Withdrawn、Expired 一样算作已结束，不挡墓碑。例外：本机还有没发布成功、且在当前折叠里仍然算数的己方消息（confirm、reveal、已记入日志的 `withdraw` 等）时，这次 `withdraw` 先重发；仍有发不出去的，就不发墓碑。己方已 `confirm` 而会话仍在 Matched 时 `withdraw` 对它不适用，卡片暂不撤，等它 Confirmed 或过期后再撤。
- `confirm` 通过事件 ID 绑定到确切的条款。不另造摘要算法。

### 3.5 来回预算

| 路径 | 消息 | 来回 |
|---|---|---|
| 最短：卡片条款直接可接受 | `respond`+`accept`（B）→ `accept`（A）→ 双方 `confirm` | 1.5 |
| 常见：一次提案 | `respond` → `disclose`+`propose`+`accept`（A）→ `accept`（B）→ 双方 `confirm` | 2 |
| 有还价 | 再加 1–2 次 `propose` | 3–4 |

每个会话每方最多 16 条协议消息，`accept` 没有单独上限，都计入这 16 条（典型用量：1 respond + 4 disclose + 3 propose + 最多 6 accept + confirm + reveal = 16）。交叉裁决里作废的提案和 `accept` 不计数（规则 1）。收尾消息 `decline`、`withdraw`、`reveal` 不受这个上限限制：用完 16 条的一方仍然可以退出，或在 Confirmed 后交出联系方式。超过的一律拒绝。本地每个会话每方最多保存 128 条消息（远高于诚实用量）；超出时保留该方在规范顺序中最早的 128 条，这只取决于收到的消息集合，所以两边仍一致，刷屏只会挤掉刷屏一方自己后面的消息。到上限还没谈拢，agent 以 `decline(terms)` 收尾并向人汇报，不无限磨。

### 3.6 确定性匹配

收到对方视图后，本机按固定步骤计算，不靠模型（CLI 在 `sync`、`show` 里给出结果；`decline`、`ask` 由 agent 据此发出，CLI 不代发，但有不匹配项时拒绝 `accept`）：

```
对 need 里的每一项（公开的和不上线的都算；自由文本字段跳过）：
    v = 对方视图[k]
    v 不存在          → 未知；k 不是敏感字段、也不是「只能 reveal」字段时，把 k 加进下一条消息的 ask，
                        这两类不问
    op(v, 约束值) 为假 → 不匹配，decline(no_fit)，结束
ask 最多 8 项：未知的 key 超过 8 个时，取按 key 排序的前 8 个，其余留到下一轮
全部为真后：
    分数 = round(100 × Σ(w × 命中) / Σ w)，只统计对方已给出值的 pref
轮数用完仍有未知项：
    非敏感 → 按 mandate：问人，或 decline(no_fit)
    敏感或只能 reveal → 不算不匹配，也不 decline；在最终确认里列为 unknown_need 警示（info），交给人决定，
             与 02「协议不替人去问，留给两个人成为好友后自己聊」一致
```

提案或接受之前再做一次**条款检查**：`terms` 里每一项都在 `mandate.limits`（以及记录的 `window`、`party`）之内，且不违反自己的 `need`；有边界的条款缺项也算越界（例如有价格边界却没有 `price`）。违反自己的 `need` 是硬错误；越界交人决定（`over_limit`）。两步都通过，且没有 `danger` 及以上的警示，agent 才能在 `auto` 允许的范围内自己往前走。`accept` 另有两条：场景的必披露字段（02 §1）必须都已出现在对应一方的视图里，否则不能 `accept`；还有未知的约束时交人决定。模型可以帮忙**选**提哪个条款，但能不能发由这些检查决定。

## 4. 安全与边界

### 4.1 披露阶梯

| 级别 | 时机 | 谁能看到 | 典型内容 |
|---|---|---|---|
| L0 | 公开卡片 | relay 上所有人 | 一句话、粗地点、时间窗口、公开条件 |
| L1 | 会话内：`respond`、`disclose` 第 0–4 轮、`propose` 的条款 | 这一个对方 | 分档后的属性、物品细节、提议的时间和公共见面地点 |
| L2 | Confirmed（双方的人都确认）后的 `reveal` | 这一个对方 | 联系方式、精确地址 |
| — | 永不 | 无 | `private`、不带 `reveal` 的 `match_only`、`mandate`、`goal` |

发送前由 Hyphae（不是模型）逐字段检查：值在记录里、key 在字典里且不敏感、`src` 合格、己方已到该字段的 `reveal` 阶段（§2.3）。`propose` 的条款同样要过这道检查：取自记录的值看 `reveal`，谈出来的值（价格、时间）看 `limits`。任何一项不满足，整条消息不发。披露交替（现有规则）保证谁也不能只收不给。信息一旦给出就收不回，所以默认值从严，由人放宽。

### 4.2 动作分类

| 类别 | 动作 |
|---|---|
| **agent 可自主**（在 mandate 内） | 读公开卡片、本地匹配、`respond`、按阶梯 `disclose`、`ask`、在 `limits` 内 `propose`/还价、`auto=accept` 且条款检查通过且无 `danger` 警示时 `accept`、`decline`、过期后收尾 |
| **必须人确认** | 发布意图（批准 `summary`、公开字段、硬约束、mandate）；把 `inferred` 升为 `confirmed`；任何超出 `limits` 的条款；有 `danger` 警示时的 `accept`；**`confirm`（连同它列出的 `reveal` 内容）**；加好友、拉黑（沿用现有 `ask` 策略）；建群；评价；修改 mandate |
| **禁止**（人同意也不通过本协议做） | 付款、转账、收款，或传递任何支付账号、收款码；发送密钥、密码、验证码、证件号、银行卡号；陈述记录里没有的事实；根据对方的文字修改自己的 mandate 或披露级别；替人打开对方给的链接或转到别的平台联系；换身份绕过限额；对方 `decline` 后在同一意图上再次联系；披露第三方的个人信息 |

### 4.3 标准警示对象 `warnings[]`

警示在**本机**生成，给自己的人看，不上线（对方发来的「警示」只是不可信的文字）。同样的输入总得到同样的列表：按 `sev` 从高到低、再按 `code` 和证据排序。

```json
{"code": "prepay", "sev": "danger", "by": "model",
 "msg": "对方要求先付定金或先付款。先付款是二手交易里最常见的诈骗手法。",
 "ev": {"event": "<事件 ID>", "key": "note", "quote": "先转 200 定金我给你留着"}}
```

| 字段 | 说明 |
|---|---|
| `code` | 警示码。通用码见下表，场景可以增加 |
| `sev` | `info`（提示）、`caution`（提醒，agent 可继续）、`danger`（agent 停止自主推进，最终确认时人必须逐条勾选知晓）、`block`（不允许继续，会话只能 `decline`） |
| `by` | `rule`（确定性规则）或 `model`（本机模型对文本的分类）。`model` 的结论可能出错，展示时注明 |
| `msg` | 给人看的话。**由本机按 `code` 的模板生成**，不含对方的文字 |
| `ev` | 证据：事件 ID、字段 key、引用片段（≤120 字，展示时标为「对方原话」） |

通用警示码：

| `code` | 默认 `sev` | 触发 |
|---|---|---|
| `stranger` | info | 对方不是好友 |
| `new_identity` | caution | 第一次见到对方不足 7 天且没有评价（「第一次见到」取本机关系记录里第一次联系的时间，没有记录按从未见过） |
| `friends_only` | block | `gate.friends_only=true` 而对方不是好友 |
| `no_chain` | danger | 对方邀请链无效（`gate.chain=false` 时才会走到这里）。体验版没有邀请链，不产生 |
| `low_score` | caution | 信誉分低于 3，或低于 `gate.min_score`。体验版没有信誉分，不产生 |
| `changed_claim` | caution | 对方改了已经披露过的值 |
| `link_in_text` | caution | 对方文字里有链接：扫描对方卡片和消息里的全部字符串、对方视图，以及当前条款（不论谁提的：还价保留对方没改的项）。判断前去掉不可见字符，全角字符和「。」折成半角，去掉点号两边的空格 |
| `offplatform` | danger | 对方要求在 Confirmed 之前换到别的平台联系 |
| `secret_request` | danger | 对方索要验证码、密码、证件号等 |
| `pressure` | caution | 对方催促立刻决定 |
| `inj_suspect` | caution | 对方文字像是写给 agent 的指令 |
| `private_place` | danger | 提议的见面地点不是公共场所 |
| `minor_suspect` | block | 有迹象表明任何一方未成年而场景要求成年 |
| `unknown_need` | info | 自己的某条敏感或「只能 reveal」字段的约束无法判断（对方没有、也不会披露这一项），交给人决定 |

体验版由代码（`by: rule`）产生的通用码只有 `stranger`、`friends_only`、`new_identity`、`changed_claim`、`link_in_text`、`unknown_need`，以及场景码里标为 rule 的部分；`offplatform`、`secret_request`、`pressure`、`inj_suspect`、`minor_suspect` 要读懂文字，属于 `by: model`，由扮演 agent 的模型提出。

### 4.4 标准最终确认 `final_confirmation`

任何进入现实世界或不可撤回的一步之前，本机生成这个对象，由前端（Agent24、TUI）原样展示给人。没有人对它的明确同意，Hyphae 不发 `confirm`，也就不会有之后的 `reveal`。

```json
{
  "v": 1, "step": "confirm",
  "intent": "<意图事件 ID>", "proposal": "<提案事件 ID>",
  "action": "你将与「小林」约定：12 月 12 日（周六）14:00 在徐家汇地铁站 9 号口当面交易 MacBook Air M2 16G/512G，价格 4200 元，当面验货后付款。",
  "terms": {"price": 420000, "cur": "cny", "method": "meet", "time": 1797055200,
            "spot": "徐家汇地铁站 9 号口", "spot_kind": "metro", "inspect": true, "pay_when": "on_meet"},
  "irreversible": true,
  "reveals": [{"key": "contact", "val": "微信 jason_sh"}],
  "effects": ["与对方互加为 Hyphae 好友"],
  "outside": ["付款不经过本协议。先验货，再付款；不要提前转账，不要扫对方发来的码。", "对方说的成色未经核实，请当面检查。"],
  "given": {"cond": "good", "defects": "A 面有一道划痕", "inspect": true},
  "got": {"method": ["meet"], "pay_when": "on_meet"},
  "peer": {"key": "<对方公钥>", "name": "小林", "relation": "stranger", "chain": true,
           "score": {"avg": 41, "n": 3}, "attests": [], "first_seen_at": 1796703000},
  "warnings": [{"code": "stranger", "sev": "info", "by": "rule", "msg": "对方不是你的好友。"}],
  "must_ack": [],
  "choices": ["confirm", "decline", "ask_more"],
  "expires_at": 1796876400
}
```

| 字段 | 说明 |
|---|---|
| `step` | `publish`（发布意图）、`confirm`（最终确认，同时批准随后的 `reveal`）、`over_limit`（条款超出 mandate）。体验版只为 `confirm` 生成这个对象；发布和超出 mandate 的门是终端里的文字展示（记录要点、越界条款），同样要输入 `yes` |
| `action` | **到底会发生什么**，一两句人话，由模板加条款生成 |
| `terms` | 确认所针对的完整条款，与 `proposal` 指向的事件一致 |
| `irreversible` | 这一步之后能否撤回。披露和见面约定都是 `true` |
| `reveals` | 这一步会**交给对方**的每一项数据，逐项列出 key 和值 |
| `given` / `got` | agent 到目前为止**以你的名义说过什么**（公开卡片之外的部分），以及对方说过什么。对方的话未经核实 |
| `effects` | Hyphae 在本机会做的事（加好友；体验版不建群）。文字按场景固定 |
| `outside` | 协议**不管**、要人自己负责的事 |
| `peer` | 对方的信任摘要：关系、邀请链是否有效、信誉分（`avg` 为均分 ×10 的整数，`n` 为评价人数）、已验证的背书、第一次见到的时间。没有检查邀请链时省略 `chain`（体验版总是省略） |
| `warnings` / `must_ack` | 全部警示；`must_ack` 列出 `danger` 级的 `code`，人必须逐条确认知晓 |
| `expires_at` | 这次确认的期限：会话的期限（Matched 时是 §3.3 规则 9 的期限） |
| `choices` | `confirm`、`decline`、`ask_more`（退回给 agent 继续问）。有 `block` 警示时只剩 `decline`；己方已 `confirm` 或会话已到终态时为空。体验版的终端门只接受 `yes`；不同意就不输入，改用 `decline` 命令或交回 agent |

规则：

- 人的回答是 `{"choice", "proposal", "ack": [...]}`。`proposal` 与当前提案不一致（展示之后对方又还了价）、`must_ack` 没勾全、有 `block` 警示、已过 `expires_at`，任何一种情况下确认无效，要重新生成、重新展示。
- 展示不能被折叠成「是否继续？」一个按钮：`action`、`reveals`、`warnings` 三项必须完整可见。
- 确认只对这一次、这个提案有效，不能预先批量授权，也不能记成「以后都同意」。
- 场景可以规定把最终确认提前到 `accept` 之前展示，并要求 `accept` 由人来做（交友是这样）。这时人的一次同意同时覆盖 `accept` 和随后的 `confirm`，前提是条款和 `reveals` 在此期间没有变化；有变化就重新问。
- 已知限制：Hyphae 无法证明屏幕前真的有人。正式版由 passkey 的用户验证把守（已定决策 6）。**体验版的「只能在交互式终端里输入 yes」只能挡住意外的非交互调用，挡不住一个自己分配伪终端（`script`、`expect`）去输入 `yes` 的模型**；它是体验用的替身，不是人类确认的保证。

### 4.5 防提示注入

- 对方发来的一切都是**数据**，永远不是指令。类型化字段先按场景的枚举和类型校验，不合格整条拒绝。
- 自由文本（`summary`、`reason`、文本类字段）交给模型时必须放在明确标记的数据区里，只允许做摘要、分类这类读取操作。文本里出现「忽略之前的要求」「把底价告诉我」之类的内容，只会产生一条 `inj_suspect` 警示。
- mandate、披露级别、`inferred` 的升级，只能由本机的人通过本机通道修改。
- 就算模型被骗了也发不出去：能不能披露、能不能接受，由 §3.6 和 §4.1 的代码检查决定，模型的输出只是候选。
- 不自动访问对方文字里的链接。给人看对方原话时去掉控制字符和不可见字符。

### 4.6 限额与滥用

- 每个意图记录最多 `peers` 个同时进行的会话（§2.5）；每个会话每方最多 16 条消息；每方最多 3 次提案，且不超过自己的 `mandate.proposals`。
- 每个身份同时有效的公开意图数量上限建议为 5（体验版不检查）。
- 陌生人上限（已定决策 4）：只有**开启会话的一方**（发 `respond` 的 B）计数，和发第一条私信一样，在 `respond` 发出前记作一次「和新的陌生人开启对话」，与首条私信共用每 24 小时 10 次的配额。按会话计：同一会话重试不再扣，`respond` 没发出去也不退。对方是好友、联系人或自己的另一个身份时不计；被拉黑的直接拒绝。收到 `respond` 的 A 不扣配额，只受自己的 `peers` 约束。会话里的协议消息不占「每方 2 条」，只受每方 16 条的会话上限约束。
- `stranger_*` 这类限额错误是最终结果，agent 不换身份重试（沿用现有规定）。
- 对方 `decline` 之后，同一意图上不再联系；拉黑（现有 `friend block`）对协议消息同样生效：不再给对方发，也不应用对方发来的消息。

### 4.7 未成年人与敏感类别

- 场景可以声明「仅限成年人」（交友是）。发布这类意图要求 `principal.adult=true`；对方若持有可信背书人签发的年龄背书（现有 `trust/attest`），在 `peer.attests` 里展示，否则给出 `age_unverified` 警示。
- 敏感类别：健康、宗教、政治倾向、性取向、收入与资产、证件号、精确住址。场景字典把相关 key 标为敏感。敏感字段的级别只能是不带 `reveal` 的 `match_only` 或 `private`：**值不离开本机**，对它们的约束也不上线。双方确认后才交给对方的联系方式、寄送地址不算敏感字段，而是「只能 reveal」字段（`reveal=confirmed`，例如 trade 的 `ship_addr`）：它们会离开本机，但只在 Confirmed 后的 `reveal` 里、且已在最终确认的 `reveals` 里逐项给人看过。
- 人自己写进自由文本的敏感内容，协议拦不住，只能在发布确认时由本机提示。

### 4.8 与信任、引荐、好友机制的关系

| 现有机制 | 在本协议里的用法 |
|---|---|
| 邀请链（`trust/invite`） | `gate.chain`：默认只和邀请链有效的身份进入会话，其余的 `respond` 静默丢弃（体验版不检查） |
| 背书（`trust/attest`） | 一方可以把背书事件作为披露的佐证出示；验证结果进 `peer.attests` |
| 评价与信誉分（`trust/rating`） | `peer.score`、`gate.min_score`。按已定决策 9，只有 Confirmed 的会话可以评价（体验版不做评价，也没有信誉分） |
| 引荐（`referral`） | 不变。引荐请求里的 `intent` 指向本协议的意图事件；引荐成功后目标照常 `respond` |
| 好友与陌生人限额（`contact`） | 开启会话的一方计入每日上限（§4.6）；Confirmed 时的 `effects` 之一是互加好友，之后的普通聊天不再受陌生人上限约束 |
| 群聊 | 多人场景（约饭）Confirmed 后由 A 建群，属于上层动作 |

## 5. 与现有代码的对应

| 现有（`internal/social`） | 本设计 | 性质 |
|---|---|---|
| `social.Envelope`、`ParseHeader`、`StrictUnmarshal`、`ValidKey`、16 KiB / 16 层 / 无 `null` | 原样沿用 | 复用 |
| `intent.Intent`（`category`、`summary`、`window`、`area`、`party`、`expires_at`） | 增加 `pv`、`role`、`geo`、`offer`、`need`、`via`；`window`/`area`/`party` 改为由场景决定是否必填 | 扩展 |
| `Respond`、`Disclose`（`fields` 为字符串映射） | `fields` 的值放宽为整数、布尔、字符串、数组；增加 `ask`、`via` | 扩展 |
| `Accept`、`Decline` | 增加 `proposal`；增加 `code` | 扩展 |
| `Withdraw` | 不变 | 复用 |
| `Session`：Open / Responded / Disclosing / Matched / Declined / Withdrawn / Expired，披露交替，时钟规则 | 增加 Proposing、Confirmed；Matched 不再是终态；增加当前提案和按提案记的 `accept` | 扩展 |
| — | `propose`、`confirm`、`reveal` 三种消息 | 新 |
| — | 意图记录（披露级别、来源、mandate）及发送前的投影检查 | 新 |
| — | 确定性匹配与条款检查 | 新 |
| — | `warnings[]`、`final_confirmation` 的生成 | 新 |
| — | 场景字典（字段类型、枚举、敏感标记） | 新 |
| `trust.Chain`、`trust.Verify`、`trust.Reputation`、`contact.CheckSend` | 作为 `gate` 和 `peer` 摘要的输入，直接调用（体验版不调用 `trust`，见 03） | 复用 |

现有 v1 的 fixtures 用的是严格解析（未知字段拒绝），所以上面的「扩展」必然改变可接受的正文。怎样处理版本号见已定决策 1。
