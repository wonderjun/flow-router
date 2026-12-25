// Package models 是模型目录页的纯视图投影：可搜索、按分组筛选的模型卡片
// 网格，展示厂商、能力徽标、规格与公开分组费率。目录 IO 与剪贴板写入只由
// app 层经 Actions 回调执行。
package models

import (
	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/catalog"
	"flow-router/internal/views/kit"
)

// Model 是页面的只读投影，不含 IO 能力。
type Model struct {
	Models  []catalog.Model
	Loading bool
	Ready   bool
	HasData bool
	Err     error
}

// State 由 App 持有并在登出/会话失效时整体重置。
type State struct {
	Scroll ui.ScrollState
	// Query 搜索关键字（按 ModelName / ModelKey 不区分大小写过滤）。
	Query string
	// GroupExcluded 取消勾选的分组集合；默认全选，全不选视为全选。
	GroupExcluded map[string]bool
	// Toast 复制反馈等一次性轻提示（Toast，不再用 Alert 常驻）。
	Toast kit.ToastState
}

// Actions 是主线程动作回调。复制文本由 app 层经 System 端口异步执行。
type Actions struct {
	Refresh func()
	Retry   func()
	OnCopy  func(text string)
}
