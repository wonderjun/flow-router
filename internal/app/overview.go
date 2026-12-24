package app

import (
	"context"
	"sort"
	"time"

	"flow-router/internal/domain/billing"
	"flow-router/internal/views/overview"
)

const overviewRecentLimit = 5

// overviewPageState 是 App 持有的总览页状态；Loaded 与控件身份一起重置。
type overviewPageState struct {
	data Loaded[overview.Data]
	view overview.State
}

func (p *overviewPageState) resetPage() {
	p.data.resetPage()
	p.view = overview.State{}
}

func (a *App) loadOverview() {
	if a.phase != PhaseAuthenticated || a.overviewPage.data.Status() == StatusLoading {
		return
	}
	now := a.now()
	loc := now.Location()
	start, end := recentNaturalWindow(now, 14, loc)
	cutoff := usageCutoff(end, now)
	loadComposite(a, &a.overviewPage.data, compositeLoadTimeout, func(ctx context.Context, call loadCall) (overview.Data, error) {
		return a.fetchOverview(ctx, call, start, end, cutoff, loc)
	})
}

func (a *App) fetchOverview(ctx context.Context, call loadCall, start, end, cutoff time.Time, loc *time.Location) (overview.Data, error) {
	var data overview.Data
	var balance billing.Balance
	if err := call(ctx, func(ctx context.Context) error {
		var callErr error
		balance, callErr = a.gateway.Balance(ctx)
		return callErr
	}); err != nil {
		return data, err
	}
	data.Balance = balance.Balance
	data.Entitlement = balance.Entitlement
	data.Subscription = balance.Subscription
	data.Grants = append([]billing.Grant(nil), balance.Grants...)

	var credits billing.CreditSummary
	if err := call(ctx, func(ctx context.Context) error {
		var callErr error
		credits, callErr = a.gateway.Credits(ctx)
		return callErr
	}); err != nil {
		return data, err
	}
	data.Credits = credits

	records, err := readAllUsage(ctx, a.gateway, call, start.Format(time.RFC3339Nano), cutoff.Format(time.RFC3339Nano))
	if err != nil {
		return data, err
	}
	records = usageRecordsInWindow(records, start, cutoff)
	sort.SliceStable(records, func(i, j int) bool {
		if !records[i].RequestAt.Equal(records[j].RequestAt) {
			return records[i].RequestAt.After(records[j].RequestAt)
		}
		return records[i].RequestID > records[j].RequestID
	})
	data.WindowStart = start
	data.WindowEnd = end
	data.UsageEnd = cutoff
	data.Days = billing.CreditsByDay(records, start, end.Add(-time.Nanosecond), loc)
	if len(records) > overviewRecentLimit {
		records = records[:overviewRecentLimit]
	}
	data.Recent = append([]billing.UsageRecord(nil), records...)
	return data, nil
}

func (a *App) overviewModel() overview.Model {
	st := &a.overviewPage.data
	return overview.Model{
		Data:    st.Data(),
		Loading: st.Status() == StatusLoading,
		Ready:   st.Status() == StatusReady,
		HasData: st.HasData(),
		Err:     st.Err(),
	}
}

func (a *App) overviewActions() overview.Actions {
	return overview.Actions{
		Retry:            a.loadOverview,
		Refresh:          a.loadOverview,
		OpenBilling:      func() { a.navigate(RouteBilling) },
		OpenAPIKeys:      func() { a.navigate(RouteAPIKeys) },
		OpenSubscription: func() { a.navigate(RouteSubscription) },
	}
}
