# 更新日志（继续维护分支）

本文件是 GitHub Release 正文的数据源：打 `v*` tag 发版时，CI 自动提取对应章节写入发行说明。
格式：`## vX.Y.Z（日期）` 起头，下一个 `## ` 结尾。新版本发版前在文件顶部追加章节。

## 未发布

### 修复：后台余额轮询不再探测「凭据作废」的账号

- **现象**：CN 账号凭据被上游作废（`auth_revoked`）后，日志持续出现 `balance … 连败 N 次，本轮退避跳过` 与 `401 session_dead`，面板上一直「需重新登录」却不自愈。
- **根因**：`scheduler.runBalanceRefresh` 的后台轮询只跳过 `Disabled` / `Paused`，没跳过 `auth_revoked` 账号——每 ~5min 仍对它打 `UserResource`（只带 AT），作废号的 AT 可能尚未过期，于是反复 401 并把连败计数刷到上限。
- **改动**：`runBalanceRefresh` 跳过 `st.AuthRevoked` 的账号（与暂停号同等对待）；复验唯一交给 `runSessionRecheck` 的 refresh 专用探针（到点用 refresh 求证一次）。签到 / 手动刷新不受此限。新增 `TestBalanceRefreshSkipsAuthRevoked`。
- **注意**：这是作废**之后**的降噪，不能阻止上游撤销 OAuth 会话族本身。

## v1.19.2（2026-12-30）

### 修复：凭据作废的账号不再「到期自动回池」被反复捞回

- **根因**：凭据被上游作废（refresh token revoked）的账号此前靠冷却 `until` 到期回到普通选号——但作废只能靠重新登录恢复，等待本身无法自愈。每次回池后一个真实请求打到上游触发 401 → 用已废刷新凭据再刷一次 → 再次被判作废并继续冷却 2 小时 → 循环。实测表现是：账号每次重新登录后约 1 天又变回「需重新登录 1时59分」，用户以为是限流。
- **改动**：
  - `pool`：`authRevokedActive` 不再看 `until`——作废态持续生效，`healthy()` 从选号中永久排除该账号（直到重新登录），兜底选号同样不会捞回。
  - `scheduler.runSessionRecheck`：新增对作废账号的低频专用复验（`RevokedCandidates` / `TouchRevoked`），到点真发一次 refresh 求证会话是否恢复，成功即 `Revive` 恢复选号，失败则推后一个窗口再试。
  - 面板：`auth_revoked` 时固定显示「需重新登录」，不再显示会误导的倒计时。

## v1.19.1（2026-12-27）

### 修复：上游作废刷新凭据时不再把账号永久禁用

- 上游返回 `12153` + `invalid_grant`（refresh token revoked / not active）时，账号改为「冷却 2 小时 + 明确原因」，不再写成 `disabled` 终态。此前一次这样的拒绝就会永久禁用账号：选号跳过、keepalive 也跳过，只能人工恢复，人工恢复后几个请求内又被判死，来回反复。
- 刷新前先采纳磁盘上更新的凭据（server + signin 双进程 / 多实例同时刷新时，旧 RT 命中 reuse 检测会让上游撤销整个会话族）；磁盘凭据比内存旧时不采纳，避免回退。
- 网关 401 复验把 `revoked / invalid_grant / not active` 单独判为 `VerifyRevoked`（`VerifyDead` 走连续计数，`VerifyRevoked` 走冷却），错误文案明确提示「需要重新登录」。
- 已因会话失效被禁用的账号重新纳入 6 小时低频复核（`SessionDeadCandidates` 此前没有任何调用方，误判后账号永远不会自己回来）；复核失败只推后下次尝试，不会反复撞上游。

## v1.19.0（2026-12-26）

### 模型列表按账号可用性筛选

- 「模型与档位」新增「全部状态 / 可用 / 不可用」，支持组合搜索、域、能力和思考档位筛选。面板保留受限模型，并显示需订阅、积分保底或暂不可用等原因。
- `GET /v1/models` 只返回当前至少有一个账号能接单的对话模型。网关结合订阅、模型冷却、积分保底、熔断和上下游可用性记录筛选，国际版备用目录也会排除图片和视频生成模型。
- 上游标记为 `paywall` 的模型需要匹配有效订阅。无法确认套餐时暂不列出这些模型。「订阅优先」仍允许免费账号使用。

### 对话鉴权修复

- 开流前遇到上游网关 401，刷新成功后自动重试原请求一次。刷新被拒或重试仍失败时，返回可读的错误提示，避免向 Agent 透传 HTML 错误页。

### 升级提示

升级后请刷新 Agent 的模型缓存。此前标记为 `available: false` 的模型会从 API 列表中隐藏。需要查看受限原因时，请在面板选择「不可用」。列表反映查询时的调度状态，未对每个模型发起真实对话。

## v1.18.1（2026-12-21）

### 修复：面板配置页补上模型可用性与回退控件（此前只有后端认这些键）

v1.18.0 新增的 `models.availability.*`（总开关 / 主动探活 / TTL / 升级阈值）与
`pool.model_fallback_enabled` / `pool.model_fallback` 此前只在 Go 配置结构与
`config.json` 里生效；面板「配置」页由 `app.js` 的 `CFG_MAP` + `index.html` 表单渲染，
未加入映射的键不会显示，于是页面上看不出任何变化。

- 配置页新增分组「模型可用性与回退」：`模型可用性自动探测`、`允许主动探活（POST /model_probe）`、
  `模型缺失判定有效期`、`套餐无权判定有效期`、`升级为池级不可用所需账号数`、
  `配额耗尽自动回退到付费兄弟型号`、`回退映射（JSON 对象）`。
- 回退映射回填为 JSON 文本；保存前校验必须是非数组的 JSON 对象且值全为字符串，非法即拦截
  （不再静默丢弃）；空串沿用现值。
- TTL 字段接入前端 Go 时长即时校验。
- 已有配置无需迁移：表单按 `CFG_MAP` 回填，后端 `saveConfig` 深合并保留未提交的键。

### 修复：「hy4 还是那么多」——按客户端可选集合隐藏内部/实验模型

`/v3/config` 的 `data.models` 是全量目录（含 `hy4dev1128a-exp1`、`hy4ctrl`、`hy4flashctrl`、
`hy4-preview-ctrl`、`hy4dev1130b-exp4` 等内部实验版本），客户端下拉框只展示
`data.agents` 各 agent 的 `models` 并集（以及试用横幅 `ModelTrialBanner` 里的 modelId）。
本仓库此前不解析 `data.agents`，把全量目录原样透出，导致 `/v1/models` 与面板「模型与档位」
出现 16 个 CN hy4 条目（叠加 global 共 20 个）。

- 移植 [jin66god/workbuddy2api-panel](https://github.com/jin66god/workbuddy2api-panel)
  的 `applyModelVisibility`（MIT）：解析 `data.agents` 并集 ∪ 试用横幅 modelId，集合外的条目
  只标 `ModelInfo.Hidden=true`（能力信息保留，直连该 id 仍可用），CN `fetchV3Models` 与
  global `probeGlobalModels` 在出列表时跳过 `Hidden`。
- 上游未下发 `agents`/集合为空时不标任何条目（回退为照旧全量，避免清空目录）。
- 新增 `internal/upstream/v3_visibility_test.go`：集合外标 Hidden、空集合不清空、以及
  `/v3/config` 端到端只列可见模型（含试用横幅模型）。

### 测试

- 新增/更新：`TestModelProbeRespectsSwitches`、`TestConfigFormMatchesCFGMap`（表单 ↔
  CFG_MAP 一一对应）在本版本重新校验通过。

## 文档更正（未改版本号）

- README v1.18.0 行原写「不可用时在 `/v1/models` 条目追加 available / unavailable_reason / unavailable_until 字段」；
  v1.19.0 起该行为已改为按订阅权限、账号状态与积分保底**过滤** `/v1/models` 列表（受限原因改在面板显示），
  旧行已改成带时间限定的表述，避免与当前行为矛盾。

## v1.18.0（2026-12-19）

### 新增：模型/套餐可用性自动探测（`internal/modelavail`）

上游目录会列出当前账号套餐调不通的模型，字段上看不出来，只有真发请求才知道
（实测 `hy3` 对 `personal_free_user` 返回 11158）。新增并发安全的可用性台账：

- **被动学习**：`11102`（该域无此模型，模型 id 级，单次命中即成立，默认 24h）；
  `11158`（套餐无权，需多个不同账号命中才升级为池级，默认 `denied_accounts=2`、6h）。
  域取自实际出站账号而非从模型名推断；`6004` 配额限流不进台账（等一会儿会恢复，
  处置是换等价型号）。
- **主动探活**：`POST /model_probe`（Bearer 鉴权）发送上游最小请求判定，不写账号冷却、
  不影响轮换。
- **对外表现**：判定不可用时 `/v1/models` 条目**追加** `available:false` /
  `unavailable_reason` / `unavailable_until`（既有字段与结构不变）；chat 入口直接跳过、
  不再逐号白打；一次真实成功会清掉旧判定。
- **配置**（`models.availability.*`，缺省即开启，面板保存后热生效，无需重启）：
  `enabled`（总开关，false 时完全回到引入前行为、`/model_probe` 返回 403
  `model_availability_disabled`）、`probe_enabled`（仅关主动探活端点，403
  `model_probe_disabled`）、`missing_ttl`（默认 24h）、`denied_ttl`（默认 6h）、
  `denied_accounts`（默认 2）。空串回落默认，非法/非正时长启动即报错（fail fast）。

### 修复：额度耗尽的付费兄弟回退改为采信上游权威声明

`pool.ModelFallbackTarget`（v1.15.0）的内置规则是「模型名 + `-sg` 后缀」——上游并不
保证这种命名：CN 侧免费档 `hy3` 的付费兄弟是 `hy3-x`，`-sg` 规则永远匹配不上。
现在从 `/v3/config` 的 `productFeaturesConfig.ModelRateLimitCap.lines` 解析
`freeId → paidId`（官方客户端据此把两个 id 并成一行、额度用尽自动切换），解析优先级：
**本配置 `pool.model_fallback` → 上游声明 → `-sg` 后缀兜底**；上游某一轮撤回声明时整体
替换为空桶。另修复回退命中后未钉住 `realmOverride`、跨域回退下一轮落回原域的缺陷。
`config.example.json` 恢复 `global:deepseek-v4.1-flash → deepseek-v4.1-flash-sg` 示例。

### 修复：hy3 / hy4 网关调用失败

- `/v3/config` 目录探测 UA 改为真机桌面三段式 UA（旧自造串
  `CodeBuddyIDE/4.12.0 CodeBuddy/4.12.0` 只下发 28 个模型、缺 hy4 系）；
- global 静态思考档位表补 `hy4-preview` 等条目，修正 `deepseek-v4.1-flash` 国际版档位
  （旧表只有 `high`，目录实为 `low/high/max`）、`kimi-k3-1`、CN
  `deepseek-v4-flash` / `deepseek-v4-pro`；
- 出站客户端版本对齐 `5.13.1` / CLI `2.185.0`。

### 修复：探活结论按业务码判定

上游对 `stream:true` 的探活请求会把 `11158` 以 HTTP 200 + JSON 信封返回（实测 hy3 →
`{"code":11158,"msg":"... not allowed for user type [personal_free_user]"}`）；
初版 `classifyProbe` 套用只认 400/404 的 `IsModelBlocked`，把 11158 误判成 `alive`。
现改为按业务 code/msg 判定（兼容纯 JSON 与 SSE `data:` 行），只把确定性证据归为
`model_missing` / `plan_denied`，参数层 `11133/11151` 与 2xx 归 `alive`，其余归
`unknown`，不据此改判可用性。

### 文档

README 定位改为「不是官方指定的继任者，而是一个继续维护的分支」；合并重复沿革与
维护披露；补 `pool.model_fallback*`、`models.availability.*` 与 `POST /model_probe`
说明。命令、字段、链接不变。

### 升级说明

- 老配置无需改动：`models` 段缺席时可用性探测默认开启（24h / 6h / 2 账号）。
- 已部署实例想关闭：在 `config.json` 加 `"models":{"availability":{"enabled":false}}`
  并重启（或经面板保存热生效）。
- 本次容器镜像与二进制均含上述全部改动。

## v1.17.2（2026-11-29）

### 发布包与文档对齐：`model_fallback` 示例不再带已失效映射

`2839336`（v1.17.1 发布后追加）已把 `config.example.json` 里的
`pool.model_fallback` 清空、并重写了 `config.go` / `pool.go` 的注释，说明
「免费额度型 → 付费兄弟型号」这个原始动机**已随上游计费调整消失**（DeepSeek 系全部按
积分倍率计费，不再有 x0.00 档）。但该提交在 v1.17.1 打 tag 之后，所以**发行包里的
`config.example.json` 仍带着旧映射** `global:deepseek-v4.1-flash → deepseek-v4.1-flash-sg`。

后果只落在「全新部署时自动生成的推荐配置」上：带上这条映射后，`model_fallback_enabled`
默认开启，一旦上游真报 6004 就会去撞一个目录里通常不存在的 `-sg` 型号（撞不到会安全
回落，不报错，但白走一次重选）。已部署的实例配置已存在、不会重新生成，因此不受影响。

### 为什么发新 tag 而不是移动 v1.17.1

v1.17.1 的二进制与容器部署均已验证通过并对外可用，移动已发布 tag 会让「同一版本号对应
两份不同字节」——对拉过 checksums 的人是不可解释的。改为发 v1.17.2，让版本号与内容一一对应。

### 代码变更

**零行为变更。** `v1.17.1..v1.17.2` 的差异只有 3 个文件、全部是注释与示例配置：

| 文件 | 变更 |
|---|---|
| `cmd/server/config.go` | `ModelFallbackEnabled` 注释重写（说明动机已消失、保留机制的通用理由） |
| `internal/pool/pool.go` | `ModelFallbackTarget` 文档重写（同上，并去掉「换付费型号」的过时措辞） |
| `config.example.json` | `model_fallback` 由旧映射改为 `{}` |

编译产物与 v1.17.1 的差别仅来自 `appVersion` 常量（`1.17.1-panel` → `1.17.2-panel`）。

---

## v1.17.1（2026-11-29）

### 修复：11102「模型 id 不存在」不再换号白打全池

吸收 [misakano7545/workbuddy2api-panel](https://github.com/misakano7545/workbuddy2api-panel)
的 issue #280 修复，按本仓结构重做（我们没有 14401、也没有 `ErrModelParamInvalid` /
`ErrEmptyContent` 那两个枚举，故只拆 11102 这一个码）。

11102「`model [X] service info not found`」与 11158「`not allowed for user type`」
此前共用 `ErrModelBlocked`，但两者的处置方向完全相反：

- **11158** 是账号类型级：换到有权限的号（如 Pro 号）真能成功 → 保留轮转 + `(账号,模型)` 负缓存；
- **11102** 是模型 id 级：换遍同域全池一字不差 → 请求级错误。

**原行为的代价**：客户端把 display name `DeepSeek-V4.1-Flash` 当 id 发（id 大小写敏感）时，
`MaxRotate` 个号被白打一遍（实测 4.15s），每个号写一笔 11102 负缓存污染 `state.json`，
末端还回「retry on another account」这种反向建议——而换号永远不可能成功。
修好后实测 0.19s、`try=1`、零负缓存。

### 关键边界：跨域仍然是有效信号

这次拆分最容易做错的地方是把「不轮转」理解成「立刻终止」。上游的模型目录**按域分开**，
同一个裸模型名可能只在 global 有、cn 没有（实测 `deepseek-v4.1-flash-sg`）。裸名请求默认
按 cn 路由，此时 cn 必然 11102——**这正是跨域回退（issue #135）该接手的场景**。

所以 11102 的正确语义是「**同域内**换号无用，但**换域**值得再试一次」：

- 跨域回退开启 + 裸名请求 + 本轮未跨域过 → 钉住目标域换域重试一次（不吃 `MaxRotate` 预算）；
- 两个域都试过才按请求级错误终止，400 透传上游原文。

实现上有个坑：只把失败的账号从 `tried` 删掉不够——`pickRealm` 每轮都从 `realm` 重算，
下一轮选号会落回原域，跨域形同没做。为此新增 `realmOverride` 在跨域重试期间钉住目标域。
（这个问题是被仓库里既有的 `TestBareModelCrossDomainFallbackOnModelBlocked` 抓出来的，
变异验证也确认去掉它会转红。）

### 错误提示语一并纠正

| 错误码 | 提示语 | 理由 |
|---|---|---|
| 11102 | 点名「id 大小写敏感、display name 不算 id」，指向 `/v1/models` | 换号无用，只能改模型名 |
| 11158 | 「该账号类型无权使用该模型，换号或换模型」 | 换到有权限的号真能成功 |

### 测试

新增 7 个端到端用例：不轮转 / 无负缓存 / 11158 仍轮转 / 不罚号 / 跨域只试一次 /
开关关闭不跨域 / 显式 `cn:` 前缀不跨域。两条变异（把 11102 退回 `ErrModelBlocked`、
去掉 `realmOverride` 的应用）各自转红，确认用例真的钉住了行为。

---

## v1.17.0（2026-11-14）

### 代码基线换到 zx-yk `integrated` v1.16.30

本仓库原先停在 lingo 上游 `73a7560` + 自有 27 个提交。上游 2026-10-21 停更后，
社区里 [zx-yk/workbuddy2api-panel](https://github.com/zx-yk/workbuddy2api-panel) 的
`integrated` 分支一直在跟进协议变化（同源基线、ahead 96 / behind 0），本次整支并入，
本仓库原有提交全部保留在历史中。

并入的内容（节选，全部来自该分支的实测记录）：

- **出站形态**：客户端版本对齐官方 5.9.3 → 5.11.3；出站请求头集合/拼写/键序对齐官方
  桌面端；出站 TLS ClientHello 复刻（JA3/JA4 对齐）；会话 ID 改 UUIDv7 形态；
  出站连接池按账号分桶
- **流式**：保活提前到首字节之前（覆盖选号与上游预填那几秒，那才是客户端最没耐心的
  时候）；保活注释帧间隔 20s → 1.5s；SSE 同行多事件逐条解析
- **限流与调度**：429 不再消耗换号预算（任意 429 形态一直换到没有未冷却账号）；
  14003 容量短窗口改回 429 + Retry-After；模型级限流码扩到 6001-6008；11102 负缓存
  TTL 收到 15m/2h；快过期积分按紧迫度分五档加权；任务按账号错峰
- **正确性**：请求级错误不再解绑会话粘性（保住上游前缀缓存）；CN 对话主域回到
  `www.workbuddy.cn`（官方桌面端 `product.json` 的 endpoint，`copilot.tencent.com`
  只是其 failover 备选）；14003 换号不再插入轮转退避
- **上报与任务**：上报改走对话域、chat 请求补 `cache_retention` / `reasoning_summary`
  与逐条消息元数据；BuddyApp 进入事件 `isFirstPage` 改布尔（修复新账号永远点不亮）；
  达标任务不再重跑自动动作

### 协议层改用 integrated 的实现

`/v1/responses` 与 `/v1/messages` 两个端点两边都注册在同一 mux 的同一路径上（Go 1.22
对重复 pattern 直接 panic），只能留一套。本仓库原有的适配层（约 1990 行）退役，
改用 integrated 的 `responses.go` / `anthropic.go`（2713 行）——后者已与保活、会话粘性、
429 换号预算、thinking 块映射、缓存计量、服务端 `web_search` 打通，留旧实现就得把
这些再对接一遍。

**行为变化**：`/v1/models` 仍接受 `x-api-key`；`/v1/messages` 恒 Anthropic 错误形状
（这两条由 integrated 的 `0311126` 与既有实现共同覆盖）。本仓库原有的
「工具结果图片透传」「思维链与缓存计量」在 integrated 中已有等价实现。

### 从其他分支移植的 10 项修复

均为逐项手工移植（三个参考仓库与本仓库历史各自分叉，整支合并不现实），每项都带测试：

| 来源 | 内容 |
|---|---|
| jin66god | **输出预算下限**：思考与正文共用额度时，客户端给的 `max_tokens=2048` 会被思考先吃掉一半、正文断在句子中间（实测 `effort=high` + 2048 → `think=2048 正文=2048 finish=length`）。按档位设下限（low 4k / medium 6k / high 8k / xhigh 12k / max 16k），抬的是上限不是目标长度 |
| jin66god | **非 deepseek 家族的 reasoning 镜像**：kimi/glm/minimax/mimo/step/space-bunny 的上游按 `reasoning` 读历史思考段，只发 `reasoning_content` 等于「assistant 没有思考」。只镜像已有非空值，绝不新建字段 |
| jin66god | **CN Kimi 工具 `$ref` 展开**：Kimi 不接受 `parameters` 里的本地 `$ref` / `#/$defs`，MCP 客户端生成的 schema 大量使用它 |
| misakano7545 | **11140 风控连坐保护**：上游把「账号存在异常行为」判在**设备与出口**上，不是单个账号。原处置是「禁用这个号、换下一个继续同一请求」，于是一个请求能把池子挨个撞一遍（社区复盘：一次任务 7 个号全封）。现在命中即停手不轮转，同窗口 ≥2 个不同账号被限则全池暂停派发 `upstream.restriction_hold_seconds`（默认 1800s） |
| misakano7545 | **摘掉漏进正文的 `<think:SUF>` 标签**：上游 reasoning parser 偶发把整段 CoT 当 content 下发（`reasoning_tokens=0`，正文首尾带控制 token）。chat 客户端看到正文混着 CoT，Anthropic 客户端更糟——只认 `content_block.type=thinking` |
| misakano7545 | **接受上游「整条 message」帧**：`choices[0].message` 而非 `.delta` 时原实现整帧丢弃，正文与思考一起消失 |
| misakano7545 | **空 text 段补位**：`text` 为空串 / null / 缺失时整条消息判 11151。含一条隐蔽形态——字符串 content 只要去空白后以 `[` 开头，上游就会当 parts 数组嗅探（工具结果里的表单抓取恰好是这个形状） |
| misakano7545 | **入站请求体 64MiB 护栏**：`io.ReadAll` 无界时一次几百 MB 上传能把小内存机器连同伴生面板一起 OOM。先排空有限字节再回 413（否则客户端只看到 connection reset） |
| 本仓库（v1.15.0 起） | **6004 免费额度 → 付费兄弟型号回退**：保留并适配到新基线 |
| 本仓库（v1.16.2 起） | **11115 可修复重发**：保留并适配到新基线 |

### 配置新增

- `upstream.restriction_hold_seconds`（默认 1800）：11140 连坐的全池暂停时长，`0` = 只保留「命中即停手」
- `server.max_payload_bytes`（默认 67108864 / 64MiB，允许 8–512MiB）：入站请求体安全上限。**护栏不是内容策略**——真实会话（长会话多图 base64）实测几 MB，这里只挡能把进程读死的上传
- `pool.model_fallback_enabled` / `pool.model_fallback`：模型付费回退开关与自定义映射（v1.15.0 起，本次适配到新基线）

### 仓库与 CI

- 两个 workflow 的触发分支从 `integrated` 改为 `main`
- Release 说明的来源修正为 `CHANGELOG.md`（此前 workflow 读 README 的 `### vX.Y.Z` 章节，而 README 只有差异概览表、从不逐版记录，发版会永远退化成通用模板）

---

## v1.16.2（2026-11-01）

### 修复：不带 max_tokens 的客户端被上游输出预留顶成 11115（昔涟 / ai-sdk 长会话 400）

上游的上下文校验口径是 **`prompt_tokens` + 输出预留 > 模型窗口**，不是只看输入；预留取值随请求体是否显式带 `max_tokens` 而变：

- 显式带（且不超过模型上限）→ 预留就是该值；
- 没带（或带了个被上游静默换掉的大值）→ 预留取模型默认值。**实测 `global:deepseek-v4.1-flash` 384000、`cn:deepseek-v4.1-flash` 128000**（`prompt is too long: 868040 tokens > 1048576 maximum` 里的 868040 就是「真实输入 + 384000 预留」）。

于是同一份长篇会话：pi / Claude Code / dsh 都显式发 `max_tokens`，预留被压到几万，正常通过；昔涟（Cyrene，走 ai-sdk 的 OpenAI 兼容路径）不发 `max_tokens`，凭空背上 384k 预留，明明还有几十万 token 可用也被硬顶成 400 `prompt_too_long`。

修复（只在已经 400 的路径上动作，正常请求零影响）：

- 解析 11115 报文里的 `used`（= prompt + 预留）与 `limit`，**不估算、不猜**：客户端显式声明 ≤32768 的输出上限时直接反推 `prompt = used - max_tokens` 一次算准；否则先补一个明确的 32768 预留重发，下一跳精确收敛
- 最多重发 2 次且**不吃 `MaxRotate` 预算**；只收窄输出上限、不改任何输入内容、不罚号（11115 本来就是请求侧问题）
- 收窄后仍越界 = 输入本身贴顶，**原样透传上游原文**（真实 token 数 + 窗口上限），客户端据此压缩上下文或换更大窗口的模型
- 日志留痕：`prompt_too_long repair #N model=… -> max_tokens=… (prompt+reserve=… limit=…)`

实测对照（同一 868040 token 的请求）：修复前 global 域稳定 400，修复后自动按剩余窗口作答并成功返回；1.2M 的真超限请求仍如实透传 400。

## v1.16.1（2026-10-27）

### 修复：工具结果里的图片被字符串化 / 丢弃（Codex 看图成本修复）

- **/v1/responses**：`function_call_output` 的 `output` 为数组时，此前整体 `json.Marshal` 成文本 —— 图片 data URL 变成百万 token 级的文本垃圾、模型根本看不到图。现在逐块分流：`input_image` / `input_image_url` 片段按图片区块透传（data URL 入 `image_url`，`image_url` 的 string / `{url}` 对象 / 顶层 `url` 键三种形态都收），`input_text` / `output_text` 转 text，未知片段按 JSON 文本兜底；字符串形态零回归
- **/v1/messages**：`tool_result` 里的图片块（base64 source）此前被静默丢弃（Claude Code 截图类工具结果模型看不到），现在同样转 `image_url` data URL 透传；单一文本块保持裸字符串折叠

效果：Codex / Claude Code 看图成本从约百万 token/张降到正常图片计量。

## v1.16.0（2026-10-25）

### 修复：/v1/responses 与 /v1/messages 透出思维链与缓存计量（计量失真修复）

三路对照实测（同一网关同一模型）：chat 路径明明白白报 `reasoning_content`、`completion_thinking_tokens`、`prompt_cache_hit_tokens`，而 Responses / Anthropic 两条适配路径把 reasoning 与缓存字段全部吞掉 —— `reasoning_tokens` 恒 0、`cached_tokens` 恒 0，Codex / Claude Code 里看到的用量与成本偏小，DeepSeek 前缀缓存省下的钱完全看不见。上游把一切都给了，是适配层翻译 schema 时漏字段。

**/v1/messages（Anthropic）**：

- 思维链以 thinking 块透出：`content_block_start {type:"thinking"}` + `thinking_delta` 增量，关块补 `signature_delta`（空串占位 —— 入站侧丢弃 thinking，无可验签名场景）；text / thinking / tool_use 三类块互斥自动切换
- `usage.cache_read_input_tokens` ← `prompt_cache_hit_tokens`、`usage.cache_creation_input_tokens` ← `prompt_cache_write_tokens`（流式随 `message_delta` 下发，非流式随顶层 usage）
- `output_tokens` 透传 `completion_tokens`（实测口径 total = prompt + completion，thinking 已计入，无需另加）

**/v1/responses（OpenAI Responses）**：

- `output[]` 补 `{"type":"reasoning","summary":[{"type":"summary_text",...}]}`（思维链原样作为 summary 透出）；流式对应 `reasoning_summary_part.added → reasoning_summary_text.delta → …done` 事件序列；**是否输出由请求的 `reasoning.summary` 决定**（`none` / 缺省不发，对齐官方语义）
- `usage.output_tokens_details.reasoning_tokens` ← `completion_tokens_details.reasoning_tokens`
- `usage.input_tokens_details.cached_tokens` ← `prompt_cache_hit_tokens`

**/v1/chat/completions** 不动（已经是全的）。适配层新增请求级状态（`forRequest`）：stream 翻译器与非流式翻译共享请求的 summary 设置。

## v1.15.0（2026-10-25）

### 模型付费回退：免费额度用尽自动切付费兄弟型号（默认开启）

WorkBuddy 国际版的免费模型（如 `global:deepseek-v4.1-flash`，x0.00）额度用尽后，上游报 6004 模型级限流；官方客户端此时会自动切到同名付费兄弟型号（`deepseek-v4.1-flash-sg`，x0.03）继续可用。此前网关没有这个回退：免费额度一耗尽，所有全球号被模型级锁住（6004），请求直接失败到上游重置。

本次对齐官方行为：

- 选号时若整个池子对某模型模型级阻塞（6004 这类），且上游目录存在 `<model>-sg` 付费兄弟型号，自动改用回退型号重选一次；响应的 `model` 字段如实回显实际服务的型号，计费按回退型号的真实倍率
- 只回退一次；回退型号也被锁时按既有 `400 model_unavailable` 口径收场，不做 `-sg-sg` 链式递归
- 请求流水行的模型列、用量与成本账本均按实际服务的回退型号记录

配置（面板保存后热生效）：

- `pool.model_fallback_enabled`：默认 `true`
- `pool.model_fallback`：自定义映射，键 `"realm:model"`、值同域目标裸模型名；值空串或指向自身 = 禁用该模型的回退；未命中的模型仍走内置 `-sg` 规则

已在真实环境验证：免费版被 6004 全池锁住时请求自动落到 `-sg`、日志留痕（`model fallback model=X -> Y`）、余额按 `-sg` 倍率扣减。

**升级说明**：无破坏性变更，默认开启；不想要回退行为时把 `pool.model_fallback_enabled` 设为 `false`。

## v1.14.2（2026-10-25）

### 修复：SSE 负载缺 `data:` 前缀（Codex 全事件被丢弃的根因）

`/v1/responses` 与 `/v1/messages` 的 SSE 事件此前把 JSON 裸写在 `event:` 行后（无 `data:` 前缀）。按 SSE 规范（WHATWG），裸行会被 eventsource 解析器当未知字段丢弃、事件以**空 data** 派发 —— curl 与子串断言都测不出，只有真实 eventsource 客户端暴露：codex 0.164 实测 `stream disconnected before completion: stream closed before response.completed`。经 socat 抓包 + 对照 codex-rs 源码（`ResponsesStreamEvent` / `see_event_completed_failed`）定位。

- 出站事件负载统一写入 `data:` 字段；流式端到端测试补 `event: …\ndata: ` 断言防回归
- Anthropic 适配层容忍 `messages` 里 `role:"system"`（Claude Code 实测形态，尽管规范要求 system 走顶层参数）

修复后容器内真实 `claude`（2.1.309）与 `codex`（0.164.0）CLI 双双端到端跑通。

## v1.14.1（2026-10-25）

- `/v1/models` 接受 `x-api-key` 鉴权（Anthropic SDK 标准形态），与 Bearer 等效
- 鉴权失败的错误形状语义固定：`/v1/messages` 系恒 Anthropic 形状（Claude Code 不总发 `anthropic-version` 头，不能拿头的有无判协议）；形状分流仅用于 `/v1/models` 这一双协议共享端点

## v1.14.0（2026-10-25）

### 多协议端点：Codex / Claude Code 直连（无需外层协议转换器）

- **`POST /v1/responses`**（OpenAI Responses）：instructions / input 项 / function 工具 / `reasoning.effort` / `max_output_tokens`；流式事件 `response.created → output_text.delta → function_call_arguments.delta → response.completed`（含 usage），error 帧 → `response.failed`
- **`POST /v1/messages`**（Anthropic Messages）：system 块 / 文本与图片 / `tool_use`↔`tool_result` / `tool_choice`（`any`→`required`）/ `stop_sequences`；流式 `message_start → content_block_delta(text/input_json_delta) → message_stop`；`x-api-key` 与 Bearer 双鉴权形态
- `POST /v1/messages/count_tokens`：本地粗估（chars/4），不打上游
- `/v1/models` 带 `anthropic-version` 头时返回 Anthropic 列表形状

架构：请求翻译成 chat 形态走既有 `chatCompletions` 管道，`ResponseWriter` 包装器把出站实时翻译回目标协议 —— 选号 / 会话粘性 / 熔断冷却 / 用量统计 / 原生工具标记修复零改动全继承。模型名不映射，客户端需使用网关模型名（`cn:` / `global:` 前缀）。

## v1.13.1（2026-10-25）

### 修复：账号池表格整表空白（面板）

`app.js` 的 `rateLimitMeta` 双时钟分支（`until < reset_at`，issue #171 问题二引入）对未声明变量 `detail` 赋值；文件顶部 `'use strict'` 下抛 `ReferenceError`，`renderAccounts` 在 tbody 赋值前中断，异常又被 `loadOverview` 的静默 catch 吞掉 —— 表现为统计卡正常、账号表格空白、无任何报错。任一账号挂 6004 模型级限流且命中双时钟条件即复现。

- 补 `let detail;` 声明
- `TestAppJSRateLimitMeta` 测试沙箱补 `'use strict'` 前缀对齐浏览器真实执行环境（此前切片求值不带它，裸赋值只隐式建全局，测试对这类回归全绿）
