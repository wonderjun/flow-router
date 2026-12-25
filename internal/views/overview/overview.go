package overview

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
	"flow-router/internal/views/kit"
)

// Build 构建总览页。页面自身可滚动，宽度由外壳剩余空间决定。
func Build(c *ui.Context, model Model, state *State, actions Actions, now time.Time, loc *time.Location) {
	ui.Scroll(c.Key("overview-scroll")).Fill().MinWidth(0).TrackScroll(&state.Scroll).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(16).Children(func() {
			kit.PageHeader(c, "总览", "", func() {
				kit.RefreshButton(c, "刷新", model.Loading, actions.Refresh)
			})
			buildStatus(c, model, actions)
			if model.Err == nil && (model.HasData || model.Ready) {
				buildContent(c, model.Data, state, actions, now, loc)
			}
		})
	})
}

func buildStatus(c *ui.Context, model Model, actions Actions) {
	switch {
	case model.Err != nil:
		kit.ErrorState(c, "总览加载失败："+ports.ErrorMessage(model.Err), actions.Retry)
	case model.Loading && !model.HasData:
		kit.LoadingState(c, "正在加载会员与用量数据…")
	}
	// 有数据时的刷新中状态由页头 RefreshButton 原地反馈（“刷新中…”），
	// 不再弹出提示条撑动布局。
}

func buildContent(c *ui.Context, data Data, state *State, actions Actions, now time.Time, loc *time.Location) {
	buildMemberAndStats(c, data, actions, now, loc)
	buildCreditsChart(c, data)
	buildShortcuts(c, actions)
	buildGrants(c, data.Grants, &state.Grants, loc)
}

func buildMemberAndStats(c *ui.Context, data Data, actions Actions, now time.Time, loc *time.Location) {
	t := c.Theme()
	name, detail, tone := membership(data, now, loc)
	ui.Row(c).FillWidth().Wrap().Gap(12).Children(func() {
		kit.Card(c, func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
				ui.Icon(c, kit.Crown).FontSize(26).TextColor(t.Accent)
				ui.Column(c).Grow(1).Gap(3).Children(func() {
					ui.Text(c, name).FontSize(16).Bold()
					ui.Text(c, detail).FontSize(12).TextColor(t.TextMuted)
				})
				kit.Badge(c, expiryBadge(data, now, loc), tone)
			})
		}).Grow(1).MinWidth(0)
		kit.StatCard(c, "可用积分余额", creditText(data.Balance), "", kit.ToneInfo).Grow(1).MinWidth(0)
	})

	used := numeric(data.Credits.UsedCredits)
	total := numeric(data.Credits.TotalCredits)
	trial := member.TrialState(member.EntitlementInput{IsAuthenticated: true, Entitlement: &data.Entitlement, Balance: data.Balance}, now) == member.TrialActive
	if data.Subscription == nil && total <= 0 && !trial {
		// 没有订阅（也没有体验额度）时「周期额度」不适用：说明按余额扣费并
		// 引导去订阅，而不是显示「已用 0 / 总额度 0 积分 · 0%」。
		kit.Card(c, func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(16).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					kit.SectionTitle(c, "当前无订阅")
					ui.Text(c, "请求直接从可用积分余额扣减；订阅后每周期发放固定额度。").FontSize(13).TextColor(t.TextMuted)
				})
				ui.Button(c, "查看订阅方案").OnClick(func() {
					if actions.OpenSubscription != nil {
						actions.OpenSubscription()
					}
				})
			})
		})
		return
	}
	percent := 0.0
	if total > 0 {
		percent = used / total * 100
	}
	kit.Card(c, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(16).Children(func() {
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				kit.SectionTitle(c, "当前订阅周期额度")
				ui.Text(c, fmt.Sprintf("已用 %s / 总额度 %s 积分", creditText(data.Credits.UsedCredits), creditText(data.Credits.TotalCredits))).
					FontSize(13).TextColor(t.TextMuted)
			})
			ui.Text(c, fmt.Sprintf("%.0f%%", percent)).FontSize(18).Bold()
		})
		kit.Progress(c, percent)
	})
}

func membership(data Data, now time.Time, loc *time.Location) (name, detail string, tone kit.Tone) {
	in := member.EntitlementInput{IsAuthenticated: true, Entitlement: &data.Entitlement, Balance: data.Balance}
	switch member.TrialState(in, now) {
	case member.TrialActive:
		return "体验会员", fmt.Sprintf("体验剩余 %d 天 · 到期 %s", member.TrialDaysLeft(in, now), expiryText(data, loc)), kit.ToneInfo
	case member.TrialExpired:
		return "体验已到期", "赠送积分已失效，可选择订阅继续使用", kit.ToneDanger
	}
	if data.Subscription != nil {
		name = data.Subscription.PlanName
		if name == "" {
			name = data.Entitlement.PlanCode
		}
		info := member.ResolveMemberExpiry(data.Entitlement.ExpireAt, now, loc)
		if info.Label == "--" {
			info = member.ResolveMemberExpiry(data.Subscription.ExpireAt, now, loc)
		}
		return name, "到期 " + info.Label + " · " + expiryText(data, loc), expiryTone(info.Tone)
	}
	if data.Entitlement.PlanCode == member.PlanCodeFree || data.Entitlement.PlanCode == "" {
		return "免费用户", "当前无有效订阅", kit.ToneNormal
	}
	return data.Entitlement.PlanCode, "当前无有效订阅", kit.ToneNormal
}

func expiryBadge(data Data, now time.Time, loc *time.Location) string {
	in := member.EntitlementInput{IsAuthenticated: true, Entitlement: &data.Entitlement}
	if member.TrialState(in, now) == member.TrialExpired {
		return "已过期"
	}
	if data.Entitlement.ExpireAt == "" && (data.Subscription == nil || data.Subscription.ExpireAt == "") {
		return "无到期日"
	}
	expires := data.Entitlement.ExpireAt
	if expires == "" {
		expires = data.Subscription.ExpireAt
	}
	return member.ResolveMemberExpiry(expires, now, loc).Label
}

func expiryText(data Data, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	if data.Subscription != nil && data.Subscription.ExpireAt != "" {
		return data.Subscription.ExpireAt
	}
	if data.Entitlement.ExpireAt != "" {
		if t, err := time.Parse(time.RFC3339, data.Entitlement.ExpireAt); err == nil {
			return t.In(loc).Format("2006-01-02 15:04")
		}
		return data.Entitlement.ExpireAt
	}
	return "--"
}

func expiryTone(tone member.ExpiryTone) kit.Tone {
	switch tone {
	case member.ExpiryWarning:
		return kit.ToneWarning
	case member.ExpiryDanger:
		return kit.ToneDanger
	default:
		return kit.ToneSuccess
	}
}

func buildShortcuts(c *ui.Context, actions Actions) {
	kit.Card(c, func() {
		kit.SectionTitle(c, "快捷入口")
		ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
			shortcut(c, "查看账单", kit.Receipt, actions.OpenBilling)
			shortcut(c, "管理密钥", kit.KeyRound, actions.OpenAPIKeys)
			shortcut(c, "订阅管理", kit.CreditCard, actions.OpenSubscription)
		})
	})
}

func shortcut(c *ui.Context, label string, icon *ui.SVG, action func()) {
	ui.Button(c, label).Children(func() { ui.Icon(c, icon) }).OnClick(func() {
		if action != nil {
			action()
		}
	})
}

func creditText(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "--"
	}
	if _, err := strconv.ParseFloat(raw, 64); err != nil {
		return raw
	}
	return raw
}

func numeric(raw string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	return v
}
