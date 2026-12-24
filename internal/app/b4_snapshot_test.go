package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
)

// TestB4Snapshots 生成深浅色、默认/最小窗口、编辑/危险确认以及假密钥一次性弹窗快照。
// FLOW_ROUTER_SNAPSHOTS_DIR 未设置时跳过；不访问真实网关或用户目录。
func TestB4Snapshots(t *testing.T) {
	dir := os.Getenv("FLOW_ROUTER_SNAPSHOTS_DIR")
	if dir == "" {
		t.Skip("FLOW_ROUTER_SNAPSHOTS_DIR 未设置，跳过 B4 快照渲染")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dark := range []bool{false, true} {
		for _, size := range []struct{ width, height int }{{1200, 780}, {960, 640}} {
			h := newB4SnapshotHarness(t, dark, size.width, size.height)
			theme := "light"
			if dark {
				theme = "dark"
			}
			prefix := fmt.Sprintf("b4-%s-%dx%d", theme, size.width, size.height)
			writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-apikeys.png"))
			if size.width == 1200 {
				h.a.apiKeyPage.plaintext = "fk-DEMO-ONLY-NOT-A-REAL-KEY"
				h.a.apiKeyPage.view.SecretOpen = true
				h.tt.Frame()
				secret, ok := h.tt.AccessByRole(ui.RoleTextField, "API Key 明文")
				if !ok || secret.Value != "fk-DEMO-ONLY-NOT-A-REAL-KEY" {
					t.Fatalf("假密钥弹窗未渲染: access=%+v texts=%q", secret, h.tt.Texts())
				}
				writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-secret.png"))
			}
			if size.width == 960 {
				h.a.openEditAPIKey("key-prod")
				h.tt.Frame()
				writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-edit.png"))
				h.a.closeEditAPIKey()
				h.a.askDeleteAPIKey("key-prod")
				h.tt.Frame()
				writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-confirm.png"))
				h.a.cancelAPIKeyConfirm()
				h.a.apiKeyPage.plaintext = "fk-DEMO-ONLY-NOT-A-REAL-KEY"
				h.a.apiKeyPage.view.SecretOpen = true
				h.tt.Frame()
				secret, ok := h.tt.AccessByRole(ui.RoleTextField, "API Key 明文")
				if !ok || secret.Value != "fk-DEMO-ONLY-NOT-A-REAL-KEY" {
					t.Fatalf("最小窗口假密钥弹窗未渲染: access=%+v texts=%q", secret, h.tt.Texts())
				}
				writeB3Snapshot(t, h.tt, filepath.Join(dir, prefix+"-secret.png"))
			}
		}
	}
}

func TestB4MinimumWindowKeepsControlsInMainAndScrollable(t *testing.T) {
	h := newB4SnapshotHarness(t, false, 960, 640)
	main, ok := h.tt.AccessByRole(ui.RoleMain, "页面内容")
	if !ok {
		t.Fatal("minimum window lost main content region")
	}
	action, ok := h.tt.Find("同步到 Agent")
	if !ok || action.X < main.Bounds.X || action.X+action.W > main.Bounds.X+main.Bounds.W || action.Y < main.Bounds.Y || action.Y+action.H > 640 {
		t.Fatalf("row action overflowed minimum main area: rect=%+v main=%+v", action, main.Bounds)
	}
	// 自适应高度后最小窗口不再依赖页面级滚动：数据区（密钥列表）自身
	// 滚动，四条密钥的记录必须都能滚动到达，而不是溢出主区域。
	// HasText 对裁剪区文本同样为真，可见性必须用非空矩形判断。
	rowVisible := func() bool {
		rect, ok := h.tt.Find("已撤销项目")
		return ok && rect.H > 0 && rect.Y+rect.H <= 640
	}
	if rowVisible() {
		t.Fatal("probe assumption broken: revoked row already fully visible at minimum window")
	}
	h.tt.Scroll(600, 320, 0, 520)
	h.tt.Frame()
	if !rowVisible() && h.a.apiKeyPage.view.Scroll.Y <= 0 {
		t.Fatalf("minimum API key page: revoked row unreachable, scroll=%+v", h.a.apiKeyPage.view.Scroll)
	}
}

func newB4SnapshotHarness(t *testing.T, dark bool, width, height int) *harness {
	t.Helper()
	h := newHarness(t)
	h.a.router.Transition = ui.TransitionNone
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	h.now = time.Date(2026, 11, 29, 12, 0, 0, 0, loc)
	limit := "100.25"
	last := h.now.Add(-25 * time.Minute)
	keys := []apikey.Key{
		{KeyID: "key-prod", Name: "生产环境", Description: "服务端调用与自动化工作流", KeyPrefix: "fk-pr****", CreditLimit: &limit, CreditUsed: "12.5", ExpireAt: h.now.AddDate(0, 0, 30), Status: apikey.StatusActive, LastUsedAt: &last, CreatedAt: h.now.AddDate(0, 0, -20), PlatformGroupIDs: []string{"g1", "g2"}},
		{KeyID: "key-trial", Name: "体验与测试", Description: "仅用于开发验证", KeyPrefix: "fk-te****", CreditUsed: "8.125", ExpireAt: h.now.AddDate(0, 0, 7), Status: apikey.StatusActive, CreatedAt: h.now.AddDate(0, 0, -3), PlatformGroupIDs: []string{"g2"}},
		{KeyID: "key-old", Name: "旧项目", Description: "已到期", KeyPrefix: "fk-ol****", CreditLimit: &limit, CreditUsed: "100.25", ExpireAt: h.now.AddDate(0, 0, -1), Status: apikey.StatusActive, CreatedAt: h.now.AddDate(0, -3, 0), PlatformGroupIDs: []string{"g1"}},
		{KeyID: "key-revoked", Name: "已撤销项目", Description: "保留元数据用于审计", KeyPrefix: "fk-re****", CreditUsed: "3", ExpireAt: h.now.AddDate(0, 0, 60), Status: apikey.StatusRevoked, CreatedAt: h.now.AddDate(0, -4, 0), PlatformGroupIDs: []string{}},
	}
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) { return keys, nil }
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		return []catalog.Model{{ModelKey: "flow-gpt", Groups: []catalog.Group{
			{PlatformGroupID: "g1", GroupCode: "premium", GroupName: "优选线路"},
			{PlatformGroupID: "g2", GroupCode: "stable", GroupName: "稳定线路"},
		}}}, nil
	}
	_ = h.store.Save(context.Background(), h.tokens)
	h.a.Start()
	h.runAll()
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	if h.a.apiKeyPage.keys.Status() != StatusReady || !h.tt.HasText("生产环境") {
		t.Fatalf("B4 snapshot preload failed: %v %q", h.a.apiKeyPage.keys.Err(), h.tt.Texts())
	}
	h.tt.SetDark(dark)
	h.tt.SetSize(width, height)
	// 快照代表生产：装配固定应用语言为简体中文，Tester 默认无语言。
	h.tt.SetLocale("zh-Hans")
	h.tt.Frame()
	assertB4ShellLayout(t, h.tt, width, height)
	return h
}

func assertB4ShellLayout(t *testing.T, tt *ui.Tester, width, height int) {
	t.Helper()
	nav, ok := tt.AccessByRole(ui.RoleNavigation, "主导航")
	if !ok || nav.Bounds.W != 220 || nav.Bounds.H <= 0 {
		t.Fatalf("B4 sidebar invalid: %+v", nav)
	}
	main, ok := tt.AccessByRole(ui.RoleMain, "页面内容")
	if !ok || main.Bounds.W <= 0 || main.Bounds.X < nav.Bounds.X+nav.Bounds.W || main.Bounds.X+main.Bounds.W > float32(width) {
		t.Fatalf("B4 main area invalid: %+v", main)
	}
	for _, text := range []string{"创建密钥", "全部密钥", "生产环境"} {
		rect, found := tt.Find(text)
		if !found || rect.W <= 0 || rect.H <= 0 || rect.X < main.Bounds.X || rect.X+rect.W > float32(width) || rect.Y+rect.H > float32(height) {
			t.Fatalf("B4 key content %q invalid: rect=%+v main=%+v", text, rect, main.Bounds)
		}
	}
	account, ok := tt.AccessByRole(ui.RoleMenuButton, "账号菜单")
	if !ok || !account.Focusable || account.Bounds.Y+account.Bounds.H > float32(height) {
		t.Fatalf("B4 account menu control invalid: %+v", account)
	}
}
