package kit

import "github.com/egoist/mygo/ui"

// Card 内容卡片：主题背景 + 1px 边框 + 圆角。children 在卡片内构建
// （自带 18 内边距）。
func Card(c *ui.Context, children func()) ui.Element {
	t := c.Theme()
	return ui.Column(c).Padding(18).Gap(t.Space(3)).Radius(10).
		Background(t.Background).Border(1, t.Border).
		Children(children)
}

// PageHeader 页头：标题 + 可选副题 + 可选右侧操作行。副题随宽度换行，
// 窄窗口不直接截断。
func PageHeader(c *ui.Context, title, subtitle string, actions func()) ui.Element {
	t := c.Theme()
	return ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space(4)).Children(func() {
		col := ui.Column(c).Grow(1).MinWidth(0).Gap(2)
		col.Children(func() {
			ui.Text(c, title).FontSize(20).Bold().SingleLine()
			if subtitle != "" {
				ui.Text(c, subtitle).TextColor(t.TextMuted).FontSize(12)
			}
		})
		if actions != nil {
			ui.Row(c).Gap(t.Space(2)).AlignItems(ui.Center).Children(actions)
		}
	})
}

// SectionTitle 区块标题（卡片内小节）。
func SectionTitle(c *ui.Context, title string) ui.Element {
	return ui.Text(c, title).FontSize(14).Bold().SingleLine()
}

// StatCard 统计卡：标签 / 大数值 / 可选提示，语义色调染色。
func StatCard(c *ui.Context, label, value, hint string, tone Tone) ui.Element {
	t := c.Theme()
	fg, _ := tone.colors(t)
	return ui.Column(c).Grow(1).Padding(14).Gap(4).Radius(10).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, value).FontSize(22).Bold().TextColor(fg)
		if hint != "" {
			ui.Text(c, hint).FontSize(12).TextColor(t.TextMuted)
		}
	})
}

// StatCardTip 统计卡：标签行右侧带信息图标，统计口径等说明放进图标的
// Tooltip，卡片上不渲染提示文字行；下方只有大数值。StatCard 保留给仍需要
// 常驻提示行的页面。
func StatCardTip(c *ui.Context, label, value, tip string, tone Tone) ui.Element {
	t := c.Theme()
	fg, _ := tone.colors(t)
	return ui.Column(c).Grow(1).Padding(14).Gap(4).Radius(10).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		// 整行标题都是悬浮目标（图标只有十几像素，单独悬停很难命中），悬停
		// 0.6 秒后在行上方显示提示；辅助技术把整行读作「<标签>说明」。
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Padding(0, 4).Radius(6).
			Label(label + "说明").Tooltip(tip).Children(func() {
			ui.Text(c, label).FontSize(12).TextColor(t.TextMuted).SingleLine().Grow(1)
			ui.Icon(c, Info).FontSize(14).TextColor(t.TextMuted)
		})
		ui.Text(c, value).FontSize(22).Bold().TextColor(fg)
	})
}

// Badge 语义徽标：圆角小标签。默认按内容宽度对齐到交叉轴起点，
// 在 Column/Row 中都不会被拉伸成整宽条。
func Badge(c *ui.Context, text string, tone Tone) ui.Element {
	t := c.Theme()
	fg, bg := tone.colors(t)
	return ui.Badge(c, text).Background(bg).TextColor(fg).AlignSelf(ui.Start)
}

// Progress 0–100 进度条（负值截到 0，超 100 截到 100）。
func Progress(c *ui.Context, value float64) ui.Element {
	switch {
	case value < 0:
		value = 0
	case value > 100:
		value = 100
	}
	return ui.Progress(c, value/100).FillWidth()
}

// Alert 警示条：default / warning / danger 三档，可选图标与可选右侧动作。
// variant 用 ToneWarning / ToneDanger / ToneInfo / ToneNormal 选择；
// action 为 nil 时省略动作按钮。
func Alert(c *ui.Context, variant Tone, message string, action func()) ui.Element {
	t := c.Theme()
	fg, bg := variant.colors(t)
	icon := Info
	if variant == ToneWarning || variant == ToneDanger {
		icon = TriangleAlert
	}
	return ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space(3)).
		Padding(10, 12).Radius(8).Background(bg).Border(1, fg.Alpha(0.3)).Children(func() {
		ui.Icon(c, icon).TextColor(fg)
		ui.Text(c, message).Grow(1).MinWidth(0).TextColor(t.Text).FontSize(12)
		if action != nil {
			ui.Button(c, "处理").OnClick(action)
		}
	})
}

// EmptyState 空态：图标 + 主文案 + 可选副文案。
func EmptyState(c *ui.Context, title, hint string) ui.Element {
	t := c.Theme()
	return ui.Column(c).FillWidth().Center().Gap(t.Space(2)).Padding(40, 24).Children(func() {
		ui.Icon(c, Info).FontSize(28).TextColor(t.TextMuted)
		ui.Text(c, title).FontSize(14).Bold()
		if hint != "" {
			ui.Text(c, hint).FontSize(12).TextColor(t.TextMuted)
		}
	})
}

// LoadingState 加载态：spinner + 文案。
func LoadingState(c *ui.Context, text string) ui.Element {
	t := c.Theme()
	return ui.Row(c).FillWidth().Center().Gap(t.Space(3)).Padding(40, 24).Children(func() {
		ui.Spinner(c)
		ui.Text(c, text).TextColor(t.TextMuted)
	})
}

// ErrorState 错误态：文案 + 可选重试按钮。
func ErrorState(c *ui.Context, message string, retry func()) ui.Element {
	t := c.Theme()
	return ui.Column(c).FillWidth().Center().Gap(t.Space(3)).Padding(40, 24).Children(func() {
		ui.Icon(c, TriangleAlert).FontSize(28).TextColor(t.Danger)
		ui.Text(c, message).FontSize(13).TextColor(t.TextMuted)
		if retry != nil {
			ui.Button(c, "重试").OnClick(retry)
		}
	})
}

// CopyButton 复制按钮：点击把 text 交给 onCopy（由调用方写剪贴板），
// 按钮自身不接触系统剪贴板。
func CopyButton(c *ui.Context, text string, onCopy func(text string)) ui.Element {
	// 无边框的纯图标按钮：只保留复制图标与悬浮提示，紧贴被复制的文本。
	return ui.ButtonBase(c).Padding(4).Radius(6).Label("复制").Tooltip("复制").
		Children(func() { ui.Icon(c, Copy).FontSize(14).TextColor(c.Theme().TextMuted) }).
		OnClick(func() { onCopy(text) })
}

// DemoBanner 演示模式提示条（仅演示模式构建）。
func DemoBanner(c *ui.Context) ui.Element {
	t := c.Theme()
	return ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space(2)).
		Padding(6, 12).Radius(8).Background(t.Warning.Alpha(0.12)).
		Border(1, t.Warning.Alpha(0.35)).Children(func() {
		ui.Icon(c, Info).TextColor(t.Warning)
		ui.Text(c, "演示数据：本地内存种子账号，不会发送任何网络请求").
			FontSize(12).TextColor(t.Text)
	})
}
