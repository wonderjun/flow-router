package billing

import "testing"

func TestResolvePlanState(t *testing.T) {
	cases := []struct {
		name         string
		planIndex    int
		currentIndex int
		isFocused    bool
		want         PlanState
	}{
		{"当前档位为 current", 3, 3, false, PlanStateCurrent},
		{"当前档优先于焦点标记", 3, 3, true, PlanStateCurrent},
		{"低于当前档为 lower", 0, 3, false, PlanStateLower},
		{"次低档为 lower", 2, 3, false, PlanStateLower},
		{"高于当前档的焦点档为 focused", 2, 1, true, PlanStateFocused},
		{"低于当前档的焦点档回落 lower", 1, 3, true, PlanStateLower},
		{"非焦点非当前为 idle", 2, 1, false, PlanStateIdle},
		{"未登录时焦点档为 focused", 1, -1, true, PlanStateFocused},
		{"未登录时非焦点为 idle", 0, -1, false, PlanStateIdle},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolvePlanState(tc.planIndex, tc.currentIndex, tc.isFocused)
			if got != tc.want {
				t.Fatalf("ResolvePlanState(%d,%d,%v) = %q, want %q",
					tc.planIndex, tc.currentIndex, tc.isFocused, got, tc.want)
			}
		})
	}
}

func TestResolveCtaLabel(t *testing.T) {
	cases := []struct {
		name   string
		state  PlanState
		hasSub bool
		want   string
	}{
		{"current", PlanStateCurrent, true, "当前方案"},
		{"lower", PlanStateLower, true, "暂不支持降档"},
		{"focused 已订阅", PlanStateFocused, true, "升级到 Lite"},
		{"idle 未订阅", PlanStateIdle, false, "订阅 Lite"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveCtaLabel(tc.state, "Lite", tc.hasSub)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMapRemotePlans(t *testing.T) {
	planItem := func(mut func(*Plan)) Plan {
		p := Plan{
			PlanCode:        PlanCodeLite,
			PlanName:        "Lite",
			PriceCents:      990,
			CreditsPerCycle: "0",
			Status:          "active",
		}
		mut(&p)
		return p
	}
	t.Run("priceCents 转元并保留推荐标记与远端特性", func(t *testing.T) {
		views := MapRemotePlans([]Plan{planItem(func(p *Plan) {
			p.PlanCode = PlanCodeLite
			p.PlanName = "Lite"
			p.PriceCents = 3990
			p.CreditsPerCycle = "100"
			p.Features = []string{"AI 生图能力"}
			p.Recommended = true
		})})
		v := views[0]
		if v.Code != PlanCodeLite || v.Name != "Lite" || v.Price != 39.9 || v.Credits != 100 ||
			!v.Recommended || v.Features[0] != "AI 生图能力" {
			t.Fatalf("got %+v", v)
		}
	})
	t.Run("features 为空回退兜底特性表", func(t *testing.T) {
		views := MapRemotePlans([]Plan{planItem(func(p *Plan) { p.Features = nil })})
		want := FallbackFeatures(PlanCodeLite)
		if len(views[0].Features) != len(want) {
			t.Fatalf("got %v, want %v", views[0].Features, want)
		}
		for i := range want {
			if views[0].Features[i] != want[i] {
				t.Fatalf("feature[%d] = %q, want %q", i, views[0].Features[i], want[i])
			}
		}
	})
	t.Run("未知档位回落兜底特性且推荐为 false", func(t *testing.T) {
		views := MapRemotePlans([]Plan{planItem(func(p *Plan) { p.PlanCode = "mystery" })})
		want := FallbackFeatures(PlanCodeLite)
		if len(views[0].Features) != len(want) || views[0].Recommended {
			t.Fatalf("got %+v", views[0])
		}
	})
	t.Run("creditsPerCycle 非法值归零", func(t *testing.T) {
		views := MapRemotePlans([]Plan{planItem(func(p *Plan) { p.CreditsPerCycle = "oops" })})
		if views[0].Credits != 0 {
			t.Fatalf("got %v, want 0", views[0].Credits)
		}
	})
}

func TestMapRemotePacks(t *testing.T) {
	packs := MapRemotePacks([]Pack{
		{PackName: "加油包 100", Credits: "100", PriceCents: 2500, Status: "active", SortOrder: 1},
	})
	if len(packs) != 1 || packs[0].Name != "加油包 100" || packs[0].Credits != 100 || packs[0].Price != 25 {
		t.Fatalf("got %+v", packs)
	}
}

func TestFallbackFeaturesIndependentCopy(t *testing.T) {
	a := FallbackFeatures(PlanCodeLite)
	a[0] = "篡改"
	if FallbackFeatures(PlanCodeLite)[0] == "篡改" {
		t.Fatal("应返回副本而非共享底层数组")
	}
}
