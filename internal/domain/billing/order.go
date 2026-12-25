package billing

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

// 订单类型常量（与 flow-gateway billing order 契约一致）。
const (
	OrderTypeNew      = 1 // 新购订阅
	OrderTypeRenew    = 2 // 续费订阅
	OrderTypeUpgrade  = 3 // 升级订阅
	OrderTypePack     = 4 // 加油包
	OrderTypeRecharge = 5 // 余额充值
)

// 支付状态常量（网关 payStatus）。
const (
	PayStatusPending = "pending"
	PayStatusPaid    = "paid"
	PayStatusFailed  = "failed"
)

// ChannelStatusClosed 渠道状态：订单已关闭（渠道侧不可再支付）。
const ChannelStatusClosed = 4

// 余额充值自定义金额的上下限（分）：¥10 – ¥10,000 整数元。网关 3037 业务错误
// 「充值金额非法，最低 10 元」覆盖越界/非整百金额；本地解析先行拒绝，不经网络。
const (
	RechargeMinAmountCents = 1000
	RechargeMaxAmountCents = 1_000_000
)

// CreateOrderInput 创建订单请求（POST /api/v1/billing/order）。
// 订阅类（1/2/3）只传 PlanID；加油包（4）与余额充值（5）只传 PackID。
// 余额充值（5）传 AmountCents > 0 时为自定义金额订单：PackID 可不传，
// 积分由网关按最低价在售充值 SKU 费率换算；AmountCents == 0 走 PackID 路径。
type CreateOrderInput struct {
	OrderType   int    `json:"orderType"`
	PlanID      string `json:"planId,omitempty"`
	PackID      string `json:"packId,omitempty"`
	AmountCents int64  `json:"amountCents,omitempty"`
}

// Order 订单投影（GET /api/v1/billing/order/{orderId}）。
type Order struct {
	OrderID       string     `json:"orderId"`
	OrderType     int        `json:"orderType"`
	PlanID        string     `json:"planId,omitempty"`
	PackID        string     `json:"packId,omitempty"`
	AmountCents   int64      `json:"amountCents"` // 实付金额（分）= 商品价 + 手续费
	FeeCents      int64      `json:"feeCents"`    // 支付手续费（分），0 = 不加收
	PayStatus     string     `json:"payStatus"`
	PayChannel    string     `json:"payChannel"`
	ChannelStatus *int       `json:"channelStatus"`
	PayURL        string     `json:"payUrl,omitempty"`
	PayQrcodeURL  string     `json:"payQrcodeUrl,omitempty"`
	PayExpireAt   time.Time  `json:"payExpireAt,omitempty"`
	PaidAt        *time.Time `json:"paidAt,omitempty"`
	CreatedAt     time.Time  `json:"createdAt"`
}

// PaymentCheckout 发起支付响应（POST /api/v1/billing/order/{orderId}/pay）。
// ServerTime 为网关 Unix 秒时钟，供调用方对齐支付过期倒计时。
type PaymentCheckout struct {
	OrderID      string    `json:"orderId"`
	OrderType    int       `json:"orderType"`
	AmountCents  int64     `json:"amountCents"` // 实付金额（分）= 商品价 + 手续费
	FeeCents     int64     `json:"feeCents"`    // 支付手续费（分），0 = 不加收
	PayURL       string    `json:"payUrl"`
	PayQrcodeURL string    `json:"payQrcodeUrl"`
	PayExpireAt  time.Time `json:"payExpireAt"`
	ServerTime   int64     `json:"serverTime"`
}

// PaymentTargetKind 支付标的类别。
type PaymentTargetKind string

const (
	// PaymentTargetPlan 订阅档位（新购/升级/续费由 ResolvePlanOrderType 决定）。
	PaymentTargetPlan PaymentTargetKind = "plan"
	// PaymentTargetPack 积分加油包（需 pack_purchase 权益）。
	PaymentTargetPack PaymentTargetKind = "pack"
	// PaymentTargetRecharge 余额充值（任何登录用户可买）。
	PaymentTargetRecharge PaymentTargetKind = "recharge"
)

// PaymentTarget 一次支付发起的标的：商品、金额与订单类型的单点决议。
type PaymentTarget struct {
	Kind        PaymentTargetKind
	ID          string
	Name        string
	AmountCents int64
	OrderType   int
}

// ResolvePlanOrderType 决议档位卡的订单类型：当前档与低档不可支付；
// 已有付费订阅时更高档为升级（3），否则为新购（1）。续费（2）暂不由
// 档位卡触发，保留给到期续费入口。
func ResolvePlanOrderType(state PlanState, hasSubscription bool) (int, bool) {
	if state == PlanStateCurrent || state == PlanStateLower {
		return 0, false
	}
	if hasSubscription {
		return OrderTypeUpgrade, true
	}
	return OrderTypeNew, true
}

// ResolvePlanPaymentTarget 决议档位卡的支付标的；不可支付或非目录档位返回 false。
func ResolvePlanPaymentTarget(plan SubscriptionPlan, plans []Plan, hasSubscription bool) (PaymentTarget, bool) {
	orderType, ok := ResolvePlanOrderType(plan.State, hasSubscription)
	if !ok || !plan.Payable {
		return PaymentTarget{}, false
	}
	for _, remote := range plans {
		if remote.PlanID == plan.PlanID && strings.TrimSpace(remote.PlanID) != "" {
			return PaymentTarget{
				Kind:        PaymentTargetPlan,
				ID:          remote.PlanID,
				Name:        plan.Name,
				AmountCents: remote.PriceCents,
				OrderType:   orderType,
			}, true
		}
	}
	return PaymentTarget{}, false
}

// ResolvePackPaymentTarget 决议积分条目的支付标的：kind=recharge 为余额充值（5），
// 其余（含缺省 kind）为加油包（4）；不可购买或目录中找不到该条目返回 false。
func ResolvePackPaymentTarget(pack SubscriptionPack, packs []Pack) (PaymentTarget, bool) {
	if !pack.Purchasable || strings.TrimSpace(pack.PackID) == "" {
		return PaymentTarget{}, false
	}
	for _, remote := range packs {
		if remote.PackID == pack.PackID {
			target := PaymentTarget{
				Kind:        PaymentTargetPack,
				ID:          remote.PackID,
				Name:        pack.Name,
				AmountCents: remote.PriceCents,
				OrderType:   OrderTypePack,
			}
			if EffectivePackKind(remote.Kind) == PackKindRecharge {
				target.Kind = PaymentTargetRecharge
				target.OrderType = OrderTypeRecharge
			}
			return target, true
		}
	}
	return PaymentTarget{}, false
}

// PaymentTerminal 判定订单是否到达终态（不可再等待到账）并返回展示文案。
// 终态优先于过期：已支付/已失败/已关闭的订单不再因时间推移变为过期。
// now 由调用方注入，保持纯函数可测；轮询停止条件与面板文案共用本判定。
func PaymentTerminal(order Order, now time.Time) (string, bool) {
	switch order.PayStatus {
	case PayStatusPaid:
		return "支付成功", true
	case PayStatusFailed:
		return "支付失败", true
	}
	if order.ChannelStatus != nil && *order.ChannelStatus == ChannelStatusClosed {
		return "订单已关闭", true
	}
	if !order.PayExpireAt.IsZero() && !order.PayExpireAt.After(now) {
		return "订单已过期", true
	}
	return "等待支付", false
}

// PaymentStatusText 订单支付状态的中文展示文案（PaymentTerminal 的文案投影）。
func PaymentStatusText(order Order, now time.Time) string {
	text, _ := PaymentTerminal(order, now)
	return text
}

// PackKindPack 普通积分加油包；PackKindRecharge 余额充值条目。
// 契约里 packs 条目带 kind，缺省视为 pack。
const (
	PackKindPack     = "pack"
	PackKindRecharge = "recharge"
)

// EffectiveKind 归一化积分包类别：缺省/未知按普通加油包处理。
func EffectivePackKind(kind string) string {
	if strings.TrimSpace(kind) == PackKindRecharge {
		return PackKindRecharge
	}
	return PackKindPack
}

// 余额充值金额输入错误文案（ParseRechargeAmountYuan 的三种失败）。
const (
	ErrRechargeAmountInvalidText = "请输入整数元充值金额"
	ErrRechargeAmountTooLow      = "充值金额最低 10 元"
	ErrRechargeAmountTooHigh     = "充值金额最高 10000 元"
)

// ParseRechargeAmountYuan 解析用户输入的人民币金额（整数元）为分：去空白后
// 要求纯十进制整数（"10"、"010" 合法；小数/符号/科学计数法/空输入/非数字
// 一律拒绝），并在 [RechargeMinAmountCents, RechargeMaxAmountCents] 范围内。
// 空输入与非法数字返回「请输入整数元充值金额」，越界返回对应的最低/最高文案。
// 整数位超过 6 位的输入必越界，按最高上限拒绝（不进入大数解析）。
func ParseRechargeAmountYuan(text string) (int64, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || !allDigits(trimmed) {
		return 0, errors.New(ErrRechargeAmountInvalidText)
	}
	// 归一前导零再按位数拒绝越界（"010" → 10 元合法；"0000000010" 同为 10 元）。
	trimmed = strings.TrimLeft(trimmed, "0")
	if trimmed == "" {
		trimmed = "0"
	}
	if len(trimmed) > 6 {
		return 0, errors.New(ErrRechargeAmountTooHigh)
	}
	yuan, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return 0, errors.New(ErrRechargeAmountInvalidText)
	}
	cents := yuan * 100
	if cents < RechargeMinAmountCents {
		return 0, errors.New(ErrRechargeAmountTooLow)
	}
	if cents > RechargeMaxAmountCents {
		return 0, errors.New(ErrRechargeAmountTooHigh)
	}
	return cents, nil
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// RechargeCreditsPreview 按费率条目换算 cents 对应的积分预览文本
// （保留最多两位小数，仅展示用；实际到账以订单结算为准）。
// ratePriceCents <= 0、rateCredits 不可解析或费率非正返回 ""。
func RechargeCreditsPreview(ratePriceCents int64, rateCredits string, cents int64) string {
	if ratePriceCents <= 0 || cents <= 0 {
		return ""
	}
	rate, err := strconv.ParseFloat(strings.TrimSpace(rateCredits), 64)
	if err != nil || math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 {
		return ""
	}
	// 先除后乘降低溢出风险；两位小数取整（同时消除二进制浮点尾差，如 39.999…）。
	credits := float64(cents) / float64(ratePriceCents) * rate
	credits = math.Round(credits*100) / 100
	return strconv.FormatFloat(credits, 'f', -1, 64)
}

// CheapestRechargePack 目录中售价最低的在售充值条目（kind=recharge）；
// 费率换算（自定义金额积分与预览）统一以它为准，无在售充值条目返回 false。
func CheapestRechargePack(packs []Pack) (Pack, bool) {
	var best Pack
	found := false
	for _, pack := range packs {
		if EffectivePackKind(pack.Kind) != PackKindRecharge || pack.Status != "active" || pack.PriceCents <= 0 {
			continue
		}
		if !found || pack.PriceCents < best.PriceCents {
			best = pack
			found = true
		}
	}
	return best, found
}

// ResolveRechargeAmountTarget 自定义金额余额充值的支付标的：Kind 为
// recharge、OrderType 为 5，ID 为空（不绑定 packId，金额即下单金额）。
func ResolveRechargeAmountTarget(cents int64, name string) PaymentTarget {
	return PaymentTarget{
		Kind:        PaymentTargetRecharge,
		Name:        name,
		AmountCents: cents,
		OrderType:   OrderTypeRecharge,
	}
}
