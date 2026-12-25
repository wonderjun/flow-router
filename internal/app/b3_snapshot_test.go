package app

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
)

// TestB3Snapshots 生成总览/消耗账单在深浅色、默认与最小窗口下的确定快照。
// FLOW_ROUTER_SNAPSHOTS_DIR 未设置时跳过；不访问真实网关或用户目录。
func TestB3Snapshots(t *testing.T) {
	dir := os.Getenv("FLOW_ROUTER_SNAPSHOTS_DIR")
	if dir == "" {
		t.Skip("FLOW_ROUTER_SNAPSHOTS_DIR 未设置，跳过 B3 快照渲染")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dark := range []bool{false, true} {
		for _, size := range []struct{ width, height int }{{1440, 960}, {1200, 780}, {960, 640}} {
			h := newB3SnapshotHarness(t, dark, size.width, size.height)
			theme := "light"
			if dark {
				theme = "dark"
			}
			prefix := fmt.Sprintf("b3-%s-%dx%d", theme, size.width, size.height)
			writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-overview.png"))
			if size.width >= 1200 {
				h.tt.Scroll(900, 500, 0, 620)
				h.tt.Frame()
				writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-overview-detail.png"))
			} else {
				h.tt.Scroll(900, 500, 0, 180)
				h.tt.Frame()
				writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-overview-cutoff.png"))
				h.tt.Scroll(900, 500, 0, -180)
				h.tt.Frame()
			}
			h.a.navigate(RouteBilling)
			h.runAll()
			if !h.tt.HasText("用量记录") || !h.tt.HasText("查询条件") {
				t.Fatalf("账单快照前置失败: %q", h.tt.Texts())
			}
			writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-billing.png"))

			// 中文日历弹层：点击起始日打开，月份标题与星期表头均为简体中文。
			if size.width == 1200 && !dark {
				h.tt.SetLocale("zh-Hans")
				h.tt.Frame()
				field := dateInputAt(t, h.tt, 0)
				if err := h.tt.Click(field.Value); err != nil {
					t.Fatalf("无法打开日期弹层: %v", err)
				}
				h.tt.Frame()
				if !h.tt.HasText("2026年11月") {
					t.Fatalf("中文日历弹层未渲染: %q", h.tt.Texts())
				}
				writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-billing-datepopup.png"))
			}
		}
	}
}

func TestB3MinimumWindowsScrollToPrimaryContent(t *testing.T) {
	h := newB3SnapshotHarness(t, false, 960, 640)
	h.tt.Scroll(800, 420, 0, 620)
	h.tt.Frame()
	main, ok := h.tt.AccessByRole(ui.RoleMain, "页面内容")
	if !ok {
		t.Fatal("minimum window lost main content region")
	}
	grants, ok := h.tt.Find("有效积分批次 / 赠送来源")
	if !ok || grants.Y < main.Bounds.Y || grants.Y+grants.H > float32(640) {
		t.Fatalf("overview did not scroll to grant batches: rect=%+v main=%+v", grants, main.Bounds)
	}
	h.a.navigate(RouteBilling)
	h.runAll()
	h.tt.Scroll(800, 420, 0, 360)
	h.tt.Frame()
	row, ok := h.tt.Find("Claude Sonnet")
	if !ok || row.Y < main.Bounds.Y || row.Y+row.H > float32(640) {
		t.Fatalf("billing did not scroll to records: rect=%+v main=%+v", row, main.Bounds)
	}
}

func assertB3TextFitsMain(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	main, ok := tt.AccessByRole(ui.RoleMain, "页面内容")
	if !ok {
		t.Fatal("missing main content region")
	}
	rect, ok := tt.Find(text)
	if !ok {
		t.Fatalf("missing cutoff text %q: %q", text, tt.Texts())
	}
	if rect.X < main.Bounds.X-0.5 || rect.X+rect.W > main.Bounds.X+main.Bounds.W+0.5 {
		t.Fatalf("cutoff text overflowed minimum width: text=%+v main=%+v", rect, main.Bounds)
	}
}

func newB3SnapshotHarness(t *testing.T, dark bool, width, height int) *harness {
	t.Helper()
	h := newHarness(t)
	h.a.router.Transition = ui.TransitionNone
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	h.now = time.Date(2026, 11, 29, 12, 0, 0, 0, loc)
	expires := h.now.AddDate(0, 0, 10)
	packExpiry := h.now.AddDate(1, 0, 0)
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) {
		return billing.Balance{
			Balance: "397.5",
			Entitlement: member.Entitlement{
				PlanCode: member.PlanCodePro, ExpireAt: expires.Format(time.RFC3339),
				Features: map[string]bool{member.FeatureImageGen: true}, Limits: map[string]int64{member.LimitRPM: 240},
			},
			Subscription: &member.Subscription{PlanName: "Pro", PlanCode: member.PlanCodePro, ExpireAt: expires.Format("2006-01-02 15:04:05")},
			Grants: []billing.Grant{
				{GrantID: "cycle", SourceType: "subscription_cycle", CreditsGranted: "500", CreditsRemaining: "327.5", GrantedAt: h.now.AddDate(0, 0, -20), ExpireAt: &expires},
				{GrantID: "promo", SourceType: "promotion", CreditsGranted: "20", CreditsRemaining: "20", GrantedAt: h.now.AddDate(0, 0, -4), ExpireAt: &expires},
				{GrantID: "pack", SourceType: "pack_purchase", CreditsGranted: "100", CreditsRemaining: "50", GrantedAt: h.now.AddDate(0, 0, -2), ExpireAt: &packExpiry},
			},
		}, nil
	}
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) {
		return billing.CreditSummary{Balance: "397.5", TotalCredits: "500", UsedCredits: "102.5", LifetimeGrantedCredits: "1500"}, nil
	}
	records := snapshotUsageRecords(h.now)
	h.gw.UsageFunc = func(_ context.Context, q billing.UsageQuery) (billing.Page[billing.UsageRecord], error) {
		return serveB3Usage(records, q, 100), nil
	}
	_ = h.store.Save(context.Background(), h.tokens)
	h.a.Start()
	h.runAll()
	if h.a.overviewPage.data.Status() != StatusReady {
		t.Fatalf("总览快照加载失败: %v", h.a.overviewPage.data.Err())
	}
	h.tt.SetDark(dark)
	h.tt.SetSize(width, height)
	// 快照代表生产：生产装配固定应用语言为简体中文（main.go
	// configureAppLanguage），headless Tester 默认无语言，控件内建文案
	// 与日期输入格式会落到英文/美式，与真实用户所见不符。
	h.tt.SetLocale("zh-Hans")
	h.tt.Frame()
	assertShellLayout(t, h.tt, width, height)
	return h
}

func snapshotUsageRecords(now time.Time) []billing.UsageRecord {
	records := make([]billing.UsageRecord, 0, 180)
	services := []string{billing.ServiceTypeLLM, billing.ServiceTypeLLM, billing.ServiceTypeWebSearch, billing.ServiceTypeWebFetch, billing.ServiceTypeImageGen}
	models := []string{"Claude Sonnet", "GPT-4o", "网页搜索", "网页获取", "Flow 生图"}
	for day := 13; day >= 0; day-- {
		base := now.AddDate(0, 0, -day)
		count := 5 + day%4
		for i := 0; i < count; i++ {
			service := services[(day+i)%len(services)]
			source := billing.SourceFlowClient
			if (day+i)%3 == 0 {
				source = billing.SourceAPIKey
			}
			status := billing.UsageStatusSuccess
			settlement := billing.SettlementSettled
			billed := 0.12 + float64((day*7+i)%13)/20
			if (day*count+i)%17 == 0 {
				status, settlement, billed = billing.UsageStatusFailed, billing.SettlementNoUsage, 0
			}
			records = append(records, billing.UsageRecord{
				RequestID: fmt.Sprintf("shot-%02d-%02d", day, i), ModelName: models[(day+i)%len(models)],
				RequestAt: base.Add(-time.Duration(i+1)*37*time.Minute - time.Duration(day)*time.Second),
				LatencyMs: int64(420 + i*173), Status: status, Stream: i%2 == 0,
				InputTokens: int64(820 + i*211), OutputTokens: int64(160 + i*37), CacheReadTokens: int64(i * 29),
				CreditsTotal: fmt.Sprintf("%.4f", billed+0.03), BilledCredits: fmt.Sprintf("%.4f", billed),
				ServiceType: service, Source: source, SettlementStatus: settlement,
			})
		}
	}
	return records
}

func writeB3Snapshot(t *testing.T, tt interface{ Image() *image.RGBA }, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
	t.Logf("已写 B3 快照 %s", path)
}
