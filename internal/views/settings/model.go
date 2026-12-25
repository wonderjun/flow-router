package settings

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
	"flow-router/internal/views/kit"
)

// PasswordState 是修改密码弹窗的草稿、主线程 pending 与滚动身份。
type PasswordState struct {
	Open        bool
	Touched     bool
	OldPassword string
	NewPassword string
	Confirm     string
	Pending     bool
	ServerError string
	Scroll      ui.ScrollState
}

// ProfileState 由 App 持有，并在登出/会话失效时整体重置。
type ProfileState struct {
	Password PasswordState
}

// ProfileModel 是个人信息的只读展示投影。
type ProfileModel struct {
	Profile          member.Profile
	RegisteredAt     string
	MemberName       string
	MemberDetail     string
	PasswordInFlight bool
}

// ProjectProfile 将档案与注入时钟投影为本地时区展示；空值不编造资料。
func ProjectProfile(profile member.Profile, now time.Time) ProfileModel {
	model := ProfileModel{Profile: profile, RegisteredAt: "--", MemberName: "暂无会员信息", MemberDetail: "暂无订阅资料"}
	if !profile.RegisterTime.IsZero() {
		model.RegisteredAt = profile.RegisterTime.In(now.Location()).Format("2006-01-02 15:04:05 MST")
	}
	if profile.Subscription == nil {
		model.MemberName, model.MemberDetail = "免费用户", "当前无订阅信息"
		return model
	}
	sub := profile.Subscription
	if sub.PlanCode == member.PlanCodeFree {
		model.MemberName = "体验会员"
		model.MemberDetail = "free 为试用档，不是支付方案"
		if expiry := member.ResolveMemberExpiry(sub.ExpireAt, now, now.Location()); expiry.Label != "--" {
			model.MemberDetail += " · 到期 " + expiry.Label
		}
		return model
	}
	model.MemberName = sub.PlanName
	if model.MemberName == "" {
		model.MemberName = sub.PlanCode
	}
	if model.MemberName == "" {
		model.MemberName = "暂无会员信息"
		model.MemberDetail = "订阅资料不完整"
		return model
	}
	expiry := member.ResolveMemberExpiry(sub.ExpireAt, now, now.Location())
	if expiry.Label == "--" {
		model.MemberDetail = "到期时间暂无"
	} else {
		model.MemberDetail = "到期 " + expiry.Label
	}
	return model
}

// ProfileActions 是主线程动作回调。
type ProfileActions struct {
	OpenPassword   func()
	ClosePassword  func()
	ChangeDraft    func()
	SubmitPassword func()
}

// SubscriptionState 保存页内滚动身份与本地支付提示。
type SubscriptionState struct {
	Scroll ui.ScrollState
	// Toast 支付结果、支付业务错误、「收银台链接已复制」等一次性提示（Toast 弹出）。
	Toast kit.ToastState
	// RechargeAmount 自定义金额充值的输入草稿（元）；发起成功后清空。
	RechargeAmount string
	// RechargeAmountError 草稿解析失败的校验文案；非空时展示在输入下方。
	RechargeAmountError string
}

// SubscriptionModel 是四个独立加载叶与支付面板的只读合并投影。
type SubscriptionModel struct {
	Balance      billing.Balance
	Credits      billing.CreditSummary
	Plans        []billing.Plan
	Packs        []billing.Pack
	Loading      bool
	HasData      bool
	BalanceReady bool
	CreditsReady bool
	PlansReady   bool
	PacksReady   bool
	Err          error
	// PlansErr / PacksErr 是方案、加油包（含余额充值）目录各自的错误：两者独立
	// 渲染、独立重试，Err 只承载余额/周期积分这类会员区前提的错误。
	PlansErr error
	PacksErr error
	Payment  *PaymentModel
}

// PaymentModel 支付面板投影：商品、金额、收银台链接、状态文案与轮询标记。
// Pending 表示创建订单与发起支付进行中（面板尚未就绪）；Status 终态优先于
// 过期（见 billing.PaymentTerminal）。金额单位分。
// ClockOffset 为服务器时钟减本地时钟（app 按 checkout.serverTime 校时），
// 面板倒计时须基于 now+ClockOffset —— 过期时刻是服务器时钟口径。
type PaymentModel struct {
	Pending     bool
	TargetName  string
	AmountCents int64
	OrderID     string
	PayURL      string
	QrcodeURL   string
	PayExpireAt time.Time
	Status      string
	Polling     bool
	Err         string
	ClockOffset time.Duration
}

// SubscriptionActions 是主线程动作回调；Pay 以支付标的为参数发起真实支付
// （创建订单 → 收银台 → 轮询到账），Copy/Open/Close 操作当前面板。
// SubmitRecharge 提交自定义金额充值草稿（解析校验在 app 层完成）。
type SubscriptionActions struct {
	Refresh        func()
	Retry          func()
	Pay            func(target billing.PaymentTarget)
	SubmitRecharge func()
	CopyPayURL     func()
	OpenPayURL     func()
	ClosePayment   func()
}

// SubscriptionContent 复用 domain 纯函数解析后的页面内容。
type SubscriptionContent struct {
	Input           member.EntitlementInput
	Plans           []billing.SubscriptionPlan
	Packs           []billing.SubscriptionPack
	MemberName      string
	MemberDetail    string
	ExpiryLabel     string
	Tone            kit.Tone
	Trial           member.TrialPhase
	HasSubscription bool
}

// ProjectSubscription 在余额与周期积分就绪时展示（方案/加油包目录各自独立渲染，可缺席）；
// 权限来自 Balance entitlement，
// 周期额度只取 Credits.TotalCredits/UsedCredits，绝不使用累计发放字段。
func ProjectSubscription(model SubscriptionModel, now time.Time) SubscriptionContent {
	content := SubscriptionContent{Tone: kit.ToneNormal}
	if !model.BalanceReady {
		return content
	}
	ent := model.Balance.Entitlement
	content.Input = member.EntitlementInput{IsAuthenticated: true, Entitlement: &ent, Balance: model.Balance.Balance}
	content.Plans = billing.ResolveSubscriptionPlans(model.Plans, &ent, now)
	content.Packs = billing.ResolveSubscriptionPacks(model.Packs, content.Input)
	content.Trial = member.TrialState(content.Input, now)
	// HasSubscription 判定订单类型（升级 vs 新购）：只认生效中的付费订阅——
	// 目录下架的档位同样算（用户升级后下单走 upgrade 而不是 new）；体验 free 档、
	// 无订阅与已到期的付费档都不算（到期用户各档走新购重新订阅）。
	content.HasSubscription = member.HasActivePaidSubscription(&ent, now)
	expires := ent.ExpireAt
	if expires == "" && model.Balance.Subscription != nil {
		expires = model.Balance.Subscription.ExpireAt
	}
	content.ExpiryLabel = localExpiry(expires, now.Location())
	expiry := member.ResolveMemberExpiry(expires, now, now.Location())
	content.Tone = expiryKitTone(expiry.Tone)
	switch content.Trial {
	case member.TrialActive:
		content.MemberName = "体验会员"
		content.MemberDetail = "体验剩余 " + strconv.Itoa(member.TrialDaysLeft(content.Input, now)) + " 天"
		if content.ExpiryLabel != "" {
			content.MemberDetail += " · 到期 " + content.ExpiryLabel
		}
		content.Tone = kit.ToneInfo
	case member.TrialExpired:
		content.MemberName = "体验已到期"
		content.MemberDetail = "free 为试用档，不是支付方案"
		if content.ExpiryLabel != "" {
			content.MemberDetail += " · 到期 " + content.ExpiryLabel
		}
		content.Tone = kit.ToneDanger
	case member.TrialNone:
		content.MemberName = memberPlanName(ent.PlanCode, model.Balance.Subscription, model.Plans)
		switch {
		case ent.PlanCode == member.PlanCodeFree || ent.PlanCode == "":
			content.MemberName, content.MemberDetail = "免费用户", "当前无有效订阅"
		case !content.HasSubscription:
			// 付费档已到期：网关保留档位身份但权益清空，各档按新购重新订阅。
			content.MemberName += "（已到期）"
			content.MemberDetail = "订阅已到期，可重新订阅"
			if content.ExpiryLabel != "" {
				content.MemberDetail += " · 到期 " + content.ExpiryLabel
			}
		case expiry.Label == "--":
			content.MemberDetail = "到期时间暂无"
		default:
			content.MemberDetail = "到期 " + expiry.Label
			if content.ExpiryLabel != "" {
				content.MemberDetail += " · " + content.ExpiryLabel
			}
		}
	}
	return content
}

func memberPlanName(code string, sub *member.Subscription, plans []billing.Plan) string {
	if sub != nil && strings.TrimSpace(sub.PlanName) != "" {
		return sub.PlanName
	}
	for _, plan := range plans {
		if plan.PlanCode == code && strings.TrimSpace(plan.PlanName) != "" {
			return plan.PlanName
		}
	}
	return strings.ToUpper(code)
}

func localExpiry(raw string, loc *time.Location) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.In(loc).Format("2006-01-02 15:04")
	}
	return raw
}

func expiryKitTone(tone member.ExpiryTone) kit.Tone {
	switch tone {
	case member.ExpiryWarning:
		return kit.ToneWarning
	case member.ExpiryDanger:
		return kit.ToneDanger
	default:
		return kit.ToneNormal
	}
}
