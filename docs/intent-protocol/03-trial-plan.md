# 03 · 体验版计划

目的：让 Jason 尽快在真机上走完一次「一句话 → 意图 → 两个 agent 谈 → 人确认 → 交出联系方式」。体验版标 experimental，wire 不承诺兼容，反馈后再正式上线（README 已定决策 6、7）。

## 体验方式

一台机器、一个 keystore 里两个身份（如 `alice`、`bob`），各自用 `--as` 扮演一方；也可以两台机器各一个身份。agent 由 Claude Code 或 Agent24 扮演：人说一句话，agent 写意图记录 JSON，调用 `hyphae intent …`。凡是要人确认的一步（发布、`confirm`、超出授权的条款），由人在终端里亲手运行命令并输入 `yes`。这道门只挡意外的非交互调用，挡不住一个自己分配伪终端去输入 `yes` 的模型；正式版换成 passkey（01 §4.4 已知限制）。

## 范围

做：01、02 里的消息、状态机（规范顺序折叠）、意图记录与投影检查、三个场景字典、确定性匹配与条款检查、规则类警示（`by: rule`）、`final_confirmation`、终端确认、`reveal`；`mandate.peers`、`gate.friends_only`、开启会话的陌生人上限（01 §4.6）、拉黑对协议消息生效、撤回时的卡片墓碑（01 §3.4）；`hyphae contract` 的 `intent_scenarios`（支持的 `(category, pv)`，以 contract 小版本升级加入）。

不做（体验版）：模型类警示（`by: model`，由扮演 agent 的模型自己提醒）、邀请链和信誉分门槛（`gate.chain`、`gate.min_score` 不检查，不产生 `no_chain`、`low_score`；`peer` 摘要只填关系和第一次见到的时间，「第一次见到」取本机关系记录里第一次联系的时间（没有记录为 0，此时 `new_identity` 照常出现）；不读年龄背书，交友总有 `age_unverified`；没有见面记录，约饭总有 `first_meet`（文案只说本机没有记录）；不检查邀请链，`peer.chain` 省略，`score` 为 0，`name` 为空）、每身份公开意图数上限、引荐、评价、守护进程自动同步（用 `hyphae intent sync` 手动拉取）、约饭建群和多人会话的 `decline(busy)`、passkey。

## 包与命令

| 位置 | 内容 |
|---|---|
| `internal/social/intent2` | 纯逻辑：消息解析、会话状态机、记录与场景字典、投影检查、匹配、条款检查、警示、最终确认 |
| `internal/intentcli` | 收发与存储：公开卡片 `c=hyphae-intent`、会话消息（同 c，带 `p`，NIP-44 加密）、本机存储 `~/.hyphae/intent/<npub>/`（记录、会话事件日志），以及 `hyphae intent` 命令 |

命令（都支持 `--json`）：

| 命令 | 作用 |
|---|---|
| `intent publish --as A --file record.json` | 校验记录，展示发布确认，终端输入 `yes` 后发布卡片 |
| `intent find --as B --category trade` | 列出公开卡片 |
| `intent respond <intent> --as B --file record.json --fields k1,k2` | 用 B 自己的记录响应。`--fields` 只能从记录里**挑选** key，值一律取自记录，出站前过投影检查；要改值就改记录并重新批准 |
| `intent disclose / propose / accept / decline <session>` | 会话动作；`propose` 用 `--set`/`--unset` 还价，`--accept` 同时接受自己的提案；越出授权的条款要人在终端批准 |
| `intent withdraw <intent> --as A` | 撤回自己的意图：给每个还没结束的会话发 `withdraw`，全部结束后发卡片墓碑（01 §3.4） |
| `intent sync --as X` | 从 relay 拉取会话消息并应用，重发日志里还没发布成功的己方消息，打印新事件、匹配结果、警示；交友场景里 accept 时人已同意、所见内容没变、没有 danger/block 警示、且这次完整拉取了全部 relay 的历史时，在这里自动发 `confirm`，否则提示人手动 `confirm`；会话到了 Confirmed 而本方的 `reveal` 还没发，就在这里补发（先确认的一方靠它交出联系方式） |
| `intent show <session>` | 状态、双方视图、匹配结果、警示、当前提案、`final_confirmation` |
| `intent confirm <session>` | 仅限终端：展示最终确认，`yes` 加逐条勾选 danger 后发 `confirm`；如果此时对方已经确认，就立即发 `reveal`，否则由之后的 `sync` 补发 |
| `intent list --as X` | 本机的意图和会话 |

## 切分（每个 PR 代码 ≤300 行，测试另计）

| # | 内容 |
|---|---|
| T1 | `intent2` 消息：九种正文、字段值类型、`v=2` 解析 |
| T2 | `intent2` 会话状态机：Proposing、Matched、Confirmed、还价套用、消息上限 |
| T3 | `intent2` 意图记录、三个场景字典、记录校验、出站投影检查 |
| T4 | `intent2` 匹配、条款检查、规则警示、`final_confirmation` |
| T5 | `intentcli` wire 与本机存储 |
| T6 | `intentcli` 命令（可能拆两个） |
| T7 | `hyphae contract` 加 experimental 条目、体验指南 |

T1–T2 与 T3 并行，T4 之后接 T5–T7。全部合并后发一个版本，Jason 体验。
