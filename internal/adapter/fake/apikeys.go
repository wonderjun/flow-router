package fake

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"flow-router/internal/domain/apikey"
)

// List 当前会员的密钥列表（GET /api/v1/apikey/list）。
func (g *Gateway) List(ctx context.Context) ([]apikey.Key, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	acc, err := g.userLocked(ctx)
	if err != nil {
		return nil, err
	}
	out := append([]apikey.Key(nil), acc.keys...)
	return out, nil
}

// Create 创建密钥（POST /api/v1/apikey/create）：明文仅本次返回，
// 之后仅保留 `fk-xx****` 前缀；分组授权必填非空。
func (g *Gateway) Create(ctx context.Context, in apikey.CreateInput) (apikey.Key, string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	acc, err := g.userLocked(ctx)
	if err != nil {
		return apikey.Key{}, "", err
	}
	if strings.TrimSpace(in.Name) == "" {
		return apikey.Key{}, "", errBusiness(codeParamInvalid, "名称不能为空")
	}
	if len(in.PlatformGroupIDs) == 0 {
		return apikey.Key{}, "", errBusiness(codeParamInvalid, "至少授权一个平台分组")
	}
	if err := g.validateGroupsLocked(in.PlatformGroupIDs); err != nil {
		return apikey.Key{}, "", err
	}
	limit, err := normalizeCreditLimit(in.CreditLimit)
	if err != nil {
		return apikey.Key{}, "", err
	}
	expireAt, err := parseExpireAt(in.ExpireAt)
	if err != nil {
		return apikey.Key{}, "", err
	}

	plaintext := "fk-" + randToken(g.rng, 32)
	prefix := plaintext[:5] + "****" // fk-ab**** 形态
	acc.seqKey++
	key := apikey.Key{
		KeyID:            acc.userName + "-key-" + strconv.Itoa(acc.seqKey),
		Name:             in.Name,
		Description:      in.Description,
		KeyPrefix:        prefix,
		CreditLimit:      limit,
		CreditUsed:       "0",
		ExpireAt:         expireAt,
		Status:           apikey.StatusActive,
		CreatedAt:        g.currentTime(),
		PlatformGroupIDs: append([]string(nil), in.PlatformGroupIDs...),
	}
	sort.Strings(key.PlatformGroupIDs)
	acc.keys = append(acc.keys, key)
	return cloneKey(key), plaintext, nil
}

// Update 更新密钥（PUT /api/v1/apikey/update/:keyId）：指针三态语义，
// nil = 不变；PlatformGroupIDs 显式空数组 = 撤销全部授权。
func (g *Gateway) Update(ctx context.Context, keyID string, in apikey.UpdateInput) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	acc, err := g.userLocked(ctx)
	if err != nil {
		return err
	}
	idx := indexOfKey(acc.keys, keyID)
	if idx < 0 {
		return errBusiness(codeNotFound, "密钥不存在")
	}
	key := &acc.keys[idx]

	if in.Name != nil {
		if strings.TrimSpace(*in.Name) == "" {
			return errBusiness(codeParamInvalid, "名称不能为空")
		}
		key.Name = *in.Name
	}
	if in.Description != nil {
		key.Description = *in.Description
	}
	if in.CreditLimit != nil {
		limit, err := normalizeCreditLimit(in.CreditLimit)
		if err != nil {
			return err
		}
		key.CreditLimit = limit
	}
	if in.ExpireAt != nil {
		expireAt, err := parseExpireAt(in.ExpireAt)
		if err != nil {
			return err
		}
		key.ExpireAt = expireAt
	}
	if in.PlatformGroupIDs != nil {
		if err := g.validateGroupsLocked(*in.PlatformGroupIDs); err != nil {
			return err
		}
		key.PlatformGroupIDs = append([]string(nil), *in.PlatformGroupIDs...)
		sort.Strings(key.PlatformGroupIDs)
	}
	return nil
}

// Revoke 吊销密钥（POST /api/v1/apikey/revoke/:keyId）：状态置 revoked。
func (g *Gateway) Revoke(ctx context.Context, keyID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	acc, err := g.userLocked(ctx)
	if err != nil {
		return err
	}
	idx := indexOfKey(acc.keys, keyID)
	if idx < 0 {
		return errBusiness(codeNotFound, "密钥不存在")
	}
	acc.keys[idx].Status = apikey.StatusRevoked
	return nil
}

// Delete 删除密钥（DELETE /api/v1/apikey/:keyId）。
func (g *Gateway) Delete(ctx context.Context, keyID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	acc, err := g.userLocked(ctx)
	if err != nil {
		return err
	}
	idx := indexOfKey(acc.keys, keyID)
	if idx < 0 {
		return errBusiness(codeNotFound, "密钥不存在")
	}
	acc.keys = append(acc.keys[:idx], acc.keys[idx+1:]...)
	return nil
}

// validateGroupsLocked 校验分组授权集合：不允许未知分组与重复项。须持锁调用。
func (g *Gateway) validateGroupsLocked(groupIDs []string) error {
	known := map[string]bool{}
	for _, m := range g.models {
		for _, grp := range m.Groups {
			known[grp.PlatformGroupID] = true
		}
	}
	seen := map[string]bool{}
	for _, id := range groupIDs {
		if seen[id] {
			return errBusiness(codeParamInvalid, "分组授权重复: "+id)
		}
		seen[id] = true
		if !known[id] {
			return errBusiness(codeParamInvalid, "未知平台分组: "+id)
		}
	}
	return nil
}

// normalizeCreditLimit 归一化积分限制：nil/空串 = 无限制（nil）；
// 非数字或 ≤0 拒绝。对齐网关「空 = 无限制」语义。
func normalizeCreditLimit(limit *string) (*string, error) {
	if limit == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*limit)
	if trimmed == "" {
		return nil, nil
	}
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || v <= 0 {
		return nil, errBusiness(codeParamInvalid, "积分限制需为大于 0 的数字")
	}
	return &trimmed, nil
}

// parseExpireAt 解析有效期：nil/空 = 网关兜底 2099-12-01；非法 RFC3339 拒绝。
func parseExpireAt(expire *string) (time.Time, error) {
	if expire == nil || strings.TrimSpace(*expire) == "" {
		return apikey.DefaultExpireAt, nil
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(*expire))
	if err != nil {
		return time.Time{}, errBusiness(codeParamInvalid, "有效期需为 RFC3339 格式")
	}
	return t, nil
}

// indexOfKey 按 KeyID 定位密钥下标；未找到返回 -1。
func indexOfKey(keys []apikey.Key, keyID string) int {
	for i := range keys {
		if keys[i].KeyID == keyID {
			return i
		}
	}
	return -1
}

// cloneKey 密钥条目深拷贝（切片字段不共享底层数组）。
func cloneKey(k apikey.Key) apikey.Key {
	k.PlatformGroupIDs = append([]string(nil), k.PlatformGroupIDs...)
	return k
}
