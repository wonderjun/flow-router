package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"flow-router/internal/domain/billing"
	"flow-router/internal/ports"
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
	a.loadBilling(a.billingPage.requestedPage, a.billingPage.requestedSize)
}

func (a *App) submitBilling() {
	if a.phase != PhaseAuthenticated || a.billingPage.data.Status() == StatusLoading {
		return
	}
	loc := a.billingPage.view.Start.Location()
	query, _, _, err := resolveBillingQuery(billingQueryOf(a.billingPage.view), loc)
	if err != nil {
		a.billingPage.view.Toast.ShowError(err.Error())
		return
	}
	a.billingPage.view.Toast.Clear()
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
		filteredQuery := data.Query.ServiceType != "" || data.Query.Source != ""
		data.Data = localBillingData(data.Query, data.Filtered, page, data.ReadCount, filteredQuery, data.RangeStart, data.RangeEnd)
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

// fetchBilling 读取日期范围内的完整用量（无筛选也全量，与筛选路径同口径），
// 聚合统计覆盖整个范围，翻页全部本地完成，FilteredReady 恒为 true。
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
	var records []billing.UsageRecord
	if start.Before(cutoff) {
		records, err = readAllUsage(ctx, a.gateway, call, start.Format(time.RFC3339Nano), cutoff.Format(time.RFC3339Nano))
		if err != nil {
			return result, err
		}
	}
	records = usageRecordsInWindow(records, start, cutoff)
	readCount := len(records)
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
	filteredQuery := query.ServiceType != "" || query.Source != ""
	result.Data = localBillingData(query, filtered, page, readCount, filteredQuery, start, cutoff)
	result.Filtered = filtered
	result.FilteredReady = true
	return result, nil
}

func localBillingData(query billingview.Query, records []billing.UsageRecord, page, readCount int, filteredQuery bool, start, cutoff time.Time) billingview.Data {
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
		Summary:    billing.SummarizeUsage(records),
		Scope:      billingScopeText(readCount, filteredQuery),
		ReadCount:  readCount,
		RangeStart: start,
		RangeEnd:   cutoff,
	}
}

// billingScopeText 统计口径说明：整个日期范围完整统计；读取条数触及
// usageMaxRecords 上限时明确披露统计不含更早记录。
func billingScopeText(readCount int, filteredQuery bool) string {
	text := fmt.Sprintf("完整日期范围统计：已读取 %d 条记录。", readCount)
	if filteredQuery {
		text = fmt.Sprintf("完整筛选统计：已读取 %d 条日期范围记录，再按服务/来源完整筛选。", readCount)
	}
	if readCount >= usageMaxRecords {
		text += fmt.Sprintf("已达 %d 条上限，统计不含更早记录。", usageMaxRecords)
	}
	return text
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

// 用量读取与自然日窗口助手：账单页与总览页共用同一套分页围栏、窗口换算
// 与截止裁剪口径。

const (
	usageMaxPageSize = 100
	usageMaxRecords  = 10000
)

var errUsageIncomplete = errors.New("用量读取未完成，请缩小日期范围后重试")

// naturalDay 取 t 在 loc 时区的自然日零点；所有日期窗口跨日都用 AddDate，
// 不使用 24 小时加法，以保留夏令时切换日的实际时长。
func naturalDay(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// recentNaturalWindow 返回包含 today 在内、连续 days 个本地自然日的半开区间。
func recentNaturalWindow(now time.Time, days int, loc *time.Location) (time.Time, time.Time) {
	today := naturalDay(now, loc)
	return today.AddDate(0, 0, -(days - 1)), today.AddDate(0, 0, 1)
}

// readAllUsage 读取日期区间内的完整分页结果。单页最多 100，读取上限
// 10,000 条；总量变化、回显异常、空页中断或超过上限均明确失败，绝不把
// 部分结果伪装成完整聚合。每页经绑定会话的 call 独立限时与认证重试。
func readAllUsage(ctx context.Context, gw ports.Gateway, call loadCall, start, end string) ([]billing.UsageRecord, error) {
	records := make([]billing.UsageRecord, 0)
	expectedTotal := -1
	seenPages := make(map[string]bool)
	maxPages := usageMaxRecords / usageMaxPageSize
	for page := 1; page <= maxPages; page++ {
		if err := ctx.Err(); err != nil {
			return records, err
		}
		var got billing.Page[billing.UsageRecord]
		err := call(ctx, func(ctx context.Context) error {
			var callErr error
			got, callErr = gw.Usage(ctx, billing.UsageQuery{
				CurrentPage: page,
				PageSize:    usageMaxPageSize,
				StartTime:   start,
				EndTime:     end,
			})
			return callErr
		})
		if err != nil {
			return records, err
		}
		got, err = normalizeUsagePage(got, page, usageMaxPageSize)
		if err != nil {
			return records, err
		}
		if expectedTotal < 0 {
			expectedTotal = got.Total
		}
		if got.Total != expectedTotal {
			return records, errors.New("用量分页总量发生变化，请缩小范围后重试")
		}
		if got.Total > usageMaxRecords {
			return records, fmt.Errorf("查询结果超过 %d 条，请缩小日期范围后重试", usageMaxRecords)
		}
		if len(got.Items) > usageMaxRecords-len(records) {
			return records, fmt.Errorf("查询结果超过 %d 条，请缩小日期范围后重试", usageMaxRecords)
		}
		fingerprint := usagePageFingerprint(got.Items)
		if len(got.Items) > 0 && seenPages[fingerprint] {
			return records, errors.New("用量分页重复返回同一页，请缩小范围后重试")
		}
		seenPages[fingerprint] = true
		records = append(records, got.Items...)
		if len(records) > got.Total {
			return records, errors.New("用量分页条数超过回显总量，请缩小范围后重试")
		}
		if len(records) == got.Total {
			return records, nil
		}
		if len(got.Items) == 0 {
			return records, errUsageIncomplete
		}
	}
	return records, errUsageIncomplete
}

// normalizeUsagePage 校验并归一网关分页回显。空响应允许零值回显（便于空态
// 与既有端口替身）；有数据时必须回显正页码与 1–100 的生效页大小。
func normalizeUsagePage(page billing.Page[billing.UsageRecord], requestedPage, requestedSize int) (billing.Page[billing.UsageRecord], error) {
	if page.Total < 0 || len(page.Items) > page.Total {
		return page, errors.New("用量分页回显异常，请重试")
	}
	if page.CurrentPage < 0 || page.PageSize < 0 || page.PageSize > usageMaxPageSize {
		return page, errors.New("用量分页回显异常，请重试")
	}
	if page.CurrentPage > 0 && page.CurrentPage != requestedPage {
		return page, errors.New("用量分页页码与请求不一致，请重试")
	}
	if page.CurrentPage == 0 {
		if page.Total != 0 || len(page.Items) != 0 {
			return page, errors.New("用量分页缺少生效页码，请重试")
		}
		page.CurrentPage = requestedPage
	}
	if page.PageSize == 0 {
		if page.Total != 0 || len(page.Items) != 0 {
			return page, errors.New("用量分页缺少生效页大小，请重试")
		}
		page.PageSize = requestedSize
	}
	if page.PageSize < 1 || page.PageSize > usageMaxPageSize || len(page.Items) > page.PageSize {
		return page, errors.New("用量分页回显异常，请重试")
	}
	return page, nil
}

// usagePageFingerprint 为分页进度诊断保留稳定签名，避免异常网关反复返回
// 同一页时被误认为完整读取。
func usagePageFingerprint(records []billing.UsageRecord) string {
	var b strings.Builder
	for _, r := range records {
		b.WriteString(r.RequestID)
		b.WriteByte('\x00')
		b.WriteString(strconv.FormatInt(r.RequestAt.UnixNano(), 10))
		b.WriteByte('\x00')
	}
	return b.String()
}

// usageCutoff 把所选半开区间截止夹到扫描开始时刻；历史结束日仍含全天。
func usageCutoff(end, scanStart time.Time) time.Time {
	if scanStart.Before(end) {
		return scanStart
	}
	return end
}

// usageRecordsInWindow 在本地再执行一次半开区间围栏，避免异常分页响应
// 把扫描开始后产生或处于截止点的记录带入聚合与最近列表。
func usageRecordsInWindow(records []billing.UsageRecord, start, end time.Time) []billing.UsageRecord {
	if !start.Before(end) {
		return nil
	}
	filtered := make([]billing.UsageRecord, 0, len(records))
	for _, record := range records {
		if !record.RequestAt.Before(start) && record.RequestAt.Before(end) {
			filtered = append(filtered, record)
		}
	}
	return filtered
}
