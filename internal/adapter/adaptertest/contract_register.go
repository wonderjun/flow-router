package adaptertest

import (
	"strings"
	"testing"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

// testFreshAccountIsEmpty 新注册的账号必须从零开始：无 API 密钥、无用量
// 记录（只有 30 天体验订阅 + 5 体验积分），登录后校验 List 与 Usage。
func testFreshAccountIsEmpty(t *testing.T, gw ports.Gateway) {
	t.Helper()
	const (
		email    = "fresh-account@example.com"
		userName = "fresh-user"
		password = "contract-pass-8"
	)
	if err := gw.SendRegisterCode(t.Context(), email); err != nil {
		t.Fatalf("发送验证码失败: %v", err)
	}
	if err := gw.Register(t.Context(), member.RegisterInput{
		UserName: userName,
		Email:    email,
		Password: password,
		Code:     "123456",
	}); err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	tokens := login(t, gw, userName, password)
	ctx := authCtx(tokens)

	keys, err := gw.List(ctx)
	if err != nil {
		t.Fatalf("新账号拉取密钥列表失败: %v", err)
	}
	if len(keys) != 0 {
		t.Fatalf("新注册账号不应预置密钥, got %d 把: %+v", len(keys), keys)
	}
	created, _, err := gw.Create(ctx, apikey.CreateInput{
		Name:             "first-key",
		PlatformGroupIDs: validGroupIDs(t, gw, tokens),
	})
	if err != nil {
		t.Fatalf("新账号创建首把密钥失败: %v", err)
	}
	if want := userName + "-key-1"; !strings.HasSuffix(created.KeyID, want) {
		t.Fatalf("新账号首把密钥 ID = %q, 应以 %q 结尾", created.KeyID, want)
	}

	usage, err := gw.Usage(ctx, billing.UsageQuery{CurrentPage: 1, PageSize: maxContractPageSize})
	if err != nil {
		t.Fatalf("新账号拉取用量失败: %v", err)
	}
	if usage.Total != 0 || len(usage.Items) != 0 {
		t.Fatalf("新注册账号不应有用量记录, total=%d items=%d", usage.Total, len(usage.Items))
	}
}
