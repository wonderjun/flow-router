// Package auth 是登录/注册视图：整窗居中卡片，状态（State）由 app 层持有，
// 视图只做投影；副作用全部经 Actions 回调回到 app 层。
//
// 校验复用 member.ValidateLogin / member.ValidateRegister（领域层纯规则），
// 字段错误经 ui.Field(...).Error(...) 展示在输入框下方。
package auth

import (
	"strings"
	"time"

	"flow-router/internal/domain/member"

	"flow-router/internal/views/kit"
)

// Mode 登录/注册模式。
type Mode int

const (
	// ModeLogin 登录模式（零值）。
	ModeLogin Mode = iota
	// ModeRegister 注册模式。
	ModeRegister
)

// 发送验证码的重发冷却时长（与网关 60 秒冷却一致）。
const Cooldown = 60 * time.Second

// State 登录/注册卡的全部界面状态，由 app 层持有并只在主线程读写。
type State struct {
	// Mode 当前模式（登录/注册）。
	Mode Mode
	// Identifier 用户名（登录与注册共用，切换模式保留）。
	Identifier string
	// Email 注册邮箱。
	Email string
	// Code 注册验证码。
	Code string
	// Password 密码。
	Password string
	// Confirm 确认密码（仅注册模式）。
	Confirm string
	// Submitting 提交（登录/注册）进行中。
	Submitting bool
	// SendingCode 验证码发送进行中。
	SendingCode bool
	// ServerError 服务端错误的内联提示（空串 = 无）。
	ServerError string
	// Toast 成功提示（注册成功、密码已修改等，Toast 弹出）。
	Toast kit.ToastState
	// CodeCooldownUntil 验证码重发冷却截止时刻；零值 = 可发送。
	CodeCooldownUntil time.Time
	// Touched 用户编辑过任一字段（或尝试过提交）：为 false 时不展示
	// 字段级校验错误（首屏不红），为 true 后实时校验。
	Touched bool
}

// MarkTouched 标记用户已编辑表单（视图在任一输入框 Changed 时调用；
// 幂等）。提交类动作（登录/注册/发码）也走这里，提交后再展示全部错误。
func (st *State) MarkTouched() { st.Touched = true }

// Reset 清空全部状态（登录成功、登出、会话失效时调用）。
func (st *State) Reset() { *st = State{} }

// ToLoginPrefilled 切回登录模式并预填用户名（注册成功后调用）：
// 不自动登录，其余字段与提示一并清空。
func (st *State) ToLoginPrefilled(identifier string) {
	*st = State{Mode: ModeLogin, Identifier: strings.TrimSpace(identifier)}
}

// Validate 按当前模式校验表单，返回逐字段错误（空串 = 合法）。用户尚未
// 编辑过表单（Touched = false）时返回零值 —— 首屏不显示红色错误。
func (st *State) Validate() member.FieldErrors {
	if !st.Touched {
		return member.FieldErrors{}
	}
	if st.Mode == ModeLogin {
		return member.ValidateLogin(st.Identifier, st.Password)
	}
	return member.ValidateRegister(member.RegisterForm{
		Identifier: st.Identifier,
		Email:      st.Email,
		Code:       st.Code,
		Password:   st.Password,
		Confirm:    st.Confirm,
	})
}

// CooldownLeft 验证码重发冷却剩余时长；0 表示当前可发送。
func (st *State) CooldownLeft(now time.Time) time.Duration {
	if st.CodeCooldownUntil.IsZero() {
		return 0
	}
	left := st.CodeCooldownUntil.Sub(now)
	if left < 0 {
		return 0
	}
	return left
}

// Actions 视图回传 app 层的动作回调（全部在主线程被调用）。
type Actions struct {
	// SubmitLogin 提交登录（identifier 已 trim）。
	SubmitLogin func(identifier, password string)
	// SubmitRegister 提交注册（各字段已按语义 trim；密码取原文）。
	SubmitRegister func(in member.RegisterInput)
	// SendCode 发送注册验证码（email 已 trim）。
	SendCode func(email string)
	// SwitchMode 切换登录/注册模式。
	SwitchMode func(mode Mode)
}
