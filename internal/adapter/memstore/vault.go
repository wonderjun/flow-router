package memstore

import (
	"context"
	"sync"

	"flow-router/internal/ports"
)

// Vault 内存版 API Key 明文保险库：零值即可用，并发安全，进程退出即清空。
type Vault struct {
	mu   sync.Mutex
	data map[string]string
}

var _ ports.KeyVault = (*Vault)(nil)

// Get 按 keyID 读取明文；不存在返回 ports.ErrNoKeySecret。
func (v *Vault) Get(_ context.Context, keyID string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	secret, ok := v.data[keyID]
	if !ok {
		return "", ports.ErrNoKeySecret
	}
	return secret, nil
}

// Put 保存或覆盖指定 keyID 的明文。
func (v *Vault) Put(_ context.Context, keyID, secret string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.data == nil {
		v.data = make(map[string]string)
	}
	v.data[keyID] = secret
	return nil
}

// Delete 删除指定 keyID 的明文；不存在视为成功。
func (v *Vault) Delete(_ context.Context, keyID string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.data, keyID)
	return nil
}
