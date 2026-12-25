package app

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
	"flow-router/internal/ports/portstest"
)

// harness 测试装置：函数字段桩网关 + 内存令牌存储 + 队列 dispatcher +
// 固定测试时钟。async 同步执行（后台任务立即跑完、结果入队 dispatcher），
// runAll 放行回调并补帧。
type harness struct {
	t       testing.TB
	tt      *ui.Tester
	gw      *portstest.GatewayStub
	target  *portstest.AgentTargetStub
	conns   *portstest.AgentConnectionsStub
	system  *portstest.SystemStub
	updater *portstest.UpdaterStub
	store   *portstest.MemTokenStore
	disp    *portstest.DispatcherStub
	a       *App
	now     time.Time
	calls   []string     // 端口/存储调用顺序（"login"/"me"/"refresh"/"save"）
	tokens  ports.Tokens // 初始令牌对（登录/恢复颁发）
	tokens2 ports.Tokens // 刷新轮换出的新令牌对
}

// newHarness 构造装置：默认网关行为全部成功（登录/Me/刷新均记录顺序）。
// 参数为 testing.TB，基准（*testing.B）复用同一装置。
func newHarness(t testing.TB) *harness {
	t.Helper()
	h := &harness{
		t:       t,
		gw:      &portstest.GatewayStub{},
		target:  &portstest.AgentTargetStub{},
		conns:   &portstest.AgentConnectionsStub{},
		system:  &portstest.SystemStub{},
		updater: &portstest.UpdaterStub{Enable: true, Automatic: true},
		store:   &portstest.MemTokenStore{},
		disp:    &portstest.DispatcherStub{},
		tokens:  portstest.NewTokens(),
	}
	h.installGateway()
	a := New(Deps{
		Gateway:          h.gw,
		Tokens:           h.store,
		System:           h.system,
		AgentTarget:      h.target,
		AgentConnections: h.conns,
		Updater:          h.updater,
		Now:              func() time.Time { return h.now },
		Demo:             true,
	})
	a.dispatch = h.disp
	a.async = func(fn func()) { fn() }
	a.subscriptionRetryDelay = 0 // 测试里不等待目录自动重试的 1s 间隔
	h.a = a
	h.tt = ui.NewTester(a.View, 1200, 780)
	return h
}

// installGateway 安装默认成功的网关行为与顺序记录。刷新轮换返回与
// 初始令牌对不同的新对（portstest.NewTokens 是常量，这里显式改写刷新侧
// 令牌值模拟轮换）。
func (h *harness) installGateway() {
	h.tokens = portstest.NewTokens()
	h.tokens2 = ports.Tokens{Token: "at-rotated", RefreshToken: "rt-rotated"}
	h.gw.LoginFunc = func(_ context.Context, _ member.LoginInput) (ports.Tokens, error) {
		h.calls = append(h.calls, "login")
		return h.tokens, nil
	}
	h.gw.MeFunc = func(_ context.Context) (member.Profile, error) {
		h.calls = append(h.calls, "me")
		return member.Profile{UserID: "u1", UserName: "demo",
			Subscription: &member.Subscription{PlanName: "Pro"}}, nil
	}
	h.gw.RefreshFunc = func(_ context.Context, _ string) (ports.Tokens, error) {
		h.calls = append(h.calls, "refresh")
		return h.tokens2, nil
	}
	h.gw.RegisterFunc = func(_ context.Context, _ member.RegisterInput) error { return nil }
	h.gw.SendRegisterCodeFunc = func(_ context.Context, _ string) error { return nil }
	h.gw.LogoutFunc = func(_ context.Context, _ string) error { return nil }
}

// goAnonymous 把会话切到未登录（跳过 Start 的异步恢复）。
func (h *harness) goAnonymous() {
	h.a.phase = PhaseAnonymous
	h.tt.Frame()
}

// withSaveRecorder 让 App 的 TokenStore 换成带顺序记录的包装（save 次序
// 断言用；MemTokenStore 无函数字段，借包装类型记录）。
func (h *harness) withSaveRecorder() {
	h.a.tokens = saveRecorder{TokenStore: h.store, h: h}
}

// saveRecorder 把 TokenStore.Save 的调用记入 calls。
type saveRecorder struct {
	ports.TokenStore
	h *harness
}

// Save 记录顺序后委托内层。
func (s saveRecorder) Save(ctx context.Context, t ports.Tokens) error {
	s.h.calls = append(s.h.calls, "save")
	return s.TokenStore.Save(ctx, t)
}

// advance 推进测试时钟并补帧（倒计时等时间驱动状态用）。
func (h *harness) advance(d time.Duration) {
	h.now = h.now.Add(d)
	h.tt.Advance(d)
	h.tt.Frame()
}

// runAll 放行全部 dispatcher 回调并补帧。
func (h *harness) runAll() {
	h.disp.RunAll()
	h.tt.Frame()
}

// startAuthenticated 预置本地会话并恢复成功进入外壳。
func (h *harness) startAuthenticated() {
	h.t.Helper()
	_ = h.store.Save(context.Background(), h.tokens)
	h.a.Start()
	h.runAll()
	if h.a.phase != PhaseAuthenticated {
		h.t.Fatalf("want authenticated, got %v", h.a.phase)
	}
}

// clickScrolled 点击可能位于弹窗滚动区视口之外的控件：直接点击失败时在窗口
// 中心（弹窗所在）向下滚动后重试。Linux 的 Noto CJK 字形比 macOS 的 PingFang
// 宽，同一弹窗内容更高，底部按钮会落到滚动视口之外（布局尺寸为 0，无法点击）；
// 产品侧弹窗本就可滚动，这里只是让测试与字体度量解耦。
func clickScrolled(t testing.TB, tt *ui.Tester, label string) {
	t.Helper()
	for i := 0; i < 8; i++ {
		if err := tt.Click(label); err == nil {
			return
		}
		tt.Scroll(600, 400, 0, 240)
		tt.Frame()
	}
	t.Fatalf("cannot click %q after scrolling: %q", label, tt.Texts())
}
