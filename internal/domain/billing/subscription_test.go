package billing

import (
	"reflect"
	"testing"

	"flow-router/internal/domain/member"
)

func subscriptionPlansForTest() []Plan {
	return []Plan{
		{PlanID: "max", PlanCode: PlanCodeMax, PlanName: "Max", Status: "active", SortOrder: 40, PriceCents: 19990, CreditsPerCycle: "1000"},
		{PlanID: "pro", PlanCode: PlanCodePro, PlanName: "Pro", Status: "active", SortOrder: 30, PriceCents: 11990, CreditsPerCycle: "500", Recommended: true},
		{PlanID: "lite", PlanCode: PlanCodeLite, PlanName: "Lite", Status: "active", SortOrder: 10, PriceCents: 3990, CreditsPerCycle: "100"},
		{PlanID: "standard", PlanCode: PlanCodeStandard, PlanName: "Standard", Status: "active", SortOrder: 20, PriceCents: 5990, CreditsPerCycle: "200"},
		{PlanID: "free", PlanCode: PlanCodeFree, PlanName: "Free", Status: "active", SortOrder: 0},
		{PlanID: "disabled", PlanCode: PlanCodeMax, PlanName: "Disabled", Status: "disabled", SortOrder: 50},
		{PlanID: "unknown", PlanCode: "enterprise", PlanName: "Enterprise", Status: "active", SortOrder: 60},
	}
}

func TestResolveSubscriptionPlansStatesAndOrdering(t *testing.T) {
	ent := &member.Entitlement{PlanCode: member.PlanCodePro}
	plans := ResolveSubscriptionPlans(subscriptionPlansForTest(), ent)
	if len(plans) != 4 {
		t.Fatalf("want four paid plans, got %+v", plans)
	}
	wantCodes := []string{PlanCodeLite, PlanCodeStandard, PlanCodePro, PlanCodeMax}
	wantStates := []PlanState{PlanStateLower, PlanStateLower, PlanStateCurrent, PlanStateIdle}
	wantLabels := []string{"暂不支持降档", "暂不支持降档", "当前方案", "升级到 Max"}
	wantPayable := []bool{false, false, false, true}
	for i, plan := range plans {
		if plan.Code != wantCodes[i] || plan.State != wantStates[i] || plan.CtaLabel != wantLabels[i] || plan.Payable != wantPayable[i] {
			t.Fatalf("plan %d = %+v", i, plan)
		}
	}
	if plans[3].Price != 199.9 || plans[3].Credits != 1000 {
		t.Fatalf("integer-cent/credit projection wrong: %+v", plans[3])
	}
}

func TestResolveSubscriptionPlansTrialIsNotPaymentPlan(t *testing.T) {
	for _, ent := range []*member.Entitlement{nil, {PlanCode: member.PlanCodeFree, IsTrial: true}} {
		plans := ResolveSubscriptionPlans(subscriptionPlansForTest(), ent)
		if len(plans) != 4 {
			t.Fatalf("trial/free catalog must still contain four paid plans: %+v", plans)
		}
		for i, plan := range plans {
			if !plan.Payable || plan.CtaLabel != "订阅 "+plan.Name || plan.State == PlanStateCurrent || plan.State == PlanStateLower {
				t.Fatalf("trial plan %d = %+v", i, plan)
			}
		}
	}
	if got := ResolveSubscriptionPlans(nil, nil); len(got) != 0 {
		t.Fatalf("empty remote catalog must not fabricate plans: %+v", got)
	}
}

func TestResolveSubscriptionPacksUsesEntitlementNotBalance(t *testing.T) {
	remote := []Pack{
		{PackID: "p3", PackName: "加油包 1000", Credits: "1000", PriceCents: 19900, Status: "active", SortOrder: 30},
		{PackID: "p1", PackName: "加油包 100", Credits: "100", PriceCents: 2500, Status: "active", SortOrder: 10},
		{PackID: "off", PackName: "停用包", Status: "disabled", SortOrder: 20},
		{PackID: "p2", PackName: "加油包 300", Credits: "300", PriceCents: 6500, Status: "active", SortOrder: 20},
	}
	trial := member.EntitlementInput{IsAuthenticated: true, Balance: "999999", Entitlement: &member.Entitlement{
		PlanCode: member.PlanCodeFree, IsTrial: true, Features: map[string]bool{},
	}}
	locked := ResolveSubscriptionPacks(remote, trial)
	if len(locked) != 3 || locked[0].Name != "加油包 100" || locked[2].Name != "加油包 1000" {
		t.Fatalf("pack filtering/sorting wrong: %+v", locked)
	}
	for _, pack := range locked {
		if pack.Purchasable || pack.CtaLabel != "暂不可增购" {
			t.Fatalf("balance must not grant trial pack permission: %+v", pack)
		}
	}
	paid := trial
	paid.Entitlement = &member.Entitlement{PlanCode: member.PlanCodeLite, Features: map[string]bool{member.FeaturePackPurchase: true}}
	for _, pack := range ResolveSubscriptionPacks(remote, paid) {
		if !pack.Purchasable || pack.CtaLabel != "增购 "+pack.Name {
			t.Fatalf("entitled pack CTA wrong: %+v", pack)
		}
	}
	if got := ResolveSubscriptionPacks(nil, paid); !reflect.DeepEqual(got, []SubscriptionPack{}) {
		t.Fatalf("empty remote catalog must not fabricate packs: %+v", got)
	}
}
