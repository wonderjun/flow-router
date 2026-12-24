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
			}},
			Total: 21, CurrentPage: 1, PageSize: 20,
		},
		Summary:    domainbilling.UsageSummary{RequestCount: 1, TotalBilledCredits: 123456.78},
		Scope:      "当前页统计：仅统计本页记录，不是整个日期范围的总计",
		RangeStart: time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC),
		RangeEnd:   now,
	}}
	tt := ui.NewTester(func(c *ui.Context) { Build(c, model, &state, actions, time.UTC) }, 960, 640)
	tt.Frame()
	tt.Frame()
	if submits != 0 || retries != 0 || prevs != 0 || nexts != 0 {
		t.Fatal("render frame triggered an action")
	}
	wantEnd := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if !state.Start.Equal(wantEnd.AddDate(0, 0, -13)) || !state.End.Equal(wantEnd) || state.Service != ServiceAll || state.Source != SourceAll {
		t.Fatalf("stateful date/select values changed across frames: %+v", state)
	}
	for _, text := range []string{
		"查询条件", "用量记录", "测试模型", "当前页统计", "上一页", "下一页",
		"347.5823", "123456.78",
	} {
		if !tt.HasText(text) {
			t.Fatalf("missing %q: %q", text, tt.Texts())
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
