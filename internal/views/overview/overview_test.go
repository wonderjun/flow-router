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
	if !tt.HasText("近 14 个本地自然日实扣积分") || !tt.HasText("暂无有效批次") {
		t.Fatalf("overview empty states missing: %q", tt.Texts())
	}
	if tt.HasText("最近请求") {
		t.Fatalf("overview must not render the removed recent-requests section: %q", tt.Texts())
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

// 悬停命中区覆盖整列：即使柱子极矮（或为零），悬停列内任意位置也显示
// 数值气泡与该日 tooltip；零值日在基线上方显示 0。
func TestCreditsChartHoverShowsValueBubble(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	start := now.AddDate(0, 0, -13)
	start = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, now.Location())
	end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, 1)
	model := Model{Ready: true, HasData: true, Data: Data{
		Balance: "0", Entitlement: member.Entitlement{PlanCode: member.PlanCodeFree},
		Days: []billing.DayCredits{
			{Label: "2026-11-28", Total: 347.5823},
			{Label: "2026-11-29", Total: 0},
		},
		WindowStart: start, WindowEnd: end, UsageEnd: now,
	}}
	state := State{}
	tt := ui.NewTester(func(c *ui.Context) { Build(c, model, &state, Actions{}, now, now.Location()) }, 1200, 780)
	tt.Frame()
	tick, ok := tt.Find("11-28")
	if !ok {
		t.Fatalf("bottom axis tick missing: %q", tt.Texts())
	}
	plot, ok := tt.Find("近 14 个本地自然日实扣积分柱图")
	if !ok {
		t.Fatalf("chart label missing: %q", tt.Texts())
	}
	// 悬停第 1 列上部空白（柱顶之上）：旧实现只有柱子矩形有 tooltip，
	// 这里必须命中整列命中区并浮出数值。
	tt.Move(tick.X+tick.W/2, plot.Y+12)
	tt.Frame()
	if _, ok := tt.Find("347.5823"); !ok {
		t.Fatalf("hover value bubble missing above the bar: %q", tt.Texts())
	}
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.Find("11-28 实扣 347.5823 积分"); !ok {
		t.Fatalf("band tooltip missing: %q", tt.Texts())
	}
	// 零值日：悬停第 2 列，气泡在基线上方显示 0。"0" 也会出现在统计卡
	// 与左轴刻度上，按出现次数断言新增一个独立的 0 文本。
	zeroTexts := func() int {
		n := 0
		for _, s := range tt.Texts() {
			if s == "0" {
				n++
			}
		}
		return n
	}
	tick2, ok := tt.Find("11-29")
	if !ok {
		t.Fatalf("second axis tick missing: %q", tt.Texts())
	}
	before := zeroTexts()
	tt.Move(tick2.X+tick2.W/2, plot.Y+12)
	tt.Frame()
	if got := zeroTexts(); got != before+1 {
		t.Fatalf("zero-day bubble missing: standalone 0 texts %d -> %d, want +1: %q", before, got, tt.Texts())
	}
}

func recentWindowForTest(now time.Time) (time.Time, time.Time) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return today.AddDate(0, 0, -13), today.AddDate(0, 0, 1)
}

// TestBuildBalanceOnlyShowsNoSubscriptionCard 没有订阅、只有余额时不显示
// 「已用 0 / 总额度 0」的空周期额度，而是说明按余额扣费并引导订阅；有周期
// 额度（如体验额度）时仍显示周期额度卡。
func TestBuildBalanceOnlyShowsNoSubscriptionCard(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	start, _ := recentWindowForTest(now)
	days := make([]billing.DayCredits, 14)
	for i := range days {
		days[i].Label = start.AddDate(0, 0, i).Format("2006-01-02")
	}
	state := State{}
	opened := ""
	actions := Actions{OpenSubscription: func() { opened = "subscription" }}
	base := Data{
		Balance: "120.5", Credits: billing.CreditSummary{Balance: "120.5", TotalCredits: "0", UsedCredits: "0"},
		Entitlement: member.Entitlement{PlanCode: member.PlanCodeFree},
		Days:        days, WindowStart: start, WindowEnd: start.AddDate(0, 0, 14), UsageEnd: now,
	}
	model := Model{Ready: true, HasData: true, Data: base}
	tt := ui.NewTester(func(c *ui.Context) { Build(c, model, &state, actions, now, time.UTC) }, 1200, 780)
	tt.Frame()
	for _, text := range []string{"免费用户", "当前无订阅", "查看订阅方案"} {
		if !tt.HasText(text) {
			t.Fatalf("balance-only overview missing %q: %q", text, tt.Texts())
		}
	}
	if tt.HasText("当前订阅周期额度") || tt.HasText("总额度 0 积分") {
		t.Fatalf("empty cycle quota must not render for balance-only users: %q", tt.Texts())
	}
	if err := tt.Click("查看订阅方案"); err != nil || opened != "subscription" {
		t.Fatalf("subscription shortcut broken: err=%v opened=%q", err, opened)
	}

	withCycle := base
	withCycle.Credits = billing.CreditSummary{Balance: "3", TotalCredits: "5", UsedCredits: "2"}
	model.Data = withCycle
	tt.Frame()
	if !tt.HasText("当前订阅周期额度") || !tt.HasText("已用 2 / 总额度 5 积分") {
		t.Fatalf("cycle quota must render when credits exist: %q", tt.Texts())
	}
}
