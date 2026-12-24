package member

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// ExpiryTone 会员有效期提醒色调。
type ExpiryTone string

const (
	ExpiryNormal  ExpiryTone = "normal"  // 常规
	ExpiryWarning ExpiryTone = "warning" // 7 天内到期
	ExpiryDanger  ExpiryTone = "danger"  // 1 天内或已过期
)

// ExpiryInfo 会员有效期展示信息。
type ExpiryInfo struct {
	// Days 剩余天数（向上取整，已过期为负）；缺失或不可解析为 nil。
	Days *int
	// Label 展示文本：`N 天` / `已过期` / `--`。
	Label string
	// Tone 提醒色调。
	Tone ExpiryTone
}

// ResolveMemberExpiry 解析会员有效期（账号概览会员证的临期/过期提醒）。
//
// expiresAt 为网关返回的到期文本（RFC3339 或 "2006-01-02 15:04:05" 空格分隔
// 展示格式）；loc 仅用于解释无时区文本，RFC3339 文本自带时区偏移，
// 因此结果不依赖机器时区。缺失或不可解析回落 `--` / normal。
func ResolveMemberExpiry(expiresAt string, now time.Time, loc *time.Location) ExpiryInfo {
	fallback := ExpiryInfo{Label: "--", Tone: ExpiryNormal}
	raw := strings.TrimSpace(expiresAt)
	if raw == "" {
		return fallback
	}
	t, ok := parseExpiryText(raw, loc)
	if !ok {
		return fallback
	}
	days := int(math.Ceil(float64(t.Sub(now)) / float64(24*time.Hour)))
	if days < 0 {
		return ExpiryInfo{Days: &days, Label: "已过期", Tone: ExpiryDanger}
	}
	tone := ExpiryNormal
	switch {
	case days <= 1:
		tone = ExpiryDanger
	case days <= 7:
		tone = ExpiryWarning
	}
	return ExpiryInfo{Days: &days, Label: strconv.Itoa(days) + " 天", Tone: tone}
}

// parseExpiryText 解析到期文本：RFC3339 优先（自带时区）；空格分隔格式
// 归一为 ISO 后按 loc 解释（对齐 TS `replace(' ', 'T')` 行为）。
func parseExpiryText(raw string, loc *time.Location) (time.Time, bool) {
	if strings.Contains(raw, " ") {
		raw = strings.Replace(raw, " ", "T", 1)
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, true
	}
	if loc == nil {
		loc = time.UTC
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04:05", raw, loc); err == nil {
		return t, true
	}
	return time.Time{}, false
}
