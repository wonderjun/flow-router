package fake

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

// Login 校验凭据并颁发令牌对（POST /api/v1/auth/login）。
// 密码错误是业务错误（KindBusiness），不属于未登录类。
func (g *Gateway) Login(_ context.Context, in member.LoginInput) (ports.Tokens, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	acc, ok := g.accounts[strings.TrimSpace(in.Identifier)]
	if !ok || acc.password != in.Password {
		return ports.Tokens{}, errBusiness(codeCredentialMismatch, "用户名或密码错误")
	}
	return g.issueTokensLocked(acc.userName), nil
}

// issueTokensLocked 颁发新的令牌对并登记映射（轮换/登出的吊销语义见
// Refresh/Logout）。须持锁调用。
func (g *Gateway) issueTokensLocked(user string) ports.Tokens {
	access := "at-" + randToken(g.rng, 32)
	refresh := "rt-" + randToken(g.rng, 48)
	g.access[access] = user
	g.refresh[refresh] = &refreshRow{user: user}
	return ports.Tokens{Token: access, RefreshToken: refresh}
}

// 刷新令牌吊销原因（对齐 gateway refresh_tokens.revocation_reason 的客户端
// 可触发路径）。
const (
	revokeReasonLogout   = "logout"   // 登出：重放仅幂等拒绝，不牵连其他设备
	revokeReasonRotate   = "rotate"   // 轮换：复用判泄露，收掉该用户全部会话
	revokeReasonPassword = "password" // 改密：同账号全部 access/refresh 失效
)

// Refresh 刷新令牌（POST /api/v1/auth/refresh）：轮换返回新令牌对并按
// rotate 原因吊销旧刷新令牌。复用已吊销令牌按原因分流（对齐 gateway
// auth.Service.Refresh）：logout 重放 → 幂等拒绝（不收会话）；
// rotate 复用 → 判泄露，收掉该用户全部刷新令牌与访问令牌。
func (g *Gateway) Refresh(_ context.Context, refreshToken string) (ports.Tokens, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	row, ok := g.refresh[refreshToken]
	if !ok {
		return ports.Tokens{}, ports.NewUnauthenticatedError(codeTokenInvalid, "刷新令牌无效", "")
	}
	if row.revoked {
		if row.reason == revokeReasonRotate {
			g.revokeUserSessionsLocked(row.user)
		}
		return ports.Tokens{}, ports.NewUnauthenticatedError(codeTokenInvalid, "刷新令牌已失效", "")
	}
	row.revoked = true
	row.reason = revokeReasonRotate
	return g.issueTokensLocked(row.user), nil
}

// Logout 登出并按 logout 原因吊销刷新令牌（POST /api/v1/auth/logout）。
// 之后携带该令牌的重放仅幂等拒绝，不触发会话收缴。
func (g *Gateway) Logout(_ context.Context, refreshToken string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if row, ok := g.refresh[refreshToken]; ok {
		row.revoked = true
		row.reason = revokeReasonLogout
	}
	return nil
}

// revokeUserSessionsLocked 吊销该用户全部刷新令牌并清空其访问令牌
// （对齐 gateway ResetUserSessions）。须持锁调用。
func (g *Gateway) revokeUserSessionsLocked(user string, reason ...string) {
	revokeReason := revokeReasonRotate
	if len(reason) > 0 {
		revokeReason = reason[0]
	}
	for _, row := range g.refresh {
		if row.user == user {
			row.revoked = true
			if row.reason == "" {
				row.reason = revokeReason
			}
		}
	}
	// g.access 是 accessToken → userName，遍历时键为令牌、值为归属用户。
	for accessToken, owner := range g.access {
		if owner == user {
			delete(g.access, accessToken)
		}
	}
}

// SendRegisterCode 发送注册邮箱验证码（POST /api/v1/auth/register/send-code）。
// 接受任意合法邮箱；同邮箱 60 秒冷却，冷却内重发为业务错误。
func (g *Gateway) SendRegisterCode(_ context.Context, email string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" || !strings.Contains(normalized, "@") {
		return errBusiness(codeParamInvalid, "邮箱格式不正确")
	}
	now := g.currentTime()
	if last, ok := g.sendCodeAt[normalized]; ok && now.Sub(last) < time.Minute {
		return errBusiness(codeSendCooldown, "发送过于频繁，请 60 秒后再试")
	}
	g.sendCodeAt[normalized] = now
	return nil
}

// Register 注册（POST /api/v1/auth/register）：创建普通用户并履约体验
// （对齐 gateway GrantRegisterTrial：free 档 30 天订阅 + 5 积分随订阅到期），
// 不自动登录；任意 6 位数字验证码均接受（演示实现约定）。
func (g *Gateway) Register(_ context.Context, in member.RegisterInput) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	name := strings.TrimSpace(in.UserName)
	email := strings.ToLower(strings.TrimSpace(in.Email))
	switch {
	case len(name) < 2 || len(name) > 35:
		return errBusiness(codeParamInvalid, "用户名需 2-35 个字符")
	case email == "" || !strings.Contains(email, "@"):
		return errBusiness(codeParamInvalid, "邮箱格式不正确")
	case len(in.Password) < 6 || len(in.Password) > 72:
		return errBusiness(codeParamInvalid, "密码长度需在 6-72 之间")
	case !validRegisterCode(in.Code):
		return errBusiness(codeParamInvalid, "验证码为 6 位数字")
	}
	if _, exists := g.accounts[name]; exists {
		return errBusiness(codeParamInvalid, "用户名已存在")
	}

	now := g.currentTime()
	acc := g.seedTrialAccountAt(name, email, in.Password, now)
	g.accounts[name] = acc
	return nil
}

// seedTrialAccountAt 以注册时刻为锚创建全新体验账号：订阅与赠送积分
// 锚定注册时刻（free 档 30 天 + 5 积分随订阅到期，对齐 gateway
// GrantRegisterTrial），与 trial 演示账号的时间相对布局无关。
//
// 新注册账号是空账号：不播种密钥与用量记录（只有体验订阅 + 5 积分批次）；
// 演示账号 demo/trial 的数据不受影响。
func (g *Gateway) seedTrialAccountAt(name, email, password string, now time.Time) *account {
	acc := g.seedTrialAccount(now)
	acc.userName = name
	acc.email = email
	acc.password = password
	acc.userID = g.nextID("usr")
	acc.registerTime = now
	// 订阅从注册时刻起算 30 天（体验非计费周期，不走月锚点）。
	acc.subscription.subID = g.nextID("sub")
	acc.subscription.startAt = now
	acc.subscription.expireAt = now.AddDate(0, 0, 30)
	acc.grants[0].GrantID = g.nextID("grant")
	acc.grants[0].GrantedAt = now
	expireAt := acc.subscription.expireAt
	acc.grants[0].ExpireAt = &expireAt
	// seedTrialAccount 会先播种演示密钥并推进 seqKey；新账号必须归零，
	// 否则清空 keys 后首把密钥仍会从 key-7 开始。
	acc.seqKey = 0
	acc.keys = nil
	acc.usage = nil
	return acc
}

// validRegisterCode 6 位数字验证码。
func validRegisterCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Me 当前用户信息（GET /api/v1/auth/me），含当前订阅。
func (g *Gateway) Me(ctx context.Context) (member.Profile, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	acc, err := g.userLocked(ctx)
	if err != nil {
		return member.Profile{}, err
	}
	profile := member.Profile{
		UserID:       acc.userID,
		UserName:     acc.userName,
		Email:        acc.email,
		UserType:     "user",
		Status:       "active",
		RegisterTime: acc.registerTime,
		Subscription: subscriptionBriefOf(acc.subscription),
	}
	return profile, nil
}

// ChangePassword 修改密码（POST /api/v1/user/change-password）。成功与真实网关
// 一致：同事务更新密码并吊销该用户全部 access/refresh，其他账号会话不受影响。
func (g *Gateway) ChangePassword(ctx context.Context, in member.ChangePasswordInput) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	acc, err := g.userLocked(ctx)
	if err != nil {
		return err
	}
	if in.OldPassword != acc.password {
		return errBusiness(codeCredentialMismatch, "旧密码不正确")
	}
	newLen := utf8.RuneCountInString(in.NewPassword)
	if in.NewPassword == in.OldPassword {
		return errBusiness(codeParamInvalid, "新密码不能与旧密码相同")
	}
	if newLen < member.MinChangePasswordLength || newLen > member.MaxPasswordLength || len(in.NewPassword) > member.MaxPasswordLength {
		return errBusiness(codeParamInvalid, "新密码需为 6-72 位，且最多 72 个 UTF-8 字节")
	}
	acc.password = in.NewPassword
	g.revokeUserSessionsLocked(acc.userName, revokeReasonPassword)
	return nil
}

// randToken 生成 n 位随机字母数字串（演示用不透明令牌）。
func randToken(rng rngSource, n int) string {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	out := make([]byte, n)
	for i := range out {
		out[i] = charset[rng.IntN(len(charset))]
	}
	return string(out)
}
