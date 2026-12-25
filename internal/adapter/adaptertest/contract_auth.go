package adaptertest

import (
	"context"
	"testing"
	"time"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

// testUnauthenticated 全部需登录端口在无令牌/未知令牌时必须按未登录分类。
func testUnauthenticated(t *testing.T, gw ports.Gateway) {
	t.Helper()
	ctxs := []struct {
		label string
		ctx   context.Context
	}{
		{"空 ctx", context.Background()},
		{"未知令牌", ports.WithAccessToken(context.Background(), "at-garbage")},
	}
	for _, tc := range ctxs {
		t.Run(tc.label, func(t *testing.T) {
			checkUnauth(t, gw, tc.ctx)
		})
	}
}

// checkUnauth 以给定 ctx 逐个调用需登录端口，断言全部按未登录类失败。
func checkUnauth(t *testing.T, gw ports.Gateway, ctx context.Context) {
	t.Helper()
	if _, err := gw.Me(ctx); err != nil {
		requireUnauthenticated(t, err)
	} else {
		t.Fatal("Me: want 错误, got nil")
	}
	if err := gw.ChangePassword(ctx, member.ChangePasswordInput{OldPassword: "old-password", NewPassword: "new-password"}); err != nil {
		requireUnauthenticated(t, err)
	} else {
		t.Fatal("ChangePassword: want 错误, got nil")
	}
	if _, err := gw.Balance(ctx); err != nil {
		requireUnauthenticated(t, err)
	} else {
		t.Fatal("Balance: want 错误, got nil")
	}
	if _, err := gw.Credits(ctx); err != nil {
		requireUnauthenticated(t, err)
	} else {
		t.Fatal("Credits: want 错误, got nil")
	}
	if _, err := gw.Usage(ctx, billing.UsageQuery{CurrentPage: 1, PageSize: 10}); err != nil {
		requireUnauthenticated(t, err)
	} else {
		t.Fatal("Usage: want 错误, got nil")
	}
	if _, err := gw.List(ctx); err != nil {
		requireUnauthenticated(t, err)
	} else {
		t.Fatal("List: want 错误, got nil")
	}
	if _, err := gw.Models(ctx); err != nil {
		requireUnauthenticated(t, err)
	} else {
		t.Fatal("Models: want 错误, got nil")
	}
	if _, err := gw.CreateOrder(ctx, billing.CreateOrderInput{OrderType: billing.OrderTypeNew, PlanID: "plan-lite"}); err != nil {
		requireUnauthenticated(t, err)
	} else {
		t.Fatal("CreateOrder: want 错误, got nil")
	}
	if _, err := gw.CreateOrderPayment(ctx, "order-00001"); err != nil {
		requireUnauthenticated(t, err)
	} else {
		t.Fatal("CreateOrderPayment: want 错误, got nil")
	}
	if _, err := gw.Order(ctx, "order-00001"); err != nil {
		requireUnauthenticated(t, err)
	} else {
		t.Fatal("Order: want 错误, got nil")
	}
}

// testWrongPassword 密码错误是业务错误而非未登录类。
func testWrongPassword(t *testing.T, gw ports.Gateway) {
	t.Helper()
	_, err := gw.Login(t.Context(), member.LoginInput{Identifier: PrimaryUser, Password: "definitely-wrong"})
	requireBusinessError(t, err)
}

// testLoginIssuesTokens 登录成功颁发可用的令牌对。
func testLoginIssuesTokens(t *testing.T, gw ports.Gateway) {
	t.Helper()
	tokens := loginPrimary(t, gw)
	profile, err := gw.Me(authCtx(tokens))
	if err != nil {
		t.Fatalf("新令牌调用 Me 失败: %v", err)
	}
	if profile.UserName == "" {
		t.Fatal("Me 应返回用户名")
	}
}

// testChangePasswordRevokesUserSessions 改密成功吊销该用户全部会话，旧密码
// 不能继续登录；其他账号已有会话保持可用，新密码可建立新会话。
func testChangePasswordRevokesUserSessions(t *testing.T, gw ports.Gateway) {
	t.Helper()
	first := loginPrimary(t, gw)
	second := loginPrimary(t, gw)
	other := login(t, gw, TrialUser, TrialPassword)
	ctx := authCtx(first)
	const newPassword = "changed-password"
	if err := gw.ChangePassword(ctx, member.ChangePasswordInput{OldPassword: PrimaryPassword, NewPassword: newPassword}); err != nil {
		t.Fatalf("修改密码失败: %v", err)
	}
	for _, pair := range []ports.Tokens{first, second} {
		if _, err := gw.Me(authCtx(pair)); err != nil {
			requireUnauthenticated(t, err)
		} else {
			t.Fatal("改密后旧访问令牌仍可用")
		}
		if _, err := gw.Refresh(t.Context(), pair.RefreshToken); err != nil {
			requireUnauthenticated(t, err)
		} else {
			t.Fatal("改密后旧刷新令牌仍可用")
		}
	}
	if _, err := gw.Me(authCtx(other)); err != nil {
		t.Fatalf("改密误伤其他账号会话: %v", err)
	}
	_, err := gw.Login(t.Context(), member.LoginInput{Identifier: PrimaryUser, Password: PrimaryPassword})
	requireBusinessError(t, err)
	fresh := login(t, gw, PrimaryUser, newPassword)
	if _, err := gw.Me(authCtx(fresh)); err != nil {
		t.Fatalf("新密码无法建立可用会话: %v", err)
	}
}

// testRefreshRotation 刷新轮换出新令牌对，旧刷新令牌被拒绝；轮换后复用
// （判泄露）收掉该用户全部会话，轮换出的访问令牌一并失效。
func testRefreshRotation(t *testing.T, gw ports.Gateway) {
	t.Helper()
	pair1 := loginPrimary(t, gw)
	pair2, err := gw.Refresh(t.Context(), pair1.RefreshToken)
	if err != nil {
		t.Fatalf("刷新失败: %v", err)
	}
	if pair2.Token == "" || pair2.RefreshToken == "" {
		t.Fatalf("轮换令牌对不完整: %+v", pair2)
	}
	if pair2.RefreshToken == pair1.RefreshToken {
		t.Fatal("刷新应轮换出新的 refresh token")
	}
	// 新访问令牌可用。
	if _, err := gw.Me(authCtx(pair2)); err != nil {
		t.Fatalf("轮换后的访问令牌不可用: %v", err)
	}
	// 旧刷新令牌按未登录类拒绝。
	_, err = gw.Refresh(t.Context(), pair1.RefreshToken)
	requireUnauthenticated(t, err)
	// 轮换后复用判泄露：收缴全部会话，轮换出的访问令牌（pair2）随之失效。
	if _, err := gw.Me(authCtx(pair2)); err != nil {
		requireUnauthenticated(t, err)
	} else {
		t.Fatal("轮换令牌复用后，pair2 访问令牌应被收缴")
	}
}

// testLogoutRevokes 登出后刷新令牌被吊销；重放仅幂等拒绝，不收缴会话
// （登出后重新登录照常可用）。
func testLogoutRevokes(t *testing.T, gw ports.Gateway) {
	t.Helper()
	pair := loginPrimary(t, gw)
	if err := gw.Logout(t.Context(), pair.RefreshToken); err != nil {
		t.Fatalf("登出失败: %v", err)
	}
	_, err := gw.Refresh(t.Context(), pair.RefreshToken)
	requireUnauthenticated(t, err)
	// 登出令牌重放（旧标签页/在途刷新场景）同样只是拒绝。
	_, err = gw.Refresh(t.Context(), pair.RefreshToken)
	requireUnauthenticated(t, err)
	// 未收缴会话：登出后重新登录照常成功（不牵连其他设备/后续登录）。
	login(t, gw, PrimaryUser, PrimaryPassword)
}

// testRegisterTrial 注册不自动登录；登录后履约 30 天免费体验
// （balance "5"、planCode free、isTrial true、到期 ≈ 30 天），
// 验证码发送有 60 秒冷却。
func testRegisterTrial(t *testing.T, gw ports.Gateway) {
	t.Helper()
	const (
		email    = "contract-register@example.com"
		userName = "contract-user"
		password = "contract-pass-8"
	)
	if err := gw.SendRegisterCode(t.Context(), email); err != nil {
		t.Fatalf("发送验证码失败: %v", err)
	}
	// 冷却内重发为业务错误。
	err := gw.SendRegisterCode(t.Context(), email)
	requireBusinessError(t, err)

	if err := gw.Register(t.Context(), member.RegisterInput{
		UserName: userName,
		Email:    email,
		Password: password,
		Code:     "123456", // 演示实现接受任意 6 位数字
	}); err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	// 重复用户名为业务错误。
	err = gw.Register(t.Context(), member.RegisterInput{
		UserName: userName,
		Email:    email,
		Password: password,
		Code:     "654321",
	})
	requireBusinessError(t, err)

	// 注册不自动登录。
	_, err = gw.Me(t.Context())
	requireUnauthenticated(t, err)

	// 登录后校验体验履约。
	tokens := login(t, gw, userName, password)
	balance, err := gw.Balance(authCtx(tokens))
	if err != nil {
		t.Fatalf("拉取余额失败: %v", err)
	}
	if balance.Balance != "5" {
		t.Fatalf("体验余额 = %q, want \"5\"", balance.Balance)
	}
	ent := balance.Entitlement
	if ent.PlanCode != member.PlanCodeFree || !ent.IsTrial {
		t.Fatalf("体验 entitlement = %+v", ent)
	}
	expireAt, err := time.Parse(time.RFC3339, ent.ExpireAt)
	if err != nil {
		t.Fatalf("ExpireAt 应为 RFC3339: %v", err)
	}
	// 容忍测试执行耗时：注册时刻 ≈ now，30 天体验到期应落在 (29d, 31d)。
	until := time.Until(expireAt)
	if until <= 29*24*time.Hour || until >= 31*24*time.Hour {
		t.Fatalf("体验到期距今 %v, want ≈30 天", until)
	}
	// Me 携带当前订阅。
	profile, err := gw.Me(authCtx(tokens))
	if err != nil {
		t.Fatalf("Me 失败: %v", err)
	}
	if profile.Subscription == nil || profile.Subscription.PlanCode != member.PlanCodeFree {
		t.Fatalf("Me 应携带 free 订阅, got %+v", profile.Subscription)
	}
}
