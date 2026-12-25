package billing

import (
	"math"
	"strconv"
	"strings"

	"flow-router/internal/domain/member"
)

// PlanState 档位卡状态。
type PlanState string

const (
	PlanStateCurrent PlanState = "current" // 当前档
	PlanStateLower   PlanState = "lower"   // 低于当前档
	PlanStateFocused PlanState = "focused" // 焦点档
	PlanStateIdle    PlanState = "idle"    // 普通
)

// ResolvePlanState 解析档位卡状态（优先级 current > lower > focused > idle）。
// 低于当前档的焦点卡回落为 lower，当前档永远优先；currentIndex -1 表示未登录/未匹配。
func ResolvePlanState(planIndex, currentIndex int, isFocused bool) PlanState {
	if currentIndex >= 0 && planIndex == currentIndex {
		return PlanStateCurrent
	}
	if currentIndex >= 0 && planIndex < currentIndex {
		return PlanStateLower
	}
	if isFocused {
		return PlanStateFocused
	}
	return PlanStateIdle
}

// ResolveCtaLabel 档位卡 CTA 文案（价格展示在卡片价格位，不进按钮）。
// hasSubscription 决定「升级到」或「订阅」。
func ResolveCtaLabel(state PlanState, planName string, hasSubscription bool) string {
	switch state {
	case PlanStateCurrent:
		return "当前方案"
	case PlanStateLower:
		return "暂不支持降档"
	}
	if hasSubscription {
		return "升级到 " + planName
	}
	return "订阅 " + planName
}

// PlanView 订阅档位卡展示视图模型（Plan 投影：价格转元、特性回退兜底）。
type PlanView struct {
	PlanID      string
	Code        string
	Name        string
	Price       float64 // 每订阅周期价格（元，priceCents / 100）
	Credits     float64 // 每周期到账积分（非法值归零）
	Description string
	Features    []string
	Recommended bool
}

// PackView 增购积分包展示视图模型。
type PackView struct {
	PackID  string
	Name    string
	Credits float64 // 积分数量（非法值归零）
	Price   float64 // 价格（元）
	Kind    string  // pack / recharge（经 EffectivePackKind 归一化）
}

// MapRemotePlans 远端档位列表映射为展示视图模型（特性列表空则回退兜底）。
func MapRemotePlans(remote []Plan) []PlanView {
	views := make([]PlanView, 0, len(remote))
	for _, plan := range remote {
		features := plan.Features
		if len(features) == 0 {
			features = FallbackFeatures(plan.PlanCode)
		}
		views = append(views, PlanView{
			PlanID:      plan.PlanID,
			Code:        plan.PlanCode,
			Name:        plan.PlanName,
			Price:       centsToYuan(plan.PriceCents),
			Credits:     parseDecimalNumber(plan.CreditsPerCycle),
			Description: plan.Description,
			Features:    append([]string(nil), features...),
			Recommended: plan.Recommended,
		})
	}
	return views
}

// MapRemotePacks 远端积分包列表映射为展示视图模型。
func MapRemotePacks(remote []Pack) []PackView {
	views := make([]PackView, 0, len(remote))
	for _, pack := range remote {
		views = append(views, PackView{
			PackID:  pack.PackID,
			Name:    pack.PackName,
			Credits: parseDecimalNumber(pack.Credits),
			Price:   centsToYuan(pack.PriceCents),
			Kind:    EffectivePackKind(pack.Kind),
		})
	}
	return views
}

// tierFeatures 各档位展示能力（回退数据，与网关 mem_plan features_json display 段对齐）。
func tierFeatures(credits int) []string {
	return []string{
		"全部功能免费开放",
		strings.Join([]string{"每周期到账 ", strconv.Itoa(credits), " 积分"}, ""),
		"AI 生图能力",
		"可购积分加油包",
	}
}

// FallbackFeatures 各档位展示能力回退表；未知档位回落 lite。
func FallbackFeatures(planCode string) []string {
	features := map[string][]string{
		PlanCodeLite:     tierFeatures(100),
		PlanCodeStandard: tierFeatures(200),
		PlanCodePro:      tierFeatures(500),
		PlanCodeMax:      tierFeatures(1000),
	}[planCode]
	if features == nil {
		features = tierFeatures(100)
	}
	return append([]string(nil), features...)
}

// 档位编码常量（复用 member 包常量，保持目录/订阅口径一致）。
const (
	PlanCodeLite     = member.PlanCodeLite
	PlanCodeStandard = member.PlanCodeStandard
	PlanCodePro      = member.PlanCodePro
	PlanCodeMax      = member.PlanCodeMax
	PlanCodeFree     = member.PlanCodeFree
)

// centsToYuan 分转元（IEEE 浮点除法与 TS priceCents / 100 结果一致）。
func centsToYuan(cents int64) float64 {
	return float64(cents) / 100
}

// parseDecimalNumber 十进制字符串转 float64（对齐 TS `Number(v) || 0`：
// 非法/NaN/零值一律归 0；Number 会忽略首尾空白）。
func parseDecimalNumber(s string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
