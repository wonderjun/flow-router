// Package adaptertest 是网关端口的语义契约套件（标准库，可对任意
// ports.Gateway 实现运行）：internal/adapter/fake 每批跑一遍，未来的
// HTTP 适配器接线后同样运行，保证「演示数据」与「真实网关」行为一致。
//
// 契约只依据网关公开语义（DTO 注释与 flow-core premium client 先例），
// 不依赖任何实现的内部细节。实现方需提供的种子账号见下方常量。
package adaptertest

import (
	"context"
	"errors"
	"testing"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

// 契约约定的种子账号：付费主账号（数据丰富）与免费体验账号。
// 任何 Gateway 实现必须内置同名同密码的账号。
const (
	PrimaryUser     = "demo"
	PrimaryPassword = "demo123"
	TrialUser       = "trial"
	TrialPassword   = "trial123"
)

// maxContractPageSize 契约翻页使用的页大小 = 网关用量单页上限。
const maxContractPageSize = 100

// RunGatewayContract 运行全部契约子测试；newGateway 每个子测试调用一次，
// 返回全新状态的网关实现。
func RunGatewayContract(t *testing.T, newGateway func(t *testing.T) ports.Gateway) {
	t.Run("未登录调用按未登录分类", func(t *testing.T) { testUnauthenticated(t, newGateway(t)) })
	t.Run("错误密码为业务错误", func(t *testing.T) { testWrongPassword(t, newGateway(t)) })
	t.Run("登录颁发令牌对", func(t *testing.T) { testLoginIssuesTokens(t, newGateway(t)) })
	t.Run("改密吊销同账号全部会话", func(t *testing.T) { testChangePasswordRevokesUserSessions(t, newGateway(t)) })
	t.Run("刷新轮换并拒绝旧令牌", func(t *testing.T) { testRefreshRotation(t, newGateway(t)) })
	t.Run("登出吊销刷新令牌", func(t *testing.T) { testLogoutRevokes(t, newGateway(t)) })
	t.Run("注册履约体验订阅", func(t *testing.T) { testRegisterTrial(t, newGateway(t)) })
	t.Run("新注册账号无密钥无用量", func(t *testing.T) { testFreshAccountIsEmpty(t, newGateway(t)) })
	t.Run("档位目录排除 free 且积分包公开", func(t *testing.T) { testPublicCatalog(t, newGateway(t)) })
	t.Run("积分汇总与余额信封", func(t *testing.T) { testCreditsSummary(t, newGateway(t)) })
	t.Run("体验档与付费档权益矩阵", func(t *testing.T) { testEntitlementMatrix(t, newGateway(t)) })
	t.Run("API 密钥生命周期", func(t *testing.T) { testAPIKeyLifecycle(t, newGateway(t)) })
	t.Run("用量分页与半开区间", func(t *testing.T) { testUsagePaging(t, newGateway(t)) })
	t.Run("模型目录", func(t *testing.T) { testModelsCatalog(t, newGateway(t)) })
	t.Run("支付订单与状态机", func(t *testing.T) { RunOrdersPaymentContract(t, newGateway(t)) })
}

// login 用给定凭据登录并返回令牌对；失败直接 Fatal。
func login(t *testing.T, gw ports.Gateway, user, password string) ports.Tokens {
	t.Helper()
	tokens, err := gw.Login(t.Context(), member.LoginInput{Identifier: user, Password: password})
	if err != nil {
		t.Fatalf("登录 %s 失败: %v", user, err)
	}
	if tokens.Token == "" || tokens.RefreshToken == "" {
		t.Fatalf("令牌对不完整: %+v", tokens)
	}
	return tokens
}

// loginPrimary 用种子主账号登录。
func loginPrimary(t *testing.T, gw ports.Gateway) ports.Tokens {
	t.Helper()
	return login(t, gw, PrimaryUser, PrimaryPassword)
}

// authCtx 把访问令牌注入 ctx。
func authCtx(tokens ports.Tokens) context.Context {
	return ports.WithAccessToken(context.Background(), tokens.Token)
}

// requireBusinessError 断言 err 为业务错误（非未登录类）并返回它。
func requireBusinessError(t *testing.T, err error) *ports.Error {
	t.Helper()
	if err == nil {
		t.Fatal("want 业务错误, got nil")
	}
	if ports.IsUnauthenticated(err) {
		t.Fatalf("want 业务错误, got 未登录类: %v", err)
	}
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Kind != ports.KindBusiness {
		t.Fatalf("want KindBusiness, got %v", err)
	}
	if pe.Code == 0 {
		t.Fatalf("业务错误应携带非零 code: %v", err)
	}
	return pe
}

// requireUnauthenticated 断言 err 满足 ports.IsUnauthenticated。
func requireUnauthenticated(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("want 未登录类错误, got nil")
	}
	if !ports.IsUnauthenticated(err) {
		t.Fatalf("want 未登录类错误, got %v", err)
	}
}

// fetchAllUsage 按页走完用量分页（页大小取网关单页上限 100），返回全部
// 记录与 total；翻页失败、与 total 不吻合或出现重复记录即 Fatal。
func fetchAllUsage(t *testing.T, gw ports.Gateway, tokens ports.Tokens) []billing.UsageRecord {
	t.Helper()
	ctx := authCtx(tokens)
	seen := map[string]bool{}
	var all []billing.UsageRecord
	total := -1
	for page := 1; ; page++ {
		res, err := gw.Usage(ctx, billing.UsageQuery{CurrentPage: page, PageSize: maxContractPageSize})
		if err != nil {
			t.Fatalf("翻页 %d 失败: %v", page, err)
		}
		if len(res.Items) > maxContractPageSize {
			t.Fatalf("第 %d 页条数 %d 超过单页上限 %d", page, len(res.Items), maxContractPageSize)
		}
		if total < 0 {
			total = res.Total
		} else if res.Total != total {
			t.Fatalf("翻页期间 total 漂移: %d -> %d", total, res.Total)
		}
		for _, item := range res.Items {
			if seen[item.RequestID] {
				t.Fatalf("请求 %s 在分页中重复出现", item.RequestID)
			}
			seen[item.RequestID] = true
		}
		all = append(all, res.Items...)
		if len(all) >= total || len(res.Items) == 0 {
			break
		}
	}
	if len(all) != total {
		t.Fatalf("翻页合计 %d, want total %d", len(all), total)
	}
	return all
}
