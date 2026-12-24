package overview

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/views/kit"
)

func buildRecent(c *ui.Context, records []billing.UsageRecord, state *ui.ListState, actions Actions, loc *time.Location) {
	t := c.Theme()
	kit.Card(c, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				kit.SectionTitle(c, "最近请求")
			})
			if len(records) > 0 {
				ui.Button(c, "全部账单").OnClick(func() {
					if actions.OpenBilling != nil {
						actions.OpenBilling()
					}
				})
			}
		})
		if len(records) == 0 {
			kit.EmptyState(c, "暂无请求", "近 14 个本地自然日没有用量记录")
			return
		}
		state.Key = func(i int) any { return records[i].RequestID }
		state.Label = func(i int) string { return records[i].RequestID }
		ui.List(c, state, len(records), func(i int) {
			r := records[i]
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Padding(8, 10).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, modelName(r)).FontSize(13).Bold().SingleLine()
						kit.Badge(c, statusLabel(r.Status), statusTone(r.Status))
					})
					ui.Text(c, fmt.Sprintf("%s · %s · %s", billing.FormatRequestAtTime(r.RequestAt, loc), billing.ServiceTypeLabel(r.ServiceType), billing.SourceLabel(r.Source))).
						FontSize(12).TextColor(t.TextMuted).SingleLine()
				})
				ui.Column(c).AlignItems(ui.End).Gap(3).Children(func() {
					ui.Text(c, "实扣 "+creditText(r.BilledCredits)).FontSize(12).Bold()
					ui.Text(c, fmt.Sprintf("用量 %s · %d 词元", creditText(r.CreditsTotal), usageTokens(r))).
						FontSize(12).TextColor(t.TextMuted).SingleLine()
				})
			})
		}).FillWidth().Height(kit.DataAreaHeight(c, 140, 300, 0.26)).ItemKey(state.Key)
	})
}

func buildGrants(c *ui.Context, grants []billing.Grant, state *ui.ListState, loc *time.Location) {
	t := c.Theme()
	kit.Card(c, func() {
		kit.SectionTitle(c, "有效积分批次 / 赠送来源")
		if len(grants) == 0 {
			kit.EmptyState(c, "暂无有效批次", "当前没有可用的积分批次")
			return
		}
		state.Key = func(i int) any { return grants[i].GrantID }
		state.Label = func(i int) string { return grants[i].GrantID }
		ui.List(c, state, len(grants), func(i int) {
			g := grants[i]
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Padding(8, 10).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Text(c, grantSource(g.SourceType)).FontSize(13).Bold()
					ui.Text(c, "发放 "+billing.FormatRequestAtTime(g.GrantedAt, loc)+" · 到期 "+grantExpiry(g.ExpireAt, loc)).
						FontSize(12).TextColor(t.TextMuted).SingleLine()
				})
				ui.Column(c).AlignItems(ui.End).Gap(3).Children(func() {
					ui.Text(c, "剩余 "+creditText(g.CreditsRemaining)).FontSize(12).Bold()
					ui.Text(c, "已发放 "+creditText(g.CreditsGranted)).FontSize(12).TextColor(t.TextMuted)
				})
			})
		}).FillWidth().Height(kit.DataAreaHeight(c, 120, 240, 0.2)).ItemKey(state.Key)
	})
}

func modelName(r billing.UsageRecord) string {
	if strings.TrimSpace(r.ModelName) != "" {
		return r.ModelName
	}
	if r.ModelID != "" {
		return r.ModelID
	}
	return r.ModelKey
}

func statusLabel(status string) string {
	if status == billing.UsageStatusFailed {
		return "失败"
	}
	return "成功"
}

func statusTone(status string) kit.Tone {
	if status == billing.UsageStatusFailed {
		return kit.ToneDanger
	}
	return kit.ToneSuccess
}

func usageTokens(r billing.UsageRecord) int64 {
	return r.InputTokens + r.OutputTokens + r.CacheReadTokens + r.CacheWriteTokens
}

func grantSource(source string) string {
	labels := map[string]string{
		"register":           "注册赠送",
		"subscription_cycle": "订阅周期赠送",
		"pack_purchase":      "加油包",
		"promotion":          "活动赠送",
		"admin_grant":        "管理员赠送",
		"referral":           "推荐奖励",
	}
	if label := labels[source]; label != "" {
		return label
	}
	if source == "" {
		return "积分批次"
	}
	return source
}

func grantExpiry(expiry *time.Time, loc *time.Location) string {
	if expiry == nil {
		return "永不过期"
	}
	return billing.FormatRequestAtTime(*expiry, loc)
}
