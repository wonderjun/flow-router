package app

import (
	"context"

	"flow-router/internal/ports"
	"flow-router/internal/views/settings"
)

// aboutPageState 是「关于与更新」页状态：镜像与自动检查为设备级偏好，
// 不随登出/会话失效重置，因此不登记 App.track（仅主线程读写）。
type aboutPageState struct {
	view    settings.AboutState
	Loaded  bool
	Loading bool
	LoadErr string
}

// enterAbout 首载更新偏好：后台 goroutine 只调用 LoadPrefs，结果经 publish
// 回主线程写状态（不绑定会话身份，登出后完成也不清掉设备级偏好）。
func (a *App) enterAbout() {
	if a.aboutPage.Loading || a.aboutPage.Loaded {
		return
	}
	if a.updater == nil {
		a.aboutPage.Loaded = true
		return
	}
	a.aboutPage.Loading = true
	a.aboutPage.LoadErr = ""
	a.async(func() {
		ctx, cancel := a.boundedContext(context.Background())
		err := a.updater.LoadPrefs(ctx)
		cancel()
		a.publish(func() {
			a.aboutPage.Loading = false
			a.aboutPage.Loaded = true
			a.aboutPage.LoadErr = ports.ErrorMessage(err)
			a.aboutPage.view.Mirror = a.updater.Mirror()
			a.aboutPage.view.AutoChecks = a.updater.AutomaticChecks()
		})
	})
}

func (a *App) aboutModel() settings.AboutModel {
	model := settings.AboutModel{
		Version: a.version,
		Loading: a.aboutPage.Loading,
		LoadErr: a.aboutPage.LoadErr,
	}
	if a.updater == nil {
		return model
	}
	model.Enabled = a.updater.Enabled()
	model.AvailableVersion = a.updater.AvailableVersion()
	model.AutomaticChecks = a.updater.AutomaticChecks()
	model.LastCheck = a.updater.LastCheck()
	model.Mirror = a.updater.Mirror()
	return model
}

func (a *App) aboutActions() settings.AboutActions {
	return settings.AboutActions{
		Check: func() {
			if a.updater != nil && a.updater.Enabled() {
				a.updater.Check()
			}
		},
		SetMirror: func(m ports.UpdateMirror) {
			if a.updater != nil {
				a.updater.SetMirror(m)
			}
		},
		SetAutoChecks: func(on bool) {
			if a.updater != nil {
				a.updater.SetAutomaticChecks(on)
			}
		},
		RetryLoad: func() {
			a.aboutPage.Loaded = false
			a.enterAbout()
		},
	}
}
