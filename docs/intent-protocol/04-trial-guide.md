# 04 · 体验指南

体验版命令：`hyphae intent …`（EXPERIMENTAL）。wire 格式不承诺兼容，反馈后再正式上线。

## 准备

两个身份，一个卖、一个买。同一台机器上用 `--as` 切换即可，也可以两台机器各一个。下面用 `alice`（卖）和 `bob`（买），relay 用默认的 `wss://relay.aastar.io`（命令里可以加 `--relay` 换掉）。

```bash
hyphae identity create -n alice
hyphae identity create -n bob
```

意图记录是 JSON 文件，格式见 [01 §2](01-intent-metadata.md#2-意图记录)。最方便的写法：对 Claude Code 或 Agent24 说一句人话，例如「帮我把那台 MacBook Air M2 卖了，4500，最低 4000，徐汇面交，这周内。谈妥了再把我微信给对方」，让它写出 `sell.json`；买方同理写 `buy.json`。`principal.key` 填自己的公钥（hex），`approved_at`、`window`、`expires_at` 用当前时间往后算。

## 一次完整的二手交易

| 步骤 | 谁 | 命令 | 说明 |
|---|---|---|---|
| 1 | alice | `hyphae intent publish --as alice --file sell.json` | **人工关卡**：列出将公开的字段、绝不上线的字段、授权范围，输入 `yes` 才发布 |
| 2 | bob | `hyphae intent find --as bob --category trade` | 看到 alice 的卡片和意图 ID |
| 3 | bob | `hyphae intent respond <意图ID> --as bob --file buy.json --fields method,pay_when,inspect --ask cond --ask defects` | 只能从自己的记录里挑字段；返回会话 ID |
| 4 | alice | `hyphae intent sync --as alice` | 拉取消息；`hyphae intent show <会话ID前缀> --as alice` 看匹配结果和警示 |
| 5 | alice | `hyphae intent disclose <会话> --as alice --fields cond,defects,inspect` | 试试 `--fields battery`：agent 推断的电池健康度会被拒绝 |
| 6 | bob | `hyphae intent sync --as bob` 然后 `hyphae intent propose <会话> --as bob --set price=400000 --set method=meet --set inspect=true --set pay_when=on_meet` | 出价 4000 元（金额单位是分） |
| 7 | alice | `sync` 后 `hyphae intent propose <会话> --as alice --set price=420000 --set spot="徐家汇地铁站 9 号口" --accept` | 还价 4200 并接受自己的还价；低于底价 4000 的条款会要求人工关卡 |
| 8 | bob | `sync` 后 `hyphae intent accept <会话> --as bob` | 在授权内由 agent 自己接受 → Matched |
| 9 | alice、bob | `hyphae intent confirm <会话> --as …` | **人工关卡**：完整的最终确认（会发生什么、交出哪些数据、警示），输入 `yes` |
| 10 | 双方 | `hyphae intent sync --as …` | 先确认的一方在这里补发联系方式；双方互加为 Hyphae 好友。`show` 里能看到对方交出的联系方式 |

会话 ID 可以只写开头几位，只要能唯一确定。所有命令都支持 `--json`，给 agent 调用。

## 要体验的点

- **人工关卡**：在非终端里（比如让 agent 直接调用）`publish`、`confirm`、超出授权的条款都会被拒绝。注意它只挡意外的非交互调用，挡不住自己开伪终端的模型；正式版换 passkey。
- **忠实**：记录里 `src=inferred` 的字段发不出去；`private` 和不带 `reveal` 的 `match_only` 字段永远不上线。
- **授权**：底价、上限只在本机，越界的条款要人批准；`method=ship` 一律交人决定。
- **警示**：`show` 和最终确认里能看到 `stranger`、`new_identity` 等规则类警示。

## 已知限制（体验版）

- 没有守护进程自动同步，每一步后手动 `sync`。
- 信任摘要只有关系和第一次见到的时间，没有邀请链和信誉分。
- 模型类警示（预付诈骗、索要验证码等）由扮演 agent 的模型自己提醒，Hyphae 只做规则类。
- 约饭达成后不会自动建群；交友只带到互加好友。
- Agent24 还没有接入，`hyphae contract` 里也还没有列出 `intent` 命令。

体验后的反馈直接告诉 Claude，记在 README 的已定决策里再迭代。
