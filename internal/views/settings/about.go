package settings

import (
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/ports"
	"flow-router/internal/views/kit"
)

// AboutState 由 App 持有，保存滚动位置与两个有状态控件的当前选择。
// 它是设备级偏好状态，不随登出重置。
type AboutState struct {
	Scroll     ui.ScrollState
	Mirror     ports.UpdateMirror
	AutoChecks bool

	initialized bool
}

// AboutModel 是关于与更新页的只读展示投影。
type AboutModel struct {
	Version          string
	Enabled          bool
	AvailableVersion string
	AutomaticChecks  bool
	LastCheck        time.Time
	Mirror           ports.UpdateMirror
	Loading          bool
	LoadErr          string
}

// AboutActions 是主线程动作回调。
type AboutActions struct {
	Check         func()
	SetMirror     func(ports.UpdateMirror)
	SetAutoChecks func(bool)
	// RetryLoad 读取更新设置失败后的重试：清掉错误并重新发起加载。
	RetryLoad func()
}

// BuildAbout 构建「关于与更新」页。首帧从 model 同步一次控件初值，之后只由
// 控件输入与用户回调推进 state，避免每帧覆盖用户刚做的选择。
func BuildAbout(c *ui.Context, model AboutModel, state *AboutState, actions AboutActions) {
	if !state.initialized {
		state.initialized = true
		state.Mirror = model.Mirror
		state.AutoChecks = model.AutomaticChecks
	}
	if state.Mirror == "" {
		state.Mirror = ports.MirrorAuto
	}
	ui.Scroll(c.Key("about-scroll")).Fill().MinWidth(0).TrackScroll(&state.Scroll).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(16).Children(func() {
			kit.PageHeader(c, "关于与更新", "", nil)
			if !model.Enabled {
				kit.Alert(c, kit.ToneWarning, "当前构建不支持自动更新（开发构建或安装位置不可写）。", nil)
			}
			if model.LoadErr != "" {
				kit.Alert(c, kit.ToneDanger, "读取更新设置失败："+model.LoadErr, actions.RetryLoad)
			}
			buildAboutVersion(c, model, actions)
			buildAboutMirror(c, model, state, actions)
			buildAboutAutoChecks(c, model, state, actions)
		})
	})
}

func buildAboutVersion(c *ui.Context, model AboutModel, actions AboutActions) {
	kit.Card(c, func() {
		kit.SectionTitle(c, "版本")
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, "Flow Router").FontSize(18).Bold()
				ui.Text(c, model.Version).FontSize(13).TextColor(c.Theme().TextMuted)
			})
			if model.AvailableVersion != "" {
				kit.Badge(c, "新版本 "+model.AvailableVersion+" 可用", kit.ToneInfo)
			}
			ui.Button(c, "检查更新").Disabled(!model.Enabled || model.Loading).OnClick(func() {
				if actions.Check != nil {
					actions.Check()
				}
			})
		})
	})
}

func buildAboutMirror(c *ui.Context, model AboutModel, state *AboutState, actions AboutActions) {
	kit.Card(c, func() {
		kit.SectionTitle(c, "更新来源")
		ui.Text(c, "自动探测会选择更快的下载源；国内网络可固定使用 Gitee。").FontSize(12).TextColor(c.Theme().TextMuted)
		selected := aboutMirrorIndex(state.Mirror)
		ui.Segmented(c, &selected, "自动", "国内源（Gitee）", "国际源（GitHub）").
			Label("更新来源").
			AlignSelf(ui.Start).
			Disabled(!model.Enabled || model.Loading).
			OnChange(func() {
				m := aboutMirrorAt(selected)
				if m == state.Mirror {
					return
				}
				state.Mirror = m
				if actions.SetMirror != nil {
					actions.SetMirror(m)
				}
			})
	})
}

func buildAboutAutoChecks(c *ui.Context, model AboutModel, state *AboutState, actions AboutActions) {
	kit.Card(c, func() {
		kit.SectionTitle(c, "自动检查")
		ui.Text(c, "启动后与每天在后台检查一次新版本。").FontSize(12).TextColor(c.Theme().TextMuted)
		ui.Checkbox(c, &state.AutoChecks, "自动检查更新").Disabled(!model.Enabled || model.Loading).OnClick(func() {
			if actions.SetAutoChecks != nil {
				actions.SetAutoChecks(state.AutoChecks)
			}
		})
		ui.Text(c, "上次检查："+aboutLastCheckText(model.LastCheck)).FontSize(12).TextColor(c.Theme().TextMuted)
	})
}

func aboutMirrorIndex(m ports.UpdateMirror) int {
	switch m {
	case ports.MirrorGitee:
		return 1
	case ports.MirrorGithub:
		return 2
	default:
		return 0
	}
}

func aboutMirrorAt(i int) ports.UpdateMirror {
	switch i {
	case 1:
		return ports.MirrorGitee
	case 2:
		return ports.MirrorGithub
	default:
		return ports.MirrorAuto
	}
}

func aboutLastCheckText(t time.Time) string {
	if t.IsZero() {
		return "尚未检查"
	}
	return t.Local().Format("2006-01-02 15:04:05 MST")
}
