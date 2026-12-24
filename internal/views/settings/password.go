package settings

import (
	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/member"
	"flow-router/internal/views/kit"
)

// buildPasswordDialog 使用原生 Modal 与三个遮蔽文本字段；pending 期间取消、
// Escape 与背板关闭均被拒绝，避免用户误以为请求已撤销。
func buildPasswordDialog(c *ui.Context, st *PasswordState, actions ProfileActions) {
	open := st.Open
	modal := ui.Modal(c, &open, func() {
		ui.Text(c, "修改密码").FontSize(18).Bold()
		ui.Text(c, "密码不会去除首尾空格。修改成功后，所有设备上的当前会话将失效。").FontSize(12).TextColor(c.Theme().TextMuted)
		ui.Scroll(c).FillWidth().MaxHeight(330).TrackScroll(&st.Scroll).Children(func() {
			buildPasswordFields(c, st, actions)
		})
		ui.Row(c).FillWidth().Justify(ui.End).Wrap().Gap(8).Children(func() {
			ui.Button(c, "取消").Disabled(st.Pending).OnClick(actions.ClosePassword)
			label := "确认修改"
			if st.Pending {
				label = "修改中…"
			}
			ui.PrimaryButton(c, label).Disabled(st.Pending || !passwordErrors(st).OK()).OnClick(actions.SubmitPassword)
		})
	})
	modal.Width(620).MaxWidth(860)
	if modal.Dismissed() {
		if st.Pending {
			st.Open = true
			return
		}
		actions.ClosePassword()
	}
}

func buildPasswordFields(c *ui.Context, st *PasswordState, actions ProfileActions) {
	errs := passwordErrors(st)
	if !st.Touched {
		errs = member.ChangePasswordErrors{}
	}
	if st.ServerError != "" {
		kit.Alert(c, kit.ToneDanger, st.ServerError, nil)
	}
	ui.Field(c, "旧密码", func() {
		ui.TextInput(c, &st.OldPassword).Password().Placeholder("输入当前密码").AutoFocus().
			Disabled(st.Pending).OnChange(actions.ChangeDraft)
	}).Description("至少 6 位，最多 72 位；不会自动去除空格。").Error(errs.OldPassword)
	ui.Field(c, "新密码", func() {
		ui.TextInput(c, &st.NewPassword).Password().Placeholder("输入新密码").
			Disabled(st.Pending).OnChange(actions.ChangeDraft)
	}).Description("至少 6 位、最多 72 位，且不超过 72 个 UTF-8 字节；不能与旧密码相同。").Error(errs.NewPassword)
	ui.Field(c, "确认新密码", func() {
		ui.TextInput(c, &st.Confirm).Password().Placeholder("再次输入新密码").
			Disabled(st.Pending).OnChange(actions.ChangeDraft)
	}).Error(errs.Confirm)
}

func passwordErrors(st *PasswordState) member.ChangePasswordErrors {
	return member.ValidateChangePassword(st.OldPassword, st.NewPassword, st.Confirm)
}
