package app

import (
	"context"
	"fmt"
	"sort"
	"testing"
	"time"

	"flow-router/internal/domain/billing"
)

func b3Records(now time.Time, count int) []billing.UsageRecord {
	records := make([]billing.UsageRecord, 0, count)
	for i := 0; i < count; i++ {
		service := billing.ServiceTypeWebSearch
		if i%2 == 0 {
			service = billing.ServiceTypeLLM
		}
		source := billing.SourceFlowClient
		if i%3 == 0 {
			source = billing.SourceAPIKey
		}
		records = append(records, billing.UsageRecord{
			RequestID:     fmt.Sprintf("req-%04d", i),
			ModelName:     "模型 " + fmt.Sprint(i),
			RequestAt:     now.Add(-time.Duration(i+1) * time.Minute),
			ServiceType:   service,
			Source:        source,
			Status:        billing.UsageStatusSuccess,
			CreditsTotal:  "2",
			BilledCredits: "1",
			InputTokens:   int64(10 + i),
			OutputTokens:  int64(5),
		})
	}
	return records
}

func serveB3Usage(records []billing.UsageRecord, q billing.UsageQuery, cap int) billing.Page[billing.UsageRecord] {
	var start, end time.Time
	if q.StartTime != "" {
		start, _ = time.Parse(time.RFC3339, q.StartTime)
	}
	if q.EndTime != "" {
		end, _ = time.Parse(time.RFC3339, q.EndTime)
	}
	filtered := make([]billing.UsageRecord, 0, len(records))
	for _, record := range records {
		if !start.IsZero() && record.RequestAt.Before(start) {
			continue
		}
		if !end.IsZero() && !record.RequestAt.Before(end) {
			continue
		}
		filtered = append(filtered, record)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if !filtered[i].RequestAt.Equal(filtered[j].RequestAt) {
			return filtered[i].RequestAt.After(filtered[j].RequestAt)
		}
		return filtered[i].RequestID > filtered[j].RequestID
	})
	page, size := q.CurrentPage, q.PageSize
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 20
	}
	if cap > 0 && size > cap {
		size = cap
	}
	from := min((page-1)*size, len(filtered))
	to := min(from+size, len(filtered))
	return billing.Page[billing.UsageRecord]{
		Items:       append([]billing.UsageRecord(nil), filtered[from:to]...),
		Total:       len(filtered),
		CurrentPage: page,
		PageSize:    size,
	}
}

func recordB3Queries(t *testing.T, h *harness, records []billing.UsageRecord, cap int) *[]billing.UsageQuery {
	t.Helper()
	queries := make([]billing.UsageQuery, 0)
	h.gw.UsageFunc = func(_ context.Context, q billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
		queries = append(queries, q)
		return serveB3Usage(records, q, cap), nil
	}
	return &queries
}
