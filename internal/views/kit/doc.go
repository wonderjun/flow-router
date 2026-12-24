// Package kit 是视图层的共享复合组件库：卡片、页头、状态徽标、进度、
// 警示条、空/加载/错误态等，供各页面组合使用，页面不再自行拼装这些形态。
//
// 全部组件只从 c.Theme() 取色（浅深色跟随系统），不做任何 I/O；副作用仅
// 来自点击回调（调用方传入的 func）。包内图标为 Lucide 图标（ISC 许可证，
// 见 icons.go）。
package kit

import (
	"github.com/egoist/mygo/ui"
)

// Tone 语义色调：把语义（正常/成功/警示/危险/信息）映射到当前主题的
// 颜色组，让组件不用各自适配浅深色。
type Tone int

const (
	// ToneNormal 常规（中性色）。
	ToneNormal Tone = iota
	// ToneSuccess 成功（t.Success）。
	ToneSuccess
	// ToneWarning 警示（t.Warning）。
	ToneWarning
	// ToneDanger 危险（t.Danger）。
	ToneDanger
	// ToneInfo 信息（强调色）。
	ToneInfo
)

// colors 返回色调对应的（前景, 背景）颜色组，取自当前主题。
func (k Tone) colors(t *ui.Theme) (fg, bg ui.Color) {
	switch k {
	case ToneSuccess:
		return t.Success, t.Success.Alpha(0.14)
	case ToneWarning:
		return t.Warning, t.Warning.Alpha(0.14)
	case ToneDanger:
		return t.Danger, t.Danger.Alpha(0.14)
	case ToneInfo:
		return t.Accent, t.Accent.Alpha(0.12)
	default:
		return t.TextMuted, t.Surface
	}
}
