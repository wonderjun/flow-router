package apikeys

import (
	"github.com/egoist/mygo/ui"

	"flow-router/internal/views/kit"
)

func buildExamplesDialog(c *ui.Context, state *State, actions Actions) {
	st := &state.Examples
	modal := ui.Modal(c, &st.Open, func() {
		ui.Text(c, "调用示例（演示）").FontSize(18).Bold()
		kit.Alert(c, kit.ToneInfo, "示例只含固定占位符 YOUR_API_KEY，不会替您发送请求。复制后请自行替换并确认目标地址。", nil)
		protocol := 0
		if st.Protocol == ExampleAnthropic {
			protocol = 1
		}
		ui.Segmented(c, &protocol, "OpenAI", "Anthropic").OnChange(func() {
			if protocol == 1 {
				st.Protocol = ExampleAnthropic
			} else {
				st.Protocol = ExampleOpenAI
			}
		})
		ui.Field(c, "语言", func() {
			ui.Select(c, &st.Language, []string{"curl", "Python", "TypeScript", "JavaScript"})
		})
		code := st.ExampleCode()
		ui.TextArea(c, &code).Label("调用示例代码").ReadOnly(true).Height(300).MaxHeight(420)
		ui.Row(c).FillWidth().Justify(ui.End).Wrap().Gap(8).Children(func() {
			if st.Notice != "" {
				ui.Text(c, st.Notice).FontSize(12).TextColor(c.Theme().TextMuted)
			}
			kit.CopyButton(c, st.ExampleCode(), actions.CopyText)
			ui.Button(c, "关闭").OnClick(actions.CloseExamples)
		})
	})
	modal.Width(700).MaxWidth(900)
	if modal.Dismissed() {
		actions.CloseExamples()
	}
}

func buildSecretDialog(c *ui.Context, state *State, secret string, actions Actions) {
	value := secret
	modal := ui.Modal(c, &state.SecretOpen, func() {
		ui.Text(c, "密钥创建成功").FontSize(18).Bold()
		kit.Alert(c, kit.ToneWarning, "明文只显示这一次。关闭或离开本页后无法再次查看；请勿分享给他人。", nil)
		ui.Field(c, "API Key 明文", func() {
			ui.TextInput(c, &value).ReadOnly(true).AutoFocus()
		})
		ui.Row(c).FillWidth().Justify(ui.End).Wrap().Gap(8).Children(func() {
			if state.Notice != "" {
				ui.Text(c, state.Notice).FontSize(12).TextColor(c.Theme().TextMuted)
			}
			kit.CopyButton(c, secret, func(string) { actions.CopySecret() })
			ui.PrimaryButton(c, "我已保存，关闭").OnClick(actions.CloseSecret)
		})
	})
	modal.Width(580).MaxWidth(860)
	if modal.Dismissed() {
		actions.CloseSecret()
	}
}
