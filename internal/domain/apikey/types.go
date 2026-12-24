// Package apikey 是 API 密钥域：密钥模型、展示状态/用量纯逻辑、
// 调用示例代码与日期换算辅助。
//
// 类型镜像 flow-gateway apikey 域的对外 DTO（JSON tag camelCase 同名）。
package apikey

import "time"

// 密钥状态常量（与网关 api_key.status 一致）。
const (
	StatusActive  = "active"
	StatusRevoked = "revoked"
)

// DefaultExpireAt 是创建/更新时未指定有效期的网关兜底到期时刻（2099-12-01）。
var DefaultExpireAt = time.Date(2099, 12, 1, 0, 0, 0, 0, time.UTC)

// Key API 密钥条目（镜像 gateway ApiKeyItem，列表/详情通用）。
type Key struct {
	KeyID       string     `json:"keyId"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	KeyPrefix   string     `json:"keyPrefix"`   // 如 fk-ab****（明文永不回传）
	CreditLimit *string    `json:"creditLimit"` // nil 或空串 = 无限制
	CreditUsed  string     `json:"creditUsed"`
	ExpireAt    time.Time  `json:"expireAt"`
	Status      string     `json:"status"`
	LastUsedAt  *time.Time `json:"lastUsedAt"`
	CreatedAt   time.Time  `json:"createdAt"`
	// PlatformGroupIDs 平台分组授权（升序）；无授权为空数组。
	PlatformGroupIDs []string `json:"platformGroupIds"`
}

// CreateInput 创建密钥入参（镜像 gateway ApiKeyCreateRequest）。
// CreditLimit/ExpireAt 为 nil 或空串时分别取「无限制」与网关兜底到期日。
type CreateInput struct {
	Name        string  // 名称（必填）
	Description string  // 描述
	CreditLimit *string // 积分限制（十进制字符串，空 = 无限制）
	ExpireAt    *string // 有效期（RFC3339，空 = 2099-12-01）
	// PlatformGroupIds 平台分组授权：创建必填非空，未知/重复/停用整体拒绝。
	PlatformGroupIDs []string `json:"platformGroupIds"`
}

// UpdateInput 更新密钥入参（镜像 gateway ApiKeyUpdateRequest 的指针三态语义）。
// 所有指针字段 nil = 不修改；CreditLimit 显式空串 = 无限制；
// PlatformGroupIDs nil = 不变、显式空数组 = 撤销全部、非空 = 整集替换。
type UpdateInput struct {
	Name             *string
	Description      *string
	CreditLimit      *string
	ExpireAt         *string
	PlatformGroupIDs *[]string
}
