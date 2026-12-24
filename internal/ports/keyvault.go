package ports

import (
	"context"
	"errors"
)

// KeyVault 仅存本应用创建过的 API Key 明文，按 keyID 索引，供 Agent 同步读取。
// 明文只来自创建响应，绝不回读网关；实现方负责持久化与并发安全。
type KeyVault interface {
	Get(ctx context.Context, keyID string) (string, error) // 不存在返回 ErrNoKeySecret
	Put(ctx context.Context, keyID, secret string) error
	Delete(ctx context.Context, keyID string) error
}

var ErrNoKeySecret = errors.New("ports: api key secret not found")
