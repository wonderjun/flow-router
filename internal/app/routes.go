package app

// Routes 页面路由路径常量；侧边栏导航项的 ID 即这些路径
// （internal/views/shell 的 mainNav/settingsNav 与此一一对应）。
const (
	// RouteOverview 总览。
	RouteOverview = "/overview"
	// RouteBilling 消耗账单。
	RouteBilling = "/billing"
	// RouteModels 模型页。
	RouteModels = "/models"
	// RouteAPIKeys API Key 管理。
	RouteAPIKeys = "/api-keys"
	// RouteAgentSync Agent 同步。
	RouteAgentSync = "/agent-sync"
	// RouteProfile 个人信息（系统管理组）。
	RouteProfile = "/settings/profile"
	// RouteSubscription 订阅管理（系统管理组）。
	RouteSubscription = "/settings/subscription"
	// RouteAbout 关于与更新（系统管理组）。
	RouteAbout = "/settings/about"
)
