# 真实网关接线契约与验收状态

已批准的真实接入默认策略如下：

- 默认 `FLOW_ROUTER_MODE=live`，origin 缺省为 `https://api.wangjun.fun`；
  `FLOW_ROUTER_ORIGIN` 只覆盖根 origin。`FLOW_ROUTER_MODE=demo` 显式选择
  隔离演示，`make dev` 强制 demo；未知模式拒绝启动，live 失败不得静默回落。
- live 由 `internal/adapter/gatewayhttp` 实现 `ports.Gateway`，由
  `internal/adapter/keystore.NewForNamespace` 将令牌对写入 MyGo Secrets；
  存储键按规范化 origin 的 SHA-256 命名空间隔离。demo 继续使用
  `fake` + `memstore`。
- HTTP 适配器是纯传输层：Bearer 注入、有界编解码、信封/DTO 映射与错误
  分类在这里完成；刷新、单飞、先 Save 再重试仍只由 app 负责。
- 请求体/响应体分别限制为 1 MiB / 4 MiB，单次 HTTP 预算 30 秒；不跟随
  redirect，不在适配器内重试，尤其不自动重试写操作。
- 支付经 `Billing.CreateOrder/CreateOrderPayment/Order` 三个端口接入：创建订单
  金额取目录价，发起支付返回收银台链接/二维码/过期时刻/serverTime（app 用
  serverTime 校时对齐过期倒计时），app 按 3s 轮询订单到账并刷新余额/积分/权益；
  写操作不重试，demo 由 fake 模拟（查询第二次起返回已支付并幂等结算 —— 订阅
  类替换订阅+周期积分、加油包/充值积分落入批次，余额与 entitlement 真实变化）。
  余额充值支持 ¥10–¥10,000 整数元自定义金额：orderType 5 传 `amountCents`（须整百，
  packId 可不传），越界/非整百业务错误 3037「充值金额非法，最低 10 元」，积分按
  最低价在售充值条目费率换算。
  Agent 同步在 live 写 jushu/workbuddy/codex
  全局配置（明文只来自本机 `KeyVault`），demo 写 `<用户数据目录>/agent-home/`。

**当前工作树状态**：`main.go` 已接入默认 live / 显式 demo 装配，
`Makefile` 的 `dev` 已强制 demo；`gatewayhttp` 提供 origin 校验与有界传输，
keystore 提供 origin 命名空间。`make ci-router` 与 `make race` 均通过，含本地
HTTP fixture，不连接真实网关、未读取真实凭据。尚未打包或物理走查，也未对
真实部署做端到端验收。

## 1. 信封、traceId 与非 2xx 例外

- 管理端业务接口（`/api/v1/*`）的业务成功/失败通常均为 **HTTP 200**；
  `code ≠ 0` 表达业务失败。不能把这条规则推广到 relay 或框架级错误。
- 成功信封：`{ code: 0, status: "success", message, data }`；分页接口
  `data` 为数组，信封另带 `total/currentPage/pageSize` → 装配
  `billing.Page[T]`。
- 业务失败信封字段为 camelCase **`traceId`**（不是 `trace_id`），映射为
  `ports.NewBusinessError(code, message, traceId)` / `Error.TraceID`。
- **code 5003/5004/5005 → `KindUnauthenticated`**（`ports.ErrUnauthenticated`
  哨兵）：由 app 按身份与被拒版本单飞刷新一次，Save 成功后重试原请求
  **恰好一次**；已尝试的刷新失败使对应身份/版本失效。适配器不参与刷新。
- **relay HTTP 401 是协议原生异常**：`/v1/models` 与 relay 共用鉴权
  中间件，JWT/API Key 鉴权失败时返回 `error.type=authentication_error`
  的协议原生错误体，而非
  管理端信封。它必须归类为 `KindUnauthenticated`，不能因缺少 `code` 或
  HTTP 非 200 误归为 `KindUnavailable`。
- 已识别的 relay 429 限流响应按业务错误保留可展示文案；其余非 2xx
  （含 redirect、404/405/413、代理/服务端 5xx）归为 `KindUnavailable`。
  网络错误、超时、编码/解码失败与超限响应同样归为不可用；3xx 不跟随。
- 原始传输错误不得带入用户文案或日志输出，错误链只保留安全原因；
  traceId 只从响应解析，不拿本地请求 ID 冒充网关 traceId。

## 2. 端点接线表

下表是端口到网关路由的映射，路径与 DTO 已对照 `flow-gateway` controller /
schema；它说明客户端契约，不等于已通过真实环境端到端验收。

| 端口方法 | HTTP | 端点 | 请求 → 响应 data |
|---|---|---|---|
| `Auth.Login` | POST | `/api/v1/auth/login` | `{userName, password}` → `{token, refreshToken}` |
| `Auth.Register` | POST | `/api/v1/auth/register` | `{userName, email, password, code}` → 空 |
| `Auth.SendRegisterCode` | POST | `/api/v1/auth/register/send-code` | `{email}` → 空 |
| `Auth.Refresh` | POST | `/api/v1/auth/refresh` | `{refreshToken}` → `{token, refreshToken}`（轮换） |
| `Auth.Logout` | POST | `/api/v1/auth/logout` | `{refreshToken}` → 空 |
| `Auth.Me` | GET | `/api/v1/auth/me` | → `MeResponse`（嵌入 user 字段 + `subscription`） |
| `Auth.ChangePassword` | POST | `/api/v1/user/change-password` | `{oldPassword, newPassword}` → 空 |
| `Billing.Balance` | GET | `/api/v1/billing/balance` | → `BalanceResponse` |
| `Billing.Credits` | GET | `/api/v1/billing/credits` | → `CreditSummaryResponse` |
| `Billing.Usage` | GET | `/api/v1/billing/usage?currentPage&pageSize&startTime&endTime` | → 分页 `UsageItem[]`；**单页上限 100**（见 §2.1） |
| `Billing.Plans` | GET | `/api/v1/billing/plans` | → `PlanItem[]` |
| `Billing.Packs` | GET | `/api/v1/billing/packs` | → `PackItem[]`（`kind`：`pack`/缺省为加油包，`recharge` 为余额充值） |
| `Billing.CreateOrder` | POST | `/api/v1/billing/order` | `{orderType:1|2|3|4|5, planId?, packId?, amountCents?}`（1/2/3 订阅类传 planId，4 加油包/5 余额充值传 packId；orderType 5 传 `amountCents > 0` 为整数元自定义金额充值（分，须整百，范围 1000–1,000,000 即 ¥10–¥10,000），packId 可不传，越界/非整百业务错误 3037「充值金额非法，最低 10 元」，积分按最低价在售充值 SKU 费率换算）→ `{orderId, orderType, planId?, packId?, amountCents, payStatus:"pending", createdAt}` |
| `Billing.CreateOrderPayment` | POST | `/api/v1/billing/order/:orderId/pay` | → `{orderId, orderType, amountCents, payUrl, payQrcodeUrl, payExpireAt, serverTime}`；业务错误如 3033 支付渠道未配置、3036 订单不可支付 |
| `Billing.Order` | GET | `/api/v1/billing/order/:orderId` | → `{orderId, orderType, planId?, packId?, amountCents, payStatus:"pending"\|"paid"\|"failed", payChannel, channelStatus, payUrl?, payQrcodeUrl?, payExpireAt?, paidAt?, createdAt}` |
| `APIKeys.List` | GET | `/api/v1/apikey/list?currentPage&pageSize` | → 分页 `ApiKeyItem[]`；适配器按 100 条/页聚合，最多 10,000 条 |
| `APIKeys.Create` | POST | `/api/v1/apikey/create` | `{name, description, creditLimit?, expireAt?, platformGroupIds}` → `ApiKeyCreateResponse`（`apiKey` 明文仅本次） |
| `APIKeys.Update` | PUT | `/api/v1/apikey/update/:keyId` | 指针字段仅在非 nil 时携带 → 空；端口只返回 `error`，app 成功后刷新列表 |
| `APIKeys.Revoke` | POST | `/api/v1/apikey/revoke/:keyId` | → 空 |
| `APIKeys.Delete` | DELETE | `/api/v1/apikey/:keyId` | → 空 |
| `Catalog.Models` | GET | `/v1/models`（**无 `/api` 前缀**，JWT 鉴权） | → `MemberModelItem[]` |

### 2.1 分页口径

- **`/billing/usage` 单页上限 100**（`billing/usage_log_repository.go` 的
  `maxUsagePageSize`；`normalizeUsagePageParams` 归一：`page ≤ 0 → 1`、
  `pageSize ≤ 0 → 20`、`> 100 → 100`），响应回显**生效值**——装配
  `billing.Page` 时 `CurrentPage/PageSize` 必须取响应值，不得回显请求值。
- 端口 `Billing.Usage` 保持分页透传，不在适配器内聚合；需要全量的调用方
  （如总览页逐日聚合）必须自行按页循环（`adaptertest.fetchAllUsage` 是
  参考实现）。
- `/apikey/list` 的网关 pageSize 虽无 100 上限，客户端仍主动按 100 条/页
  读取，最多 100 页 / 10,000 条；总量变化、回显不一致、条数不符、重复 Key
  或超过上限均明确失败，不发布部分列表。
- 全量聚合不是无限循环：总览读取同样最多 100 页 / 10,000 条；总量变化、
  分页回显异常、重复页、提前空页或超过上限均明确失败，不发布部分聚合。
  写操作不因分页/刷新在适配器内重试；app 只在 Update 成功后另发列表刷新。

时间口径（与网关 DTO 注释一致）：

- `Subscription.startAt/expireAt`（余额页/Me）是 `"2006-01-02 15:04:05"`
  展示文本，**无时区**，只许展示；机器判定一律用
  `entitlement.expireAt`（RFC3339 含时区）。
- `Usage.startTime/endTime` 为 RFC3339，start 含端点、end 不含（半开）；
  start ≥ end 或格式非法网关返回业务错误，客户端不得静默放大。
- API Key 的 `expireAt` 为 RFC3339；创建/更新留空 = 网关兜底 2099-12-01。

## 3. 接线 Checklist

1. **[已接线，待验证]** `internal/adapter/gatewayhttp.New(origin)`
   实现 `ports.Gateway`，经 `ports.AccessTokenFrom(ctx)` 注入 Bearer，并
   完成有界信封、分页与 DTO 映射；`main.go` 的 live 分支已使用该适配器。
2. **[已实现]** 会话协调（令牌注入、单飞刷新、失败重试一次、先持久化）
   住在 app 层（`internal/app/session.go` 的 `App.call` / `App.callBound`）。
   适配器只消费 ctx 中的令牌并映射错误；app 通过 `ports.IsUnauthenticated`
   处理管理端 5003/5004/5005 与 relay 401。权威规则见 architecture §7。
3. **[已接线]** `keystore.NewForNamespace(mygo.Secrets,
   normalizedOrigin)` 提供 origin 隔离的 `ports.TokenStore`；同后端下
   不同 origin 不复用/清除彼此会话。不得静默回退到 memstore 或明文文件；
   live 的安全存储失败必须显式报错。
4. **[已实现]** `System` 由 `internal/adapter/system` 桥接 MyGo；目录选择
   在后台执行，`Dispatcher.Update` 在 `App.Bind` 中转发 `win.Update`。
5. **[已接线，自动化验证通过]** `Makefile` 的 `dev` 强制
   `FLOW_ROUTER_MODE=demo`，打包入口默认 live；`main.go` 读取
   `FLOW_ROUTER_ORIGIN` 并拒绝未知模式/非法 origin。组合配置由单测验证；
   未连接真实网关或物理走查。
6. **[待验证]** 为 HTTP 适配器复跑 `adaptertest.RunGatewayContract`：使用
   契约桩或隔离测试网关，不能拿真实用户凭据或真实 home 下的 Agent 目录做测试。
   写操作契约须确认适配器零重试，Update 只返回 error，列表刷新由 app 负责。
7. **[已接线，真实 home 端到端待人工验证]** `AgentTarget` 已由
   `internal/adapter/agentcfg` 实现并在 `main.go` 装配：live 写 8 个 Agent 的全局配置，
   demo 写 `<用户数据目录>/agent-home/`。
8. **[已接线]** 支付订单三端点（CreateOrder/CreateOrderPayment/Order）已实现
   于 `gatewayhttp` 与 `fake`；订单契约 `adaptertest.RunOrdersPaymentContract`
   在 fake 与本地 HTTP 夹具上双跑通过。真实网关端到端待验证。

## 4. 未集成边界与后续确认

1. **Agent 同步真实全局配置契约。** 适配器实现单目标 `Inspect/Plan/Apply`、冲突裁决、
   revision 两段重读校验、哈希所有权与 `.bak` 备份。页面为 8 个 Agent 每行一个开关，
   开关态由 `~/.flow-router/agent-sync.json` 的连接记录派生；进页一次后台 IO 覆盖全部目标
   Inspect（互不影响）并同批读取连接记录。打开开关即一次后台流水线：读明文 → Plan →
   空预览短路/冲突阻断（勾选该行「允许覆盖未托管配置项」后重开可替换）→ Apply →
   登记连接记录；关闭只要求登录态（不校验密钥/模型/明文、不读保险库），以 `Models=nil` 空明文
   执行且只产生删除，移除仍托管条目并删除连接记录。
   没有预览弹窗、确认弹窗与会话历史；plan/apply 失败行内显示「写入失败，未自动重试：…」、
   持久化失败单独提示，不重试。任一写入/检查进行中其余开关禁用；已提交的写入不因离页取消。
   明文只由 app 在开关流水线的后台闭包中从本机 `KeyVault.Get` 读取一次并经
   `AgentSyncRequest.APIKey` 传入，适配器只写入目标配置
   及旧配置备份，绝不回读网关推导明文，也不得写进 `state.json`（只存哈希）、日志、
   连接记录文件或行内错误/notice/opErr。Plan 返回的 `Files[].Content` 原文只在同一后台闭包
   内消费，绝不写回主线程。本机无密文的 Key 行内报错「该密钥明文不在
   本机，无法同步到 Agent」；用户可在本页补录明文，经 `saveAgentSyncSecret` 校验
   `KeyPrefix` 前缀后在后台 `KeyVault.Put` 写入保险库（明文不进主线程状态），网关
   不再回传明文。各 Agent 的格式、冲突单元与 codex 文本级逐字节保留规则
   以 `docs/architecture.md` §10 为准；demo 用 `agent-home` 与 fake origin 隔离。
   自动化测试只用临时目录与 `portstest` 桩，live 真实 `$HOME` 与真实客户端
   加载配置尚未做端到端验收。
2. **按日聚合仍由客户端完成。** 当前用户侧 `billing/controller.go` 只有
   `/billing/usage` 明细分页，没有按日聚合路由；总览逐日曲线由
   `billing.CreditsByDay` 聚合，调用方按 §2.1 的有界分页取全量。是否新增
   网关聚合端点待产品与后端确认，当前客户端不依赖它。
3. **[已核实] 多端登录的刷新令牌互踢问题**（依据
   `flow-gateway/internal/modules/auth/service.go` 的 `Refresh`）：
   - 正常轮换只吊销旧刷新令牌本身；多端登录各自持有独立刷新令牌，
     **互不影响**；
   - 登出后的重放只做幂等拒绝（不收会话，不影响其他设备）；
   - **复用一个已轮换过的刷新令牌**判定为令牌泄露，`ResetUserSessions`
     收掉该用户在**所有端**的会话；并发轮换冲突返回业务码 **1017**
     （刷新令牌已被使用）。
   由此得出对客户端（HTTP 适配器与现有 app 会话层共同遵守）的三条硬规则：
   - **(a) 刷新必须单飞**：并发多个请求同时认证失效时只发起一次 refresh，
     其余等待复用同一结果，避免并发消费同一刷新令牌互踩（先例：
     `flow-site/src/utils/request.ts` 的 `refreshInFlight`）；
   - **(b) 先持久化再做任何其他请求**：拿到新令牌对后先写 `TokenStore`，
     再放行重试或发起新请求——中途崩溃也不能落回旧令牌；
   - **(c) 刷新失败（含网络错误）不得用旧令牌自动重试**，直接转为重新
     登录——服务端可能已经轮换成功，重试等于复用已轮换令牌，会触发
     泄露处置把所有端踢下线。
4. 契约套件对真实网关的运行方式待定：优先使用隔离测试网关或录制回放
   fixture；若必须使用测试租户，需单独批准种子账号与数据清理范围。不得
   使用真实用户凭据；适配器测试不得把真实 home 下的 `~/.jushu`、`~/.workbuddy`、
   `~/.codex` 作为目标。
