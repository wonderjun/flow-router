package settings

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/member"
)

func TestProjectProfileUsesInjectedLocalClockAndEmptyFallbacks(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, loc)
	registered := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	model := ProjectProfile(member.Profile{
		UserName: "demo", Email: "demo@example.com", RegisterTime: registered,
		Subscription: &member.Subscription{PlanCode: member.PlanCodePro, PlanName: "Pro", ExpireAt: now.AddDate(0, 0, 10).Format("2006-01-02 15:04:05")},
	}, now)
	if model.RegisteredAt != "2026-11-29 20:00:00 CST" || model.MemberName != "Pro" || model.MemberDetail != "到期 10 天" {
		t.Fatalf("profile projection wrong: %+v", model)
	}
	empty := ProjectProfile(member.Profile{}, now)
	if empty.RegisteredAt != "--" || empty.MemberName != "免费用户" || empty.MemberDetail != "当前无订阅信息" {
		t.Fatalf("empty profile fallback wrong: %+v", empty)
	}
	trial := ProjectProfile(member.Profile{Subscription: &member.Subscription{PlanCode: member.PlanCodeFree}}, now)
	if trial.MemberName != "体验会员" || trial.MemberDetail != "free 为试用档，不是支付方案" {
		t.Fatalf("trial profile wrong: %+v", trial)
	}
}

func TestBuildProfileAndPasswordDialogInBothThemesAndSizes(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 11, 29, 20, 0, 0, 0, loc)
	model := ProjectProfile(member.Profile{
		UserName: "demo", Email: "demo@example.com", RegisterTime: now.AddDate(0, 0, -1),
		Subscription: &member.Subscription{PlanCode: member.PlanCodePro, PlanName: "Pro"},
	}, now)
	for _, dark := range []bool{false, true} {
		for _, size := range []struct{ width, height int }{{1200, 780}, {960, 640}} {
			state := ProfileState{}
			opened, closed := 0, 0
			actions := ProfileActions{
				OpenPassword:  func() { opened++; state.Password = PasswordState{Open: true} },
				ClosePassword: func() { closed++; state.Password = PasswordState{} },
			}
			tt := ui.NewTester(func(c *ui.Context) { BuildProfile(c, model, &state, actions) }, size.width, size.height)
			tt.SetDark(dark)
			tt.Frame()
			for _, text := range []string{"个人信息", "demo", "demo@example.com", "2026-11-28 20:00:00 CST（本地时区）", "Pro", "修改密码"} {
				if !tt.HasText(text) {
					t.Fatalf("profile missing %q: %q", text, tt.Texts())
				}
			}
			if err := tt.Click("修改密码"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if opened != 1 || !tt.HasText("修改密码") {
				t.Fatalf("password dialog did not open: %q", tt.Texts())
			}
			for _, label := range []string{"旧密码", "新密码", "确认新密码"} {
				field, ok := tt.AccessByRole(ui.RoleTextField, label)
				if !ok || !field.Password || !field.Focusable {
					t.Fatalf("field %q is not an accessible password input: %+v", label, field)
				}
			}
			state.Password.OldPassword = "old666"
			state.Password.NewPassword = "new666"
			state.Password.Confirm = "new667"
			state.Password.Touched = true
			tt.Frame()
			if !tt.HasText("两次输入的新密码不一致") {
				t.Fatalf("inline validation missing: %q", tt.Texts())
			}
			submit, ok := tt.AccessByRole(ui.RoleButton, "确认修改")
			if !ok || !submit.Disabled {
				t.Fatalf("invalid submit must be disabled: %+v", submit)
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if closed != 1 || state.Password.Open {
				t.Fatalf("non-pending Escape did not close/reset: %+v", state.Password)
			}
		}
	}
}

func TestPasswordPendingRejectsEscapeAndBackdrop(t *testing.T) {
	state := ProfileState{Password: PasswordState{
		Open: true, Pending: true, OldPassword: "old666", NewPassword: "new666", Confirm: "new666",
	}}
	actions := ProfileActions{ClosePassword: func() { state.Password = PasswordState{} }}
	tt := ui.NewTester(func(c *ui.Context) {
		BuildProfile(c, ProfileModel{Profile: member.Profile{UserName: "demo"}}, &state, actions)
	}, 960, 640)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !state.Password.Open || !tt.HasText("修改中…") {
		t.Fatalf("pending Escape closed dialog: %+v %q", state.Password, tt.Texts())
	}
	tt.ClickAt(2, 2)
	tt.Frame()
	if !state.Password.Open {
		t.Fatal("pending backdrop closed dialog")
	}
	for _, label := range []string{"取消", "修改中…"} {
		button, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok || !button.Disabled || button.Bounds.Y+button.Bounds.H > 640 {
			t.Fatalf("pending button %q invalid: %+v", label, button)
		}
	}
}
