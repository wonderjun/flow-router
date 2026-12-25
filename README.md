# flow-router

LLM 中转网关的桌面用户控制台：总览 / 消耗账单 / 模型 / API Key 管理 / Agent 同步 / 系统管理（个人信息、订阅管理、关于与更新），另有登录注册。默认接入真实 HTTP 网关，也可显式切换到隔离 demo。

技术栈为 **MyGo v0.11.1 原生 UI**（`github.com/egoist/mygo/ui`），`go.mod` 要求 **Go 1.27.4**。纯 Go、GPU 绘制，无 webview、无 Bun/Node；普通测试与构建禁用 cgo，`make race` 除外。本项目独立于 `flow-desktop`（Electron）与 `flow-core`。

## 运行：真实网关与 demo

```sh
cd flow-router
make dev       # 开发运行，显式使用 demo
make build     # 打包；默认使用 live 真实网关
```

运行模式由 `FLOW_ROUTER_MODE` 决定：缺省为 `live`，只接受 `live` / `demo`，未知值应拒绝启动，不得静默回落。

| 入口 | 模式 | 网关 | 会话存储 |
|---|---|---|---|
| `make dev` | 强制 `demo` | `internal/adapter/fake` | `internal/adapter/memstore` |
| `make build` / 打包应用 | 默认 `live`；可显式设 `FLOW_ROUTER_MODE=demo` | `internal/adapter/gatewayhttp` | `internal/adapter/keystore` + MyGo Secrets |

> 接线状态：当前工作树的 `main.go` / `Makefile` 已按上表选择 live/demo。
> `make ci-router` 与 `make race` 已通过（含本地 HTTP fixture）；未打包、未
> 连接真实网关，不代表生产端到端验收。

- 默认 origin 为 **`https://api.wangjun.fun`**；`FLOW_ROUTER_ORIGIN` 可覆盖为根 origin（不含路径、查询或 fragment）。HTTPS 用于真实环境，明文 HTTP 仅允许 loopback，供本地开发与隔离测试使用。
- live 会话按**规范化 origin 的 SHA-256 命名空间**存入 MyGo Secrets；切换网关不会复用或清除其他 origin 的令牌，也不得回退为明文文件。
- HTTP 适配器只负责纯传输、Bearer 注入、信封/DTO 映射与错误分类；令牌单飞刷新、先持久化再重试由 app 层负责（见下文「主线程与会话规则」）。
- 请求体上限 1 MiB、响应体上限 4 MiB、单次 HTTP 预算 30 秒；不跟随重定向。适配器不重试任何请求，写操作只返回 `error`，由 app 在成功后刷新列表。
- 用量分页单页最多 100 条；总览按页聚合时最多读取 10,000 条。API Key 列表也按 100 条/页读取，最多 10,000 条。分页回显、重复页或 incomplete 结果会明确失败，不把部分数据当成完整结果。

### 演示账号

仅 `demo` 模式提供内存种子账号：

- `demo` / `demo123`
- `trial` / `trial123`

演示网关接受任意合法邮箱与任意 6 位验证码，不发送真实邮件；注册成功赠 5 体验积分（30 天），随后返回登录页并预填用户名，**不自动登录**。新账号没有预置 API Key 或用量记录。真实模式的注册、验证码与权益以网关响应为准。

**数据边界**：demo 的账号、会话、订阅、密钥、用量和订单均为进程内数据，重启后恢复种子状态；live 会话由 MyGo Secrets 持久保存。live 的 Agent 同步直接写 8 家 Agent 的全局配置，开关状态记录在 `~/.flow-router/agent-sync.json`；demo 的 Agent 同步写入 `<用户数据目录>/agent-home/` 隔离 home，不触碰真实 `$HOME`。已提交的 Agent 配置文件都是本地持久配置。支付流程为创建订单 → 收银台链接/二维码 → 轮询到账；demo 由 fake 模拟（订单查询第二次起返回已支付并幂等结算：订阅/积分真实落入账户，余额与权益随之变化；链接为 `pay.example.test` 测试域名）。

## 六个模块

- **总览**：余额、周期积分、用量趋势（悬浮显示当日实扣积分）与有效积分批次；逐日趋势由客户端按用量明细分页聚合。
- **消耗账单**：日期范围（近 7/14/30 天快捷项 + 双月日历）与服务/来源筛选；KPI 按整个日期范围统计（总请求数、总 Token、消耗积分、缓存命中率），分页明细含分组、输入/输出/缓存 Token、延迟与实扣积分。
- **模型**：模型卡片（厂商图标、能力、上下文/输出上限、协议）与每个分组的积分/M 消耗（固定或按上下文分档，最低消耗分组标记）；支持搜索与分组筛选。
- **API Key 管理**：列表、创建、编辑、吊销、删除；明文只在创建时展示一次。
- **Agent 同步**：选择本机保险库有明文（创建时自动保存，或事后补录）的有效 API Key 与模型后，8 个 Agent（jushu/workbuddy/codex/kimi-code/opencode/minimax-code/qoder/zcode）每行一个开关：打开即把所选模型写入该 Agent 的全局配置并登记连接记录，关闭即移除本应用托管项；冲突、错误与写入结果都随行内联展示。
- **系统管理**：个人信息、修改密码、订阅与积分目录、关于与更新（版本、更新源切换、自动检查开关）；订阅页支持真实支付：创建订单后展示收银台链接与二维码，可复制/在浏览器打开并轮询到账，加油包增购按 pack_purchase 权益、余额充值对登录用户开放。

## Agent 同步：全局配置与明文来源

1. 选择当前有效、未过期且未吊销的 API Key。明文只从本机 `KeyVault`（`Get(keyID)`）读取：本应用创建时自动保存明文；本机保险库无记录的 Key 会提示「该密钥明文不在本机，无法同步到 Agent」并使行开关在行内报错，可在本页补录明文；网关不再回传明文。
2. 勾选授权范围内支持 OpenAI Chat Completions 的模型（打开开关至少需要 1 个）；`codex` 只写入首个选中模型作为默认模型，多选时界面提示其余模型可在 codex 内用 `/model` 切换。
3. 8 个 Agent（`jushu`/`workbuddy`/`codex`/`kimi-code`/`opencode`/`minimax-code`/`qoder`/`zcode`）每行一个开关，开关态由 `~/.flow-router/agent-sync.json` 的连接记录派生（该文件逐条严格校验，损坏时拒绝读写、不覆盖原文件并提示原因）；进入页面时一次后台 IO 覆盖全部目标的 Inspect（路径与存在状态，单个检查失败不影响其他目标）并同时读取连接记录。**打开**开关即一次后台流水线：读明文 → 生成差异预览（只在后台闭包内消费，无预览弹窗）→ 原子写入该 Agent 全局配置 → 登记连接记录；**关闭**开关只需要登录态——不校验密钥、模型或明文、不读保险库，以 `Models=nil` 空明文执行且只产生删除，仅移除仍属本应用托管的条目并删除连接记录，非托管条目一律保留。没有预览弹窗、确认弹窗与会话历史；行内副标题显示「已接入 · N 个模型 · 路径」或「未接入（检测到已有配置 …）」。
4. 冲突与错误全部行内化：存在未托管冲突项时不写入、行内列出冲突项 ID，勾选该行的「允许覆盖未托管配置项」后重新打开即可替换；plan/apply 失败显示「写入失败，未自动重试：…」，连接记录持久化失败单独提示，不重试。任一写入/检查/明文补录进行中其余开关禁用；已提交的写入不因离开页面而取消。适配器在提交前再次重读并校验 revision；明文、目标配置或所有权状态变化时拒绝过时 revision，不自动重试。

目标路径与写入格式：

| Agent | live 目标 | 写入内容 |
|---|---|---|
| `jushu` | `~/.jushu/models.json` | 只管理 `providers.flow`：`baseUrl`=网关 origin + `/v1`、`apiKey`=明文、`api="openai-completions"`、`name="Flow Router"`；models 映射 `contextWindow`/`maxTokens`、`capabilities`（`thinking`/`tool_use`/`image_in`）与 `supportEfforts`（按网关 `reasoningConfig.levels` 顺序输出，无声明回退 `low/high/max`）；`defaultModel` 与其他字段不读不写。 |
| `workbuddy` | `~/.workbuddy/models.json` | `models` 逐模型写入 `id/name/vendor:"OpenAI"/apiKey/url/maxInputTokens/maxOutputTokens/supportsToolCall/supportsImages/supportsReasoning`，`url`=origin+`/v1/chat/completions`；`supportsReasoning` 固定写 `true`，并写 `reasoning.supportedEfforts`（按网关 `reasoningConfig.levels` 顺序过滤为 WorkBuddy 合法档位 `minimal/low/medium/high/xhigh/max`，无声明回退 `low/high/max`）。读取时也接受根为数组的文件（视作 `models` 列表），写入统一为对象形态；保留未知顶层/模型字段、未托管模型与 `availableModels` 的 absent/empty 语义。 |
| `codex` | `~/.codex/config.toml` + `~/.codex/auth.json` | 文本级合并：在根表原位替换或插入 `model = "<首个选中模型 id>"`、`model_provider = "flow"`，原位替换或追加 `[model_providers.flow]`（`name="Flow Router"`、`base_url="<origin>/v1"`、`wire_api="chat"`、`env_key="OPENAI_API_KEY"`、`requires_openai_auth=false`），逐字节保留其他所有行（绝不碰 `openai_base_url`、magpie 表等）；`auth.json` 只做 JSON merge 设 `OPENAI_API_KEY`，保留 ChatGPT OAuth `tokens`/`auth_mode`/`last_refresh` 及其他字段。codex 只写一个默认模型，多选时界面提示其余模型可在 codex 内用 `/model` 切换。 |
| `kimi-code` | `~/.kimi-code/config.toml` | TOML 表块级编辑：只管理 `[providers.flow]`（`type="openai"`、`base_url="<origin>/v1"`、`api_key=明文`）与每个选中模型的 `[models."flow/<id>"]`（`provider`/`model`/`display_name`/`max_context_size`/`max_output_tokens`/`capabilities`，支持推理时另写 `support_efforts`/`default_effort`）；块内未知键、行内注释与块外所有行（根 `default_model`、其他 provider、`[[hooks]]`）逐字节保留。 |
| `opencode` | `~/.config/opencode/opencode.json`（不存在时用 `opencode.jsonc`） | 读取容忍注释与尾逗号，写回为 2 空格缩进 JSON（注释丢失，原文在 `.bak`）；只管理 `providers.flow`（`name="Flow Router"`、`settings.baseURL="<origin>/v1"`、`settings.apiKey=明文`，不写 `package` 以默认 openai-compatible）与 `providers.flow.models.<id>`（`name`、`limit.context/output`）；顶层 `model` 与其他 provider 不读不写。 |
| `minimax-code` | `~/.minimax/config.yaml` | YAML Node 级读写（保留注释与顺序）；只管理 `custom_provider.flow`（`kind="custom"`、`enabled=true`、`api="openai-completions"`、`options.baseURL="<origin>/v1"`、`options.apiKey=明文`）与 `custom_provider.flow.models.<id>`（`name`、`enabled`、`limit`、`modalities.input/output`，支持推理时 `reasoning=true` + `thinking.effortOptions`）；托管 `provider` 树与 `defaultModel` 不读不写。 |
| `qoder` | `~/.qoder/settings.json` | 只管理 `providers.flow`（`apiKey`、`baseUrl="<origin>/v1"`、`displayName="Flow Router"`、`protocol="openai"`、两个超时 600000、`model=<首个选中模型>`）与 `models[]`（`model`、`displayName`、`contextWindow`、`maxOutputTokens`、`capabilities.tools/vision/thinking`，推理档位只保留 `low/medium/high/xhigh/max`）；顶层 `model.name` 不读不写。 |
| `zcode` | `~/.zcode/v2/provider_config.json` | 按 `schemaVersion:1` 合并 `providerRules[]`（`flow`：`access.api-key`、`api.openai-chat-completions` + `baseUrl="<origin>/v1"`、`personalModelIds`/`modelOrder`）与 `providerModelRules[]`（`contextWindow`、`maxOutputTokens.max`、`supportsImage`、`reasoningLevel.values`）；`manualProviderModelRules[]`、其他 provider 与 `defaultModelSelection` 不读不写。 |

- **冲突规则**：所有托管条目以本机 `state.json` 记录的内容哈希判定归属，哈希不同即视为用户所有（即使出现在旧所有权状态里）。jushu 的冲突仅为未托管且发生变化的 `flow` provider（`"flow"`，`defaultModel` 不参与冲突判定）；workbuddy 的冲突为未托管的选中模型 ID；codex 的冲突为被替换的非托管根 `model`/`model_provider` 行、未托管的既有 `[model_providers.flow]` 表（`"model_providers.flow"`）和已有不同非空且非本应用托管的 `OPENAI_API_KEY`（`"OPENAI_API_KEY"`）。codex 已等于目标值的行、已由本应用托管且仅换了所选 Key 的 `OPENAI_API_KEY` 不算冲突。kimi-code/opencode/minimax-code/qoder/zcode 的冲突为未托管且内容需变的 `flow` 供应商单元（`"flow"`）与同 ID 的未托管模型单元（`"flow/<id>"`）。
- **所有权状态与备份**：`state.json` 存在 `<应用数据目录>/agentcfg/<agent>/state.json`（按 agent 隔离），只保存 SHA-256 哈希和 pending 过渡哈希，**绝不保存明文**。旧配置文件存在且发生实际写入时先写同目录 `<文件名>.bak`（如 `models.json.bak`、`config.toml.bak`、`auth.json.bak`）再原子替换；文件权限 `0600`、新建/收紧目录权限 `0700`。
- **明文边界**：渲染路径不读 `KeyVault`——app 在进入页面、切换 Key、显式刷新和数据 reconcile 后由后台 best-effort 探测可用性并经 dispatcher 回主线程写 `secretAvail` 布尔缓存（未知显示「正在校验本机密文…」，不可用显示缺失提示且未接入行提示「密钥明文不在本机」），主线程不构造任何携带明文的请求。明文只在开关写入的一次后台动作闭包内由 `readAgentSyncSecret` 从 `KeyVault.Get` 读取一次，注入请求后依次 `Plan`/`Apply` 交给适配器，落盘只写各目标配置及旧配置 `.bak` 备份；`Plan` 返回的 `Files[].Content` 原文只在同一后台闭包内存在，绝不写回主线程。用户补录的明文经 `saveAgentSyncSecret` 在后台 `KeyVault.Put` 写入保险库，同样不进入主线程状态。适配器不接网关、不回读或推导明文，也不把明文写入日志、`state.json`、revision（只含哈希）、连接记录文件 `agent-sync.json`、行内错误或 app 的 `notice`/`opErr`。
- **demo 隔离**：demo 的 home 固定为 `<用户数据目录>/agent-home/`，URL 使用 fake 网关 origin `https://flow-router-demo.invalid`，状态仍在 `<用户数据目录>/agentcfg/<agent>/state.json`；demo **绝不读写真实 `$HOME`**。live 的 home 为 `os.UserHomeDir()`，origin 为规范化后的网关根 origin。
- **IO 安全**：适配器以 `os.Root` 限定在注入的 home 与 state 目录内，逐段拒绝 symlink/非普通文件；Inspect/Plan 只读且不创建目录，Apply 在第二次重读校验 revision 后才创建目录、备份并写入。不声称跨进程/多文件事务原子性，崩溃中断由 pending 哈希状态保守恢复所有权。

## 分层与依赖规则

```text
main.go                  装配点：唯一同时认识 app 与 adapter
  └─ internal/app        状态所有者、会话协调、路由、异步编排
      └─ internal/views  纯视图投影与共享 UI 组件
internal/ports           外部能力接口
internal/domain          领域模型与纯业务规则
internal/adapter         gatewayhttp / fake / keystore / memstore / system / agentcfg
internal/archtest        import 与体量门禁（随 go test 执行）
```

| 包 | 允许依赖 | 禁止 |
|---|---|---|
| `domain` | 标准库 | MyGo、任何 internal 包 |
| `ports` | 标准库 + `domain` | MyGo、views/app/adapter |
| `views` | 标准库 + `domain` + `ports` + `mygo/ui` | `adapter`；`os`/`io`/`net` 等 IO 包 |
| `app` | 标准库 + `domain` + `ports` + `views` + MyGo | `adapter` |
| `adapter` | 标准库 + `domain` + `ports` + MyGo | `views`、`app` |
| 根 `main.go` | 标准库 + MyGo + `app` + `adapter` | —— |

分层、端口和并发的单一权威见 [docs/architecture.md](docs/architecture.md)；规则表须与 `internal/archtest/scan_test.go` 同步。

## 主线程与会话规则

- 视图在 MyGo 主线程读取 `App`；视图可见状态只在控件回调或 `Dispatcher.Update`（生产为 `win.Update`）回调内写。
- 后台 goroutine 只执行 ports I/O，结果经 dispatcher 发布；不得直接写页面状态。
- 主线程外的例外仅限互斥锁保护的令牌、存储/单飞协调状态与 Agent I/O 取消接缝。UI 线程不得持锁等待存储或网络。
- 异步结果绑定单调 `sessionEpoch` 与加载/操作代次，并在 dispatcher 回调执行时复核；登出、切换账号和离页后的迟到结果不得污染新状态。
- 已登录调用由 `App.call` / `App.callBound` 注入令牌：按会话身份与被拒令牌版本单飞刷新，新令牌先保存成功再更新内存，原请求最多重试一次；已尝试的刷新失败会使对应身份/版本失效。适配器不自行刷新或重试。
- 管理端业务错误通常为 HTTP 200 + `code ≠ 0`，trace 字段是 camelCase **`traceId`**。relay 的 `/v1/models` 鉴权失败例外为协议原生 HTTP 401，分类为未登录；已识别的 429 限流归为业务拒绝，其余非 2xx 归为网关不可用，不能把非 2xx 一律当作业务失败。

## 自动更新

- **MyGo 签名更新（Ed25519）**：`mygo build` 用 Ed25519 私钥为各平台更新归档/增量包生成签名与 `update-<target>.json` 清单；公钥写在 `mygo.json` 的 `updates.publicKey`（`updates.github` 为 `wonderjun/flow-router`），构建时内嵌进应用，运行时由 `mygo.Updater` 用内嵌公钥验签通过后才下载安装。私钥不进仓库，CI 通过 Secret 环境变量 `MYGO_UPDATER_PRIVATE_KEY` 注入 `mygo build`（本地需产出签名更新产物时用同一环境变量传入）。
- **双下载源（GitHub 发布源 / Gitee 镜像）**：`main.go` 构造 `updatefeed.NewSource`（`ports.UpdateSource`），先 `mygo.Updater.SetSource(src)` 再 `mygo.Use(native.New(updater.Options{Language: "zh-Hans"}))`（原生更新窗口，须在 `mygo.App.Run()` 前注册），并向 app 注入 `updatefeed.NewUpdater(src)`（`ports.Updater`）。`updatefeed` 只决定 manifest 与资产从 GitHub 还是 Gitee 获取、失败回退及偏好持久化，验签与安装始终归 MyGo。
  - 镜像偏好有 `auto`（默认，首次并发探测两源并缓存胜出者，之后沿用、失败回退另一源）、`gitee`（Gitee 优先、失败回退 GitHub）、`github`（GitHub 优先、失败回退 Gitee）三档；「关于与更新」页（`/settings/about`）分段控件可切换，修改立即生效并后台落盘到用户数据目录。偏好与自动检查开关为设备级状态，登出不重置。
  - 入口：侧栏「系统管理 → 关于与更新」页的「检查更新」按钮与账号菜单「检查更新…」均打开 MyGo 原生更新窗口发起检查；「自动检查更新」开关对应插件的后台自动检查。下载地址仅允许 HTTPS（仅本地回环地址允许 HTTP，供测试/调试钩子使用）。
- **发布流程**：推送与 `mygo.json` `version` 一致的 `v*` tag（如 `v0.3.0`）触发 `.github/workflows/release.yml`：
  1. `check`：校验 tag 等于 `v<version>` 并运行 `make ci`。
  2. `draft`：在 GitHub 创建 draft release。
  3. `build`：矩阵分别构建 `darwin/arm64,darwin/amd64`（macOS runner）与 `windows/amd64`（Ubuntu runner + NSIS），注入 `MYGO_UPDATER_PRIVATE_KEY` 执行 `go tool mygo build -platform ... -upload`；macOS 配置了 `MACOS_CERTIFICATE` 时用 Developer ID 签名并公证（临时 keychain），否则回退 `-sign - -skip-notarize`。
  4. `publish`：去掉 draft 标记正式发布；tag 含 `-` 时加 `--prerelease`，避免抢占 latest 导致稳定版客户端误更新。
  5. `sync-gitee`：运行 `scripts/sync-gitee-release.sh`（需 Secret `GITEE_TOKEN` 与 Variables `GITEE_OWNER`/`GITEE_REPO`），把 GitHub release 资产上传/复用到 Gitee 同名 release。
- **限制**：
  - manifest 目标名取自 `runtime.GOOS-GOARCH`，因此 macOS 必须分别构建 `arm64` 与 `amd64` 两份产物，不能用 `darwin/universal`（universal 目标会请求 `update-darwin-universal.json`，更新源不提供）。
  - 预发布不同步 Gitee（`sync-gitee-release.sh` 对含 `-` 的 tag 直接跳过），且 `updatefeed` 两条源当前均只提供正式版清单（GitHub `latest` 与非 prerelease 的 Gitee release）；预发布 release 也不会成为 GitHub latest。
  - Gitee 需先经 Gitee API 解析稳定版 tag（结果缓存 6h）再拉 manifest，解析或拉取失败回退 GitHub；资产从 Gitee 下载失败回退 manifest 中的原地址。
  - 本地 `make build` 固定带 `-skip-notarize` 且不带 `-upload`：未注入 `MYGO_UPDATER_PRIVATE_KEY` 时 `mygo build` 只告警并跳过签名更新产物，安装包照常生成。开发构建（`IsDev`）或未配置更新公钥/安装目录不可写时 `mygo.Updater.Enabled()` 为 false，关于页提示「当前构建不支持自动更新」并禁用操作。
  - 本地以 Apple Development 身份签名时 MyGo 带 `--timestamp`，`codesign` 需向 Apple 时间戳服务器（`timestamp.apple.com`）取回时间戳；本机网络到它间歇性超时会让签名以 `A timestamp was expected but was not found` 失败，因此 `make build` 把 `scripts/codesign-retry/codesign` 前置到 `PATH`，只对这类失败重试最多 3 次。CI 直接调用 `mygo build`，不经过这层重试。

## 开发与检查命令

```sh
make dev       # 开发运行，强制 demo；改动 .go 后自动重建重启
make ci        # gofmt + go vet + mygo vet + CGO_ENABLED=0 go test ./...
make race      # CGO_ENABLED=1 go test -race ./...（需要 cgo）
make build     # MyGo 打包到 build/<os>-<arch>/
```

根仓库可通过 `make ci-router` 调用同一套检查。不要用 `npm`、`pnpm` 或 `yarn` 管理本项目。

### 可选视觉快照

快照测试只使用内存端口替身；未设置 `FLOW_ROUTER_SNAPSHOTS_DIR` 时跳过。需要生成时把输出放在 `build/` 下，不提交二进制截图：

```sh
FLOW_ROUTER_SNAPSHOTS_DIR="$PWD/build/review-snapshots" \
  go test ./internal/app -run 'Test(B3|B4|B5|B6)?Snapshots' -count=1
```

MyGo 文档：<https://mygo.run/zh/docs/ui>。修改 UI 生命周期、线程或测试行为前先读 [mygo-maintenance skill](.agents/skills/mygo-maintenance/SKILL.md)；API 可用性以 `go.mod` 固定版本为准。
