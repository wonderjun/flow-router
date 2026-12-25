package adaptertest

import (
	"context"
	"strings"
	"testing"
	"time"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

// testPublicCatalog 档位/积分包为公开目录：无需令牌；付费档位不含 free。
func testPublicCatalog(t *testing.T, gw ports.Gateway) {
	t.Helper()
	ctx := context.Background()

	plans, err := gw.Plans(ctx)
	if err != nil {
		t.Fatalf("拉取档位失败: %v", err)
	}
	if len(plans) == 0 {
		t.Fatal("档位目录不应为空")
	}
	recommended := 0
	for _, p := range plans {
		if p.PlanCode == member.PlanCodeFree {
			t.Fatalf("付费档位目录不应包含 free, got %s", p.PlanCode)
		}
		if p.PriceCents <= 0 {
			t.Fatalf("付费档位价格应大于 0: %s", p.PlanCode)
		}
		if p.Recommended {
			recommended++
		}
	}
	if recommended != 1 {
		t.Fatalf("应恰好一个推荐档位, got %d", recommended)
	}

	packs, err := gw.Packs(ctx)
	if err != nil {
		t.Fatalf("拉取积分包失败: %v", err)
	}
	if len(packs) == 0 {
		t.Fatal("积分包目录不应为空")
	}
	for _, p := range packs {
		if p.PriceCents <= 0 || p.Credits == "" {
			t.Fatalf("积分包数据不完整: %+v", p)
		}
	}
}

// testUsagePaging 分页契约（单页上限 100、逐页合计与无重复）、半开时间
// 区间（关系断言，不假设时间戳唯一）与非法区间拒绝。
func testUsagePaging(t *testing.T, gw ports.Gateway) {
	t.Helper()
	tokens := loginPrimary(t, gw)
	ctx := authCtx(tokens)

	// 1) 全量基准：按 ≤100 的页逐页走完，合计等于 Total 且无重复。
	all := fetchAllUsage(t, gw, tokens)
	if len(all) == 0 {
		t.Fatal("种子用量不应为空")
	}

	// 2) 单页断言：超限 pageSize 被钳到 100 且回显生效值；普通页大小透传。
	capped, err := gw.Usage(ctx, billing.UsageQuery{CurrentPage: 0, PageSize: 1000})
	if err != nil {
		t.Fatalf("钳页查询失败: %v", err)
	}
	if capped.CurrentPage != 1 || capped.PageSize != maxContractPageSize {
		t.Fatalf("归一与钳页不符: page=%d size=%d, want 1/%d", capped.CurrentPage, capped.PageSize, maxContractPageSize)
	}
	if len(capped.Items) > maxContractPageSize {
		t.Fatalf("单页条数 %d 超过上限 %d", len(capped.Items), maxContractPageSize)
	}
	normal, err := gw.Usage(ctx, billing.UsageQuery{CurrentPage: 2, PageSize: 10})
	if err != nil {
		t.Fatalf("普通分页失败: %v", err)
	}
	if normal.CurrentPage != 2 || normal.PageSize != 10 {
		t.Fatalf("生效分页参数未回显: %+v", normal)
	}
	if len(normal.Items) > 10 {
		t.Fatalf("普通页条数超限: %d", len(normal.Items))
	}

	// 3) 半开区间（关系断言）：以全量记录的最大 RequestAt 为端点。
	var maxAt time.Time
	inRange := func(at time.Time) int {
		n := 0
		for _, item := range all {
			if !item.RequestAt.Before(at) && item.RequestAt.Before(at.Add(time.Second)) {
				n++
			}
		}
		return n
	}
	for i, item := range all {
		if i == 0 || item.RequestAt.After(maxAt) {
			maxAt = item.RequestAt
		}
	}
	inclusive, err := gw.Usage(ctx, billing.UsageQuery{
		CurrentPage: 1, PageSize: maxContractPageSize,
		StartTime: maxAt.Format(time.RFC3339),
		EndTime:   maxAt.Add(time.Second).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("半开区间查询失败: %v", err)
	}
	// [maxAt, maxAt+1s)：含起点、不含终点；条数与全量记录落入区间的条数一致。
	if want := inRange(maxAt); inclusive.Total != want {
		t.Fatalf("[maxAt, maxAt+1s) total = %d, want %d", inclusive.Total, want)
	}
	for _, item := range inclusive.Items {
		if item.RequestAt.Before(maxAt) || !item.RequestAt.Before(maxAt.Add(time.Second)) {
			t.Fatalf("结果越出 [maxAt, maxAt+1s): %v", item.RequestAt)
		}
	}
	exclusive, err := gw.Usage(ctx, billing.UsageQuery{
		CurrentPage: 1, PageSize: maxContractPageSize,
		EndTime: maxAt.Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("开区间查询失败: %v", err)
	}
	// end=maxAt 不含端点：total 为严格早于 maxAt 的记录数，items 逐条满足。
	var wantBefore int
	for _, item := range all {
		if item.RequestAt.Before(maxAt) {
			wantBefore++
		}
	}
	if exclusive.Total != wantBefore {
		t.Fatalf("end=maxAt total = %d, want %d", exclusive.Total, wantBefore)
	}
	for _, item := range exclusive.Items {
		if !item.RequestAt.Before(maxAt) {
			t.Fatalf("end=maxAt 的结果应严格早于 maxAt: %v", item.RequestAt)
		}
	}

	// 4) 非法区间：start ≥ end 与不可解析时间为业务错误。
	requireBusinessError(t, callUsage(ctx, gw, "2026-01-02T00:00:00Z", "2026-01-01T00:00:00Z"))
	requireBusinessError(t, callUsage(ctx, gw, "2026-01-02T00:00:00Z", "2026-01-02T00:00:00Z"))
	requireBusinessError(t, callUsage(ctx, gw, "not-a-time", ""))
	requireBusinessError(t, callUsage(ctx, gw, "", "also-bad"))
}

// callUsage 以给定区间调用 Usage 并返回错误（供非法区间断言）。
func callUsage(ctx context.Context, gw ports.Gateway, start, end string) error {
	_, err := gw.Usage(ctx, billing.UsageQuery{CurrentPage: 1, PageSize: 10, StartTime: start, EndTime: end})
	return err
}

// testEntitlementMatrix 体验（free）档与付费档的 entitlement 矩阵口径
// （对齐 gateway tierEntitlements）：free 仅 rpm 240、无付费功能键；
// 付费档含 image_gen + pack_purchase。
func testEntitlementMatrix(t *testing.T, gw ports.Gateway) {
	t.Helper()
	canFeature := func(tokens ports.Tokens, feature string) bool {
		t.Helper()
		balance, err := gw.Balance(authCtx(tokens))
		if err != nil {
			t.Fatalf("拉取余额失败: %v", err)
		}
		in := member.EntitlementInput{IsAuthenticated: true, Entitlement: &balance.Entitlement}
		return member.CanFeature(in, feature)
	}

	trial := login(t, gw, TrialUser, TrialPassword)
	if canFeature(trial, member.FeatureImageGen) {
		t.Fatal("体验档不应授予 image_gen")
	}
	if canFeature(trial, member.FeaturePackPurchase) {
		t.Fatal("体验档不应授予 pack_purchase")
	}

	paid := loginPrimary(t, gw)
	if !canFeature(paid, member.FeatureImageGen) {
		t.Fatal("付费档应授予 image_gen")
	}
	if !canFeature(paid, member.FeaturePackPurchase) {
		t.Fatal("付费档应授予 pack_purchase")
	}
}

// testCreditsSummary 积分汇总与余额信封可用且字段齐备。
func testCreditsSummary(t *testing.T, gw ports.Gateway) {
	t.Helper()
	tokens := loginPrimary(t, gw)
	summary, err := gw.Credits(authCtx(tokens))
	if err != nil {
		t.Fatalf("拉取积分汇总失败: %v", err)
	}
	if summary.Balance == "" || summary.TotalCredits == "" || summary.LifetimeGrantedCredits == "" {
		t.Fatalf("积分汇总字段不完整: %+v", summary)
	}
	balance, err := gw.Balance(authCtx(tokens))
	if err != nil {
		t.Fatalf("拉取余额失败: %v", err)
	}
	if balance.Balance == "" || balance.Subscription == nil {
		t.Fatalf("余额页数据不完整: %+v", balance)
	}
	if balance.Entitlement.PlanCode == "" {
		t.Fatal("余额页应携带 entitlement.planCode")
	}
}

// RunOrdersPaymentContract 支付订单契约：创建订单 → 发起支付 → 查询订单的
// 字段一致性，以及轮询 pending → paid 状态机。夹具驱动走 demo 语义：查询
// 第一次返回待支付、至多第三次查询内到账为已支付。HTTP 适配器测试夹具与
// fake 都必须满足本契约，保证演示与真实网关行为一致。
func RunOrdersPaymentContract(t *testing.T, gw ports.Gateway) {
	t.Helper()
	tokens := loginPrimary(t, gw)
	ctx := authCtx(tokens)

	// 1) 加油包订单（orderType=4，金额取目录价）。
	pack, err := gw.CreateOrder(ctx, billing.CreateOrderInput{OrderType: billing.OrderTypePack, PackID: "pack-100"})
	if err != nil {
		t.Fatalf("创建加油包订单失败: %v", err)
	}
	if pack.OrderID == "" || pack.PayStatus != billing.PayStatusPending || pack.CreatedAt.IsZero() {
		t.Fatalf("创建订单不完整: %+v", pack)
	}
	if pack.OrderType != billing.OrderTypePack || pack.PackID != "pack-100" {
		t.Fatalf("订单类型/标的回显错误: %+v", pack)
	}
	if pack.AmountCents != 1950 {
		t.Fatalf("订单金额应取目录价 1950 分, got %d", pack.AmountCents)
	}

	// 2) 发起支付：收银台链接、二维码地址、过期时刻与服务器时钟齐备。
	checkout, err := gw.CreateOrderPayment(ctx, pack.OrderID)
	if err != nil {
		t.Fatalf("发起支付失败: %v", err)
	}
	if checkout.OrderID != pack.OrderID || checkout.OrderType != billing.OrderTypePack {
		t.Fatalf("支付回执订单回显错误: %+v", checkout)
	}
	if checkout.AmountCents != pack.AmountCents {
		t.Fatalf("支付回执金额与订单不一致: %d vs %d", checkout.AmountCents, pack.AmountCents)
	}
	if !strings.HasPrefix(checkout.PayURL, "http") || checkout.PayQrcodeURL == "" {
		t.Fatalf("支付链接不完整: %+v", checkout)
	}
	if checkout.PayExpireAt.IsZero() || !checkout.PayExpireAt.After(time.Now()) {
		t.Fatalf("支付过期时刻应在未来: %+v", checkout)
	}
	if checkout.ServerTime <= 0 {
		t.Fatalf("服务器时钟应为 Unix 秒, got %d", checkout.ServerTime)
	}

	// 3) 查询订单：字段与创建时一致，轮询从待支付走向已支付（demo 状态机）。
	first, err := gw.Order(ctx, pack.OrderID)
	if err != nil {
		t.Fatalf("查询订单失败: %v", err)
	}
	if first.PayStatus != billing.PayStatusPending {
		t.Fatalf("首次查询应仍为待支付, got %q", first.PayStatus)
	}
	if first.OrderID != pack.OrderID || first.AmountCents != pack.AmountCents || !first.CreatedAt.Equal(pack.CreatedAt) {
		t.Fatalf("查询与创建字段不一致: %+v vs %+v", first, pack)
	}
	if first.PayChannel == "" {
		t.Fatalf("查询订单应回显支付渠道: %+v", first)
	}
	paid := false
	for attempt := 0; attempt < 2 && !paid; attempt++ {
		order, err := gw.Order(ctx, pack.OrderID)
		if err != nil {
			t.Fatalf("轮询订单失败: %v", err)
		}
		paid = order.PayStatus == billing.PayStatusPaid
	}
	if !paid {
		t.Fatal("订单应在至多第三次查询内到账为已支付")
	}

	// 4) 订阅订单（orderType=1/3 传 planId）与错误分类。
	plan, err := gw.CreateOrder(ctx, billing.CreateOrderInput{OrderType: billing.OrderTypeNew, PlanID: "plan-lite"})
	if err != nil {
		t.Fatalf("创建订阅订单失败: %v", err)
	}
	if plan.PlanID != "plan-lite" || plan.OrderType != billing.OrderTypeNew {
		t.Fatalf("订阅订单回显错误: %+v", plan)
	}
	if plan.AmountCents != 3990 {
		t.Fatalf("lite 目录价应为 3990 分, got %d", plan.AmountCents)
	}
	requireBusinessError(t, callOrder(ctx, gw, billing.CreateOrderInput{OrderType: 99}))
	requireBusinessError(t, callOrder(ctx, gw, billing.CreateOrderInput{OrderType: billing.OrderTypePack, PackID: "pack-missing"}))
	if _, err := gw.Order(ctx, "order-missing"); err != nil {
		requireBusinessError(t, err)
	} else {
		t.Fatal("查询未知订单应为业务错误")
	}

	// 5) 自定义金额充值（orderType=5，传 amountCents 不传 packId）：
	// 金额即订单金额，创建后可直接发起支付，查询回显一致。
	custom, err := gw.CreateOrder(ctx, billing.CreateOrderInput{OrderType: billing.OrderTypeRecharge, AmountCents: 1000})
	if err != nil {
		t.Fatalf("创建自定义金额充值订单失败: %v", err)
	}
	if custom.OrderID == "" || custom.PayStatus != billing.PayStatusPending || custom.CreatedAt.IsZero() {
		t.Fatalf("自定义金额订单不完整: %+v", custom)
	}
	if custom.OrderType != billing.OrderTypeRecharge || custom.AmountCents != 1000 {
		t.Fatalf("自定义金额订单回显错误: %+v", custom)
	}
	customCheckout, err := gw.CreateOrderPayment(ctx, custom.OrderID)
	if err != nil {
		t.Fatalf("自定义金额订单发起支付失败: %v", err)
	}
	if customCheckout.OrderID != custom.OrderID || customCheckout.AmountCents != 1000 {
		t.Fatalf("自定义金额支付回执错误: %+v", customCheckout)
	}
	customFirst, err := gw.Order(ctx, custom.OrderID)
	if err != nil {
		t.Fatalf("查询自定义金额订单失败: %v", err)
	}
	if customFirst.AmountCents != 1000 || customFirst.OrderType != billing.OrderTypeRecharge {
		t.Fatalf("自定义金额订单查询回显错误: %+v", customFirst)
	}

	// 整数元口径：非整百金额（1050 分 = ¥10.5）与越界金额均为业务错误（3037）。
	requireBusinessError(t, callOrder(ctx, gw, billing.CreateOrderInput{OrderType: billing.OrderTypeRecharge, AmountCents: 1050}))
	requireBusinessError(t, callOrder(ctx, gw, billing.CreateOrderInput{OrderType: billing.OrderTypeRecharge, AmountCents: 999}))
}

func callOrder(ctx context.Context, gw ports.Gateway, in billing.CreateOrderInput) error {
	_, err := gw.CreateOrder(ctx, in)
	return err
}
