package fake

import (
	"context"

	"flow-router/internal/domain/catalog"
)

// 组显示名。
var groupNames = map[string]string{
	groupA: "优选线路",
	groupB: "稳定线路",
	groupC: "经济线路",
}

// seedModels 12 个模型 × 3 个分组（grp-c 仅经济模型；2 个只提供
// 非chat_completions 协议，供目录过滤逻辑演示）。
func seedModels() []catalog.Model {
	flatA := catalog.Group{
		PlatformGroupID: groupA, GroupCode: "pool-a", GroupName: groupNames[groupA],
		BillingMode: "flat", Tiers: []catalog.Tier{{
			CreditInput: "1.2", CreditOutput: "4.8", CreditCacheRead: "0.12", CreditCacheWrite: "1.2",
		}},
	}
	tieredB := catalog.Group{
		PlatformGroupID: groupB, GroupCode: "pool-b", GroupName: groupNames[groupB],
		BillingMode: "context_tier", Tiers: []catalog.Tier{
			{MaxContextTokens: i64Ptr(32000), CreditInput: "1.0", CreditOutput: "4.0", CreditCacheRead: "0.1", CreditCacheWrite: "1.0"},
			{MinContextTokens: 32000, CreditInput: "2.0", CreditOutput: "8.0", CreditCacheRead: "0.2", CreditCacheWrite: "2.0"},
		},
	}
	flatC := catalog.Group{
		PlatformGroupID: groupC, GroupCode: "pool-c", GroupName: groupNames[groupC],
		BillingMode: "flat", Tiers: []catalog.Tier{{
			CreditInput: "0.8", CreditOutput: "3.2", CreditCacheRead: "0.08", CreditCacheWrite: "0.8",
		}},
	}
	std := []catalog.Protocol{{ProtocolType: catalog.ProtocolOpenAI, ApiFormat: catalog.ApiFormatChatCompletions}}
	stdAnthropic := []catalog.Protocol{
		{ProtocolType: catalog.ProtocolOpenAI, ApiFormat: catalog.ApiFormatChatCompletions},
		{ProtocolType: catalog.ProtocolAnthropic, ApiFormat: catalog.ApiFormatMessages},
	}
	responsesOnly := []catalog.Protocol{{ProtocolType: catalog.ProtocolOpenAI, ApiFormat: catalog.ApiFormatResponses}}

	ab := []catalog.Group{cloneGroup(flatA), cloneGroup(tieredB)}
	abc := []catalog.Group{cloneGroup(flatA), cloneGroup(tieredB), cloneGroup(flatC)}
	c := []catalog.Group{cloneGroup(flatC)}
	b := []catalog.Group{cloneGroup(tieredB)}

	return []catalog.Model{
		{ModelKey: "flow-gpt-4o", ModelName: "GPT-4o", SupportsVision: true, SupportsToolCall: true,
			ContextWindow: 128000, MaxOutputTokens: 16384, Protocols: std, Groups: abc},
		{ModelKey: "flow-gpt-4o-mini", ModelName: "GPT-4o mini", SupportsVision: true, SupportsToolCall: true,
			ContextWindow: 128000, MaxOutputTokens: 16384, Protocols: std, Groups: abc},
		{ModelKey: "flow-claude-sonnet", ModelName: "Claude Sonnet", SupportsReasoning: true, SupportsVision: true, SupportsToolCall: true,
			ContextWindow: 200000, MaxOutputTokens: 64000, Protocols: stdAnthropic, Groups: ab},
		{ModelKey: "flow-claude-haiku", ModelName: "Claude Haiku", SupportsToolCall: true,
			ContextWindow: 200000, MaxOutputTokens: 32000, Protocols: stdAnthropic, Groups: ab},
		{ModelKey: "flow-deepseek-v3", ModelName: "DeepSeek V3", SupportsToolCall: true,
			ContextWindow: 64000, MaxOutputTokens: 8192, Protocols: std, Groups: ab},
		{ModelKey: "flow-deepseek-r1", ModelName: "DeepSeek R1", SupportsReasoning: true,
			ContextWindow: 64000, MaxOutputTokens: 8192, Protocols: std, Groups: b},
		{ModelKey: "flow-qwen-max", ModelName: "Qwen Max", SupportsVision: true, SupportsToolCall: true,
			ContextWindow: 32000, MaxOutputTokens: 8192, Protocols: std, Groups: c},
		{ModelKey: "flow-qwen-plus", ModelName: "Qwen Plus", SupportsToolCall: true,
			ContextWindow: 128000, MaxOutputTokens: 8192, Protocols: std, Groups: c},
		{ModelKey: "flow-gemini-flash", ModelName: "Gemini Flash", SupportsVision: true, SupportsToolCall: true,
			ContextWindow: 1000000, MaxOutputTokens: 8192, Protocols: std, Groups: ab},
		{ModelKey: "flow-o1-pro", ModelName: "o1-pro", SupportsReasoning: true,
			ContextWindow: 128000, MaxOutputTokens: 32768, Protocols: responsesOnly, Groups: b},
		{ModelKey: "flow-embed-3", ModelName: "Embedding v3",
			ContextWindow: 8192, MaxOutputTokens: 0, Protocols: responsesOnly, Groups: b},
		{ModelKey: "flow-claude-opus", ModelName: "Claude Opus", SupportsReasoning: true, SupportsVision: true, SupportsToolCall: true,
			ContextWindow: 200000, MaxOutputTokens: 32000, Protocols: stdAnthropic, Groups: ab},
	}
}

// cloneGroup 复制分组（含 tiers），避免模型间共享底层数组。
func cloneGroup(g catalog.Group) catalog.Group {
	out := g
	out.Tiers = append([]catalog.Tier(nil), g.Tiers...)
	return out
}

func i64Ptr(v int64) *int64 { return &v }

// Models 返回会员模型目录（需登录；JWT 自定义格式 /v1/models）。
func (g *Gateway) Models(ctx context.Context) ([]catalog.Model, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, err := g.userLocked(ctx); err != nil {
		return nil, err
	}
	return cloneModels(g.models), nil
}

// cloneModels 深拷贝目录（分组与协议切片不共享底层数组）。
func cloneModels(models []catalog.Model) []catalog.Model {
	out := make([]catalog.Model, 0, len(models))
	for _, m := range models {
		m.Protocols = append([]catalog.Protocol(nil), m.Protocols...)
		m.Groups = append([]catalog.Group(nil), m.Groups...)
		for i := range m.Groups {
			m.Groups[i].Tiers = append([]catalog.Tier(nil), m.Groups[i].Tiers...)
		}
		out = append(out, m)
	}
	return out
}
