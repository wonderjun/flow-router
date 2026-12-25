package app

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/ports"
)

// installPaymentStub 安装演示支付桩：创建订单（金额按目标，订单号逐笔递增）、
// 发起支付返回假收银台，查询第一次 pending、第二次起 paid（与 fake 演示
// 状态机一致）。返回订单查询次数计数器的指针。
func installPaymentStub(h *harness) *int {
	queries := 0
	created := 0
	h.gw.CreateOrderFunc = func(_ context.Context, in billing.CreateOrderInput) (billing.Order, error) {
		h.calls = append(h.calls, "create-order")
		created++
		return billing.Order{
			OrderID:     "order-test-" + strconv.Itoa(created),
			OrderType:   in.OrderType,
			PlanID:      in.PlanID,
			PackID:      in.PackID,
			AmountCents: 19990,
			PayStatus:   billing.PayStatusPending,
			PayChannel:  "jianpay",
			CreatedAt:   h.now,
		}, nil
	}
	h.gw.CreateOrderPaymentFunc = func(_ context.Context, id string) (billing.PaymentCheckout, error) {
		h.calls = append(h.calls, "create-payment")
		return billing.PaymentCheckout{
			OrderID:      id,
			OrderType:    billing.OrderTypeUpgrade,
			AmountCents:  19990,
			PayURL:       "https://pay.example.test/cashier/" + id,
			PayQrcodeURL: "https://pay.example.test/qrcode/" + id + ".png",
			PayExpireAt:  h.now.Add(15 * time.Minute),
			ServerTime:   h.now.Unix(),
		}, nil
	}
	h.gw.OrderFunc = func(_ context.Context, id string) (billing.Order, error) {
		h.calls = append(h.calls, "query-order")
		queries++
		status := billing.PayStatusPending
		if queries >= 2 {
			status = billing.PayStatusPaid
		}
		return billing.Order{
			OrderID:     id,
			OrderType:   billing.OrderTypeUpgrade,
			AmountCents: 19990,
			PayStatus:   status,
			PayChannel:  "jianpay",
			CreatedAt:   h.now,
		}, nil
	}
	return &queries
}

// newPaymentHarness 支付测试装置：async 换为任务队列（逐代放行轮询，支持
// mid-poll 登出/关闭断言），预置订阅数据并进入订阅页。恢复与订阅首载在
// 支付发起前 drain 完毕（此时无轮询链，drain 必然终止）。
func newPaymentHarness(t *testing.T) (*harness, *b4JobQueue) {
	t.Helper()
	h := newHarness(t)
	h.a.router.Transition = ui.TransitionNone
	h.now = time.Date(2026, 11, 29, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	balance, credits, plans, packs := b5SubscriptionData()
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) { return balance, nil }
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) { return credits, nil }
	h.gw.PlansFunc = func(context.Context) ([]billing.Plan, error) { return plans, nil }
	h.gw.PacksFunc = func(context.Context) ([]billing.Pack, error) { return packs, nil }
	jobs := &b4JobQueue{}
	h.a.async = jobs.async
	if err := h.store.Save(context.Background(), h.tokens); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	h.a.Start()
	drainJobs(t, h, jobs)
	if h.a.phase != PhaseAuthenticated {
		t.Fatalf("want authenticated, got %v", h.a.phase)
	}
	h.a.navigate(RouteSubscription)
	drainJobs(t, h, jobs)
	if !h.a.subscriptionModel().HasData {
		t.Fatalf("subscription data not loaded: %+v", h.a.subscriptionModel())
	}
	h.a.paymentPollDelay = time.Millisecond
	return h, jobs
}

// drainJobs 依次执行全部排队后台任务并放行其发布（仅用于支付发起前的
// 装配阶段：轮询链启动后逐代驱动，不得 drain）。
func drainJobs(t *testing.T, h *harness, jobs *b4JobQueue) {
	t.Helper()
	for len(jobs.jobs) > 0 {
		jobs.runNext(t)
		h.runAll()
	}
}

// runPollGeneration 放行一代轮询：执行排队的轮询任务（查询 + 间隔 +
// publishIf 入队），再放行主线程结算（可能自续下一代入队或做终态动作）。
func runPollGeneration(t *testing.T, h *harness, jobs *b4JobQueue) {
	t.Helper()
	jobs.runNext(t)
	h.runAll()
}

func upgradeTarget() billing.PaymentTarget {
	return billing.PaymentTarget{
		Kind:        billing.PaymentTargetPlan,
		ID:          "plan-max",
		Name:        "Max",
		AmountCents: 19990,
		OrderType:   billing.OrderTypeUpgrade,
	}
}

// startDrivenPayment 发起支付并放行创建/发起 IO 与其完成发布；
// 返回后支付面板已打开、第一代轮询已入队。
func startDrivenPayment(t *testing.T, h *harness, jobs *b4JobQueue, target billing.PaymentTarget) {
	t.Helper()
	h.a.startPayment(target)
	jobs.runNext(t) // CreateOrder + CreateOrderPayment 的一次后台 IO
	h.runAll()      // 完成发布：面板打开、轮询入队
}

// TestPaymentPanelAppearsAfterStartPayment 支付发起后面板立即可见：
// 收银台链接、订单号与等待支付状态齐备，轮询已启动。
func TestPaymentPanelAppearsAfterStartPayment(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	installPaymentStub(h)
	startDrivenPayment(t, h, jobs, upgradeTarget())
	payment := h.a.subscriptionPage.payment
	if payment == nil {
		t.Fatalf("payment panel not created: %q", h.tt.Texts())
	}
	if payment.Pending || payment.Checkout.PayURL == "" || payment.Order.OrderID == "" {
		t.Fatalf("checkout not settled: %+v", payment)
	}
	if !payment.Polling {
		t.Fatalf("polling must be armed after checkout: %+v", payment)
	}
	model := h.a.subscriptionModel()
	if model.Payment == nil || model.Payment.Status != "等待支付" || model.Payment.TargetName != "Max" || model.Payment.AmountCents != 19990 {
		t.Fatalf("payment model wrong: %+v", model.Payment)
	}
	for _, text := range []string{"支付宝支付", "order-test-1", "pay.example.test/cashier/order-test-1"} {
		if !h.tt.HasText(text) {
			t.Fatalf("panel missing %q: %q", text, h.tt.Texts())
		}
	}
	joined := strings.Join(h.calls, ",")
	if !strings.Contains(joined, "create-order") || !strings.Contains(joined, "create-payment") {
		t.Fatalf("create calls missing: %v", h.calls)
	}
}

// TestPaymentPollingStopsOnPaidAndRefreshes 轮询到 paid 后停止轮询、刷新
// 四叶并提示到账；面板保留已支付状态供用户关闭。
func TestPaymentPollingStopsOnPaidAndRefreshes(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	queries := installPaymentStub(h)
	balanceCalls := 0
	inner := h.gw.BalanceFunc
	h.gw.BalanceFunc = func(ctx context.Context) (billing.Balance, error) {
		balanceCalls++
		return inner(ctx)
	}
	startDrivenPayment(t, h, jobs, upgradeTarget())
	payment := h.a.subscriptionPage.payment
	if payment == nil {
		t.Fatal("payment panel not created")
	}
	for i := 0; i < 8 && payment.Polling; i++ {
		runPollGeneration(t, h, jobs)
	}
	if *queries < 2 {
		t.Fatalf("order never queried to paid: queries=%d calls=%v", *queries, h.calls)
	}
	if payment.Polling {
		t.Fatalf("polling did not stop after paid: %+v", payment)
	}
	if payment.Order.PayStatus != billing.PayStatusPaid {
		t.Fatalf("order status = %q, want paid", payment.Order.PayStatus)
	}
	if h.a.subscriptionPage.view.Toast.Msg != "支付成功，权益已到账。" {
		t.Fatalf("arrival notice missing: %q", h.a.subscriptionPage.view.Toast.Msg)
	}
	// 到账触发的四叶刷新仍是排队任务：放行后余额重新加载。
	drainJobs(t, h, jobs)
	if balanceCalls < 1 {
		t.Fatalf("leaves were not refreshed after paid: balanceCalls=%d", balanceCalls)
	}
	if !h.tt.HasText("支付成功") {
		t.Fatalf("paid status not visible: %q", h.tt.Texts())
	}
}

// TestPaymentBusinessErrorShowsNotice 创建订单的业务错误（如支付渠道未配置）
// 直接展示到页面 Notice，不打开面板、不轮询。
func TestPaymentBusinessErrorShowsNotice(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	h.gw.CreateOrderFunc = func(context.Context, billing.CreateOrderInput) (billing.Order, error) {
		return billing.Order{}, ports.NewBusinessError(3033, "支付渠道未配置", "trace-1")
	}
	h.a.startPayment(upgradeTarget())
	jobs.runNext(t)
	h.runAll()
	if h.a.subscriptionPage.payment != nil {
		t.Fatalf("panel must not open on business error: %+v", h.a.subscriptionPage.payment)
	}
	if h.a.subscriptionPage.view.Toast.Msg != "支付渠道未配置" {
		t.Fatalf("business notice wrong: %q", h.a.subscriptionPage.view.Toast.Msg)
	}
	if strings.Contains(h.a.subscriptionPage.view.Toast.Msg, "trace-1") {
		t.Fatal("notice must not leak trace id")
	}
}

// TestPaymentLateFailureDoesNotClobberReplacement 交错场景：支付 A 发起后
// 用户关闭面板并发起支付 B，A 的 IO 以业务错误迟到完成 —— 归属守卫必须
// 丢弃 A 的结果：B 的面板不受影响、页面 Notice 不被 A 的错误覆盖。
func TestPaymentLateFailureDoesNotClobberReplacement(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	installPaymentStub(h)
	failFirst := true
	h.gw.CreateOrderFunc = func(_ context.Context, in billing.CreateOrderInput) (billing.Order, error) {
		h.calls = append(h.calls, "create-order")
		if failFirst {
			failFirst = false
			return billing.Order{}, ports.NewBusinessError(3033, "支付渠道未配置", "trace-late")
		}
		return billing.Order{
			OrderID:     "order-test-b",
			OrderType:   in.OrderType,
			PlanID:      in.PlanID,
			AmountCents: 19990,
			PayStatus:   billing.PayStatusPending,
			PayChannel:  "jianpay",
			CreatedAt:   h.now,
		}, nil
	}

	// A 发起（IO 排队未执行）→ 用户在 IO 完成前关闭面板 → 发起 B（IO 排队）。
	h.a.startPayment(upgradeTarget())
	h.a.closePayment()
	h.a.startPayment(upgradeTarget())
	paymentB := h.a.subscriptionPage.payment
	if paymentB == nil {
		t.Fatal("payment B not started")
	}
	h.a.subscriptionPage.view.Toast.Msg = "哨兵：迟到失败不得覆盖此提示"

	// 依次放行 A 与 B 的后台 IO，再一次放行主线程回调（A 的失败回调在前）：
	// A 的迟到失败被归属守卫丢弃，B 正常打开面板。
	jobs.runNext(t)
	jobs.runNext(t)
	h.runAll()

	if h.a.subscriptionPage.payment != paymentB {
		t.Fatalf("late failure of payment A clobbered payment B: %+v", h.a.subscriptionPage.payment)
	}
	if paymentB.Pending || paymentB.Checkout.OrderID != "order-test-b" || !paymentB.Polling {
		t.Fatalf("payment B checkout not settled: %+v", paymentB)
	}
	if h.a.subscriptionPage.view.Toast.Msg != "哨兵：迟到失败不得覆盖此提示" {
		t.Fatalf("late failure overwrote notice: %q", h.a.subscriptionPage.view.Toast.Msg)
	}
}

// TestPaymentServerTimeOffsetAlignsCountdown serverTime 校时：服务器时钟比
// 本地快 5 分钟时，面板过期判定与倒计时都基于服务器口径，不被本地时钟误导。
func TestPaymentServerTimeOffsetAlignsCountdown(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	h.gw.CreateOrderFunc = func(_ context.Context, in billing.CreateOrderInput) (billing.Order, error) {
		return billing.Order{
			OrderID: "order-clock", OrderType: in.OrderType, PlanID: in.PlanID,
			AmountCents: 19990, PayStatus: billing.PayStatusPending, PayChannel: "jianpay", CreatedAt: h.now,
		}, nil
	}
	h.gw.CreateOrderPaymentFunc = func(_ context.Context, id string) (billing.PaymentCheckout, error) {
		serverNow := h.now.Add(5 * time.Minute) // 服务器时钟比本地快 5 分钟
		return billing.PaymentCheckout{
			OrderID:      id,
			OrderType:    billing.OrderTypeUpgrade,
			AmountCents:  19990,
			PayURL:       "https://pay.example.test/cashier/" + id,
			PayQrcodeURL: "https://pay.example.test/qrcode/" + id + ".png",
			PayExpireAt:  serverNow.Add(15 * time.Minute), // 网关按服务器时钟下发过期
			ServerTime:   serverNow.Unix(),
		}, nil
	}
	h.gw.OrderFunc = func(_ context.Context, id string) (billing.Order, error) {
		return billing.Order{
			OrderID: id, OrderType: billing.OrderTypeUpgrade, AmountCents: 19990,
			PayStatus: billing.PayStatusPending, PayChannel: "jianpay", CreatedAt: h.now,
		}, nil
	}
	h.a.startPayment(upgradeTarget())
	jobs.runNext(t)
	h.runAll()
	payment := h.a.subscriptionPage.payment
	if payment == nil {
		t.Fatal("payment panel not created")
	}
	if payment.ClockOffset != 5*time.Minute {
		t.Fatalf("clock offset = %v, want 5m", payment.ClockOffset)
	}
	// 本地口径会算出 20 分钟剩余；服务器口径必须是 15 分钟（900s）。
	model := h.a.subscriptionModel()
	if model.Payment == nil || model.Payment.Status != "等待支付" {
		t.Fatalf("status = %q, want 等待支付", model.Payment.Status)
	}
	if !h.tt.HasText("收银台剩余 900s") {
		t.Fatalf("countdown must use server clock: %q", h.tt.Texts())
	}
	// 推进 14 分钟：服务器口径剩 60 秒（本地口径剩 6 分钟），倒计时随帧收紧。
	h.advance(14 * time.Minute)
	if !h.tt.HasText("收银台剩余 60s") {
		t.Fatalf("countdown after 14m local must be server-based 60s: %q", h.tt.Texts())
	}
	// 推进到本地 16 分钟：服务器口径已过期（本地口径仍剩 4 分钟）——
	// 轮询必须按服务器口径判过期终态并停止。
	h.advance(2 * time.Minute)
	for i := 0; i < 4 && payment.Polling; i++ {
		runPollGeneration(t, h, jobs)
	}
	if payment.Polling {
		t.Fatalf("polling must stop after server-side expiry: %+v", payment)
	}
	if payment.Order.PayStatus != billing.PayStatusPending {
		t.Fatalf("order never paid in this scenario: %+v", payment.Order)
	}
	final := h.a.subscriptionModel().Payment
	if final == nil || final.Status != "订单已过期" {
		status := ""
		if final != nil {
			status = final.Status
		}
		t.Fatalf("expired status missing, got %q", status)
	}
}

// TestPaymentLogoutResetsPanelAndPolling 轮询中途登出：resetPage 清空支付
// 面板，迟到的轮询结果按会话身份/代次丢弃，不得重建面板。
func TestPaymentLogoutResetsPanelAndPolling(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	installPaymentStub(h)
	startDrivenPayment(t, h, jobs, upgradeTarget())
	runPollGeneration(t, h, jobs) // 第一代 pending：轮询自续，面板仍在等待
	payment := h.a.subscriptionPage.payment
	if payment == nil || !payment.Polling {
		t.Fatalf("expected active polling before logout: %+v", payment)
	}
	h.a.Logout()
	h.runAll()
	if h.a.subscriptionPage.payment != nil {
		t.Fatalf("logout did not clear payment: %+v", h.a.subscriptionPage.payment)
	}
	if h.a.phase != PhaseAnonymous {
		t.Fatalf("phase = %v, want anonymous", h.a.phase)
	}
	// 在途的第二代轮询任务（登出前已入队）仍会执行一次 IO；其发布因会话
	// 身份变化被丢弃，面板不得重建。
	for len(jobs.jobs) > 0 {
		jobs.runNext(t)
		h.runAll()
	}
	if h.a.subscriptionPage.payment != nil {
		t.Fatal("late poll result resurrected payment panel")
	}
}

// TestPaymentCloseStopsPollingAndReenablesCta 关闭面板停止轮询、推进代次，
// 支付 CTA 重新可用；迟到的轮询结果不得重建面板。
func TestPaymentCloseStopsPollingAndReenablesCta(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	installPaymentStub(h)
	startDrivenPayment(t, h, jobs, upgradeTarget())
	h.a.closePayment()
	h.tt.Frame()
	if h.a.subscriptionPage.payment != nil {
		t.Fatalf("close did not clear panel: %+v", h.a.subscriptionPage.payment)
	}
	button, ok := h.tt.AccessByRole(ui.RoleButton, "升级到 Max")
	if !ok || button.Disabled {
		t.Fatalf("plan CTA must re-enable after close: %+v", button)
	}
	// 关闭前已入队的轮询任务迟到执行：发布被代次守卫丢弃。
	for len(jobs.jobs) > 0 {
		jobs.runNext(t)
		h.runAll()
	}
	if h.a.subscriptionPage.payment != nil {
		t.Fatal("late poll result resurrected payment after close")
	}
}

// TestPaymentCopyAndOpenURL 复制/打开收银台链接经 System 端口，成功提示到 Notice。
func TestPaymentCopyAndOpenURL(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	installPaymentStub(h)
	var copied, opened string
	h.system.WriteClipboardFunc = func(text string) error { copied = text; return nil }
	h.system.OpenExternalFunc = func(url string) error { opened = url; return nil }
	startDrivenPayment(t, h, jobs, upgradeTarget())
	h.a.copyPaymentURL()
	if copied != "https://pay.example.test/cashier/order-test-1" {
		t.Fatalf("clipboard = %q", copied)
	}
	if h.a.subscriptionPage.view.Toast.Msg != "收银台链接已复制到剪贴板。" {
		t.Fatalf("copy toast wrong: %q", h.a.subscriptionPage.view.Toast.Msg)
	}
	h.a.openPaymentURL()
	if opened != "https://pay.example.test/cashier/order-test-1" {
		t.Fatalf("opened url = %q", opened)
	}
	if h.a.subscriptionPage.view.Toast.Msg != "已在默认浏览器打开收银台。" {
		t.Fatalf("open notice wrong: %q", h.a.subscriptionPage.view.Toast.Msg)
	}
}

// TestPaymentRestartAfterSettle 前一笔面板就绪后可再发起新支付（替换旧面板
// 并推进代次）；就绪前的并发发起被 Pending 守卫拦截。
func TestPaymentRestartAfterSettle(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	installPaymentStub(h)
	h.a.startPayment(upgradeTarget())
	// IO 未完成时重复发起被守卫（pending 中不替换）。
	h.a.startPayment(upgradeTarget())
	jobs.runNext(t)
	h.runAll()
	creates := countCalls(h.calls, "create-order")
	if creates != 1 {
		t.Fatalf("concurrent start must be guarded, creates=%d", creates)
	}
	// 驱动到到账终态（轮询链结束、队列清空），再发起第二笔。
	payment := h.a.subscriptionPage.payment
	for i := 0; i < 8 && payment.Polling; i++ {
		runPollGeneration(t, h, jobs)
	}
	if payment.Polling {
		t.Fatalf("first payment did not settle: %+v", payment)
	}
	drainJobs(t, h, jobs)
	startDrivenPayment(t, h, jobs, upgradeTarget())
	if got := countCalls(h.calls, "create-order"); got != 2 {
		t.Fatalf("restart must create a second order, creates=%d", got)
	}
}

// TestPaymentQueryErrorKeepsPolling 查询失败不视为终态：面板记录错误并继续
// 轮询，恢复后正常到账。
func TestPaymentQueryErrorKeepsPolling(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	installPaymentStub(h)
	fail := true
	h.gw.OrderFunc = func(context.Context, string) (billing.Order, error) {
		if fail {
			return billing.Order{}, ports.NewUnavailableError(errors.New("synthetic network blip"))
		}
		return billing.Order{OrderID: "order-test-1", PayStatus: billing.PayStatusPaid, PayChannel: "jianpay", CreatedAt: h.now}, nil
	}
	startDrivenPayment(t, h, jobs, upgradeTarget())
	payment := h.a.subscriptionPage.payment
	if payment == nil {
		t.Fatal("payment panel not created")
	}
	runPollGeneration(t, h, jobs)
	if !payment.Polling || payment.Err == "" {
		t.Fatalf("query failure must keep polling with error recorded: %+v", payment)
	}
	fail = false
	for i := 0; i < 8 && payment.Polling; i++ {
		runPollGeneration(t, h, jobs)
	}
	if payment.Polling || payment.Order.PayStatus != billing.PayStatusPaid {
		t.Fatalf("recovered query did not settle paid: %+v", payment)
	}
}

// TestPaymentLeaveRouteClosesPanel 离开订阅页关闭面板并停止轮询，回页不恢复。
func TestPaymentLeaveRouteClosesPanel(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	installPaymentStub(h)
	startDrivenPayment(t, h, jobs, upgradeTarget())
	if h.a.subscriptionPage.payment == nil {
		t.Fatal("payment panel not created")
	}
	h.a.navigate(RouteOverview)
	h.tt.Frame()
	if h.a.subscriptionPage.payment != nil {
		t.Fatalf("leaving route must close payment panel: %+v", h.a.subscriptionPage.payment)
	}
	for len(jobs.jobs) > 0 {
		jobs.runNext(t)
		h.runAll()
	}
	if h.a.subscriptionPage.payment != nil {
		t.Fatal("late poll result resurrected payment after leaving route")
	}
}

func countCalls(calls []string, name string) int {
	n := 0
	for _, c := range calls {
		if c == name {
			n++
		}
	}
	return n
}
