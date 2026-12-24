package settings

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/ports"
)

func TestBuildAboutRendersVersionBadgeAndInteractiveControls(t *testing.T) {
	model := AboutModel{
		Version:          "0.2.0",
		Enabled:          true,
		AvailableVersion: "0.3.0",
		AutomaticChecks:  true,
		LastCheck:        time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC),
		Mirror:           ports.MirrorAuto,
	}
	state := AboutState{}
	checks := 0
	var mirrors []ports.UpdateMirror
	var autos []bool
	actions := AboutActions{
		Check:         func() { checks++ },
		SetMirror:     func(m ports.UpdateMirror) { mirrors = append(mirrors, m) },
		SetAutoChecks: func(on bool) { autos = append(autos, on) },
	}
	tt := ui.NewTester(func(c *ui.Context) { BuildAbout(c, model, &state, actions) }, 1200, 780)
	tt.Frame()

	wantLast := "上次检查：" + model.LastCheck.Local().Format("2006-01-02 15:04:05 MST")
	for _, text := range []string{"关于与更新", "Flow Router", "0.2.0", "新版本 0.3.0 可用", "更新来源", "自动检查", wantLast} {
		if !tt.HasText(text) {
			t.Fatalf("缺少文案 %q: %q", text, tt.Texts())
		}
	}

	if err := tt.Click("检查更新"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if checks != 1 {
		t.Fatalf("点击检查更新后 checks = %d, want 1", checks)
	}

	for _, tc := range []struct {
		label string
		want  ports.UpdateMirror
	}{
		{"国内源（Gitee）", ports.MirrorGitee},
		{"国际源（GitHub）", ports.MirrorGithub},
		{"自动", ports.MirrorAuto},
	} {
		if err := tt.Click(tc.label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if state.Mirror != tc.want {
			t.Fatalf("点击 %q 后 state.Mirror = %v, want %v", tc.label, state.Mirror, tc.want)
		}
	}
	tt.Frame()
	if !slices.Equal(mirrors, []ports.UpdateMirror{ports.MirrorGitee, ports.MirrorGithub, ports.MirrorAuto}) {
		t.Fatalf("SetMirror 收到序列不符: %v", mirrors)
	}
	if state.Mirror != ports.MirrorAuto {
		t.Fatalf("后续帧覆盖了控件状态: %v", state.Mirror)
	}

	box, ok := tt.AccessByRole(ui.RoleCheckBox, "自动检查更新")
	if !ok || !box.Checked {
		t.Fatalf("自动检查初值应为勾选: ok=%v box=%+v", ok, box)
	}
	if err := tt.Click("自动检查更新"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if !slices.Equal(autos, []bool{false}) || state.AutoChecks {
		t.Fatalf("勾选切换后未保持 false 或重复回调: autos=%v state=%v", autos, state.AutoChecks)
	}

	model.AvailableVersion = ""
	model.LastCheck = time.Time{}
	state = AboutState{}
	tt = ui.NewTester(func(c *ui.Context) { BuildAbout(c, model, &state, actions) }, 1200, 780)
	tt.Frame()
	if tt.HasText("新版本 0.3.0 可用") || !tt.HasText("上次检查：尚未检查") {
		t.Fatalf("无新版本/未检查时的文案不符: %q", tt.Texts())
	}
}

func TestBuildAboutDisabledWhenUnavailableOrLoading(t *testing.T) {
	for _, tc := range []struct {
		name  string
		model AboutModel
	}{
		{"unsupported", AboutModel{Version: "0.2.0", Enabled: false}},
		{"loading", AboutModel{Version: "0.2.0", Enabled: true, Loading: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := AboutState{}
			checks := 0
			var mirrors []ports.UpdateMirror
			var autos []bool
			actions := AboutActions{
				Check:         func() { checks++ },
				SetMirror:     func(m ports.UpdateMirror) { mirrors = append(mirrors, m) },
				SetAutoChecks: func(on bool) { autos = append(autos, on) },
			}
			tt := ui.NewTester(func(c *ui.Context) { BuildAbout(c, tc.model, &state, actions) }, 1200, 780)
			tt.Frame()

			button, ok := tt.AccessByRole(ui.RoleButton, "检查更新")
			if !ok || !button.Disabled {
				t.Fatalf("检查更新按钮应禁用: ok=%v button=%+v", ok, button)
			}
			if !tc.model.Enabled && !tt.HasText("当前构建不支持自动更新（开发构建或安装位置不可写）。") {
				t.Fatalf("缺少不支持更新警示条: %q", tt.Texts())
			}

			_ = tt.Click("检查更新")
			tt.Frame()
			if checks != 0 {
				t.Fatalf("禁用时仍触发了 Check: %d", checks)
			}
			// 不支持的构建与加载中都应禁用分段/复选框，避免加载回写覆盖用户选择。
			_ = tt.Click("国内源（Gitee）")
			tt.Frame()
			_ = tt.Click("自动检查更新")
			tt.Frame()
			if len(mirrors) != 0 || len(autos) != 0 {
				t.Fatalf("禁用时分段/复选框仍触发回调: mirrors=%v autos=%v", mirrors, autos)
			}
		})
	}
}

func TestBuildAboutShowsLoadError(t *testing.T) {
	model := AboutModel{Version: "0.2.0", Enabled: true, LoadErr: "read failed"}
	state := AboutState{}
	tt := ui.NewTester(func(c *ui.Context) { BuildAbout(c, model, &state, AboutActions{}) }, 1200, 780)
	tt.Frame()
	found := false
	for _, text := range tt.Texts() {
		if strings.Contains(text, "读取更新设置失败") && strings.Contains(text, "read failed") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("未显示 LoadErr 提示: %q", tt.Texts())
	}
}
