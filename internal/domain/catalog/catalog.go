// Package catalog 是模型目录域：会员模型目录的分组扁平化、协议过滤与
// 按 API Key 授权过滤等纯业务规则。
//
// 类型镜像 flow-gateway GET /v1/models 的 JWT 自定义格式响应
// （MemberModelItem / CatalogGroup / MemberModelProtocol）。
package catalog

import (
	"maps"
	"slices"
)

// 协议常量（与 gateway relay 线协议常量一致）。
const (
	ProtocolOpenAI    = "openai"
	ProtocolAnthropic = "anthropic"
)

// 协议格式常量（与 gateway relay api_format 常量一致）。
const (
	ApiFormatChatCompletions = "chat_completions"
	ApiFormatResponses       = "responses"
	ApiFormatMessages        = "messages"
)

// Protocol 模型支持的协议格式。
type Protocol struct {
	ProtocolType string `json:"protocolType"` // openai / anthropic
	ApiFormat    string `json:"apiFormat"`    // chat_completions / responses / messages
}

// Tier 目录公开费率档位（积分/1M tokens，半开区间，四方向）。
// MaxContextTokens nil 表示无上限区间；credit* 为十进制字符串。
type Tier struct {
	MinContextTokens int64  `json:"minContextTokens"`
	MaxContextTokens *int64 `json:"maxContextTokens"`
	CreditInput      string `json:"creditInput"`
	CreditOutput     string `json:"creditOutput"`
	CreditCacheRead  string `json:"creditCacheRead"`
	CreditCacheWrite string `json:"creditCacheWrite"`
}

// Group 目录中的分组条目（公开费率）。
type Group struct {
	PlatformGroupID string `json:"platformGroupId"`
	GroupCode       string `json:"groupCode"`
	GroupName       string `json:"groupName"`
	BillingMode     string `json:"billingMode"` // flat / context_tier
	Tiers           []Tier `json:"tiers"`
}

// Model 会员目录中的模型条目（GET /v1/models）。
// 只含模型能力、可用协议与公开分组费率；渠道/池/成本等供应侧身份不出现。
type Model struct {
	ModelKey          string         `json:"modelKey"`
	ModelName         string         `json:"modelName"`
	SupportsReasoning bool           `json:"supportsReasoning"`
	SupportsVision    bool           `json:"supportsVision"`
	SupportsToolCall  bool           `json:"supportsToolCall"`
	ReasoningConfig   map[string]any `json:"reasoningConfig,omitempty"`
	ContextWindow     int            `json:"contextWindow"`
	MaxOutputTokens   int            `json:"maxOutputTokens"`
	Protocols         []Protocol     `json:"protocols"`
	Groups            []Group        `json:"groups"`
}

// FlattenGroups 扁平化模型目录的分组：按 platformGroupId 去重，
// 保持首次出现顺序。
func FlattenGroups(models []Model) []Group {
	seen := make(map[string]bool)
	groups := make([]Group, 0, 8)
	for _, m := range models {
		for _, g := range m.Groups {
			if seen[g.PlatformGroupID] {
				continue
			}
			seen[g.PlatformGroupID] = true
			groups = append(groups, g)
		}
	}
	return groups
}

// FilterChatCompletions 过滤出至少提供一个 chat_completions 协议的模型
// （保持原顺序，模型原样保留）。
func FilterChatCompletions(models []Model) []Model {
	out := make([]Model, 0, len(models))
	for _, m := range models {
		for _, p := range m.Protocols {
			if p.ApiFormat == ApiFormatChatCompletions {
				out = append(out, m)
				break
			}
		}
	}
	return out
}

// UsableByGroups 过滤出对持有给定分组授权的 API Key 可用的模型：
// 模型至少有一个分组，其 platformGroupId 在授权集合内。
// 空授权集合（如已撤销全部授权的 Key）不可用任何模型。
func UsableByGroups(models []Model, authorizedGroupIDs []string) []Model {
	auth := make(map[string]bool, len(authorizedGroupIDs))
	for _, id := range authorizedGroupIDs {
		auth[id] = true
	}
	out := make([]Model, 0, len(models))
	for _, m := range models {
		for _, g := range m.Groups {
			if auth[g.PlatformGroupID] {
				out = append(out, m)
				break
			}
		}
	}
	return out
}

// SyncableModels 返回可用于 Agent 同步的模型：支持 OpenAI Chat Completions、
// ModelKey 非空且在 chat 目录中唯一、至少属于 groupIDs 之一；结果逐条深拷贝。
func SyncableModels(models []Model, groupIDs []string) []Model {
	chat := FilterChatCompletions(models)
	counts := make(map[string]int)
	for _, m := range chat {
		if m.ModelKey != "" && supportsOpenAIChat(m) {
			counts[m.ModelKey]++
		}
	}
	out := slices.DeleteFunc(UsableByGroups(chat, groupIDs), func(m Model) bool {
		return m.ModelKey == "" || counts[m.ModelKey] != 1 || !supportsOpenAIChat(m)
	})
	for i := range out {
		out[i] = cloneSyncModel(out[i])
	}
	return out
}

func supportsOpenAIChat(model Model) bool {
	return slices.ContainsFunc(model.Protocols, func(p Protocol) bool {
		return p.ProtocolType == ProtocolOpenAI && p.ApiFormat == ApiFormatChatCompletions
	})
}

func cloneSyncModel(m Model) Model {
	m.Protocols = slices.Clone(m.Protocols)
	m.Groups = slices.Clone(m.Groups)
	for i := range m.Groups {
		m.Groups[i].Tiers = slices.Clone(m.Groups[i].Tiers)
	}
	m.ReasoningConfig = maps.Clone(m.ReasoningConfig)
	return m
}
