package portstest

import (
	"context"
	"sync"

	"flow-router/internal/ports"
)

// AgentConnectionsStub 是开关状态持久化端口的内存桩；函数字段可替换默认行为，
// 默认实现进程内内存保存，不访问文件系统。
type AgentConnectionsStub struct {
	LoadFunc   func(context.Context) ([]ports.AgentConnection, error)
	SaveFunc   func(context.Context, ports.AgentConnection) error
	RemoveFunc func(context.Context, ports.AgentKind) error

	mu    sync.Mutex
	conns map[ports.AgentKind]ports.AgentConnection
	// 调用计数（测试断言持久化发生次数）。
	Saves   int
	Removes int
}

var _ ports.AgentConnections = (*AgentConnectionsStub)(nil)

func (s *AgentConnectionsStub) Load(ctx context.Context) ([]ports.AgentConnection, error) {
	if s.LoadFunc != nil {
		return s.LoadFunc(ctx)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ports.AgentConnection, 0, len(s.conns))
	for _, conn := range s.conns {
		out = append(out, conn)
	}
	return out, nil
}

func (s *AgentConnectionsStub) Save(ctx context.Context, conn ports.AgentConnection) error {
	if s.SaveFunc != nil {
		return s.SaveFunc(ctx, conn)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conns == nil {
		s.conns = make(map[ports.AgentKind]ports.AgentConnection)
	}
	s.conns[conn.Agent] = conn
	s.Saves++
	return nil
}

func (s *AgentConnectionsStub) Remove(ctx context.Context, agent ports.AgentKind) error {
	if s.RemoveFunc != nil {
		return s.RemoveFunc(ctx, agent)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.conns, agent)
	s.Removes++
	return nil
}
