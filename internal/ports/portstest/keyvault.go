package portstest

import (
	"context"
	"sync"

	"flow-router/internal/ports"
)

// MemKeyVault 内存版 KeyVault：进程内测试用，并发安全，初始为空。
type MemKeyVault struct {
	mu   sync.Mutex
	data map[string]string
}

// Get 读取明文；不存在返回 ports.ErrNoKeySecret。
func (v *MemKeyVault) Get(_ context.Context, keyID string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	secret, ok := v.data[keyID]
	if !ok {
		return "", ports.ErrNoKeySecret
	}
	return secret, nil
}

// Put 保存或覆盖明文。
func (v *MemKeyVault) Put(_ context.Context, keyID, secret string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.data == nil {
		v.data = make(map[string]string)
	}
	v.data[keyID] = secret
	return nil
}

// Delete 删除明文；不存在视为成功。
func (v *MemKeyVault) Delete(_ context.Context, keyID string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.data, keyID)
	return nil
}

var _ ports.KeyVault = (*MemKeyVault)(nil)
