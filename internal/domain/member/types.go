// Package member 是会员域：用户档案、订阅、entitlement 权益判定与
// 注册/登录表单校验等纯业务规则。
//
// 类型镜像 flow-gateway 的对外 DTO（JSON tag 保持 camelCase 同名字段），
// 作为各层的公共语言；本包只依赖标准库。
package member

import "time"

// 档位权益功能键（与网关契约一致；新体系仅生图与加油包两个档位权益键）。
const (
	FeatureImageGen     = "image_gen"     // AI 生图能力（付费档权益：Lite 起）
	FeaturePackPurchase = "pack_purchase" // 可购积分加油包（付费档权益：Lite 起）
)

// 配额键（与网关契约一致；新体系仅 rpm 计量上限）。
const (
	LimitRPM = "rpm" // 每分钟请求数
)

// Entitlement 当前用户档位权益矩阵（镜像 gateway billing.EntitlementInfo）。
// 功能可用性以此为准；积分余额仅承担官方云服务计量职责。
type Entitlement struct {
	// PlanCode 档位编码；无订阅为 free。
	PlanCode string `json:"planCode"`
	// IsTrial 体验期：有效订阅挂在 free 档。
	IsTrial bool `json:"isTrial"`
	// ExpireAt 订阅到期，RFC3339 含时区（供机器判定）；无订阅为空。
	// 展示口径的订阅时间走 Subscription（无时区文本）。
	ExpireAt string `json:"expireAt"`
	// Features 功能开关，未声明键按 false（保守）。
	Features map[string]bool `json:"features"`
	// Limits 配额上限，三态：>0 上限值 / 0·缺省拒绝 / <0 不限。
	Limits map[string]int64 `json:"limits"`
}

// Subscription 当前订阅简要信息（镜像 gateway SubscriptionBrief）。
// StartAt/ExpireAt 为已格式化为 "2006-01-02 15:04:05" 的展示文本，
// 无时区、仅供展示；机器判定一律用 Entitlement.ExpireAt（RFC3339）。
type Subscription struct {
	SubID    string `json:"subId"`
	PlanID   string `json:"planId"`
	PlanCode string `json:"planCode"`
	PlanName string `json:"planName"`
	StartAt  string `json:"startAt"`
	ExpireAt string `json:"expireAt"`
}

// Profile 当前登录用户信息（镜像 gateway MeResponse）。
type Profile struct {
	UserID       string        `json:"userId"`
	UserName     string        `json:"userName"`
	Email        string        `json:"email"`
	Avatar       *string       `json:"avatar"`
	UserType     string        `json:"userType"`
	Status       string        `json:"status"`
	RegisterTime time.Time     `json:"registerTime"`
	Subscription *Subscription `json:"subscription"` // nil 表示当前无订阅
}

// LoginInput 登录入参（Identifier 即网关 LoginRequest.UserName）。
type LoginInput struct {
	Identifier string // 用户登录名
	Password   string // 登录密码
}

// RegisterInput 注册入参（注册成功不自动登录，需另行 Login）。
type RegisterInput struct {
	UserName string // 用户名
	Email    string // 接收注册验证码的邮箱
	Password string // 登录密码
	Code     string // 邮箱验证码（6 位数字）
}

// ChangePasswordInput 修改密码入参。
type ChangePasswordInput struct {
	OldPassword string
	NewPassword string
}

// EntitlementInput 会员能力判定所需的会话摘要。
type EntitlementInput struct {
	// IsAuthenticated 是否已登录。
	IsAuthenticated bool
	// Balance 积分余额展示文本（十进制字符串，如 "100"、"0.5"）。
	Balance string
	// Entitlement 最近一次网关响应返回的权益矩阵快照；nil = 尚未获取，
	// 按保守免费态判定。网关不可达属传输层问题，由 ports.KindUnavailable
	// 表达，不进入本判定。
	Entitlement *Entitlement
}
