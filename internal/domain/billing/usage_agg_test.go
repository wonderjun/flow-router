package billing

import (
	"testing"
	"time"
)

func TestSummarizeUsage(t *testing.T) {
	mk := func(id string, status, billed, credits string, in, out, cr, cw int64) UsageRecord {
		return UsageRecord{
			RequestID: id, Status: status, BilledCredits: billed, CreditsTotal: credits,
			InputTokens: in, OutputTokens: out, CacheReadTokens: cr, CacheWriteTokens: cw,
		}
	}
	records := []UsageRecord{
		mk("a", UsageStatusSuccess, "0.5", "1.5", 100, 50, 10, 5),
		mk("b", UsageStatusFailed, "0", "0", 0, 0, 0, 0),
		mk("c", UsageStatusSuccess, "2.25", "4.5", 200, 150, 20, 10),
		mk("d", UsageStatusSuccess, "bad", "oops", 1, 2, 3, 4),
	}
	s := SummarizeUsage(records)
	if s.RequestCount != 4 {
		t.Fatalf("RequestCount = %d, want 4", s.RequestCount)
	}
	if s.FailedCount != 1 {
		t.Fatalf("FailedCount = %d, want 1", s.FailedCount)
	}
	if s.TotalBilledCredits != 2.75 {
		t.Fatalf("TotalBilledCredits = %v, want 2.75", s.TotalBilledCredits)
	}
	// a:165 b:0 c:380 d:10 → 555
	if s.TotalTokens != 555 {
		t.Fatalf("TotalTokens = %d, want 555", s.TotalTokens)
	}
	if s.TotalInputTokens != 301 || s.TotalOutputTokens != 202 || s.TotalCacheReadTokens != 33 || s.TotalCacheWriteTokens != 19 {
		t.Fatalf("token 分项 = in %d out %d cr %d cw %d", s.TotalInputTokens, s.TotalOutputTokens, s.TotalCacheReadTokens, s.TotalCacheWriteTokens)
	}
	if s.TotalCredits != 6 {
		t.Fatalf("TotalCredits = %v, want 6", s.TotalCredits)
	}
	t.Run("空列表为零值汇总", func(t *testing.T) {
		s := SummarizeUsage(nil)
		if s.RequestCount != 0 || s.FailedCount != 0 || s.TotalBilledCredits != 0 || s.TotalTokens != 0 {
			t.Fatalf("got %+v", s)
		}
		if s.TotalCredits != 0 || s.TotalInputTokens != 0 || s.TotalOutputTokens != 0 || s.TotalCacheReadTokens != 0 || s.TotalCacheWriteTokens != 0 {
			t.Fatalf("got %+v", s)
		}
	})
}

func TestCacheHitRate(t *testing.T) {
	mk := func(id string, status, billed string, in, out, cr, cw int64) UsageRecord {
		return UsageRecord{
			RequestID: id, Status: status, BilledCredits: billed, CreditsTotal: "0",
			InputTokens: in, OutputTokens: out, CacheReadTokens: cr, CacheWriteTokens: cw,
		}
	}
	t.Run("正常计算", func(t *testing.T) {
		s := SummarizeUsage([]UsageRecord{
			mk("a", UsageStatusSuccess, "0", 100, 0, 50, 50),
		})
		rate, ok := s.CacheHitRate()
		if !ok {
			t.Fatal("expected computable rate")
		}
		if rate != 0.25 { // 50 ÷ (100+50+50)
			t.Fatalf("rate = %v, want 0.25", rate)
		}
	})
	t.Run("分母为零不可计算", func(t *testing.T) {
		s := SummarizeUsage([]UsageRecord{
			mk("a", UsageStatusSuccess, "0", 0, 999, 0, 0),
		})
		if rate, ok := s.CacheHitRate(); ok || rate != 0 {
			t.Fatalf("rate=%v ok=%v, want (0,false)", rate, ok)
		}
		if _, ok := (UsageSummary{}).CacheHitRate(); ok {
			t.Fatal("zero summary should not be computable")
		}
	})
	t.Run("输出 token 不计入分母", func(t *testing.T) {
		s := SummarizeUsage([]UsageRecord{
			mk("a", UsageStatusSuccess, "0", 0, 100000, 0, 0),
		})
		if _, ok := s.CacheHitRate(); ok {
			t.Fatal("only output tokens should not produce a rate")
		}
	})
}

func TestCreditsByDay(t *testing.T) {
	loc := time.UTC
	rec := func(at time.Time, billed string) UsageRecord {
		return UsageRecord{RequestAt: at, BilledCredits: billed}
	}
	start := time.Date(2026, 10, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 10, 4, 0, 0, 0, 0, loc)
	records := []UsageRecord{
		rec(time.Date(2026, 10, 1, 8, 0, 0, 0, loc), "1.5"),
		rec(time.Date(2026, 10, 2, 9, 30, 0, 0, loc), "0.25"),
		rec(time.Date(2026, 10, 2, 23, 0, 0, 0, loc), "0.75"),
		rec(time.Date(2026, 10, 4, 12, 0, 0, 0, loc), "2"),
		rec(time.Date(2026, 9, 30, 12, 0, 0, 0, loc), "99"), // 范围外不计
		rec(time.Date(2026, 10, 5, 12, 0, 0, 0, loc), "99"), // 范围外不计
	}

	days := CreditsByDay(records, start, end, loc)
	want := []struct {
		label string
		total float64
	}{
		{"2026-10-01", 1.5},
		{"2026-10-02", 1.0},
		{"2026-10-03", 0}, // 无记录补零
		{"2026-10-04", 2},
	}
	if len(days) != len(want) {
		t.Fatalf("want %d 天, got %d: %+v", len(want), len(days), days)
	}
	for i, w := range want {
		if days[i].Label != w.label || days[i].Total != w.total {
			t.Fatalf("day[%d] = %+v, want %v", i, days[i], w)
		}
	}
	t.Run("非 UTC 时区按 loc 自然日分桶", func(t *testing.T) {
		cst := time.FixedZone("CST", 8*3600)
		// 区间取 CST 的 10-01..10-02 两个自然日；
		// UTC 2026-10-01T20:00 = CST 10-02 04:00，应计入 CST 的 10-02 而非 10-01。
		start := time.Date(2026, 10, 1, 0, 0, 0, 0, cst)
		end := time.Date(2026, 10, 2, 0, 0, 0, 0, cst)
		days := CreditsByDay([]UsageRecord{
			rec(time.Date(2026, 10, 1, 20, 0, 0, 0, time.UTC), "3"),
		}, start, end, cst)
		if len(days) != 2 {
			t.Fatalf("want 2 天, got %+v", days)
		}
		if days[0].Label != "2026-10-01" || days[0].Total != 0 {
			t.Fatalf("day0 = %+v", days[0])
		}
		if days[1].Label != "2026-10-02" || days[1].Total != 3 {
			t.Fatalf("day1 = %+v", days[1])
		}
	})
	t.Run("end 早于 start 返回空", func(t *testing.T) {
		days := CreditsByDay(nil, end, start, loc)
		if len(days) != 0 {
			t.Fatalf("got %+v", days)
		}
	})
	t.Run("非法 billed 按零贡献", func(t *testing.T) {
		days := CreditsByDay([]UsageRecord{rec(start, "oops")}, start, start, loc)
		if days[0].Total != 0 {
			t.Fatalf("got %v", days[0].Total)
		}
	})
}
