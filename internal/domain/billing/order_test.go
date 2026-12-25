package billing

import (
	"testing"
	"time"
)

func TestResolvePlanOrderType(t *testing.T) {
	cases := []struct {
		name            string
		state           PlanState
		hasSubscription bool
		wantType        int
		wantOK          bool
	}{
		{"当前档不可支付", PlanStateCurrent, true, 0, false},
		{"低档不可支付", PlanStateLower, true, 0, false},
		{"有订阅更高档为升级", PlanStateFocused, true, OrderTypeUpgrade, true},
		{"有订阅普通档为升级", PlanStateIdle, true, OrderTypeUpgrade, true},
		{"无订阅焦点档为新购", PlanStateFocused, false, OrderTypeNew, true},
		{"无订阅普通档为新购", PlanStateIdle, false, OrderTypeNew, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotType, gotOK := ResolvePlanOrderType(tc.state, tc.hasSubscription)
			if gotType != tc.wantType || gotOK != tc.wantOK {
				t.Fatalf("ResolvePlanOrderType(%v, %v) = %d/%v, want %d/%v",
					tc.state, tc.hasSubscription, gotType, gotOK, tc.wantType, tc.wantOK)
			}
		})
	}
}

func TestPaymentStatusText(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	future := now.Add(10 * time.Minute)
	past := now.Add(-time.Minute)
	closed := ChannelStatusClosed
	open := 1
	cases := []struct {
		name  string
		order Order
		want  string
	}{
		{"待支付", Order{PayStatus: PayStatusPending, PayExpireAt: future}, "等待支付"},
		{"已支付优先于过期", Order{PayStatus: PayStatusPaid, PayExpireAt: past}, "支付成功"},
		{"已失败", Order{PayStatus: PayStatusFailed, PayExpireAt: future}, "支付失败"},
		{"渠道已关闭", Order{PayStatus: PayStatusPending, ChannelStatus: &closed, PayExpireAt: future}, "订单已关闭"},
		{"关闭优先于过期", Order{PayStatus: PayStatusPending, ChannelStatus: &closed, PayExpireAt: past}, "订单已关闭"},
		{"开放渠道未过期", Order{PayStatus: PayStatusPending, ChannelStatus: &open, PayExpireAt: future}, "等待支付"},
		{"过期", Order{PayStatus: PayStatusPending, PayExpireAt: past}, "订单已过期"},
		{"恰好到期视为过期", Order{PayStatus: PayStatusPending, PayExpireAt: now}, "订单已过期"},
		{"无过期时刻待支付", Order{PayStatus: PayStatusPending}, "等待支付"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := PaymentStatusText(tc.order, now); got != tc.want {
				t.Fatalf("PaymentStatusText = %q, want %q", got, tc.want)
			}
			_, terminal := PaymentTerminal(tc.order, now)
			wantTerminal := tc.want != "等待支付"
			if terminal != wantTerminal {
				t.Fatalf("PaymentTerminal terminal = %v, want %v", terminal, wantTerminal)
			}
		})
	}
}

func TestResolvePaymentTargets(t *testing.T) {
	plans := []Plan{
		{PlanID: "plan-lite", PlanCode: PlanCodeLite, PlanName: "Lite", PriceCents: 3990, Status: "active"},
		{PlanID: "plan-max", PlanCode: PlanCodeMax, PlanName: "Max", PriceCents: 19990, Status: "active"},
	}
	packs := []Pack{
		{PackID: "pack-100", PackName: "加油包 100", Credits: "100", PriceCents: 2500, Kind: PackKindPack, Status: "active"},
		{PackID: "recharge-30", PackName: "余额充值 ¥30", Credits: "60", PriceCents: 3000, Kind: PackKindRecharge, Status: "active"},
	}
	plan := SubscriptionPlan{PlanView: PlanView{PlanID: "plan-max", Code: PlanCodeMax, Name: "Max"}, State: PlanStateFocused, Payable: true}
	target, ok := ResolvePlanPaymentTarget(plan, plans, true)
	if !ok || target.Kind != PaymentTargetPlan || target.ID != "plan-max" || target.OrderType != OrderTypeUpgrade || target.AmountCents != 19990 {
		t.Fatalf("plan target wrong: %+v ok=%v", target, ok)
	}
	target, ok = ResolvePlanPaymentTarget(plan, plans, false)
	if !ok || target.OrderType != OrderTypeNew {
		t.Fatalf("new subscription target wrong: %+v ok=%v", target, ok)
	}
	current := SubscriptionPlan{PlanView: PlanView{PlanID: "plan-max", Code: PlanCodeMax, Name: "Max"}, State: PlanStateCurrent, Payable: false}
	if _, ok := ResolvePlanPaymentTarget(current, plans, true); ok {
		t.Fatal("current plan must not be payable")
	}
	pack := SubscriptionPack{PackView: PackView{PackID: "pack-100", Name: "加油包 100", Kind: PackKindPack}, Purchasable: true}
	target, ok = ResolvePackPaymentTarget(pack, packs)
	if !ok || target.Kind != PaymentTargetPack || target.OrderType != OrderTypePack || target.AmountCents != 2500 {
		t.Fatalf("pack target wrong: %+v ok=%v", target, ok)
	}
	recharge := SubscriptionPack{PackView: PackView{PackID: "recharge-30", Name: "余额充值 ¥30", Kind: PackKindRecharge}, Purchasable: true}
	target, ok = ResolvePackPaymentTarget(recharge, packs)
	if !ok || target.Kind != PaymentTargetRecharge || target.OrderType != OrderTypeRecharge {
		t.Fatalf("recharge target wrong: %+v ok=%v", target, ok)
	}
	locked := SubscriptionPack{PackView: PackView{PackID: "pack-100", Name: "加油包 100", Kind: PackKindPack}, Purchasable: false}
	if _, ok := ResolvePackPaymentTarget(locked, packs); ok {
		t.Fatal("non-purchasable pack must not resolve")
	}
}

// TestParseRechargeAmountYuan 金额输入解析：只接受整数元（"10"、"010"、
// 带空白），amountCents = yuan*100；小数（含 "10.0"）、符号、科学计数法、
// 空输入与非数字一律拒绝；边界 10/10000 元闭合，越界分别报最低/最高文案。
func TestParseRechargeAmountYuan(t *testing.T) {
	valid := []struct {
		text  string
		cents int64
	}{
		{"10", 1000},
		{"11", 1100},
		{"10000", 1_000_000},
		{"  10  ", 1000},
		{"010", 1000},
		{"0000000010", 1000},
	}
	for _, tc := range valid {
		t.Run("有效/"+tc.text, func(t *testing.T) {
			got, err := ParseRechargeAmountYuan(tc.text)
			if err != nil || got != tc.cents {
				t.Fatalf("ParseRechargeAmountYuan(%q) = %d/%v, want %d/nil", tc.text, got, err, tc.cents)
			}
		})
	}
	invalid := []struct {
		name string
		text string
		want string
	}{
		{"空输入", "", ErrRechargeAmountInvalidText},
		{"仅空白", "   ", ErrRechargeAmountInvalidText},
		{"非数字", "abc", ErrRechargeAmountInvalidText},
		{"一位小数", "10.5", ErrRechargeAmountInvalidText},
		{"整数值小数", "10.0", ErrRechargeAmountInvalidText},
		{"低于最低的两位小数", "9.99", ErrRechargeAmountInvalidText},
		{"正号", "+10", ErrRechargeAmountInvalidText},
		{"负号", "-10", ErrRechargeAmountInvalidText},
		{"科学计数法", "1e1", ErrRechargeAmountInvalidText},
		{"9元", "9", ErrRechargeAmountTooLow},
		{"零元", "0", ErrRechargeAmountTooLow},
		{"10001元", "10001", ErrRechargeAmountTooHigh},
		{"超大金额", "9999999", ErrRechargeAmountTooHigh},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseRechargeAmountYuan(tc.text)
			if err == nil || err.Error() != tc.want || got != 0 {
				t.Fatalf("ParseRechargeAmountYuan(%q) = %d/%v, want error %q", tc.text, got, err, tc.want)
			}
		})
	}
}

// TestRechargeCreditsPreview 预览换算：按费率条目等比换算（¥1 = 4 积分的
// 费率下 10→40、25→100、10.01→40.04），最多两位小数；费率缺失或非法返回空串。
func TestRechargeCreditsPreview(t *testing.T) {
	cases := []struct {
		name       string
		priceCents int64
		rate       string
		cents      int64
		want       string
	}{
		{"10元40积分", 100, "4", 1000, "40"},
		{"11元44积分", 100, "4", 1100, "44"},
		{"25元100积分", 100, "4", 2500, "100"},
		{"两位以上小数裁剪", 3000, "60", 1000, "20"},
		{"费率产生三位小数取两位", 100, "3.333", 1000, "33.33"},
		{"费率价非正", 0, "60", 1000, ""},
		{"费率积分非法", 100, "abc", 1000, ""},
		{"费率积分为空", 100, "", 1000, ""},
		{"金额非正", 100, "4", 0, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RechargeCreditsPreview(tc.priceCents, tc.rate, tc.cents); got != tc.want {
				t.Fatalf("RechargeCreditsPreview(%d, %q, %d) = %q, want %q", tc.priceCents, tc.rate, tc.cents, got, tc.want)
			}
		})
	}
}

// TestCheapestRechargePack 最低价在售充值条目：跳过非充值/停用条目，
// 无在售充值条目返回 false。
func TestCheapestRechargePack(t *testing.T) {
	packs := []Pack{
		{PackID: "pack-100", PriceCents: 1000, Kind: PackKindPack, Status: "active"},
		{PackID: "recharge-50", PriceCents: 5000, Credits: "100", Kind: PackKindRecharge, Status: "active"},
		{PackID: "recharge-30", PriceCents: 3000, Credits: "60", Kind: PackKindRecharge, Status: "active"},
		{PackID: "recharge-10-off", PriceCents: 1000, Credits: "20", Kind: PackKindRecharge, Status: "disabled"},
	}
	best, ok := CheapestRechargePack(packs)
	if !ok || best.PackID != "recharge-30" {
		t.Fatalf("CheapestRechargePack = %s/%v, want recharge-30/true", best.PackID, ok)
	}
	if _, ok := CheapestRechargePack(nil); ok {
		t.Fatal("空目录不应有充值条目")
	}
	if _, ok := CheapestRechargePack(packs[:1]); ok {
		t.Fatal("仅加油包目录不应有充值条目")
	}
}

// TestResolveRechargeAmountTarget 自定义金额充值标的：kind=recharge、
// OrderType=5、ID 为空，金额即下单金额。
func TestResolveRechargeAmountTarget(t *testing.T) {
	target := ResolveRechargeAmountTarget(1000, "余额充值")
	if target.Kind != PaymentTargetRecharge || target.OrderType != OrderTypeRecharge ||
		target.ID != "" || target.AmountCents != 1000 || target.Name != "余额充值" {
		t.Fatalf("recharge amount target wrong: %+v", target)
	}
}

func TestEffectivePackKind(t *testing.T) {
	for in, want := range map[string]string{
		"":         PackKindPack,
		"pack":     PackKindPack,
		"recharge": PackKindRecharge,
		"unknown":  PackKindPack,
	} {
		if got := EffectivePackKind(in); got != want {
			t.Fatalf("EffectivePackKind(%q) = %q, want %q", in, got, want)
		}
	}
}
