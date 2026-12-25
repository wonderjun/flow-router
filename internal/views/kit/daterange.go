package kit

import (
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
)

// DateRangeInput 日期范围字段：锚点按钮显示「2026/12/12 – 2026/12/25」，
// 点开双月日历，先点起始日再点结束日（倒序自动交换），结束日选定后关闭；
// 含近 7/14/30 天快捷项。组件自身无状态：范围、开合与两个日历的浏览锚点
// 全部由调用方持有（账单页挂在 billing.State 上），只有「下一击选结束日」
// 的点击相位用 ui.Local 寄存在锚点元素上（随元素身份持久，不入应用状态）。
//
// 两个 ui.Calendar 绑定 browseStart/browseEnd：绑定值既决定首显月份，
// 也被点击改写（Changed 只在值变化时触发）。为让「起始=结束同一天」
// 这类连续两次点击同一日的选择总能触发 Changed，每次点选后把两个锚点
// 归位到各自所在月的哨兵日（1 日，1 日本身被点时取 2 日）：哨兵与刚点
// 的日不同，下一击必然变化。代价是月内恰为哨兵日的一击在所属日历上不
// 触发，但双月并排时同一日可在另一日历中点选；这是 v0.11.1 Calendar
// 绑定式 API 下的取舍（v1 的 RangeCalendar 用逐格点击回调规避了它）。
func DateRangeInput(c *ui.Context, start, end *time.Time, open *bool, browseStart, browseEnd *time.Time, now time.Time) ui.Element {
	t := c.Theme()
	loc := start.Location()
	anchor := ui.Button(c, "").Label("日期范围").
		Role(ui.RolePopUpButton).Expanded(*open).
		MinWidth(t.Space(54)).Justify(ui.SpaceBetween)
	anchor.Value(rangeText(*start, *end))
	anchor.Children(func() {
		ui.Text(c, rangeText(*start, *end)).SingleLine()
		ui.Icon(c, Calendar).TextColor(t.TextMuted)
	})
	pickingEnd := ui.Local(anchor, "picking-end", func() bool { return false })
	if anchor.Clicked() {
		*open = !*open
		if *open {
			// 每次打开重新对齐：左历锚到起始日（首显其月份）、右历锚到结束日；
			// 起止同月时右历顺延一个月，双月并排不重复；点击相位回到「选起始」。
			*browseStart = *start
			*browseEnd = *end
			if sameMonth(*browseStart, *browseEnd) {
				*browseEnd = firstOfMonth(*browseEnd).AddDate(0, 1, 0)
			}
			*pickingEnd = false
		}
	}
	ui.Popover(c, anchor, open, func() {
		ui.Row(c).Gap(t.Space(2)).Padding(0, 0, t.Space(2), 0).Children(func() {
			for _, days := range []int{7, 14, 30} {
				days := days
				if ui.Button(c, "近 "+strconv.Itoa(days)+" 天").Clicked() {
					today := midnight(now, loc)
					*start = today.AddDate(0, 0, -(days - 1))
					*end = today
					*open = false
				}
			}
		})
		ui.Row(c).AlignItems(ui.Start).Gap(t.Space(3)).Children(func() {
			startChanged := ui.Calendar(c, browseStart).Browse().Changed()
			endChanged := ui.Calendar(c, browseEnd).Browse().Changed()
			switch {
			case startChanged:
				pickRangeDay(c, *browseStart, start, end, browseStart, browseEnd, pickingEnd, open, loc)
			case endChanged:
				pickRangeDay(c, *browseEnd, start, end, browseStart, browseEnd, pickingEnd, open, loc)
			}
		})
	})
	return anchor
}

// pickRangeDay 应用一次点选：第一击写起始日（结束日不早于起始日），第二击
// 写结束日（早于起始日则交换）并关闭弹层；随后把两个浏览锚点归位到哨兵日，
// 保证连续两次点同一日仍能触发 Changed。
func pickRangeDay(c *ui.Context, day time.Time, start, end *time.Time, browseStart, browseEnd *time.Time, pickingEnd *bool, open *bool, loc *time.Location) {
	day = midnight(day, loc)
	if !*pickingEnd {
		*start = day
		if end.Before(*start) {
			*end = *start
		}
		*pickingEnd = true
	} else {
		*end = day
		if end.Before(*start) {
			*start, *end = *end, *start
		}
		*pickingEnd = false
		*open = false
	}
	resetBrowseAnchor(browseStart)
	resetBrowseAnchor(browseEnd)
}

// resetBrowseAnchor 把日历绑定值归位到其所在月的哨兵日：1 日，1 日恰好
// 是当前值时取 2 日。归位后绑定值与用户已点过的日都不同，下一次点击必然
// 触发 Changed；月份显示不变，只有选中高亮落到哨兵日。
func resetBrowseAnchor(browse *time.Time) {
	first := firstOfMonth(*browse)
	if sameDay(first, *browse) {
		*browse = first.AddDate(0, 0, 1)
		return
	}
	*browse = first
}

// rangeText 锚点显示文本：固定零填充的斜杠日期，不随区域格式变化，
// 与账单查询口径（本地自然日）一致、无歧义。
func rangeText(start, end time.Time) string {
	return start.Format("2006/01/02") + " – " + end.Format("2006/01/02")
}

// midnight 取 t 在 loc 时区的自然日零点。
func midnight(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// firstOfMonth 取 t 所在月 1 日零点。
func firstOfMonth(t time.Time) time.Time {
	y, m, _ := t.Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, t.Location())
}

func sameMonth(a, b time.Time) bool {
	ay, am, _ := a.Date()
	by, bm, _ := b.Date()
	return ay == by && am == bm
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}
