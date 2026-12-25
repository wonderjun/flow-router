package fake_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"flow-router/internal/adapter/adaptertest"
	"flow-router/internal/adapter/fake"
	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

// TestGatewayContract 在全新 fake 上运行 adaptertest 契约套件。
// 契约同时约束未来的 HTTP 适配器；种子账号常量漂移会在这里第一时间失败。
func TestGatewayContract(t *testing.T) {
	adaptertest.RunGatewayContract(t, func(t *testing.T) ports.Gateway {
		t.Helper()
		return fake.New()
	})
}

// TestSeededAccounts 契约种子账号的身份与演示账号一致（防漂移）。
func TestSeededAccounts(t *testing.T) {
	if adaptertest.PrimaryUser != "demo" || adaptertest.TrialUser != "trial" {
		t.Fatalf("契约账号常量与 fake 演示账号漂移: %s/%s",
			adaptertest.PrimaryUser, adaptertest.TrialUser)
	}
}

// TestFixedClockSeeding 注入固定时钟后，演示数据应完全落在时钟相对范围内，
// 且体验账号恰好触发 ≤7 天临期（resolveMemberExpiry 的演示诉求）。
func TestFixedClockSeeding(t *testing.T) {
	now := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	gw := fake.New(fake.Options{Now: func() time.Time { return now }})

	tokens, err := gw.Login(t.Context(), member.LoginInput{Identifier: adaptertest.TrialUser, Password: adaptertest.TrialPassword})
	if err != nil {
		t.Fatalf("体验账号登录失败: %v", err)
	}
	balance, err := gw.Balance(ports.WithAccessToken(t.Context(), tokens.Token))
	if err != nil {
		t.Fatalf("体验账号余额失败: %v", err)
	}
	if balance.Balance != "5" {
		t.Fatalf("体验账号余额 = %q, want \"5\"", balance.Balance)
	}
	expireAt, err := time.Parse(time.RFC3339, balance.Entitlement.ExpireAt)
	if err != nil {
		t.Fatalf("ExpireAt 解析失败: %v", err)
	}
	// 与注入的 now 比较（不用墙钟，测试结果与时钟无关）：种子体验订阅剩 5 天。
	until := expireAt.Sub(now)
	if until != 5*24*time.Hour {
		t.Fatalf("体验账号应剩 5 天到期, got %v", until)
	}

	// 付费账号 30 天用量窗口：全部记录应落在 [now-30d, now)；按页走完
	//（网关单页上限 100）。
	tokens, err = gw.Login(t.Context(), member.LoginInput{Identifier: adaptertest.PrimaryUser, Password: adaptertest.PrimaryPassword})
	if err != nil {
		t.Fatalf("主账号登录失败: %v", err)
	}
	usageCtx := ports.WithAccessToken(t.Context(), tokens.Token)
	lower := now.AddDate(0, 0, -30)
	seen := 0
	total := -1
	for page := 1; ; page++ {
		res, err := gw.Usage(usageCtx, billing.UsageQuery{CurrentPage: page, PageSize: 100})
		if err != nil {
			t.Fatalf("主账号用量失败: %v", err)
		}
		if total < 0 {
			total = res.Total
			if total == 0 {
				t.Fatal("种子用量不应为空")
			}
		}
		if res.PageSize != 100 {
			t.Fatalf("页大小应被钳到 100, got %d", res.PageSize)
		}
		for _, r := range res.Items {
			if r.RequestAt.After(now) || r.RequestAt.Before(lower) {
				t.Fatalf("记录 %s 时间 %v 越出 30 天窗口", r.RequestID, r.RequestAt)
			}
		}
		seen += len(res.Items)
		if seen >= total || len(res.Items) == 0 {
			break
		}
	}
	if seen != total {
		t.Fatalf("逐页合计 %d, want %d", seen, total)
	}
}

// TestDeterministicSeed 同一时钟两次构造，目录与档位种子完全一致。
func TestDeterministicSeed(t *testing.T) {
	now := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	newOpts := fake.Options{Now: func() time.Time { return now }}
	gw1 := fake.New(newOpts)
	gw2 := fake.New(newOpts)

	ctx := t.Context()
	tokens1 := loginFake(t, gw1, adaptertest.PrimaryUser, adaptertest.PrimaryPassword)
	tokens2 := loginFake(t, gw2, adaptertest.PrimaryUser, adaptertest.PrimaryPassword)

	models1, err := gw1.Models(ctxWith(tokens1))
	if err != nil {
		t.Fatalf("目录失败: %v", err)
	}
	models2, err := gw2.Models(ctxWith(tokens2))
	if err != nil {
		t.Fatalf("目录失败: %v", err)
	}
	if len(models1) != len(models2) || len(models1) < 12 {
		t.Fatalf("两次目录规模不一致或不足 12: %d vs %d", len(models1), len(models2))
	}
	for i := range models1 {
		if models1[i].ModelKey != models2[i].ModelKey {
			t.Fatalf("目录顺序漂移: %s vs %s", models1[i].ModelKey, models2[i].ModelKey)
		}
	}
	plans1, _ := gw1.Plans(ctx)
	plans2, _ := gw2.Plans(ctx)
	if len(plans1) != len(plans2) {
		t.Fatal("档位种子漂移")
	}

	// 含 1-2 个仅非 chat_completions 协议的模型（目录过滤演示诉求）。
	onlyNonChat := 0
	for _, m := range models1 {
		hasChat := false
		for _, p := range m.Protocols {
			if p.ApiFormat == catalog.ApiFormatChatCompletions {
				hasChat = true
			}
		}
		if !hasChat {
			onlyNonChat++
		}
	}
	if onlyNonChat < 1 || onlyNonChat > 2 {
		t.Fatalf("非 chat_completions 专属模型应 1-2 个, got %d", onlyNonChat)
	}
}

// TestCreateKeyPrefixShape 创建密钥的前缀形态 fk-xx****，且明文恰可取一次。
func TestCreateKeyPrefixShape(t *testing.T) {
	gw := fake.New()
	tokens := loginFake(t, gw, adaptertest.PrimaryUser, adaptertest.PrimaryPassword)
	ctx := ctxWith(tokens)
	created, plaintext, err := gw.Create(ctx, apikey.CreateInput{
		Name:             "prefix-check",
		PlatformGroupIDs: []string{"grp-pool-a"},
	})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if !strings.HasPrefix(plaintext, "fk-") || len(plaintext) != 35 {
		t.Fatalf("明文形态不符: %q", plaintext)
	}
	if created.KeyPrefix != plaintext[:5]+"****" {
		t.Fatalf("前缀应遮蔽明文: %q", created.KeyPrefix)
	}
	// 更新（如改名）不得让明文再次出现。
	if err := gw.Update(ctx, created.KeyID, apikey.UpdateInput{Name: strPtr("renamed")}); err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	keys, err := gw.List(ctx)
	if err != nil {
		t.Fatalf("更新后查询失败: %v", err)
	}
	var updated apikey.Key
	for _, key := range keys {
		if key.KeyID == created.KeyID {
			updated = key
		}
	}
	if updated.KeyPrefix != created.KeyPrefix {
		t.Fatal("前缀应保持稳定")
	}
}

func TestChangePasswordValidationKeepsSessionUntilSuccess(t *testing.T) {
	gw := fake.New()
	tokens := loginFake(t, gw, adaptertest.PrimaryUser, adaptertest.PrimaryPassword)
	ctx := ctxWith(tokens)
	for _, in := range []member.ChangePasswordInput{
		{OldPassword: adaptertest.PrimaryPassword, NewPassword: adaptertest.PrimaryPassword},
		{OldPassword: adaptertest.PrimaryPassword, NewPassword: "short"},
		{OldPassword: adaptertest.PrimaryPassword, NewPassword: strings.Repeat("n", 73)},
		{OldPassword: adaptertest.PrimaryPassword, NewPassword: strings.Repeat("密", 25)},
	} {
		err := gw.ChangePassword(ctx, in)
		if err == nil {
			t.Fatalf("invalid change password accepted: %+v", in)
		}
		var pe *ports.Error
		if !errors.As(err, &pe) || pe.Kind != ports.KindBusiness {
			t.Fatalf("validation must be business error: %v", err)
		}
		if _, err := gw.Me(ctx); err != nil {
			t.Fatalf("failed change must keep current session: %v", err)
		}
	}
	// 空格是密码原文，不能被 trim；成功后旧会话按契约失效。
	const next = "  changed-password  "
	if err := gw.ChangePassword(ctx, member.ChangePasswordInput{OldPassword: adaptertest.PrimaryPassword, NewPassword: next}); err != nil {
		t.Fatalf("valid untrimmed password rejected: %v", err)
	}
	if _, err := gw.Me(ctx); err == nil {
		t.Fatal("successful change must revoke old access token")
	}
	loginFake(t, gw, adaptertest.PrimaryUser, next)
}

// payAndSettle 走完整演示支付闭环：创建订单 → 发起支付 → 查询两次（第一次
// pending、第二次起 paid 并结算）。返回最终订单与每次查询结果数。
func payAndSettle(t *testing.T, gw ports.Gateway, ctx context.Context, in billing.CreateOrderInput) billing.Order {
	t.Helper()
	order, err := gw.CreateOrder(ctx, in)
	if err != nil {
		t.Fatalf("创建订单失败: %v", err)
	}
	if _, err := gw.CreateOrderPayment(ctx, order.OrderID); err != nil {
		t.Fatalf("发起支付失败: %v", err)
	}
	first, err := gw.Order(ctx, order.OrderID)
	if err != nil {
		t.Fatalf("首次查询失败: %v", err)
	}
	if first.PayStatus != billing.PayStatusPending {
		t.Fatalf("首次查询应为 pending, got %q", first.PayStatus)
	}
	second, err := gw.Order(ctx, order.OrderID)
	if err != nil {
		t.Fatalf("第二次查询失败: %v", err)
	}
	if second.PayStatus != billing.PayStatusPaid {
		t.Fatalf("第二次查询应为 paid, got %q", second.PayStatus)
	}
	return second
}

func balanceValue(t *testing.T, gw ports.Gateway, ctx context.Context) float64 {
	t.Helper()
	balance, err := gw.Balance(ctx)
	if err != nil {
		t.Fatalf("余额查询失败: %v", err)
	}
	v, err := strconv.ParseFloat(balance.Balance, 64)
	if err != nil {
		t.Fatalf("余额格式非法: %q", balance.Balance)
	}
	return v
}

// TestPaymentSettleRechargeCredits 余额充值（orderType=5）到账：充值积分
// 加入余额且批次永不过期，不影响订阅与周期额度。
func TestPaymentSettleRechargeCredits(t *testing.T) {
	now := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	gw := fake.New(fake.Options{Now: func() time.Time { return now }})
	ctx := ctxWith(loginFake(t, gw, adaptertest.PrimaryUser, adaptertest.PrimaryPassword))
	before := balanceValue(t, gw, ctx)

	payAndSettle(t, gw, ctx, billing.CreateOrderInput{OrderType: billing.OrderTypeRecharge, PackID: "recharge-30"})

	if got, want := balanceValue(t, gw, ctx), before+150; got != want {
		t.Fatalf("充值到账后余额 = %v, want %v（+150）", got, want)
	}
	balance, err := gw.Balance(ctx)
	if err != nil {
		t.Fatalf("余额查询失败: %v", err)
	}
	var rechargeGrant *billing.Grant
	for i := range balance.Grants {
		if balance.Grants[i].SourceType == "balance_recharge" {
			rechargeGrant = &balance.Grants[i]
		}
	}
	if rechargeGrant == nil {
		t.Fatalf("缺少 balance_recharge 批次: %+v", balance.Grants)
	}
	if rechargeGrant.CreditsGranted != "150" || rechargeGrant.ExpireAt != nil {
		t.Fatalf("充值批次应发放 150 且永不过期: %+v", rechargeGrant)
	}
	if balance.Subscription == nil || balance.Subscription.PlanCode != member.PlanCodePro {
		t.Fatalf("充值不得改变订阅: %+v", balance.Subscription)
	}
}

// TestPaymentSettleCustomRechargeAmount 自定义金额充值（orderType=5 +
// amountCents，不传 packId）：¥10 按最低价在售充值条目费率（recharge-30：
// ¥30 → 150 积分，即 ¥1 = 5 积分）发放 50 积分，批次永不过期；越界与
// 非整百金额（整数元口径）以 3037 业务错误拒绝。
func TestPaymentSettleCustomRechargeAmount(t *testing.T) {
	now := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	gw := fake.New(fake.Options{Now: func() time.Time { return now }})
	ctx := ctxWith(loginFake(t, gw, adaptertest.PrimaryUser, adaptertest.PrimaryPassword))
	before := balanceValue(t, gw, ctx)

	order := payAndSettle(t, gw, ctx, billing.CreateOrderInput{OrderType: billing.OrderTypeRecharge, AmountCents: 1000})
	if order.AmountCents != 1000 || order.PackID != "" {
		t.Fatalf("自定义金额订单回显错误: %+v", order)
	}
	if got, want := balanceValue(t, gw, ctx), before+50; got != want {
		t.Fatalf("自定义充值到账后余额 = %v, want %v（+50）", got, want)
	}
	balance, err := gw.Balance(ctx)
	if err != nil {
		t.Fatalf("余额查询失败: %v", err)
	}
	var rechargeGrant *billing.Grant
	for i := range balance.Grants {
		if balance.Grants[i].SourceType == "balance_recharge" {
			rechargeGrant = &balance.Grants[i]
		}
	}
	if rechargeGrant == nil {
		t.Fatalf("缺少 balance_recharge 批次: %+v", balance.Grants)
	}
	if rechargeGrant.CreditsGranted != "50" || rechargeGrant.ExpireAt != nil {
		t.Fatalf("自定义充值批次应发放 50 且永不过期: %+v", rechargeGrant)
	}

	for _, cents := range []int64{999, 1_000_001, 1050} {
		_, err := gw.CreateOrder(ctx, billing.CreateOrderInput{OrderType: billing.OrderTypeRecharge, AmountCents: cents})
		var pe *ports.Error
		if err == nil || !errors.As(err, &pe) || pe.Kind != ports.KindBusiness {
			t.Fatalf("非法金额 %d 应为业务错误: %v", cents, err)
		}
		if got := balanceValue(t, gw, ctx); got != before+50 {
			t.Fatalf("被拒绝的订单不得改变余额: %v ≠ %v", got, before+50)
		}
	}
}

// TestPaymentSettlePlanUpgradeReplacesSubscription 订阅类订单（orderType=3）
// 到账：当前订阅替换为付费目标档位（一个月新周期）、周期积分按新档发放、
// entitlement 档位随之变化。
func TestPaymentSettlePlanUpgradeReplacesSubscription(t *testing.T) {
	now := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	gw := fake.New(fake.Options{Now: func() time.Time { return now }})
	ctx := ctxWith(loginFake(t, gw, adaptertest.PrimaryUser, adaptertest.PrimaryPassword))

	payAndSettle(t, gw, ctx, billing.CreateOrderInput{OrderType: billing.OrderTypeUpgrade, PlanID: "plan-max"})

	balance, err := gw.Balance(ctx)
	if err != nil {
		t.Fatalf("余额查询失败: %v", err)
	}
	if balance.Subscription == nil {
		t.Fatal("结算后应有订阅")
	}
	sub := balance.Subscription
	if sub.PlanCode != member.PlanCodeMax || sub.PlanID != "plan-max" {
		t.Fatalf("订阅应替换为 max 档: %+v", sub)
	}
	startAt, err := time.ParseInLocation("2006-01-02 15:04:05", sub.StartAt, time.UTC)
	if err != nil {
		t.Fatalf("StartAt 解析失败: %q", sub.StartAt)
	}
	expireAt, err := time.ParseInLocation("2006-01-02 15:04:05", sub.ExpireAt, time.UTC)
	if err != nil {
		t.Fatalf("ExpireAt 解析失败: %q", sub.ExpireAt)
	}
	if !startAt.Equal(now) {
		t.Fatalf("新订阅应始于结算时刻 %v, got %v", now, startAt)
	}
	if !expireAt.Equal(now.AddDate(0, 1, 0)) {
		t.Fatalf("新订阅应为一个月周期, got %v", expireAt)
	}
	// 新周期发放 max 档的 1200 积分；上周期 subscription_cycle 批次作废，
	// 周期总额重置为新档口径。
	summary, err := gw.Credits(ctx)
	if err != nil {
		t.Fatalf("积分汇总失败: %v", err)
	}
	if summary.TotalCredits != "1200" {
		t.Fatalf("周期总额应为 max 档 1200, got %q", summary.TotalCredits)
	}
	cycleGrants := 0
	for _, grant := range balance.Grants {
		if grant.SourceType == "subscription_cycle" {
			cycleGrants++
			if grant.CreditsRemaining != "1200" {
				t.Fatalf("新周期批次应为 1200 全额: %+v", grant)
			}
		}
	}
	if cycleGrants != 1 {
		t.Fatalf("应恰有一个 subscription_cycle 批次（旧的已作废）, got %d", cycleGrants)
	}
	if balance.Entitlement.PlanCode != member.PlanCodeMax {
		t.Fatalf("entitlement 应随档位变为 max: %+v", balance.Entitlement)
	}
}

// TestPaymentSettlePackAnchorsSubscriptionExpiry 加油包（orderType=4）到账：
// 积分加入余额，批次到期锚定当前订阅到期时刻。
func TestPaymentSettlePackAnchorsSubscriptionExpiry(t *testing.T) {
	now := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	gw := fake.New(fake.Options{Now: func() time.Time { return now }})
	ctx := ctxWith(loginFake(t, gw, adaptertest.PrimaryUser, adaptertest.PrimaryPassword))
	before := balanceValue(t, gw, ctx)
	seedBalance, err := gw.Balance(ctx)
	if err != nil {
		t.Fatalf("余额查询失败: %v", err)
	}
	subExpire, err := time.ParseInLocation("2006-01-02 15:04:05", seedBalance.Subscription.ExpireAt, time.UTC)
	if err != nil {
		t.Fatalf("订阅到期解析失败: %v", err)
	}

	payAndSettle(t, gw, ctx, billing.CreateOrderInput{OrderType: billing.OrderTypePack, PackID: "pack-100"})

	if got, want := balanceValue(t, gw, ctx), before+100; got != want {
		t.Fatalf("加油包到账后余额 = %v, want %v（+100）", got, want)
	}
	balance, err := gw.Balance(ctx)
	if err != nil {
		t.Fatalf("余额查询失败: %v", err)
	}
	var packGrant *billing.Grant
	for i := range balance.Grants {
		if balance.Grants[i].SourceType == "pack_purchase" {
			packGrant = &balance.Grants[i]
		}
	}
	if packGrant == nil {
		t.Fatalf("缺少 pack_purchase 批次: %+v", balance.Grants)
	}
	if packGrant.ExpireAt == nil || !packGrant.ExpireAt.Equal(subExpire) {
		t.Fatalf("加油包批次应锚定订阅到期 %v, got %+v", subExpire, packGrant.ExpireAt)
	}
}

// TestPaymentSettleIdempotentOnRepeatQueries 结算幂等：paid 之后重复查询
// 订单不会重复发放积分或重建订阅。
func TestPaymentSettleIdempotentOnRepeatQueries(t *testing.T) {
	now := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	gw := fake.New(fake.Options{Now: func() time.Time { return now }})
	ctx := ctxWith(loginFake(t, gw, adaptertest.PrimaryUser, adaptertest.PrimaryPassword))

	order := payAndSettle(t, gw, ctx, billing.CreateOrderInput{OrderType: billing.OrderTypeRecharge, PackID: "recharge-30"})
	settled := balanceValue(t, gw, ctx)
	summaryAfter, err := gw.Credits(ctx)
	if err != nil {
		t.Fatalf("积分汇总失败: %v", err)
	}
	balanceAfter, err := gw.Balance(ctx)
	if err != nil {
		t.Fatalf("余额查询失败: %v", err)
	}
	for i := 0; i < 3; i++ {
		again, err := gw.Order(ctx, order.OrderID)
		if err != nil {
			t.Fatalf("重复查询失败: %v", err)
		}
		if again.PayStatus != billing.PayStatusPaid {
			t.Fatalf("重复查询应保持 paid, got %q", again.PayStatus)
		}
		if got := balanceValue(t, gw, ctx); got != settled {
			t.Fatalf("重复查询不得重复发放: 余额 %v ≠ 结算后 %v", got, settled)
		}
	}
	if summary, _ := gw.Credits(ctx); summary != summaryAfter {
		t.Fatalf("积分汇总漂移: %+v ≠ %+v", summary, summaryAfter)
	}
	if balance, _ := gw.Balance(ctx); len(balance.Grants) != len(balanceAfter.Grants) {
		t.Fatalf("批次数量漂移: %d ≠ %d", len(balance.Grants), len(balanceAfter.Grants))
	}
}

func strPtr(s string) *string { return &s }

func loginFake(t *testing.T, gw ports.Gateway, user, password string) ports.Tokens {
	t.Helper()
	tokens, err := gw.Login(t.Context(), member.LoginInput{Identifier: user, Password: password})
	if err != nil {
		t.Fatalf("登录失败: %v", err)
	}
	return tokens
}

func ctxWith(tokens ports.Tokens) context.Context {
	return ports.WithAccessToken(context.Background(), tokens.Token)
}
