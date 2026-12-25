package models

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"flow-router/internal/domain/catalog"
)

// abbrevCount 把 token 规模缩写为 K/M：≥1000 → K，≥1000000 → M，保留
// 1 位小数并去掉尾零（128000 → 128K，16384 → 16.4K）；不足 1000 原样。
func abbrevCount(n int64) string {
	switch {
	case n >= 1000000:
		return trimDecimal(float64(n)/1000000.0).text + "M"
	case n >= 1000:
		return trimDecimal(float64(n)/1000.0).text + "K"
	default:
		return strconv.FormatInt(n, 10)
	}
}

// decimalText 是缩写中间结果，text 为去尾零后的一位小数十进制。
type decimalText struct {
	text string
}

// trimDecimal 保留 1 位小数并去掉尾零与小数点（16.0 → 16，16.4 → 16.4）。
func trimDecimal(v float64) decimalText {
	text := fmt.Sprintf("%.1f", v)
	text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	return decimalText{text: text}
}

// credit 解析十进制费率字符串并格式化展示：统一保留两位小数（1.2061 → 1.21），
// 非零但不足 0.01 的显示「<0.01」；空、非法、非有限（NaN/Inf）或负数显示「—」。
func credit(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "—"
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return "—"
	}
	if value > 0 && value < 0.005 {
		return "<0.01"
	}
	return strconv.FormatFloat(value, 'f', 2, 64)
}

// parseCredit 解析非负有限费率；非法返回 (0, false)。供「最低」比较使用。
func parseCredit(raw string) (float64, bool) {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, false
	}
	return value, true
}

// tierRangeText context_tier 档位前缀：「≤ 32K」/「> 32K」/「32K–64K」；
// 上下界都缺省（首档无界）显示「全部」。
func tierRangeText(tier catalog.Tier) string {
	switch {
	case tier.MaxContextTokens == nil && tier.MinContextTokens <= 0:
		return "全部"
	case tier.MaxContextTokens == nil:
		return "> " + abbrevCount(tier.MinContextTokens)
	case tier.MinContextTokens <= 0:
		return "≤ " + abbrevCount(*tier.MaxContextTokens)
	default:
		return abbrevCount(tier.MinContextTokens) + "–" + abbrevCount(*tier.MaxContextTokens)
	}
}

// billingModeLabel 计费模式标签：flat → 固定，context_tier → 按上下文分档，
// 未知模式原样展示。
func billingModeLabel(mode string) string {
	switch mode {
	case "flat":
		return "固定"
	case "context_tier":
		return "按上下文分档"
	default:
		return mode
	}
}

// lowestGroupIndex 返回模型最低消耗分组的下标：取每个分组第一档
// （Tiers[0]，无 Tiers 视为无穷大）的 creditInput + creditOutput 之和
// 比较，并列取目录顺序第一个；无分组返回 -1。
func lowestGroupIndex(model catalog.Model) int {
	lowest := -1
	lowestCost := math.Inf(1)
	for i, group := range model.Groups {
		cost := firstTierCost(group)
		if cost < lowestCost {
			lowestCost = cost
			lowest = i
		}
	}
	return lowest
}

// firstTierCost 分组第一档的输入+输出费率之和；无档位或费率无法解析
// 视为无穷大（不参与「最低」竞争）。
func firstTierCost(group catalog.Group) float64 {
	if len(group.Tiers) == 0 {
		return math.Inf(1)
	}
	input, okIn := parseCredit(group.Tiers[0].CreditInput)
	output, okOut := parseCredit(group.Tiers[0].CreditOutput)
	if !okIn || !okOut {
		return math.Inf(1)
	}
	return input + output
}
