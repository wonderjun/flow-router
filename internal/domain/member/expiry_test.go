package member

import (
	"testing"
	"time"
)

// expirySpecAt 对齐 vitest 的固定参考时刻 2026-09-30T12:00:00（本地语义，
// 测试用固定时区以隔离机器时区）。
var expirySpecAt = time.Date(2026, time.September, 30, 12, 0, 0, 0, time.UTC)

func daysPtr(d int) *int { return &d }

func TestResolveMemberExpiry(t *testing.T) {
	loc := time.UTC
	cases := []struct {
		name      string
		expiresAt string
		want      ExpiryInfo
	}{
		{"缺失回落 --", "", ExpiryInfo{Label: "--", Tone: ExpiryNormal}},
		{"空白回落 --", "  ", ExpiryInfo{Label: "--", Tone: ExpiryNormal}},
		{"不可解析回落 --", "not-a-date", ExpiryInfo{Label: "--", Tone: ExpiryNormal}},
		{"空格分隔格式按 ISO 解析", "2026-10-15 12:00:00",
			ExpiryInfo{Days: daysPtr(15), Label: "15 天", Tone: ExpiryNormal}},
		{"30 天为 normal", "2026-10-30T12:00:00",
			ExpiryInfo{Days: daysPtr(30), Label: "30 天", Tone: ExpiryNormal}},
		{"7 天为 warning", "2026-10-07T12:00:00",
			ExpiryInfo{Days: daysPtr(7), Label: "7 天", Tone: ExpiryWarning}},
		{"2 天为 warning", "2026-10-02T12:00:00",
			ExpiryInfo{Days: daysPtr(2), Label: "2 天", Tone: ExpiryWarning}},
		{"1 天为 danger", "2026-10-01T12:00:00",
			ExpiryInfo{Days: daysPtr(1), Label: "1 天", Tone: ExpiryDanger}},
		{"当天为 0 天 danger", "2026-09-30T12:00:00",
			ExpiryInfo{Days: daysPtr(0), Label: "0 天", Tone: ExpiryDanger}},
		{"已过期为 danger (days 为负)", "2026-09-28T12:00:00",
			ExpiryInfo{Days: daysPtr(-2), Label: "已过期", Tone: ExpiryDanger}},
		{"RFC3339 带偏移按偏移换算", "2026-10-30T20:00:00+08:00",
			ExpiryInfo{Days: daysPtr(30), Label: "30 天", Tone: ExpiryNormal}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveMemberExpiry(tc.expiresAt, expirySpecAt, loc)
			if got.Label != tc.want.Label || got.Tone != tc.want.Tone {
				t.Fatalf("label/tone = %q/%q, want %q/%q", got.Label, got.Tone, tc.want.Label, tc.want.Tone)
			}
			switch {
			case tc.want.Days == nil && got.Days != nil:
				t.Fatalf("days = %d, want nil", *got.Days)
			case tc.want.Days != nil && (got.Days == nil || *got.Days != *tc.want.Days):
				t.Fatalf("days = %v, want %d", got.Days, *tc.want.Days)
			}
		})
	}
}

// TestResolveMemberExpiryNoMachineTZ 用相隔 8 小时的两个时区验证：
// 无时区文本按 loc 解释，标签不受机器/传入时区影响；带偏移文本则换算后一致。
func TestResolveMemberExpiryNoMachineTZ(t *testing.T) {
	utc := time.UTC
	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, time.September, 30, 12, 0, 0, 0, utc)

	// 无时区文本：两个时区各自解释，剩余天数一致。
	for _, loc := range []*time.Location{utc, cst} {
		info := ResolveMemberExpiry("2026-10-15 12:00:00", now, loc)
		if info.Label != "15 天" || info.Tone != ExpiryNormal {
			t.Fatalf("loc %v: got %q/%q, want 15 天/normal", loc, info.Label, info.Tone)
		}
	}

	// 同一时刻在两个时区展示：带偏移的 RFC3339 换算到 loc 后标签一致。
	ascii := ResolveMemberExpiry("2026-10-01T04:00:00Z", now, utc)
	cstInfo := ResolveMemberExpiry("2026-10-01T12:00:00+08:00", now, cst)
	if ascii.Label != cstInfo.Label || ascii.Tone != cstInfo.Tone {
		t.Fatalf("同时刻标签不一致: %q/%q vs %q/%q",
			ascii.Label, ascii.Tone, cstInfo.Label, cstInfo.Tone)
	}
}
