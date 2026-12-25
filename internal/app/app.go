// Package app 是 flow-router 的编排层：应用状态的唯一所有者、根视图、
// 会话协调（令牌注入 / 单飞刷新 / 登录态失效处理）与页面路由。
//
// 并发模型（硬规则，docs/architecture.md §3）：
//   - 视图可见状态（会话状态、profile、各页状态）只在主线程写 —— 即只在
//     传给 ports.Dispatcher.Update 的函数内（生产为 win.Update）或控件
//     回调内写；
//   - 主线程之外只可触碰互斥锁保护的令牌单元与存储/单飞协调状态
//     （session.go）；UI 线程绝不持锁等待 Save/Clear 或网络；
//   - 后台 goroutine 只调用 ports，结果一律经 dispatcher 发布回主线程；
//   - App 内禁止存放 *ui.Context / *ui.Theme / ui.Element（go tool mygo
//     vet 拦截）。
//
// 依赖规则（internal/archtest 强制）：只允许 import 标准库、internal/domain、
// internal/ports、internal/views 与 github.com/egoist/mygo；禁止 import
// internal/adapter —— 装配只发生在模块根 main.go。
package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/member"
	"flow-router/internal/ports"

	"flow-router/internal/views/agentsync"
	"flow-router/internal/views/apikeys"
	"flow-router/internal/views/auth"
	"flow-router/internal/views/billing"
	"flow-router/internal/views/kit"
	"flow-router/internal/views/models"
	"flow-router/internal/views/overview"
	"flow-router/internal/views/settings"
	"flow-router/internal/views/shell"
)

// SessionPhase 会话阶段：恢复中 / 未登录 / 已登录。
type SessionPhase int

const (
	// PhaseRestoring 启动后正在恢复本地会话（Start 进行中）。
	PhaseRestoring SessionPhase = iota
	// PhaseAnonymous 未登录（含恢复失败 / 登出 / 会话失效）。
	PhaseAnonymous
	// PhaseAuthenticated 已登录。
	PhaseAuthenticated
)

// App 是窗口展示的应用状态的唯一所有者：会话、用户数据、页面路由与各页
// 加载状态都挂在它上面，根视图从它构建每一帧。
type App struct {
	version          string
	apiBase          string
	gateway          ports.Gateway
	tokens           ports.TokenStore
	keyVault         ports.KeyVault
	system           ports.System
	agentTarget      ports.AgentTarget
	agentConnections ports.AgentConnections
	updater          ports.Updater
	now              func() time.Time
	demo             bool

	// dispatch 主线程投递端口（Bind 注入 win.Update）；nil 时发布被丢弃。
	dispatch ports.Dispatcher

	// 会话状态（仅主线程写）。
	phase   SessionPhase
	profile member.Profile

	// 令牌单元：唯一允许主线程外触碰的状态（tokMu 保护，见 session.go）。
	// sessionEpoch 单调递增，调用/异步操作发起时绑定，轮换令牌不改变它；
	// tokenVersion 在同一身份内单调递增，只有 Save 成功后的新对才可见。
	tokMu        sync.Mutex
	tok          ports.Tokens
	tokLoaded    bool
	tokenVersion uint64
	sessionEpoch uint64

	// storeMu 串行化 TokenStore IO；durableEpoch 标记最后完成写入的身份。
	// 二者只供后台存储协调使用，UI 线程绝不等待 storeMu。
	storeMu      sync.Mutex
	durableEpoch uint64

	// refreshMu 只保护单飞表；网络 IO 在锁外，按 sessionEpoch 隔离。
	// 领跑/加入前在锁内复核 epoch 与 tokenVersion，旧版本 401 复用最新对。
	refreshMu      sync.Mutex
	refreshFlights map[uint64]*refreshFlight

	// router 页面路由（持久状态，New 时创建）。activeRoute 只在主线程记录
	// 已进入的路径，用于把系统前进/后退也收敛为幂等路由首载。
	router      *ui.Router
	activeRoute string

	// B3/B4 页面状态：异步数据与有状态控件均由 App 持有并登记重置。
	overviewPage     overviewPageState
	billingPage      billingPageState
	modelsPage       modelsPageState
	apiKeyPage       apiKeyPageState
	profilePage      profilePageState
	subscriptionPage subscriptionPageState
	// aboutPage 为设备级设置页状态，不随登出重置（不登记 track）。
	aboutPage aboutPageState

	// agentSyncKeyID 是 B6 导航接缝：只保存密钥 ID，绝不保存明文。
	agentSyncKeyID string
	agentSyncPage  agentSyncPageState
	agentIOCancel  agentIOCancel

	// ensureDefaultKeyRunning 防重入标记（仅主线程读写）。
	ensureDefaultKeyRunning bool

	// auth 登录/注册卡状态。
	auth auth.State
	// askLogout 退出登录确认弹窗是否打开。
	askLogout bool

	// pageStates 需要随登出/会话失效重置的页面状态登记表（见 track）。
	pageStates []pageResetter

	// async 后台执行钩子：生产为 go fn()；测试可换成同步执行。
	async func(fn func())
	// paymentPollDelay 支付轮询间隔（生产 3s；测试可缩短，仅装配期赋值）。
	paymentPollDelay time.Duration
	// subscriptionRetryDelay 订阅页只读目录遇到不可用错误时的自动重试间隔
	// （生产 1s；测试置 0 避免拖慢）。
	subscriptionRetryDelay time.Duration
}

// Deps 装配点注入的出站依赖（main.go 构造 adapter 实现后传入）。
type Deps struct {
	// Version 应用版本（mygo.App.Version()），在「关于与更新」页展示。
	Version string
	// Gateway 网关聚合端口（演示为 fake，生产为 HTTP 适配器）。
	Gateway ports.Gateway
	// APIBase 当前 HTTP 网关 origin，用于生成与运行环境一致的调用示例。
	APIBase string
	// Tokens 本地令牌存储。
	Tokens ports.TokenStore
	// KeyVault 本应用创建的 API Key 明文保险库；nil 时跳过明文留存与自动建 default key。
	KeyVault ports.KeyVault
	// System 桌面系统能力（剪贴板 / 外链 / 用户目录等）。
	System ports.System
	// AgentTarget 本地 Agent 全局配置同步端口；main 注入全局目标或 demo agent-home 目标。
	AgentTarget ports.AgentTarget
	// AgentConnections 开关状态持久化端口（live 为 ~/.flow-router/agent-sync.json，
	// demo 为隔离 agent-home 内同名文件）；nil 时 Agent 同步页开关全部禁用。
	AgentConnections ports.AgentConnections
	// Updater 更新能力；nil 时关于页显示「当前构建不支持自动更新」并禁用操作。
	Updater ports.Updater
	// Now 时钟注入（测试用）；nil 取 time.Now。
	Now func() time.Time
	// Demo 演示模式：界面显示演示数据提示与演示账号说明。
	Demo bool
}

// New 构造 App。会话初始为恢复中，须在 Bind 之后调用 Start 发起恢复。
func New(deps Deps) *App {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	a := &App{
		version:                deps.Version,
		apiBase:                deps.APIBase,
		gateway:                deps.Gateway,
		tokens:                 deps.Tokens,
		keyVault:               deps.KeyVault,
		system:                 deps.System,
		agentTarget:            deps.AgentTarget,
		agentConnections:       deps.AgentConnections,
		updater:                deps.Updater,
		now:                    now,
		demo:                   deps.Demo,
		phase:                  PhaseRestoring,
		router:                 ui.NewRouter(RouteOverview),
		async:                  func(fn func()) { go fn() },
		paymentPollDelay:       paymentPollInterval,
		subscriptionRetryDelay: time.Second,
	}
	a.track(&a.overviewPage)
	a.track(&a.billingPage)
	a.track(&a.modelsPage)
	a.track(&a.apiKeyPage)
	a.track(&a.profilePage)
	a.track(&a.subscriptionPage)
	a.track(&a.agentSyncPage)
	return a
}

// dispatcherFunc 把 func(fn func()) 适配成 ports.Dispatcher
// （mygo.Window.Update 是函数而非方法，不能直接当接口赋值）。
type dispatcherFunc func(fn func())

// Update 实现 ports.Dispatcher。
func (f dispatcherFunc) Update(fn func()) { f(fn) }

// Bind 注入主线程投递端口（dispatcher = win.Update）。Start 之前必须调用。
func (a *App) Bind(win *mygo.Window) {
	a.dispatch = dispatcherFunc(win.Update)
}

// Start 发起会话恢复（异步）：预留会话身份 → 后台 Load → 有会话则经
// callBound 拉 Me（访问令牌过期自动刷新）→ 成功进入外壳。身份变化时丢弃
// 恢复结果；非认证恢复错误回登录页并保留已存对，刷新/Save 失败由 callBound
// 清对并显示各自提示。
func (a *App) Start() {
	epoch := a.beginSession()
	a.async(func() {
		loadCtx, cancelLoad := a.boundedContext(context.Background())
		tokens, err := a.tokens.Load(loadCtx)
		cancelLoad()
		if !a.sessionCurrent(epoch) {
			return
		}
		if errors.Is(err, ports.ErrNoSession) {
			a.publishIf(epoch, func() { a.phase = PhaseAnonymous })
			return
		}
		if err != nil || tokens.Token == "" || tokens.RefreshToken == "" {
			a.publishIf(epoch, func() {
				a.phase = PhaseAnonymous
				a.auth.Toast.Show(restoreNotice)
			})
			return
		}
		if !a.adoptTokens(epoch, tokens) {
			return
		}
		var prof member.Profile
		err = a.callBound(context.Background(), sessionSnapshot{epoch: epoch, tokens: tokens}, func(c context.Context) error {
			p, merr := a.gateway.Me(c)
			if merr != nil {
				return merr
			}
			prof = p
			return nil
		})
		if err == nil {
			a.publishIf(epoch, func() {
				a.phase = PhaseAuthenticated
				a.profile = prof
				a.auth.Reset()
				a.router.Replace(RouteOverview)
				a.activeRoute = ""
				a.enterRoute(RouteOverview)
			})
			return
		}
		// 刷新/Save 失败已推进 epoch 并发布专用提示；仅当前身份仍持有
		// 令牌时才是非认证恢复错误，保留已存对供下次启动重试。
		if a.sessionCurrent(epoch) {
			a.publishIf(epoch, func() {
				a.phase = PhaseAnonymous
				a.auth.Toast.Show(restoreNotice)
			})
		}
	})
}

// View 是根视图，由 MyGo 在主线程调用以构建每一帧：先派生品牌主题，
// 再按会话阶段投影 恢复中 / 登录卡 / 外壳。
func (a *App) View(c *ui.Context) {
	applyBrandTheme(c)
	switch a.phase {
	case PhaseRestoring:
		t := c.Theme()
		ui.Column(c).Fill().Center().Gap(12).Children(func() {
			ui.Spinner(c).Size(28, 28).Label("恢复登录")
			ui.Text(c, "正在恢复登录…").TextColor(t.TextMuted)
		})
	case PhaseAnonymous:
		auth.Build(c, &a.auth, a.authActions(), a.demo)
	default:
		a.buildShell(c)
	}
	// Toast 视口放在顶部居中（主题默认在底部）；每帧构建一次即可。
	kit.ToastViewport(c)
}

// buildShell 已登录外壳：侧边栏 + 路由出口 + 退出确认弹窗。
func (a *App) buildShell(c *ui.Context) {
	page := a.router.Path()
	shell.Build(c, &page, shell.ProfileToAccount(a.profile), shell.OnNavigate{
		Route:   a.navigate,
		Profile: func() { a.router.Push(RouteProfile) },
		CheckUpdates: func() {
			if a.updater != nil {
				a.updater.Check()
			}
		},
		Logout: func() { a.askLogout = true },
	}, func() {
		if a.demo {
			kit.DemoBanner(c)
		}
		a.buildOutlet(c)
	})
	// 退出确认：取消（0）/ 退出（1）；Escape 关闭不登出。
	switch ui.AlertDialog(c, &a.askLogout, "退出登录确认", "退出后将清除本地会话并返回登录页。", "取消", "退出") {
	case 1:
		a.Logout()
	}
}

// buildOutlet 路由出口：按路由常量逐条分发，未知路径显示占位。
func (a *App) buildOutlet(c *ui.Context) {
	// Router 没有进入回调；在出口检测一次路径变化，涵盖侧栏、快捷键和
	// 系统前进/后退。相同路径的后续渲染帧不会再次发起 IO。
	a.enterRoute(a.router.Path())
	a.router.View(c, func(r *ui.Route) {
		switch {
		case r.Match(RouteOverview):
			r.Title("总览")
			overview.Build(c, a.overviewModel(), &a.overviewPage.view, a.overviewActions(), a.now(), a.now().Location())
		case r.Match(RouteBilling):
			r.Title("消耗账单")
			billing.Build(c, a.billingModel(), &a.billingPage.view, a.billingActions(), a.now(), a.billingPage.view.Start.Location())
		case r.Match(RouteModels):
			r.Title("模型")
			models.Build(c, a.modelsModel(), &a.modelsPage.view, a.modelsActions())
		case r.Match(RouteAPIKeys):
			r.Title("API Key 管理")
			apikeys.Build(c, a.apiKeyModel(), &a.apiKeyPage.view, a.apiKeyPage.plaintext, a.apiKeyActions(), a.now(), a.now().Location())
		case r.Match(RouteAgentSync):
			r.Title("Agent 同步")
			agentsync.Build(c, a.agentSyncModel(), &a.agentSyncPage.view, a.agentSyncActions())

		case r.Match(RouteProfile):
			r.Title("个人信息")
			settings.BuildProfile(c, a.profileModel(), &a.profilePage.view, a.profileActions())
		case r.Match(RouteSubscription):
			r.Title("订阅管理")
			settings.BuildSubscription(c, a.subscriptionModel(), &a.subscriptionPage.view, a.subscriptionActions(), a.now())
		case r.Match(RouteAbout):
			r.Title("关于与更新")
			settings.BuildAbout(c, a.aboutModel(), &a.aboutPage.view, a.aboutActions())
		default:
			r.Title("页面不存在")
			kit.EmptyState(c, "页面不存在", "检查链接或从左侧导航选择页面")
		}
	})
}

// enterRoute 是路由生命周期入口：每次进入路径都刷新该页数据（加载中不重复
// 发起；Loaded 在刷新期间保留上次成功数据继续展示），切换菜单即可拿到最新
// 余额/目录/用量，无需手动点刷新。错误态同样在重新进入时自动重试。
func (a *App) enterRoute(path string) {
	if a.phase != PhaseAuthenticated || a.activeRoute == path {
		return
	}
	if a.activeRoute == RouteAPIKeys {
		a.leaveAPIKeys()
	}
	if a.activeRoute == RouteProfile {
		a.closeProfilePassword()
	}
	if a.activeRoute == RouteAgentSync {
		a.leaveAgentSync()
	}
	if a.activeRoute == RouteSubscription {
		a.closePayment()
	}
	a.activeRoute = path
	switch path {
	case RouteOverview:
		a.loadOverview()
	case RouteBilling:
		a.enterBilling()
	case RouteModels:
		a.enterModels()
	case RouteAPIKeys:
		a.enterAPIKeys()
	case RouteSubscription:
		a.enterSubscription()
	case RouteAgentSync:
		a.enterAgentSync()
	case RouteAbout:
		a.enterAbout()
	}
}

// navigate 侧边栏新选择的推进入口。
func (a *App) navigate(path string) {
	a.router.Push(path)
	a.enterRoute(a.router.Path())
}

// resetToAnonymous 回到未登录态并清空一切用户数据（登出 / 会话失效共用；
// 仅主线程调用）：任何用户数据不得在登出后存活。
func (a *App) resetToAnonymous() {
	a.phase = PhaseAnonymous
	a.ensureDefaultKeyRunning = false
	a.profile = member.Profile{}
	a.agentSyncKeyID = ""
	a.auth.Reset()
	a.askLogout = false
	a.cancelAgentSyncIO()
	a.resetPageState()
	a.activeRoute = ""
	a.router.Replace(RouteOverview)
}

// publish 把状态变更投递回主线程；未 Bind 时丢弃（不应发生）。
func (a *App) publish(fn func()) {
	if a.dispatch != nil {
		a.dispatch.Update(fn)
	}
}

// publishIf 绑定会话身份投递状态变更，并在回调真正执行时再检查身份。
// 因此已在队列中的迟到 auth/加载回调也不能影响后来登录的新账号。
func (a *App) publishIf(epoch uint64, fn func()) {
	a.publish(func() {
		if a.sessionCurrent(epoch) {
			fn()
		}
	})
}

// pageResetter 需要随登出重置的页面状态（Loaded 实现）。
type pageResetter interface {
	resetPage()
}

// track 登记一个页面状态：后续批次给 App 新增 Loaded 字段时必须在此
// 登记，登出/会话失效时才会被重置。
func (a *App) track(st pageResetter) {
	a.pageStates = append(a.pageStates, st)
}

// resetPageState 重置全部已登记页面状态。
func (a *App) resetPageState() {
	for _, st := range a.pageStates {
		st.resetPage()
	}
}
