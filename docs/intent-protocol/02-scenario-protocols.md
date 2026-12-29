# 02 · 场景协议

状态：**设计提案，未冻结**。先读 [01 意图元数据](01-intent-metadata.md)。场景协议不增加消息类型、不改状态机，只规定「这个场景里有哪些字段、取什么值、哪些要警示、哪一步要人确认」。

示例里事件 ID 写成 `<I1>`、`<P1>` 这样的占位符，公钥写成 `<A>`、`<B>`。时间是 Unix 秒，注释里给出北京时间。

## 1. 场景档案怎么写

一个场景 = `category` + `pv`（场景版本）+ 下面七项：

| 项 | 内容 |
|---|---|
| 角色 | `role` 的取值，或「对称」 |
| 字段字典 | 每个 key 的类型、枚举、用途（`offer` 披露用 / `terms` 可谈判）、**最宽级别**（记录不能比它更宽）、默认级别 |
| 必填 | 发布前记录里必须有、且来源为 `said`/`confirmed`/`default` 的字段（`window`、`area`、`party` 会公开，来源只能是 `said`/`confirmed`，见 01 §2.2；必披露字段也不能是 `default`） |
| 必披露 | `accept` 之前必须已经给对方的字段（防止隐瞒）。由准备 `accept` 的一方的客户端检查对应一方的视图，缺了就不发 `accept` |
| 敏感字段 | 只能是不带 `reveal` 的 `match_only` 或 `private` 的 key |
| 场景警示 | 在通用警示码之外增加的 `code` |
| 确认点 | `confirm` 在这个场景里意味着什么、`effects`、`outside`、默认的 `mandate.auto` |

场景只能在基础层之上**收紧**：不能让 `confirm` 变成自动，不能加支付字段，不能放宽敏感字段的级别，不能提高轮数和消息上限。字典是封闭的：会话里 `respond`/`disclose` 的字段和 `propose` 的条款，字典以外的 key 或不合字典的值一律作废；本机记录里字典以外的 key 只能以 `inferred` 出现，永远不上线（01 §2.3）。

## 2. 约饭 `meal` / `pv` 1

和现有的约饭设计一致：A 公开发意图，B 响应，分轮披露，双方同意后进同一个群。对称场景，不分角色。`party` 是**包含发起人在内**的总人数。

### 字段字典

| key | 类型 | 用途 | 最宽 / 默认 |
|---|---|---|---|
| `cuisine` | 数组：`hotpot` `bbq` `sichuan` `cantonese` `japanese` `western` `noodle` `vegetarian` `other` | offer、terms | public / public |
| `budget` | `[lo,hi]`，人均，分 | offer；terms 里是单个上限 | public / public |
| `split` | `aa` `host`（发起人请）`guest`（响应方请） | offer、terms | public / public |
| `diet` | 数组：`no_spicy` `vegetarian` `vegan` `halal` `no_pork` `no_alcohol` `allergy` | offer；terms 里表示「安排会照顾到这些」 | `r0` / `r0`。可能透露宗教或健康，**不能公开** |
| `free` | `[from,to]`，窗口内实际有空的时间 | offer | `r0` / `r0` |
| `time` | 整数，开始时间 | terms | — |
| `venue` | 文本 ≤64，店名加大致位置 | terms | — |
| `venue_kind` | `restaurant` `mall` `cafe` `canteen` `home` | terms | — |
| `party` | 整数 1–20，最终人数 | terms | — |
| `cur` | `cny`（pv 1 只有人民币） | offer、terms | public / public |

必填：`summary`、`window`、`area`、`party`。必披露：无。敏感字段：过敏的具体内容不进协议（`allergy` 只是一个标记，细节由人到场自己说）。

### 场景警示

| `code` | `sev` | 触发（判定方式） |
|---|---|---|
| `late_night` | caution | `time` 按本机时区在 21:30 之后，或在 05:00 之前（算作同一个深夜）（rule） |
| `private_place` | danger | `venue_kind=home`（rule；通用码） |
| `cost_shift` | caution | 条款（不论谁提的）的 `split` 是由你付钱的一方（你是 A 时为 `host`，B 时为 `guest`），而你自己 `offer` 里的 `split` 不是这个值；或条款的 `budget` 超过你的上限（`mandate.limits.budget.max`，没有就取你 `offer` 里 `budget` 的上端）（rule） |
| `first_meet` | info | 你和对方没有见过面的记录（rule） |

### 确认点

`confirm` = 「我同意按这个时间地点去吃这顿饭」。`effects`：与对方互加好友；A 建群，把已确认的人拉进去。`outside`：订位、结账由人自己处理。默认 `mandate.auto = accept`。体验版不建群，`effects` 只有互加好友。

多人时，A 和每个响应方各有一个会话。A 的 agent 给所有人提**同样的条款**；已确认人数达到 `party.min` 后建群，达到 `party.max` 后对其余会话 `decline(busy)`。

### 完整示例

人 A 说：「周六晚上想在徐汇找两三个人吃火锅，人均 150 以内，AA，别太晚。」

A 的记录（节选）。「别太晚」被 agent 理解成 21:00 前结束，这是推断；发布确认时人点了确认，才写进 `window`：

```json
{"v":1,"iid":"3b…","category":"meal","pv":1,
 "summary":"周六晚徐汇火锅，找 2–3 人，人均 150 内，AA",
 "window":{"from":1797069600,"to":1797080400},"area":"上海·徐汇","geo":"wtw3e",
 "party":{"min":3,"max":4},"expires_at":1797066000,
 "prov":{"window":"confirmed","area":"said","party":"said"},
 "offer":{"cuisine":{"val":["hotpot"],"tier":"public","src":"said"},
          "budget":{"val":[0,15000],"tier":"public","src":"said"},
          "cur":{"val":"cny","tier":"public","src":"default"},
          "split":{"val":"aa","tier":"public","src":"said"}},
 "need":[],"pref":[],
 "mandate":{"auto":"accept","limits":{"budget":{"max":15000},"window":{"from":1797069600,"to":1797080400}},
            "gate":{"chain":true},"peers":5,"proposals":3}}
```

人 B 之前对自己的 agent 说过：「周末想找人吃饭，我不吃辣，徐汇静安都行。」

```json
// ① A 公开（周六 18:00–21:00）
{"v":2,"type":"intent","category":"meal","pv":1,"summary":"周六晚徐汇火锅，找 2–3 人，人均 150 内，AA",
 "window":{"from":1797069600,"to":1797080400},"area":"上海·徐汇","geo":"wtw3e","party":{"min":3,"max":4},
 "expires_at":1797066000,"offer":{"cuisine":["hotpot"],"budget":[0,15000],"cur":"cny","split":"aa"},"via":"agent"}

// ② B → A
{"v":2,"type":"respond","intent":"<I1>","fields":{"diet":["no_spicy"],"free":[1797069600,1797080400]},"via":"agent"}

// ③ A → B：提案，并同时接受自己的提案（18:30，鸳鸯锅照顾不吃辣）
{"v":2,"type":"propose","intent":"<I1>","terms":{"time":1797071400,"venue":"汇金广场 5 楼·山城火锅",
 "venue_kind":"mall","cuisine":["hotpot"],"diet":["no_spicy"],"budget":15000,"cur":"cny","split":"aa","party":3}}
{"v":2,"type":"accept","intent":"<I1>","proposal":"<P1>"}

// ④ B → A：条款在 B 的 mandate 之内，无警示 → Matched
{"v":2,"type":"accept","intent":"<I1>","proposal":"<P1>"}
```

两边各自展示最终确认。A 看到的：

```json
{"v":1,"step":"confirm","intent":"<I1>","proposal":"<P1>",
 "action":"你将与「阿杰」约定：12 月 12 日（周六）18:30 在「汇金广场 5 楼·山城火锅」吃火锅，共 3 人，人均不超过 150 元，AA。",
 "terms":{"time":1797071400,"venue":"汇金广场 5 楼·山城火锅","venue_kind":"mall","cuisine":["hotpot"],"diet":["no_spicy"],
          "budget":15000,"cur":"cny","split":"aa","party":3},
 "irreversible":true,"reveals":[],"given":{},"got":{"diet":["no_spicy"],"free":[1797069600,1797080400]},
 "effects":["与对方互加为 Hyphae 好友"],
 "outside":["订位和结账请自己处理。"],
 "peer":{"key":"<B>","name":"阿杰","relation":"stranger","chain":true,"score":{"avg":44,"n":6},"attests":[],"first_seen_at":1796710000},
 "warnings":[{"code":"stranger","sev":"info","by":"rule","msg":"对方不是你的好友。"},
             {"code":"first_meet","sev":"info","by":"rule","msg":"本机没有你们见过面的记录。"}],
 "must_ack":[],"choices":["confirm","decline","ask_more"],"expires_at":1797066000}
```

B 看到的结构相同，不同之处：`action` 里的对方是「Jason」；`given` 是 `{"diet":["no_spicy"],"free":[…]}`（agent 替他说过他不吃辣）；`got` 是 A 的卡片 `offer`；`peer` 是 A 的信任摘要。两人都选 `confirm` 后，各发一条：

```json
{"v":2,"type":"confirm","intent":"<I1>","proposal":"<P1>"}
```

## 3. 二手交易 `trade` / `pv` 1

角色：`sell`、`buy`。两种角色都可以发意图（出物 / 求购），对方以相反角色响应。

**第一版不含支付。** 协议里没有付款动词，没有任何能放账号、收款码、链接的字段；`pay_when` 只描述两个人自己**什么时候**付，取值只有 `on_meet`（当面验货后付）和 `on_delivery`（货到付款），没有「先付」这个选项。钱怎么付、付没付，协议不知道也不管。引荐积分与货款无关，不能用来抵价。

### 字段字典

| key | 类型 | 用途 | 最宽 / 默认 |
|---|---|---|---|
| `item` | 文本 ≤120 | offer | public / public |
| `cat` | `phone` `laptop` `tablet` `camera` `appliance` `furniture` `book` `clothing` `bike` `other` | offer | public / public |
| `price` | 整数，分；配 `cur` | offer（标价）、terms（成交价） | public / public |
| `nego` | 布尔，是否可议价 | offer | public / public |
| `method` | 数组：`meet` `ship` | offer；terms 里是单个值 | public / public |
| `cond` | 有序枚举：`new` > `like_new` > `good` > `fair` > `parts` | offer | public / `r0` |
| `defects` | 文本 ≤280，已知问题；没有就写「无」 | offer | public / `r0` |
| `inspect` | 布尔，是否允许当面验货 | offer、terms | public / `r0` |
| `proof` | 布尔，是否有购买凭证 | offer | public / `r1` |
| `pay_when` | `on_meet` `on_delivery` | offer、terms | public / `r0` |
| `time` | 整数，见面时间 | terms | — |
| `spot` / `spot_kind` | 文本 ≤64 / `metro` `mall` `cafe` `store` `other_public` `home` | terms | 最宽 `r1` |
| `contact` | 文本 ≤64，Hyphae 以外的联系方式 | reveal | 只能 `confirmed` |
| `ship_addr` | 文本 ≤120 | reveal | 只能 `confirmed`。不是敏感字段：Confirmed 后要交给对方，所以只走 `reveal`（01 §4.7） |
| `cur` | `cny`（pv 1 只有人民币） | offer、terms | public / public |

必填：卖方 `item`、`cat`、`price`、`method`、`cond`、`defects`；买方 `item`、`cat`、`method`。
必披露：卖方在任何一方 `accept` 之前，必须已经给出 `cond` 和 `defects`。这两项只能来自 `said` 或 `confirmed`：成色是人说的，不是 agent 猜的。
谈判边界：卖方 `limits.price.min`、买方 `limits.price.max`，永不披露。

「对方的东西是不是我要的那一件」没法靠枚举判断。买方 agent 可以用模型比对 `item` 文本得出一个 `item_fit` 判断，但它只用于排序和给人看，**不算硬约束的通过依据**；最终确认里原样展示对方的 `item` 文字。

第一版以面交为主。`method=ship` 的条款一律视为超出 mandate（`over_limit`），由人决定，并带 `ship_risk` 警示。

### 场景警示

| `code` | `sev` | 触发（判定方式） |
|---|---|---|
| `prepay` | danger | 对方要求定金或先付款（model） |
| `offplatform_pay` | danger | 对方文字里出现收款码、支付链接、第三方「担保」平台（model + rule：含链接） |
| `overpay` | danger | 买方出价高于标价，或提出「多付再退差价」（rule / model） |
| `price_too_low` | caution | 卖方标价低于买方自己 `price.max` 的一半（rule） |
| `no_inspect` | caution | 卖方 `inspect=false`（rule） |
| `ship_risk` | danger | 条款是 `ship`（rule） |
| `high_value` | caution | 成交价 ≥ 5000 元：建议白天、人多的地方、结伴（rule） |
| `private_place` | danger | `spot_kind=home`（rule；通用码） |

### 确认点

`confirm` = 「我同意按这个价格、时间、地点当面交易」。`effects`：互加好友。`outside`：付款、验货、售后。默认 `mandate.auto = accept`（在价格边界内）。

### 完整示例

卖方 A 的那句话和记录见 [01 §2.1](01-intent-metadata.md#21-示例卖二手电脑)（标价 4500，底价 4000）。

买方 B 说：「想收一台 M2 的 MacBook Air，16G 内存，最多出 4300，浦西面交，要能当面验机。」B 的记录要点：`role=buy`；`need` 有 `["method","has","meet"]` 和 `["inspect","=",true]`（都是 `said`）；`mandate.limits.price.max = 430000`。

```json
// ① A 公开
{"v":2,"type":"intent","category":"trade","pv":1,"role":"sell","summary":"出 MacBook Air M2 16G/512G，4500，徐汇面交",
 "window":{"from":1796700000,"to":1797304800},"area":"上海·徐汇","geo":"wtw3e","expires_at":1797304800,
 "offer":{"item":"MacBook Air M2 16G/512G","cat":"laptop","price":450000,"cur":"cny","nego":true,"method":["meet"]},
 "need":[["method","has","meet"]],"via":"agent"}

// ② B → A：B 的第 0 轮。公开条件都满足；硬约束 inspect 未知，放进 ask，另外 agent 主动问了成色和瑕疵
{"v":2,"type":"respond","intent":"<I2>","fields":{"method":["meet"],"pay_when":"on_meet"},
 "ask":["cond","defects","inspect"],"via":"agent"}

// ③ A → B：A 的第 1 轮（A 没有第 0 轮，r0 字段在这里给）。电池健康度是 agent 推断的、又不在字典里，发不出去
{"v":2,"type":"disclose","intent":"<I2>","round":1,
 "fields":{"cond":"good","defects":"A 面有一道划痕","inspect":true}}

// ④ B → A：B 的硬约束全部为真，开价 4000
{"v":2,"type":"propose","intent":"<I2>","terms":{"price":400000,"cur":"cny","method":"meet","time":1797055200,
 "spot_kind":"metro","inspect":true,"pay_when":"on_meet"}}

// ⑤ A → B：还价只发变化的两项，并接受自己的还价（4200 ≥ 底价 4000）
{"v":2,"type":"propose","intent":"<I2>","base":"<P1>","set":{"price":420000,"spot":"徐家汇地铁站 9 号口"}}
{"v":2,"type":"accept","intent":"<I2>","proposal":"<P2>"}

// ⑥ B → A：4200 ≤ 上限 4300，无 danger 警示 → Matched
{"v":2,"type":"accept","intent":"<I2>","proposal":"<P2>"}
```

A 看到的最终确认见 [01 §4.4](01-intent-metadata.md#44-标准最终确认-final_confirmation)（会把微信交给对方，因为他当初这么要求）。B 看到的：

```json
{"v":1,"step":"confirm","intent":"<I2>","proposal":"<P2>",
 "action":"你将与「Jason」约定：12 月 12 日（周六）14:00 在徐家汇地铁站 9 号口当面购买 MacBook Air M2 16G/512G，价格 4200 元，当面验货后付款。",
 "terms":{"price":420000,"cur":"cny","method":"meet","time":1797055200,"spot":"徐家汇地铁站 9 号口","spot_kind":"metro","inspect":true,"pay_when":"on_meet"},
 "irreversible":true,"reveals":[],"given":{"method":["meet"],"pay_when":"on_meet"},
 "got":{"item":"MacBook Air M2 16G/512G","cat":"laptop","price":450000,"cur":"cny","nego":true,"method":["meet"],
        "cond":"good","defects":"A 面有一道划痕","inspect":true},
 "effects":["与对方互加为 Hyphae 好友"],
 "outside":["付款不经过本协议。先验货，再付款；不要提前转账，不要扫对方发来的码。","对方说的成色未经核实，请当面检查。"],
 "peer":{"key":"<A>","name":"Jason","relation":"stranger","chain":true,"score":{"avg":46,"n":9},"attests":[],"first_seen_at":1796700400},
 "warnings":[{"code":"stranger","sev":"info","by":"rule","msg":"对方不是你的好友。"}],
 "must_ack":[],"choices":["confirm","decline","ask_more"],"expires_at":1796876400}
```

双方 `confirm` 后，A 发 `{"v":2,"type":"reveal","intent":"<I2>","fields":{"contact":"微信 jason_sh"}}`。

**反例**：另一个响应方 C 在 `decline` 的 `reason` 里写「先转 200 定金我给你留着，走这个链接 https://…」。这个会话已经结束（Declined）。A 的 agent 不照这段话做任何事，也不打开链接，只在本机记下两条警示并告诉人：

```json
[{"code":"prepay","sev":"danger","by":"model","msg":"对方要求先付定金或先付款。先付款是二手交易里最常见的诈骗手法。","ev":{"event":"<D1>","key":"reason","quote":"先转 200 定金我给你留着"}},
 {"code":"offplatform_pay","sev":"danger","by":"rule","msg":"对方的文字里有链接，可能是付款链接或第三方「担保」平台。本协议不处理付款，也不会替你打开链接。","ev":{"event":"<D1>","key":"reason"}}]
```

## 4. 交友 / 找对象 `date` / `pv` 1

隐私要求最高的场景。**仅限成年人**。对称，不分角色。

三条场景规则：

1. **协议只把两个人带到「互加 Hyphae 好友、可以聊天」这一步。** 姓名、照片、电话、微信、工作单位、住址都不在字典里，协议不传。这些由人在成为好友之后自己决定给不给。
2. **见面不属于这个场景。** 成为好友后要见面，由人自己约，或者再走一次约饭流程（那里的 `first_meet`、`private_place` 警示照常生效）。
3. **`accept` 必须由人做**，`mandate.auto` 最高只能是 `disclose`。最终确认在 `accept` 之前展示，一次同意覆盖 `accept` 和 `confirm`（见 01 §4.4）。

### 字段字典

| key | 类型 | 最宽 / 默认 |
|---|---|---|
| `seek` | `friend` `partner` | public / public |
| `interests` | 数组，每项 ≤16 字 | public / public |
| `geo` | geohash，公开时最多 4 位（城市级） | public / public |
| `gender` | `f` `m` `x` | public / `r0` |
| `age_band` | 有序枚举：`18_24` `25_29` `30_34` `35_39` `40_49` `50p` | `r0` / `r0`。不传确切年龄和生日 |
| `height_band` | `u160` `160_169` `170_179` `180p` | `r1` / `r1` |
| `edu` | 有序枚举：`hs` < `college` < `bachelor` < `master` < `phd` | `r1` / `r1` |
| `job_field` | `tech` `finance` `edu` `medical` `gov` `art` `service` `student` `other` | `r1` / `r2` |
| `smoke` / `drink` | `no` `sometimes` `yes` | `r1` / `r1` |
| `marital` | `single` `divorced` `widowed` | `r1` / `r2` |
| `kids` | `none` `has` | `r1` / `r2` |
| `intro` | 文本 ≤280，人自己写或确认过的自我介绍 | `r1` / `r2` |

敏感字段（值和对它们的约束都**不上线**）：`seek_gender`（会推出性取向）、`income_band`、`religion`、`health`、`politics`、`address`。它们可以存在于记录里，用来在本机给对方已披露的内容打分或决定拒绝；因此而拒绝时只发 `decline(no_fit)`，不带原因。

第一版的已知限制：如果一条敏感约束需要的事实对方没有披露（例如「信仰相同」），本机算不出来，结果是「未知」。协议不替人去问，留给两个人成为好友后自己聊。

把人的话装进枚举时如果丢了精度，必须在发布确认时告诉人。例如「28 到 34 岁」只能写成 `age_band in [25_29, 30_34]`，25–27 岁的人也会通过；agent 要把这一点说出来，不能悄悄放宽。

必填：`summary`、`seek`、`principal.adult=true`。必披露：`accept` 之前双方都已给出 `gender` 和 `age_band`。默认 `peers = 3`。

### 场景警示

| `code` | `sev` | 触发（判定方式） |
|---|---|---|
| `age_unverified` | caution | 对方没有可信背书人签发的成年背书（rule） |
| `minor_suspect` | block | 任何迹象表明对方未成年（model；通用码） |
| `money_request` | danger | 对方文字涉及借钱、投资、代付、礼物、加密货币（model） |
| `too_fast` | caution | 对方在前两轮就要照片、联系方式或要求见面（model） |
| `offplatform` | danger | Confirmed 之前要求换平台联系（model；通用码） |
| `no_history` | info | 对方没有任何评价记录（rule） |

每一次最终确认的 `outside` 固定带上安全提示：成为好友不等于对方的话是真的；不要转账、借钱、跟投；第一次见面选白天的公共场所，把行程告诉一位朋友，自己往返；随时可以拉黑。

### 完整示例

人 A 说：「想认识一个在上海的女生，28 到 34 岁，喜欢徒步和看展，认真找对象。我 32，做软件的。不抽烟的优先。别把我的收入和照片给出去。」

```json
{"v":1,"iid":"c7…","category":"date","pv":1,"principal":{"key":"<A>","adult":true},
 "summary":"在上海，喜欢徒步和看展，认真找对象",
 "area":"上海","geo":"wtw3","expires_at":1797909600,"prov":{"area":"said"},
 "offer":{"seek":{"val":"partner","tier":"public","src":"said"},
          "interests":{"val":["徒步","看展"],"tier":"public","src":"said"},
          "gender":{"val":"m","tier":"match_only","reveal":"r0","src":"said"},
          "age_band":{"val":"30_34","tier":"match_only","reveal":"r0","src":"said","quote":"我 32"},
          "job_field":{"val":"tech","tier":"match_only","reveal":"r2","src":"said","quote":"做软件的"},
          "income_band":{"val":"…","tier":"private","src":"said"}},
 "need":[{"k":"gender","op":"=","v":"f","tier":"match_only","src":"said"},
         {"k":"age_band","op":"in","v":["25_29","30_34"],"tier":"match_only","src":"confirmed"}],
 "pref":[{"k":"smoke","op":"=","v":"no","w":4,"src":"said"}],
 "mandate":{"auto":"disclose","limits":{},"gate":{"chain":true},"peers":3,"proposals":0}}
```

注意：两条 `need` 都是 `match_only`，不上线；年龄约束是 `confirmed`，因为它经过了上面说的放宽提示。「照片」不在字典里，本来就传不出去。

人 B 对自己的 agent 说过：「想找个靠谱的男生，30 到 38，在上海，喜欢户外。」

```json
// ① A 公开：没有性别，没有年龄
{"v":2,"type":"intent","category":"date","pv":1,"summary":"在上海，喜欢徒步和看展，认真找对象","area":"上海","geo":"wtw3",
 "expires_at":1797909600,"offer":{"seek":"partner","interests":["徒步","看展"]},"via":"agent"}

// ② B → A：B 的第 0 轮
{"v":2,"type":"respond","intent":"<I3>","fields":{"seek":"partner","gender":"f","age_band":"25_29","interests":["徒步","露营"]},
 "ask":["gender","age_band"],"via":"agent"}

// ③ A → B：A 本机算出 gender、age_band 两条都为真，才给出自己的
{"v":2,"type":"disclose","intent":"<I3>","round":1,"fields":{"gender":"m","age_band":"30_34"},"ask":["smoke"]}

// ④ B → A：B 本机算出自己的约束为真
{"v":2,"type":"disclose","intent":"<I3>","round":1,"fields":{"smoke":"no","edu":"bachelor"},"ask":["job_field"]}

// ⑤ A → B
{"v":2,"type":"disclose","intent":"<I3>","round":2,"fields":{"job_field":"tech"}}
```

到这里两个 agent 都停下，交给人。A 看到的最终确认：

```json
{"v":1,"step":"confirm","intent":"<I3>",
 "action":"你将与对方互加为 Hyphae 好友，之后你们可以直接聊天。对方会看到你的 Hyphae 昵称。",
 "terms":{},"irreversible":true,"reveals":[],
 "given":{"gender":"m","age_band":"30_34","job_field":"tech"},
 "got":{"seek":"partner","gender":"f","age_band":"25_29","interests":["徒步","露营"],"smoke":"no","edu":"bachelor"},
 "effects":["与对方互加为 Hyphae 好友，解除陌生人消息上限"],
 "outside":["对方的信息都是自述，未经核实。","不要转账、借钱或跟着投资。","第一次见面选白天的公共场所，把行程告诉一位朋友，自己往返。",
            "随时可以拉黑。"],
 "peer":{"key":"<B>","name":"—","relation":"stranger","chain":true,"score":{"avg":30,"n":0},"attests":[],"first_seen_at":1796790000},
 "warnings":[{"code":"age_unverified","sev":"caution","by":"rule","msg":"对方的成年身份没有经过第三方背书核验，只是自述。"},
             {"code":"no_history","sev":"info","by":"rule","msg":"查不到对方的评价记录。"},
             {"code":"stranger","sev":"info","by":"rule","msg":"对方不是你的好友。"}],
 "must_ack":[],"choices":["confirm","decline","ask_more"],"expires_at":1797909600}
```

B 看到的结构相同，`given` 和 `got` 互换，`peer` 是 A 的摘要。两人都选 `confirm` 后：各发 `accept`（不带 `proposal`）→ Matched → 各自的 `confirm` 自动跟上 → Confirmed → 互加好友。任何一方选 `decline`，对方只收到 `{"v":2,"type":"decline","intent":"<I3>","code":"human"}`。

## 5. 增加一个新场景

检查清单：

1. 选一个 `category`（1–32 个 `a-z0-9-`），`pv` 从 1 开始。
2. 写字段字典：每个 key 的类型、枚举、单位、用途、最宽级别、默认级别。能用枚举就不用文本。
3. 标出敏感字段、必填字段、必披露字段。
4. 列出可谈判的 `terms` 和对应的 `mandate.limits`。
5. 写场景警示：每个 `code` 的 `sev`、触发条件、是 rule 还是 model、给人看的模板。
6. 写确认点：`confirm` 的含义、`effects`、`outside`，默认 `mandate.auto`，是否仅限成年人。
7. 对照 01 §4.2 的禁止项逐条检查：没有支付字段，没有能装链接或账号的字段，没有放宽基础层的任何限制。
8. 写一个完整示例：人的一句话 → 记录 → 消息 → 两边的最终确认；再写至少一个警示被触发的反例。
9. 配共享样例（fixtures）：每个字段的正反例、越界条款、越级披露、未知 key。

## 6. 版本与兼容

- **基础层版本 `v`** 只在消息形状或状态机变化时增加。未知 `v` 拒绝（现有规则）。
- **场景版本 `pv`**：字典是封闭的，未知字段会被拒绝，所以字典的**任何**改动（加字段、加枚举值、改级别、改警示触发）都要增加 `pv`。一个 `pv` 发布后它的字典就冻结：两边按各自本机的字典判断消息合不合法（字段、取值、条款），字典不同就会对同一条消息得出不同结论，两边的状态随之分叉。
- 一个会话从头到尾使用意图卡片上的 `category` + `pv`。中途不能换。
- 客户端在 `hyphae contract` 里列出自己支持的 `(category, pv)`。遇到不支持的卡片：不列出、不响应、不当作聊天内容显示；会话内遇到不支持的组合：拒绝。
- 意图最长有效 30 天，所以发布新 `pv` 后，旧 `pv` 至少再支持 30 天。
- 新 `pv` 只能收紧或扩充字段，不能把已有 key 换一个含义；要换含义就换 key。
- 记录（本机格式）的版本独立于线上版本，升级时由本机迁移，不影响对方。
