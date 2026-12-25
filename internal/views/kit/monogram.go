package kit

import "github.com/egoist/mygo/ui"

// Monogram 无品牌图标 Agent 的首字母占位徽标：固定尺寸圆底 + 居中首字母，
// 颜色取自主题（Surface 背景、Border 边框、TextMuted 文字），深浅色一致可读。
func Monogram(c *ui.Context, letter string) ui.Element {
	t := c.Theme()
	return ui.Box(c).Size(24, 24).Radius(12).Center().
		Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Text(c, letter).FontSize(11).Bold().TextColor(t.TextMuted)
	})
}
