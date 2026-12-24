package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/ports"
)

type countingLoadPrefsUpdater struct {
	ports.Updater
	calls int
}

func (u *countingLoadPrefsUpdater) LoadPrefs(ctx context.Context) error {
	u.calls++
	return u.Updater.LoadPrefs(ctx)
}

func TestAboutPageLoadAndActions(t *testing.T) {
	h := newHarness(t)
	h.now = time.Date(2026, 12, 24, 10, 30, 0, 0, time.Local)
	h.a.version = "0.2.0"
	h.updater.Available = "0.3.0"
	h.updater.LastChecked = h.now
	counter := &countingLoadPrefsUpdater{Updater: h.updater}
	h.a.updater = counter
	h.startAuthenticated()

	if !h.tt.HasText("关于与更新") {
		t.Fatalf("侧栏缺少「关于与更新」入口: %q", h.tt.Texts())
	}
	h.a.navigate(RouteAbout)
	if counter.calls != 1 {
		t.Fatalf("LoadPrefs calls = %d, want 1", counter.calls)
	}
	if !h.a.aboutModel().Loading {
		t.Fatal("结果未放行前 Loading 应为 true")
	}
	h.a.enterAbout()
	if counter.calls != 1 {
		t.Fatalf("Loading 中重复 enterAbout 不应重复 LoadPrefs, calls=%d", counter.calls)
	}

	h.runAll()
	m := h.a.aboutModel()
	if m.Loading || m.LoadErr != "" || !m.Enabled || m.AvailableVersion != "0.3.0" ||
		!m.AutomaticChecks || !m.LastCheck.Equal(h.now) || m.Version != "0.2.0" {
		t.Fatalf("加载后 aboutModel 不符合预期: %+v", m)
	}
	h.a.enterAbout()
	if counter.calls != 1 {
		t.Fatalf("Loaded 后重复 enterAbout 不应重复 LoadPrefs, calls=%d", counter.calls)
	}
	for _, text := range []string{"关于与更新", "Flow Router", "0.2.0", "新版本 0.3.0 可用"} {
		if !h.tt.HasText(text) {
			t.Fatalf("关于页缺少文案 %q: %q", text, h.tt.Texts())
		}
	}

	if err := h.tt.Click("检查更新"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if h.updater.CheckCalls != 1 {
		t.Fatalf("点击检查更新后 CheckCalls = %d, want 1", h.updater.CheckCalls)
	}

	if err := h.tt.Click("国际源（GitHub）"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if !slices.Equal(h.updater.Mirrors, []ports.UpdateMirror{ports.MirrorGithub}) || h.a.aboutModel().Mirror != ports.MirrorGithub {
		t.Fatalf("分段切换国际源未生效: mirrors=%v modelMirror=%v", h.updater.Mirrors, h.a.aboutModel().Mirror)
	}
	h.a.aboutActions().SetMirror(ports.MirrorGitee)
	if !slices.Equal(h.updater.Mirrors, []ports.UpdateMirror{ports.MirrorGithub, ports.MirrorGitee}) ||
		h.a.aboutModel().Mirror != ports.MirrorGitee {
		t.Fatalf("SetMirror(MirrorGitee) 后不符合预期: mirrors=%v modelMirror=%v", h.updater.Mirrors, h.a.aboutModel().Mirror)
	}

	if err := h.tt.Click("自动检查更新"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if !slices.Equal(h.updater.AutoChecks, []bool{false}) {
		t.Fatalf("切换自动检查复选框未记录 false: %v", h.updater.AutoChecks)
	}
	h.a.aboutActions().SetAutoChecks(true)
	if !slices.Equal(h.updater.AutoChecks, []bool{false, true}) || !h.a.aboutModel().AutomaticChecks {
		t.Fatalf("SetAutoChecks(true) 未记录: %v", h.updater.AutoChecks)
	}

	if err := h.tt.Click("账号菜单"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.Click("检查更新…"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if h.updater.CheckCalls != 2 {
		t.Fatalf("账号菜单「检查更新…」后 CheckCalls = %d, want 2", h.updater.CheckCalls)
	}

	h.a.resetToAnonymous()
	if !h.a.aboutPage.Loaded {
		t.Fatal("关于页为设备级状态，登出不应重置 Loaded")
	}
}

func TestAboutPageLoadPrefsError(t *testing.T) {
	h := newHarness(t)
	h.updater.LoadPrefsErr = errors.New("disk read failed")
	counter := &countingLoadPrefsUpdater{Updater: h.updater}
	h.a.updater = counter
	h.startAuthenticated()
	h.a.navigate(RouteAbout)
	h.runAll()

	m := h.a.aboutModel()
	if m.Loading || m.LoadErr == "" {
		t.Fatalf("LoadPrefs 失败后 LoadErr 应非空且结束 Loading: %+v", m)
	}
	found := false
	for _, text := range h.tt.Texts() {
		if strings.Contains(text, "读取更新设置失败") && strings.Contains(text, "disk read failed") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("页面未显示读取设置失败提示: %q", h.tt.Texts())
	}

	// 失败提示带重试动作：磁盘恢复后点击「处理」应重新加载并清掉错误。
	h.updater.LoadPrefsErr = nil
	if err := h.tt.Click("处理"); err != nil {
		t.Fatal(err)
	}
	h.runAll()
	if counter.calls != 2 {
		t.Fatalf("重试后 LoadPrefs calls = %d, want 2", counter.calls)
	}
	if m := h.a.aboutModel(); m.LoadErr != "" || m.Loading {
		t.Fatalf("重试成功后应清掉错误: %+v", m)
	}
	if h.tt.HasText("读取更新设置失败：disk read failed") {
		t.Fatalf("重试成功后仍显示失败提示: %q", h.tt.Texts())
	}
}

// applyingLoadPrefsUpdater 模拟 LoadPrefs 从磁盘恢复出非默认镜像偏好。
type applyingLoadPrefsUpdater struct {
	ports.Updater
}

func (u *applyingLoadPrefsUpdater) LoadPrefs(ctx context.Context) error {
	u.Updater.SetMirror(ports.MirrorGitee)
	return u.Updater.LoadPrefs(ctx)
}

func TestAboutPageAppliesLoadedPrefs(t *testing.T) {
	h := newHarness(t)
	h.a.updater = &applyingLoadPrefsUpdater{Updater: h.updater}
	h.startAuthenticated()
	h.a.navigate(RouteAbout)
	h.runAll()

	if got := h.a.aboutPage.view.Mirror; got != ports.MirrorGitee {
		t.Fatalf("LoadPrefs 完成后控件状态应同步磁盘偏好 gitee, got %q", got)
	}
	if got := h.a.aboutModel().Mirror; got != ports.MirrorGitee {
		t.Fatalf("模型镜像应为 gitee, got %q", got)
	}
}

func TestAboutPageWithoutUpdater(t *testing.T) {
	h := newHarness(t)
	h.a.updater = nil
	h.startAuthenticated()
	h.a.navigate(RouteAbout)
	h.runAll()

	if h.a.aboutModel().Enabled {
		t.Fatal("updater 为 nil 时 Enabled 应为 false")
	}
	if !h.tt.HasText("当前构建不支持自动更新（开发构建或安装位置不可写）。") {
		t.Fatalf("缺少不支持自动更新提示: %q", h.tt.Texts())
	}
	button, ok := h.tt.AccessByRole(ui.RoleButton, "检查更新")
	if !ok || !button.Disabled {
		t.Fatalf("检查更新按钮应禁用: ok=%v button=%+v", ok, button)
	}
	h.a.aboutActions().Check()
	if err := h.tt.Click("检查更新"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
}
