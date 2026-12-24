package app

import (
	"context"

	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
	"flow-router/internal/views/settings"
)

const passwordChangedNotice = "密码已修改，请重新登录"

// profilePageState 保存个人信息页的密码草稿、写请求门与请求代次。写请求门
// 独立于可销毁的 PasswordState，离开页面只清草稿；请求代次与 sessionEpoch
// 同时生效：关闭、离开、登出或新会话后的迟到结果都不能改写当前表单。
type profilePageState struct {
	view             settings.ProfileState
	passwordInFlight bool
	passwordGen      uint64
}

func (p *profilePageState) resetPage() {
	p.view = settings.ProfileState{}
	p.passwordInFlight = false
	p.passwordGen++
}

func (a *App) openProfilePassword() {
	if a.profilePage.passwordInFlight {
		return
	}
	a.profilePage.view.Password = settings.PasswordState{Open: true}
	a.profilePage.passwordGen++
}

func (a *App) closeProfilePassword() {
	a.profilePage.view.Password = settings.PasswordState{}
	a.profilePage.passwordGen++
}

func (a *App) passwordDraftChanged() {
	st := &a.profilePage.view.Password
	st.Touched = true
	st.ServerError = ""
}

func (a *App) submitProfilePassword() {
	st := &a.profilePage.view.Password
	if a.phase != PhaseAuthenticated || a.activeRoute != RouteProfile || !st.Open || st.Pending || a.profilePage.passwordInFlight {
		return
	}
	st.Touched = true
	errs := member.ValidateChangePassword(st.OldPassword, st.NewPassword, st.Confirm)
	if !errs.OK() {
		return
	}
	input := member.ChangePasswordInput{OldPassword: st.OldPassword, NewPassword: st.NewPassword}
	epoch, gen := a.currentEpoch(), a.profilePage.passwordGen
	a.profilePage.passwordInFlight = true
	st.Pending = true
	st.ServerError = ""
	a.async(func() {
		ctx, cancel := a.boundedContext(context.Background())
		err := a.callBound(ctx, sessionSnapshot{epoch: epoch}, func(ctx context.Context) error {
			return a.gateway.ChangePassword(ctx, input)
		})
		cancel()
		if err == nil {
			// 网关已吊销该用户全部会话。即使请求期间只是切页，也必须退回登录；
			// expireSession 内部复核 epoch，旧会话完成不会清掉后来登录的新账号。
			a.expireSession(epoch, passwordChangedNotice)
			return
		}
		a.publishIf(epoch, func() {
			a.profilePage.passwordInFlight = false
			current := &a.profilePage.view.Password
			if gen != a.profilePage.passwordGen || !current.Open || a.activeRoute != RouteProfile {
				return
			}
			current.Pending = false
			current.ServerError = ports.ErrorMessage(err)
		})
	})
}

func (a *App) profileModel() settings.ProfileModel {
	model := settings.ProjectProfile(a.profile, a.now())
	model.PasswordInFlight = a.profilePage.passwordInFlight
	return model
}

func (a *App) profileActions() settings.ProfileActions {
	return settings.ProfileActions{
		OpenPassword:   a.openProfilePassword,
		ClosePassword:  a.closeProfilePassword,
		ChangeDraft:    a.passwordDraftChanged,
		SubmitPassword: a.submitProfilePassword,
	}
}
