package billing

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	domainbilling "flow-router/internal/domain/billing"
	"flow-router/internal/ports"
	"flow-router/internal/views/kit"
)

// Build 构建消耗账单页。筛选控件始终可见，结果区区分加载、失败与空态。
func Build(c *ui.Context, model Model, state *State, actions Actions, loc *time.Location) {
	ui.Scroll(c.Key("billing-scroll")).Fill().MinWidth(0).TrackScroll(&state.Scroll).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(16).Children(func() {
			kit.PageHeader(c, "消耗账单", "", nil)
			buildFilters(c, model, state, actions)
			if state.ValidationError != "" {
				kit.Alert(c, kit.ToneWarning, state.ValidationError, nil)
			}
			buildResults(c, model, state, actions, loc)
		})
	})
}

func buildFilters(c *ui.Context, model Model, state *State, actions Actions) {
	kit.Card(c, func() {
		kit.SectionTitle(c, "查询条件")
		ui.Row(c).FillWidth().Wrap().Gap(10).AlignItems(ui.End).Children(func() {
			ui.Field(c, "起始日", func() {
				ui.DateInput(c, &state.Start).Disabled(model.Loading)
			}).Width(154)
			ui.Field(c, "结束日（含当天）", func() {
				ui.DateInput(c, &state.End).Disabled(model.Loading)
			}).Width(174)
			ui.Field(c, "服务类型", func() {
				ui.Select(c, &state.Service, []string{ServiceAll, LLMLabel, SearchLabel, FetchLabel, ImageLabel}).Disabled(model.Loading)
			}).Width(150)
			ui.Field(c, "消费来源", func() {
				ui.Select(c, &state.Source, []string{SourceAll, ClientLabel, APILabel}).Disabled(model.Loading)
			}).Width(150)
			ui.Button(c, "查询").Disabled(model.Loading).OnClick(actions.Submit)
		})
		if model.HasData && model.Data.Query.StartDate != "" {
			kit.Note(c, "所选日期（含结束日）："+appliedQueryText(model.Data.Query))
		}
	})
}

func appliedQueryText(q Query) string {
	service := q.ServiceType
	if service == "" {
		service = ServiceAll
	} else {
		service = domainbilling.ServiceTypeLabel(service)
	}
	source := q.Source
	if source == "" {
		source = SourceAll
	} else {
		source = domainbilling.SourceLabel(source)
	}
	return strings.Join([]string{q.StartDate, "至", q.EndDate, "·", service, "·", source}, " ")
}

func buildResults(c *ui.Context, model Model, state *State, actions Actions, loc *time.Location) {
	switch {
	case model.Err != nil:
		kit.Card(c, func() {
			kit.ErrorState(c, "账单加载失败："+ports.ErrorMessage(model.Err), actions.Retry)
		})
	case model.Loading && !model.HasData:
		kit.Card(c, func() { kit.LoadingState(c, "正在查询消耗记录…") })
	case model.Loading || model.Ready:
		buildTable(c, model, state, actions, loc)
	default:
		kit.Card(c, func() { kit.EmptyState(c, "尚未查询", "选择日期与筛选条件后查询消耗记录") })
	}
}

func buildTable(c *ui.Context, model Model, state *State, actions Actions, loc *time.Location) {
	rows := model.Data.Page.Items
	kit.Card(c, func() {
		ui.Column(c).FillWidth().Gap(3).AlignItems(ui.Start).Children(func() {
			kit.SectionTitle(c, "用量记录")
			if model.Loading {
				kit.Note(c, "正在刷新已提交查询，当前保留上一次结果。")
			}
		})
		buildStats(c, model.Data)
		if len(rows) == 0 {
			kit.EmptyState(c, "没有匹配记录", "可调整日期、服务类型或消费来源后重试")
		} else {
			state.Rows.Key = func(i int) any { return rows[i].RequestID }
			state.Rows.Label = func(i int) string { return rows[i].RequestID }
			ui.Table(c, &state.Rows, tableColumns(), len(rows), func(row, col int) {
				tableCell(c, rows[row], col, loc)
			}).Label("消耗账单用量记录").FillWidth().Height(kit.DataAreaHeight(c, 200, 520, 0.45)).ItemKey(state.Rows.Key)
		}
		// 空结果不渲染分页条：没有可翻页的数据时整条隐藏。
		page := model.Data.Page
		if page.Total > 0 {
			pages := 1
			if page.PageSize > 0 {
				pages = (page.Total + page.PageSize - 1) / page.PageSize
			}
			kit.PaginationBar(c, page.CurrentPage, pages, page.PageSize, model.Loading, actions.Prev, actions.Next)
		}
	})
}

func tableColumns() []ui.TableColumn {
	return []ui.TableColumn{
		{ID: "time", Title: "请求时间", Width: 108, Fixed: true},
		{ID: "service", Title: "服务 / 模型", Width: 180},
		{ID: "source", Title: "来源", Width: 72, Fixed: true},
		{ID: "tokens", Title: "词元", Width: 92, Align: ui.End},
		{ID: "usage", Title: "用量积分", Width: 94, Align: ui.End},
		{ID: "billed", Title: "实扣积分", Width: 94, Align: ui.End, Fixed: true},
		{ID: "status", Title: "状态", Width: 72, Fixed: true},
	}
}

func tableCell(c *ui.Context, r domainbilling.UsageRecord, col int, loc *time.Location) {
	t := c.Theme()
	switch col {
	case 0:
		ui.Text(c, domainbilling.FormatRequestAtTime(r.RequestAt, loc)).SingleLine()
	case 1:
		ui.Column(c).Gap(1).Children(func() {
			ui.Text(c, recordModel(r)).SingleLine().FontSize(12)
			ui.Text(c, domainbilling.ServiceTypeLabel(r.ServiceType)).SingleLine().FontSize(12).TextColor(t.TextMuted)
		})
	case 2:
		ui.Text(c, domainbilling.SourceLabel(r.Source)).SingleLine()
	case 3:
		ui.Text(c, fmt.Sprintf("%d", r.InputTokens+r.OutputTokens+r.CacheReadTokens+r.CacheWriteTokens)).SingleLine()
	case 4:
		ui.Text(c, displayCredits(r.CreditsTotal)).SingleLine()
	case 5:
		ui.Text(c, displayCredits(r.BilledCredits)).SingleLine().Bold()
	case 6:
		label, tone := "成功", kit.ToneSuccess
		if r.Status == domainbilling.UsageStatusFailed {
			label, tone = "失败", kit.ToneDanger
		} else if r.SettlementStatus == domainbilling.SettlementDeductFailed {
			label, tone = "未实扣", kit.ToneWarning
		}
		kit.Badge(c, label, tone)
	}
}

func recordModel(r domainbilling.UsageRecord) string {
	if r.ModelName != "" {
		return r.ModelName
	}
	if r.ModelID != "" {
		return r.ModelID
	}
	return r.ModelKey
}

func displayCredits(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "--"
	}
	return raw
}

func buildStats(c *ui.Context, data Data) {
	summary := data.Summary
	ui.Row(c).FillWidth().Wrap().Gap(10).Children(func() {
		kit.StatCard(c, statsTotalLabel(data), fmt.Sprintf("%d 条", data.Page.Total), data.Scope, kit.ToneNormal)
		kit.StatCard(c, "请求次数", fmt.Sprintf("%d", summary.RequestCount), "失败 "+fmt.Sprintf("%d", summary.FailedCount)+" 条", kit.ToneInfo)
		kit.StatCard(c, "实扣积分", domainbilling.FormatCredits(summary.TotalBilledCredits), "词元 "+fmt.Sprintf("%d", summary.TotalTokens), kit.ToneSuccess)
	})
}

func statsTotalLabel(data Data) string {
	if data.ClientFiltered {
		return "完整筛选记录"
	}
	return "范围记录（服务端）"
}
