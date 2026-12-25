package models

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
	"flow-router/internal/views/kit"
)

// Build 构建模型目录页：页头、路由说明条、搜索与分组筛选、可滚动卡片网格。
func Build(c *ui.Context, model Model, state *State, actions Actions) {
	ui.Scroll(c.Key("models-page-scroll")).Fill().MinWidth(0).TrackScroll(&state.Scroll).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(16).Children(func() {
			kit.PageHeader(c, "模型", "", func() {
				kit.RefreshButton(c, "刷新", model.Loading, actions.Refresh)
			})
			buildGuide(c)
			kit.ConsumeToast(c, "models-toast", &state.Toast)
			if model.HasData {
				buildToolbar(c, model, state)
			}
			buildResults(c, model, state, actions)
		})
	})
}

// buildGuide 说明条：多分组授权下的消耗路由规则。
func buildGuide(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Padding(10, 12).Radius(8).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Icon(c, kit.Info).FontSize(14).TextColor(t.TextMuted)
		ui.Text(c, "API Key 授权多个分组时，请求优先走最低消耗分组，失败自动切换到下一分组。").FontSize(12).Grow(1).MinWidth(0)
	})
}

// buildToolbar 工具行：搜索框 + 分组多选 chips。chips 默认全选；点击切换
// 写回 GroupExcluded（派生布尔在 OnClick 里落回持久状态，与 Checkbox 同范式）。
func buildToolbar(c *ui.Context, model Model, state *State) {
	groups := catalog.FlattenGroups(model.Models)
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(10).Children(func() {
		ui.SearchField(c, &state.Query).Label("搜索模型").Placeholder("搜索模型名称或 Model Key").Width(240)
		for _, group := range groups {
			id := group.PlatformGroupID
			if state.GroupExcluded == nil {
				state.GroupExcluded = make(map[string]bool)
			}
			on := !state.GroupExcluded[id]
			ui.Toggle(c, &on, groupLabel(group)).Label("筛选分组 " + groupLabel(group)).OnClick(func() {
				if on {
					delete(state.GroupExcluded, id)
					return
				}
				state.GroupExcluded[id] = true
				// 全不选视为全选：把最后一个分组也取消时恢复全部选中，
				// 让 chips 的显示与实际筛选结果保持一致。
				if len(selectedGroups(model.Models, state.GroupExcluded)) == len(groups) && len(groups) > 0 {
					clear(state.GroupExcluded)
				}
			})
		}
	})
	if filtered := len(selectedGroups(model.Models, state.GroupExcluded)) < len(groups); filtered {
		kit.Note(c, "「最低」徽标按完整目录中该模型的最低消耗分组标记，不随筛选变化。")
	}
}

func groupLabel(group catalog.Group) string {
	if group.GroupName != "" {
		return group.GroupName
	}
	if group.GroupCode != "" {
		return group.GroupCode
	}
	return group.PlatformGroupID
}

func buildResults(c *ui.Context, model Model, state *State, actions Actions) {
	switch {
	case model.Err != nil && !model.HasData:
		kit.Card(c, func() { kit.ErrorState(c, "模型目录加载失败："+ports.ErrorMessage(model.Err), actions.Retry) })
	case model.Loading && !model.HasData:
		kit.Card(c, func() { kit.LoadingState(c, "正在加载模型目录…") })
	case model.HasData:
		if model.Err != nil {
			kit.ToastOnChange(c, "models-refresh-err", "刷新失败，当前保留上一次目录："+ports.ErrorMessage(model.Err), true, "重试", actions.Retry)
		}
		buildCardGrid(c, model, state, actions)
	}
}

// buildCardGrid 卡片网格：先按分组与搜索过滤，过滤后为空显示空态。
func buildCardGrid(c *ui.Context, model Model, state *State, actions Actions) {
	selected := selectedGroups(model.Models, state.GroupExcluded)
	visible := make([]catalog.Model, 0, len(model.Models))
	for _, m := range model.Models {
		if visibleInGroups(m, selected) && matchesQuery(m, state.Query) {
			visible = append(visible, m)
		}
	}
	if len(visible) == 0 {
		kit.Card(c, func() {
			if len(model.Models) == 0 {
				kit.EmptyState(c, "模型目录为空", "刷新或稍后再试")
			} else {
				kit.EmptyState(c, "没有匹配的模型", "调整搜索或分组筛选")
			}
		})
		return
	}
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Stretch).Gap(12).Children(func() {
		for _, m := range visible {
			buildModelCard(c, m, selected, actions)
		}
	})
}

// selectedGroups 生效的分组集合：默认全选；全部被取消勾选时视为全选。
func selectedGroups(models []catalog.Model, excluded map[string]bool) map[string]bool {
	groups := catalog.FlattenGroups(models)
	selected := make(map[string]bool, len(groups))
	for _, group := range groups {
		if !excluded[group.PlatformGroupID] {
			selected[group.PlatformGroupID] = true
		}
	}
	if len(selected) == 0 {
		for _, group := range groups {
			selected[group.PlatformGroupID] = true
		}
	}
	return selected
}

// visibleInGroups 模型至少属于一个所选分组才可显示。
func visibleInGroups(m catalog.Model, selected map[string]bool) bool {
	for _, group := range m.Groups {
		if selected[group.PlatformGroupID] {
			return true
		}
	}
	return false
}

// matchesQuery 按 ModelName / ModelKey 不区分大小写匹配。
func matchesQuery(m catalog.Model, query string) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	return strings.Contains(strings.ToLower(m.ModelName), query) ||
		strings.Contains(strings.ToLower(m.ModelKey), query)
}

// buildModelCard 单张模型卡片：厂商徽标 + 名称 / ModelKey、能力与规格一行、
// 积分消耗区（单位只写一次；每个所选分组一个对齐的小表格）。
func buildModelCard(c *ui.Context, m catalog.Model, selected map[string]bool, actions Actions) {
	t := c.Theme()
	kit.Card(c, func() {
		buildCardHeader(c, m, actions)
		ui.Text(c, specLine(m)).FontSize(12).TextColor(t.TextMuted)
		ui.Divider(c)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Children(func() { kit.SectionTitle(c, "积分消耗") })
			ui.Text(c, "积分 / 百万 Token").FontSize(11).TextColor(t.TextMuted)
		})
		rateHeader(c)
		lowest := lowestGroupIndex(m)
		first := true
		for i, group := range m.Groups {
			if !selected[group.PlatformGroupID] {
				continue
			}
			if !first {
				ui.Divider(c)
			}
			first = false
			buildGroupRates(c, group, i == lowest)
		}
	}).Width(340)
}

// 费率小表格的列宽：档位列 + 输入 / 输出 / 缓存读 / 缓存写 四列。
const (
	rateTierWidth = 52.0
	rateCellWidth = 60.0
)

// rateHeader 小表格表头：档位列留空，四个费率列右对齐。
func rateHeader(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Children(func() {
		ui.Box(c).Width(rateTierWidth)
		for _, label := range []string{"输入", "输出", "缓存读", "缓存写"} {
			ui.Text(c, label).FontSize(11).TextColor(t.TextMuted).NoWrap().Width(rateCellWidth).TextAlign(ui.End)
		}
	})
}

// rateRow 一行费率：档位标签（固定费率留空）+ 四个两位小数的费率；
// 输入 / 输出用正文色，缓存读 / 写用弱色，主次一眼可分。
func rateRow(c *ui.Context, label string, tier catalog.Tier) {
	t := c.Theme()
	ui.Row(c).FillWidth().Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(t.TextMuted).NoWrap().Width(rateTierWidth)
		ui.Text(c, credit(tier.CreditInput)).FontSize(12).NoWrap().Width(rateCellWidth).TextAlign(ui.End)
		ui.Text(c, credit(tier.CreditOutput)).FontSize(12).NoWrap().Width(rateCellWidth).TextAlign(ui.End)
		ui.Text(c, credit(tier.CreditCacheRead)).FontSize(12).TextColor(t.TextMuted).NoWrap().Width(rateCellWidth).TextAlign(ui.End)
		ui.Text(c, credit(tier.CreditCacheWrite)).FontSize(12).TextColor(t.TextMuted).NoWrap().Width(rateCellWidth).TextAlign(ui.End)
	})
}

// buildCardHeader 卡片头部：36px 圆底厂商图标、名称行、ModelKey 与复制按钮行。
// 能力徽标并入规格行，避免长名称时徽标换行挤压。
func buildCardHeader(c *ui.Context, m catalog.Model, actions Actions) {
	t := c.Theme()
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
		vendorBadge(c, m)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			// 名称与 ModelKey 允许收缩并以中省略号截断：卡片宽 340 时长 Key
			// 的版本后缀仍可见，完整值放 Tooltip，复制按钮复制的始终是全文。
			ui.Text(c, displayName(m)).FontSize(15).Bold().SingleLine().Shrink(1).MinWidth(0).TruncateMiddle().
				Tooltip(displayName(m))
			ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
				ui.Text(c, m.ModelKey).FontSize(12).TextColor(t.TextMuted).SingleLine().Shrink(1).MinWidth(0).TruncateMiddle().
					Tooltip(m.ModelKey)
				if actions.OnCopy != nil && m.ModelKey != "" {
					kit.CopyButton(c, m.ModelKey, actions.OnCopy)
				}
			})
		})
	})
}

func displayName(m catalog.Model) string {
	if m.ModelName != "" {
		return m.ModelName
	}
	return m.ModelKey
}

// vendorBadge 36px 圆底厂商徽标：命中品牌图标则染色绘制，否则以模型名
// 首字符兜底（kit.Monogram 同套主题配色，放大到卡片头部尺寸）。
func vendorBadge(c *ui.Context, m catalog.Model) ui.Element {
	t := c.Theme()
	name, icon := VendorOf(m)
	badge := ui.Box(c).Size(36, 36).Radius(18).Center().Shrink(0).
		Background(t.Surface).Border(1, t.Border)
	if name != "" {
		badge.Tooltip(name).Label(name)
	}
	badge.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(18, 18).TextColor(t.Text)
		} else {
			ui.Text(c, firstLetter(m)).FontSize(15).Bold().TextColor(t.Text)
		}
	})
	return badge
}

// firstLetter 模型名首字符（ASCII 大写化；空名回退 ModelKey，再回退「?」）。
func firstLetter(m catalog.Model) string {
	for _, r := range displayName(m) {
		if r >= 'a' && r <= 'z' {
			return string(r - 32)
		}
		return string(r)
	}
	return "?"
}

// specLine 规格行：「推理 · 视觉 · 工具 · 上下文 200K · 最大输出 64K · OpenAI」。
// 能力以文字并入，避免徽标在长名称旁换行。
func specLine(m catalog.Model) string {
	parts := make([]string, 0, 6)
	if m.SupportsReasoning {
		parts = append(parts, "推理")
	}
	if m.SupportsVision {
		parts = append(parts, "视觉")
	}
	if m.SupportsToolCall {
		parts = append(parts, "工具")
	}
	parts = append(parts,
		"上下文 "+abbrevCount(int64(m.ContextWindow)),
		"最大输出 "+abbrevCount(int64(m.MaxOutputTokens)),
	)
	if protocols := protocolNames(m.Protocols); protocols != "" {
		parts = append(parts, protocols)
	}
	return strings.Join(parts, " · ")
}

// protocolNames 协议类型去重映射：openai → OpenAI，anthropic → Anthropic，
// 未知协议原样；保持首次出现顺序。
func protocolNames(protocols []catalog.Protocol) string {
	seen := make(map[string]bool)
	names := make([]string, 0, len(protocols))
	for _, p := range protocols {
		name := p.ProtocolType
		switch name {
		case catalog.ProtocolOpenAI:
			name = "OpenAI"
		case catalog.ProtocolAnthropic:
			name = "Anthropic"
		}
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return strings.Join(names, " / ")
}

// buildGroupRates 单个分组的费率：分组名 + 计费模式标签（+「最低」徽标）一行，
// 下方对齐的费率行——固定费率一行，按上下文分档每档一行（带档位范围）。
func buildGroupRates(c *ui.Context, group catalog.Group, lowest bool) {
	ui.Column(c).FillWidth().MinWidth(0).Gap(3).Children(func() {
		ui.Row(c).Wrap().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, groupLabel(group)).FontSize(12).Bold().SingleLine()
			kit.Badge(c, billingModeLabel(group.BillingMode), kit.ToneNormal)
			if lowest {
				kit.Badge(c, "最低", kit.ToneSuccess)
			}
		})
		// 按上下文分档的分组无论几档都逐档显示档位范围，避免单档分档计费
		// 被误读为固定费率。
		if group.BillingMode == "context_tier" && len(group.Tiers) > 0 {
			for _, tier := range group.Tiers {
				rateRow(c, tierRangeText(tier), tier)
			}
			return
		}
		if len(group.Tiers) > 0 {
			rateRow(c, "", group.Tiers[0])
			return
		}
		rateRow(c, "", catalog.Tier{})
	})
}
