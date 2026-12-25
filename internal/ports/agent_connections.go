package ports

import (
	"context"
	"time"
)

// AgentConnection 一个已打开开关的 Agent 记录（不含密钥明文）。
type AgentConnection struct {
	Agent      AgentKind
	KeyID      string
	ModelIDs   []string
	Path       string // 最近一次写入路径
	BackupPath string // 最近一次备份路径（可空）
	UpdatedAt  time.Time
}

// AgentConnections 开关状态持久化端口；实现在用户目录 .flow-router/agent-sync.json。
type AgentConnections interface {
	Load(ctx context.Context) ([]AgentConnection, error)
	Save(ctx context.Context, conn AgentConnection) error
	Remove(ctx context.Context, agent AgentKind) error
}
