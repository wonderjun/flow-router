package settings

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

func subscriptionModelForTest(ent member.Entitlement) SubscriptionModel {
	return SubscriptionModel{
		Balance: billing.Balance{Balance: "999999", Entitlement: ent, Subscription: &member.Subscription{
			PlanCode: ent.PlanCode, PlanName: memberPlanName(ent.PlanCode, nil, nil), ExpireAt: "2026-12-09 20:00:00",
		}},
		Credits: billing.CreditSummary{Balance: "999999", TotalCredits: "500", UsedCredits: "102.5", LifetimeGrantedCredits: "1500"},
		Plans: []billing.Plan{
			{PlanID: "plan-max", PlanCode: member.PlanCodeMax, PlanName: "Max", Status: "active", SortOrder: 40, PriceCents: 19990, CreditsPerCycle: "1000"},
			{PlanID: "plan-pro", PlanCode: member.PlanCodePro, PlanName: "Pro", Status: "active", SortOrder: 30, PriceCents: 11990, CreditsPerCycle: "500", Recommended: true},
			{PlanID: "plan-lite", PlanCode: member.PlanCodeLite, PlanName: "Lite", Status: "active", SortOrder: 10, PriceCents: 3990, CreditsPerCycle: "100"},
			{PlanID: "plan-standard", PlanCode: member.PlanCodeStandard, PlanName: "Standard", Status: "active", SortOrder: 20, PriceCents: 5990, CreditsPerCycle: "200"},
			{PlanCode: member.PlanCodeFree, PlanName: "Free", Status: "active", SortOrder: 0},
		},
		Packs: []billing.Pack{
			{PackID: "pack-100", PackName: "加油包 100", Credits: "100", PriceCents: 2500, Kind: billing.PackKindPack, Status: "active", SortOrder: 10},
			{PackID: "pack-300", PackName: "加油包 300", Credits: "300", PriceCents: 6500, Kind: billing.PackKindPack, Status: "active", SortOrder: 20},
			{PackID: "pack-1000", PackName: "加油包 1000", Credits: "1000", PriceCents: 19900, Kind: billing.PackKindPack, Status: "active", SortOrder: 30},
			{PackID: "recharge-30", PackName: "余额充值 ¥30", Credits: "150", PriceCents: 3000, Kind: billing.PackKindRecharge, Status: "active", SortOrder: 40},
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
	if trial.HasSubscription {
		t.Fatal("trial free 不应计入已有订阅")
	}
	for _, pack := range trial.Packs {
		if pack.Kind == billing.PackKindPack && pack.Purchasable {
			t.Fatalf("huge balance must not grant trial pack permission: %+v", pack)
		}
	}
	rechargeFound := false
	for _, pack := range trial.Packs {
		if pack.Kind == billing.PackKindRecharge {
			rechargeFound = true
			if !pack.Purchasable || pack.CtaLabel != "充值" {
				t.Fatalf("recharge must be purchasable for any logged-in user: %+v", pack)
			}
		}
	}
	if !rechargeFound {
		t.Fatal("recharge entry missing from packs projection")
	}
	paid := ProjectSubscription(subscriptionModelForTest(paidEntitlement()), now)
	if paid.MemberName != "PRO" || paid.MemberDetail != "到期 10 天 · 2026-12-09 20:00" || !paid.Packs[0].Purchasable {
		t.Fatalf("paid projection wrong: %+v", paid)
	}
	if paid.Plans[2].State != billing.PlanStateCurrent || paid.Plans[2].Payable || !paid.Plans[3].Payable {
		t.Fatalf("paid plan CTA states wrong: %+v", paid.Plans)
	}
	if !paid.HasSubscription {
		t.Fatal("paid pro 应计入已有订阅")
	}
}

// TestProjectSubscriptionLegacyPlanCountsAsSubscription 当前订阅是目录已下架
// 的付费档（如 legacy）时，HasSubscription 仍由 entitlement 判定为真：后续
// 下单走升级（orderType=3）而不是新购（orderType=1）。目录内档位谁也不匹配
// current，但付费 entitlement 本身就是「已有订阅」。
func TestProjectSubscriptionLegacyPlanCountsAsSubscription(t *testing.T) {
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	legacy := member.Entitlement{
		PlanCode: "legacy", ExpireAt: "2026-12-09T12:00:00Z",
		Features: map[string]bool{member.FeatureImageGen: true, member.FeaturePackPurchase: true},
	}
	content := ProjectSubscription(subscriptionModelForTest(legacy), now)
	if !content.HasSubscription {
		t.Fatal("目录下架的付费订阅仍应计入已有订阅（升级而非新购）")
	}
	for _, plan := range content.Plans {
		if plan.State == billing.PlanStateCurrent {
			t.Fatalf("下架档不应匹配任何目录档位为 current: %+v", plan)
		}
	}
	// CTA 决议应产出升级订单类型。
	for _, plan := range content.Plans {
		target, ok := billing.ResolvePlanPaymentTarget(plan, subscriptionModelForTest(legacy).Plans, content.HasSubscription)
		if !ok {
			continue
		}
		if target.OrderType != billing.OrderTypeUpgrade {
			t.Fatalf("有订阅用户下单应为升级(3), got %d", target.OrderType)
		}
	}
}

// TestProjectSubscriptionExpiredPaidCanResubscribe 付费档已到期（网关保留 planCode、
// expireAt 已过、不下发 subscription 段）：不得计入已有订阅，各档按新购可付，
// 支付标的为新购订单（orderType=1）而非会被网关拒绝的升级单；会员证标注已到期。
func TestProjectSubscriptionExpiredPaidCanResubscribe(t *testing.T) {
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	model := subscriptionModelForTest(member.Entitlement{PlanCode: member.PlanCodePro, ExpireAt: "2026-11-20T12:00:00Z"})
	model.Balance.Subscription = nil
	content := ProjectSubscription(model, now)
	if content.HasSubscription {
		t.Fatal("到期付费档不应计入已有订阅")
	}
	if content.MemberName != "Pro（已到期）" || !strings.Contains(content.MemberDetail, "可重新订阅") {
		t.Fatalf("expired paid member card wrong: %q / %q", content.MemberName, content.MemberDetail)
	}
	for _, plan := range content.Plans {
		if !plan.Payable || plan.CtaLabel != "订阅 "+plan.Name {
			t.Fatalf("expired paid plan must be a new purchase: %+v", plan)
		}
		target, ok := billing.ResolvePlanPaymentTarget(plan, model.Plans, content.HasSubscription)
		if !ok || target.OrderType != billing.OrderTypeNew {
			t.Fatalf("expired paid CTA must produce a new-purchase target: %+v ok=%v", target, ok)
		}
	}
	state := SubscriptionState{}
	tt := ui.NewTester(func(c *ui.Context) { BuildSubscription(c, model, &state, SubscriptionActions{}, now) }, 1200, 780)
	tt.Frame()
	if tt.HasText("当前方案") || tt.HasText("暂不支持降档") || !tt.HasText("订阅 Pro") {
		t.Fatalf("expired paid must render new-purchase CTAs only: %q", tt.Texts())
	}
}

func TestBuildSubscriptionPaymentTargets(t *testing.T) {
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	model := subscriptionModelForTest(paidEntitlement())
	before := model
	state := SubscriptionState{}
	var targets []billing.PaymentTarget
	actions := SubscriptionActions{Pay: func(target billing.PaymentTarget) { targets = append(targets, target) }}
	tt := ui.NewTester(func(c *ui.Context) { BuildSubscription(c, model, &state, actions, now) }, 1200, 780)
	tt.Frame()
	for _, text := range []string{"订阅管理", "可用积分余额", "102.5 / 500", "本周期已用 / 总量", "Lite", "Standard", "Pro", "Max", "加油包 100", "加油包 300", "加油包 1000", "余额充值", "¥ 199.90"} {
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
	if len(targets) != 1 || targets[0].Kind != billing.PaymentTargetPlan || targets[0].ID != "plan-max" ||
		targets[0].OrderType != billing.OrderTypeUpgrade || targets[0].AmountCents != 19990 {
		t.Fatalf("plan CTA target wrong: %+v", targets)
	}
	tt.Scroll(900, 500, 0, 900)
	tt.Frame()
	if err := tt.Click("增购"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(targets) != 2 || targets[1].Kind != billing.PaymentTargetPack || targets[1].ID != "pack-100" ||
		targets[1].OrderType != billing.OrderTypePack || targets[1].AmountCents != 2500 {
		t.Fatalf("pack CTA target wrong: %+v", targets)
	}
	tt.Scroll(900, 500, 0, 900)
	tt.Frame()
	if err := tt.Click("充值"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(targets) != 3 || targets[2].Kind != billing.PaymentTargetRecharge || targets[2].ID != "recharge-30" ||
		targets[2].OrderType != billing.OrderTypeRecharge {
		t.Fatalf("recharge CTA target wrong: %+v", targets)
	}
	if !reflect.DeepEqual(model, before) {
		t.Fatalf("CTA clicks mutated view model: %+v", model)
	}
}

// TestBuildSubscriptionCustomRechargeCard 自定义金额充值卡：说明文案、输入框
// 与实时预览（按最低价在售充值条目费率换算，种子 ¥30 → 150 积分即 ¥1 = 5），
// 「立即充值」点击触达 SubmitRecharge；校验失败文案以 danger 色行内展示；
// 支付面板打开期间按钮禁用。
func TestBuildSubscriptionCustomRechargeCard(t *testing.T) {
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	model := subscriptionModelForTest(paidEntitlement())
	state := SubscriptionState{}
	submits := 0
	actions := SubscriptionActions{SubmitRecharge: func() { submits++ }}
	tt := ui.NewTester(func(c *ui.Context) { BuildSubscription(c, model, &state, actions, now) }, 1200, 780)
	tt.Frame()
	for _, text := range []string{"自定义金额", "¥1 = 5 积分 · 最低 10 元"} {
		if !tt.HasText(text) {
			t.Fatalf("custom recharge card missing %q: %q", text, tt.Texts())
		}
	}
	button, ok := tt.AccessByRole(ui.RoleButton, "立即充值")
	if !ok || button.Disabled {
		t.Fatalf("custom recharge button must be enabled without active payment: %+v", button)
	}

	// 输入合法金额出现实时预览；费率取目录最低价充值条目（¥30 → 150 积分，¥1 = 5）。
	state.RechargeAmount = "10"
	tt.Frame()
	if !tt.HasText("预计到账 50 积分") {
		t.Fatalf("preview missing: %q", tt.Texts())
	}
	// 金额非法/为空时不显示预览。
	state.RechargeAmount = "abc"
	tt.Frame()
	if tt.HasText("预计到账") {
		t.Fatalf("invalid amount must not show preview: %q", tt.Texts())
	}
	// 校验失败文案行内展示。
	state.RechargeAmountError = "充值金额最低 10 元"
	tt.Frame()
	if !tt.HasText("充值金额最低 10 元") {
		t.Fatalf("inline validation error missing: %q", tt.Texts())
	}

	// 点击触达 SubmitRecharge（滚动到余额充值区）。
	for i := 0; i < 8; i++ {
		tt.Scroll(900, 500, 0, 900)
		tt.Frame()
		if err := tt.Click("立即充值"); err == nil {
			break
		}
	}
	tt.Frame()
	if submits != 1 {
		t.Fatalf("submit clicks = %d, want 1", submits)
	}

	// 支付面板打开期间禁用。
	model.Payment = &PaymentModel{TargetName: "余额充值", AmountCents: 1000, Status: "等待支付", Polling: true}
	tt.Frame()
	button, ok = tt.AccessByRole(ui.RoleButton, "立即充值")
	if !ok || !button.Disabled {
		t.Fatalf("custom recharge button must be disabled during active payment: %+v", button)
	}
}

// TestRechargeRateCaption 费率说明文案由目录派生：有在售充值条目时按最低价
// 条目显示「¥1 = X 积分 · 最低 10 元」（X 最多两位小数），费率缺失/非法时
// 只显示「最低 10 元」。
func TestRechargeRateCaption(t *testing.T) {
	rate4 := []billing.Pack{{PackID: "recharge-30", Credits: "120", PriceCents: 3000, Kind: billing.PackKindRecharge, Status: "active"}}
	if got := rechargeRateCaption(rate4); got != "¥1 = 4 积分 · 最低 10 元" {
		t.Fatalf("caption wrong: %q", got)
	}
	rate25 := []billing.Pack{{PackID: "recharge-30", Credits: "75", PriceCents: 3000, Kind: billing.PackKindRecharge, Status: "active"}}
	if got := rechargeRateCaption(rate25); got != "¥1 = 2.5 积分 · 最低 10 元" {
		t.Fatalf("fractional caption wrong: %q", got)
	}
	if got := rechargeRateCaption(nil); got != "最低 10 元" {
		t.Fatalf("missing rate caption wrong: %q", got)
	}
	broken := []billing.Pack{{PackID: "recharge-30", Credits: "abc", PriceCents: 3000, Kind: billing.PackKindRecharge, Status: "active"}}
	if got := rechargeRateCaption(broken); got != "最低 10 元" {
		t.Fatalf("broken rate caption wrong: %q", got)
	}
}

func TestBuildSubscriptionPaymentPanelActions(t *testing.T) {
	// 固定时钟须早于 paidEntitlement 的到期日（2026-12-09）：到期付费档按新购
	// 投影，CTA 文案不再是「升级到 Max」。
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	model := subscriptionModelForTest(paidEntitlement())
	expireAt := now.Add(10 * time.Minute)
	model.Payment = &PaymentModel{
		TargetName:  "Max",
		AmountCents: 19990,
		OrderID:     "order-00007",
		PayURL:      "https://pay.example.test/cashier/order-00007",
		QrcodeURL:   "https://pay.example.test/qrcode/order-00007.png",
		PayExpireAt: expireAt,
		Status:      "等待支付",
		Polling:     true,
	}
	state := SubscriptionState{}
	copies, opens, closes := 0, 0, 0
	actions := SubscriptionActions{
		CopyPayURL:   func() { copies++ },
		OpenPayURL:   func() { opens++ },
		ClosePayment: func() { closes++ },
	}
	tt := ui.NewTester(func(c *ui.Context) { BuildSubscription(c, model, &state, actions, now) }, 1200, 780)
	tt.Frame()
	for _, text := range []string{"支付宝支付", "Max", "199.90", "订单号 order-00007", "等待支付", "收银台剩余", "pay.example.test/cashier/order-00007"} {
		if !tt.HasText(text) {
			t.Fatalf("payment panel missing %q: %q", text, tt.Texts())
		}
	}
	if err := tt.Click("复制链接"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("在浏览器打开"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("关闭"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if copies != 1 || opens != 1 || closes != 1 {
		t.Fatalf("panel actions wrong: copies=%d opens=%d closes=%d", copies, opens, closes)
	}
	// 面板打开期间全部支付 CTA 禁用，避免并发支付。
	button, ok := tt.AccessByRole(ui.RoleButton, "升级到 Max")
	if !ok || !button.Disabled {
		t.Fatalf("plan CTA must be disabled during active payment: %+v", button)
	}
}

func TestBuildSubscriptionTrialPacksDisabledInBothThemesAndMinimumSize(t *testing.T) {
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	model := subscriptionModelForTest(member.Entitlement{PlanCode: member.PlanCodeFree, IsTrial: true, ExpireAt: "2026-12-04T12:00:00Z"})
	for _, dark := range []bool{false, true} {
		state := SubscriptionState{}
		pays := 0
		tt := ui.NewTester(func(c *ui.Context) {
			BuildSubscription(c, model, &state, SubscriptionActions{Pay: func(billing.PaymentTarget) { pays++ }}, now)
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

// TestBuildSubscriptionCatalogLeavesRenderIndependently 目录叶子独立渲染：
// 方案目录失败只在本卡显示错误与技术原因，加油包/余额充值与会员区照常显示；
// 刷新失败但保留上次数据时仍显示数据并给出提示。
func TestBuildSubscriptionCatalogLeavesRenderIndependently(t *testing.T) {
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC)
	state := SubscriptionState{}
	retries := 0
	actions := SubscriptionActions{Retry: func() { retries++ }}
	cause := ports.NewProtocolError("gateway returned malformed response data")
	model := subscriptionModelForTest(paidEntitlement())
	model.PlansReady = false
	model.PlansErr = leafErrForTest{"方案目录", cause}
	tt := ui.NewTester(func(c *ui.Context) { BuildSubscription(c, model, &state, actions, now) }, 1200, 900)
	tt.Frame()
	for _, text := range []string{"方案目录加载失败", "原因：gateway returned malformed response data", "余额充值", "加油包 100"} {
		if !tt.HasText(text) {
			t.Fatalf("plan leaf error must not hide other leaves, missing %q: %q", text, tt.Texts())
		}
	}
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	if retries != 1 {
		t.Fatalf("retry clicks = %d", retries)
	}

	model = subscriptionModelForTest(paidEntitlement())
	status := ports.NewStatusError(502)
	model.PacksErr = leafErrForTest{"加油包目录", status}
	tt.Frame()
	for _, text := range []string{"加油包目录加载失败：网关返回 HTTP 502", "原因：HTTP 502", "当前显示上一次成功数据", "加油包 300", "订阅方案"} {
		if !tt.HasText(text) {
			t.Fatalf("retained packs must render with the refresh warning, missing %q: %q", text, tt.Texts())
		}
	}
}

// leafErrForTest 复刻 app 层目录错误形态：文案只含网关文案，Unwrap 保留底层
// 错误供 ports.ErrorDetail 提取技术原因。
type leafErrForTest struct {
	name string
	err  error
}

func (e leafErrForTest) Error() string { return e.name + "加载失败：" + ports.ErrorMessage(e.err) }
func (e leafErrForTest) Unwrap() error { return e.err }

// TestBuildSubscriptionCatalogLoadingPlaceholders 目录叶加载中显示各自的占位
// 文案，且不渲染空目录。
func TestBuildSubscriptionCatalogLoadingPlaceholders(t *testing.T) {
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC)
	state := SubscriptionState{}
	model := subscriptionModelForTest(paidEntitlement())
	model.Loading, model.PlansReady, model.PacksReady = true, false, false
	tt := ui.NewTester(func(c *ui.Context) { BuildSubscription(c, model, &state, SubscriptionActions{}, now) }, 1200, 900)
	tt.Frame()
	for _, text := range []string{"正在加载方案目录…", "正在加载加油包与余额充值目录…"} {
		if !tt.HasText(text) {
			t.Fatalf("loading placeholder missing %q: %q", text, tt.Texts())
		}
	}
	if tt.HasText("暂无可增购加油包") {
		t.Fatalf("loading must not render the empty catalog: %q", tt.Texts())
	}
}
