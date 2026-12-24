package settings

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/views/kit"
)

// BuildProfile 构建个人信息页；头像只显示用户名首字，不读取头像 URL。
func BuildProfile(c *ui.Context, model ProfileModel, state *ProfileState, actions ProfileActions) {
	ui.Scroll(c.Key("profile-scroll")).Fill().MinWidth(0).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(16).Children(func() {
			kit.PageHeader(c, "个人信息", "", nil)
			buildIdentity(c, model)
			buildProfileDetails(c, model)
			kit.Card(c, func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(16).Children(func() {
					ui.Column(c).Grow(1).Gap(4).Children(func() {
						kit.SectionTitle(c, "账号安全")
						ui.Text(c, "修改成功后，该账号在所有设备上的登录会话都会失效。").FontSize(12).TextColor(c.Theme().TextMuted)
					})
					passwordLabel := "修改密码"
					if model.PasswordInFlight {
						passwordLabel = "修改中…"
					}
					ui.Button(c, passwordLabel).Disabled(model.PasswordInFlight).OnClick(actions.OpenPassword)
				})
			})
		})
	})
	buildPasswordDialog(c, &state.Password, actions)
}

func buildIdentity(c *ui.Context, model ProfileModel) {
	t := c.Theme()
	name := strings.TrimSpace(model.Profile.UserName)
	if name == "" {
		name = "用户"
	}
	kit.Card(c, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(16).Children(func() {
			ui.Avatar(c, name, nil).FontSize(24)
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, name).FontSize(20).Bold()
				ui.Text(c, displayProfileValue(model.Profile.Email)).FontSize(13).TextColor(t.TextMuted)
			})
			kit.Badge(c, model.MemberName, kit.ToneInfo)
		})
	})
}

func buildProfileDetails(c *ui.Context, model ProfileModel) {
	t := c.Theme()
	kit.Card(c, func() {
		kit.SectionTitle(c, "账号资料")
		profileRow(c, "用户名", displayProfileValue(model.Profile.UserName))
		profileRow(c, "邮箱", displayProfileValue(model.Profile.Email))
		profileRow(c, "注册时间", model.RegisteredAt+"（本地时区）")
		profileRow(c, "当前会员", model.MemberName)
		ui.Text(c, model.MemberDetail).FontSize(12).TextColor(t.TextMuted)
	})
}

func profileRow(c *ui.Context, label, value string) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(16).Children(func() {
		ui.Text(c, label).Width(96).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, value).Grow(1).MinWidth(0).FontSize(13)
	})
}

func displayProfileValue(value string) string {
	if strings.TrimSpace(value) == "" {
		return "--"
	}
	return value
}
