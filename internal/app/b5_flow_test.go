package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

func startB5Profile(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.a.router.Transition = ui.TransitionNone
	h.startAuthenticated()
	h.a.navigate(RouteProfile)
	h.runAll()
	return h
}

func openB5Password(h *harness) {
	if err := h.tt.Click("修改密码"); err != nil {
		h.t.Fatal(err)
	}
	h.tt.Frame()
}

func TestB5PasswordValidationPendingAndSuccessExpiresLocalSession(t *testing.T) {
	h := startB5Profile(t)
	changes := 0
	h.gw.ChangePasswordFunc = func(_ context.Context, in member.ChangePasswordInput) error {
		changes++
		h.calls = append(h.calls, "change")
		if in.OldPassword != "old666" || in.NewPassword != "new666" {
			t.Fatalf("password was trimmed or changed: %+v", in)
		}
		return nil
	}
	var jobs b4JobQueue
	h.a.async = jobs.async
	openB5Password(h)
	b4TypeInto(t, h.tt, "旧密码", "old666")
	b4TypeInto(t, h.tt, "新密码", "new666")
	b4TypeInto(t, h.tt, "确认新密码", "new667")
	if !h.tt.HasText("两次输入的新密码不一致") {
		t.Fatalf("inline mismatch missing: %q", h.tt.Texts())
	}
	submit, ok := h.tt.AccessByRole(ui.RoleButton, "确认修改")
	if !ok || !submit.Disabled {
		t.Fatalf("invalid request not blocked: %+v", submit)
	}
	h.a.submitProfilePassword()
	if changes != 0 || len(jobs.jobs) != 0 {
		t.Fatal("invalid password request reached gateway")
	}
	h.a.profilePage.view.Password.Confirm = "new666"
	h.tt.Frame()
	if err := h.tt.Click("确认修改"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if changes != 0 || len(jobs.jobs) != 1 || !h.a.profilePage.view.Password.Pending {
		t.Fatalf("pending submit not single-flight: changes=%d jobs=%d state=%+v", changes, len(jobs.jobs), h.a.profilePage.view.Password)
	}
	for _, label := range []string{"旧密码", "新密码", "确认新密码"} {
		field, ok := h.tt.AccessByRole(ui.RoleTextField, label)
		if !ok || !field.Disabled {
			t.Fatalf("pending field %q invalid: %+v", label, field)
		}
	}
	b4DismissPendingDialog(t, h)
	if !h.a.profilePage.view.Password.Open {
		t.Fatal("pending password dialog dismissed")
	}
	h.a.submitProfilePassword()
	if len(jobs.jobs) != 1 {
		t.Fatal("duplicate password submit queued another request")
	}
	meCalls := strings.Count(strings.Join(h.calls, ","), "me")
	jobs.runNext(t)
	h.runAll()
	if changes != 1 || strings.Count(strings.Join(h.calls, ","), "me") != meCalls || strings.Contains(strings.Join(h.calls, ","), "refresh") {
		t.Fatalf("success must not send Me/refresh: calls=%q", h.calls)
	}
	if h.a.phase != PhaseAnonymous || h.a.auth.Toast.Msg != passwordChangedNotice || !h.tt.HasText(passwordChangedNotice) {
		t.Fatalf("success did not return to login: phase=%v notice=%q texts=%q", h.a.phase, h.a.auth.Toast.Msg, h.tt.Texts())
	}
	if _, err := h.store.Load(context.Background()); !errors.Is(err, ports.ErrNoSession) {
		t.Fatalf("local session not cleared: %v", err)
	}
	password := h.a.profilePage.view.Password
	if password.Open || password.Pending || password.OldPassword != "" || password.NewPassword != "" || password.Confirm != "" || password.ServerError != "" {
		t.Fatalf("password draft survived success: %+v", password)
	}
	if h.a.profilePage.passwordInFlight {
		t.Fatal("password in-flight gate survived success reset")
	}
}

func TestB5PasswordInFlightSurvivesRouteRoundTripAndFailureAllowsRetry(t *testing.T) {
	h := startB5Profile(t)
	const oldFailure = "旧请求失败"
	changes := 0
	h.gw.ChangePasswordFunc = func(context.Context, member.ChangePasswordInput) error {
		changes++
		if changes == 1 {
			return ports.NewBusinessError(1002, oldFailure, "")
		}
		return nil
	}
	var jobs b4JobQueue
	h.a.async = jobs.async
	openB5Password(h)
	st := &h.a.profilePage.view.Password
	st.OldPassword, st.NewPassword, st.Confirm, st.Touched = "old666", "new666", "new666", true
	h.a.submitProfilePassword()
	if changes != 0 || len(jobs.jobs) != 1 || !h.a.profilePage.passwordInFlight || !st.Pending {
		t.Fatalf("first password request not pending: changes=%d jobs=%d inFlight=%v state=%+v", changes, len(jobs.jobs), h.a.profilePage.passwordInFlight, st)
	}

	h.a.navigate(RouteOverview)
	if st.Open || st.Pending || st.Touched || st.OldPassword != "" || st.NewPassword != "" || st.Confirm != "" || st.ServerError != "" {
		t.Fatalf("leaving profile did not clear password draft: %+v", st)
	}
	if !h.a.profilePage.passwordInFlight {
		t.Fatal("leaving profile cleared the in-flight write gate")
	}
	h.a.navigate(RouteProfile)
	h.tt.Frame()
	button, ok := h.tt.AccessByRole(ui.RoleButton, "修改中…")
	if !ok || !button.Disabled {
		t.Fatalf("returned profile did not show pending password write: %+v", button)
	}
	h.a.openProfilePassword()
	if st.Open {
		t.Fatal("profile reopened a password form while write was in flight")
	}

	// 即便旧表单被重新构造成可用草稿，提交门也必须独立于表单 Pending 生效。
	// 往返经过总览会排队一次总览刷新（切换菜单即刷新），提交本身不得再新增任务。
	before := len(jobs.jobs)
	st.Open = true
	st.OldPassword, st.NewPassword, st.Confirm, st.Touched = "old666", "new666", "new666", true
	h.a.submitProfilePassword()
	if changes != 0 || len(jobs.jobs) != before || st.Pending {
		t.Fatalf("route round trip queued a duplicate password write: changes=%d jobs=%d state=%+v", changes, len(jobs.jobs), st)
	}
	h.a.closeProfilePassword()

	jobs.runNext(t)
	h.runAll()
	if changes != 1 || h.a.profilePage.passwordInFlight || st.Open || st.ServerError != "" {
		t.Fatalf("old failure did not clear only the in-flight gate: changes=%d inFlight=%v state=%+v", changes, h.a.profilePage.passwordInFlight, st)
	}
	if h.tt.HasText(oldFailure) {
		t.Fatalf("old failure leaked into returned profile: %q", h.tt.Texts())
	}
	// 往返总览排队的刷新任务与密码流程无关，先跑完以免干扰后续任务计数。
	for len(jobs.jobs) > 0 {
		jobs.runNext(t)
		h.runAll()
	}
	button, ok = h.tt.AccessByRole(ui.RoleButton, "修改密码")
	if !ok || button.Disabled {
		t.Fatalf("profile did not recover after old failure: %+v", button)
	}

	openB5Password(h)
	if h.tt.HasText(oldFailure) {
		t.Fatalf("old failure leaked into new password dialog: %q", h.tt.Texts())
	}
	st.OldPassword, st.NewPassword, st.Confirm, st.Touched = "old666", "new666", "new666", true
	h.a.submitProfilePassword()
	if changes != 1 || len(jobs.jobs) != 1 || !h.a.profilePage.passwordInFlight || !st.Pending {
		t.Fatalf("new password request not accepted after old failure: changes=%d jobs=%d inFlight=%v state=%+v", changes, len(jobs.jobs), h.a.profilePage.passwordInFlight, st)
	}
	jobs.runNext(t)
	h.runAll()
	if changes != 2 || h.a.phase != PhaseAnonymous || h.a.auth.Toast.Msg != passwordChangedNotice {
		t.Fatalf("retry after old failure did not succeed: changes=%d phase=%v notice=%q", changes, h.a.phase, h.a.auth.Toast.Msg)
	}
}

func TestB5PasswordBusinessAndNetworkFailuresRemainRetryable(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "业务失败", err: ports.NewBusinessError(1002, "旧密码不正确", "")},
		{name: "网络失败", err: ports.NewUnavailableError(errors.New("synthetic offline"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := startB5Profile(t)
			changes := 0
			h.gw.ChangePasswordFunc = func(context.Context, member.ChangePasswordInput) error {
				changes++
				if changes == 1 {
					return tc.err
				}
				return nil
			}
			openB5Password(h)
			st := &h.a.profilePage.view.Password
			st.OldPassword, st.NewPassword, st.Confirm, st.Touched = "old666", "new666", "new666", true
			h.a.submitProfilePassword()
			h.runAll()
			if changes != 1 || h.a.phase != PhaseAuthenticated || st.Pending || st.ServerError != ports.ErrorMessage(tc.err) {
				t.Fatalf("failure not inline/retryable: changes=%d phase=%v state=%+v", changes, h.a.phase, st)
			}
			if strings.Contains(strings.Join(h.calls, ","), "refresh") {
				t.Fatalf("non-auth failure auto-refreshed/retried: %q", h.calls)
			}
			if st.OldPassword != "old666" || st.NewPassword != "new666" || st.Confirm != "new666" {
				t.Fatalf("failure discarded draft: %+v", st)
			}
			if err := h.tt.Click("确认修改"); err != nil {
				t.Fatal(err)
			}
			h.runAll()
			if changes != 2 || h.a.phase != PhaseAnonymous || h.a.auth.Toast.Msg != passwordChangedNotice {
				t.Fatalf("explicit retry failed: changes=%d phase=%v notice=%q", changes, h.a.phase, h.a.auth.Toast.Msg)
			}
		})
	}
}

func TestB5PasswordLateErrorDoesNotPolluteOtherRouteOrReopenedDraft(t *testing.T) {
	h := startB5Profile(t)
	h.gw.ChangePasswordFunc = func(context.Context, member.ChangePasswordInput) error {
		return ports.NewBusinessError(1002, "迟到旧错误", "")
	}
	var jobs b4JobQueue
	h.a.async = jobs.async
	openB5Password(h)
	st := &h.a.profilePage.view.Password
	st.OldPassword, st.NewPassword, st.Confirm, st.Touched = "old666", "new666", "new666", true
	h.a.submitProfilePassword()
	h.a.navigate(RouteOverview)
	h.runAll()
	if st.Open || st.OldPassword != "" || st.NewPassword != "" || st.Confirm != "" || st.ServerError != "" || st.Pending {
		t.Fatalf("leaving profile did not clear draft: %+v", st)
	}
	jobs.runNext(t)
	h.runAll()
	if h.a.activeRoute != RouteOverview || h.tt.HasText("迟到旧错误") {
		t.Fatalf("late error polluted another route: route=%q texts=%q", h.a.activeRoute, h.tt.Texts())
	}
	h.a.navigate(RouteProfile)
	h.tt.Frame()
	openB5Password(h)
	if st.Open != true || st.OldPassword != "" || st.NewPassword != "" || st.Confirm != "" || st.ServerError != "" || st.Pending {
		t.Fatalf("late error polluted reopened dialog: %+v", st)
	}
}

func TestB5PasswordSuccessAfterSwitchingPageStillReturnsToLogin(t *testing.T) {
	h := startB5Profile(t)
	h.gw.ChangePasswordFunc = func(context.Context, member.ChangePasswordInput) error { return nil }
	var jobs b4JobQueue
	h.a.async = jobs.async
	openB5Password(h)
	st := &h.a.profilePage.view.Password
	st.OldPassword, st.NewPassword, st.Confirm, st.Touched = "old666", "new666", "new666", true
	h.a.submitProfilePassword()
	h.a.navigate(RouteOverview)
	jobs.runNext(t)
	h.runAll()
	if h.a.phase != PhaseAnonymous || h.a.auth.Toast.Msg != passwordChangedNotice {
		t.Fatalf("same-session page switch avoided re-login: phase=%v notice=%q", h.a.phase, h.a.auth.Toast.Msg)
	}
}

func TestB5LatePasswordSuccessCannotExpireNewSession(t *testing.T) {
	h := startB5Profile(t)
	h.gw.ChangePasswordFunc = func(context.Context, member.ChangePasswordInput) error { return nil }
	var jobs b4JobQueue
	h.a.async = jobs.async
	openB5Password(h)
	st := &h.a.profilePage.view.Password
	st.OldPassword, st.NewPassword, st.Confirm, st.Touched = "old666", "new666", "new666", true
	h.a.submitProfilePassword()
	h.a.Logout()
	if h.a.profilePage.passwordInFlight {
		t.Fatal("logout did not clear the password in-flight gate")
	}
	h.tokens = ports.Tokens{Token: "at-new-session", RefreshToken: "rt-new-session"}
	h.gw.MeFunc = func(context.Context) (member.Profile, error) {
		return member.Profile{UserID: "u2", UserName: "new-user"}, nil
	}
	h.a.Login("new-user", "new-password")
	if len(jobs.jobs) != 3 {
		t.Fatalf("want old-change/logout-cleanup/new-login jobs, got %d", len(jobs.jobs))
	}
	// 先完成新会话，再放行旧会话成功与旧清理，验证 epoch/durableEpoch 隔离。
	oldChange, oldCleanup, newLogin := jobs.jobs[0], jobs.jobs[1], jobs.jobs[2]
	jobs.jobs = []func(){newLogin}
	jobs.runNext(t)
	h.runAll()
	if h.a.phase != PhaseAuthenticated || h.a.profile.UserName != "new-user" || h.a.auth.Toast.Msg != "" {
		t.Fatalf("new session not established: phase=%v profile=%+v notice=%q", h.a.phase, h.a.profile, h.a.auth.Toast.Msg)
	}
	jobs.jobs = []func(){oldChange, oldCleanup}
	jobs.runNext(t) // 旧改密成功
	h.runAll()
	jobs.runNext(t) // 旧登出清理
	h.runAll()
	if h.a.phase != PhaseAuthenticated || h.a.profile.UserName != "new-user" || h.a.auth.Toast.Msg != "" {
		t.Fatalf("late old success expired new session: phase=%v profile=%+v notice=%q", h.a.phase, h.a.profile, h.a.auth.Toast.Msg)
	}
	stored, err := h.store.Load(context.Background())
	if err != nil || stored != h.tokens {
		t.Fatalf("late cleanup cleared new persisted session: tokens=%+v err=%v", stored, err)
	}
}

func b5SubscriptionData() (billing.Balance, billing.CreditSummary, []billing.Plan, []billing.Pack) {
	expires := "2026-12-09T12:00:00Z"
	balance := billing.Balance{Balance: "397.5", Entitlement: member.Entitlement{
		PlanCode: member.PlanCodePro, ExpireAt: expires, Features: map[string]bool{member.FeaturePackPurchase: true},
	}, Subscription: &member.Subscription{PlanCode: member.PlanCodePro, PlanName: "Pro", ExpireAt: "2026-12-09 20:00:00"}}
	credits := billing.CreditSummary{Balance: "397.5", TotalCredits: "500", UsedCredits: "102.5", LifetimeGrantedCredits: "1500"}
	plans := []billing.Plan{
		{PlanID: "plan-lite", PlanCode: member.PlanCodeLite, PlanName: "Lite", Status: "active", SortOrder: 10, PriceCents: 3990, CreditsPerCycle: "100"},
		{PlanID: "plan-standard", PlanCode: member.PlanCodeStandard, PlanName: "Standard", Status: "active", SortOrder: 20, PriceCents: 5990, CreditsPerCycle: "200"},
		{PlanID: "plan-pro", PlanCode: member.PlanCodePro, PlanName: "Pro", Status: "active", SortOrder: 30, PriceCents: 11990, CreditsPerCycle: "500"},
		{PlanID: "plan-max", PlanCode: member.PlanCodeMax, PlanName: "Max", Status: "active", SortOrder: 40, PriceCents: 19990, CreditsPerCycle: "1000"},
	}
	packs := []billing.Pack{
		{PackID: "pack-100", PackName: "加油包 100", Credits: "100", PriceCents: 2500, Kind: billing.PackKindPack, Status: "active", SortOrder: 10},
		{PackID: "pack-300", PackName: "加油包 300", Credits: "300", PriceCents: 6500, Kind: billing.PackKindPack, Status: "active", SortOrder: 20},
		{PackID: "pack-1000", PackName: "加油包 1000", Credits: "1000", PriceCents: 19900, Kind: billing.PackKindPack, Status: "active", SortOrder: 30},
	}
	return balance, credits, plans, packs
}

func TestB5SubscriptionFourLeavesRetryLocalCtaAndLogoutReset(t *testing.T) {
	h := newHarness(t)
	h.a.router.Transition = ui.TransitionNone
	h.now = time.Date(2026, 11, 29, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	balance, credits, plans, packs := b5SubscriptionData()
	balanceCalls, creditCalls, planCalls, packCalls := 0, 0, 0, 0
	failPacks := true
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) { balanceCalls++; return balance, nil }
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) { creditCalls++; return credits, nil }
	h.gw.PlansFunc = func(context.Context) ([]billing.Plan, error) { planCalls++; return plans, nil }
	h.gw.PacksFunc = func(context.Context) ([]billing.Pack, error) {
		packCalls++
		if failPacks {
			return nil, ports.NewUnavailableError(errors.New("synthetic catalog outage"))
		}
		return packs, nil
	}
	h.startAuthenticated()
	balanceCalls, creditCalls, planCalls, packCalls = 0, 0, 0, 0
	h.a.navigate(RouteSubscription)
	h.runAll()
	if m := h.a.subscriptionModel(); balanceCalls != 1 || creditCalls != 1 || planCalls != 1 || packCalls != 1 || !m.HasData || m.PacksReady || m.PacksErr == nil {
		t.Fatalf("first-leaf load wrong: calls=%d/%d/%d/%d model=%+v", balanceCalls, creditCalls, planCalls, packCalls, m)
	}
	if !h.tt.HasText("加油包目录加载失败") {
		t.Fatalf("leaf error not visible: %q", h.tt.Texts())
	}
	failPacks = false
	// 目录错误卡位于页面下方（会员区与方案目录仍正常渲染），先滚到底再点重试。
	h.tt.Scroll(900, 500, 0, 4000)
	h.tt.Frame()
	if err := h.tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	h.runAll()
	if balanceCalls != 2 || creditCalls != 2 || planCalls != 2 || packCalls != 2 || !h.a.subscriptionModel().PacksReady {
		t.Fatalf("retry did not reload all leaves: %d/%d/%d/%d model=%+v", balanceCalls, creditCalls, planCalls, packCalls, h.a.subscriptionModel())
	}
	h.tt.Scroll(900, 500, 0, 620)
	h.tt.Frame()
	installPaymentStub(h)
	h.a.paymentPollDelay = time.Millisecond
	if err := h.tt.Click("升级到 Max"); err != nil {
		t.Fatal(err)
	}
	h.runAll()
	payment := h.a.subscriptionPage.payment
	if payment == nil || !h.tt.HasText("支付宝支付") {
		t.Fatalf("pay CTA did not open payment panel: %q", h.tt.Texts())
	}
	// 同步 async 下轮询链在放行期间整体结算：查询第二次到账为已支付，
	// 轮询停止并触发四叶刷新。
	if payment.Polling || payment.Order.PayStatus != billing.PayStatusPaid {
		t.Fatalf("payment did not settle paid: %+v", payment)
	}
	if h.a.subscriptionPage.view.Toast.Msg != "支付成功，权益已到账。" {
		t.Fatalf("arrival notice wrong: %q", h.a.subscriptionPage.view.Toast.Msg)
	}
	if err := h.tt.Click("账号菜单"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.Click("退出登录"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if err := h.tt.Click("退出"); err != nil {
		t.Fatal(err)
	}
	h.runAll()
	p := &h.a.subscriptionPage
	if h.a.phase != PhaseAnonymous || p.balance.Status() != StatusIdle || p.credits.Status() != StatusIdle || p.plans.Status() != StatusIdle || p.packs.Status() != StatusIdle || p.view.Toast.Msg != "" {
		t.Fatalf("logout did not reset subscription: phase=%v page=%+v", h.a.phase, p)
	}
}

func TestB5SubscriptionTrialPackCtaIsDisabledAndCannotPay(t *testing.T) {
	h := newHarness(t)
	h.a.router.Transition = ui.TransitionNone
	h.now = time.Date(2026, 11, 29, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	balance, credits, plans, packs := b5SubscriptionData()
	balance.Entitlement = member.Entitlement{PlanCode: member.PlanCodeFree, IsTrial: true, ExpireAt: "2026-12-04T12:00:00Z", Features: map[string]bool{}}
	balance.Balance = "999999"
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) { return balance, nil }
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) { return credits, nil }
	h.gw.PlansFunc = func(context.Context) ([]billing.Plan, error) { return plans, nil }
	h.gw.PacksFunc = func(context.Context) ([]billing.Pack, error) { return packs, nil }
	h.startAuthenticated()
	h.a.navigate(RouteSubscription)
	h.runAll()
	if !h.tt.HasText("体验剩余 5 天") || !h.tt.HasText("订阅 Lite") || !h.tt.HasText("体验档不包含加油包增购权益") {
		t.Fatalf("trial state missing: %q", h.tt.Texts())
	}
	h.tt.Scroll(900, 500, 0, 900)
	h.tt.Frame()
	button, ok := h.tt.AccessByRole(ui.RoleButton, "暂不可增购")
	if !ok || !button.Disabled {
		t.Fatalf("trial pack CTA not disabled: %+v", button)
	}
	_ = h.tt.Click("暂不可增购") // Tester 可命中禁用控件；动作树不应触发 Pay。
	h.tt.Frame()
	if h.a.subscriptionPage.view.Toast.Msg != "" || h.a.phase != PhaseAuthenticated {
		t.Fatalf("trial CTA triggered payment/session change: notice=%q phase=%v", h.a.subscriptionPage.view.Toast.Msg, h.a.phase)
	}
}

// TestB5SubscriptionRefreshPublishesOnceWithPerLeafErrors 锁定合并发布：
// 一次用户刷新只放行一个 dispatcher 回调（一次可见完成发布），部分叶失败
// 仍保留逐叶错误与其余叶的新数据。
func TestB5SubscriptionRefreshPublishesOnceWithPerLeafErrors(t *testing.T) {
	h := newHarness(t)
	h.a.router.Transition = ui.TransitionNone
	h.now = time.Date(2026, 11, 29, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	balance, credits, plans, packs := b5SubscriptionData()
	failPacks := false
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) { return balance, nil }
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) { return credits, nil }
	h.gw.PlansFunc = func(context.Context) ([]billing.Plan, error) { return plans, nil }
	h.gw.PacksFunc = func(context.Context) ([]billing.Pack, error) {
		if failPacks {
			return nil, ports.NewUnavailableError(errors.New("synthetic catalog outage"))
		}
		return packs, nil
	}
	h.startAuthenticated()
	h.a.navigate(RouteSubscription)
	h.disp.RunAll()
	if !h.a.subscriptionModel().HasData {
		t.Fatalf("first load incomplete: %+v", h.a.subscriptionModel())
	}

	failPacks = true
	h.a.loadSubscription()
	// 加载中四叶并发推进：dispatcher 不得有部分完成发布。
	if pending := h.disp.Pending(); pending != 1 {
		t.Fatalf("one merged refresh must queue exactly one completion publish, got %d", pending)
	}
	if ran := h.disp.RunAll(); ran != 1 {
		t.Fatalf("one user refresh published %d completions, want 1", ran)
	}
	p := &h.a.subscriptionPage
	if p.packs.Status() != StatusError || p.packs.Err() == nil {
		t.Fatalf("packs leaf error lost: %+v", p.packs)
	}
	if p.balance.Status() != StatusReady || p.credits.Status() != StatusReady || p.plans.Status() != StatusReady {
		t.Fatalf("healthy leaves did not settle: balance=%v credits=%v plans=%v", p.balance.Status(), p.credits.Status(), p.plans.Status())
	}
	if p.packs.HasData() {
		// 首刷已成功：部分失败重刷必须保留旧数据（HasData 语义）。
		if len(p.packs.Data()) != len(packs) {
			t.Fatalf("partial failure overwrote retained packs data: %+v", p.packs.Data())
		}
	}
	model := h.a.subscriptionModel()
	if model.PacksErr == nil || !strings.Contains(model.PacksErr.Error(), "加油包目录加载失败") {
		t.Fatalf("per-leaf error not surfaced: %v", model.PacksErr)
	}
	// 四叶都保留有成功数据时整体仍展示数据 + 叶错误条，而非整页错误态。
	if !model.HasData {
		t.Fatal("retained data must keep the page populated during partial failure")
	}

	failPacks = false
	// 换用全新 v2 数据重刷：四叶新值必须在同一个回调内原子落槽 ——
	// 放行前全部是 v1，执行恰好一个回调后全部是 v2。
	balance.Balance = "512.75"
	credits.Balance = "512.75"
	plans = append(plans, billing.Plan{PlanCode: "ultra", PlanName: "Ultra", Status: "active", SortOrder: 50})
	packs = append(packs, billing.Pack{PackName: "加油包 2000", Credits: "2000", PriceCents: 39900, Status: "active", SortOrder: 40})
	h.a.loadSubscription()
	if pending := h.disp.Pending(); pending != 1 {
		t.Fatalf("retry must queue exactly one completion publish, got %d", pending)
	}
	if p := &h.a.subscriptionPage; p.balance.Data().Balance == "512.75" || len(p.plans.Data()) != 4 || len(p.packs.Data()) != 3 {
		t.Fatalf("leaf values landed before the single completion publish: %+v", p.balance.Data())
	}
	if ran := h.disp.RunAll(); ran != 1 {
		t.Fatalf("retry published %d completions, want 1", ran)
	}
	p = &h.a.subscriptionPage
	if p.balance.Data().Balance != "512.75" || p.credits.Data().Balance != "512.75" || len(p.plans.Data()) != 5 || len(p.packs.Data()) != 4 {
		t.Fatalf("new leaf values did not land atomically in one publish: bal=%q credits=%q plans=%d packs=%d",
			p.balance.Data().Balance, p.credits.Data().Balance, len(p.plans.Data()), len(p.packs.Data()))
	}
	if p.balance.Status() != StatusReady || p.credits.Status() != StatusReady || p.plans.Status() != StatusReady || p.packs.Status() != StatusReady {
		t.Fatalf("retry did not settle all leaves: %+v", h.a.subscriptionModel())
	}
	if !h.a.subscriptionModel().HasData || h.a.subscriptionModel().Err != nil {
		t.Fatalf("retry did not recover all leaves: %+v", h.a.subscriptionModel())
	}
}

// TestB5SubscriptionLateCompletionWithGenCollisionCannotPopulateNewSession
// 覆盖更强的迟到场景：四叶请求已经拿到结果、完成回调排队尚未执行时登出，
// 新会话重新加载制造出完全相同的 gen 序列（碰撞）；旧完成回调即使随后执行
// 也不得把任何叶写进新会话（epoch 复核必须生效）。
func TestB5SubscriptionLateCompletionWithGenCollisionCannotPopulateNewSession(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	balance, credits, plans, packs := b5SubscriptionData()
	balance.Balance = "111"
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) { return balance, nil }
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) { return credits, nil }
	h.gw.PlansFunc = func(context.Context) ([]billing.Plan, error) { return plans, nil }
	h.gw.PacksFunc = func(context.Context) ([]billing.Pack, error) { return packs, nil }

	var jobs b4JobQueue
	h.a.async = jobs.async
	// 截留合并完成回调：先放行后台任务让四叶全部取回结果，但不让回调执行。
	var captured []func()
	inner := h.a.dispatch
	h.a.dispatch = dispatcherFunc(func(fn func()) {
		captured = append(captured, fn)
	})
	h.a.navigate(RouteSubscription)
	if len(jobs.jobs) != 1 {
		t.Fatalf("want one merged refresh job, got %d", len(jobs.jobs))
	}
	jobs.runNext(t) // 四叶请求全部完成，结果只待唯一完成回调。
	if len(captured) != 1 {
		t.Fatalf("merged refresh must enqueue exactly one completion callback, got %d", len(captured))
	}
	lateCompletion := captured[0]
	h.a.dispatch = inner

	// 回调排队时登出：页面状态清零并推进 epoch；随后以新身份恢复并重新加载，
	// 全新加载的 gen 序列与旧回调完全碰撞（首次加载 gen 都是 1）。
	h.a.Logout()
	h.a.beginSession()
	h.a.storeTokens(h.tokens)
	h.a.phase = PhaseAuthenticated
	h.a.profile = member.Profile{UserID: "u2", UserName: "new-user"}
	balance.Balance = "222"
	h.a.navigate(RouteSubscription)
	if len(jobs.jobs) < 1 {
		t.Fatal("new session did not queue its merged refresh")
	}
	for len(jobs.jobs) > 1 {
		jobs.runNext(t) // 登出清理等无关任务先行。
	}
	jobs.runNext(t) // 新会话四叶完成。
	h.disp.RunAll()
	if h.a.subscriptionPage.balance.Data().Balance != "222" || h.a.subscriptionPage.balance.Status() != StatusReady {
		t.Fatalf("new session load did not settle: %+v", h.a.subscriptionPage.balance)
	}

	// 此时才执行旧完成回调：gen 与新加载完全相同，必须被 epoch 复核整体丢弃。
	lateCompletion()
	p := &h.a.subscriptionPage
	if p.balance.Data().Balance != "222" || len(p.plans.Data()) != 4 || len(p.packs.Data()) != 3 ||
		p.balance.Status() != StatusReady || p.credits.Status() != StatusReady || p.plans.Status() != StatusReady || p.packs.Status() != StatusReady {
		t.Fatalf("late completion with gen collision polluted new session: %+v", p.balance.Data())
	}
}

func TestB5SubscriptionLateLeafResultsCannotPopulateNewSession(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	balance, credits, plans, packs := b5SubscriptionData()
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) { return balance, nil }
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) { return credits, nil }
	h.gw.PlansFunc = func(context.Context) ([]billing.Plan, error) { return plans, nil }
	h.gw.PacksFunc = func(context.Context) ([]billing.Pack, error) { return packs, nil }
	var jobs b4JobQueue
	h.a.async = jobs.async
	h.a.navigate(RouteSubscription)
	if len(jobs.jobs) != 1 {
		t.Fatalf("want one merged refresh job, got %d", len(jobs.jobs))
	}
	h.a.Logout()
	h.a.beginSession()
	h.a.phase = PhaseAuthenticated
	h.a.profile = member.Profile{UserName: "new-user"}
	for len(jobs.jobs) > 0 {
		jobs.runNext(t)
		h.disp.RunAll()
	}
	p := &h.a.subscriptionPage
	if p.balance.Status() != StatusIdle || p.credits.Status() != StatusIdle || p.plans.Status() != StatusIdle || p.packs.Status() != StatusIdle ||
		p.balance.Data().Balance != "" || len(p.plans.Data()) != 0 || len(p.packs.Data()) != 0 {
		t.Fatalf("old leaf results populated new session: %+v", p)
	}
}
