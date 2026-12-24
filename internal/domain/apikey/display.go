package apikey

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// DisplayStatus API 密钥展示状态。
type DisplayStatus string

const (
	DisplayActive  DisplayStatus = "active"  // 启用且未过期
	DisplayExpired DisplayStatus = "expired" // 启用但已过期
	DisplayRevoked DisplayStatus = "revoked" // 已吊销（含一切非 active 状态）
)

// IsApiKeyExpired 判断密钥是否已过期。
//
// TS 版本对解析失败/缺省的文本视为未过期；领域类型为 time.Time，
// 对应零值（未设置到期时间）视为未过期。
func IsApiKeyExpired(key Key, now time.Time) bool {
	if key.ExpireAt.IsZero() {
		return false
	}
	return key.ExpireAt.Before(now)
}

// ResolveStatus 解析密钥展示状态：非 active 一律已吊销；启用但过期为
// expired；否则 active。
func ResolveStatus(key Key, now time.Time) DisplayStatus {
	if key.Status != StatusActive {
		return DisplayRevoked
	}
	if IsApiKeyExpired(key, now) {
		return DisplayExpired
	}
	return DisplayActive
}

// UsagePercent 积分用量百分比（供用量细条，0–100 整数）。
//
// 上限为有效正数时返回 (百分比, true)；无/非法/零上限返回 (0, false)
// 表示不限额（对齐 TS null）。负用量钳到 0，超用钳到 100。
func UsagePercent(key Key) (int, bool) {
	if key.CreditLimit == nil || strings.TrimSpace(*key.CreditLimit) == "" {
		return 0, false
	}
	limit, err := strconv.ParseFloat(strings.TrimSpace(*key.CreditLimit), 64)
	if err != nil || math.IsNaN(limit) || math.IsInf(limit, 0) || limit <= 0 {
		return 0, false
	}
	used, _ := strconv.ParseFloat(strings.TrimSpace(key.CreditUsed), 64)
	if math.IsNaN(used) || math.IsInf(used, 0) {
		used = 0
	}
	pct := int(math.Round(used / limit * 100))
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct, true
}
