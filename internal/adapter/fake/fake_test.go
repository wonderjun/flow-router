package fake_test

import (
	"context"
	"errors"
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
