package kit

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestDateRangeInputRender 锚点显示起止日期文本，初始弹层关闭。
func TestDateRangeInputRender(t *testing.T) {
	now := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
	start := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	open := false
	browseStart, browseEnd := start, end
	tt := ui.NewTester(func(c *ui.Context) {
		DateRangeInput(c, &start, &end, &open, &browseStart, &browseEnd, now)
	}, 900, 700)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	if !tt.HasText("2026/12/12 – 2026/12/25") {
		t.Fatalf("锚点范围文本缺失: %q", tt.Texts())
	}
	if tt.HasText("近 7 天") {
		t.Fatal("弹层初始不应打开")
	}
}

// TestDateRangeInputQuickItems 快捷项设置起止（近 7 天 = 今天与之前 6 天）并关闭弹层。
func TestDateRangeInputQuickItems(t *testing.T) {
	now := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
	start := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	open := false
	browseStart, browseEnd := start, end
	tt := ui.NewTester(func(c *ui.Context) {
		DateRangeInput(c, &start, &end, &open, &browseStart, &browseEnd, now)
	}, 900, 700)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	if err := tt.Click("日期范围"); err != nil {
		t.Fatalf("无法打开弹层: %v", err)
	}
	tt.Frame()
	if !open {
		t.Fatal("点击锚点后弹层未打开")
	}
	for _, text := range []string{"近 7 天", "近 14 天", "近 30 天"} {
		if !tt.HasText(text) {
			t.Fatalf("快捷项 %q 缺失: %q", text, tt.Texts())
		}
	}
	if err := tt.Click("近 7 天"); err != nil {
		t.Fatalf("无法点击快捷项: %v", err)
	}
	tt.Frame()
	wantStart := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	wantEnd := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	if !start.Equal(wantStart) || !end.Equal(wantEnd) {
		t.Fatalf("近 7 天 = %v .. %v, want %v .. %v", start, end, wantStart, wantEnd)
	}
	if open {
		t.Fatal("快捷项选择后弹层应关闭")
	}
	if !tt.HasText("2026/12/19 – 2026/12/25") {
		t.Fatalf("锚点文本未更新: %q", tt.Texts())
	}
}

// TestDateRangeInputPickSequence 先点起始日再点结束日：第一击只写起始日且
// 弹层保持打开，第二击写结束日并关闭。
func TestDateRangeInputPickSequence(t *testing.T) {
	now := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
	start := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	open := false
	browseStart, browseEnd := start, end
	tt := ui.NewTester(func(c *ui.Context) {
		DateRangeInput(c, &start, &end, &open, &browseStart, &browseEnd, now)
	}, 900, 700)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	if err := tt.Click("日期范围"); err != nil {
		t.Fatalf("无法打开弹层: %v", err)
	}
	tt.Frame()

	if err := tt.Click("2026年12月15日"); err != nil {
		t.Fatalf("无法点选起始日: %v", err)
	}
	tt.Frame()
	if want := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC); !start.Equal(want) {
		t.Fatalf("第一击起始日 = %v, want %v", start, want)
	}
	if !open {
		t.Fatal("第一击后弹层应保持打开等待结束日")
	}
	if err := tt.Click("2026年12月20日"); err != nil {
		t.Fatalf("无法点选结束日: %v", err)
	}
	tt.Frame()
	if want := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC); !end.Equal(want) {
		t.Fatalf("第二击结束日 = %v, want %v", end, want)
	}
	if open {
		t.Fatal("第二击后弹层应关闭")
	}
	if !tt.HasText("2026/12/15 – 2026/12/20") {
		t.Fatalf("锚点文本未更新: %q", tt.Texts())
	}
}

// TestDateRangeInputReversedPickSwaps 结束日早于起始日时自动交换。
func TestDateRangeInputReversedPickSwaps(t *testing.T) {
	now := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
	start := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	open := false
	browseStart, browseEnd := start, end
	tt := ui.NewTester(func(c *ui.Context) {
		DateRangeInput(c, &start, &end, &open, &browseStart, &browseEnd, now)
	}, 900, 700)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	_ = tt.Click("日期范围")
	tt.Frame()
	// 起始日点 12 月 20 日，结束日点 12 月 15 日（倒序）。
	_ = tt.Click("2026年12月20日")
	tt.Frame()
	_ = tt.Click("2026年12月15日")
	tt.Frame()
	wantStart := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	wantEnd := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	if !start.Equal(wantStart) || !end.Equal(wantEnd) {
		t.Fatalf("倒序未交换: %v .. %v, want %v .. %v", start, end, wantStart, wantEnd)
	}
}

// TestDateRangeInputSameDayTwice 连续两次点同一日选出单日范围（起始=结束）。
// 这回归守护浏览锚点归位：v0.11.1 Calendar 的 Changed 只在绑定值变化时
// 触发，不归位则第二击永远到不了。
func TestDateRangeInputSameDayTwice(t *testing.T) {
	now := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
	start := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	open := false
	browseStart, browseEnd := start, end
	tt := ui.NewTester(func(c *ui.Context) {
		DateRangeInput(c, &start, &end, &open, &browseStart, &browseEnd, now)
	}, 900, 700)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	_ = tt.Click("日期范围")
	tt.Frame()
	_ = tt.Click("2026年12月15日")
	tt.Frame()
	_ = tt.Click("2026年12月15日")
	tt.Frame()
	want := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	if !start.Equal(want) || !end.Equal(want) {
		t.Fatalf("单日范围 = %v .. %v, want %v .. %v", start, end, want, want)
	}
	if open {
		t.Fatal("单日范围选定后弹层应关闭")
	}
}
