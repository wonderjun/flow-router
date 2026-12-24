// Package billing 消耗账单页：原生日期范围、服务/来源筛选、安全分页与
// 用量/实扣口径的纯投影。
package billing

import (
	"time"

	"github.com/egoist/mygo/ui"

	domainbilling "flow-router/internal/domain/billing"
)

const (
	ServiceAll  = "全部服务"
	SourceAll   = "全部来源"
	LLMLabel    = "LLM"
	SearchLabel = "搜索"
	FetchLabel  = "网页"
	ImageLabel  = "图片生成"
	ClientLabel = "客户端"
	APILabel    = "API"
)

// Query 是已提交的过滤条件；日期为本地自然日 YYYY-MM-DD。
type Query struct {
	StartDate   string
	EndDate     string
	ServiceType string
	Source      string
}

// Data 是已提交查询的结果投影。
type Data struct {
	Query          Query
	Page           domainbilling.Page[domainbilling.UsageRecord]
	Summary        domainbilling.UsageSummary
	Scope          string
	ReadCount      int
	ClientFiltered bool
	RangeStart     time.Time // 所选起始日零点（含）
	RangeEnd       time.Time // 扫描开始固定的实际截止（不含）
}

// LoadData  additionally 保留完整筛选结果供本地翻页；视图只读取 Data。
type LoadData struct {
	Data
	Filtered      []domainbilling.UsageRecord
	FilteredReady bool
}

// Model 描述加载状态，不包含任何 IO 能力。
type Model struct {
	Data    Data
	Loading bool
	Ready   bool
	HasData bool
	Err     error
}

// State 是 App 持有的草稿与有状态控件身份。
type State struct {
	Start           time.Time
	End             time.Time
	Service         string
	Source          string
	ValidationError string
	Rows            ui.ListState
	Scroll          ui.ScrollState
}

// NewState 创建默认近 14 个本地自然日（含当天）的草稿。
func NewState(now time.Time) State {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return State{
		Start:   today.AddDate(0, 0, -13),
		End:     today,
		Service: ServiceAll,
		Source:  SourceAll,
	}
}

// Actions 是主线程动作回调。
type Actions struct {
	Submit func()
	Retry  func()
	Prev   func()
	Next   func()
}
