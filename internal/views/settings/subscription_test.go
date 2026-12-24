package settings

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
)

func subscriptionModelForTest(ent member.Entitlement) SubscriptionModel {
	return SubscriptionModel{
		Balance: billing.Balance{Balance: "999999", Entitlement: ent, Subscription: &member.Subscription{
			PlanCode: ent.PlanCode, PlanName: memberPlanName(ent.PlanCode, nil, nil), ExpireAt: "2026-12-09 20:00:00",
		}},
		Credits: billing.CreditSummary{Balance: "999999", TotalCredits: "500", UsedCredits: "102.5", LifetimeGrantedCredits: "1500"},
		Plans: []billing.Plan{
			{PlanCode: member.PlanCodeMax, PlanName: "Max", Status: "active", SortOrder: 40, PriceCents: 19990, CreditsPerCycle: "1000"},
			{PlanCode: member.PlanCodePro, PlanName: "Pro", Status: "active", SortOrder: 30, PriceCents: 11990, CreditsPerCycle: "500", Recommended: true},
			{PlanCode: member.PlanCodeLite, PlanName: "Lite", Status: "active", SortOrder: 10, PriceCents: 3990, CreditsPerCycle: "100"},
			{PlanCode: member.PlanCodeStandard, PlanName: "Standard", Status: "active", SortOrder: 20, PriceCents: 5990, CreditsPerCycle: "200"},
			{PlanCode: member.PlanCodeFree, PlanName: "Free", Status: "active", SortOrder: 0},
		},
		Packs: []billing.Pack{
			{PackName: "加油包 100", Credits: "100", PriceCents: 2500, Status: "active", SortOrder: 10},
			{PackName: "加油包 300", Credits: "300", PriceCents: 6500, Status: "active", SortOrder: 20},
			{PackName: "加油包 1000", Credits: "1000", PriceCents: 19900, Status: "active", SortOrder: 30},
		},
		HasData: true, BalanceReady: true, CreditsReady: true, PlansReady: true, PacksReady: true,
	}
}

func paidEntitlement() member.Entitlement {
	return member.Entitlement{PlanCode: member.PlanCodePro, ExpireAt: "2026-12-09T12:00:00Z", Features: map[string]bool{
		member.FeatureImageGen: true, member.FeaturePackPurchase: true,
	}}
}

func TestProjectSubscriptionTrialAndCycleContract(t *testing.T) {
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	trialModel := subscriptionModelForTest(member.Entitlement{PlanCode: member.PlanCodeFree, IsTrial: true, ExpireAt: "2026-12-04T12:00:00Z"})
	trial := ProjectSubscription(trialModel, now)
	if trial.Trial != member.TrialActive || trial.MemberName != "体验会员" || trial.MemberDetail != "体验剩余 5 天 · 到期 2026-12-04 20:00" {
		t.Fatalf("trial projection wrong: %+v", trial)
	}
	if len(trial.Plans) != 4 || trial.Plans[0].CtaLabel != "订阅 Lite" || !trial.Plans[0].Payable {
		t.Fatalf("free trial must not be a plan/current subscription: %+v", trial.Plans)
	}
	for _, pack := range trial.Packs {
		if pack.Purchasable {
			t.Fatalf("huge balance must not grant trial pack permission: %+v", pack)
		}
	}
	paid := ProjectSubscription(subscriptionModelForTest(paidEntitlement()), now)
	if paid.MemberName != "PRO" || paid.MemberDetail != "到期 10 天 · 2026-12-09 20:00" || !paid.Packs[0].Purchasable {
		t.Fatalf("paid projection wrong: %+v", paid)
	}
	if paid.Plans[2].State != billing.PlanStateCurrent || paid.Plans[2].Payable || !paid.Plans[3].Payable {
		t.Fatalf("paid plan CTA states wrong: %+v", paid.Plans)
	}
}

func TestBuildSubscriptionPaidCtaOnlyShowsLocalNotice(t *testing.T) {
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	model := subscriptionModelForTest(paidEntitlement())
	before := model
	state := SubscriptionState{}
	pays := 0
	actions := SubscriptionActions{Pay: func() { pays++; state.Notice = "支付即将开放，当前不会创建订单或改变订阅。" }}
	tt := ui.NewTester(func(c *ui.Context) { BuildSubscription(c, model, &state, actions, now) }, 1200, 780)
	tt.Frame()
	for _, text := range []string{"订阅管理", "可用积分余额", "102.5 / 500", "本周期已用 / 总量", "Lite", "Standard", "Pro", "Max", "加油包 100", "加油包 300", "加油包 1000", "¥ 199.90"} {
		if !tt.HasText(text) {
			t.Fatalf("subscription missing %q: %q", text, tt.Texts())
		}
	}
	if tt.HasText("1500") || tt.HasText("订阅 Free") {
		t.Fatalf("lifetime total/free plan leaked into payment UI: %q", tt.Texts())
	}
	for _, label := range []string{"当前方案", "暂不支持降档"} {
		button, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok || !button.Disabled {
			t.Fatalf("non-payable CTA %q not disabled: %+v", label, button)
		}
	}
	tt.Scroll(900, 500, 0, 520)
	tt.Frame()
	if err := tt.Click("升级到 Max"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if pays != 1 || !tt.HasText("支付即将开放") {
		t.Fatalf("paid CTA did not stay local: pays=%d texts=%q", pays, tt.Texts())
	}
	tt.Scroll(900, 500, 0, 900)
	tt.Frame()
	if err := tt.Click("增购 加油包 100"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if pays != 2 || !reflect.DeepEqual(model, before) {
		t.Fatalf("pack CTA changed data or failed local notice: pays=%d model=%+v", pays, model)
	}
}

func TestBuildSubscriptionTrialPacksDisabledInBothThemesAndMinimumSize(t *testing.T) {
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	model := subscriptionModelForTest(member.Entitlement{PlanCode: member.PlanCodeFree, IsTrial: true, ExpireAt: "2026-12-04T12:00:00Z"})
	for _, dark := range []bool{false, true} {
		state := SubscriptionState{}
		pays := 0
		tt := ui.NewTester(func(c *ui.Context) {
			BuildSubscription(c, model, &state, SubscriptionActions{Pay: func() { pays++ }}, now)
		}, 960, 640)
		tt.SetDark(dark)
		tt.Frame()
		if !tt.HasText("体验剩余 5 天") || !tt.HasText("体验档不包含加油包增购权益") || !tt.HasText("订阅 Lite") {
			t.Fatalf("trial subscription missing: %q", tt.Texts())
		}
		for _, label := range []string{"暂不可增购", "订阅 Lite"} {
			button, ok := tt.AccessByRole(ui.RoleButton, label)
			if !ok {
				t.Fatalf("trial CTA %q missing: %q", label, tt.Texts())
			}
			if label == "暂不可增购" && !button.Disabled {
				t.Fatalf("trial pack CTA must be disabled: %+v", button)
			}
		}
		for i := 0; i < 6; i++ {
			tt.Scroll(850, 480, 0, 420)
			tt.Frame()
			button, ok := tt.AccessByRole(ui.RoleButton, "暂不可增购")
			if ok && button.Bounds.Y >= 0 && button.Bounds.Y+button.Bounds.H <= 640 {
				break
			}
		}
		button, ok := tt.AccessByRole(ui.RoleButton, "暂不可增购")
		if !ok || button.Bounds.Y < 0 || button.Bounds.Y+button.Bounds.H > 640 || state.Scroll.Y <= 0 || pays != 0 {
			t.Fatalf("minimum trial page cannot scroll to CTA: button=%+v scroll=%+v pays=%d", button, state.Scroll, pays)
		}
	}
}

func TestBuildSubscriptionLoadingErrorRetryAndEmptyCatalog(t *testing.T) {
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC)
	state := SubscriptionState{}
	retries := 0
	actions := SubscriptionActions{Retry: func() { retries++ }}
	model := SubscriptionModel{Loading: true}
	tt := ui.NewTester(func(c *ui.Context) { BuildSubscription(c, model, &state, actions, now) }, 960, 640)
	tt.Frame()
	if !tt.HasText("正在加载会员、余额与订阅目录…") {
		t.Fatalf("loading state missing: %q", tt.Texts())
	}
	model = SubscriptionModel{Err: errors.New("方案目录加载失败：合成错误")}
	tt.Frame()
	if !tt.HasText("方案目录加载失败：合成错误") {
		t.Fatalf("error state missing: %q", tt.Texts())
	}
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if retries != 1 {
		t.Fatalf("retry clicks = %d", retries)
	}
	model = SubscriptionModel{HasData: true, BalanceReady: true, CreditsReady: true, PlansReady: true, PacksReady: true,
		Balance: billing.Balance{Entitlement: member.Entitlement{PlanCode: member.PlanCodeFree}}}
	tt.Frame()
	for _, text := range []string{"暂无可订阅方案", "暂无可增购加油包", "不会以本地价格冒充可购买项目"} {
		if !tt.HasText(text) {
			t.Fatalf("empty catalog missing %q: %q", text, tt.Texts())
		}
	}
}
