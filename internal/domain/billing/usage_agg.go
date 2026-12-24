package billing

import (
	"strconv"
	"time"
)

// UsageSummary 用量记录列表的展示级汇总（总览页）。
// 求和按 float64 进行（展示口径），不引入 decimal 库；需要更高精度的
// 对账场景应以网关汇总接口为准。
type UsageSummary struct {
	// RequestCount 记录条数。
	RequestCount int
	// FailedCount 状态为 failed 的条数。
	FailedCount int
	// TotalBilledCredits 实扣积分合计（BilledCredits 逐条解析，非法按 0）。
	TotalBilledCredits float64
	// TotalTokens token 合计（输入 + 输出 + 缓存读 + 缓存写）。
	TotalTokens int64
}

// SummarizeUsage 汇总一批用量记录。
func SummarizeUsage(records []UsageRecord) UsageSummary {
	var s UsageSummary
	for _, r := range records {
		s.RequestCount++
		if r.Status == UsageStatusFailed {
			s.FailedCount++
		}
		if v, err := strconv.ParseFloat(r.BilledCredits, 64); err == nil {
			s.TotalBilledCredits += v
		}
		s.TotalTokens += r.InputTokens + r.OutputTokens + r.CacheReadTokens + r.CacheWriteTokens
	}
	return s
}

// DayCredits 单日实扣积分合计。
type DayCredits struct {
	// Label 日期（loc 时区的 YYYY-MM-DD）。
	Label string
	// Total 当日实扣积分合计。
	Total float64
}

// CreditsByDay 统计 [start, end] 日期范围内逐日实扣积分。
//
// 范围两端均含（按 loc 的自然日零点截断，而非 UTC 24h 对齐）；无记录的
// 日补零；end 早于 start 返回空切片。loc 为 nil 时按 UTC 分桶。
func CreditsByDay(records []UsageRecord, start, end time.Time, loc *time.Location) []DayCredits {
	if loc == nil {
		loc = time.UTC
	}
	first := dayStart(start, loc)
	last := dayStart(end, loc)
	if last.Before(first) {
		return []DayCredits{}
	}

	totals := make(map[string]float64)
	for _, r := range records {
		key := dayStart(r.RequestAt, loc).Format("2006-01-02")
		v, err := strconv.ParseFloat(r.BilledCredits, 64)
		if err == nil {
			totals[key] += v
		}
	}

	days := make([]DayCredits, 0, 8)
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		label := d.Format("2006-01-02")
		days = append(days, DayCredits{Label: label, Total: totals[label]})
	}
	return days
}

// dayStart 取 t 在 loc 时区的自然日零点。
func dayStart(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}
