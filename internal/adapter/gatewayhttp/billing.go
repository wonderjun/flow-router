package gatewayhttp

import (
	"context"
	"strings"

	"flow-router/internal/domain/billing"
)

func (g *Gateway) Balance(ctx context.Context) (billing.Balance, error) {
	var balance billing.Balance
	if err := g.do(ctx, requestSpec{
		method:        "GET",
		path:          "/api/v1/billing/balance",
		authenticated: true,
	}, &balance, true); err != nil {
		return billing.Balance{}, err
	}
	if balance.Balance == "" || strings.TrimSpace(balance.Entitlement.PlanCode) == "" {
		return billing.Balance{}, unavailable("gateway returned incomplete billing balance data")
	}
	return balance, nil
}

func (g *Gateway) Credits(ctx context.Context) (billing.CreditSummary, error) {
	var summary billing.CreditSummary
	if err := g.do(ctx, requestSpec{
		method:        "GET",
		path:          "/api/v1/billing/credits",
		authenticated: true,
	}, &summary, true); err != nil {
		return billing.CreditSummary{}, err
	}
	if summary.Balance == "" || summary.TotalCredits == "" || summary.UsedCredits == "" || summary.LifetimeGrantedCredits == "" {
		return billing.CreditSummary{}, unavailable("gateway returned an incomplete credit summary")
	}
	return summary, nil
}

func (g *Gateway) Usage(ctx context.Context, in billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
	values := intQuery(map[string]int{
		"currentPage": in.CurrentPage,
		"pageSize":    in.PageSize,
	})
	if in.StartTime != "" {
		values.Set("startTime", in.StartTime)
	}
	if in.EndTime != "" {
		values.Set("endTime", in.EndTime)
	}
	resp, err := g.standardResponse(ctx, requestSpec{
		method:        "GET",
		path:          "/api/v1/billing/usage",
		query:         values,
		authenticated: true,
	})
	if err != nil {
		return billing.Page[billing.UsageRecord]{}, err
	}
	items, page, err := decodePage[billing.UsageRecord](resp.body)
	if err != nil {
		return billing.Page[billing.UsageRecord]{}, err
	}
	if page.CurrentPage != effectiveUsagePage(in.CurrentPage) || page.PageSize != effectiveUsageSize(in.PageSize) {
		return billing.Page[billing.UsageRecord]{}, unavailable("gateway usage page metadata does not match the effective query")
	}
	if len(items) != expectedPageItems(page.Total, page.CurrentPage, page.PageSize) {
		return billing.Page[billing.UsageRecord]{}, unavailable("gateway usage page contains an inconsistent item count")
	}
	for _, item := range items {
		if strings.TrimSpace(item.RequestID) == "" || item.RequestAt.IsZero() {
			return billing.Page[billing.UsageRecord]{}, unavailable("gateway returned an incomplete usage record")
		}
	}
	return billing.Page[billing.UsageRecord]{
		Items:       items,
		Total:       page.Total,
		CurrentPage: page.CurrentPage,
		PageSize:    page.PageSize,
	}, nil
}

func (g *Gateway) Plans(ctx context.Context) ([]billing.Plan, error) {
	var plans []billing.Plan
	if err := g.do(ctx, requestSpec{method: "GET", path: "/api/v1/billing/plans"}, &plans, true); err != nil {
		return nil, err
	}
	if plans == nil {
		return nil, unavailable("gateway plans data is not an array")
	}
	for _, plan := range plans {
		if strings.TrimSpace(plan.PlanID) == "" || strings.TrimSpace(plan.PlanCode) == "" || strings.TrimSpace(plan.PlanName) == "" || plan.CreditsPerCycle == "" {
			return nil, unavailable("gateway returned an incomplete plan")
		}
	}
	return plans, nil
}

func (g *Gateway) Packs(ctx context.Context) ([]billing.Pack, error) {
	var packs []billing.Pack
	if err := g.do(ctx, requestSpec{method: "GET", path: "/api/v1/billing/packs"}, &packs, true); err != nil {
		return nil, err
	}
	if packs == nil {
		return nil, unavailable("gateway packs data is not an array")
	}
	for _, pack := range packs {
		if strings.TrimSpace(pack.PackID) == "" || strings.TrimSpace(pack.PackName) == "" || pack.Credits == "" {
			return nil, unavailable("gateway returned an incomplete credit pack")
		}
	}
	return packs, nil
}

func expectedPageItems(total, page, size int) int {
	remaining := total
	if page > 1 {
		pagesBefore := page - 1
		if pagesBefore > total/size {
			remaining = 0
		} else {
			remaining = total - pagesBefore*size
		}
	}
	if remaining > size {
		return size
	}
	return remaining
}

func effectiveUsagePage(value int) int {
	if value < 1 {
		return 1
	}
	return value
}

func effectiveUsageSize(value int) int {
	if value < 1 {
		return 20
	}
	if value > 100 {
		return 100
	}
	return value
}
