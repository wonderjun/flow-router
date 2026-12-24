package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

func TestOverviewRestoreAggregatesEveryPageAcrossDST(t *testing.T) {
	h := newHarness(t)
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	h.now = time.Date(2026, 3, 9, 12, 0, 0, 0, loc)
	start, end := recentNaturalWindow(h.now, 14, loc)
	if got, want := start.Format(time.RFC3339), "2026-02-24T00:00:00-08:00"; got != want {
		t.Fatalf("start = %s, want %s", got, want)
	}
	if got, want := end.Format(time.RFC3339), "2026-03-10T00:00:00-07:00"; got != want {
		t.Fatalf("end = %s, want %s", got, want)
	}
	dstDay := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
	if got := dstDay.AddDate(0, 0, 1).Sub(dstDay); got != 23*time.Hour {
		t.Fatalf("DST day length = %v, want 23h", got)
	}

	expires := h.now.AddDate(0, 0, 5)
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) {
		return billing.Balance{
			Balance: "3",
			Entitlement: member.Entitlement{
				PlanCode: member.PlanCodeFree, IsTrial: true, ExpireAt: expires.Format(time.RFC3339),
			},
			Subscription: &member.Subscription{PlanName: "Free", ExpireAt: expires.Format("2006-01-02 15:04:05")},
			Grants: []billing.Grant{{
				GrantID: "grant-register", SourceType: "register", CreditsGranted: "5", CreditsRemaining: "3", ExpireAt: &expires,
			}},
		}, nil
	}
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) {
		return billing.CreditSummary{Balance: "3", TotalCredits: "5", UsedCredits: "2", LifetimeGrantedCredits: "999"}, nil
	}
	records := make([]billing.UsageRecord, 0, 207)
	for i := 0; i < 101; i++ {
		record := b3Records(start.Add(time.Duration(i+1)*time.Minute), 1)[0]
		record.RequestID = fmt.Sprintf("start-%03d", i)
		records = append(records, record)
	}
	for i := 0; i < 100; i++ {
		record := b3Records(dstDay.Add(time.Duration(i+1)*time.Minute), 1)[0]
		record.RequestID = fmt.Sprintf("dst-%03d", i)
		records = append(records, record)
	}
	for i := 0; i < 4; i++ {
		record := b3Records(h.now.Add(-time.Duration(i+1)*time.Hour), 1)[0]
		record.RequestID = fmt.Sprintf("today-%03d", i)
		records = append(records, record)
	}
	before := b3Records(start, 1)[0]
	before.RequestID = "before-start"
	atEnd := b3Records(end, 1)[0]
	atEnd.RequestID = "at-end"
	atEnd.RequestAt = end
	atCutoff := b3Records(h.now, 1)[0]
	atCutoff.RequestID = "at-cutoff"
	atCutoff.RequestAt = h.now
	afterCutoff := b3Records(h.now.Add(time.Hour), 1)[0]
	afterCutoff.RequestID = "after-cutoff"
	records = append(records, before, atEnd, atCutoff, afterCutoff)
	queries := recordB3Queries(t, h, records, 100)

	h.startAuthenticated()
	data := h.a.overviewPage.data.Data()
	if h.a.overviewPage.data.Status() != StatusReady {
		t.Fatalf("overview status = %v, err = %v", h.a.overviewPage.data.Status(), h.a.overviewPage.data.Err())
	}
	if len(*queries) != 3 {
		t.Fatalf("usage calls = %d, want 3", len(*queries))
	}
	for i, q := range *queries {
		if q.CurrentPage != i+1 || q.PageSize != 100 || q.StartTime != start.Format(time.RFC3339Nano) || q.EndTime != h.now.Format(time.RFC3339Nano) {
			t.Fatalf("query[%d] = %+v", i, q)
		}
	}
	if !data.WindowEnd.Equal(end) || !data.UsageEnd.Equal(h.now) {
		t.Fatalf("selected end=%v cutoff=%v", data.WindowEnd, data.UsageEnd)
	}
	if len(data.Days) != 14 || data.Days[0].Total != 101 || data.Days[12].Total != 100 || data.Days[13].Total != 4 {
		t.Fatalf("unexpected day aggregation: %+v", data.Days)
	}
	for _, index := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11} {
		if data.Days[index].Total != 0 {
			t.Fatalf("empty day %d was not zero-filled: %+v", index, data.Days[index])
		}
	}
	if len(data.Recent) != 5 {
		t.Fatalf("recent count = %d, want 5", len(data.Recent))
	}
	if data.Credits.TotalCredits != "5" || data.Credits.LifetimeGrantedCredits != "999" {
		t.Fatalf("credits snapshot = %+v", data.Credits)
	}
	if len(data.Grants) != 1 || data.Grants[0].SourceType != "register" {
		t.Fatalf("effective grants = %+v", data.Grants)
	}
	for _, text := range []string{"体验会员", "可用积分余额", "当前订阅周期额度", "有效积分批次 / 赠送来源", "注册赠送"} {
		if !h.tt.HasText(text) {
			t.Fatalf("missing overview text %q: %q", text, h.tt.Texts())
		}
	}
	h.tt.Frame()
	h.tt.Frame()
	if len(*queries) != 3 {
		t.Fatal("render frames repeated overview IO")
	}
}

func TestOverviewLaterPage401RetriesOnlyThatPage(t *testing.T) {
	h := newHarness(t)
	h.now = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h.withSaveRecorder()
	records := b3Records(h.now, 101)
	balanceCalls, creditCalls := 0, 0
	usageCalls := map[int]int{}
	var sentTokens []string
	var queries []billing.UsageQuery
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) {
		balanceCalls++
		return billing.Balance{Balance: "8"}, nil
	}
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) {
		creditCalls++
		return billing.CreditSummary{Balance: "8"}, nil
	}
	h.gw.UsageFunc = func(ctx context.Context, q billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
		usageCalls[q.CurrentPage]++
		queries = append(queries, q)
		sentTokens = append(sentTokens, ports.AccessTokenFrom(ctx))
		if q.CurrentPage == 2 && usageCalls[2] == 1 {
			return billing.Page[billing.UsageRecord]{}, ports.NewUnauthenticatedError(5004, "后页令牌过期", "")
		}
		return serveB3Usage(records, q, 100), nil
	}
	h.startAuthenticated()
	if h.a.overviewPage.data.Status() != StatusReady || h.a.overviewPage.data.Err() != nil {
		t.Fatalf("overview status=%v err=%v", h.a.overviewPage.data.Status(), h.a.overviewPage.data.Err())
	}
	if balanceCalls != 1 || creditCalls != 1 || usageCalls[1] != 1 || usageCalls[2] != 2 || len(queries) != 3 {
		t.Fatalf("balance=%d credits=%d usage=%v queries=%+v", balanceCalls, creditCalls, usageCalls, queries)
	}
	if queries[1] != queries[2] {
		t.Fatalf("后页重试改变了查询: %+v vs %+v", queries[1], queries[2])
	}
	wantTokens := []string{h.tokens.Token, h.tokens.Token, h.tokens2.Token}
	for i, want := range wantTokens {
		if sentTokens[i] != want {
			t.Fatalf("sent token[%d]=%q want=%q", i, sentTokens[i], want)
		}
	}
	assertCounts(t, h.calls, map[string]int{"refresh": 1, "save": 1})
}

func TestOverviewOldSessionStopsBeforeNextPageAndCannotUseNewTokens(t *testing.T) {
	h := newHarness(t)
	h.now = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	records := b3Records(h.now, 101)
	newTokens := ports.Tokens{Token: "new-account-access", RefreshToken: "new-account-refresh"}
	usageCalls, refreshCalls := 0, 0
	h.gw.UsageFunc = func(context.Context, billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
		usageCalls++
		h.a.beginSession()
		h.a.storeTokens(newTokens)
		h.a.resetPageState()
		return serveB3Usage(records, billing.UsageQuery{CurrentPage: 1, PageSize: 100}, 100), nil
	}
	h.gw.RefreshFunc = func(context.Context, string) (ports.Tokens, error) {
		refreshCalls++
		return h.tokens2, nil
	}
	h.startAuthenticated()
	if usageCalls != 1 || refreshCalls != 0 {
		t.Fatalf("旧会话继续分页/刷新: usage=%d refresh=%d", usageCalls, refreshCalls)
	}
	if got, ok := h.a.loadTokens(); !ok || got != newTokens {
		t.Fatalf("旧会话改写了新账号令牌: %+v loaded=%v", got, ok)
	}
	if h.a.overviewPage.data.Status() != StatusIdle || h.a.overviewPage.data.HasData() {
		t.Fatalf("旧会话结果落入新账号页面: %+v", h.a.overviewPage.data)
	}
}

func TestOverviewLaterPageFailureDoesNotPublishPartialData(t *testing.T) {
	h := newHarness(t)
	h.now = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) {
		return billing.Balance{Balance: "8"}, nil
	}
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) {
		return billing.CreditSummary{Balance: "8"}, nil
	}
	h.gw.UsageFunc = func(_ context.Context, q billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
		if q.CurrentPage == 1 {
			return billing.Page[billing.UsageRecord]{
				Items: b3Records(h.now, 1), Total: 2, CurrentPage: 1, PageSize: 100,
			}, nil
		}
		return billing.Page[billing.UsageRecord]{}, ports.NewUnavailableError(errors.New("offline"))
	}
	h.startAuthenticated()
	data := h.a.overviewPage.data.Data()
	if h.a.overviewPage.data.Status() != StatusError || h.a.overviewPage.data.HasData() {
		t.Fatalf("failure state=%v hasData=%v", h.a.overviewPage.data.Status(), h.a.overviewPage.data.HasData())
	}
	if data.Balance != "" || data.Credits.Balance != "" || len(data.Days) != 0 || len(data.Recent) != 0 || !data.WindowStart.IsZero() {
		t.Fatalf("后页失败提交了部分数据: %+v", data)
	}
}

func TestOverviewMidnightKeepsTodayBucketAndExcludesCutoff(t *testing.T) {
	h := newHarness(t)
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	h.now = time.Date(2026, 3, 9, 0, 0, 0, 0, loc)
	before := b3Records(h.now.Add(-time.Second), 1)[0]
	before.RequestID = "before-midnight"
	atCutoff := b3Records(h.now, 1)[0]
	atCutoff.RequestID = "at-midnight"
	atCutoff.RequestAt = h.now
	queries := recordB3Queries(t, h, []billing.UsageRecord{before, atCutoff}, 100)
	h.startAuthenticated()
	data := h.a.overviewPage.data.Data()
	if len(*queries) != 1 || (*queries)[0].EndTime != h.now.Format(time.RFC3339Nano) {
		t.Fatalf("midnight query = %+v", *queries)
	}
	if len(data.Days) != 14 || data.Days[12].Total != 1 || data.Days[13].Total != 0 {
		t.Fatalf("midnight buckets = %+v", data.Days)
	}
	if len(data.Recent) != 1 || data.Recent[0].RequestID != before.RequestID {
		t.Fatalf("cutoff record leaked into recent: %+v", data.Recent)
	}
}

func TestLoginSuccessLoadsOverviewOnce(t *testing.T) {
	h := newHarness(t)
	h.goAnonymous()
	balanceCalls := 0
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) {
		balanceCalls++
		return billing.Balance{Balance: "12", Entitlement: member.Entitlement{PlanCode: member.PlanCodeFree}}, nil
	}
	h.a.Login("demo", "demo123")
	h.runAll()
	if balanceCalls != 1 || h.a.overviewPage.data.Status() != StatusReady {
		t.Fatalf("login overview calls=%d status=%v", balanceCalls, h.a.overviewPage.data.Status())
	}
	h.tt.Frame()
	h.tt.Frame()
	if balanceCalls != 1 {
		t.Fatal("login landing page repeated overview IO")
	}
}

func TestOverviewFailureRetry(t *testing.T) {
	h := newHarness(t)
	calls := 0
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) {
		calls++
		if calls == 1 {
			return billing.Balance{}, ports.NewUnavailableError(errors.New("offline"))
		}
		return billing.Balance{Balance: "8", Entitlement: member.Entitlement{PlanCode: member.PlanCodeFree}}, nil
	}
	h.startAuthenticated()
	if h.a.overviewPage.data.Status() != StatusError || !h.tt.HasText("总览加载失败") {
		t.Fatalf("failure not visible: status=%v texts=%q", h.a.overviewPage.data.Status(), h.tt.Texts())
	}
	_ = h.tt.Click("重试")
	h.tt.Frame()
	if !h.tt.HasText("正在加载会员与用量数据") || h.tt.HasText("总览加载失败") {
		t.Fatalf("retry did not enter a clean loading state: %q", h.tt.Texts())
	}
	h.runAll()
	if calls != 2 || h.a.overviewPage.data.Status() != StatusReady {
		t.Fatalf("retry calls=%d status=%v err=%v", calls, h.a.overviewPage.data.Status(), h.a.overviewPage.data.Err())
	}
	if !h.tt.HasText("8") {
		t.Fatalf("retry data not rendered: %q", h.tt.Texts())
	}
}
