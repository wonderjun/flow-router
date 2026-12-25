// Package billing 是计费域：档位/积分包目录、余额、用量记录的领域模型，
// 以及订阅方案卡视图模型、用量格式化与展示级聚合等纯业务规则。
//
// 积分与金额以十进制字符串到达（与网关 decimal 序列化一致），本包保持
// 字符串存储；仅在展示计算（百分比、求和）处解析为 float64，不引入
// 任何 decimal 库。订阅/权益类型复用 member 包（billing → member 单向）。
package billing

import (
	"time"

	"flow-router/internal/domain/member"
)

// PlanEntitlement 档位条目中的 entitlement 矩阵（不含用户态字段）。
type PlanEntitlement struct {
	// Features 功能开关，未声明键按 false。
	Features map[string]bool `json:"features"`
	// Limits 配额上限（-1 表示不限），未声明键按 0。
	Limits map[string]int64 `json:"limits"`
}

// Plan 会员档位条目（镜像 gateway PlanItem，mem_plan 表投影）。
type Plan struct {
	PlanID          string          `json:"planId"`
	PlanCode        string          `json:"planCode"`
	PlanName        string          `json:"planName"`
	PriceCents      int64           `json:"priceCents"`      // 每订阅周期价格（分）
	FeeCents        int64           `json:"feeCents"`        // 支付手续费（分），0 = 不加收
	CreditsPerCycle string          `json:"creditsPerCycle"` // 每周期到账积分（十进制字符串）
	Description     string          `json:"description"`     // 适用场景描述
	Features        []string        `json:"features"`        // 展示文案清单
	Entitlement     PlanEntitlement `json:"entitlement"`     // 档位权益矩阵
	Recommended     bool            `json:"recommended"`     // 是否推荐档位
	Status          string          `json:"status"`          // active / disabled
	SortOrder       int             `json:"sortOrder"`
}

// Pack 增购积分包条目（镜像 gateway PackItem）。
type Pack struct {
	PackID     string `json:"packId"`
	PackName   string `json:"packName"`
	Credits    string `json:"credits"`    // 积分数量（十进制字符串）
	PriceCents int64  `json:"priceCents"` // 价格（分）
	FeeCents   int64  `json:"feeCents"`   // 支付手续费（分），0 = 不加收
	Kind       string `json:"kind"`       // pack / recharge；缺省视为 pack
	Status     string `json:"status"`
	SortOrder  int    `json:"sortOrder"`
}

// Grant 余额页中的积分批次明细（镜像 gateway GrantBrief）。
type Grant struct {
	GrantID          string     `json:"grantId"`
	SourceType       string     `json:"sourceType"`
	CreditsGranted   string     `json:"creditsGranted"`
	CreditsRemaining string     `json:"creditsRemaining"`
	GrantedAt        time.Time  `json:"grantedAt"`
	ExpireAt         *time.Time `json:"expireAt"` // nil 表示永不过期
}

// Balance 余额查询响应（镜像 gateway BalanceResponse）。
type Balance struct {
	// Balance 可用积分余额（十进制字符串，含透支负值）。
	Balance string `json:"balance"`
	// Subscription 当前订阅，nil 表示无。
	Subscription *member.Subscription `json:"subscription"`
	// Entitlement 当前用户档位权益矩阵。
	Entitlement member.Entitlement `json:"entitlement"`
	// Grants 有效批次明细。
	Grants []Grant `json:"grants"`
}

// CreditSummary 积分轻量汇总（镜像 gateway CreditSummaryResponse）。
// TotalCredits/UsedCredits 为当前订阅周期口径（无有效订阅时均为 0）；
// LifetimeGrantedCredits 为全状态累计发放统计，不参与周期进度。
type CreditSummary struct {
	Balance                string `json:"balance"`
	TotalCredits           string `json:"totalCredits"`
	UsedCredits            string `json:"usedCredits"`
	LifetimeGrantedCredits string `json:"lifetimeGrantedCredits"`
}

// 用量记录状态/结算常量（与 gateway relay 用量行常量一致）。
const (
	UsageStatusSuccess = "success"
	UsageStatusFailed  = "failed"

	SettlementSettled      = "settled"       // 已按真实用量结算
	SettlementDeductFailed = "deduct_failed" // 账本扣减失败（用户未实扣）
	SettlementNoUsage      = "no_usage"      // 无计费证据
)

// 消费来源常量。
const (
	SourceFlowClient = "flow_client" // Flow 客户端（JWT 鉴权）
	SourceAPIKey     = "api_key"     // 独立 API Key 鉴权
)

// UsageRecord 用量记录条目（镜像 gateway UsageItem，用户安全投影）。
type UsageRecord struct {
	RequestID         string    `json:"requestId"`
	ModelID           string    `json:"modelId"`
	ModelName         string    `json:"modelName"`
	ModelKey          string    `json:"modelKey"`
	RequestAt         time.Time `json:"requestAt"`
	LatencyMs         int64     `json:"latencyMs"`
	Status            string    `json:"status"`
	Stream            bool      `json:"stream"`
	InputTokens       int64     `json:"inputTokens"`
	OutputTokens      int64     `json:"outputTokens"`
	CacheReadTokens   int64     `json:"cacheReadTokens"`
	CacheWriteTokens  int64     `json:"cacheWriteTokens"`
	CreditsTotal      string    `json:"creditsTotal"`
	BilledCredits     string    `json:"billedCredits"`     // 账本实扣积分
	PlatformGroupID   string    `json:"platformGroupId"`   // 终态尝试的我方组
	PlatformGroupName string    `json:"platformGroupName"` // 组显示名（空=未关联）
	Source            string    `json:"source"`            // flow_client / api_key
	ApiKeyID          string    `json:"apiKeyId"`          // 仅 api_key 来源时有值
	ServiceType       string    `json:"serviceType"`       // llm / web_search / web_fetch / image_gen
	ServiceTypeLabel  string    `json:"serviceTypeLabel"`  // 网关下发的中文标签
	UpstreamCredits   int64     `json:"upstreamCredits"`   // 上游 credits 消耗
	SettlementStatus  string    `json:"settlementStatus"`  // settled / deduct_failed / no_usage
}

// UsageQuery 用量分页查询（镜像 gateway UsageListRequest）。
// StartTime/EndTime 为 RFC3339 文本，可选；start 含端点、end 不含（半开区间）。
// 格式非法或 start ≥ end 由网关拒绝（业务错误），不做静默放大查询范围。
// 网关单页上限 100（pageSize 缺省 20、超出钳到 100，响应回显生效值）；
// 需要全量的调用方（如总览聚合）必须自行翻页。
type UsageQuery struct {
	CurrentPage int
	PageSize    int
	StartTime   string
	EndTime     string
}

// Page 领域分页信封；不是线上类型。HTTP 层须从网关分页信封（data 数组 +
// total/currentPage/pageSize）手工装配，CurrentPage/PageSize 回显网关
// 生效值（如用量页被钳到 100 后的值）。
type Page[T any] struct {
	Items       []T
	Total       int
	CurrentPage int
	PageSize    int
}

// 服务类型常量（与 gateway 用量 service_type 一致）。
const (
	ServiceTypeLLM       = "llm"
	ServiceTypeWebSearch = "web_search"
	ServiceTypeWebFetch  = "web_fetch"
	ServiceTypeImageGen  = "image_gen"
)
