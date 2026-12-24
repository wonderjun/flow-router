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
