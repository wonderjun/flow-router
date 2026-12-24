package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
	"flow-router/internal/ports/portstest"
)

// ux_benchmark_test.go 是 UX 性能基线：四张代表页面的稳态帧构建耗时，
// 以及订阅一次刷新的可见发布次数、Agent 连续模型勾选/全选的 Inspect 次数。
// 改前/改后必须用同一条命令对比（Overlay 参数仅用于隔离他模块进行中的
// 半成品测试文件，无并行整合时省略）：
//
//	go test ./internal/app -run '^$' -bench '^BenchmarkUX' -benchmem -count=6 | tee build/ux-review-<before|after>/performance.txt

// uxWarm 预热若干帧，让布局缓存与文本整形进入稳态。
func uxWarm(tt *ui.Tester) {
	for range 10 {
		tt.Frame()
	}
}

// uxBenchFrame 测量稳态单帧成本（构建/布局/绘制全帧管线）。
func uxBenchFrame(b *testing.B, tt *ui.Tester) {
	b.Helper()
	uxWarm(tt)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		tt.Frame()
	}
}

func BenchmarkUXOverviewFrame(b *testing.B) {
	h := newHarness(b)
	h.a.router.Transition = ui.TransitionNone
	loc := time.FixedZone("CST", 8*3600)
	h.now = time.Date(2026, 11, 29, 12, 0, 0, 0, loc)
	expires := h.now.AddDate(0, 0, 10)
	packExpiry := h.now.AddDate(1, 0, 0)
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) {
		return billing.Balance{
			Balance: "397.5",
			Entitlement: member.Entitlement{
				PlanCode: member.PlanCodePro, ExpireAt: expires.Format(time.RFC3339),
				Features: map[string]bool{member.FeatureImageGen: true}, Limits: map[string]int64{member.LimitRPM: 240},
			},
			Subscription: &member.Subscription{PlanName: "Pro", PlanCode: member.PlanCodePro, ExpireAt: expires.Format("2006-01-02 15:04:05")},
			Grants: []billing.Grant{
				{GrantID: "cycle", SourceType: "subscription_cycle", CreditsGranted: "500", CreditsRemaining: "327.5", GrantedAt: h.now.AddDate(0, 0, -20), ExpireAt: &expires},
				{GrantID: "promo", SourceType: "promotion", CreditsGranted: "20", CreditsRemaining: "20", GrantedAt: h.now.AddDate(0, 0, -4), ExpireAt: &expires},
				{GrantID: "pack", SourceType: "pack_purchase", CreditsGranted: "100", CreditsRemaining: "50", GrantedAt: h.now.AddDate(0, 0, -2), ExpireAt: &packExpiry},
			},
		}, nil
	}
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) {
		return billing.CreditSummary{Balance: "397.5", TotalCredits: "500", UsedCredits: "102.5", LifetimeGrantedCredits: "1500"}, nil
	}
	records := snapshotUsageRecords(h.now)
	h.gw.UsageFunc = func(_ context.Context, q billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
		return serveB3Usage(records, q, 100), nil
	}
	h.startAuthenticated()
	h.runAll()
	if h.a.overviewPage.data.Status() != StatusReady {
		b.Fatalf("overview preload failed: %v", h.a.overviewPage.data.Err())
	}
	h.tt.SetSize(1200, 780)
	uxBenchFrame(b, h.tt)
}

func BenchmarkUXBillingFrame(b *testing.B) {
	h := newHarness(b)
	h.a.router.Transition = ui.TransitionNone
	loc := time.FixedZone("CST", 8*3600)
	h.now = time.Date(2026, 11, 29, 12, 0, 0, 0, loc)
	records := snapshotUsageRecords(h.now)
	h.gw.UsageFunc = func(_ context.Context, q billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
		return serveB3Usage(records, q, 100), nil
	}
	h.startAuthenticated()
	h.a.navigate(RouteBilling)
	h.runAll()
	if h.a.billingPage.data.Status() != StatusReady {
		b.Fatalf("billing preload failed: %v", h.a.billingPage.data.Err())
	}
	h.tt.SetSize(1200, 780)
	uxBenchFrame(b, h.tt)
}

func BenchmarkUXSubscriptionFrame(b *testing.B) {
	h := uxBenchSubscriptionHarness(b)
	uxBenchFrame(b, h.tt)
}

// uxBenchSubscriptionHarness 返回已加载完成的订阅页装置，供帧与刷新基准复用。
func uxBenchSubscriptionHarness(tb testing.TB) *harness {
	tb.Helper()
	h := newHarness(tb)
	h.a.router.Transition = ui.TransitionNone
	loc := time.FixedZone("CST", 8*3600)
	h.now = time.Date(2026, 11, 29, 20, 0, 0, 0, loc)
	balance, credits, plans, packs := b5SubscriptionData()
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) { return balance, nil }
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) { return credits, nil }
	h.gw.PlansFunc = func(context.Context) ([]billing.Plan, error) { return plans, nil }
	h.gw.PacksFunc = func(context.Context) ([]billing.Pack, error) { return packs, nil }
	h.startAuthenticated()
	h.a.navigate(RouteSubscription)
	h.runAll()
	if !h.a.subscriptionModel().HasData {
		tb.Fatalf("subscription preload failed: %+v", h.a.subscriptionModel().Err)
	}
	h.tt.SetSize(1200, 780)
	h.tt.Frame()
	return h
}

// BenchmarkUXSubscriptionRefresh 测量一次用户刷新的完整编排与更新调度：
// 计时范围覆盖 loadSubscription 自身（叶加载发起、并行 fan-out、完成回调
// 构造入队 —— 装置 async 同步执行，变化代码全部在计时区内），随后按生产
// 调度模型「每个完成发布触发一次整树重建」逐发布补帧。publish/op 是合并
// 收益的核心证据（4→1）；ns/op 是装置内编排+调度成本，不含真实网络等待，
// 且与改前旧口径（计时区不含编排）的 ns/op 不可直接对比。
func BenchmarkUXSubscriptionRefresh(b *testing.B) {
	h := uxBenchSubscriptionHarness(b)
	publishes := 0.0
	iters := 0.0
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		h.a.loadSubscription()
		for h.disp.RunOne() {
			publishes++
			h.tt.Frame()
		}
		iters++
	}
	if iters > 0 {
		b.ReportMetric(publishes/iters, "publish/op")
	}
}

// uxBenchAgentCatalog 生成 count 个分布在 4 个授权组内的 OpenAI chat 模型。
func uxBenchAgentCatalog(count int) []catalog.Model {
	models := make([]catalog.Model, 0, count)
	for i := 0; i < count; i++ {
		group := fmt.Sprintf("g%d", i%4+1)
		models = append(models, catalog.Model{
			ModelKey:  fmt.Sprintf("chat-%04d", i),
			ModelName: fmt.Sprintf("演示模型 %04d", i),
			Protocols: []catalog.Protocol{{ProtocolType: catalog.ProtocolOpenAI, ApiFormat: catalog.ApiFormatChatCompletions}},
			Groups:    []catalog.Group{{PlatformGroupID: group, GroupName: "分组 " + group}},
		})
	}
	return models
}

// uxBenchAgentHarness 返回目录已就绪、密钥已选、首次 Inspect 已完成的
// Agent 页装置；inspects 非 nil 时计数此后的 Inspect 端口调用。
func uxBenchAgentHarness(tb testing.TB, modelCount int, inspects *int) *harness {
	tb.Helper()
	h := newHarness(tb)
	h.a.router.Transition = ui.TransitionNone
	h.now = b4AppNow()
	key := apikey.Key{
		KeyID: "key-1", Name: "密钥 key-1", KeyPrefix: "fk-demo****", Status: apikey.StatusActive,
		ExpireAt: h.now.AddDate(0, 0, 10), PlatformGroupIDs: []string{"g1", "g2", "g3", "g4"},
	}
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) { return []apikey.Key{key}, nil }
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) { return uxBenchAgentCatalog(modelCount), nil }
	h.target.InspectFunc = func(context.Context, ports.AgentLocation) (ports.AgentTargetStatus, error) {
		if inspects != nil {
			*inspects++
		}
		return ports.AgentTargetStatus{Path: "/demo/agent-home/.jushu/models.json"}, nil
	}
	h.startAuthenticated()
	vault := &portstest.MemKeyVault{}
	_ = vault.Put(context.Background(), "key-1", "fk-ux-local-secret")
	h.a.keyVault = vault
	h.a.navigate(RouteAgentSync)
	h.runAll()
	h.a.selectAgentSyncKey("key-1")
	h.runAll()
	if h.a.agentSyncPage.data.Status() != StatusReady || h.a.agentSyncPage.busy != "" {
		tb.Fatalf("agent preload failed: data=%v busy=%v err=%v", h.a.agentSyncPage.data.Status(), h.a.agentSyncPage.busy, h.a.agentSyncPage.data.Err())
	}
	if len(h.a.agentSyncModel().Models) != modelCount {
		tb.Fatalf("catalog filtering mismatch: got %d want %d", len(h.a.agentSyncModel().Models), modelCount)
	}
	h.tt.SetSize(1200, 780)
	h.tt.Frame()
	return h
}

func BenchmarkUXAgentCatalogFrame(b *testing.B) {
	h := uxBenchAgentHarness(b, 300, nil)
	uxBenchFrame(b, h.tt)
}

// BenchmarkUXAgentModelToggle 测量连续模型勾选/取消的编排与更新调度：
// 每轮 = 交互本身一帧（输入驱动的重建，改前改后都有）+ 按生产模型每个
// 完成发布补一帧（改前 Inspect 完成多一帧，改后无任何发布）。inspect/op
// 与 publish/op 是拆分收益的核心证据；ns/op 是装置内成本，与改前旧口径
// 的 ns/op 不可直接对比。
func BenchmarkUXAgentModelToggle(b *testing.B) {
	inspects := 0
	h := uxBenchAgentHarness(b, 300, &inspects)
	iters := 0.0
	publishes := 0.0
	inspects = 0
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		selected := int(iters)%2 == 0
		h.a.toggleAgentSyncModel("chat-0001", selected)
		h.tt.Frame()
		for h.disp.RunOne() {
			publishes++
			h.tt.Frame()
		}
		iters++
	}
	if iters > 0 {
		b.ReportMetric(float64(inspects)/iters, "inspect/op")
		b.ReportMetric(publishes/iters, "publish/op")
	}
}

// BenchmarkUXAgentSetAllModels 测量全选/清空的编排与更新调度，
// 口径与 BenchmarkUXAgentModelToggle 相同。
func BenchmarkUXAgentSetAllModels(b *testing.B) {
	inspects := 0
	h := uxBenchAgentHarness(b, 300, &inspects)
	iters := 0.0
	publishes := 0.0
	inspects = 0
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		selected := int(iters)%2 == 0
		h.a.setAllAgentSyncModels(selected)
		h.tt.Frame()
		for h.disp.RunOne() {
			publishes++
			h.tt.Frame()
		}
		iters++
	}
	if iters > 0 {
		b.ReportMetric(float64(inspects)/iters, "inspect/op")
		b.ReportMetric(publishes/iters, "publish/op")
	}
}
