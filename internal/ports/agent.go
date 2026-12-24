package ports

import (
	"context"
	"errors"

	"flow-router/internal/domain/catalog"
)

// AgentKind 标识本应用支持全局配置同步的 Agent。
type AgentKind string

const (
	AgentJushu       AgentKind = "jushu"
	AgentWorkbuddy   AgentKind = "workbuddy"
	AgentCodex       AgentKind = "codex"
	AgentKimiCode    AgentKind = "kimi-code"
	AgentOpenCode    AgentKind = "opencode"
	AgentMinimaxCode AgentKind = "minimax-code"
	AgentQoder       AgentKind = "qoder"
	AgentZCode       AgentKind = "zcode"
)

// AgentOrder 是目标 Agent 的固定顺序：界面复选框顺序即 Apply 顺序，下标即 targets 键。
var AgentOrder = []AgentKind{AgentJushu, AgentWorkbuddy, AgentCodex, AgentKimiCode, AgentOpenCode, AgentMinimaxCode, AgentQoder, AgentZCode}

// AgentLocation 定位某个用户当前选中的全局 Agent 配置目标。
// UserID 绑定会话用户，Agent 决定目标配置文件（codex 以 config.toml 为主目标）。
type AgentLocation struct {
	UserID string
	Agent  AgentKind
}

// AgentTargetStatus 是 Agent 配置目标的存在状态。
type AgentTargetStatus struct {
	Path   string
	Exists bool
}

// AgentSyncRequest 描述一次模型选择；KeyID 绑定预览与本次选择。
// APIKey 明文由调用方从本机 KeyVault 读取后提供；适配器只把它写入目标 Agent
// 配置（及旧配置备份），不得回读网关推导明文，也不得写入日志、所有权状态或
// 目标配置/备份之外的持久存储。
type AgentSyncRequest struct {
	Location AgentLocation
	KeyID    string
	APIKey   string
	Models   []catalog.Model
}

// AgentPreview 是可复核的纯数据预览：差异摘要 + 本次将写入文件的原文。
// 明文只允许出现在 Files[].Content（含 apiKey 明文），不得进入
// Added/Updated/Removed/Conflicts 等摘要字段、其他状态或日志。
// Conflicts 列出会被替换但当前不由本应用托管的配置单元（模型 ID、jushu flow
// provider、codex 根 model/model_provider、flow provider 表或 OPENAI_API_KEY），
// 必须显式确认覆盖。
type AgentPreview struct {
	Path                   string
	Revision               string
	Added, Updated         []string
	Removed, Conflicts     []string
	AvailableModelsChanged bool
	Files                  []AgentPreviewFile
}

// AgentPreviewFile 是本次将写入文件的原文渲染（与 Apply 写入内容逐字节一致，含 apiKey 明文），仅供本机弹窗复核。
type AgentPreviewFile struct {
	Path     string // 目标文件绝对路径
	Language string // "json" / "toml"，其他为空
	Content  string // 将写入的文件原文（含 apiKey 明文）
}

// AgentSyncResult 是已提交结果；BackupPath 仅在旧配置存在时非空。
type AgentSyncResult struct {
	Path       string
	BackupPath string
	Added      int
	Updated    int
	Removed    int
}

// ErrAgentConfigChanged 表示配置、所有权状态或请求已变化，预览不可再提交。
var ErrAgentConfigChanged = errors.New("Agent 配置或选择已变化，请重新预览")

// AgentTarget 是本地 Agent 配置同步端口。
// Inspect/Plan 只读；只有 Apply 可以写文件。实现必须尊重 ctx，并在 Apply
// 重读校验 revision。冲突覆盖必须由调用方显式传入 allowOverwrite。
type AgentTarget interface {
	Inspect(ctx context.Context, location AgentLocation) (AgentTargetStatus, error)
	Plan(ctx context.Context, request AgentSyncRequest) (AgentPreview, error)
	Apply(ctx context.Context, request AgentSyncRequest, revision string, allowOverwrite bool) (AgentSyncResult, error)
}
