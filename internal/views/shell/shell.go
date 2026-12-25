// Package shell 是登录后的应用外壳：左侧导航（sidebar）+ 右侧路由出口。
// 导航项 ID 即路由路径（internal/app/routes.go 的常量），新选择推入路由；
// 侧边栏底部是账号菜单（头像首字 + 用户名 + 档位徽标），操作在弹层中选择。
//
// 本包只做投影：路由与状态的推进由传入的回调完成。
package shell

import (
	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/member"
	"flow-router/internal/views/kit"
)

// NavItem 侧边栏导航项（ID 即路由路径）。
type NavItem struct {
	// ID 路由路径，如 "/overview"。
	ID string
	// Icon 图标（nil = 不显示）。
	Icon *ui.SVG
	// Label 显示文案。
	Label string
}

// mainNav 主导航组（顺序即展示顺序；ID 与 app 层路由常量一致）。
var mainNav = []NavItem{
	{"/overview", kit.Dashboard, "总览"},
	{"/billing", kit.Receipt, "消耗账单"},
	{"/models", kit.Boxes, "模型"},
	{"/api-keys", kit.KeyRound, "API Key 管理"},
	{"/agent-sync", kit.ArrowsLeftRight, "Agent 同步"},
}

// settingsNav 系统管理组。
var settingsNav = []NavItem{
	{"/settings/profile", kit.User, "个人信息"},
	{"/settings/subscription", kit.CreditCard, "订阅管理"},
	{"/settings/about", kit.Info, "关于与更新"},
}

// Account 账号条展示数据（来自会话 profile）。
type Account struct {
	// Name 用户名（头像取其首字符）。
	Name string
	// TierLabel 档位徽标文案，如 "Pro"；空串省略徽标。
	TierLabel string
}

// OnNavigate 导航回调表（全部在主线程被调用）。
type OnNavigate struct {
	// Route 新导航项被选择时（path 为路由路径）。
	Route func(path string)
	// Profile 账号菜单选择个人信息。
	Profile func()
	// CheckUpdates 账号菜单选择检查更新。
	CheckUpdates func()
	// Logout 账号菜单选择退出登录。
	Logout func()
}

// Build 构建外壳：同一个 220px 侧栏（导航 + 底部账号区）+ 右侧内容区。
// 右侧只放调用方提供的 banner 与路由出口，保持本包与路由解耦。
func Build(c *ui.Context, selected *string, account Account, on OnNavigate, outlet func()) {
	ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
		buildSidebar(c, selected, account, on)
		content := ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).FillHeight().Padding(28).Gap(16).
			Role(ui.RoleMain).Label("页面内容")
		content.Children(outlet)
	})
}

// buildSidebar 左侧 220px 栏：可增长导航 + 不收缩的底部账号菜单。
func buildSidebar(c *ui.Context, selected *string, account Account, on OnNavigate) {
	t := c.Theme()
	ui.Column(c).Width(220).FillHeight().Shrink(0).Background(t.Surface).
		BorderEndWidth(1).BorderColor(t.Border).Role(ui.RoleNavigation).Label("主导航").Children(func() {
		sb := ui.Sidebar(c, selected, func() {
			ui.SidebarSection(c, "控制台", nil, func() {
				ui.SidebarItem(c, mainNav[0].ID, mainNav[0].Icon, mainNav[0].Label)
				ui.SidebarItem(c, mainNav[1].ID, mainNav[1].Icon, mainNav[1].Label)
				ui.SidebarItem(c, mainNav[2].ID, mainNav[2].Icon, mainNav[2].Label)
				ui.SidebarItem(c, mainNav[3].ID, mainNav[3].Icon, mainNav[3].Label)
				ui.SidebarItem(c, mainNav[4].ID, mainNav[4].Icon, mainNav[4].Label)
			})
			ui.SidebarSection(c, "系统管理", nil, func() {
				ui.SidebarItem(c, settingsNav[0].ID, settingsNav[0].Icon, settingsNav[0].Label)
				ui.SidebarItem(c, settingsNav[1].ID, settingsNav[1].Icon, settingsNav[1].Label)
				ui.SidebarItem(c, settingsNav[2].ID, settingsNav[2].Icon, settingsNav[2].Label)
			})
		}).FillWidth().Grow(1)
		sb.OnChange(func() {
			if on.Route != nil && *selected != "" {
				on.Route(*selected)
			}
		})

		// 底部与导航同栏同宽：头像、名字和档位组成账号菜单按钮。
		ui.Column(c).Shrink(0).Padding(10).Gap(6).
			BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Children(func() {
			accountButton := ui.ButtonBase(c).FillWidth().AlignItems(ui.Center).Gap(8).Padding(6).Radius(6).
				Label("账号菜单")
			accountButton.Children(func() {
				ui.Avatar(c, account.Name, nil)
				ui.Column(c).Grow(1).Gap(1).AlignItems(ui.Start).Children(func() {
					ui.Text(c, account.Name).FontSize(13).SingleLine()
					if account.TierLabel != "" {
						kit.Badge(c, account.TierLabel, kit.ToneInfo)
					}
				})
			})
			accountButton.PopoverMenuButton(func(m *ui.Menu) {
				if m.Item("个人信息").Chosen() && on.Profile != nil {
					on.Profile()
				}
				if m.Item("检查更新…").Chosen() && on.CheckUpdates != nil {
					on.CheckUpdates()
				}
				if m.Item("退出登录").Danger().Chosen() && on.Logout != nil {
					on.Logout()
				}
			})
		})
	})
}

// ProfileToAccount 把用户档案折算成账号条数据（档位文案来自订阅）。
func ProfileToAccount(p member.Profile) Account {
	tier := ""
	if p.Subscription != nil && p.Subscription.PlanName != "" {
		tier = p.Subscription.PlanName
	}
	return Account{Name: p.UserName, TierLabel: tier}
}
