package apikeys

import (
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	domainapikey "flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
	"flow-router/internal/views/kit"
)

func buildFormDialogs(c *ui.Context, model Model, state *State, actions Actions, now time.Time, loc *time.Location) {
	buildCreateDialog(c, model, state, actions, now, loc)
	buildEditDialog(c, model, state, actions, now, loc)
}

func buildCreateDialog(c *ui.Context, model Model, state *State, actions Actions, now time.Time, loc *time.Location) {
	st := &state.Create
	pending := model.Submitting(MutationCreate)
	open := st.Open
	modal := ui.Modal(c, &open, func() {
		ui.Text(c, "创建 API Key").FontSize(18).Bold()
		ui.Text(c, "创建成功后明文只展示一次，请立即复制并妥善保存。").FontSize(12).TextColor(c.Theme().TextMuted)
		ui.Scroll(c).FillWidth().MaxHeight(430).TrackScroll(&st.Scroll).Children(func() {
			buildFormFields(c, st, model, actions, true, now, loc)
		})
		dialogButtons(c, "创建", pending, !formErrors(&st.Draft, true, now).OK(), actions.CloseCreate, actions.SubmitCreate)
	})
	modal.Width(620).MaxWidth(900)
	if modal.Dismissed() {
		open = st.Open
		if !pending {
			actions.CloseCreate()
		}
	}
}

func buildEditDialog(c *ui.Context, model Model, state *State, actions Actions, now time.Time, loc *time.Location) {
	st := &state.Edit
	pending := model.Submitting(MutationUpdate)
	open := st.Open
	modal := ui.Modal(c, &open, func() {
		ui.Text(c, "编辑 API Key").FontSize(18).Bold()
		ui.Text(c, "仅提交已修改字段；授权目录未就绪或未修改时不会携带授权字段。").FontSize(12).TextColor(c.Theme().TextMuted)
		ui.Scroll(c).FillWidth().MaxHeight(420).TrackScroll(&st.Scroll).Children(func() {
			buildFormFields(c, st, model, actions, false, now, loc)
		})
		dialogButtons(c, "保存", pending, !formErrors(&st.Draft, false, now).OK(), actions.CloseEdit, actions.SubmitEdit)
		if ui.AlertDialog(c, &state.ClearGroupsOpen, "撤销全部授权确认", "保存后该密钥将不能调用任何模型，直至重新授权。密钥本身不会被删除。", "取消", "确认撤销全部授权") == 1 {
			actions.ConfirmClearGroups()
		}
	})
	modal.Width(620).MaxWidth(900)
	if modal.Dismissed() {
		open = st.Open
		if !pending {
			actions.CloseEdit()
		}
	}
}

func buildFormFields(c *ui.Context, st *FormState, model Model, actions Actions, creating bool, now time.Time, loc *time.Location) {
	d := &st.Draft
	errs := formErrors(d, creating, now)
	if !st.Touched {
		errs = domainapikey.FieldErrors{}
	}
	pending := model.Busy == MutationCreate || model.Busy == MutationUpdate
	if st.ServerError != "" {
		kit.Alert(c, kit.ToneDanger, st.ServerError, nil)
	}
	ui.Field(c, "名称", func() {
		ui.TextInput(c, &d.Name).Placeholder("例如：生产环境").MaxLength(domainapikey.MaxNameLength).Disabled(pending).
			OnChange(func() { formChanged(st) })
	}).Error(errs.Name)
	ui.Field(c, "描述", func() {
		ui.TextArea(c, &d.Description).Placeholder("可选，说明用途或负责人").MaxLength(domainapikey.MaxDescriptionLength).Lines(2, 5).Disabled(pending).
			OnChange(func() { formChanged(st) })
	}).Error(errs.Description)
	ui.Field(c, "积分上限", func() {
		ui.TextInput(c, &d.CreditLimit).Placeholder("留空 = 无限制").MaxLength(23).Disabled(pending).
			OnChange(func() { formChanged(st) })
	}).Description("十进制字符串，整数最多 12 位、小数最多 10 位且有效精度最多 4 位（末尾 0 可省略）；必须大于 0。").Error(errs.CreditLimit)
	buildExpiryField(c, st, pending, creating, loc, errs.ExpireAt)
	buildGroupFields(c, st, model, actions, pending, creating, errs.Groups)
}

func formChanged(st *FormState) {
	st.Touched = true
	st.ServerError = ""
}

func buildExpiryField(c *ui.Context, st *FormState, pending, creating bool, loc *time.Location, fieldError string) {
	t := c.Theme()
	d := &st.Draft
	ui.Column(c).Gap(6).Children(func() {
		ui.Checkbox(c, &d.HasExpiry, "设置到期日").Disabled(pending).OnClick(func() {
			if d.HasExpiry && d.ExpireAt.IsZero() {
				date := domainapikey.DefaultExpireAt
				if loc != nil {
					date = date.In(loc)
				}
				d.ExpireAt = time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, loc)
			}
			formChanged(st)
		})
		if d.HasExpiry {
			ui.DateInput(c, &d.ExpireAt).Disabled(pending).OnChange(func() { formChanged(st) })
			if fieldError != "" && st.Touched {
				ui.Text(c, fieldError).FontSize(12).TextColor(t.Danger)
			}
		}
		hint := "不设置时创建使用网关默认到期日 2099-12-01。"
		if !creating {
			hint = "取消勾选并保存会恢复网关默认到期日 2099-12-01；未修改则保持原到期日。"
		}
		ui.Text(c, hint+" 日期按本地时区换算为当日 23:59:59.999，包含所选当天。").FontSize(12).TextColor(t.TextMuted)
	})
}

func buildGroupFields(c *ui.Context, st *FormState, model Model, actions Actions, pending, creating bool, fieldError string) {
	t := c.Theme()
	d := &st.Draft
	ui.Column(c).Gap(8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			kit.SectionTitle(c, "授权分组")
			ui.Button(c, "刷新目录").Disabled(pending || model.GroupLoading).OnClick(actions.RetryGroups)
		})
		ui.Text(c, "未修改授权时保留目录外项；修改授权前请逐个移除所有目录外项，非空替换仅接受当前有效分组。").FontSize(12).TextColor(t.TextMuted)
		switch {
		case model.GroupLoading:
			kit.LoadingState(c, "正在加载有效授权分组…")
		case model.GroupErr != nil:
			kit.Alert(c, kit.ToneWarning, "授权目录加载失败；创建暂不可提交，编辑不会修改现有授权。", nil)
			ui.Button(c, "重试目录").OnClick(actions.RetryGroups)
		case model.GroupReady:
			ui.Row(c).Wrap().Gap(8).Children(func() {
				ui.Button(c, "全选有效分组").Disabled(pending).OnClick(func() {
					ids := groupIDs(model.Groups)
					for _, id := range d.GroupIDs {
						if !slices.ContainsFunc(model.Groups, func(group catalog.Group) bool { return group.PlatformGroupID == id }) {
							ids = append(ids, id)
						}
					}
					d.GroupIDs = ids
					d.GroupsTouched = true
					formChanged(st)
				})
				ui.Button(c, "清空授权").Disabled(pending).OnClick(func() {
					d.GroupIDs = []string{}
					d.GroupsTouched = true
					formChanged(st)
				})
			})
			known := make(map[string]bool, len(model.Groups))
			for _, group := range model.Groups {
				known[group.PlatformGroupID] = true
			}
			for _, id := range d.GroupIDs {
				if !known[id] {
					checked := true
					ui.Checkbox(c, &checked, id+"（目录外/已停用；未修改授权时保留）").Disabled(pending).OnClick(func() {
						setGroupSelected(d, id, checked)
						formChanged(st)
					})
				}
			}
			for _, group := range model.Groups {
				checked := slices.Contains(d.GroupIDs, group.PlatformGroupID)
				name := group.GroupName
				if name == "" {
					name = group.GroupCode
				}
				ui.Checkbox(c, &checked, name).Disabled(pending).OnClick(func() {
					setGroupSelected(d, group.PlatformGroupID, checked)
					formChanged(st)
				})
			}
			if len(model.Groups) == 0 {
				ui.Text(c, "当前目录没有有效分组；编辑仍可明确撤销全部授权。").FontSize(12).TextColor(t.TextMuted)
			}
			if len(d.GroupIDs) == 0 {
				ui.Text(c, "未选择分组：创建不可提交；编辑保存将撤销全部授权。").FontSize(12).TextColor(t.Warning)
			}
		default:
			ui.Text(c, "尚无有效授权分组").FontSize(12).TextColor(t.TextMuted)
		}
		if fieldError != "" {
			ui.Text(c, fieldError).FontSize(12).TextColor(t.Danger)
		}
	})
}

func setGroupSelected(d *domainapikey.Draft, id string, selected bool) {
	if selected {
		if !slices.Contains(d.GroupIDs, id) {
			d.GroupIDs = append(d.GroupIDs, id)
		}
	} else {
		d.GroupIDs = slices.DeleteFunc(slices.Clone(d.GroupIDs), func(value string) bool { return value == id })
	}
	d.GroupsTouched = true
}

func groupIDs(groups []catalog.Group) []string {
	out := make([]string, 0, len(groups))
	for _, group := range groups {
		out = append(out, group.PlatformGroupID)
	}
	return out
}

func formErrors(d *domainapikey.Draft, creating bool, now time.Time) domainapikey.FieldErrors {
	return domainapikey.ValidateDraft(*d, creating, now)
}

func dialogButtons(c *ui.Context, submitLabel string, pending, invalid bool, cancel, submit func()) {
	ui.Row(c).FillWidth().Justify(ui.End).Wrap().Gap(8).Children(func() {
		ui.Button(c, "取消").Disabled(pending).OnClick(cancel)
		label := submitLabel
		if pending {
			label = "保存中…"
		}
		ui.PrimaryButton(c, label).Disabled(pending || invalid).OnClick(submit)
	})
}

func buildConfirm(c *ui.Context, model Model, state *State, actions Actions) {
	confirm := &state.Confirm
	if confirm.Kind != ConfirmRevoke && confirm.Kind != ConfirmDelete {
		confirm.Open = false
		return
	}
	message := ""
	button := "确认"
	if confirm.Kind == ConfirmRevoke {
		message = fmt.Sprintf("撤销「%s」后密钥立即失效，但元数据会保留，且无法恢复为可用状态。", confirm.Name)
		button = "确认撤销"
	} else {
		message = fmt.Sprintf("删除「%s」会永久移除密钥、授权与已结算预留记录；存在未结算预留时网关会拒绝。", confirm.Name)
		button = "确认删除"
	}
	if confirm.Err != nil {
		// 失败后按钮统一为“重试”：操作语义（撤销/删除）已在说明文案中，
		// 不再做“重试”+截断前缀的拼接（曾经产出“重试撤销”这类半截文案）。
		message += "\n操作失败：" + ports.ErrorMessage(confirm.Err) + "。请检查后由你决定是否重试。"
		button = "重试"
	}
	pending := model.Busy != MutationNone
	open := confirm.Open
	modal := ui.Modal(c, &open, func() {
		ui.Text(c, "密钥操作确认").FontSize(18).Bold()
		kit.Alert(c, kit.ToneDanger, message, nil)
		ui.Row(c).FillWidth().Justify(ui.End).Wrap().Gap(8).Children(func() {
			ui.Button(c, "取消").Disabled(pending).OnClick(actions.CancelConfirm)
			label := button
			if pending {
				label = "处理中…"
			}
			// 确认按钮与行内入口同为危险分级：撤销/删除整条链路视觉一致。
			kit.DangerButton(c, label).Disabled(pending).AutoFocus().OnClick(actions.ConfirmAction)
		})
	})
	modal.Width(580).MaxWidth(860)
	if modal.Dismissed() {
		open = confirm.Open
		if !pending {
			actions.CancelConfirm()
		}
	}
}
