package overview

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
)

func TestBuildEmptyDaysAndShortcutsInBothThemes(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	start, _ := recentWindowForTest(now)
	days := make([]billing.DayCredits, 14)
	for i := range days {
		days[i].Label = start.AddDate(0, 0, i).Format("2006-01-02")
	}
	state := State{}
	opened := ""
	actions := Actions{
		OpenBilling:      func() { opened = "billing" },
		OpenAPIKeys:      func() { opened = "keys" },
		OpenSubscription: func() { opened = "subscription" },
	}
	model := Model{Ready: true, HasData: true, Data: Data{
		Balance: "0", Credits: billing.CreditSummary{}, Entitlement: member.Entitlement{PlanCode: member.PlanCodeFree},
		Days: days, WindowStart: start, WindowEnd: start.AddDate(0, 0, 14), UsageEnd: now,
	}}
	tt := ui.NewTester(func(c *ui.Context) { Build(c, model, &state, actions, now, time.UTC) }, 1200, 780)
	tt.Frame()
	if !tt.HasText("近 14 个本地自然日实扣积分") || !tt.HasText("暂无请求") || !tt.HasText("暂无有效批次") {
		t.Fatalf("overview empty states missing: %q", tt.Texts())
	}
	_ = tt.Click("查看账单")
	tt.Frame()
	if opened != "billing" {
		t.Fatalf("shortcut did not dispatch: %q", opened)
	}
	tt.SetDark(true)
	tt.SetSize(960, 640)
	tt.Frame()
	if !tt.HasText("可用积分余额") || !tt.HasText("快捷入口") {
		t.Fatalf("dark/minimum overview missing: %q", tt.Texts())
	}
}

func TestCreditsChartUsesPlainDecimalSummary(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 34, 56, 123456789, time.FixedZone("CST", 8*3600))
	start := now.AddDate(0, 0, -13)
	start = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, now.Location())
	end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, 1)
	model := Model{Ready: true, HasData: true, Data: Data{
		Balance: "0", Entitlement: member.Entitlement{PlanCode: member.PlanCodeFree},
		Days: []billing.DayCredits{
			{Label: "2026-11-28", Total: 347.5823},
			{Label: "2026-11-29", Total: 123456.78},
		},
		WindowStart: start, WindowEnd: end, UsageEnd: now,
	}}
	state := State{}
	tt := ui.NewTester(func(c *ui.Context) { Build(c, model, &state, Actions{}, now, now.Location()) }, 1200, 780)
	tt.Frame()
	for _, text := range []string{
		"合计 123804.3623",
		"2026-11-28 实扣 347.5823 积分",
	} {
		if !tt.HasText(text) {
			t.Fatalf("missing %q: %q", text, tt.Texts())
		}
	}
	// 原始 RFC3339Nano 扫描时间戳属于实现细节，不再逐行铺满卡片。
	if tt.HasText("扫描截止：") || tt.HasText("T12:34:56") {
		t.Fatalf("raw scan timestamps must stay off the card: %q", tt.Texts())
	}
}

func recentWindowForTest(now time.Time) (time.Time, time.Time) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return today.AddDate(0, 0, -13), today.AddDate(0, 0, 1)
}
