# flow-router 架构

本文是 flow-router 分层与并发模型的**单一权威**。规则表改动必须与
`internal/archtest/scan_test.go` 的 `rules` 同步（archtest 会强制执行）。

## 1. 定位

flow-router 是 LLM 中转网关的桌面用户控制台，使用 `go.mod` 固定的
MyGo v0.11.1 与 Go 1.27.4。原生 UI 为 GPU 绘制，无 webview、无 Bun/Node；
普通测试与构建禁用 cgo，竞态检查除外。本项目独立于 `flow-desktop` 与
`flow-core`。模块：总览 / 消耗账单 / API Key 管理 / Agent 同步 / 系统管理
（个人信息、订阅管理、关于与更新），另有登录注册。

运行模式缺省为 **live 真实 HTTP 网关**：默认 origin
`https://api.wangjun.fun`，可由 `FLOW_ROUTER_ORIGIN` 覆盖；会话经
`keystore.NewForNamespace` 按规范化 origin 的 SHA-256 命名空间隔离写入
MyGo Secrets。
`FLOW_ROUTER_MODE=demo` 显式选择 fake + memstore，`make dev` 强制 demo。
真实网关失败不得静默回退到演示数据。支付经订单三端口接入（创建订单 →
收银台链接/二维码 → app 按 3s 轮询到账，demo 由 fake 模拟，写操作不重试）；
Agent 同步在 live 写
jushu/workbuddy/codex/kimi-code/opencode/minimax-code/qoder/zcode 八家全局配置（明文只来自本机 `KeyVault`），在 demo 写
`<用户数据目录>/agent-home/` 隔离 home（§10）。

**当前工作树装配状态**：`main.go` 已按模式装配 `gatewayhttp` + 命名空间
keystore 或 `fake` + `memstore`，`Makefile` 的 `dev` 已强制 demo。`make ci-router`
与 `make race` 通过；使用本地 HTTP fixture，未连接真实网关或读取真实凭据，
不代表真实部署端到端验收。

## 2. 分层与依赖规则

```
main.go（模块根，package main）
    │  装配：构造 adapter 实现 → 经 ports 注入 app.New → 开窗 → App.Bind/Start
    ▼
internal/app        编排层：App 唯一所有者、会话协调（call/单飞刷新）、
    │               根视图、页面路由、异步加载（Loaded/Load）
    ▼
internal/views      视图层：按业务模块拆分的 UI 构建函数（纯投影）
    │               kit（共享组件+图标）/ shell（外壳）/ auth（登录注册）/
    │               overview / billing / apikeys / agentsync / settings
internal/ports      端口层：外部能力接口（app/views 依赖接口，不认实现）
internal/domain     领域层：领域模型与纯业务规则（各层的公共语言）
internal/adapter    适配层：ports 的具体实现（只向下依赖）
    │               gatewayhttp（live 纯传输）/ fake（演示网关）/
    │               keystore（mygo.Secrets + origin 命名空间）/
    │               memstore（demo 内存 TokenStore）/
    │               system（MyGo 桌面能力）/ agentcfg（八家全局 AgentTarget）/
    │               updatefeed（MyGo 更新源：GitHub/Gitee 双镜像与偏好持久化）/
    │               adaptertest（契约套件）
internal/archtest   架构门禁（仅 _test.go，随 go test 执行）
```

依赖规则（标准库对所有层开放；`_test.go` 与生产文件同规则，仅额外放行
所在目录同层包与 `testing` 这类标准工具包）：

| 包 | 允许 import internal | 允许 import mygo | 其他约束 |
|---|---|---|---|
| `domain` | 无 | 否 | —— |
| `ports` | `domain` | 否 | —— |
| `views` | `domain`、`ports` | 仅 `mygo/ui` 子树（含 `ui/chart`） | 禁 IO 包 |
| `app` | `domain`、`ports`、`views` | 是 | —— |
| `adapter` | `domain`、`ports` | 是 | 禁 `views`/`app` |
| 根 `main.go` | `app`、`adapter` | 是 | 装配点 |
| `archtest` | 无 | 否 | 仅标准库（go/parser 等） |

补充规则：

- **同层互助**：同一层内部的互相引用放行（层内子包共享代码）。
- **未登记层一律报错**：新增 `internal/<x>` 子包必须先登记规则表再使用；
  宁可门禁报错逼着登记，也不静默放行。Agent 同步适配器目录另由 `scan_test.go`
  的 `agentSyncAdapters` 锚点登记（当前为 `agentcfg`），统一受 `adapter` 层规则约束。
- **禁止名为 `ui` 的 internal 包**：会与 `github.com/egoist/mygo/ui` 撞名。
- **视图禁 IO**：`os`、`io`（含 `io/fs`/`io/ioutil`）、`net`（含
  `net/http`）、`bufio` 在 views 层被禁；网络与磁盘访问必须经 ports。
- **第三方依赖**：任何层 import 非 std / 非 mygo / 非 internal 的包都会
  报错；确需引入时先评审再改规则表。当前唯一登记项：`adapterThirdParty` 允许
  `internal/adapter/agentcfg` 引入 `gopkg.in/yaml.v3`（MiniMax Code 的 `config.yaml`
  需要保留注释的 Node 级 YAML 读写）。
- **testdata 跳过**：按 Go 惯例，`testdata` 目录不参与扫描。

体量门禁（与 flow-core 同数值，测试文件全豁免）：

| 门禁 | 上限 |
|---|---|
| 单目录生产 `.go` 文件数 | 15 |
| 单文件有效行（非空、非注释） | 500 |
| 单目录直接子目录数 | 12 |

## 3. 并发模型

1. **视图在主线程读状态**。MyGo 每帧在主线程调用 `App.View`；状态就是
   `internal/app.App` 结构体，视图是它的纯投影。
2. **一切状态写入都在主线程**。控件绑定指针、点击回调天然在主线程执行；
   主线程之外不得写 App。
3. **后台 goroutine 不碰状态**。它们调用 ports 做 I/O，完成后经
   `win.Update(func(){ ... })`（App 内为 `publish`）把结果发布回主线程
   （异步，随后重建视图）。项目当前没有 `mygo.RunOnMain` / `Invalidate`
   轮询链路，不得把结果直接写入后台 goroutine。源头失效（切换页面、登出、
   会话变化）时要取消旧任务或丢弃过期结果；`Loaded` 按世代号与 epoch
   丢弃，Agent 同步另按操作代次复核（见 §7、§8、§10）。

**主线程外例外仅限协调单元**：`tokMu` 保护的令牌与单调 `sessionEpoch`、
`storeMu` / `durableEpoch`、`refreshMu` / flight 表，以及独立互斥锁保护的
`agentIOCancel` 取消函数可在主线程外读写（`app/session.go`、
`app/agent_sync_io.go`）。页面数据与 UI 状态仍只由主线程写。调用、恢复、
登录与加载在发起时绑定 epoch；令牌轮换不换 epoch，登出/新登录/会话失效会
换 epoch。UI 线程只做短锁状态变更，绝不持锁等待 TokenStore 或网络；后台
结果经 `publishIf` 投递，并在 dispatcher 回调**执行时**再次核对 epoch。

## 4. 状态与构建期值的边界

- App 状态里只放应用数据、widget 状态（如列表滚动状态）与 `ui.Handle`
  （持久控件身份）。
- 禁止存放 `ui.Element` 等只在单个构建帧内有效的值；`go tool mygo vet`
  会拦截这类错误，`make vet` 每次都会跑。
- 一个构建帧可以包含多次 build pass；元素在下一帧前过期，持有即悬垂。

## 5. 主题

根视图每帧开头调用 `applyBrandTheme`（`internal/app/theme.go`）：以当前
帧主题（自动跟随系统深浅色）为底 `WithAccent` 换品牌强调色后 `SetTheme`。
每帧重新推导是官方模式，系统外观变化自动生效；品牌强调色取值与
flow-desktop 默认主题一致（浅色 `Oklch(0.25, 0.003, 80)`，深色
`Oklch(0.78, 0.003, 80)`）。

## 6. 端口清单

`internal/ports` 声明对外能力接口。**访问令牌经 ctx 传递
（`ports.WithAccessToken`），`Refresh` 与 `Logout` 显式接收刷新令牌；
刷新协调与登录态失效处理由 app 层负责**。本地 `TokenStore` / `System` /
`AgentTarget` 按各自契约接收参数（接线清单见 `docs/api-layer-plan.md`）。

网关错误统一为 `*ports.Error`，Kind 三态：`KindBusiness` 业务拒绝 /
`KindUnauthenticated` 未登录（`ErrUnauthenticated` 哨兵）/
`KindUnavailable` 网关不可达（`ErrUnavailable` 哨兵）。分类不能只看 HTTP：

- `/api/v1/*` 管理端业务错误通常为 HTTP 200 + `code ≠ 0`；错误 trace 字段为
  camelCase **`traceId`**，适配器将其写入 `Error.TraceID`。
- 5003/5004/5005 归为未登录；relay 的 `/v1/models` 鉴权失败使用协议原生
  **HTTP 401**，同样归为未登录，不能按非 2xx 一律归为不可用。
- 已识别的 relay 429 限流响应归为业务拒绝；其余非 2xx、网络错误、超时、
  编解码失败归为不可用。redirect 不跟随，3xx 也归为不可用。
- 适配器不重试任何请求，尤其不重试写操作；只有 app 的认证恢复路径可在
  刷新成功后重试原请求恰好一次。

**live 传输边界**：`gatewayhttp` 只从 `ports.AccessTokenFrom(ctx)` 读取
令牌并注入 Bearer，负责请求/响应 DTO、分页与错误映射；不读取 TokenStore、
不刷新、不重试、不持有 App 状态。请求体上限 1 MiB、响应体上限 4 MiB，
单次 HTTP 预算 30 秒且尊重更短的上游 deadline。origin 必须是根 URL；
HTTPS 用于真实环境，HTTP 仅允许 loopback。`APIKeys.Update` 只返回 error，
成功后由 app 刷新列表。用量分页保持端口透传，单页最多 100；总览聚合另有
100 页 / 10,000 条硬上限。API Key 列表同样按 100 条/页、最多 10,000 条
读取；异常分页不得伪装成完整数据。

| 端口 | 方法 | 网关端点 |
|---|---|---|
| `Auth` | `Login` | POST `/api/v1/auth/login` |
| | `Register` | POST `/api/v1/auth/register`（不自动登录） |
| | `SendRegisterCode` | POST `/api/v1/auth/register/send-code` |
| | `Refresh` | POST `/api/v1/auth/refresh`（轮换令牌对） |
| | `Logout` | POST `/api/v1/auth/logout` |
| | `Me` | GET `/api/v1/auth/me`（含当前订阅） |
| | `ChangePassword` | POST `/api/v1/user/change-password` |
| `Billing` | `Balance` | GET `/api/v1/billing/balance` |
| | `Credits` | GET `/api/v1/billing/credits` |
| | `Usage` | GET `/api/v1/billing/usage`（分页 + 半开时间区间） |
| | `Plans` | GET `/api/v1/billing/plans`（公开，不含 free 档） |
| | `Packs` | GET `/api/v1/billing/packs`（公开，`kind=recharge` 为余额充值条目） |
| | `CreateOrder` | POST `/api/v1/billing/order`（orderType 1/2/3 传 planId，4/5 传 packId，写操作不重试） |
| | `CreateOrderPayment` | POST `/api/v1/billing/order/:orderId/pay`（收银台链接/二维码/过期时刻/serverTime 校时） |
| | `Order` | GET `/api/v1/billing/order/:orderId`（支付轮询） |
| `APIKeys` | `List` | GET `/api/v1/apikey/list` |
| | `Create` | POST `/api/v1/apikey/create`（明文仅本次返回） |
| | `Update` | PUT `/api/v1/apikey/update/:keyId`（指针三态） |
| | `Revoke` | POST `/api/v1/apikey/revoke/:keyId` |
| | `Delete` | DELETE `/api/v1/apikey/:keyId` |
| `Catalog` | `Models` | GET `/v1/models`（JWT 鉴权，需登录） |
| `AgentTarget` | `Inspect/Plan/Apply` | 本地 Agent 配置目标；live 写全局配置，demo 写 `agent-home`（§10） |
| `TokenStore` | `Load/Save/Clear` | 本地凭据存储（adapter 实现） |
| `KeyVault` | `Get/Put/Delete` | 本地 API Key 明文保险库，按 keyID 索引，仅来自创建响应，不回读网关（adapter 实现） |
| `System` | `PickDirectory/WriteClipboard/OpenExternal/UserDataDir` | 桌面系统能力（adapter 实现） |
| `ports.Updater` | `LoadPrefs/Enabled/Check/AutomaticChecks/SetAutomaticChecks/LastCheck/AvailableVersion/Mirror/SetMirror` | 应用更新检查、镜像与自动检查偏好；`LoadPrefs` 只能后台 goroutine 调用，`Check` 主线程调用 |
| `ports.UpdateSource` | `Manifest/Open` | `mygo.Updater.SetSource` 的 manifest 与资产来源（网络 IO 仅后台 goroutine；只做传输，验签归 MyGo） |
| `Dispatcher` | `Update` | 主线程投递（生产为 `mygo.Window.Update`） |

`Gateway` 为 `Auth + Billing + APIKeys + Catalog` 的聚合端口。live 实现为
`internal/adapter/gatewayhttp`，demo 实现为 `internal/adapter/fake`（内存
数据、确定性种子）；行为契约由 `internal/adapter/adaptertest.RunGatewayContract`
锁定，两种实现都必须复跑同一套契约。其余适配器：

- `memstore`：demo 的内存 TokenStore / KeyVault，重启后不保留会话与明文。
- `keystore`：`ports.TokenStore` 与 `ports.KeyVault` 的 `mygo.Secrets` 适配，
  串行化同一条记录的读写；`NewForNamespace` 按规范化 origin 隔离会话，
  `NewVaultForNamespace` 用同一命名空间保存 `apikeys.v1` 明文 map（上限 64 条，
  单条明文 ≤ `mygo.MaxSecretSize`，坏 JSON 报错且不覆盖）。必须显式传入后端，
  不得回退明文文件；live 入口的装配状态见 §1。
- `system`：MyGo 桌面能力（目录选择 / 剪贴板 / 外链 / 用户目录）；
  `Dialog.Open` 阻塞，只能从 goroutine 调用。
- `agentcfg`：`ports.AgentTarget` 的 jushu/workbuddy/codex/kimi-code/opencode/minimax-code/qoder/zcode 八家实现，已在
  `main.go` 装配；live 写全局配置，demo 写注入的 `agent-home`，所有权状态写
  应用数据目录（§10）。
- `updatefeed`：`ports.UpdateSource` 与 `ports.Updater` 实现，已在 `main.go`
  装配（`mygo.Updater.SetSource` + 原生更新插件 `native.New`），提供
  GitHub/Gitee 双镜像选择、失败回退与镜像偏好持久化；只做传输，Ed25519
  签名校验与安装由 `mygo.Updater` 用内嵌公钥完成。关于与更新页状态为设备级
  偏好，不登记 `App.track`、不随登出重置。

测试替身在 `internal/ports/portstest`（app/views 层测试的唯一依赖来源）。

## 7. 会话协调（app 层）

**全部已登录端口调用**走 `App.call` / `App.callBound`
（`internal/app/session.go`），依据 gateway 刷新令牌泄露处置语义遵守：

1. **身份先于令牌**：调用发起时绑定不可复用 `sessionEpoch`。只有同一
   epoch 能使用轮换后的令牌；旧会话的 auth error、refresh 成功/失败、
   持久化清理、UI 回调均不得影响新账号。`publishIf` 在执行回调时复核。
2. **按身份+被拒版本单飞，恰好重试一次**：认证失效包括管理端
   5003/5004/5005 与 relay HTTP 401；同一 epoch 内用单调
   `tokenVersion` 区分实际发送的令牌对。领跑/加入 flight 前在 `refreshMu`
   内复核身份与当前版本；已经轮换就复用最新对，持有新版本的请求不会误
   加入旧版本 flight。IO 在锁外，不同 epoch 互不阻塞。原请求最多重试
   一次；迟到旧版本的重试 401 不清较新的对。
3. **先 Save 成功再更新内存/重试**：刷新与首次调用、重试分别使用有界
   调用预算，尊重显式上游 deadline；所有 cancel 均 defer/即时接住。首次
   与重试都读取当时同 epoch 最新对，并记住实际使用的版本。
4. **任何已尝试 Refresh 的失败都清理对应身份/版本**：业务/未登录/网络/
   超时/无效对一律不再使用旧刷新令牌。领导者先在锁内原子失效对应版本，
   再删除/关闭 flight 重新开放入口，随后由领导者用新的有界 ctx 清旧持久化
   对并发布提示；等待方取消只退出自身调用。刷新 Save 失败显示「无法保存
   登录状态，请重新登录」；刷新失败显示「登录状态已失效，请重新登录」。

**TokenStore 串行化与 owner**：`storeMu` 覆盖完整 Save/Clear，
`durableEpoch` 记录最后完成存储操作的身份。旧 Clear 只清不高于自身且
不早于 owner 的内容，因此不能覆盖新账号 Save；新登录刚开始但尚未成功
Save 时，旧 Clear 仍会清掉上一账号。UI 不等待该锁。Save 已在途时登出、
迟到清理、旋转 Save 失败均由上述 owner 规则收敛到正确最终状态。

- 未持有令牌时 `call` 直接返回 `ports.ErrUnauthenticated`。
- 单次端口/存储 IO 默认 30 秒；显式上游 deadline 优先。
- `Start()` 恢复：后台 `Load` → 无会话匿名；有会话绑定 epoch，经
  `callBound` 拉 `Me` → 成功进外壳。非认证恢复错误（Load/Me 网络等）
  显示「无法恢复登录状态，请稍后重试」并保留已存对；刷新/Save 失败按
  上节专用提示清对。

**动作语义**（`internal/app/actions.go`）：登录 = 预留新 epoch →
`Auth.Login` → `TokenStore.Save` → `callBound` 拉 `Me` → 进外壳落总览；
注册成功只提示并切回登录模式预填用户名，不自动登录；登出在主线程立即
回匿名并**重置全部页面状态**；读取旧对与推进 epoch 在同一次 `tokMu`
操作内完成，后台先串行清旧持久化对，再对发起时快照的旧刷新令牌做有界
best-effort `Auth.Logout`。远端阻塞不延迟本地 UI 或新登录。给 App 新增
页面状态字段时必须经 `App.track` 登记。

## 8. 异步加载契约（`app/loader.go`）

```go
type Status int // StatusIdle / StatusLoading / StatusReady / StatusError
type Loaded[T any] struct{ /* status, data, err, gen 未导出 */ }
func Load[T any](a *App, st *Loaded[T], fetch func(ctx context.Context) (T, error))
```

- `Load` 在主线程同步置 loading（保留旧数据）、推进世代号并绑定会话
  epoch；`fetch` 经 `a.callBound` 在后台 goroutine 执行，结果经 dispatcher
  发布回主线程。
- dispatcher 回调执行时同时检查 epoch 与 gen；**世代号过期、reset 后 gen
  碰撞或已登出的结果一律丢弃**。所有页面的远端数据都建在 `Loaded`
  上，字段必须经 `App.track` 登记。
- 订阅页一次用户刷新并行获取 Balance/Credits/Plans/Packs 四叶，等待全部
  完成后只发布一个完成回调；逐叶错误和失败时旧数据仍由各 `Loaded` 保留。

## 9. 路由与视图层约定

路由路径常量在 `internal/app/routes.go`（侧边栏导航项 ID 即这些路径）：
`/overview` 总览 · `/billing` 消耗账单 · `/api-keys` API Key 管理 ·
`/agent-sync` Agent 同步 · `/settings/profile` 个人信息 ·
`/settings/subscription` 订阅管理 · `/settings/about` 关于与更新。
`ui.NewRouter(RouteOverview)` 挂在 App 上；出口 switch 逐条分发上述路由 +
未知路径「页面不存在」。

视图层约定：

- **状态全部住在 App**（或 App 登记的子状态结构），视图包只暴露
  `Build(c, st *State, act Actions, ...)` 形态的纯投影函数；副作用仅来自
  点击/提交回调（经 `Actions` 回 app 层）。
- 有状态控件加 `c.Key(...)`（如登录卡 `auth-card`）。
- 登录后外壳（`internal/views/shell`）：侧栏固定 220px，仅高度占满；
  右侧 `RoleMain` 占剩余宽度。账号区与导航同栏，点击账号菜单后在弹层中
  选择个人信息或退出登录；菜单按钮与菜单项支持键盘及 accessible name，
  不得用 `Fill()` 覆盖侧栏固定宽度。
- 登录/注册卡（`internal/views/auth`）：字段级校验错误在用户编辑过
  表单（`State.Touched`）后才展示；服务端错误与成功提示经
  `State.ServerError` / `State.Notice`；验证码重发冷却由状态里的截止
  时刻 + 视图 `c.After` 重绘驱动。
- `main.go` 链接 MyGo zh-Hans 语言资源并调用 `SetLanguages("zh-Hans")`；
  日期控件与系统菜单使用简体中文，区域格式仍遵循系统设置，不调用
  `SetLocale` 持久化用户语言偏好。
- 共享组件一律用 `internal/views/kit`（勿重复造）：`Card`（18 内边距 /
  10 圆角 / 1px 边框）、`PageHeader`、`SectionTitle`、`StatCard`、
  `Tone`+`Badge`（Normal/Success/Warning/Danger/Info 五档语义色，默认固有宽度）、
  `Progress`（0–100）、`Alert`（default/warning/danger + 可选动作）、
  `EmptyState`、`LoadingState`、`ErrorState`（带重试）、`Note`（12px 下限辅助说明）、
  `PaginationBar`、`RefreshButton`、`DangerButton`、`DataAreaHeight`、
  `CopyButton`（回调交文本，不直接碰剪贴板）、`DemoBanner`（演示模式提示条）、
  `Monogram`（无品牌图标 Agent 的首字母占位徽标）。
  图标为 Lucide SVG（ISC 许可）内嵌于 `kit/icons/`，经 `ui.MustParseSVG` 解析。

## 10. AgentTarget 全局配置、所有权与本地边界

`main.go` 经 `newAgentTarget` 构造 `agentcfg.New(homeDir, gatewayOrigin, stateDir)`
注入 `app.Deps.AgentTarget`：live 的 `homeDir` 为 `os.UserHomeDir()`、origin 为规范化
网关根 origin、`stateDir` 为 `desktop.UserDataDir`；demo 的 `homeDir` 固定为
`<应用数据目录>/agent-home/`、origin 为 fake origin `https://flow-router-demo.invalid`，
`stateDir` 同为应用数据目录。demo **绝不读写真实 `$HOME`**。

端口 `ports.AgentTarget` 保持单目标接口（`Inspect/Plan/Apply` 一次只处理一个目标），
位置只有 `AgentLocation{UserID, Agent}`（`AgentKind` 为 `jushu`/`workbuddy`/`codex`/`kimi-code`/`opencode`/`minimax-code`/`qoder`/`zcode`，顺序由 `ports.AgentOrder` 单点定义，界面行顺序与 Inspect 覆盖顺序均取自它），
已删除 `AgentScope`、`ProjectDir` 与项目目录选择。交互为**每行一个开关**：
`Model.Targets` 固定投影全部 8 个 Agent（按 `AgentOrder` 顺序），每行带独立的检查状态/错误、
连接状态、冲突、覆盖勾选、行内错误与写入结果；右侧 `ui.Switch` 的开关态由连接记录派生，
点击直接触发该行的接入/移除写入流水线，没有预览弹窗、确认弹窗与会话历史。

开关状态由端口 `ports.AgentConnections`（`Load/Save/Remove`）持久化在
`<homeDir>/.flow-router/agent-sync.json`（`{"version":1,"connections":[...]}`，每条含
Agent、KeyID、ModelIDs、Path、BackupPath、UpdatedAt）：live 即 `~/.flow-router/agent-sync.json`，
demo 落在隔离的 `agent-home` 下。适配器 `*agentcfg.Target` 同时实现 `AgentTarget` 与
`AgentConnections`（`main.go` 将同一实例分别注入 `app.Deps.AgentTarget` 与
`app.Deps.AgentConnections`）；读写以 `os.Root` 限定 home、逐段拒绝 symlink，
目录 `0700`、文件 `0600`、原子写入，文件缺失按空处理。写入是「读取→修改→原子替换」，
一致性依赖单实例：`main.go` 先取 `RequestSingleInstanceLock`，进程内写入又经
`runAgentSyncIO` 串行；仅当系统无法创建锁文件（MyGo 此时放行启动）才可能出现两个
实例，极端交错下后写者会覆盖先写者的记录，重新拨动一次开关即可恢复。`Load` 逐条严格校验
（Agent 必须在 `ports.AgentOrder` 内、同一 Agent 不重复、KeyID 非空、UpdatedAt 可解析且非零，
版本不符同样拒绝），任一不合法返回「开关状态文件损坏：<原因>」；`Save`/`Remove` 内部走同一
`Load`，因此坏文件绝不被坏数据或静默修复覆盖——持久化失败随行内错误提示，修复文件后自动恢复。
目标路径：

```text
jushu:     <home>/.jushu/models.json
workbuddy: <home>/.workbuddy/models.json
codex:     <home>/.codex/config.toml（主目标，Inspect 返回其 Path/Exists）+ <home>/.codex/auth.json
kimi-code: <home>/.kimi-code/config.toml
opencode:  <home>/.config/opencode/opencode.json（不存在时改用 opencode.jsonc，Inspect/预览/写入路径跟随实际文件）
minimax-code: <home>/.minimax/config.yaml
qoder:     <home>/.qoder/settings.json
zcode:     <home>/.zcode/v2/provider_config.json
状态:      <stateDir>/agentcfg/<agent>/state.json（按 agent 隔离）
```

- **预览只在后台闭包内消费**：`AgentPreview` 为差异摘要加 `Files []AgentPreviewFile`
  （`Path` 目标绝对路径、`Language` 为 `json`/`toml`/`yaml`/空、`Content` 原文）。适配器 `previewFiles`
  只收集 `Exists==true` 的文件并按 `spec.fileNames` 顺序输出（与 Apply 遍历写入顺序一致，`Content`
  直接取 `string(f.Data)` 不做任何格式化或替换）。开关流水线没有预览弹窗：`Plan` 返回的预览
  （含 `Files[].Content` 原文与明文）只在同一次后台 IO 闭包内用于裁决冲突/空差异并立即交给
  `Apply`，**绝不写回主线程**——内存中不保存预览原文、没有「配置预览」弹窗、没有会话历史。
  行内只投影差异计数（`Added/Updated/Removed`）、路径、备份路径、冲突项 ID 与不含明文的中文错误。

- **明文来源、可用性缓存与动作注入**：渲染投影与选择校验 `buildAgentSyncSelection` 绝不调用
  `KeyVault.Get`，主线程不构造任何请求结构体（开关动作在后台闭包内组装 `AgentSyncRequest`），
  只读主线程布尔缓存 `secretAvail[keyID]`：未知 →「正在校验本机密文…」且 `valid=false`；
  `false` →「该密钥明文不在本机，无法同步到 Agent」且 `valid=false`（未接入行副标题同时显示
  「密钥明文不在本机」）。`enterAgentSync`、显式换 Key、显式刷新及数据 reconcile 后通过
  `probeAgentSyncSecret` 在 `a.async` 后台 best-effort 调 `KeyVault.Get`（nil vault 直接记 false），
  经 `publishIf` 回主线程只写布尔可用性（不写明文回主线程），按 keyID 做
  epoch + 单调序号 + 在飞去重，旧序号回调丢弃且不入库。vault 非空且缓存已知 false 时
  投影 `SecretMissing=true`，密钥选择卡显示补录输入：用户提交后
  `saveAgentSyncSecret` 在主线程校验非空、无空白字符且匹配 `KeyPrefix` 前缀，再经
  `runAgentSyncIO`（`BusySavingSecret`）后台 `KeyVault.Put`，明文只进入后台闭包、不进
  主线程状态；成功经 `cacheAgentSyncSecret(keyID, true)` 解锁开关，失败记缓存 false 并写
  不含明文的 `opErr`。真正的明文只在 `toggleAgentSyncAgent` 启动的
  `runAgentSyncIO` 后台闭包里由 `readAgentSyncSecret` 读取**一次**，同一次闭包内注入请求依次
  `Plan`（用预览裁决空差异/冲突）→ `Apply` → `conns.Save/Remove`；
  读不到时不调用任何适配器 Plan/Apply，行内错误用静态中文提示
  （`ErrNoKeySecret`/nil/空值用缺失提示，其他错误用不含原始错误的「无法读取本机密文…」）
  并把可用性缓存改回 false。选择校验 `buildAgentSyncSelection(gateSecret)` 校验登录态、
  数据就绪、密钥有效、授权分组、模型合法与（`gateSecret=true` 时）明文可用性；空模型选择
  在打开开关时行内拒绝（「接入开关需要至少选择一个模型。」）。**关闭开关是独立前置**：
  只要求登录态（userID），不要求密钥有效/模型已选/明文可用，后台闭包不读 `KeyVault`；
  `KeyID` 取连接记录（没有记录退回当前选中密钥，再缺省为空）——适配器在 `Models` 为空时
  允许空明文通过（带模型写入仍拒绝空明文），合并逻辑只在有模型时渲染 apiKey，
  关闭预览只含删除（codex `auth.json` 逐字节保留）。适配器不接网关、不回读或推导明文，
  只把明文写入各自目标配置及旧配置 `.bak` 备份；明文绝不写日志、`state.json`（只存哈希）、
  revision（只含明文哈希）、连接记录文件、行内错误、`State`、`Model` 任何字段或 UI 文本。
- **格式映射与冲突**（`Conflicts` 非空时 `Apply` 必须 `allowOverwrite=true`）：
  - `jushu`：只托管 `providers.flow`，字段 `name="Flow Router"`、`baseUrl=origin+"/v1"`、
    `apiKey=明文`、`api="openai-completions"`；`models` 每项含 `id`、`contextWindow`、
    `maxTokens`、`capabilities`（按 `thinking`/`tool_use`/`image_in` 顺序由三个
    Supports 标志决定）与 `supportEfforts`（按网关 `reasoningConfig.levels` 的 `key`
    顺序输出、跳过空 key，无声明或结果为空时回退 `["low","high","max"]`）。托管单元仅为
    `flow` provider 整体（键 `"flow"`）；非托管且内容需变的 `flow` provider 冲突。
    `defaultModel` 与其他顶层字段一律不读不写（原样保留，也不产生冲突），并保留其他
    provider 与 provider 上的未知字段。
  - `workbuddy`：`models` 项写 `id/name`（`name=ModelName`）/`vendor="OpenAI"`/
    `apiKey=明文`/`url=origin+"/v1/chat/completions"`/`maxInputTokens`/`maxOutputTokens`/
    三个 Supports 布尔字段（`supportsReasoning` 固定写 `true`）；每个模型写
    `reasoning.supportedEfforts`（按网关 `reasoningConfig.levels` 顺序过滤为 WorkBuddy
    合法档位，无声明回退 `low/high/max`）。
    读取时根为数组的 `models.json` 视作 `models` 列表，写入统一为对象形态。
    托管单元为模型 ID 哈希与 `availableModels` 子集所有权；
    未托管的选中同 ID 模型冲突（列入模型 ID）。保留未知顶层/模型字段与未托管模型；
    `availableModels` absent/empty 保持不过滤，非空时保留用户 ID、追加选中并清理
    不再选中且仍归本应用所有的 ID。
  - `codex`：文本级合并 `config.toml`，所有未修改行（含原始换行符、行内注释、多行
    字符串内容、表间空行与独立注释）逐字节保留；布局扫描跳过 `"""`/`'''` 多行字符串
    内部行。在根表（首个 `[table]` 之前）原位替换或插入 `model = "<首个选中模型 id>"`
    与 `model_provider = "flow"`（若现有行解析值已等于目标值则保留原行格式不冲突）；
    `[model_providers.flow]` 存在则原位替换整表（保留表后至下一表头前的空行/独立注释），
    否则追加到文件末尾，内容为 `name="Flow Router"`、`base_url="<origin>/v1"`、
    `wire_api="chat"`、`env_key="OPENAI_API_KEY"`、`requires_openai_auth=false`。
    根 `model`/`model_provider` 行解析不出单行字符串值（多行字符串、数组、内联表、
    非字符串标量等）时 fail-closed 返回「配置格式不受支持」错误，Plan 与 Apply（含带
    正确 revision 和空选清理）一律拒绝且不写任何文件。替换根行时保留原行字符串外的
    行内 `#` 注释及前导空白，所有权哈希按含注释的实际行计算。flow 表头按 TOML dotted
    key 逐段解析并 unquote（兼容 `["model_providers".flow]`、`[model_providers . flow]`、
    `['model_providers'.'flow']` 等），按段切片精确匹配 `["model_providers","flow"]`
    （单段含点字面量 `["model_providers.flow"]` 是另一张表，不匹配），段解析失败同样
    fail-closed 报错，绝不追加重复表。**绝不触碰** `openai_base_url`、
    `[model_providers.magpie]`、`[plugins.*]`、`[mcp_servers.*]`、`[desktop]`、
    `[projects.*]` 等。非托管且需替换的根 `model`/`model_provider` 行、未托管的既有
    `[model_providers.flow]` 表冲突。`auth.json`
    用拒绝重复键的 JSON merge 只设 `OPENAI_API_KEY`：保留 `tokens`/`auth_mode`/
    `last_refresh` 与所有其他字段；值为相同或空时不冲突（相同值不重排文件），已有
    非空值若等于目标值不冲突，若由本应用托管（匹配所有权哈希）则轮换不冲突，否则
    冲突 `"OPENAI_API_KEY"`。codex 只写首个选中模型，视图在多选时提示 `/model` 切换。
  - `kimi-code`：TOML 表块级编辑 `config.toml`，只管理 `[providers.flow]`（`type="openai"`、
    `base_url=origin+"/v1"`、`api_key=明文`）与每个选中模型的 `[models."flow/<id>"]`
    （`provider="flow"`、`model=<id>`、`display_name`、`max_context_size`、`max_output_size`、
    `capabilities`（`thinking`/`image_in`/`tool_use`）、支持推理时另写 `support_efforts`
    与 `default_effort`）。块内未知键、行内注释、尾部空行原样保留，块外所有行（根表
    `default_model`、其他 provider/model、`[[hooks]]`、多行字符串内容）逐字节保留；多行字符串
    内的伪表头不会被当作块。托管单元为 `flow` 与 `flow/<id>`，哈希按渲染后的块内容计算。
  - `opencode`：JSONC 容错读取（字符串感知去 `//`、`/* */` 注释与尾逗号），对象级合并后
    整体以 2 空格缩进 JSON 写回（注释丢失，原文在 `.bak`）。只管理 `providers.flow`
    （`name="Flow Router"`、`settings.baseURL=origin+"/v1"`、`settings.apiKey=明文`，不写
    `package` 以默认 openai-compatible，保留 `package`/`headers` 等未知字段）与
    `providers.flow.models.<id>`（`name`、`limit.context/output`）；顶层 `model` 与其他
    provider 原样保留。托管单元 `flow`（不含 models）与 `flow/<id>`。
  - `minimax-code`：`gopkg.in/yaml.v3` Node 级读写 `config.yaml`，只管理
    `custom_provider.flow`（`name`、`kind="custom"`、`enabled=true`、
    `api="openai-completions"`、`options.baseURL=origin+"/v1"`、`options.apiKey=明文`，保留
    `options.headers`/`authMode` 等未知字段）与 `custom_provider.flow.models.<id>`
    （`name`、`enabled`、`limit.context/output`、`modalities.input=[text(,image)]`、
    `modalities.output=[text]`、支持推理时 `reasoning=true` + `thinking.effortOptions`）；
    托管 `provider` 树、`defaultModel` 与其他内容原样保留。托管单元 `flow`（不含 models）与 `flow/<id>`。
  - `qoder`：JSON 对象级合并 `settings.json`，只管理 `providers.flow`
    （`apiKey`、`baseUrl=origin+"/v1"`、`displayName="Flow Router"`、`protocol="openai"`、
    `firstPayloadTimeoutMs`/`streamIdleTimeoutMs=600000`、`model=<首个选中模型>`）与其
    `models[]` 条目（`model`、`displayName`、`contextWindow`、`maxOutputTokens`、
    `capabilities.tools/vision` 与 `capabilities.thinking`：推理模型写
    `modes:["enabled"]`、`supportsEffort:true`、`supportedEffortLevels`（只保留
    `low/medium/high/xhigh/max`），非推理模型写 `modes:[]`、`supportsEffort:false`）；
    顶层 `model.name` 与 `enabledPlugins` 原样保留。托管单元 `flow`（不含 models）与 `flow/<id>`。
  - `zcode`：按 `schemaVersion: 1` 合并 `provider_config.json` 的三个数组：
    `providerConfigRules.providerRules[]` 中 `providerId="flow"` 的条目（`providerName`、
    `enabled=true`、`config.group="standard-personal"`、`config.access={type:"api-key",apiKey}`、
    `config.api={type:"openai-chat-completions",baseUrl:origin+"/v1"}`、`personalModelIds`/
    `modelOrder` 随选中模型变化，保留 `logo` 等未知字段），`modelConfigRules.providerModelRules[]`
    中 `(flow,<id>)` 的部分覆盖（`properties.contextWindow`、`inputFormat.supportsImage`、
    `optionSpecs.maxOutputTokens.max`，支持推理时 `reasoningLevel.values`），
    `manualProviderModelRules[]` 原样保留且同一模型已有 manual 规则时跳过不重复；两个数组
    始终保留。其他 provider 规则、`providerOrder`、`defaultModelSelection` 原样保留。
    托管单元 `flow`（不含模型 ID 列表）与 `flow/<id>`。
  - **关闭开关的显式清理（`Models=nil`）**：仅删除/移除仍匹配所有权哈希的托管项（jushu 只删仍托管的
    `flow` provider，`defaultModel` 保持原样；workbuddy 删仍托管模型及受管 filter
    ID；codex 删仍托管的根行与 flow 表，`auth.json` 保持不动并保留仍匹配的 auth 所有权
    哈希；kimi-code/opencode/minimax-code/qoder/zcode 删仍托管的模型单元，仅当没有未托管
    的 `flow` 模型剩余时才删 `flow` provider 单元），非托管条目一律原样保留。关闭开关
    始终以 `Models=nil` 走同一流水线：空预览（目标已无托管项）直接移除连接记录不产生写入。
- **所有权与两阶段状态机**：`state.json`（version 1）只含 `units`（单元名→`sha256:` 哈希）、
  workbuddy 可选 `availableModels`（哈希与受管 ID 列表）与可选 `pending`（目标前后联合
  指纹哈希及 `unitsBefore`/`availableModelsBefore`），严格拒绝重复 JSON 键/大小写别名/
  非法哈希与超限。当前配置联合指纹等于 `pending.targetBefore` 时采用旧所有权，等于
  `targetAfter` 时采用新所有权，两者都不等于则报状态不一致并拒绝覆盖。Apply 依次执行：
  旧目标文件 `.bak` 备份（仅旧文件存在时；`BackupPath` 取主目标优先的第一个备份路径）
  → 写 transitional `state.json` → 原子写变化的目标文件 → 写 committed `state.json`。
  外部改过内容的旧托管条目因哈希不符自动转为用户所有，未选中时不删除、选中时按冲突处理。
- **revision 与目录 IO 安全**：revision 是对 origin、主路径、`Location`（含 UserID 与
  Agent）、`KeyID`、明文 SHA-256 哈希、有序模型输出字段、全部目标文件存在性+内容哈希和
  `state.json` 存在性+内容哈希的 SHA-256。`Apply` 先校验传入 revision，随后重读快照再次
  校验并基于最新快照重算合并结果后才建目录与写入。所有文件读写以 `os.Root` 限定在注入
  的 home/state 根下，逐段拒绝 symlink/非目录/非普通文件，目录权限 `0700`、文件 `0600`；
  Inspect/Plan 只读且不创建任何目录。多文件不声称跨进程事务原子性，崩溃由 pending 恢复。
- **并发与缓存失效**：页面 IO 是全局单任务——任一写入（`BusyApplying`）、批量 Inspect
  （`BusyInspecting`）或明文补录（`BusySavingSecret`）进行中，全部行开关禁用（行内错误仍逐行
  显示），第二个开关动作被行内拒绝（「有写入或检查正在进行，请稍候。」）；已提交的写入不因离页
  取消。每次 IO 只发起**一次** `runAgentSyncIO`，绑定 `sessionEpoch` 与操作代次
  `opSeq`；work 只写局部变量、不读 `p.*`/`a.profile`，done 回调经
  dispatcher 在主线程复核 `opSeq` 与 epoch 后写回。
  - **Inspect**：`inspectAgentTargets(loadConns)` 先把全部 8 个目标 `inspect` 置 Loading，一次 IO 内按
    `AgentOrder` 顺序 Inspect 所有目标并逐个写回 Ready/Error，任一目标失败不影响其他；进页与显式
    刷新时同一批 IO 附带 `conns.Load` 读取连接记录（连接读取失败只写「开关状态读取失败：…」opErr，
    不影响目标状态）；写入完成后的补读传 `loadConns=false`——内存连接记录已由写入路径推进，
    `connMut` 代次保证过期读取不会覆盖较新的状态。
    密钥/模型选择只失效行内反馈（`invalidateAgentSyncSelection`：清行内错误/冲突/结果与覆盖勾选），
    不触发 Inspect。显式刷新与写入终态的 `invalidateAgentSyncTargets` 重置全部目标 Inspect 并在本页
    补读（离页则保持 Idle 由回页补读）。离页时写入在途不取消（写可完成并更新内存连接记录）；
    其余在途 IO（Inspect 等）失效并推进 `opSeq`；回页重新加载元数据，有 Idle 目标且非 busy 时补发
    批量 Inspect。补录明文的完成回调即使在离页后也把可用性缓存翻为 true，并补发被 busy 跳过的
    元数据加载与 Inspect。
  - **开关写入流水线**：`toggleAgentSyncAgent(agent, on)` 前置校验失败只写行内
    错误、不产生 IO。打开校验连接存储装配、非 busy、selection 有效、≥1 模型、已有冲突须先勾选该行
    「允许覆盖未托管配置项」；关闭只要求登录态（userID），不校验密钥/模型/明文。
    通过后一次后台 IO：仅打开时读明文 → `Plan`（打开带选中模型，关闭 `Models=nil`、空明文）→
    空预览短路（打开视为已接入、关闭视为已无托管项，均不产生写入但仍登记/移除连接记录）→
    有未托管冲突且未允许覆盖则不写、行内存冲突清单并提示勾选覆盖后重新打开 →
    `Apply(revision, allowOverwrite)`（关闭恒 false）→ `conns.Save`（打开）/`conns.Remove`（关闭）。
    Apply 与连接持久化前检查 `ctx.Err()`：会话失效时不写配置、也不把死会话的连接记录写进机器级
    `agent-sync.json`。错误全部行内化：plan/apply 失败「写入失败，未自动重试：…」（含
    `ErrAgentConfigChanged` 原文）、持久化失败「配置已写入，但开关状态保存失败：…」/
    「托管项已移除，但连接记录删除失败：…」；成功写 `result`（计数、路径、备份路径）、清该行
    覆盖勾选并推进内存连接记录。写入期间 B4 交接仍可换密钥，但不动在途写。

自动化测试只用 `t.TempDir()` 作为 home/stateDir（app 测试用 `portstest` 桩），不得读写
真实 `~/.jushu`、`~/.workbuddy`、`~/.codex`；live 真实 home 端到端验证需单独人工批准。详见
[API 层接线状态](api-layer-plan.md) §3–4。
