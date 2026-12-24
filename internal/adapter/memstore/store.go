// Package memstore 是 ports.TokenStore 的内存实现（演示构建用）：令牌对
// 保存在进程内存，应用退出即消失。生产构建应替换为 Keychain 等安全存储
// 适配器（docs/api-layer-plan.md §3）。
package memstore

import (
	"context"
	"sync"

	"flow-router/internal/ports"
)

// Store 内存令牌存储：零值即可用（初始无会话）。并发安全。
type Store struct {
	mu     sync.Mutex
	tokens ports.Tokens
	saved  bool
}

// 编译期契约。
var _ ports.TokenStore = (*Store)(nil)

// Load 读取令牌对；无会话返回 ports.ErrNoSession。
func (s *Store) Load(_ context.Context) (ports.Tokens, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.saved {
		return ports.Tokens{}, ports.ErrNoSession
	}
	return s.tokens, nil
}

// Save 保存/覆盖令牌对。
func (s *Store) Save(_ context.Context, tokens ports.Tokens) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = tokens
	s.saved = true
	return nil
}

// Clear 清空会话。
func (s *Store) Clear(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = ports.Tokens{}
	s.saved = false
	return nil
}
