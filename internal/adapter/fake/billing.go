package fake

import (
	"context"
	"sort"
	"strconv"
	"time"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
)

// subscriptionTimeLayout 订阅时间对外展示格式（无时区，仅展示；对齐 gateway）。
const subscriptionTimeLayout = "2006-01-02 15:04:05"

// maxUsagePageSize 用量分页单页上限（对齐 gateway maxUsagePageSize，防拉全表）。
const maxUsagePageSize = 100

// Balance 余额查询（GET /api/v1/billing/balance）：
// 余额、当前订阅、entitlement 矩阵与有效批次明细。
func (g *Gateway) Balance(ctx context.Context) (billing.Balance, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	acc, err := g.userLocked(ctx)
	if err != nil {
		return billing.Balance{}, err
	}
	grants := append([]billing.Grant(nil), acc.grants...)
	return billing.Balance{
		Balance:      formatCredits(acc.balanceLocked()),
		Subscription: subscriptionBriefOf(acc.subscription),
		Entitlement:  g.entitlementOf(acc),
		Grants:       grants,
	}, nil
}

// Credits 积分轻量汇总（GET /api/v1/billing/credits）。
func (g *Gateway) Credits(ctx context.Context) (billing.CreditSummary, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	acc, err := g.userLocked(ctx)
	if err != nil {
		return billing.CreditSummary{}, err
	}
	balance := acc.balanceLocked()
	used := acc.cycleCredits - balance
	if used < 0 {
		used = 0
	}
	return billing.CreditSummary{
		Balance:                formatCredits(balance),
		TotalCredits:           formatCredits(acc.cycleCredits),
		UsedCredits:            formatCredits(used),
		LifetimeGrantedCredits: formatCredits(acc.lifetimeGranted),
	}, nil
}

// Usage 用量分页查询（GET /api/v1/billing/usage）：startTime 含端点、
// endTime 不含；格式非法或 start ≥ end 拒绝为业务错误（不静默放大）。
func (g *Gateway) Usage(ctx context.Context, q billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	acc, err := g.userLocked(ctx)
	if err != nil {
		return billing.Page[billing.UsageRecord]{}, err
	}
	var start, end time.Time
	if q.StartTime != "" {
		start, err = time.Parse(time.RFC3339, q.StartTime)
		if err != nil {
			return billing.Page[billing.UsageRecord]{}, errBusiness(codeParamInvalid, "startTime 格式非法（需 RFC3339）")
		}
	}
	if q.EndTime != "" {
		end, err = time.Parse(time.RFC3339, q.EndTime)
		if err != nil {
			return billing.Page[billing.UsageRecord]{}, errBusiness(codeParamInvalid, "endTime 格式非法（需 RFC3339）")
		}
	}
	if q.StartTime != "" && q.EndTime != "" && !start.Before(end) {
		return billing.Page[billing.UsageRecord]{}, errBusiness(codeParamInvalid, "时间范围非法：start ≥ end")
	}

	filtered := make([]billing.UsageRecord, 0, len(acc.usage))
	for _, r := range acc.usage {
		if q.StartTime != "" && r.RequestAt.Before(start) {
			continue
		}
		if q.EndTime != "" && !r.RequestAt.Before(end) {
			continue
		}
		filtered = append(filtered, r)
	}
	// 网关口径：按请求时间倒序（并列按 RequestID 稳定排序）。
	sort.SliceStable(filtered, func(i, j int) bool {
		if !filtered[i].RequestAt.Equal(filtered[j].RequestAt) {
			return filtered[i].RequestAt.After(filtered[j].RequestAt)
		}
		return filtered[i].RequestID > filtered[j].RequestID
	})

	// 分页归一对齐网关 normalizeUsagePageParams：page<1 归 1，pageSize
	// 缺省 20、封顶 100（网关防拉全表）；Page 回显生效值，与真实分页
	// 窗口一致。需要全量的调用方（如总览聚合）必须自行翻页。
	page, size := q.CurrentPage, q.PageSize
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	if size > maxUsagePageSize {
		size = maxUsagePageSize
	}
	total := len(filtered)
	from := (page - 1) * size
	if from > total {
		from = total
	}
	to := from + size
	if to > total {
		to = total
	}
	return billing.Page[billing.UsageRecord]{
		Items:       append([]billing.UsageRecord(nil), filtered[from:to]...),
		Total:       total,
		CurrentPage: page,
		PageSize:    size,
	}, nil
}

// Plans 付费档位列表（GET /api/v1/billing/plans，公开；free 档不下发）。
func (g *Gateway) Plans(_ context.Context) ([]billing.Plan, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]billing.Plan(nil), g.plans...), nil
}

// Packs 积分包列表（GET /api/v1/billing/packs，公开）。
func (g *Gateway) Packs(_ context.Context) ([]billing.Pack, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]billing.Pack(nil), g.packs...), nil
}

// balanceLocked 余额 = 有效批次剩余之和。须持锁调用。
func (a *account) balanceLocked() float64 {
	var total float64
	for _, grant := range a.grants {
		v, err := strconv.ParseFloat(grant.CreditsRemaining, 64)
		if err == nil {
			total += v
		}
	}
	return total
}

// entitlementOf 由订阅 + 档位矩阵装配 entitlement（对齐 gateway
// resolveEntitlementFrom：无订阅回保守免费态；ExpireAt 为 RFC3339 供机器判定）。
func (g *Gateway) entitlementOf(acc *account) member.Entitlement {
	sub := acc.subscription
	if sub == nil {
		// 保守免费态（对齐 gateway FreeEntitlement：rpm 显式置 0 = 拒绝）。
		return member.Entitlement{
			PlanCode: member.PlanCodeFree,
			Features: map[string]bool{},
			Limits:   map[string]int64{member.LimitRPM: 0},
		}
	}
	ent := member.Entitlement{
		PlanCode: sub.planCode,
		IsTrial:  sub.planCode == member.PlanCodeFree,
		ExpireAt: sub.expireAt.Format(time.RFC3339),
		Features: map[string]bool{},
		Limits:   map[string]int64{},
	}
	if sub.expireAt.After(g.currentTime()) {
		// 订阅有效期内按档位查 entitlement 矩阵（对齐 gateway
		// tierEntitlements：free = features{} + rpm 240；付费档 =
		// image_gen + pack_purchase + rpm 240）。
		if sub.planCode != member.PlanCodeFree {
			ent.Features[member.FeatureImageGen] = true
			ent.Features[member.FeaturePackPurchase] = true
		}
		ent.Limits[member.LimitRPM] = 240
	}
	return ent
}

// subscriptionBriefOf 订阅简要（时间已格式化，无时区，仅展示）。
func subscriptionBriefOf(sub *subRow) *member.Subscription {
	if sub == nil {
		return nil
	}
	return &member.Subscription{
		SubID:    sub.subID,
		PlanID:   sub.planID,
		PlanCode: sub.planCode,
		PlanName: sub.planName,
		StartAt:  sub.startAt.Format(subscriptionTimeLayout),
		ExpireAt: sub.expireAt.Format(subscriptionTimeLayout),
	}
}

// formatCredits 积分 float 转十进制字符串（最短表示，如 "327.5" / "5"）。
func formatCredits(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}
