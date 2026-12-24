package adaptertest

import (
	"context"
	"regexp"
	"testing"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
)

// plaintextPattern 接受当前演示与网关格式：fk- + 32 或 48 位字母数字。
var plaintextPattern = regexp.MustCompile(`^fk-(?:[A-Za-z0-9]{32}|[A-Za-z0-9]{48})$`)

// strp 字符串指针。
func strp(s string) *string { return &s }

// groupp 字符串切片指针（Update 的三态授权字段用）。
func groupp(ids []string) *[]string { return &ids }

// testModelsCatalog 模型目录需登录且结构完整（模型带分组与协议）。
func testModelsCatalog(t *testing.T, gw ports.Gateway) {
	t.Helper()
	tokens := loginPrimary(t, gw)
	models, err := gw.Models(authCtx(tokens))
	if err != nil {
		t.Fatalf("拉取模型目录失败: %v", err)
	}
	if len(models) == 0 {
		t.Fatal("模型目录不应为空")
	}
	seenKeys := map[string]bool{}
	for _, m := range models {
		if m.ModelKey == "" {
			t.Fatal("模型缺 modelKey")
		}
		if seenKeys[m.ModelKey] {
			t.Fatalf("modelKey 重复: %s", m.ModelKey)
		}
		seenKeys[m.ModelKey] = true
		if len(m.Groups) == 0 {
			t.Fatalf("模型 %s 应至少属于一个分组", m.ModelKey)
		}
		if len(m.Protocols) == 0 {
			t.Fatalf("模型 %s 应至少声明一个协议", m.ModelKey)
		}
	}
	// 扁平化分组应非空且无重复。
	ids := map[string]bool{}
	for _, g := range catalog.FlattenGroups(models) {
		if ids[g.PlatformGroupID] {
			t.Fatalf("分组重复: %s", g.PlatformGroupID)
		}
		ids[g.PlatformGroupID] = true
	}
}

// testAPIKeyLifecycle 密钥生命周期：创建明文一次性下发、列表不回明文、
// 空/非法授权拒绝、更新三态语义、吊销与删除。
func testAPIKeyLifecycle(t *testing.T, gw ports.Gateway) {
	t.Helper()
	tokens := loginPrimary(t, gw)
	ctx := authCtx(tokens)
	groupIDs := validGroupIDs(t, gw, tokens)

	keys, err := gw.List(ctx)
	if err != nil {
		t.Fatalf("拉取密钥列表失败: %v", err)
	}
	if len(keys) == 0 {
		t.Fatal("种子账号应预置密钥")
	}

	// 1) 非法入参拒绝。
	_, _, err = gw.Create(ctx, apikey.CreateInput{Name: "空授权", PlatformGroupIDs: []string{}})
	requireBusinessError(t, err)
	_, _, err = gw.Create(ctx, apikey.CreateInput{Name: "未知分组", PlatformGroupIDs: []string{"grp-unknown"}})
	requireBusinessError(t, err)
	_, _, err = gw.Create(ctx, apikey.CreateInput{Name: " ", PlatformGroupIDs: groupIDs})
	requireBusinessError(t, err)

	// 2) 创建成功：明文仅本次返回，格式 fk- + 32 位字母数字。
	created, plaintext, err := gw.Create(ctx, apikey.CreateInput{
		Name:             "contract-key",
		Description:      "契约测试",
		CreditLimit:      strp("100"),
		PlatformGroupIDs: groupIDs,
	})
	if err != nil {
		t.Fatalf("创建密钥失败: %v", err)
	}
	if !plaintextPattern.MatchString(plaintext) {
		t.Fatalf("明文格式不符: %q", plaintext)
	}
	if created.KeyID == "" || created.Status != apikey.StatusActive {
		t.Fatalf("创建返回不完整: %+v", created)
	}
	if created.KeyPrefix == plaintext || len(created.KeyPrefix) >= len(plaintext) {
		t.Fatalf("列表字段不得携带明文: prefix=%q", created.KeyPrefix)
	}

	// 3) 列表永不暴露明文。
	keys, err = gw.List(ctx)
	if err != nil {
		t.Fatalf("再次拉取列表失败: %v", err)
	}
	for _, k := range keys {
		if k.KeyPrefix == plaintext || k.Name == plaintext || k.Description == plaintext {
			t.Fatalf("列表暴露了明文: %+v", k)
		}
	}

	// 4) 更新三态语义。
	if err := gw.Update(ctx, created.KeyID, apikey.UpdateInput{Name: strp("renamed")}); err != nil {
		t.Fatalf("更新名称失败: %v", err)
	}
	updated := findKey(t, gw, ctx, created.KeyID)
	if updated.Name != "renamed" {
		t.Fatalf("名称未更新: %+v", updated)
	}
	if updated.CreditLimit == nil || *updated.CreditLimit != "100" {
		t.Fatalf("未携带 CreditLimit 时限额应不变, got %v", updated.CreditLimit)
	}
	// 显式空串 = 无限制。
	if err := gw.Update(ctx, created.KeyID, apikey.UpdateInput{CreditLimit: strp("")}); err != nil {
		t.Fatalf("清空限额失败: %v", err)
	}
	updated = findKey(t, gw, ctx, created.KeyID)
	if updated.CreditLimit != nil {
		t.Fatalf("空串限额应为无限制(nil), got %v", *updated.CreditLimit)
	}
	// 授权整集替换。
	if err := gw.Update(ctx, created.KeyID, apikey.UpdateInput{PlatformGroupIDs: groupp(groupIDs[:1])}); err != nil {
		t.Fatalf("替换授权失败: %v", err)
	}
	updated = findKey(t, gw, ctx, created.KeyID)
	if len(updated.PlatformGroupIDs) != 1 || updated.PlatformGroupIDs[0] != groupIDs[0] {
		t.Fatalf("授权应整集替换, got %v", updated.PlatformGroupIDs)
	}
	// 显式空数组 = 撤销全部授权。
	if err := gw.Update(ctx, created.KeyID, apikey.UpdateInput{PlatformGroupIDs: groupp([]string{})}); err != nil {
		t.Fatalf("撤销授权失败: %v", err)
	}
	updated = findKey(t, gw, ctx, created.KeyID)
	if len(updated.PlatformGroupIDs) != 0 {
		t.Fatalf("撤销后授权应为空, got %v", updated.PlatformGroupIDs)
	}

	// 5) 吊销与删除。
	if err := gw.Revoke(ctx, created.KeyID); err != nil {
		t.Fatalf("吊销失败: %v", err)
	}
	found := findKey(t, gw, ctx, created.KeyID)
	if found.Status != apikey.StatusRevoked {
		t.Fatalf("吊销后状态 = %q, want revoked", found.Status)
	}
	if err := gw.Delete(ctx, created.KeyID); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	if _, ok := lookupKey(gw, ctx, created.KeyID); ok {
		t.Fatalf("删除后密钥仍在列表: %s", created.KeyID)
	}

	// 6) 未知密钥的业务错误。
	requireBusinessError(t, gw.Revoke(ctx, "no-such-key"))
	requireBusinessError(t, gw.Delete(ctx, "no-such-key"))
	if err := gw.Update(ctx, "no-such-key", apikey.UpdateInput{}); err == nil {
		t.Fatal("更新未知密钥应报错")
	} else {
		requireBusinessError(t, err)
	}
}

// validGroupIDs 从模型目录取合法分组 ID（实现无关的授权来源）。
func validGroupIDs(t *testing.T, gw ports.Gateway, tokens ports.Tokens) []string {
	t.Helper()
	models, err := gw.Models(authCtx(tokens))
	if err != nil || len(models) == 0 {
		t.Fatalf("目录不可用, 无法取得合法分组: err=%v models=%d", err, len(models))
	}
	groups := catalog.FlattenGroups(models)
	if len(groups) == 0 {
		t.Fatal("目录分组不应为空")
	}
	ids := make([]string, 0, len(groups))
	for _, g := range groups {
		ids = append(ids, g.PlatformGroupID)
	}
	return ids
}

// lookupKey 在列表中查找密钥。
func lookupKey(gw ports.Gateway, ctx context.Context, keyID string) (apikey.Key, bool) {
	keys, err := gw.List(ctx)
	if err != nil {
		return apikey.Key{}, false
	}
	for _, k := range keys {
		if k.KeyID == keyID {
			return k, true
		}
	}
	return apikey.Key{}, false
}

// findKey 查找密钥，缺失即 Fatal。
func findKey(t *testing.T, gw ports.Gateway, ctx context.Context, keyID string) apikey.Key {
	t.Helper()
	k, ok := lookupKey(gw, ctx, keyID)
	if !ok {
		t.Fatalf("密钥 %s 不在列表中", keyID)
	}
	return k
}
