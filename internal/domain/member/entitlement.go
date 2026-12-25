package member

import (
	"math"
	"time"
)

// CanFeature 判断功能是否被 entitlement 授予（订阅档位权益，与积分余额无关）。
//
// entitlement 是最近一次网关响应的快照，本判定只看矩阵、不依赖网络可达性；
// 未登录或尚未获取快照按保守免费态判定为 false（订阅到期降级由网关读取侧处理）。
func CanFeature(in EntitlementInput, feature string) bool {
	if !in.IsAuthenticated {
		return false
	}
	return in.Entitlement != nil && in.Entitlement.Features[feature]
}

// TrialPhase 体验会员生命周期状态。
type TrialPhase string

const (
	TrialActive  TrialPhase = "active"  // 体验期进行中（isTrial + 未到期）
	TrialExpired TrialPhase = "expired" // 体验期已到期（后端保留 isTrial 标识，赠送积分已清零）
	TrialNone    TrialPhase = "none"    // 非体验来源（从未体验 / 付费订阅中 / 付费已到期）
)

// TrialState 体验会员状态判定。
//
// isTrial + expireAt 在未来 → active；isTrial + 已过 → expired；
// 其余（未登录 / 无缓存 / 非 trial / 缺或非法 expireAt）→ none。
// expireAt 契约为 RFC3339（网关 Entitlement.ExpireAt 供机器判定），不可解析按 none。
func TrialState(in EntitlementInput, now time.Time) TrialPhase {
	ent := in.Entitlement
	if !in.IsAuthenticated || ent == nil || !ent.IsTrial || ent.ExpireAt == "" {
		return TrialNone
	}
	expiresAt, err := time.Parse(time.RFC3339, ent.ExpireAt)
	if err != nil {
		return TrialNone
	}
	if expiresAt.After(now) {
		return TrialActive
	}
	return TrialExpired
}

// HasActivePaidSubscription 判定 entitlement 是否代表一条「当前生效的付费订阅」。
//
// 网关对已到期的付费档仍回传原 planCode（过期身份保留，features 清空），而
// subscription 段只随生效订阅下发；「已有订阅」必须同时满足付费档位且 expireAt
// 在未来。否则到期用户会被当作订阅中：同档不可付、更高档走升级单被网关以
// 「无有效订阅」拒绝，无法重新订阅。expireAt 契约为 RFC3339（网关
// Entitlement.ExpireAt）；缺失或不可解析按无订阅处理——放行到新购路径，是否
// 真有生效订阅由网关下单资格校验兜底。
func HasActivePaidSubscription(ent *Entitlement, now time.Time) bool {
	if ent == nil || ent.PlanCode == "" || ent.PlanCode == PlanCodeFree {
		return false
	}
	if ent.ExpireAt == "" {
		return false
	}
	expiresAt, err := time.Parse(time.RFC3339, ent.ExpireAt)
	if err != nil {
		return false
	}
	return expiresAt.After(now)
}

// TrialDaysLeft 体验剩余天数（向上取整，最小 1；到期当天仍为 1）。
// 仅 TrialActive 有意义，其余状态返回 0。
func TrialDaysLeft(in EntitlementInput, now time.Time) int {
	if TrialState(in, now) != TrialActive {
		return 0
	}
	expiresAt, err := time.Parse(time.RFC3339, in.Entitlement.ExpireAt)
	if err != nil {
		return 0
	}
	days := int(math.Ceil(float64(expiresAt.Sub(now)) / float64(24*time.Hour)))
	if days < 1 {
		return 1
	}
	return days
}
