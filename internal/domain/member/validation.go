package member

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// 表单校验常量。来源口径：
//   - 必填与确认一致性规则来自登录注册卡（canRegister/canLogin 计算属性）；
//   - 密码最小 8 位来自登录卡（占位「至少 8 位密码」，严于网关 binding 的 min=6）；
//   - 各字段长度上界来自网关 RegisterRequest binding 的前置校验
//     （userName max=35、password max=72、email max=255），提前到客户端
//     拦截，避免提交后才被网关拒绝。长度按 rune 数计，与网关 validator
//     对字符串的 max 语义及 TS .length（BMP 字符）一致。
const (
	// MinIdentifierLength 用户名最小长度（trim 后）。
	MinIdentifierLength = 2
	// MaxIdentifierLength 用户名最大长度（网关 binding）。
	MaxIdentifierLength = 35
	// MinPasswordLength 注册密码最小长度（登录卡）。
	MinPasswordLength = 8
	// MaxPasswordLength 密码最大长度（网关 binding）。
	MaxPasswordLength = 72
	// MaxEmailLength 邮箱最大长度（网关 binding）。
	MaxEmailLength = 255
	// RegisterCodeLength 注册验证码长度（6 位数字）。
	RegisterCodeLength = 6
)

// emailPattern 邮箱格式校验（要求 TLD，与网关/登录卡正则一致，忽略大小写）。
var emailPattern = regexp.MustCompile(`(?i)^[a-z0-9._%+-]+@[a-z0-9-]+(\.[a-z0-9-]+)*\.[a-z]{2,}$`)

const (
	// MinChangePasswordLength 修改密码的最小长度（网关 binding）。
	MinChangePasswordLength = 6
)

// ChangePasswordErrors 修改密码逐字段校验错误；空串表示该字段合法。
type ChangePasswordErrors struct {
	OldPassword string
	NewPassword string
	Confirm     string
}

// OK 判断全部字段是否合法。
func (e ChangePasswordErrors) OK() bool { return e == ChangePasswordErrors{} }

// FieldErrors 逐字段校验错误；空串表示该字段合法。
type FieldErrors struct {
	Identifier string // 用户名
	Email      string // 邮箱
	Code       string // 验证码
	Password   string // 密码
	Confirm    string // 确认密码
}

// OK 判断全部字段是否合法。
func (e FieldErrors) OK() bool {
	return e == FieldErrors{}
}

// RegisterForm 注册表单原文（未 trim；校验内部按各字段语义处理空白）。
type RegisterForm struct {
	Identifier string
	Email      string
	Code       string
	Password   string
	Confirm    string
}

// ValidEmail 判断邮箱格式是否有效（先 trim 再匹配；超长一律无效）。
func ValidEmail(email string) bool {
	email = strings.TrimSpace(email)
	if utf8.RuneCountInString(email) > MaxEmailLength {
		return false
	}
	return emailPattern.MatchString(email)
}

// ValidRegisterCode 判断注册验证码是否为 6 位数字。
func ValidRegisterCode(code string) bool {
	if len(code) != RegisterCodeLength {
		return false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ValidateRegister 校验注册表单，返回逐字段错误文案（空串 = 合法）。
//
// 规则来源见常量块注释：用户名必填与确认一致性来自登录注册卡，长度上界
// 是网关 binding 的前置校验，密码最小 8 位来自登录卡。Email/Code/Identifier
// 按 trim 后的值校验，Password/Confirm 取原文比对（长度按 rune 数）。
func ValidateRegister(f RegisterForm) FieldErrors {
	var errs FieldErrors
	identifier := strings.TrimSpace(f.Identifier)
	switch {
	case identifier == "":
		errs.Identifier = "请输入用户名"
	case utf8.RuneCountInString(identifier) < MinIdentifierLength:
		errs.Identifier = fmt.Sprintf("用户名至少 %d 个字符", MinIdentifierLength)
	case utf8.RuneCountInString(identifier) > MaxIdentifierLength:
		errs.Identifier = fmt.Sprintf("用户名最多 %d 个字符", MaxIdentifierLength)
	}
	if utf8.RuneCountInString(strings.TrimSpace(f.Email)) > MaxEmailLength {
		errs.Email = fmt.Sprintf("邮箱最多 %d 个字符", MaxEmailLength)
	} else if !ValidEmail(f.Email) {
		errs.Email = "邮箱格式不正确"
	}
	if !ValidRegisterCode(strings.TrimSpace(f.Code)) {
		errs.Code = fmt.Sprintf("验证码为 %d 位数字", RegisterCodeLength)
	}
	switch {
	case utf8.RuneCountInString(f.Password) < MinPasswordLength:
		errs.Password = fmt.Sprintf("密码至少 %d 位", MinPasswordLength)
	case utf8.RuneCountInString(f.Password) > MaxPasswordLength:
		errs.Password = fmt.Sprintf("密码最多 %d 位", MaxPasswordLength)
	}
	if f.Confirm != f.Password {
		errs.Confirm = "两次输入的密码不一致"
	}
	return errs
}

// ValidateChangePassword 校验修改密码表单。密码保留原文、不 trim：旧/新密码
// 按网关口径校验 6–72 个字符；新密码还受真实 bcrypt 的 72 UTF-8 字节上限约束。
func ValidateChangePassword(oldPassword, newPassword, confirm string) ChangePasswordErrors {
	var errs ChangePasswordErrors
	oldLen := utf8.RuneCountInString(oldPassword)
	switch {
	case oldLen < MinChangePasswordLength:
		errs.OldPassword = fmt.Sprintf("旧密码至少 %d 位", MinChangePasswordLength)
	case oldLen > MaxPasswordLength:
		errs.OldPassword = fmt.Sprintf("旧密码最多 %d 位", MaxPasswordLength)
	}
	newLen := utf8.RuneCountInString(newPassword)
	switch {
	case newLen < MinChangePasswordLength:
		errs.NewPassword = fmt.Sprintf("新密码至少 %d 位", MinChangePasswordLength)
	case newLen > MaxPasswordLength:
		errs.NewPassword = fmt.Sprintf("新密码最多 %d 位", MaxPasswordLength)
	case len(newPassword) > MaxPasswordLength:
		errs.NewPassword = fmt.Sprintf("新密码最多 %d 个 UTF-8 字节", MaxPasswordLength)
	case newPassword != "" && newPassword == oldPassword:
		errs.NewPassword = "新密码不能与旧密码相同"
	}
	if confirm != newPassword {
		errs.Confirm = "两次输入的新密码不一致"
	}
	return errs
}

// ValidateLogin 校验登录表单：用户名 trim 后非空、密码非空
// （长度校验交给网关，登录卡不做前置拦截）。
func ValidateLogin(identifier, password string) FieldErrors {
	var errs FieldErrors
	if strings.TrimSpace(identifier) == "" {
		errs.Identifier = "请输入用户名"
	}
	if password == "" {
		errs.Password = "请输入密码"
	}
	return errs
}
