package kit

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// Note 统一的可读辅助说明：12px 下限、主题弱色、可换行。页面上的解释性
// 文字一律用它（或同规格的 12px 文本），不再散用 10/11px。
func Note(c *ui.Context, text string) ui.Element {
	return ui.Text(c, text).FontSize(12).TextColor(c.Theme().TextMuted)
}

// PaginationBar 统一分页条：页码信息居中说明，翻页按钮两侧；busy 时禁用，
// 页数不足一页时按钮禁用但布局保持，避免位置随数据跳动。
func PaginationBar(c *ui.Context, current, pages, size int, busy bool, prev, next func()) ui.Element {
	if pages < 1 {
		pages = 1
	}
	return ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Gap(10).Children(func() {
		ui.Button(c, "上一页").Disabled(busy || current <= 1).OnClick(prev)
		ui.Text(c, fmt.Sprintf("第 %d / %d 页 · 每页 %d 条", current, pages, size)).FontSize(12).TextColor(c.Theme().TextMuted)
		ui.Button(c, "下一页").Disabled(busy || current >= pages).OnClick(next)
	})
}

// RefreshButton 统一刷新按钮：busy 时原地显示进行中文案并禁用，不弹出
// 额外提示条撑动布局；label 为静态文案（如“刷新”“刷新目录”）。
func RefreshButton(c *ui.Context, label string, busy bool, refresh func()) ui.Element {
	text := label
	if busy {
		text = label + "中…"
	}
	return ui.Button(c, text).Disabled(busy).OnClick(refresh)
}

// DangerButton 危险操作按钮：红色语义边框/底色分级，视觉上与普通操作拉开
// 层级；可访问语义标注为“危险按钮”。确认流程由调用方保留，本组件只负责
// 视觉与语义分级。
func DangerButton(c *ui.Context, label string) ui.Element {
	t := c.Theme()
	return ui.Button(c, label).RoleDescription("危险按钮").
		TextColor(t.Danger).Border(1, t.Danger.Alpha(0.45)).Background(t.Danger.Alpha(0.08))
}

// DataAreaHeight 数据区高度策略：随窗口高度按比例增长，并夹在可用上下限
// 之间，替代固定像素高度，减少与外层页面滚动叠加的双重滚动感。表格、
// 密钥列表、模型目录等大数据区统一使用。
func DataAreaHeight(c *ui.Context, min, max, ratio float32) float32 {
	_, h := c.Size()
	v := h * ratio
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}
