package kit

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestStatCardTipShowsTooltipOnTitleRow 整行标题都是悬浮目标：指针停在标题
// 文字上 0.6 秒后提示出现（图标只有十几像素，单独悬停很难命中）。
func TestStatCardTipShowsTooltipOnTitleRow(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Padding(40).Children(func() {
			StatCardTip(c, "总请求数", "66", "日期范围内的全部请求；失败 0 条", ToneNormal)
		})
	}, 600, 300)
	tt.Frame()
	row, ok := tt.Find("总请求数说明")
	if !ok {
		t.Fatalf("title row not found: %q", tt.Texts())
	}
	tt.Move(row.X+8, row.Y+row.H/2)
	tt.Advance(300 * time.Millisecond)
	if tt.HasText("日期范围内的全部请求；失败 0 条") {
		t.Fatal("tip must wait for the pointer to rest")
	}
	tt.Advance(400 * time.Millisecond)
	if !tt.HasText("日期范围内的全部请求；失败 0 条") {
		t.Fatalf("tip did not show: %q", tt.Texts())
	}
}

// TestToastViewportRendersAtTop 自定义 Toast 视口：Toast 文本照常进入视图树，
// 且视口位于窗口顶部（视口内第一个 Toast 的顶边靠近窗口上沿）。
func TestToastViewportRendersAtTop(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Button(c, "保存").OnClick(func() { c.Toast("已保存") })
		ToastViewport(c)
	}, 600, 400)
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(50 * time.Millisecond)
	if !tt.HasText("已保存") {
		t.Fatalf("toast missing: %q", tt.Texts())
	}
	if toast, ok := tt.Find("已保存"); !ok || toast.Y > 120 {
		t.Fatalf("toast must sit near the top, got %+v", toast)
	}
}
