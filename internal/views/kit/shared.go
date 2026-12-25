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

// ToastState 一次性轻提示：app 在主线程回调里调用 Show 推进 Seq，视图构建时
// 经 ConsumeToast 弹出 Toast；每个 Seq 只弹一次。替代用 Alert 常驻显示的
// 「已复制」「已更新」这类瞬时反馈，错误与需要用户处理的警告仍用 Alert。
type ToastState struct {
	Msg      string
	Err      bool
	Action   string
	OnAction func()
	Seq      int
}

// Show 记录一条普通提示。
func (t *ToastState) Show(msg string) {
	t.Msg, t.Err, t.Action, t.OnAction, t.Seq = msg, false, "", nil, t.Seq+1
}

// ShowError 记录一条错误提示（Toast 以错误样式显示）。
func (t *ToastState) ShowError(msg string) {
	t.Msg, t.Err, t.Action, t.OnAction, t.Seq = msg, true, "", nil, t.Seq+1
}

// Clear 清掉当前消息（序号保留，避免与视图已显示的序号冲突）。
func (t *ToastState) Clear() {
	t.Msg, t.Err, t.Action, t.OnAction = "", false, "", nil
}

// ShowAction 记录一条带按钮的提示（如「重试」）：点击按钮执行 onAction 并关闭。
func (t *ToastState) ShowAction(msg string, err bool, action string, onAction func()) {
	t.Msg, t.Err, t.Action, t.OnAction, t.Seq = msg, err, action, onAction, t.Seq+1
}

// ConsumeToast 弹出尚未显示过的提示；已显示的序号记在视图本地状态里
// （ui.Local），这是构建期的一次性消费，不改变任何布局。
func ConsumeToast(c *ui.Context, key string, t *ToastState) {
	if t == nil || t.Msg == "" {
		return
	}
	shown := ui.Local(ui.Box(c), key, func() int { return 0 })
	if shown == nil || *shown == t.Seq {
		return
	}
	*shown = t.Seq
	addToast(c, t.Msg, t.Err, t.Action, t.OnAction)
}

// ToastOnChange 面向由投影推导出的消息（如「刷新失败，当前保留上一次列表」）：
// 文本相对上一帧变化时弹一次，文本清空后再次出现会重新弹，避免每帧重复。
func ToastOnChange(c *ui.Context, key, text string, err bool, action string, onAction func()) {
	last := ui.Local(ui.Box(c), key, func() string { return "" })
	if last == nil {
		return
	}
	if text == "" {
		*last = ""
		return
	}
	if *last == text {
		return
	}
	*last = text
	addToast(c, text, err, action, onAction)
}

func addToast(c *ui.Context, msg string, err bool, action string, onAction func()) {
	kind := ""
	if err {
		kind = "error"
	}
	c.AddToast(ui.Toast{Title: msg, Type: kind, Action: action, OnAction: onAction})
}

// ToastViewport 顶部居中的 Toast 视口（替代主题默认的底部位置）：
// 视口是覆盖整窗、指针穿透的列，Toast 靠顶居中排列；外观沿用引擎内置
// tooltip/toast 的反色口径（Inverse/InverseText，主题未显式设置时回落
// Text/Background），进入时从上方滑入。品牌主题只换强调色、反色保持零值，
// 直接取 Inverse 会得到透明背景与透明文字（空白 toast）。在根视图每帧调用一次。
func ToastViewport(c *ui.Context) {
	t := c.Theme()
	fill, text := t.Inverse, t.InverseText
	if fill == ui.Transparent {
		fill = t.Text
	}
	if text == ui.Transparent {
		text = t.Background
	}
	ui.ToastViewportBase(c, func(viewport ui.Element, toasts []ui.Toast) {
		viewport.Justify(ui.Start).AlignItems(ui.Center).Padding(16)
		for _, toast := range toasts {
			item := ui.ToastBase(c, toast)
			item.Root.Row().Gap(10).Padding(10, 16).Radius(8).
				Background(fill).TextColor(text).
				Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, 0.18))
			item.Root.Transition(ui.ElementTransition{Enter: &ui.Motion{Y: -8}, Exit: &ui.Motion{}})
			item.Root.Children(func() {
				if toast.Type == "error" {
					ui.Icon(c, TriangleAlert).FontSize(14).TextColor(t.Danger)
				}
				ui.Text(c, toast.Title).FontSize(13).TextColor(text)
				if toast.Action != "" {
					item.ActionButton().Children(func() { ui.Text(c, toast.Action) })
				}
			})
		}
	})
}
