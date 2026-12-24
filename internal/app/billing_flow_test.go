package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/ports"
	billingview "flow-router/internal/views/billing"
)

func TestOverviewAndBillingLoadingStatesAreDistinct(t *testing.T) {
	h := newHarness(t)
	_ = h.store.Save(context.Background(), h.tokens)
	h.a.Start()
	if !h.disp.RunOne() {
		t.Fatal("authenticated transition was not queued")
	}
	h.tt.Frame()
	if h.a.overviewPage.data.Status() != StatusLoading || h.a.overviewPage.data.HasData() {
		t.Fatalf("first overview load state = %v hasData=%v", h.a.overviewPage.data.Status(), h.a.overviewPage.data.HasData())
	}
	if !h.tt.HasText("正在加载会员与用量数据") {
		t.Fatalf("overview loading state missing: %q", h.tt.Texts())
	}
	h.disp.RunAll()
	h.tt.Frame()
	if h.a.overviewPage.data.Status() != StatusReady {
		t.Fatal("overview did not settle")
	}

	h.a.router.Transition = ui.TransitionNone
	h.a.navigate(RouteBilling)
	h.tt.Frame()
	if h.a.billingPage.data.Status() != StatusLoading || !h.tt.HasText("正在查询消耗记录") {
		t.Fatalf("billing loading state missing: status=%v texts=%q", h.a.billingPage.data.Status(), h.tt.Texts())
	}
	h.disp.RunAll()
	h.tt.Frame()
	if h.a.billingPage.data.Status() != StatusReady || !h.tt.HasText("没有匹配记录") {
		t.Fatalf("billing did not settle to empty: status=%v texts=%q", h.a.billingPage.data.Status(), h.tt.Texts())
	}
}

func TestBillingDefaultRangeGatewayPaginationAndEcho(t *testing.T) {
	h := newHarness(t)
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	h.now = time.Date(2026, 3, 9, 12, 0, 0, 0, loc)
	h.startAuthenticated()
	records := b3Records(h.now, 45)
	queries := recordB3Queries(t, h, records, 10) // 模拟服务端将页大小回显为 10。

	h.a.navigate(RouteBilling)
	h.runAll()
	data := h.a.billingPage.data.Data().Data
	if data.Query.StartDate != "2026-02-24" || data.Query.EndDate != "2026-03-09" {
		t.Fatalf("default dates = %+v", data.Query)
	}
	if data.Page.CurrentPage != 1 || data.Page.PageSize != 10 || data.Page.Total != 45 || len(data.Page.Items) != 10 {
		t.Fatalf("first page = %+v", data.Page)
	}
	if data.Summary.RequestCount != 10 || data.Summary.TotalBilledCredits != 10 || !strings.Contains(data.Scope, "当前页统计") {
		t.Fatalf("current-page stats = %+v scope=%q", data.Summary, data.Scope)
	}
	if !h.tt.HasText("用量记录") {
		t.Fatalf("billing view missing: %q", h.tt.Texts())
	}

	// 分页固定在数据区之后：780px 窗口中位于首屏之外，滚动到底部再翻页。
	h.tt.Scroll(850, 150, 0, 2000)
	h.tt.Frame()
	_ = h.tt.Click("下一页")
	h.runAll()
	if got := (*queries)[1]; got.CurrentPage != 2 || got.PageSize != 10 {
		t.Fatalf("next query did not respect echo: %+v", got)
	}
	if h.a.billingPage.data.Data().Page.CurrentPage != 2 {
		t.Fatal("next page not applied")
	}
	h.tt.Scroll(850, 150, 0, 2000)
	h.tt.Frame()
	_ = h.tt.Click("上一页")
	h.runAll()
	if got := (*queries)[2]; got.CurrentPage != 1 || got.PageSize != 10 {
		t.Fatalf("prev query did not respect echo: %+v", got)
	}
}

func TestBillingRouteBackForwardDoesNotRepeatLoad(t *testing.T) {
	h := newHarness(t)
	h.now = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h.startAuthenticated()
	queries := recordB3Queries(t, h, b3Records(h.now, 3), 100)
	h.a.navigate(RouteBilling)
	h.runAll()
	if len(*queries) != 1 {
		t.Fatalf("initial billing calls = %d", len(*queries))
	}
	h.a.router.Back()
	h.runAll()
	if h.a.router.Path() != RouteOverview || len(*queries) != 1 {
		t.Fatalf("back reloaded billing: path=%q calls=%d", h.a.router.Path(), len(*queries))
	}
	h.a.router.Forward()
	h.runAll()
	if h.a.router.Path() != RouteBilling || len(*queries) != 1 {
		t.Fatalf("forward reloaded billing: path=%q calls=%d", h.a.router.Path(), len(*queries))
	}
	h.tt.Frame()
	h.tt.Frame()
	if len(*queries) != 1 {
		t.Fatal("billing render frames repeated IO")
	}
}

func TestBillingFiltersAcrossAllPagesThenPaginatesLocally(t *testing.T) {
	h := newHarness(t)
	h.now = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h.startAuthenticated()
	records := b3Records(h.now, 205)
	queries := recordB3Queries(t, h, records, 100)
	h.a.navigate(RouteBilling)
	h.runAll()

	h.a.billingPage.view.Service = billingview.LLMLabel
	h.a.billingPage.view.Source = billingview.APILabel
	h.a.submitBilling()
	h.runAll()
	data := h.a.billingPage.data.Data()
	if data.Page.Total != 35 || len(data.Page.Items) != 20 || data.Page.CurrentPage != 1 {
		t.Fatalf("filtered first page = %+v", data.Page)
	}
	if data.Summary.RequestCount != 35 || data.Summary.TotalBilledCredits != 35 {
		t.Fatalf("filtered stats are not complete: %+v", data.Summary)
	}
	if len(*queries) != 4 { // 初始无筛选一页 + 完整筛选三页。
		t.Fatalf("usage calls = %d, want 4: %+v", len(*queries), *queries)
	}
	for _, q := range (*queries)[1:] {
		if q.PageSize != 100 || q.CurrentPage < 1 || q.CurrentPage > 3 {
			t.Fatalf("full-filter query = %+v", q)
		}
	}
	for _, record := range data.Page.Items {
		if record.ServiceType != billing.ServiceTypeLLM || record.Source != billing.SourceAPIKey {
			t.Fatalf("unfiltered record leaked into page: %+v", record)
		}
	}

	h.a.moveBilling(1)
	h.runAll()
	data = h.a.billingPage.data.Data()
	if data.Page.CurrentPage != 2 || data.Page.Total != 35 || len(data.Page.Items) != 15 {
		t.Fatalf("local second page = %+v", data.Page)
	}
	if len(*queries) != 4 {
		t.Fatal("local pagination repeated gateway IO")
	}
	if !strings.Contains(data.Scope, "完整筛选统计") || !strings.Contains(data.Scope, "205 条") {
		t.Fatalf("scope does not disclose full client filtering: %q", data.Scope)
	}
}

func TestBillingFailureRetryUsesSubmittedQuery(t *testing.T) {
	h := newHarness(t)
	h.now = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h.startAuthenticated()
	records := b3Records(h.now, 3)
	var queries []billing.UsageQuery
	h.gw.UsageFunc = func(_ context.Context, q billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
		queries = append(queries, q)
		if len(queries) == 1 {
			return billing.Page[billing.UsageRecord]{}, ports.NewUnavailableError(errors.New("offline"))
		}
		return serveB3Usage(records, q, 100), nil
	}
	h.a.navigate(RouteBilling)
	h.runAll()
	submitted := h.a.billingPage.query
	if h.a.billingPage.data.Status() != StatusError || !h.tt.HasText("账单加载失败") {
		t.Fatalf("failure state = %v texts=%q", h.a.billingPage.data.Status(), h.tt.Texts())
	}

	// 草稿变化不属于已提交查询，重试不能悄悄带上新筛选。
	h.a.billingPage.view.Start = h.a.billingPage.view.Start.AddDate(0, 0, -1)
	h.a.billingPage.view.Service = billingview.ImageLabel
	_ = h.tt.Click("重试")
	h.tt.Frame()
	if !h.tt.HasText("正在查询消耗记录") || h.tt.HasText("账单加载失败") {
		t.Fatalf("retry did not enter a clean loading state: %q", h.tt.Texts())
	}
	h.runAll()
	if len(queries) != 2 || queries[1].StartTime == "" || h.a.billingPage.query != submitted {
		t.Fatalf("retry did not reuse submitted query: submitted=%+v queries=%+v", submitted, queries)
	}
	if strings.Contains(queries[1].StartTime, "00:00:00") == false {
		t.Fatalf("retry lost natural-day boundary: %+v", queries[1])
	}
	if h.a.billingPage.data.Status() != StatusReady {
		t.Fatalf("retry status = %v err=%v", h.a.billingPage.data.Status(), h.a.billingPage.data.Err())
	}
}

func TestBillingEmptyValidationAndDateSpanGuard(t *testing.T) {
	h := newHarness(t)
	h.now = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h.startAuthenticated()
	queries := recordB3Queries(t, h, nil, 100)
	h.a.navigate(RouteBilling)
	h.runAll()
	if !h.tt.HasText("没有匹配记录") {
		t.Fatalf("empty state missing: %q", h.tt.Texts())
	}

	h.a.billingPage.view.End = h.a.billingPage.view.Start.AddDate(0, 0, -1)
	h.a.submitBilling()
	if h.a.billingPage.view.ValidationError != "起始日期不能晚于结束日期" || len(*queries) != 1 {
		t.Fatalf("invalid order guard: err=%q calls=%d", h.a.billingPage.view.ValidationError, len(*queries))
	}
	h.a.billingPage.view.End = h.now
	h.a.billingPage.view.Start = h.now.AddDate(0, 0, -92) // 含首尾共 93 天。
	h.a.submitBilling()
	if !strings.Contains(h.a.billingPage.view.ValidationError, "最多 92 天") || len(*queries) != 1 {
		t.Fatalf("span guard: err=%q calls=%d", h.a.billingPage.view.ValidationError, len(*queries))
	}
	h.a.billingPage.view.Start = h.now.AddDate(0, 0, -91) // 92 天允许。
	h.a.submitBilling()
	h.runAll()
	if h.a.billingPage.view.ValidationError != "" || len(*queries) != 2 {
		t.Fatalf("valid 92-day range rejected: err=%q calls=%d", h.a.billingPage.view.ValidationError, len(*queries))
	}
}

func TestBillingFullFilterUsesFixedCutoffAndIncludesHistoricalEndDay(t *testing.T) {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	scanStart := time.Date(2026, 3, 9, 12, 0, 0, 0, loc)
	h.now = scanStart
	h.startAuthenticated()
	h.a.navigate(RouteBilling)
	h.runAll()

	start := time.Date(2026, 3, 7, 0, 0, 0, 0, loc)
	cutoff := time.Date(2026, 3, 9, 0, 0, 0, 0, loc)
	records := b3Records(cutoff.Add(-30*time.Minute), 101)
	for i := range records {
		records[i].ServiceType = billing.ServiceTypeLLM
	}
	records = append(records, billing.UsageRecord{
		RequestID: "historical-start", RequestAt: start, ServiceType: billing.ServiceTypeLLM, BilledCredits: "1",
	})
	atCutoff := b3Records(cutoff, 1)[0]
	atCutoff.RequestID = "at-cutoff"
	atCutoff.RequestAt = cutoff
	atCutoff.ServiceType = billing.ServiceTypeLLM
	afterCutoff := b3Records(scanStart.Add(time.Hour), 1)[0]
	afterCutoff.RequestID = "after-cutoff"
	afterCutoff.RequestAt = scanStart.Add(time.Hour)
	afterCutoff.ServiceType = billing.ServiceTypeLLM
	records = append(records, atCutoff, afterCutoff)
	var queries []billing.UsageQuery
	h.gw.UsageFunc = func(_ context.Context, q billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
		queries = append(queries, q)
		if len(queries) == 1 {
			h.now = scanStart.Add(24 * time.Hour) // 扫描途中时钟前进不改变已捕获截止。
		}
		return serveB3Usage(records, q, 100), nil
	}
	h.a.billingPage.view.Start = start
	h.a.billingPage.view.End = cutoff.AddDate(0, 0, -1)
	h.a.billingPage.view.Service = billingview.LLMLabel
	h.a.submitBilling()
	h.runAll()

	data := h.a.billingPage.data.Data()
	if h.a.billingPage.data.Status() != StatusReady || len(queries) != 2 {
		t.Fatalf("status=%v err=%v queries=%+v", h.a.billingPage.data.Status(), h.a.billingPage.data.Err(), queries)
	}
	for i, q := range queries {
		if q.CurrentPage != i+1 || q.StartTime != start.Format(time.RFC3339Nano) || q.EndTime != cutoff.Format(time.RFC3339Nano) {
			t.Fatalf("query[%d] = %+v", i, q)
		}
	}
	if cutoff.Sub(start) != 47*time.Hour {
		t.Fatalf("historical DST range = %v, want 47h", cutoff.Sub(start))
	}
	if data.Page.Total != 102 || !data.RangeStart.Equal(start) || !data.RangeEnd.Equal(cutoff) {
		t.Fatalf("historical filtered total=%d start=%v end=%v", data.Page.Total, data.RangeStart, data.RangeEnd)
	}
	if !strings.Contains(data.Scope, "102 条") {
		t.Fatalf("cutoff/scope mismatch: scope=%q", data.Scope)
	}
}

func TestBillingFutureAndMidnightRangesDoNotSendUsage(t *testing.T) {
	for _, tc := range []struct {
		name     string
		midnight bool
		future   bool
		filtered bool
	}{
		{name: "filtered future", future: true, filtered: true},
		{name: "server future", future: true},
		{name: "filtered midnight", midnight: true, filtered: true},
		{name: "server midnight", midnight: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.now = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
			if tc.midnight {
				h.now = naturalDay(h.now, time.UTC)
			}
			h.startAuthenticated()
			h.a.navigate(RouteBilling)
			h.runAll()
			calls := 0
			h.gw.UsageFunc = func(context.Context, billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
				calls++
				return billing.Page[billing.UsageRecord]{}, nil
			}
			day := naturalDay(h.now, time.UTC)
			if tc.future {
				day = day.AddDate(0, 0, 1)
			}
			h.a.billingPage.view.Start = day
			h.a.billingPage.view.End = day
			if tc.filtered {
				h.a.billingPage.view.Service = billingview.LLMLabel
			}
			h.a.submitBilling()
			h.runAll()
			data := h.a.billingPage.data.Data()
			if calls != 0 || h.a.billingPage.data.Status() != StatusReady || data.Page.Total != 0 || len(data.Page.Items) != 0 {
				t.Fatalf("calls=%d status=%v data=%+v", calls, h.a.billingPage.data.Status(), data)
			}
			if data.RangeEnd.After(data.RangeStart) {
				t.Fatalf("empty boundary is not exhausted: start=%v end=%v", data.RangeStart, data.RangeEnd)
			}
		})
	}
}

func TestBillingDateRangeUsesAddDateAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	_, start, end, err := resolveBillingQuery(billingview.Query{StartDate: "2026-03-07", EndDate: "2026-03-09"}, loc)
	if err != nil {
		t.Fatal(err)
	}
	if start.Format(time.RFC3339) != "2026-03-07T00:00:00-08:00" || end.Format(time.RFC3339) != "2026-03-10T00:00:00-07:00" {
		t.Fatalf("DST boundaries = %s .. %s", start.Format(time.RFC3339), end.Format(time.RFC3339))
	}
	if got := end.Sub(start); got != 71*time.Hour {
		t.Fatalf("three natural days across DST = %v, want 71h", got)
	}
}

func TestLogoutResetsOverviewAndBillingState(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	h.a.navigate(RouteBilling)
	h.runAll()
	h.a.billingPage.view.Service = billingview.ImageLabel
	h.a.billingPage.view.Source = billingview.APILabel
	if h.a.billingPage.data.Status() != StatusReady {
		t.Fatal("billing precondition not ready")
	}
	h.a.Logout()
	h.runAll()
	if h.a.phase != PhaseAnonymous || h.a.activeRoute != "" {
		t.Fatalf("logout phase=%v route=%q", h.a.phase, h.a.activeRoute)
	}
	if h.a.overviewPage.data.Status() != StatusIdle || h.a.overviewPage.data.HasData() {
		t.Fatal("overview data survived logout")
	}
	if h.a.billingPage.data.Status() != StatusIdle || h.a.billingPage.initialized || h.a.billingPage.query != (billingview.Query{}) {
		t.Fatal("billing query/cache survived logout")
	}
	if h.a.billingPage.view.Service != "" || h.a.billingPage.view.Source != "" || !h.a.billingPage.view.Start.IsZero() {
		t.Fatalf("billing filters survived logout: %+v", h.a.billingPage.view)
	}
}
