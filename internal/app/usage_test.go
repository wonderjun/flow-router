package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"flow-router/internal/domain/billing"
)

func TestReadAllUsageAbnormalPaginationGuards(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 14)
	records := b3Records(start.Add(24*time.Hour), 101)
	first := serveB3Usage(records, billing.UsageQuery{CurrentPage: 1, PageSize: 100}, 100)
	second := serveB3Usage(records, billing.UsageQuery{CurrentPage: 2, PageSize: 100}, 100)
	repeated := first
	repeated.CurrentPage = 2
	overflow := second
	overflow.Items = append(append([]billing.UsageRecord(nil), second.Items...), second.Items...)

	tests := []struct {
		name    string
		pages   []billing.Page[billing.UsageRecord]
		wantErr string
	}{
		{
			name: "too many records",
			pages: []billing.Page[billing.UsageRecord]{{
				Items: first.Items[:1], Total: usageMaxRecords + 1, CurrentPage: 1, PageSize: 100,
			}},
			wantErr: "超过 10000 条",
		},
		{
			name:    "incomplete empty page",
			pages:   []billing.Page[billing.UsageRecord]{first, {Total: 101, CurrentPage: 2, PageSize: 100}},
			wantErr: errUsageIncomplete.Error(),
		},
		{
			name:    "repeated page",
			pages:   []billing.Page[billing.UsageRecord]{first, repeated},
			wantErr: "重复返回同一页",
		},
		{
			name:    "more rows than total",
			pages:   []billing.Page[billing.UsageRecord]{first, overflow},
			wantErr: "超过回显总量",
		},
		{
			name: "missing echo",
			pages: []billing.Page[billing.UsageRecord]{{
				Items: first.Items[:1], Total: 1,
			}},
			wantErr: "缺少生效页码",
		},
		{
			name: "total changed",
			pages: []billing.Page[billing.UsageRecord]{first, {
				Items: second.Items, Total: 102, CurrentPage: 2, PageSize: 100,
			}},
			wantErr: "总量发生变化",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			calls := 0
			h.gw.UsageFunc = func(context.Context, billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
				page := tt.pages[min(calls, len(tt.pages)-1)]
				calls++
				return page, nil
			}
			_, err := readAllUsage(context.Background(), h.gw, func(ctx context.Context, fn func(context.Context) error) error {
				return fn(ctx)
			}, start.Format(time.RFC3339), end.Format(time.RFC3339))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
			}
			if tt.name == "incomplete empty page" && !errors.Is(err, errUsageIncomplete) {
				t.Fatalf("incomplete sentinel lost: %v", err)
			}
		})
	}
}
