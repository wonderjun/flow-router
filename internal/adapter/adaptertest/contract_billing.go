package adaptertest

import (
	"context"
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
