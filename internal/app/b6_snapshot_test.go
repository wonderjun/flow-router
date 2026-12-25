package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/ports"
)

// TestB6Snapshots 生成深浅色、默认/最小窗口、选中、冲突阻断、写入结果与失败快照。
// FLOW_ROUTER_SNAPSHOTS_DIR 未设置时跳过；只使用内存端口替身。
func TestB6Snapshots(t *testing.T) {
	dir := os.Getenv("FLOW_ROUTER_SNAPSHOTS_DIR")
	if dir == "" {
		t.Skip("FLOW_ROUTER_SNAPSHOTS_DIR 未设置，跳过 B6 快照渲染")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dark := range []bool{false, true} {
		theme := "light"
		if dark {
			theme = "dark"
		}
		h := newB6SnapshotHarness(t, dark, 1200, 780)
		prefix := filepath.Join(dir, "b6-"+theme)
		b6Choose(t, h, "key-1", "chat-g1", "chat-both")
		h.tt.Frame()
		writeB3Snapshot(t, h.tt, prefix+"-1200x780-selected.png")

		h.tt.SetSize(960, 640)
		h.tt.Frame()
		assertB6ShellLayout(t, h.tt, 960, 640)
		writeB3Snapshot(t, h.tt, prefix+"-960x640-selected.png")
		// 最小窗口必须能滚动到最后一行开关。
		for i := 0; i < 8; i++ {
			h.tt.Scroll(850, 480, 0, 520)
			h.tt.Frame()
		}
		sw, ok := h.tt.AccessByRole(ui.RoleSwitch, "ZCode")
		if !ok || sw.Bounds.Y+sw.Bounds.H < 0 || sw.Bounds.Y > 640 || h.a.agentSyncPage.view.Scroll.Y <= 0 {
			t.Fatalf("minimum B6 page cannot reach last row switch: switch=%+v scroll=%+v", sw, h.a.agentSyncPage.view.Scroll)
		}
		writeB3Snapshot(t, h.tt, prefix+"-960x640-bottom.png")

		h.tt.SetSize(1200, 780)
		h.target.InspectFunc = b6SnapshotInspect(true)
		h.target.PlanFunc = b6SnapshotPlan
		h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
			return ports.AgentSyncResult{Path: "/demo/agent-home/.workbuddy/models.json", BackupPath: "/demo/agent-home/.workbuddy/models.json.bak", Added: 1, Updated: 1, Removed: 1}, nil
		}
		h.a.refreshAgentSync()
		h.runAll()
		// 第一次打开 WorkBuddy：存在未托管冲突且未勾选覆盖，写入被阻断在行内。
		h.a.toggleAgentSyncAgent(1, true)
		h.runAll()
		h.tt.Frame()
		if !h.tt.HasText("冲突项（默认保留）：foreign-model-id") {
			t.Fatalf("conflict block snapshot precondition missing: %q", h.tt.Texts())
		}
		b6ScrollTextIntoView(t, h, "冲突项（默认保留）：foreign-model-id")
		writeB3Snapshot(t, h.tt, prefix+"-1200x780-conflicts.png")

		// 勾选允许覆盖后重新打开同一开关：同流水线写入并登记连接。
		h.a.setAgentSyncOverwrite(1, true)
		h.a.toggleAgentSyncAgent(1, true)
		h.runAll()
		h.tt.Frame()
		if _, ok := h.a.agentSyncPage.connections[ports.AgentWorkbuddy]; !ok {
			t.Fatal("overwrite re-toggle did not register WorkBuddy connection")
		}
		b6ScrollTextIntoView(t, h, "已写入 · 新增 1 · 更新 1 · 删除 1")
		writeB3Snapshot(t, h.tt, prefix+"-1200x780-result.png")

		failed := newB6SnapshotHarness(t, dark, 1200, 780)
		b6Choose(t, failed, "key-1", "chat-g1")
		failed.target.InspectFunc = b6SnapshotInspect(true)
		failed.target.PlanFunc = b6SnapshotPlan
		failed.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
			return ports.AgentSyncResult{}, errors.New("演示原子写失败")
		}
		failed.a.refreshAgentSync()
		failed.runAll()
		failed.a.toggleAgentSyncAgent(1, true)
		failed.runAll()
		failed.a.setAgentSyncOverwrite(1, true)
		failed.a.toggleAgentSyncAgent(1, true)
		failed.runAll()
		failed.tt.Frame()
		b6ScrollTextIntoView(t, failed, "写入失败，未自动重试：演示原子写失败")
		writeB3Snapshot(t, failed.tt, prefix+"-1200x780-failure.png")
	}
}

func b6SnapshotPlan(_ context.Context, request ports.AgentSyncRequest) (ports.AgentPreview, error) {
	added := make([]string, 0, len(request.Models))
	var updated []string
	for _, model := range request.Models {
		if model.ModelKey == "chat-both" {
			updated = []string{model.ModelKey}
		} else {
			added = append(added, model.ModelKey)
		}
	}
	path := "/demo/agent-home/.jushu/models.json"
	if request.Location.Agent == ports.AgentWorkbuddy {
		path = "/demo/agent-home/.workbuddy/models.json"
	}
	return ports.AgentPreview{
		Path: path, Revision: "snapshot-revision",
		Added: added, Updated: updated, Removed: []string{"retired-managed"},
		Conflicts: []string{"foreign-model-id"}, AvailableModelsChanged: true,
	}, nil
}

func b6SnapshotInspect(exists bool) func(context.Context, ports.AgentLocation) (ports.AgentTargetStatus, error) {
	return func(_ context.Context, location ports.AgentLocation) (ports.AgentTargetStatus, error) {
		path := "/demo/agent-home/.jushu/models.json"
		switch location.Agent {
		case ports.AgentWorkbuddy:
			path = "/demo/agent-home/.workbuddy/models.json"
		case ports.AgentCodex:
			path = "/demo/agent-home/.codex/config.toml"
		}
		return ports.AgentTargetStatus{Path: path, Exists: exists}, nil
	}
}

func newB6SnapshotHarness(t *testing.T, dark bool, width, height int) *harness {
	t.Helper()
	h := startB6(t)
	h.tt.SetDark(dark)
	h.tt.SetSize(width, height)
	// 快照代表生产：装配固定应用语言为简体中文，Tester 默认无语言。
	h.tt.SetLocale("zh-Hans")
	h.tt.Frame()
	return h
}

func assertB6ShellLayout(t *testing.T, tt *ui.Tester, width, height int) {
	t.Helper()
	nav, ok := tt.AccessByRole(ui.RoleNavigation, "主导航")
	if !ok || nav.Bounds.W != 220 || nav.Bounds.Y+nav.Bounds.H > float32(height) {
		t.Fatalf("B6 sidebar invalid: %+v", nav)
	}
	main, ok := tt.AccessByRole(ui.RoleMain, "页面内容")
	if !ok || main.Bounds.X < nav.Bounds.X+nav.Bounds.W || main.Bounds.X+main.Bounds.W > float32(width) || main.Bounds.Y+main.Bounds.H > float32(height) {
		t.Fatalf("B6 main invalid: %+v nav=%+v", main, nav)
	}
	if !tt.HasText("Agent 同步") || tt.HasText("沙箱安全边界") || tt.HasText("选择项目目录") {
		t.Fatalf("B6 global sync header or retired sandbox copy mismatch: %q", tt.Texts())
	}
}

func b6ScrollTextIntoView(t *testing.T, h *harness, text string) {
	t.Helper()
	for i := 0; i < 8; i++ {
		rect, ok := h.tt.Find(text)
		if ok && rect.Y >= 0 && rect.Y+rect.H <= 780 {
			return
		}
		h.tt.Scroll(850, 480, 0, 420)
		h.tt.Frame()
	}
	t.Fatalf("cannot scroll to %q: texts=%q scroll=%+v", text, h.tt.Texts(), h.a.agentSyncPage.view.Scroll)
}
