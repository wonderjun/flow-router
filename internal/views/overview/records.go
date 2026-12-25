package overview

import (
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/views/kit"
)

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

// grantSource 积分批次来源的中文标签；网关 sourceType 取值固定，
// 未知值原样返回，空串退化为「积分批次」。
func grantSource(source string) string {
	labels := map[string]string{
		"subscription": "订阅发放",
		"purchase":     "加油包",
		"gift":         "赠送",
		"register":     "注册赠送",
		"refund":       "退款冲正",
		"overdraft":    "透支承接",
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
