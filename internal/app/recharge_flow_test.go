package app

import (
	"context"
	"testing"
	"time"

	"flow-router/internal/domain/billing"
	"flow-router/internal/ports"
)

// installRechargeStub 自定义金额充值桩：CreateOrder 回显入参（含
// amountCents），支付与查询沿用演示状态机（第二次查询起 paid）。
// 返回最近一次创建订单入参的指针。
func installRechargeStub(h *harness) *billing.CreateOrderInput {
	input := &billing.CreateOrderInput{}
	queries := 0
	h.gw.CreateOrderFunc = func(_ context.Context, in billing.CreateOrderInput) (billing.Order, error) {
		h.calls = append(h.calls, "create-order")
		*input = in
		return billing.Order{
			OrderID:     "order-recharge-1",
			OrderType:   in.OrderType,
			AmountCents: in.AmountCents,
			PayStatus:   billing.PayStatusPending,
			PayChannel:  "jianpay",
			CreatedAt:   h.now,
		}, nil
	}
	h.gw.CreateOrderPaymentFunc = func(_ context.Context, id string) (billing.PaymentCheckout, error) {
		h.calls = append(h.calls, "create-payment")
		return billing.PaymentCheckout{
			OrderID:      id,
			OrderType:    billing.OrderTypeRecharge,
			AmountCents:  input.AmountCents,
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
			OrderType:   billing.OrderTypeRecharge,
			AmountCents: input.AmountCents,
			PayStatus:   status,
			PayChannel:  "jianpay",
			CreatedAt:   h.now,
		}, nil
	}
	return input
}

// TestSubmitRechargeCreatesCustomAmountOrder 输入 ¥10 提交：CreateOrder 收到
// OrderType=5 + AmountCents=1000（不传 packId），草稿与错误清空，支付面板
// 打开；轮询到账后停止并刷新四叶、提示到账。
func TestSubmitRechargeCreatesCustomAmountOrder(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	input := installRechargeStub(h)
	balanceCalls := 0
	inner := h.gw.BalanceFunc
	h.gw.BalanceFunc = func(ctx context.Context) (billing.Balance, error) {
		balanceCalls++
		return inner(ctx)
	}

	h.a.subscriptionPage.view.RechargeAmount = "10"
	h.a.submitRecharge()
	jobs.runNext(t) // CreateOrder + CreateOrderPayment 的一次后台 IO
	h.runAll()      // 完成发布：面板打开、轮询入队

	if input.OrderType != billing.OrderTypeRecharge || input.AmountCents != 1000 || input.PackID != "" {
		t.Fatalf("create order input wrong: %+v", input)
	}
	if got := h.a.subscriptionPage.view.RechargeAmount; got != "" {
		t.Fatalf("draft must be cleared after submit, got %q", got)
	}
	if got := h.a.subscriptionPage.view.RechargeAmountError; got != "" {
		t.Fatalf("error must be cleared after submit, got %q", got)
	}
	payment := h.a.subscriptionPage.payment
	if payment == nil || payment.Pending || !payment.Polling {
		t.Fatalf("payment panel not opened: %+v", payment)
	}
	if payment.Target.Kind != billing.PaymentTargetRecharge || payment.Target.OrderType != billing.OrderTypeRecharge ||
		payment.Target.ID != "" || payment.Target.AmountCents != 1000 {
		t.Fatalf("payment target wrong: %+v", payment.Target)
	}

	// 驱动轮询到账：停止轮询、提示到账并刷新四叶。
	for i := 0; i < 8 && payment.Polling; i++ {
		runPollGeneration(t, h, jobs)
	}
	if payment.Polling || payment.Order.PayStatus != billing.PayStatusPaid {
		t.Fatalf("recharge order did not settle paid: %+v", payment.Order)
	}
	if h.a.subscriptionPage.view.Toast.Msg != "支付成功，权益已到账。" {
		t.Fatalf("arrival notice missing: %q", h.a.subscriptionPage.view.Toast.Msg)
	}
	drainJobs(t, h, jobs)
	if balanceCalls < 1 {
		t.Fatalf("leaves were not refreshed after paid: balanceCalls=%d", balanceCalls)
	}
}

// TestSubmitRechargeValidationErrorSkipsGateway 输入 ¥5（低于最低金额）提交：
// 错误文案写入 RechargeAmountError，完全不调用网关、不打开面板；草稿保留
// 供用户修改。
func TestSubmitRechargeValidationErrorSkipsGateway(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	installRechargeStub(h)

	h.a.subscriptionPage.view.RechargeAmount = "5"
	h.a.submitRecharge()
	h.runAll()

	if got := h.a.subscriptionPage.view.RechargeAmountError; got != "充值金额最低 10 元" {
		t.Fatalf("validation error wrong: %q", got)
	}
	if len(jobs.jobs) != 0 {
		t.Fatalf("no IO must be queued for invalid input: %d jobs", len(jobs.jobs))
	}
	if countCalls(h.calls, "create-order") != 0 {
		t.Fatalf("gateway must not be called for invalid input: %v", h.calls)
	}
	if h.a.subscriptionPage.payment != nil {
		t.Fatalf("panel must not open for invalid input: %+v", h.a.subscriptionPage.payment)
	}
	if got := h.a.subscriptionPage.view.RechargeAmount; got != "5" {
		t.Fatalf("draft must be kept for correction, got %q", got)
	}

	// 空输入与非法数字同样拒绝；超过上限的文案独立。
	h.a.subscriptionPage.view.RechargeAmount = ""
	h.a.submitRecharge()
	if got := h.a.subscriptionPage.view.RechargeAmountError; got != "请输入整数元充值金额" {
		t.Fatalf("empty input error wrong: %q", got)
	}
	h.a.subscriptionPage.view.RechargeAmount = "10001"
	h.a.submitRecharge()
	if got := h.a.subscriptionPage.view.RechargeAmountError; got != "充值金额最高 10000 元" {
		t.Fatalf("overflow error wrong: %q", got)
	}
	if countCalls(h.calls, "create-order") != 0 {
		t.Fatalf("gateway must not be called for invalid input: %v", h.calls)
	}
}

// TestSubmitRechargeBusinessErrorKeepsDraft 下单业务错误（如 3037/3033）
// 时草稿保留：Toast 报错、面板不打开、RechargeAmount 仍为 "10"，供用户
// 修改后重试；成功路径则由面板打开的完成回调清空草稿（见上测）。
func TestSubmitRechargeBusinessErrorKeepsDraft(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	h.gw.CreateOrderFunc = func(context.Context, billing.CreateOrderInput) (billing.Order, error) {
		return billing.Order{}, ports.NewBusinessError(3037, "充值金额非法，最低 10 元", "trace-3037")
	}

	h.a.subscriptionPage.view.RechargeAmount = "10"
	h.a.submitRecharge()
	jobs.runNext(t) // CreateOrder 的一次后台 IO（业务错误，无后续发起支付）
	h.runAll()

	if got := h.a.subscriptionPage.view.RechargeAmount; got != "10" {
		t.Fatalf("business error must keep the draft, got %q", got)
	}
	if h.a.subscriptionPage.payment != nil {
		t.Fatalf("panel must not open on business error: %+v", h.a.subscriptionPage.payment)
	}
	if h.a.subscriptionPage.view.Toast.Msg != "充值金额非法，最低 10 元" {
		t.Fatalf("business toast wrong: %q", h.a.subscriptionPage.view.Toast.Msg)
	}
	// 支付仍被归属守卫/重新提交放行：错误后可再次提交同一草稿。
	installRechargeStub(h)
	h.a.submitRecharge()
	jobs.runNext(t)
	h.runAll()
	payment := h.a.subscriptionPage.payment
	if payment == nil || payment.Pending {
		t.Fatalf("retry after business error must open panel: %+v", payment)
	}
	if got := h.a.subscriptionPage.view.RechargeAmount; got != "" {
		t.Fatalf("draft must be cleared once the panel opens, got %q", got)
	}
}

// TestSubmitRechargeRejectsDecimal 小数金额（"10.5"，含整数值小数 "10.0"）
// 按整数元口径拒绝：行内错误文案、完全不调用网关、不打开面板。
func TestSubmitRechargeRejectsDecimal(t *testing.T) {
	h, jobs := newPaymentHarness(t)
	installRechargeStub(h)

	for _, input := range []string{"10.5", "10.0", "9.99"} {
		h.a.subscriptionPage.view.RechargeAmount = input
		h.a.submitRecharge()
		h.runAll()
		if got := h.a.subscriptionPage.view.RechargeAmountError; got != "请输入整数元充值金额" {
			t.Fatalf("decimal %q error wrong: %q", input, got)
		}
	}
	if len(jobs.jobs) != 0 {
		t.Fatalf("no IO must be queued for decimal input: %d jobs", len(jobs.jobs))
	}
	if countCalls(h.calls, "create-order") != 0 {
		t.Fatalf("gateway must not be called for decimal input: %v", h.calls)
	}
	if h.a.subscriptionPage.payment != nil {
		t.Fatalf("panel must not open for decimal input: %+v", h.a.subscriptionPage.payment)
	}
}
