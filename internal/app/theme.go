package app

import (
	"github.com/egoist/mygo/ui"
)

// applyBrandTheme 在根视图每帧开头调用：以当前帧主题（自动跟随系统深浅色
// 与桌面偏好）为底，换上品牌强调色后 SetTheme。
//
// 每帧重新推导是官方模式：引擎在系统外观变化后会重建默认主题，本帧的
// c.Theme() 已是新版，这里随之换色，无需自行监听外观事件。注意 SetTheme
// 只接受局部拷贝的指针 —— 主题指针只在当前构建帧内有效，绝不能存进 App
// 状态或后台 goroutine。
func applyBrandTheme(c *ui.Context) {
	t := *c.Theme().WithAccent(brandAccent(c.Theme().Dark))
	c.SetTheme(&t)
}

// brandAccent 返回品牌强调色，取值与 flow-desktop 默认主题一致：
// 浅色主题用近黑暖灰、深色主题用近白暖灰，饱和度趋近 0。
func brandAccent(dark bool) ui.Color {
	if dark {
		return ui.Oklch(0.78, 0.003, 80)
	}
	return ui.Oklch(0.25, 0.003, 80)
}
