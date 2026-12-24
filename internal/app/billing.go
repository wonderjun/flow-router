package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"flow-router/internal/domain/billing"
	billingview "flow-router/internal/views/billing"
)

const (
	billingMaxDays  = 92
	billingPageSize = 20
)

// billingPageState 是 App 持有的账单页状态。已提交查询与草稿分离，重试和
// 翻页永远使用已提交查询；登出时查询、草稿、缓存和控件身份一起清零。
type billingPageState struct {
	data          Loaded[billingview.LoadData]
	view          billingview.State
	query         billingview.Query
	requestedPage int
	requestedSize int
	initialized   bool
}

func (p *billingPageState) resetPage() {
	*p = billingPageState{}
}

func (a *App) enterBilling() {
	if !a.billingPage.initialized {
		a.billingPage.view = billingview.NewState(a.now())
		a.billingPage.query = billingQueryOf(a.billingPage.view)
		a.billingPage.requestedPage = 1
		a.billingPage.requestedSize = billingPageSize
		a.billingPage.initialized = true
	}
	if a.billingPage.data.Status() == StatusIdle {
		a.loadBilling(a.billingPage.requestedPage, a.billingPage.requestedSize)
	}
}

func (a *App) submitBilling() {
	if a.phase != PhaseAuthenticated || a.billingPage.data.Status() == StatusLoading {
		return
	}
	loc := a.billingPage.view.Start.Location()
	query, _, _, err := resolveBillingQuery(billingQueryOf(a.billingPage.view), loc)
	if err != nil {
		a.billingPage.view.ValidationError = err.Error()
		return
	}
	a.billingPage.view.ValidationError = ""
	a.billingPage.query = query
	a.billingPage.requestedPage = 1
	a.billingPage.requestedSize = billingPageSize
	a.loadBilling(1, billingPageSize)
}

func (a *App) retryBilling() {
	a.loadBilling(a.billingPage.requestedPage, a.billingPage.requestedSize)
}

func (a *App) moveBilling(delta int) {
	st := &a.billingPage.data
	if st.Status() == StatusLoading || st.Status() != StatusReady {
		return
	}
	data := st.Data()
	page := data.Page.CurrentPage + delta
	if page < 1 {
		return
	}
	pages := billingTotalPages(data.Page.Total, data.Page.PageSize)
	if page > pages {
		return
	}
	if data.FilteredReady {
		data.Data = localBillingData(data.Query, data.Filtered, page, data.ReadCount, data.RangeStart, data.RangeEnd)
		st.data = data
		st.err = nil
		st.status = StatusReady
		a.billingPage.requestedPage = page
		return
	}
	a.billingPage.requestedPage = page
	a.billingPage.requestedSize = data.Page.PageSize
	a.loadBilling(page, data.Page.PageSize)
}

func (a *App) loadBilling(page, size int) {
	if a.phase != PhaseAuthenticated || !a.billingPage.initialized || a.billingPage.data.Status() == StatusLoading {
		return
	}
	if page < 1 {
		page = 1
	}
	if size < 1 || size > usageMaxPageSize {
		size = billingPageSize
	}
	query := a.billingPage.query
	loc := a.billingPage.view.Start.Location()
	scanStart := a.now()
	a.billingPage.requestedPage = page
	a.billingPage.requestedSize = size
	loadComposite(a, &a.billingPage.data, compositeLoadTimeout, func(ctx context.Context, call loadCall) (billingview.LoadData, error) {
		return a.fetchBilling(ctx, call, query, page, size, scanStart, loc)
	})
}

func (a *App) fetchBilling(ctx context.Context, call loadCall, query billingview.Query, page, size int, scanStart time.Time, loc *time.Location) (billingview.LoadData, error) {
	var result billingview.LoadData
	_, start, end, err := resolveBillingQuery(query, loc)
	if err != nil {
		return result, err
	}
	cutoff := usageCutoff(end, scanStart)
	result.Query = query
	result.RangeStart = start
	result.RangeEnd = cutoff
	if query.ServiceType != "" || query.Source != "" {
		var records []billing.UsageRecord
		if start.Before(cutoff) {
			records, err = readAllUsage(ctx, a.gateway, call, start.Format(time.RFC3339Nano), cutoff.Format(time.RFC3339Nano))
			if err != nil {
				return result, err
			}
		}
		records = usageRecordsInWindow(records, start, cutoff)
		filtered := make([]billing.UsageRecord, 0, len(records))
		for _, record := range records {
			if query.ServiceType != "" && record.ServiceType != query.ServiceType {
				continue
			}
			if query.Source != "" && record.Source != query.Source {
				continue
			}
			filtered = append(filtered, record)
		}
		result.Data = localBillingData(query, filtered, page, len(records), start, cutoff)
		result.Filtered = filtered
		result.FilteredReady = true
		return result, nil
	}

	if !start.Before(cutoff) {
		result.Data = billingview.Data{
			Query: query,
			Page: billing.Page[billing.UsageRecord]{
				CurrentPage: page,
				PageSize:    size,
			},
			Summary:    billing.SummarizeUsage(nil),
			Scope:      billingCurrentPageScope,
			RangeStart: start,
			RangeEnd:   cutoff,
		}
		return result, nil
	}
	var got billing.Page[billing.UsageRecord]
	err = call(ctx, func(ctx context.Context) error {
		var callErr error
		got, callErr = a.gateway.Usage(ctx, billing.UsageQuery{
			CurrentPage: page,
			PageSize:    size,
			StartTime:   start.Format(time.RFC3339Nano),
			EndTime:     cutoff.Format(time.RFC3339Nano),
		})
		return callErr
	})
	if err != nil {
		return result, err
	}
	got, err = normalizeUsagePage(got, page, size)
	if err != nil {
		return result, err
	}
	got.Items = usageRecordsInWindow(got.Items, start, cutoff)
	result.Data = billingview.Data{
		Query:      query,
		Page:       got,
		Summary:    billing.SummarizeUsage(got.Items),
		Scope:      billingCurrentPageScope,
		RangeStart: start,
		RangeEnd:   cutoff,
	}
	return result, nil
}

const billingCurrentPageScope = "当前页统计：仅统计本页记录，不是整个日期范围的总计"

func localBillingData(query billingview.Query, records []billing.UsageRecord, page, readCount int, start, cutoff time.Time) billingview.Data {
	page = max(1, min(page, billingTotalPages(len(records), billingPageSize)))
	from := min((page-1)*billingPageSize, len(records))
	to := min(from+billingPageSize, len(records))
	items := append([]billing.UsageRecord(nil), records[from:to]...)
	return billingview.Data{
		Query: query,
		Page: billing.Page[billing.UsageRecord]{
			Items:       items,
			Total:       len(records),
			CurrentPage: page,
			PageSize:    billingPageSize,
		},
		Summary:        billing.SummarizeUsage(records),
		Scope:          fmt.Sprintf("完整筛选统计：已读取 %d 条日期范围记录，再按服务/来源完整筛选。", readCount),
		ReadCount:      readCount,
		ClientFiltered: true,
		RangeStart:     start,
		RangeEnd:       cutoff,
	}
}

func billingTotalPages(total, size int) int {
	if total <= 0 {
		return 1
	}
	if size <= 0 {
		size = billingPageSize
	}
	return (total + size - 1) / size
}

func billingQueryOf(state billingview.State) billingview.Query {
	return billingview.Query{
		StartDate:   state.Start.Format("2006-01-02"),
		EndDate:     state.End.Format("2006-01-02"),
		ServiceType: billingServiceCode(state.Service),
		Source:      billingSourceCode(state.Source),
	}
}

func resolveBillingQuery(query billingview.Query, loc *time.Location) (billingview.Query, time.Time, time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	start, err := time.ParseInLocation("2006-01-02", query.StartDate, loc)
	if err != nil {
		return query, time.Time{}, time.Time{}, errors.New("请选择有效的起始日期")
	}
	end, err := time.ParseInLocation("2006-01-02", query.EndDate, loc)
	if err != nil {
		return query, time.Time{}, time.Time{}, errors.New("请选择有效的结束日期")
	}
	if start.After(end) {
		return query, time.Time{}, time.Time{}, errors.New("起始日期不能晚于结束日期")
	}
	days := 0
	for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
		days++
		if days > billingMaxDays {
			return query, time.Time{}, time.Time{}, fmt.Errorf("日期范围最多 %d 天，请缩小范围后重试", billingMaxDays)
		}
	}
	return query, start, end.AddDate(0, 0, 1), nil
}

func billingServiceCode(label string) string {
	switch label {
	case billingview.LLMLabel:
		return billing.ServiceTypeLLM
	case billingview.SearchLabel:
		return billing.ServiceTypeWebSearch
	case billingview.FetchLabel:
		return billing.ServiceTypeWebFetch
	case billingview.ImageLabel:
		return billing.ServiceTypeImageGen
	default:
		return ""
	}
}

func billingSourceCode(label string) string {
	switch label {
	case billingview.ClientLabel:
		return billing.SourceFlowClient
	case billingview.APILabel:
		return billing.SourceAPIKey
	default:
		return ""
	}
}

func (a *App) billingModel() billingview.Model {
	st := &a.billingPage.data
	return billingview.Model{
		Data:    st.Data().Data,
		Loading: st.Status() == StatusLoading,
		Ready:   st.Status() == StatusReady,
		HasData: st.HasData(),
		Err:     st.Err(),
	}
}

func (a *App) billingActions() billingview.Actions {
	return billingview.Actions{
		Submit: a.submitBilling,
		Retry:  a.retryBilling,
		Prev:   func() { a.moveBilling(-1) },
		Next:   func() { a.moveBilling(1) },
	}
}
