package apikey

import (
	"testing"
	"time"
)

var dateCST = time.FixedZone("CST", 8*3600)

func TestExtractDatePart(t *testing.T) {
	t.Run("空串与不可解析返回空", func(t *testing.T) {
		if got := ExtractDatePart("", dateCST); got != "" {
			t.Fatalf("got %q", got)
		}
		if got := ExtractDatePart("garbage", dateCST); got != "" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("无时区文本按 loc 解释, 避免 UTC 转换偏移", func(t *testing.T) {
		// CST 的 10-15 23:30 若按 UTC 取日期会错成 10-15 之前的 UTC 日期偏移场景；
		// 这里无时区文本直接按 loc 解释。
		if got := ExtractDatePart("2026-10-15 23:30:00", dateCST); got != "2026-10-15" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("带偏移文本换算到 loc 取日期", func(t *testing.T) {
		// UTC 2026-10-01T20:00 = CST 2026-10-02 04:00。
		if got := ExtractDatePart("2026-10-01T20:00:00Z", dateCST); got != "2026-10-02" {
			t.Fatalf("got %q", got)
		}
		if got := ExtractDatePart("2026-10-01T20:00:00Z", time.UTC); got != "2026-10-01" {
			t.Fatalf("got %q", got)
		}
	})
}

func TestToRFC3339(t *testing.T) {
	t.Run("本地日期换算为当日结束时刻 (毫秒精度 UTC)", func(t *testing.T) {
		// CST 的 10-15 23:59:59.999 = UTC 15:59:59.999Z。
		got := ToRFC3339("2026-10-15", dateCST)
		if got != "2026-10-15T15:59:59.999Z" {
			t.Fatalf("got %q", got)
		}
		if got := ToRFC3339("2026-10-15", time.UTC); got != "2026-10-15T23:59:59.999Z" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("不可解析原样返回", func(t *testing.T) {
		if got := ToRFC3339("not-a-date", dateCST); got != "not-a-date" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("跨年归一化与 JS new Date 一致", func(t *testing.T) {
		if got := ToRFC3339("2026-12-31", dateCST); got != "2026-12-31T15:59:59.999Z" {
			t.Fatalf("got %q", got)
		}
	})
}
