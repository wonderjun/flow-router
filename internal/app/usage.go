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
)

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
