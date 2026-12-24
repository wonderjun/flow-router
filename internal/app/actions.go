package app

import (
	"context"
	"errors"
	"time"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
	"flow-router/internal/views/auth"
)

// authActions 组装登录/注册卡的回调表（views/auth.Actions）。
func (a *App) authActions() auth.Actions {
	return auth.Actions{
		SubmitLogin:    a.Login,
		SubmitRegister: a.Register,
		SendCode:       a.SendRegisterCode,
		SwitchMode:     a.SwitchAuthMode,
	}
}

// SwitchAuthMode 切换登录/注册模式（清服务端错误与表单脏标记；保留用户名，
// 注册成功后的预填逻辑见 auth.State.ToLoginPrefilled）。Touched 随模式重置，
// 避免把上一模式的脏状态投射成新模式的整页红色校验错误。
func (a *App) SwitchAuthMode(mode auth.Mode) {
	if a.auth.Mode == mode {
		return
	}
	a.auth.Mode = mode
	a.auth.ServerError = ""
	a.auth.Notice = ""
	a.auth.Touched = false
	a.auth.CodeCooldownUntil = time.Time{}
}

// Login 登录动作（仅主线程更新 Submitting；后台执行 Auth.Login → Save →
// callBound 拉 Me）。发起时预留新 epoch，旧会话迟到结果无法覆盖新登录。
func (a *App) Login(identifier, password string) {
	if a.auth.Submitting {
		return
	}
	a.auth.Submitting = true
	a.auth.ServerError = ""
	epoch := a.beginSession()
	a.async(func() {
		loginCtx, cancelLogin := a.boundedContext(context.Background())
		tokens, err := a.gateway.Login(loginCtx, member.LoginInput{Identifier: identifier, Password: password})
		cancelLogin()
		if err != nil {
			// 新登录尚未 Save 就失败：终结预留身份并清掉上一账号的旧对，
			// 错误与匿名重置在同一 dispatcher 回调里生效。
			a.expireSessionError(epoch, "", ports.ErrorMessage(err))
			return
		}
		if tokens.Token == "" || tokens.RefreshToken == "" {
			a.expireSession(epoch, saveNotice)
			return
		}
		saveCtx, cancelSave := a.boundedContext(context.Background())
		err = a.persistSession(saveCtx, epoch, tokens)
		cancelSave()
		if err != nil {
			if !errors.Is(err, errSessionChanged) {
				a.expireSession(epoch, saveNotice)
			}
			return
		}
		snapshot := sessionSnapshot{epoch: epoch, tokens: tokens}
		var prof member.Profile
		merr := a.callBound(context.Background(), snapshot, func(c context.Context) error {
			p, e := a.gateway.Me(c)
			if e != nil {
				return e
			}
			prof = p
			return nil
		})
		a.publishIf(epoch, func() {
			a.auth.Submitting = false
			if merr != nil {
				// 刷新失败已切匿名并显示专用提示；其余首次 Me 错误内联展示。
				if !ports.IsUnauthenticated(merr) {
					a.auth.ServerError = ports.ErrorMessage(merr)
				}
				return
			}
			a.phase = PhaseAuthenticated
			a.profile = prof
			a.auth.Reset()
			a.router.Replace(RouteOverview)
			a.activeRoute = ""
			a.enterRoute(RouteOverview)
			a.ensureDefaultAPIKey(epoch)
		})
	})
}

// ensureDefaultAPIKey 登录成功后 best-effort 确保名下有 default 全分组 API Key：
// 仅主线程调用并防重入；后台步骤走 callBound，全程静默、不影响会话、不重试。
func (a *App) ensureDefaultAPIKey(epoch uint64) {
	if a.keyVault == nil || a.gateway == nil || a.ensureDefaultKeyRunning {
		return
	}
	a.ensureDefaultKeyRunning = true
	a.async(func() {
		created := a.runEnsureDefaultAPIKey(epoch)
		a.publishIf(epoch, func() {
			a.ensureDefaultKeyRunning = false
			if created {
				a.apiKeyPage.dirty = true
			}
		})
	})
}

func (a *App) runEnsureDefaultAPIKey(epoch uint64) bool {
	snapshot := sessionSnapshot{epoch: epoch}
	var keys []apikey.Key
	err := a.callBound(context.Background(), snapshot, func(ctx context.Context) error {
		var callErr error
		keys, callErr = a.gateway.List(ctx)
		return callErr
	})
	if err != nil || len(keys) > 0 {
		return false
	}
	var ids []string
	err = a.callBound(context.Background(), snapshot, func(ctx context.Context) error {
		models, callErr := a.gateway.Models(ctx)
		if callErr != nil {
			return callErr
		}
		for _, group := range catalog.FlattenGroups(models) {
			if group.PlatformGroupID != "" {
				ids = append(ids, group.PlatformGroupID)
			}
		}
		return nil
	})
	if err != nil || len(ids) == 0 {
		return false
	}
	var (
		key       apikey.Key
		plaintext string
	)
	err = a.callBound(context.Background(), snapshot, func(ctx context.Context) error {
		var callErr error
		key, plaintext, callErr = a.gateway.Create(ctx, apikey.CreateInput{
			Name:             "default",
			PlatformGroupIDs: ids,
		})
		return callErr
	})
	if err != nil {
		return false
	}
	a.saveKeySecret(epoch, key.KeyID, plaintext)
	return true
}

// saveKeySecret 在后台 goroutine 中 best-effort 写入保险库；epoch 过期或失败均静默。
func (a *App) saveKeySecret(epoch uint64, keyID, secret string) {
	if a.keyVault == nil || keyID == "" || secret == "" || !a.sessionCurrent(epoch) {
		return
	}
	ctx, cancel := a.boundedContext(context.Background())
	defer cancel()
	_ = a.keyVault.Put(ctx, keyID, secret)
}

// deleteKeySecret 在后台 goroutine 中 best-effort 删除保险库记录；epoch 过期或失败均静默。
func (a *App) deleteKeySecret(epoch uint64, keyID string) {
	if a.keyVault == nil || keyID == "" || !a.sessionCurrent(epoch) {
		return
	}
	ctx, cancel := a.boundedContext(context.Background())
	defer cancel()
	_ = a.keyVault.Delete(ctx, keyID)
}

// Register 注册动作：成功展示提示并切回登录模式（预填用户名），不自动登录。
func (a *App) Register(in member.RegisterInput) {
	if a.auth.Submitting {
		return
	}
	a.auth.Submitting = true
	a.auth.ServerError = ""
	epoch := a.currentEpoch()
	a.async(func() {
		ctx, cancel := a.boundedContext(context.Background())
		err := a.gateway.Register(ctx, in)
		cancel()
		a.publishIf(epoch, func() {
			a.auth.Submitting = false
			if err != nil {
				a.auth.ServerError = ports.ErrorMessage(err)
				return
			}
			a.auth.ToLoginPrefilled(in.UserName)
			a.auth.Notice = "注册成功，已赠送 5 体验积分（30 天）"
		})
	})
}

// SendRegisterCode 发送注册验证码：成功进入 60 秒重发冷却（由视图按
// c.Now 与冷却截止时刻渲染倒计时）；失败展示网关文案。
func (a *App) SendRegisterCode(email string) {
	if a.auth.SendingCode || a.auth.CooldownLeft(a.now()) > 0 {
		return
	}
	a.auth.SendingCode = true
	a.auth.ServerError = ""
	epoch := a.currentEpoch()
	a.async(func() {
		ctx, cancel := a.boundedContext(context.Background())
		err := a.gateway.SendRegisterCode(ctx, email)
		cancel()
		a.publishIf(epoch, func() {
			a.auth.SendingCode = false
			if err != nil {
				a.auth.ServerError = ports.ErrorMessage(err)
				return
			}
			a.auth.CodeCooldownUntil = a.now().Add(auth.Cooldown)
		})
	})
}

// Logout 登出动作：主线程立即切换匿名并清空 UI/页面状态，不等待远端或存储。
// 后台先串行清旧持久化对，再对发起时快照的旧刷新令牌做有界 best-effort
// Logout；durableEpoch 保证迟到清理不会清掉后来登录的新账号。
func (a *App) Logout() {
	tok, hasTokens, invalidated := a.takeSession()
	a.resetToAnonymous()
	if !invalidated {
		return
	}
	a.async(func() {
		clearCtx, cancelClear := a.boundedContext(context.Background())
		_ = a.clearDurable(clearCtx, tok.epoch)
		cancelClear()
		if !hasTokens || tok.tokens.RefreshToken == "" {
			return
		}
		logoutCtx, cancelLogout := a.boundedContext(context.Background())
		_ = a.gateway.Logout(logoutCtx, tok.tokens.RefreshToken)
		cancelLogout()
	})
}
