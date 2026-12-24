package auth

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/member"
	"flow-router/internal/views/kit"
)

// Build 构建登录/注册卡（整窗居中，宽约 440）。
//
// demo 为 true 时展示演示账号提示盒。倒计时的重绘由本视图经 c.After 请求
// （冷却剩余每秒变化），不需要外部驱动。
func Build(c *ui.Context, st *State, act Actions, demo bool) {
	applyBrand := ui.Column(c).Fill().Center().Padding(24)
	applyBrand.Children(func() {
		card := ui.Column(c.Key("auth-card")).Width(440).Gap(0).Radius(12).
			Background(c.Theme().Background).Border(1, c.Theme().Border)
		card.Children(func() {
			buildHeader(c, st, act)
			buildBody(c, st, act, demo)
		})
	})
}

// buildHeader 卡头：品牌标记 + 标题 + 副题 + 模式切换（登录/注册）。
func buildHeader(c *ui.Context, st *State, act Actions) {
	t := c.Theme()
	ui.Column(c).Gap(6).Padding(24, 24, 12).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Box(c).Size(28, 28).Radius(8).Background(t.Accent).Center().Children(func() {
				ui.Icon(c, kit.ArrowsLeftRight).TextColor(t.AccentText)
			})
			ui.Text(c, "Flow Router").FontSize(18).Bold()
		})
		if st.Mode == ModeRegister {
			ui.Text(c, "注册 Flow 会员").FontSize(15).Bold()
			ui.Text(c, "创建账号后即可订阅会员方案").FontSize(12).TextColor(t.TextMuted)
		} else {
			ui.Text(c, "登录 Flow 会员").FontSize(15).Bold()
			ui.Text(c, "登录后同步会员模型与订阅权益").FontSize(12).TextColor(t.TextMuted)
		}
		// 模式切换：登录 / 注册。按内容宽左对齐（卡片 Column 会拉伸交叉轴）。
		view := 0
		if st.Mode == ModeRegister {
			view = 1
		}
		ui.Segmented(c, &view, "登录", "注册").AlignSelf(ui.Start).OnChange(func() {
			m := ModeLogin
			if view == 1 {
				m = ModeRegister
			}
			if m != st.Mode {
				act.SwitchMode(m)
			}
		})
	})
}

// buildBody 卡体：表单字段 + 错误/提示区 + 提交按钮。
func buildBody(c *ui.Context, st *State, act Actions, demo bool) {
	errs := st.Validate()
	invalid := !errs.OK()

	ui.Column(c).Gap(12).Padding(12, 24, 24).Children(func() {
		if st.Notice != "" {
			kit.Alert(c, kit.ToneInfo, st.Notice, nil)
		}
		if st.ServerError != "" {
			kit.Alert(c, kit.ToneDanger, st.ServerError, nil)
		}

		ui.Field(c, "用户名", func() {
			ui.TextInput(c, &st.Identifier).Placeholder("用户名").OnChange(st.MarkTouched)
		}).Error(errs.Identifier)

		if st.Mode == ModeRegister {
			ui.Field(c, "邮箱", func() {
				ui.TextInput(c, &st.Email).Placeholder("用于接收注册验证码").OnChange(st.MarkTouched)
			}).Error(errs.Email)

			ui.Field(c, "验证码", func() {
				ui.Row(c).Gap(8).Children(func() {
					ui.TextInput(c, &st.Code).Placeholder("6 位数字").Grow(1).OnChange(st.MarkTouched)
					ui.Button(c, codeButtonText(c, st)).Disabled(!canSendCode(st, c.Now())).
						OnClick(func() { act.SendCode(strings.TrimSpace(st.Email)) })
				})
			}).Error(errs.Code)
		}

		ui.Field(c, "密码", func() {
			in := ui.TextInput(c, &st.Password).Password()
			if st.Mode == ModeRegister {
				in.Placeholder("至少 8 位密码")
			} else {
				in.Placeholder("请输入密码")
			}
			in.OnChange(st.MarkTouched)
		}).Error(errs.Password)

		if st.Mode == ModeRegister {
			ui.Field(c, "确认密码", func() {
				ui.TextInput(c, &st.Confirm).Password().Placeholder("再次输入密码").OnChange(st.MarkTouched)
			}).Error(errs.Confirm)
		}

		// 提交按钮：校验未过或提交中禁用。
		label := "登录 Flow 会员"
		if st.Mode == ModeRegister {
			label = "注册 Flow 会员"
		}
		if st.Submitting {
			label = "处理中…"
		}
		btn := ui.PrimaryButton(c, label).FillWidth()
		btn.Disabled(invalid || st.Submitting)
		if st.Mode == ModeLogin {
			btn.OnClick(func() { act.SubmitLogin(strings.TrimSpace(st.Identifier), st.Password) })
		} else {
			btn.OnClick(func() {
				act.SubmitRegister(member.RegisterInput{
					UserName: strings.TrimSpace(st.Identifier),
					Email:    strings.TrimSpace(st.Email),
					Password: st.Password,
					Code:     strings.TrimSpace(st.Code),
				})
			})
		}

		if demo {
			buildDemoHint(c)
		}
	})

	// 冷却倒计时期间请求下一帧（每秒重绘刷新按钮文案）。
	if left := st.CooldownLeft(c.Now()); left > 0 {
		c.After(timeUntilNextSecond(left))
	}
}

// timeUntilNextSecond 距离下个整秒的时长（倒计时文案按秒跳动）。
func timeUntilNextSecond(left time.Duration) time.Duration {
	return left - time.Duration((left-1)/time.Second)*time.Second
}

// canSendCode 验证码按钮是否可用：邮箱格式合法、不在冷却、不在发送中。
func canSendCode(st *State, now time.Time) bool {
	return !st.SendingCode &&
		st.CooldownLeft(now) == 0 &&
		member.ValidEmail(st.Email)
}

// codeButtonText 验证码按钮文案（冷却中显示剩余秒数）。
func codeButtonText(c *ui.Context, st *State) string {
	if st.SendingCode {
		return "发送中…"
	}
	if left := st.CooldownLeft(c.Now()); left > 0 {
		secs := int((left + time.Second - 1) / time.Second)
		return fmt.Sprintf("%ds 后重发", secs)
	}
	return "获取验证码"
}

// buildDemoHint 演示模式提示盒（含演示账号与验证码说明）。
func buildDemoHint(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Gap(4).Padding(10).Radius(8).Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Text(c, "演示模式").FontSize(12).Bold().TextColor(t.Warning)
		ui.Text(c, "demo / demo123（Pro 付费）· trial / trial123（体验中）").
			FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, "验证码任意 6 位数字").FontSize(12).TextColor(t.TextMuted)
	})
}
