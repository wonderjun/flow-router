package apikey

import (
	"fmt"
	"time"
)

// ExtractDatePart 从网关 datetime 文本提取 loc 时区的日期部分（YYYY-MM-DD）。
//
// 空串或不可解析返回空串；无时区文本按 loc 解释、带偏移文本换算到 loc，
// 避免 UTC 转换导致日期回显偏移（移植自 use-api-key-form.ts）。
func ExtractDatePart(value string, loc *time.Location) string {
	if value == "" {
		return ""
	}
	if loc == nil {
		loc = time.UTC
	}
	t, ok := parseGatewayTime(value, loc)
	if !ok {
		return ""
	}
	return t.In(loc).Format("2006-01-02")
}

// ToRFC3339 把本地日期（YYYY-MM-DD）换算为当日 23:59:59.999 的 RFC3339
// （毫秒精度，UTC 后缀，对齐 TS toISOString），确保所选日期全天有效；
// 不可解析时原样返回。
func ToRFC3339(value string, loc *time.Location) string {
	y, m, d, ok := parseDateParts(value)
	if !ok {
		return value
	}
	if loc == nil {
		loc = time.UTC
	}
	t := time.Date(y, time.Month(m), d, 23, 59, 59, int(999*time.Millisecond), loc)
	return t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
}

// parseGatewayTime 解析网关时间文本（RFC3339 优先，无时区文本按 loc）。
func parseGatewayTime(value string, loc *time.Location) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t, true
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04:05", value, loc); err == nil {
		return t, true
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", value, loc); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// parseDateParts 解析 "YYYY-MM-DD" 为年月日；非法返回 false。
// 月/日越界由 time.Date 归一化，与 JS new Date(y, m-1, d) 的宽松行为一致。
func parseDateParts(value string) (int, int, int, bool) {
	var y, m, d int
	if _, err := fmt.Sscanf(value, "%d-%d-%d", &y, &m, &d); err != nil {
		return 0, 0, 0, false
	}
	return y, m, d, true
}
