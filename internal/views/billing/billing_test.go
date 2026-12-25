package billing

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	domainbilling "flow-router/internal/domain/billing"
)

func TestBuildPureProjectionAndStableControls(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	state := NewState(now)
	submits, retries, prevs, nexts := 0, 0, 0, 0
	actions := Actions{
		Submit: func() { submits++ },
		Retry:  func() { retries++ },
		Prev:   func() { prevs++ },
		Next:   func() { nexts++ },
	}
	model := Model{Ready: true, HasData: true, Data: Data{
		Query: Query{StartDate: "2026-06-02", EndDate: "2026-06-15"},
		Page: domainbilling.Page[domainbilling.UsageRecord]{
			Items: []domainbilling.UsageRecord{{
				RequestID: "r1", ModelName: "测试模型", RequestAt: now, ServiceType: domainbilling.ServiceTypeLLM,
				Source: domainbilling.SourceFlowClient, Status: domainbilling.UsageStatusSuccess, CreditsTotal: "347.5823", BilledCredits: "123456.78",
				LatencyMs: 1500, Stream: true, PlatformGroupName: "主力分组",
				InputTokens: 373000, OutputTokens: 70, CacheReadTokens: 20, CacheWriteTokens: 10,
			}},
			Total: 21, CurrentPage: 1, PageSize: 20,
		},
		Summary:    domainbilling.UsageSummary{RequestCount: 21, FailedCount: 2, TotalBilledCredits: 123456.78, TotalCredits: 456.5, TotalInputTokens: 373000, TotalOutputTokens: 70, TotalCacheReadTokens: 20, TotalCacheWriteTokens: 10, TotalTokens: 373100},
		Scope:      "完整日期范围统计：已读取 21 条记录。",
		RangeStart: time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC),
		RangeEnd:   now,
	}}
	tt := ui.NewTester(func(c *ui.Context) { Build(c, model, &state, actions, now, time.UTC) }, 960, 640)
	tt.Frame()
	tt.Frame()
	if submits != 0 || retries != 0 || prevs != 0 || nexts != 0 {
		t.Fatal("render frame triggered an action")
	}
	wantEnd := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if !state.Start.Equal(wantEnd.AddDate(0, 0, -13)) || !state.End.Equal(wantEnd) || state.Service != ServiceAll || state.Source != SourceAll {
		t.Fatalf("stateful date/select values changed across frames: %+v", state)
	}
	if state.RangeOpen {
		t.Fatal("日期范围弹层不应随渲染帧打开")
	}
	for _, text := range []string{
		"查询条件", "用量记录", "测试模型", "完整日期范围统计", "上一页", "下一页",
		"347.5823", "123456.78", "日期范围", "分组", "输入 Token", "输出 Token",
		"缓存读", "缓存写", "延迟", "总请求数", "总 Token", "消耗积分", "缓存命中率",
		"373,000", "1,500 ms · 流式", "主力分组",
	} {
		if !tt.HasText(text) {
			t.Fatalf("missing %q: %q", text, tt.Texts())
		}
	}
	// 卡片不渲染提示文字行：口径说明只存在于 Tooltip。
	for _, hidden := range []string{"失败 2 条", "缓存读 Token ÷", "按实扣积分合计"} {
		if tt.HasText(hidden) {
			t.Fatalf("提示文字泄漏到卡片文本行: %q", hidden)
		}
	}
	_ = tt.Click("查询")
	tt.Frame()
	// 分页固定在数据区之后：小窗口中位于首屏之外，滚动到底部再翻页。
	tt.Scroll(850, 480, 0, 2000)
	tt.Frame()
	_ = tt.Click("下一页")
	tt.Frame()
	if submits != 1 || nexts != 1 || retries != 0 || prevs != 0 {
		t.Fatalf("actions submit=%d retry=%d prev=%d next=%d", submits, retries, prevs, nexts)
	}
	tt.SetDark(true)
	tt.SetSize(960, 640)
	tt.Frame()
	if !tt.HasText("消耗账单") || !tt.HasText("用量记录") {
		t.Fatalf("dark/minimum rendering missing: %q", tt.Texts())
	}
}
