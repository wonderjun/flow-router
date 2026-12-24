package billing

import (
	"sort"

	"flow-router/internal/domain/member"
)

// SubscriptionPlan 是付费档位卡的完整投影；free 与停用/未知档位不进入支付目录。
type SubscriptionPlan struct {
	PlanView
	State    PlanState
	CtaLabel string
	Payable  bool
}

// SubscriptionPack 是加油包卡的权限投影；权限只来自 entitlement，不看余额。
type SubscriptionPack struct {
	PackView
	CtaLabel    string
	Purchasable bool
}

// ResolveSubscriptionPlans 按成员契约过滤、排序并解析方案卡状态。目录为空时
// 返回空列表，不以本地兜底价格冒充可支付方案；试用 free 档也不是支付方案。
func ResolveSubscriptionPlans(remote []Plan, ent *member.Entitlement) []SubscriptionPlan {
	plans := make([]Plan, 0, len(remote))
	for _, plan := range remote {
		if plan.Status != "active" || !paidPlanCode(plan.PlanCode) {
			continue
		}
		plans = append(plans, plan)
	}
	sort.SliceStable(plans, func(i, j int) bool { return plans[i].SortOrder < plans[j].SortOrder })
	views := MapRemotePlans(plans)
	currentCode := member.PlanCodeFree
	if ent != nil {
		currentCode = ent.PlanCode
	}
	currentIndex := -1
	for i, plan := range views {
		if plan.Code == currentCode && paidPlanCode(currentCode) {
			currentIndex = i
			break
		}
	}
	hasSubscription := currentIndex >= 0
	out := make([]SubscriptionPlan, 0, len(views))
	for i, plan := range views {
		state := ResolvePlanState(i, currentIndex, plan.Recommended)
		out = append(out, SubscriptionPlan{
			PlanView: plan,
			State:    state,
			CtaLabel: ResolveCtaLabel(state, plan.Name, hasSubscription),
			Payable:  state != PlanStateCurrent && state != PlanStateLower,
		})
	}
	return out
}

// ResolveSubscriptionPacks 映射加油包目录，并用 CanFeature 判定增购权限。
func ResolveSubscriptionPacks(remote []Pack, in member.EntitlementInput) []SubscriptionPack {
	packs := make([]Pack, 0, len(remote))
	for _, pack := range remote {
		if pack.Status == "active" {
			packs = append(packs, pack)
		}
	}
	sort.SliceStable(packs, func(i, j int) bool { return packs[i].SortOrder < packs[j].SortOrder })
	views := MapRemotePacks(packs)
	allowed := member.CanFeature(in, member.FeaturePackPurchase)
	out := make([]SubscriptionPack, 0, len(views))
	for _, pack := range views {
		label := "暂不可增购"
		if allowed {
			label = "增购 " + pack.Name
		}
		out = append(out, SubscriptionPack{
			PackView:    pack,
			CtaLabel:    label,
			Purchasable: allowed,
		})
	}
	return out
}

func paidPlanCode(code string) bool {
	switch code {
	case member.PlanCodeLite, member.PlanCodeStandard, member.PlanCodePro, member.PlanCodeMax:
		return true
	default:
		return false
	}
}
