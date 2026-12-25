package overview

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"flow-router/internal/domain/billing"
	"flow-router/internal/views/kit"
)

func buildCreditsChart(c *ui.Context, data Data) {
	t := c.Theme()
	values := make([]float64, 0, len(data.Days))
	labels := make([]string, 0, len(data.Days))
	var total float64
	for _, day := range data.Days {
		values = append(values, day.Total)
		label := day.Label
		if len(label) >= 5 {
			label = label[5:]
		}
		labels = append(labels, label)
		total += day.Total
	}
	kit.Card(c, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				kit.SectionTitle(c, "近 14 个本地自然日实扣积分")
			})
			ui.Text(c, fmt.Sprintf("合计 %s", billing.FormatCredits(total))).FontSize(15).Bold()
		})
		if len(values) == 0 {
			kit.EmptyState(c, "暂无用量", "当前日期范围没有实扣记录")
			return
		}
		_, high := chart.Extent(values...)
		if high <= 0 {
			high = 1
		}
		x := chart.NewBand(labels...).Padding(0.28, 0.08)
		y := chart.NewLinear(0, high).Nice(4)
		ticks := y.Ticks(4)
		chart.Plot(c, chart.Axes{Left: ticks, Bottom: x.Ticks(), Label: func(_ chart.Side, tick chart.Tick) {
			ui.Text(c, tick.Label).NoWrap().FontSize(12).TextColor(t.TextMuted)
		}}, func(area ui.Element) {
			area.Draw(func(p *ui.Painter, r ui.Rect) {
				for _, tick := range ticks {
					p.Line(r.X, chart.Y(r, tick.At), r.X+r.W, chart.Y(r, tick.At), 1, t.Border)
				}
			})
			for i, value := range values {
				description := fmt.Sprintf("%s 实扣 %s 积分", data.Days[i].Label, billing.FormatCredits(value))
				chart.Rect(c, x.Band(i), y.Span(0, value)).Radius(3).Background(t.Accent).
					Label(description)
				// 命中区画在柱子之后：同列内后画的元素优先命中，悬停整列步长
				// （含柱间空隙）都命中它而不是矮柱；透明底不遮挡柱子本体。
				step := float32(1) / float32(len(values))
				band := chart.Rect(c, chart.Span{Lo: float32(i) * step, Hi: float32(i+1) * step}, chart.Span{Lo: 0, Hi: 1}).
					Background(ui.Transparent).Tooltip(fmt.Sprintf("%s 实扣 %s 积分", labels[i], billing.FormatCredits(value)))
				if band.Hovered() {
					chart.Anchor(c, x.At(i), y.At(value), ui.Center, ui.End, func() {
						ui.Row(c).Padding(2, 6).Margin(0, 0, 4, 0).Radius(4).Background(t.Background).Border(1, t.Border).Children(func() {
							ui.Text(c, billing.FormatCredits(value)).NoWrap().FontSize(11).Bold()
						})
					}).IgnoreInput(true)
				}
			}
		}).Label("近 14 个本地自然日实扣积分柱图").Description("每个柱子表示当天账本实扣积分").Height(190).Gap(6)
	})
}
