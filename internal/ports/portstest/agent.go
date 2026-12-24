package portstest

import (
	"context"

	"flow-router/internal/ports"
)

// AgentTargetStub 是本地 Agent 同步端口的函数字段桩；默认值只描述内存中的
// 演示目标，不访问文件系统、Keychain 或真实用户目录。
type AgentTargetStub struct {
	InspectFunc func(context.Context, ports.AgentLocation) (ports.AgentTargetStatus, error)
	PlanFunc    func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error)
	ApplyFunc   func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error)
}

func defaultAgentPath(location ports.AgentLocation) string {
	switch location.Agent {
	case ports.AgentWorkbuddy:
		return "/demo/agent-home/.workbuddy/models.json"
	case ports.AgentCodex:
		return "/demo/agent-home/.codex/config.toml"
	case ports.AgentKimiCode:
		return "/demo/agent-home/.kimi-code/config.toml"
	case ports.AgentOpenCode:
		return "/demo/agent-home/.config/opencode/opencode.json"
	case ports.AgentMinimaxCode:
		return "/demo/agent-home/.minimax/config.yaml"
	case ports.AgentQoder:
		return "/demo/agent-home/.qoder/settings.json"
	case ports.AgentZCode:
		return "/demo/agent-home/.zcode/v2/provider_config.json"
	default:
		return "/demo/agent-home/.jushu/models.json"
	}
}

func (s *AgentTargetStub) Inspect(ctx context.Context, location ports.AgentLocation) (ports.AgentTargetStatus, error) {
	if s.InspectFunc != nil {
		return s.InspectFunc(ctx, location)
	}
	return ports.AgentTargetStatus{Path: defaultAgentPath(location)}, nil
}

func (s *AgentTargetStub) Plan(ctx context.Context, request ports.AgentSyncRequest) (ports.AgentPreview, error) {
	if s.PlanFunc != nil {
		return s.PlanFunc(ctx, request)
	}
	ids := make([]string, 0, len(request.Models))
	for _, model := range request.Models {
		ids = append(ids, model.ModelKey)
	}
	return ports.AgentPreview{Path: defaultAgentPath(request.Location), Revision: "demo-revision", Added: ids}, nil
}

func (s *AgentTargetStub) Apply(ctx context.Context, request ports.AgentSyncRequest, revision string, allowOverwrite bool) (ports.AgentSyncResult, error) {
	if s.ApplyFunc != nil {
		return s.ApplyFunc(ctx, request, revision, allowOverwrite)
	}
	return ports.AgentSyncResult{Path: defaultAgentPath(request.Location), Added: len(request.Models)}, nil
}

var _ ports.AgentTarget = (*AgentTargetStub)(nil)
