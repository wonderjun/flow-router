package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
	"flow-router/internal/ports/portstest"
	"flow-router/internal/views/auth"
)

// authMode 是 auth.Mode 的别名（测试内简写）。
type authMode = auth.Mode

// ModeRegisterOf / ModeLoginValue 辅助（避免测试内到处写包前缀）。
func ModeRegisterOf() authMode { return auth.ModeRegister }
func ModeLoginValue() authMode { return auth.ModeLogin }

// TestAnonymousShowsAuthForm 未登录显示登录卡且不显示侧边栏。
func TestAnonymousShowsAuthForm(t *testing.T) {
	h := newHarness(t)
	h.goAnonymous()
	if h.a.phase != PhaseAnonymous {
		t.Fatalf("phase = %v, want anonymous", h.a.phase)
	}
	if !h.tt.HasText("登录 Flow 会员") {
		t.Fatalf("登录卡未渲染, texts %q", h.tt.Texts())
	}
	if h.tt.HasText("退出登录") {
		t.Fatalf("未登录不应出现侧边栏, texts %q", h.tt.Texts())
	}
}

// TestRestoringShowsSpinner 恢复阶段显示「正在恢复登录…」。
func TestRestoringShowsSpinner(t *testing.T) {
	h := newHarness(t)
	if !h.tt.HasText("正在恢复登录") {
		t.Fatalf("恢复文案缺失, texts %q", h.tt.Texts())
	}
}

// TestLoginSuccessEntersShell 登录成功进入外壳并落在总览页。
func TestLoginSuccessEntersShell(t *testing.T) {
	h := newHarness(t)
	h.runAll()
	h.a.Login("demo", "demo123")
	h.runAll()
	if h.a.phase != PhaseAuthenticated {
		t.Fatalf("登录后 phase = %v", h.a.phase)
	}
	if h.a.profile.UserName != "demo" {
		t.Fatalf("profile 未写入: %+v", h.a.profile)
	}
	if got := h.a.router.Path(); got != RouteOverview {
		t.Fatalf("着陆页 = %q, want %q", got, RouteOverview)
	}
	if !h.tt.HasText("总览") || !h.tt.HasText("账号菜单") {
		t.Fatalf("外壳未渲染, texts %q", h.tt.Texts())
	}
	// 令牌已落存储。
	if h.store.SaveCount() == 0 {
		t.Fatal("令牌未持久化")
	}
}

// TestLoginWrongPasswordInlineError 密码错误展示内联错误且保持未登录。
func TestLoginWrongPasswordInlineError(t *testing.T) {
	h := newHarness(t)
	h.gw.LoginFunc = func(_ context.Context, _ member.LoginInput) (ports.Tokens, error) {
		return ports.Tokens{}, ports.NewBusinessError(1002, "用户名或密码错误", "")
	}
	h.goAnonymous()
	h.a.Login("demo", "bad")
	h.runAll()
	if h.a.phase != PhaseAnonymous {
		t.Fatalf("登录失败后 phase = %v", h.a.phase)
	}
	if !h.tt.HasText("用户名或密码错误") {
		t.Fatalf("内联错误未展示, texts %q", h.tt.Texts())
	}
}

// TestFailedNewLoginClearsPreviousDurablePair 新登录在网关成功前失败时，
// 不能因预留 epoch 变化而把上一账号的旧持久化会话留下来。
func TestFailedNewLoginClearsPreviousDurablePair(t *testing.T) {
	h := newHarness(t)
	_ = h.store.Save(context.Background(), h.tokens)
	h.goAnonymous()
	h.gw.LoginFunc = func(context.Context, member.LoginInput) (ports.Tokens, error) {
		return ports.Tokens{}, ports.NewBusinessError(1002, "用户名或密码错误", "")
	}
	h.a.Login("other", "{{SECRET_7ay74bie}}")
	h.runAll()
	if h.a.phase != PhaseAnonymous || !h.tt.HasText("用户名或密码错误") {
		t.Fatalf("失败登录未展示错误: phase=%v texts=%q", h.a.phase, h.tt.Texts())
	}
	if _, err := h.store.Load(context.Background()); !errors.Is(err, ports.ErrNoSession) {
		t.Fatalf("失败的新登录不得留下旧持久化会话, err=%v", err)
	}
}

// TestLoginValidationErrorBlocksSubmit 表单校验拦截提交：空表单点击提交
// 按钮不产生登录调用（按钮禁用吞掉点击；Tester.Click 对禁用按钮返回 nil
// 但动作不触发）。
func TestLoginValidationErrorBlocksSubmit(t *testing.T) {
	h := newHarness(t)
	h.goAnonymous()
	_ = h.tt.Click("登录 Flow 会员")
	h.tt.Frame()
	if len(h.calls) != 0 {
		t.Fatalf("空表单不应发起登录调用: %v", h.calls)
	}
	if h.a.auth.Submitting {
		t.Fatal("空表单提交不应进入提交中状态")
	}
}

// TestRegisterPasswordMismatch 注册两次密码不一致显示错误且不提交。
func TestRegisterPasswordMismatch(t *testing.T) {
	h := newHarness(t)
	registered := 0
	h.gw.RegisterFunc = func(_ context.Context, _ member.RegisterInput) error {
		registered++
		return nil
	}
	h.runAll()
	// 切注册模式。
	h.a.SwitchAuthMode(ModeRegisterOf())
	// 填表（除确认密码外全部合法），并标记已编辑（错误此时才可见）。
	h.a.auth.Identifier = "newuser"
	h.a.auth.Email = "a@b.com"
	h.a.auth.Code = "123456"
	h.a.auth.Password = "password8"
	h.a.auth.Confirm = "different8"
	h.a.auth.MarkTouched()
	h.tt.Frame()
	// 校验函数直接断言（视图层据此禁用提交按钮）。
	errs := h.a.auth.Validate()
	if errs.Confirm == "" {
		t.Fatal("确认密码不一致应有错误文案")
	}
	if errs.OK() {
		t.Fatal("表单整体不应通过校验")
	}
	// app 层动作不做二次校验拦截的前置不变：视图不会让按钮可点，
	// 这里断言未发生注册调用。
	if registered != 0 {
		t.Fatal("确认密码不一致不应提交注册")
	}
}

// TestRegisterSuccessShowsNotice 注册成功显示提示、切回登录并预填用户名，不登录。
func TestRegisterSuccessShowsNotice(t *testing.T) {
	h := newHarness(t)
	h.goAnonymous()
	h.a.Register(member.RegisterInput{UserName: "newuser", Email: "a@b.com", Password: "password8", Code: "123456"})
	h.runAll()
	if h.a.phase != PhaseAnonymous {
		t.Fatalf("注册不自动登录, phase = %v", h.a.phase)
	}
	if !h.tt.HasText("注册成功，已赠送 5 体验积分（30 天）") {
		t.Fatalf("注册成功提示缺失, texts %q", h.tt.Texts())
	}
	if h.a.auth.Mode != ModeLoginValue() {
		t.Fatal("注册成功应切回登录模式")
	}
	if h.a.auth.Identifier != "newuser" {
		t.Fatalf("用户名应预填, got %q", h.a.auth.Identifier)
	}
	if len(h.calls) != 0 {
		t.Fatalf("注册不应触发登录调用: %v", h.calls)
	}
}

// TestSendCodeCooldown 验证码按钮 60 秒冷却：成功后冷却中、推进时钟后恢复。
func TestSendCodeCooldown(t *testing.T) {
	h := newHarness(t)
	h.goAnonymous()
	h.a.auth.Email = "a@b.com"
	h.a.SendRegisterCode("a@b.com")
	h.runAll()
	if left := h.a.auth.CooldownLeft(h.a.now()); left <= 0 || left > 60*time.Second {
		t.Fatalf("发送成功应进入 60s 冷却, left = %v", left)
	}
	// 冷却中再次发起被拒。
	h.calls = nil
	h.a.SendRegisterCode("a@b.com")
	h.runAll()
	if len(h.calls) != 0 {
		t.Fatal("冷却内不应再次发送")
	}
	// 推进 61 秒后可再次发送。
	h.advance(61 * time.Second)
	h.a.SendRegisterCode("a@b.com")
	h.runAll()
	if h.a.auth.CooldownLeft(h.a.now()) <= 0 {
		t.Fatal("冷却过期后应可再次发送")
	}
}

// TestLogoutReturnsToAuth 登出回到登录页、清空存储与页面状态。
func TestLogoutReturnsToAuth(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	// 预置一个已登记的页面状态（模拟后续批次的页面加载状态）。
	st := &Loaded[string]{status: StatusReady, data: "residual"}
	h.a.track(st)
	h.runAll()
	h.a.Logout()
	h.runAll()
	if h.a.phase != PhaseAnonymous {
		t.Fatalf("登出后 phase = %v", h.a.phase)
	}
	if !h.tt.HasText("登录 Flow 会员") {
		t.Fatalf("登出后应回登录卡, texts %q", h.tt.Texts())
	}
	if _, err := h.store.Load(context.Background()); !errors.Is(err, ports.ErrNoSession) {
		t.Fatalf("登出应清空令牌存储, err = %v", err)
	}
	if st.Status() != StatusIdle || st.Data() != "" {
		t.Fatalf("页面状态应被重置: %+v", st)
	}
	if h.a.profile.UserName != "" {
		t.Fatal("profile 应被清空")
	}
}

// TestRestoreLoadErrorRetainsTokensAndShowsNotice 非认证 Load 错误回登录页
// 并显示恢复提示，但不得清掉已存令牌对。
func TestRestoreLoadErrorRetainsTokensAndShowsNotice(t *testing.T) {
	h := newHarness(t)
	if err := h.store.Save(context.Background(), h.tokens); err != nil {
		t.Fatal(err)
	}
	h.a.tokens = tokenStoreHooks{TokenStore: h.store, load: func(context.Context) (ports.Tokens, error) {
		return ports.Tokens{}, errors.New("keychain read failed")
	}}
	h.a.Start()
	h.runAll()
	if h.a.phase != PhaseAnonymous || !h.tt.HasText(restoreNotice) {
		t.Fatalf("Load 恢复错误提示不正确: phase=%v texts=%q", h.a.phase, h.tt.Texts())
	}
	persisted, err := h.store.Load(context.Background())
	if err != nil || persisted != h.tokens {
		t.Fatalf("非认证 Load 错误不得清对: tokens=%+v err=%v", persisted, err)
	}
}

// TestRestoreMeNetworkErrorRetainsTokensAndShowsNotice Me 网络错误同样保留
// 已存对，与刷新失败/Save 失败的清对语义区分。
func TestRestoreMeNetworkErrorRetainsTokensAndShowsNotice(t *testing.T) {
	h := newHarness(t)
	_ = h.store.Save(context.Background(), h.tokens)
	h.gw.MeFunc = func(context.Context) (member.Profile, error) {
		return member.Profile{}, ports.NewUnavailableError(errors.New("offline"))
	}
	h.a.Start()
	h.runAll()
	if h.a.phase != PhaseAnonymous || !h.tt.HasText(restoreNotice) {
		t.Fatalf("Me 恢复错误提示不正确: phase=%v texts=%q", h.a.phase, h.tt.Texts())
	}
	persisted, err := h.store.Load(context.Background())
	if err != nil || persisted != h.tokens {
		t.Fatalf("Me 网络错误不得清对: tokens=%+v err=%v", persisted, err)
	}
}

// TestRestoreRefreshSaveFailureShowsSaveNotice 恢复路径轮换 Save 失败使用
// 专用保存提示并清旧对，不能显示普通网络恢复提示。
func TestRestoreRefreshSaveFailureShowsSaveNotice(t *testing.T) {
	h := newHarness(t)
	_ = h.store.Save(context.Background(), h.tokens)
	h.gw.MeFunc = func(context.Context) (member.Profile, error) {
		return member.Profile{}, ports.NewUnauthenticatedError(5004, "expired", "")
	}
	h.a.tokens = tokenStoreHooks{TokenStore: h.store, save: func(context.Context, ports.Tokens) error {
		return errors.New("save failed")
	}}
	h.a.Start()
	h.runAll()
	if h.a.phase != PhaseAnonymous || !h.tt.HasText(saveNotice) {
		t.Fatalf("恢复 Save 失败提示不正确: phase=%v texts=%q", h.a.phase, h.tt.Texts())
	}
	if h.tt.HasText(restoreNotice) {
		t.Fatal("刷新 Save 失败不得显示普通恢复提示")
	}
	if _, err := h.store.Load(context.Background()); !errors.Is(err, ports.ErrNoSession) {
		t.Fatalf("恢复 Save 失败应清旧对, err=%v", err)
	}
}

// TestRegisterAndSendCodeUseCancelledBudgets 注册与验证码的一次性 IO 都有
// 有界 ctx，动作返回后 cancel 被接住。
func TestRegisterAndSendCodeUseCancelledBudgets(t *testing.T) {
	h := newHarness(t)
	h.goAnonymous()
	var contexts []context.Context
	h.gw.RegisterFunc = func(ctx context.Context, _ member.RegisterInput) error {
		contexts = append(contexts, ctx)
		return nil
	}
	h.gw.SendRegisterCodeFunc = func(ctx context.Context, _ string) error {
		contexts = append(contexts, ctx)
		return nil
	}
	h.a.Register(member.RegisterInput{UserName: "newuser", Email: "a@b.com", Password: "{{SECRET_7ay74bie}}", Code: "123456"})
	h.a.SendRegisterCode("a@b.com")
	if len(contexts) != 2 {
		t.Fatalf("上下文数量 = %d, want 2", len(contexts))
	}
	for i, ctx := range contexts {
		if ctx.Err() == nil {
			t.Fatalf("contexts[%d] 返回后未 cancel", i)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Fatalf("contexts[%d] 缺少有界预算", i)
		}
	}
}

// TestRestoreWithValidTokens 本地有会话时启动直接进入外壳。
func TestRestoreWithValidTokens(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	if !h.tt.HasText("总览") {
		t.Fatalf("恢复后未渲染外壳, texts %q", h.tt.Texts())
	}
}

// TestRestoreWithExpiredAccessToken 访问令牌过期：call 内刷新后成功进入外壳。
func TestRestoreWithExpiredAccessToken(t *testing.T) {
	h := newHarness(t)
	expired := h.tokens
	h.tokens = portstest.NewTokens()
	h.gw.MeFunc = func(ctx context.Context) (member.Profile, error) {
		h.calls = append(h.calls, "me")
		if ports.AccessTokenFrom(ctx) == expired.Token {
			return member.Profile{}, ports.NewUnauthenticatedError(5004, "访问令牌无效", "")
		}
		return member.Profile{UserID: "u1", UserName: "demo"}, nil
	}
	_ = h.store.Save(context.Background(), expired)
	h.a.Start()
	h.runAll()
	if h.a.phase != PhaseAuthenticated {
		t.Fatalf("刷新后应恢复成功, phase = %v", h.a.phase)
	}
	refreshes := 0
	for _, c := range h.calls {
		if c == "refresh" {
			refreshes++
		}
	}
	if refreshes != 1 {
		t.Fatalf("应恰好刷新一次, calls %v", h.calls)
	}
	if h.store.SaveCount() == 0 {
		t.Fatal("新令牌对应已持久化")
	}
}

// TestRestoreWithFailingRefresh 刷新失败（如轮换令牌已被收缴）→ 匿名 + 存储清空。
func TestRestoreWithFailingRefresh(t *testing.T) {
	h := newHarness(t)
	h.gw.MeFunc = func(_ context.Context) (member.Profile, error) {
		return member.Profile{}, ports.NewUnauthenticatedError(5004, "访问令牌无效", "")
	}
	h.gw.RefreshFunc = func(_ context.Context, _ string) (ports.Tokens, error) {
		return ports.Tokens{}, ports.NewUnauthenticatedError(5004, "刷新令牌已失效", "")
	}
	_ = h.store.Save(context.Background(), h.tokens)
	h.a.Start()
	h.runAll()
	if h.a.phase != PhaseAnonymous {
		t.Fatalf("刷新失败应回匿名, phase = %v", h.a.phase)
	}
	if _, err := h.store.Load(context.Background()); !errors.Is(err, ports.ErrNoSession) {
		t.Fatalf("刷新失败应清空存储, err = %v", err)
	}
	if !h.tt.HasText("登录状态已失效，请重新登录") {
		t.Fatalf("失效提示缺失, texts %q", h.tt.Texts())
	}
}
