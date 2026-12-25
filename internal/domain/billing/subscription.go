package billing

import (
	"sort"
	"time"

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
// 当前档位只认「生效中的付费订阅」：到期付费档（网关保留 planCode 身份）按
// 无订阅处理，各档走新购而非升级。
func ResolveSubscriptionPlans(remote []Plan, ent *member.Entitlement, now time.Time) []SubscriptionPlan {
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
	if member.HasActivePaidSubscription(ent, now) {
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

// ResolveSubscriptionPacks 映射加油包/余额充值目录并判定购买权限：普通加油包
// 需要 pack_purchase 权益（与积分余额无关）；余额充值（kind=recharge）对任何
// 登录用户开放。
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
		if pack.Kind == PackKindRecharge {
			purchasable := in.IsAuthenticated
			label := "登录后可充值"
			if purchasable {
				label = "充值"
			}
			out = append(out, SubscriptionPack{
				PackView:    pack,
				CtaLabel:    label,
				Purchasable: purchasable,
			})
			continue
		}
		label := "暂不可增购"
		if allowed {
			label = "增购"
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
