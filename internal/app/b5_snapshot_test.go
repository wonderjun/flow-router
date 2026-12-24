package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/billing"
	"flow-router/internal/domain/member"
)

// TestB5Snapshots 生成个人信息、订阅与改密弹窗在深浅色、默认/最小窗口下的
// 确定快照。FLOW_ROUTER_SNAPSHOTS_DIR 未设置时跳过；只使用内存桩与假密码。
func TestB5Snapshots(t *testing.T) {
	dir := os.Getenv("FLOW_ROUTER_SNAPSHOTS_DIR")
	if dir == "" {
		t.Skip("FLOW_ROUTER_SNAPSHOTS_DIR 未设置，跳过 B5 快照渲染")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dark := range []bool{false, true} {
		for _, size := range []struct{ width, height int }{{1200, 780}, {960, 640}} {
			h := newB5SnapshotHarness(t, dark, size.width, size.height)
			theme := "light"
			if dark {
				theme = "dark"
			}
			prefix := fmt.Sprintf("b5-%s-%dx%d", theme, size.width, size.height)
			h.a.navigate(RouteProfile)
			h.runAll()
			writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-profile.png"))
			h.a.openProfilePassword()
			h.a.profilePage.view.Password.OldPassword = "old-password-demo-only"
			h.a.profilePage.view.Password.NewPassword = "new-password-demo-only"
			h.a.profilePage.view.Password.Confirm = "new-password-demo-only"
			h.tt.Frame()
			assertB5PasswordDialogFits(t, h.tt, size.width, size.height)
			writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-password.png"))
			h.a.closeProfilePassword()
			h.a.navigate(RouteSubscription)
			h.runAll()
			if !h.tt.HasText("Pro") || !h.tt.HasText("升级到 Max") {
				t.Fatalf("subscription snapshot preload failed: %q", h.tt.Texts())
			}
			writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-subscription.png"))
			if size.width == 960 {
				for i := 0; i < 6; i++ {
					h.tt.Scroll(850, 480, 0, 420)
					h.tt.Frame()
					button, ok := h.tt.AccessByRole(ui.RoleButton, "增购 加油包 1000")
					if ok && button.Bounds.Y >= 0 && button.Bounds.Y+button.Bounds.H <= float32(size.height) {
						break
					}
				}
				button, ok := h.tt.AccessByRole(ui.RoleButton, "增购 加油包 1000")
				if !ok || button.Bounds.Y < 0 || button.Bounds.Y+button.Bounds.H > float32(size.height) || h.a.subscriptionPage.view.Scroll.Y <= 0 {
					t.Fatalf("minimum subscription cannot scroll to last CTA: button=%+v scroll=%+v", button, h.a.subscriptionPage.view.Scroll)
				}
				writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-subscription-bottom.png"))
			}
		}
	}
}

func TestB5MinimumWindowsKeepSettingsInsideShell(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h := newB5SnapshotHarness(t, dark, 960, 640)
		nav, ok := h.tt.AccessByRole(ui.RoleNavigation, "主导航")
		if !ok || nav.Bounds.W != 220 {
			t.Fatalf("B5 sidebar invalid: %+v", nav)
		}
		main, ok := h.tt.AccessByRole(ui.RoleMain, "页面内容")
		if !ok || main.Bounds.W <= 0 || main.Bounds.X < nav.Bounds.X+nav.Bounds.W || main.Bounds.X+main.Bounds.W > 960 {
			t.Fatalf("B5 main invalid: nav=%+v main=%+v", nav, main)
		}
		account, ok := h.tt.AccessByRole(ui.RoleMenuButton, "账号菜单")
		if !ok || account.Bounds.Y+account.Bounds.H > 640 || account.Bounds.X < nav.Bounds.X || account.Bounds.X+account.Bounds.W > nav.Bounds.X+nav.Bounds.W {
			t.Fatalf("B5 account menu escaped sidebar: %+v", account)
		}
	}
}

func assertB5PasswordDialogFits(t *testing.T, tt *ui.Tester, width, height int) {
	t.Helper()
	var dialog ui.AccessInfo
	found := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleDialog {
			dialog, found = info, true
			break
		}
	}
	if !found || dialog.Bounds.W <= 0 || dialog.Bounds.H <= 0 || dialog.Bounds.X < 0 || dialog.Bounds.Y < 0 ||
		dialog.Bounds.X+dialog.Bounds.W > float32(width) || dialog.Bounds.Y+dialog.Bounds.H > float32(height) {
		t.Fatalf("B5 password dialog outside window: %+v", dialog)
	}
	for _, label := range []string{"取消", "确认修改"} {
		button, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok || button.Bounds.X < dialog.Bounds.X || button.Bounds.X+button.Bounds.W > dialog.Bounds.X+dialog.Bounds.W ||
			button.Bounds.Y < dialog.Bounds.Y || button.Bounds.Y+button.Bounds.H > dialog.Bounds.Y+dialog.Bounds.H {
			t.Fatalf("B5 password button %q outside dialog: button=%+v dialog=%+v", label, button, dialog)
		}
	}
}

func newB5SnapshotHarness(t *testing.T, dark bool, width, height int) *harness {
	t.Helper()
	h := newHarness(t)
	h.a.router.Transition = ui.TransitionNone
	loc := time.FixedZone("CST", 8*3600)
	h.now = time.Date(2026, 11, 29, 20, 0, 0, 0, loc)
	h.gw.MeFunc = func(context.Context) (member.Profile, error) {
		return member.Profile{
			UserID: "usr-demo", UserName: "demo", Email: "demo@example.com", RegisterTime: h.now.AddDate(0, 0, -120),
			Subscription: &member.Subscription{PlanCode: member.PlanCodePro, PlanName: "Pro", ExpireAt: "2026-12-09 20:00:00"},
		}, nil
	}
	balance, credits, plans, packs := b5SubscriptionData()
	h.gw.BalanceFunc = func(context.Context) (billing.Balance, error) { return balance, nil }
	h.gw.CreditsFunc = func(context.Context) (billing.CreditSummary, error) { return credits, nil }
	h.gw.PlansFunc = func(context.Context) ([]billing.Plan, error) { return plans, nil }
	h.gw.PacksFunc = func(context.Context) ([]billing.Pack, error) { return packs, nil }
	_ = h.store.Save(context.Background(), h.tokens)
	h.a.Start()
	h.runAll()
	h.tt.SetDark(dark)
	h.tt.SetSize(width, height)
	// 快照代表生产：装配固定应用语言为简体中文，Tester 默认无语言。
	h.tt.SetLocale("zh-Hans")
	h.tt.Frame()
	return h
}
