package portstest

import (
	"context"
	"sync"

	"flow-router/internal/ports"
)

// DispatcherStub 队列版 Dispatcher：Update 不立即执行而是入队，
// 测试借此观察「加载中」状态并手动放行回调。
type DispatcherStub struct {
	mu    sync.Mutex
	queue []func()
}

// Update 把回调追加到队列（实现 ports.Dispatcher）。
func (d *DispatcherStub) Update(fn func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queue = append(d.queue, fn)
}

// Pending 返回尚未执行的回调数量。
func (d *DispatcherStub) Pending() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.queue)
}

// RunOne 执行最早入队的一个回调；队列空时返回 false。
func (d *DispatcherStub) RunOne() bool {
	d.mu.Lock()
	if len(d.queue) == 0 {
		d.mu.Unlock()
		return false
	}
	fn := d.queue[0]
	d.queue = d.queue[1:]
	d.mu.Unlock()
	fn()
	return true
}

// RunAll 依序执行全部回调，返回执行数量。
func (d *DispatcherStub) RunAll() int {
	n := 0
	for d.RunOne() {
		n++
	}
	return n
}

// MemTokenStore 内存版 TokenStore：进程内测试用，初始无会话。
type MemTokenStore struct {
	mu     sync.Mutex
	tokens ports.Tokens
	saved  int
}

// Load 读取令牌对；无会话返回 ports.ErrNoSession。
func (s *MemTokenStore) Load(_ context.Context) (ports.Tokens, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saved == 0 {
		return ports.Tokens{}, ports.ErrNoSession
	}
	return s.tokens, nil
}

// Save 保存令牌对。
func (s *MemTokenStore) Save(_ context.Context, tokens ports.Tokens) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = tokens
	s.saved++
	return nil
}

// Clear 清空会话。
func (s *MemTokenStore) Clear(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = ports.Tokens{}
	s.saved = 0
	return nil
}

// SaveCount 返回累计保存次数（供断言刷新轮换落盘）。
func (s *MemTokenStore) SaveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saved
}

// 编译期契约。
var (
	_ ports.Dispatcher = (*DispatcherStub)(nil)
	_ ports.TokenStore = (*MemTokenStore)(nil)
)
