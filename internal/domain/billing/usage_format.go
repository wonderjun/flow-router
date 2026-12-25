package billing

import (
	"strconv"
	"strings"
	"time"
)

// FormatRequestAtTime 格式化请求时刻为 MM-DD HH:mm（按 loc 展示）。
func FormatRequestAtTime(t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	local := t.In(loc)
	_, month, day := local.Date()
	hour, minute, _ := local.Clock()
	return pad2(int(month)) + "-" + pad2(day) + " " + pad2(hour) + ":" + pad2(minute)
}

// FormatCredits 将展示级 float64 汇总格式化为普通十进制，最多四位小数。
// 不使用科学记数；末尾零省略，负零归一为 0。行级账本字符串应原样展示。
func FormatCredits(value float64) string {
	text := strconv.FormatFloat(value, 'f', 4, 64)
	if strings.Contains(text, ".") {
		text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	}
	if text == "-0" {
		return "0"
	}
	return text
}

// FormatCount 千分位计数格式化，如 373070 → "373,070"；负值带符号分组。
func FormatCount(n int64) string {
	text := strconv.FormatInt(n, 10)
	digits := strings.TrimPrefix(text, "-")
	if len(digits) <= 3 {
		return text
	}
	groups := make([]string, 0, 4)
	for len(digits) > 3 {
		groups = append([]string{digits[len(digits)-3:]}, groups...)
		digits = digits[:len(digits)-3]
	}
	groups = append([]string{digits}, groups...)
	joined := strings.Join(groups, ",")
	if strings.HasPrefix(text, "-") {
		return "-" + joined
	}
	return joined
}

// serviceTypeLabels 服务类型中文映射（兜底；网关已下发 serviceTypeLabel 时优先用下发值）。
var serviceTypeLabels = map[string]string{
	ServiceTypeLLM:       "LLM",
	ServiceTypeWebSearch: "搜索",
	ServiceTypeWebFetch:  "网页",
	ServiceTypeImageGen:  "图片生成",
}

// ServiceTypeLabel 服务类型中文标签；未知类型原样返回（含空串）。
func ServiceTypeLabel(serviceType string) string {
	if label, ok := serviceTypeLabels[serviceType]; ok {
		return label
	}
	return serviceType
}

// sourceLabels 消费来源中文映射。
var sourceLabels = map[string]string{
	SourceFlowClient: "客户端",
	SourceAPIKey:     "API",
}

// SourceLabel 消费来源中文标签；未知来源原样返回。
func SourceLabel(source string) string {
	if label, ok := sourceLabels[source]; ok {
		return label
	}
	return source
}

// pad2 两位补零。
func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}
