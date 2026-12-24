// Package overview 总览页：会员、当前周期额度、近 14 个本地自然日实扣、
// 最近请求与有效积分批次的纯投影。
package overview

import (
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
)

// Data 是 app 编排完成后交给视图的只读快照。
type Data struct {
	Balance      string
	Credits      billing.CreditSummary
	Entitlement  member.Entitlement
	Subscription *member.Subscription
	Days         []billing.DayCredits
	Recent       []billing.UsageRecord
	Grants       []billing.Grant
	WindowStart  time.Time
	WindowEnd    time.Time
	UsageEnd     time.Time // 扫描开始固定的实际查询截止（不含）
}

// Model 描述加载状态；视图不持有 Loader，也不发起 IO。
type Model struct {
	Data    Data
	Loading bool
	Ready   bool
	HasData bool
	Err     error
}

// Actions 是主线程动作回调。
type Actions struct {
	Retry            func()
	Refresh          func()
	OpenBilling      func()
	OpenAPIKeys      func()
	OpenSubscription func()
}

// State 保存有状态控件的持久身份，由 App 持有并在登出时清零。
type State struct {
	Recent ui.ListState
	Grants ui.ListState
	Scroll ui.ScrollState
}
