package member

import (
	"testing"
	"time"
)

// entitlementInput 对齐 vitest 的 input() 工厂：已登录 + 余额 100 + 免费态快照。
func entitlementInput(overrides func(*EntitlementInput)) EntitlementInput {
	in := EntitlementInput{
		IsAuthenticated: true,
		Balance:         "100",
		Entitlement:     &Entitlement{PlanCode: PlanCodeFree},
	}
	if overrides != nil {
		overrides(&in)
	}
	return in
}

// liteEntitlement Lite 档矩阵摘录（与网关契约 tierEntitlements 对齐：image_gen + pack_purchase + rpm 50）。
func liteEntitlement() *Entitlement {
	return &Entitlement{
		PlanCode: PlanCodeLite,
		Features: map[string]bool{FeatureImageGen: true, FeaturePackPurchase: true},
		Limits:   map[string]int64{LimitRPM: 50},
	}
}

func TestCanFeature(t *testing.T) {
	in := func(mut func(*EntitlementInput)) EntitlementInput {
		return entitlementInput(mut)
	}
	t.Run("矩阵授予的功能已登录即放行, 与积分余额无关", func(t *testing.T) {
		lite := entitlementInput(func(i *EntitlementInput) { i.Entitlement = liteEntitlement() })
		if !CanFeature(lite, FeatureImageGen) {
			t.Fatal("lite 应授予 image_gen")
		}
		zero := entitlementInput(func(i *EntitlementInput) {
			i.Balance = "0"
			i.Entitlement = liteEntitlement()
		})
		if !CanFeature(zero, FeaturePackPurchase) {
			t.Fatal("余额为 0 不影响矩阵授予")
		}
		if CanFeature(entitlementInput(nil), FeatureImageGen) {
			t.Fatal("免费态不应授予 image_gen")
		}
		if CanFeature(entitlementInput(nil), FeaturePackPurchase) {
			t.Fatal("免费态不应授予 pack_purchase")
		}
	})
	t.Run("访客即使带矩阵也不放行", func(t *testing.T) {
		guest := in(func(i *EntitlementInput) {
			i.IsAuthenticated = false
			i.Entitlement = liteEntitlement()
		})
		if CanFeature(guest, FeatureImageGen) {
			t.Fatal("访客不应放行")
		}
	})
	t.Run("尚未获取 entitlement 快照按保守免费态判定", func(t *testing.T) {
		nilEnt := in(func(i *EntitlementInput) { i.Entitlement = nil })
		if CanFeature(nilEnt, FeatureImageGen) || CanFeature(nilEnt, FeaturePackPurchase) {
			t.Fatal("无快照应全拒")
		}
	})
}

// trialSpecAt 对齐 vitest 的固定参考时刻 2026-06-10T12:00:00Z。
var trialSpecAt = time.Date(2026, time.June, 10, 12, 0, 0, 0, time.UTC)

func trialInput(expiresAt string) EntitlementInput {
	return entitlementInput(func(i *EntitlementInput) {
		i.Entitlement = &Entitlement{
			PlanCode: PlanCodeFree,
			IsTrial:  true,
			ExpireAt: expiresAt,
		}
	})
}

func TestTrialState(t *testing.T) {
	t.Run("isTrial + 到期日在未来 → active", func(t *testing.T) {
		// 2 天 1 小时后到期
		if got := TrialState(trialInput("2026-06-12T13:00:00Z"), trialSpecAt); got != TrialActive {
			t.Fatalf("got %q, want active", got)
		}
	})
	t.Run("isTrial + 到期日已过 → expired", func(t *testing.T) {
		if got := TrialState(trialInput("2026-06-01T00:00:00Z"), trialSpecAt); got != TrialExpired {
			t.Fatalf("got %q, want expired", got)
		}
	})
	t.Run("非体验来源 → none", func(t *testing.T) {
		cases := []struct {
			name string
			in   EntitlementInput
		}{
			{"付费档非 trial", entitlementInput(func(i *EntitlementInput) { i.Entitlement = liteEntitlement() })},
			{"未登录", func() EntitlementInput {
				in := trialInput("2026-06-20T12:00:00Z")
				in.IsAuthenticated = false
				return in
			}()},
			{"缺 entitlement", entitlementInput(func(i *EntitlementInput) { i.Entitlement = nil })},
			{"缺 expiresAt", trialInput("")},
			{"非法日期", trialInput("not-a-date")},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := TrialState(tc.in, trialSpecAt); got != TrialNone {
					t.Fatalf("got %q, want none", got)
				}
			})
		}
	})
}

func TestTrialDaysLeft(t *testing.T) {
	t.Run("剩余天数向上取整", func(t *testing.T) {
		// 2 天 1 小时后到期 → 3 天
		if got := TrialDaysLeft(trialInput("2026-06-12T13:00:00Z"), trialSpecAt); got != 3 {
			t.Fatalf("got %d, want 3", got)
		}
	})
	t.Run("到期当天最小为 1", func(t *testing.T) {
		// 还剩 1 小时
		if got := TrialDaysLeft(trialInput("2026-06-10T13:00:00Z"), trialSpecAt); got != 1 {
			t.Fatalf("got %d, want 1", got)
		}
	})
	t.Run("非 active 状态为 0 (对应 TS null)", func(t *testing.T) {
		if got := TrialDaysLeft(trialInput("2026-06-01T00:00:00Z"), trialSpecAt); got != 0 {
			t.Fatalf("expired got %d, want 0", got)
		}
		if got := TrialDaysLeft(entitlementInput(nil), trialSpecAt); got != 0 {
			t.Fatalf("none got %d, want 0", got)
		}
	})
}

// TestHasActivePaidSubscription 生效付费订阅判定：网关对到期付费档仍回传
// planCode（过期身份保留），「已有订阅」必须同时满足付费档位且 expireAt 在未来。
func TestHasActivePaidSubscription(t *testing.T) {
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		ent  *Entitlement
		want bool
	}{
		{"nil", nil, false},
		{"空档位", &Entitlement{}, false},
		{"free", &Entitlement{PlanCode: PlanCodeFree, ExpireAt: "2026-12-09T12:00:00Z"}, false},
		{"体验 free 未到期", &Entitlement{PlanCode: PlanCodeFree, IsTrial: true, ExpireAt: "2026-12-09T12:00:00Z"}, false},
		{"付费未到期", &Entitlement{PlanCode: PlanCodePro, ExpireAt: "2026-12-09T12:00:00Z"}, true},
		{"付费已到期", &Entitlement{PlanCode: PlanCodePro, ExpireAt: "2026-11-28T12:00:00Z"}, false},
		{"恰好到期", &Entitlement{PlanCode: PlanCodePro, ExpireAt: "2026-11-29T20:00:00Z"}, false},
		{"目录下架的付费档未到期仍算", &Entitlement{PlanCode: "legacy", ExpireAt: "2026-12-09T12:00:00Z"}, true},
		{"付费档缺 expireAt", &Entitlement{PlanCode: PlanCodePro}, false},
		{"付费档 expireAt 非法", &Entitlement{PlanCode: PlanCodePro, ExpireAt: "2026-12-09 12:00:00"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HasActivePaidSubscription(tc.ent, now); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
