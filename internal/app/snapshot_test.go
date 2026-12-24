package app

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/ports"
)

// TestSnapshots 视觉自检（环境变量 FLOW_ROUTER_SNAPSHOTS_DIR 未设置时跳过）：
// 以 1200×780 渲染五张快照 —— 登录卡浅/深色、注册模式、外壳浅/深色。
// 运行：
//
//	FLOW_ROUTER_SNAPSHOTS_DIR=/tmp/flow-router-shots go test ./internal/app -run TestSnapshots -v
func TestSnapshots(t *testing.T) {
	dir := os.Getenv("FLOW_ROUTER_SNAPSHOTS_DIR")
	if dir == "" {
		t.Skip("FLOW_ROUTER_SNAPSHOTS_DIR 未设置，跳过快照渲染")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 登录卡（浅/深）与注册模式：无本地会话，直接落匿名态。
	newAuth := func(dark bool) *ui.Tester {
		h := newHarness(t)
		h.a.phase = PhaseAnonymous
		h.tt.SetDark(dark)
		h.tt.Frame()
		return h.tt
	}
	write := func(tt *ui.Tester, name string) {
		img := tt.Image()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		t.Logf("已写快照 %s", filepath.Join(dir, name))
	}

	authLight := newAuth(false)
	if !authLight.HasText("登录 Flow 会员") {
		t.Fatalf("登录卡未渲染: %q", authLight.Texts())
	}
	write(authLight, "auth-light.png")

	authDark := newAuth(true)
	write(authDark, "auth-dark.png")

	// 注册模式：切模式 + 预填一组合法值展示字段形态。
	h := newHarness(t)
	h.a.phase = PhaseAnonymous
	h.tt.Frame()
	h.a.SwitchAuthMode(ModeRegisterOf())
	h.a.auth.Identifier = "demo"
	h.a.auth.Email = "demo@flow.dev"
	h.a.auth.Code = "123456"
	h.a.auth.Password = "password8"
	h.a.auth.Confirm = "password8"
	h.tt.Frame()
	write(h.tt, "auth-register.png")

	// 外壳（浅/深）：demo 账号已登录，落在总览页。
	shellLight := newShellTester(t, false, 1200, 780)
	assertShellLayout(t, shellLight, 1200, 780)
	write(shellLight, "shell-light.png")
	if err := shellLight.Click("账号菜单"); err != nil {
		t.Fatal(err)
	}
	write(shellLight, "shell-account-menu-light.png")
	shellLight.Key(0, ui.KeyEscape)
	shellDark := newShellTester(t, true, 1200, 780)
	assertShellLayout(t, shellDark, 1200, 780)
	write(shellDark, "shell-dark.png")

	// 同一外壳在较窄窗口仍须保留侧栏宽度与右侧实质内容。
	shellLight.SetSize(960, 640)
	shellLight.Frame()
	assertShellLayout(t, shellLight, 960, 640)

	// 编译期引用守护。
	var _ ports.Tokens
	var _ time.Duration
}

// TestShellLayoutAtWindowSizes 锁定 220px 侧栏与剩余内容区，防止 Fill 再次
// 覆盖固定宽度导致右侧空白；同时检查演示 banner 与路由内容确实有形。
func TestShellLayoutAtWindowSizes(t *testing.T) {
	for _, size := range []struct{ width, height int }{{1200, 780}, {960, 640}} {
		tt := newShellTester(t, false, size.width, size.height)
		assertShellLayout(t, tt, size.width, size.height)
	}
}

// TestShellLogoutButtonKeyboard 账号菜单与退出项必须能仅通过键盘操作。
func TestShellLogoutButtonKeyboard(t *testing.T) {
	h := newHarness(t)
	_ = h.store.Save(context.Background(), h.tokens)
	h.a.Start()
	h.runAll()
	if h.a.phase != PhaseAuthenticated {
		t.Fatalf("外壳测试前置失败: phase = %v", h.a.phase)
	}
	h.tt.SetSize(960, 640)
	h.tt.Frame()
	assertShellLayout(t, h.tt, 960, 640)
	for i := 0; i < 20 && !h.tt.Focused("账号菜单"); i++ {
		h.tt.Key(0, ui.KeyTab)
	}
	if !h.tt.Focused("账号菜单") {
		t.Fatal("账号菜单未能通过键盘聚焦")
	}
	h.tt.Key(0, ui.KeyEnter)
	if !h.tt.Focused("个人信息") {
		t.Fatal("账号菜单未打开到第一个菜单项")
	}
	h.tt.Key(0, ui.KeyDown)
	if !h.tt.Focused("检查更新…") {
		t.Fatal("检查更新未能通过键盘聚焦")
	}
	h.tt.Key(0, ui.KeyDown)
	if !h.tt.Focused("退出登录") {
		t.Fatal("退出登录未能通过键盘聚焦")
	}
	h.tt.Key(0, ui.KeyEnter)
	if !h.a.askLogout {
		t.Fatal("Enter 未激活退出登录菜单项")
	}
	h.tt.Frame()
	if !h.tt.HasText("退出登录确认") {
		t.Fatalf("退出确认未打开: texts %q", h.tt.Texts())
	}
}

func TestShellAccountMenuShowsLogoutOnClick(t *testing.T) {
	h := newHarness(t)
	_ = h.store.Save(context.Background(), h.tokens)
	h.a.Start()
	h.runAll()
	h.tt.SetSize(960, 640)
	h.tt.Frame()
	if h.tt.HasText("退出登录") {
		t.Fatal("账号菜单未打开时不应显示退出登录")
	}
	if err := h.tt.Click("账号菜单"); err != nil {
		t.Fatal(err)
	}
	if !h.tt.HasText("个人信息") || !h.tt.HasText("退出登录") {
		t.Fatalf("账号菜单缺少操作项: %q", h.tt.Texts())
	}
	if err := h.tt.Click("退出登录"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if !h.a.askLogout || !h.tt.HasText("退出登录确认") {
		t.Fatalf("退出菜单项未打开确认框: %q", h.tt.Texts())
	}
}

func newShellTester(t *testing.T, dark bool, width, height int) *ui.Tester {
	t.Helper()
	h := newHarness(t)
	_ = h.store.Save(context.Background(), h.tokens)
	h.a.Start()
	h.runAll()
	if h.a.phase != PhaseAuthenticated {
		t.Fatalf("外壳快照前置失败: phase = %v", h.a.phase)
	}
	h.tt.SetDark(dark)
	h.tt.SetSize(width, height)
	h.tt.Frame()
	return h.tt
}

func assertShellLayout(t *testing.T, tt *ui.Tester, width, height int) {
	t.Helper()
	nav, ok := tt.AccessByRole(ui.RoleNavigation, "主导航")
	if !ok {
		t.Fatalf("侧栏导航语义缺失: access %+v", tt.AccessAll())
	}
	if nav.Bounds.W != 220 || nav.Bounds.H <= 0 {
		t.Fatalf("侧栏尺寸 = %+v, want 宽 220 且高度非零", nav.Bounds)
	}
	main, ok := tt.AccessByRole(ui.RoleMain, "页面内容")
	if !ok || main.Bounds.W <= 0 || main.Bounds.H <= 0 {
		t.Fatalf("右侧内容区缺失或尺寸为零: access=%+v bounds=%+v", ok, main.Bounds)
	}
	if main.Bounds.X < nav.Bounds.X+nav.Bounds.W || main.Bounds.X+main.Bounds.W > float32(width) {
		t.Fatalf("右侧内容区未占满剩余空间: nav=%+v main=%+v window=%dx%d", nav.Bounds, main.Bounds, width, height)
	}
	for _, text := range []string{
		"演示数据：本地内存种子账号，不会发送任何网络请求",
		"可用积分余额",
	} {
		rect, ok := tt.Find(text)
		if !ok || rect.W <= 0 || rect.H <= 0 || rect.X < main.Bounds.X || rect.X+rect.W > float32(width) {
			t.Fatalf("右侧关键内容 %q 不可见或越界: rect=%+v main=%+v", text, rect, main.Bounds)
		}
	}
	if badge, ok := tt.Find("Pro"); !ok || badge.X < nav.Bounds.X || badge.X+badge.W > nav.Bounds.X+nav.Bounds.W {
		t.Fatalf("账号徽标横跨侧栏: badge=%+v nav=%+v", badge, nav.Bounds)
	}
	account, ok := tt.AccessByRole(ui.RoleMenuButton, "账号菜单")
	if !ok || !account.Focusable || account.Bounds.W <= 0 || account.Bounds.H <= 0 {
		t.Fatalf("账号菜单不是可聚焦的有名字按钮: access=%+v", account)
	}
	if account.Bounds.X < nav.Bounds.X || account.Bounds.X+account.Bounds.W > nav.Bounds.X+nav.Bounds.W ||
		account.Bounds.Y+account.Bounds.H > float32(height) {
		t.Fatalf("账号菜单未留在侧栏底部: account=%+v nav=%+v", account.Bounds, nav.Bounds)
	}
	if tt.HasText("退出登录") {
		t.Fatal("账号菜单未打开时不应显示退出登录")
	}
}
