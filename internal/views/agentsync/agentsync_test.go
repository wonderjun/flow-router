package agentsync

import (
	"errors"
	"testing"
	"time"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"

	"github.com/egoist/mygo/ui"
)

func TestAgentSyncViewShowsGlobalTargetAndHidesSandboxCopy(t *testing.T) {
	model := Model{
		DataReady: true,
		Keys: []apikey.Key{{
			KeyID: "key-1", Name: "Default", KeyPrefix: "fk-ab****", Status: apikey.StatusActive,
			ExpireAt: time.Now().Add(time.Hour), PlatformGroupIDs: []string{"g1"},
		}},
		Models: []catalog.Model{{ModelKey: "m1", ModelName: "Model One"}, {ModelKey: "m2", ModelName: "Model Two"}},
		Targets: []Target{{
			Agent: 2, Kind: "codex", Path: "/tmp/home/.codex/config.toml", Known: true, Exists: true,
		}},
		RequestHint: "该密钥明文不在本机，无法同步到 Agent",
	}
	state := &State{KeyID: "key-1", Agents: []int{2}, ModelIDs: []string{"m1", "m2"}}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, state, Actions{})
	}, 1200, 900)
	tt.Frame()

	for _, want := range []string{"codex：/tmp/home/.codex/config.toml · 目标配置已存在", "通过 /model 切换", "该密钥明文不在本机"} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected text %q", want)
		}
	}
	for _, name := range []string{"jushu", "workbuddy", "codex"} {
		info, ok := tt.AccessByRole(ui.RoleCheckBox, name)
		if !ok {
			t.Fatalf("agent checkbox %q missing", name)
		}
		if info.Checked != (name == "codex") {
			t.Fatalf("agent checkbox %q checked=%v, want %v", name, info.Checked, name == "codex")
		}
	}
	for _, retired := range []string{"沙箱", "CodeBuddy", "演示", "选择项目目录", "项目沙箱", "用户沙箱", "安全边界", "目标路径："} {
		if tt.HasText(retired) {
			t.Fatalf("retired copy still rendered: %q", retired)
		}
	}
}

func TestAgentSyncViewRendersConflictsHistoryAndNoSecret(t *testing.T) {
	const secret = "sk-view-must-never-show-this"
	model := Model{
		DataReady: true,
		Targets: []Target{{
			Agent: 1, Kind: "workbuddy", Path: "/tmp/home/.workbuddy/models.json",
			Preview: &ports.AgentPreview{
				Path: "/tmp/home/.workbuddy/models.json", Revision: "r1",
				Added: []string{"m1"}, Conflicts: []string{"foreign-id"},
			},
		}},
		RequestValid: true, CanPlan: true, CanApply: true,
		History: []Record{{
			At: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC), KeyID: "key-1", Agent: "workbuddy",
			Path: "/tmp/home/.workbuddy/models.json", Updated: 1,
		}},
	}
	state := &State{Agents: []int{1}}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, state, Actions{})
	}, 1200, 900)
	tt.Frame()
	for _, want := range []string{"foreign-id", "冲突项（默认保留）：foreign-id", "允许覆盖 workbuddy 的未托管配置项", "workbuddy"} {
		if !tt.HasText(want) {
			t.Fatalf("expected text %q missing", want)
		}
	}
	if tt.HasText("最近写入结果") || tt.HasText(secret) {
		t.Fatal("retired result card or plaintext rendered in view")
	}
}

func TestAgentSyncViewBackfillsMissingSecret(t *testing.T) {
	key := apikey.Key{
		KeyID: "key-1", Name: "default", KeyPrefix: "fk-tg4H****", Status: apikey.StatusActive,
		ExpireAt: time.Now().Add(time.Hour), PlatformGroupIDs: []string{"g1"},
	}
	model := Model{
		DataReady: true, Keys: []apikey.Key{key}, Key: &key,
		Models:      []catalog.Model{{ModelKey: "m1", ModelName: "Model One"}},
		RequestHint: "该密钥明文不在本机，无法同步到 Agent", SecretMissing: true,
	}
	state := &State{KeyID: "key-1", ModelIDs: []string{"m1"}}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, state, Actions{})
	}, 1200, 900)
	tt.Frame()

	for _, want := range []string{"补录后即可同步", "保存明文", "新建密钥"} {
		if !tt.HasText(want) {
			t.Fatalf("missing backfill text %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText(model.RequestHint) || tt.HasText("无法同步到 Agent") {
		t.Fatalf("RequestHint must be replaced by backfill controls when SecretMissing=true: %q", tt.Texts())
	}

	model.SecretMissing = false
	tt.Frame()
	if tt.HasText("保存明文") || !tt.HasText(model.RequestHint) {
		t.Fatalf("SecretMissing=false should render RequestHint without backfill controls: %q", tt.Texts())
	}

	model.SecretMissing = true
	model.Key = nil
	tt.Frame()
	if tt.HasText("保存明文") {
		t.Fatalf("nil Key must not render backfill controls: %q", tt.Texts())
	}
}

func TestAgentSyncViewMultiAgentCheckboxesAndInspectRows(t *testing.T) {
	model := Model{
		DataReady: true,
		Models:    []catalog.Model{{ModelKey: "m1", ModelName: "Model One"}},
		Targets: []Target{
			{Agent: 0, Kind: "jushu", Path: "/p/jushu.json", Known: true, Exists: true},
			{Agent: 1, Kind: "workbuddy", InspectLoading: true},
		},
	}
	state := &State{Agents: []int{0}, ModelIDs: []string{"m1"}}
	var calls []string
	actions := Actions{SelectAgent: func(agent int, selected bool) {
		calls = append(calls, string(rune('0'+agent))+":"+map[bool]string{true: "1", false: "0"}[selected])
	}}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, state, actions)
	}, 1200, 1000)
	tt.Frame()

	for _, want := range []string{"jushu：/p/jushu.json · 目标配置已存在", "workbuddy：正在检查…"} {
		if !tt.HasText(want) {
			t.Fatalf("missing inspect row %q: %q", want, tt.Texts())
		}
	}

	model.Targets[1] = Target{Agent: 1, Kind: "workbuddy", Path: "/p/workbuddy.json", Known: true, Exists: false}
	model.Targets = append(model.Targets, Target{Agent: 2, Kind: "codex", InspectErr: errors.New("读取目录失败")})
	tt.Frame()
	for _, want := range []string{"workbuddy：/p/workbuddy.json · 目标配置不存在", "codex：检查失败：读取目录失败"} {
		if !tt.HasText(want) {
			t.Fatalf("missing inspect row %q: %q", want, tt.Texts())
		}
	}

	if err := tt.Click("workbuddy"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("jushu"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(calls) != 2 || calls[0] != "1:1" || calls[1] != "0:0" {
		t.Fatalf("SelectAgent callback args = %v, want [1:1 0:0]", calls)
	}
}

func TestAgentSyncViewNoAgentWarningAndDisabledButtons(t *testing.T) {
	model := Model{
		DataReady: true, CanPlan: false, CanApply: false,
		Models: []catalog.Model{{ModelKey: "m1", ModelName: "M1"}, {ModelKey: "m2", ModelName: "M2"}},
	}
	state := &State{Agents: nil, ModelIDs: []string{"m1", "m2"}}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, state, Actions{})
	}, 1200, 1000)
	tt.Frame()

	if !tt.HasText("请选择至少一个目标 Agent。") || tt.HasText("通过 /model 切换") {
		t.Fatalf("empty selection warning/codex hint mismatch: %q", tt.Texts())
	}
	for _, label := range []string{"生成预览", "确认写入…"} {
		btn, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok || !btn.Disabled {
			t.Fatalf("button %q must exist and be disabled: ok=%v disabled=%v", label, ok, btn.Disabled)
		}
	}

	state.Agents = []int{2}
	tt.Frame()
	if !tt.HasText("通过 /model 切换") {
		t.Fatal("codex hint missing when codex checked with multiple models")
	}
}

func TestAgentSyncViewPerTargetConflictOverwriteAndResults(t *testing.T) {
	model := Model{
		DataReady: true, CanPlan: true,
		Targets: []Target{
			{
				Agent: 0, Kind: "jushu", Path: "/p/jushu.json", Known: true,
				Preview:          &ports.AgentPreview{Path: "/p/jushu.json", Revision: "r1", Added: []string{"m1"}, Conflicts: []string{"j-foreign"}},
				OverwriteAllowed: true,
			},
			{
				Agent: 1, Kind: "workbuddy", Path: "/p/workbuddy.json", Known: true,
				Preview: &ports.AgentPreview{Path: "/p/workbuddy.json", Revision: "r2", Conflicts: []string{"w-foreign"}},
				Skipped: "存在未托管冲突项且未勾选覆盖，本次未写入。",
			},
			{
				Agent: 2, Kind: "codex", Path: "/p/config.toml", Known: true,
				Result: &ports.AgentSyncResult{Path: "/p/config.toml", BackupPath: "/p/config.toml.bak", Added: 2, Updated: 3, Removed: 4},
			},
		},
	}
	state := &State{Agents: []int{0, 1, 2}, Overwrite: map[int]bool{0: true}}
	var gotAgent int
	var gotAllowed bool
	actions := Actions{AllowOverwrite: func(agent int, allowed bool) {
		gotAgent, gotAllowed = agent, allowed
	}}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, state, actions)
	}, 1200, 1200)
	tt.Frame()

	for _, want := range []string{
		"冲突项（默认保留）：j-foreign", "冲突项（默认保留）：w-foreign",
		"存在未托管冲突项且未勾选覆盖，本次未写入。", "codex：/p/config.toml",
		"已写入 · 新增 2 · 更新 3 · 删除 4", "备份路径：/p/config.toml.bak",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing block text %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("最近写入结果") {
		t.Fatal("retired standalone result card still rendered")
	}
	jbox, ok := tt.AccessByRole(ui.RoleCheckBox, "允许覆盖 jushu 的未托管配置项")
	if !ok || !jbox.Checked {
		t.Fatalf("jushu overwrite checkbox should be checked: %+v", jbox)
	}
	wbox, ok := tt.AccessByRole(ui.RoleCheckBox, "允许覆盖 workbuddy 的未托管配置项")
	if !ok || wbox.Checked {
		t.Fatalf("workbuddy overwrite checkbox should be unchecked: %+v", wbox)
	}
	if err := tt.Click("允许覆盖 workbuddy 的未托管配置项"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if gotAgent != 1 || !gotAllowed {
		t.Fatalf("AllowOverwrite args = (%d, %v), want (1, true)", gotAgent, gotAllowed)
	}
}

func TestAgentSyncViewConfirmListsMultipleAndSkippedAgents(t *testing.T) {
	model := Model{
		DataReady: true, CanPlan: true, CanApply: true,
		Targets: []Target{
			{
				Agent: 0, Kind: "jushu", Path: "/p/jushu.json",
				Preview: &ports.AgentPreview{Path: "/p/jushu.json", Revision: "r1", Added: []string{"m1"}, Removed: []string{"old-managed"}},
			},
			{
				Agent: 1, Kind: "workbuddy", Path: "/p/workbuddy.json",
				Preview: &ports.AgentPreview{Path: "/p/workbuddy.json", Revision: "r2", Updated: []string{"m2"}, Conflicts: []string{"w-foreign"}},
			},
			{
				Agent: 2, Kind: "codex", Path: "/p/config.toml", OverwriteAllowed: true,
				Preview: &ports.AgentPreview{Path: "/p/config.toml", Revision: "r3", Updated: []string{"m3"}, Conflicts: []string{"c-foreign"}},
			},
		},
	}
	state := &State{Agents: []int{0, 1, 2}, ConfirmOpen: true}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, state, Actions{})
	}, 1200, 1000)
	tt.Frame()

	for _, want := range []string{
		"确认写入全局配置",
		"jushu → /p/jushu.json：新增 1 · 更新 0 · 删除 1",
		"codex → /p/config.toml：新增 0 · 更新 1 · 删除 0",
		"workbuddy：本次跳过（存在未托管冲突项且未勾选覆盖）",
		"本次删除：old-managed", "覆盖冲突：c-foreign",
		"删除与覆盖后果已在预览中逐项列出",
	} {
		if !tt.HasText(want) {
			t.Fatalf("confirm modal missing %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("workbuddy →") || tt.HasText("覆盖冲突：w-foreign") {
		t.Fatalf("skipped target listed as writing or overwriting: %q", tt.Texts())
	}
}

func TestAgentSyncViewPreviewModalAndViewConfigButton(t *testing.T) {
	const plain = "sk-view-real-api-key-plaintext-12345"
	tomlContent := "model = \"m1\"\nmodel_provider = \"flow\"\n"
	authContent := "{\n  \"OPENAI_API_KEY\": \"" + plain + "\"\n}\n"
	jushuContent := "{\n  \"apiKey\": \"" + plain + "\"\n}\n"
	model := Model{
		DataReady: true, CanPlan: true,
		Targets: []Target{
			{
				Agent: 0, Kind: "jushu", Path: "/p/.jushu/models.json", Known: true,
				Preview: &ports.AgentPreview{
					Path: "/p/.jushu/models.json", Revision: "r1", Updated: []string{"flow"},
					Files: []ports.AgentPreviewFile{{Path: "/p/.jushu/models.json", Language: "json", Content: jushuContent}},
				},
			},
			{
				Agent: 2, Kind: "codex", Path: "/p/.codex/config.toml", Known: true,
				Preview: &ports.AgentPreview{
					Path: "/p/.codex/config.toml", Revision: "r2", Updated: []string{"model"},
					Files: []ports.AgentPreviewFile{
						{Path: "/p/.codex/config.toml", Language: "toml", Content: tomlContent},
						{Path: "/p/.codex/auth.json", Language: "json", Content: authContent},
					},
				},
			},
		},
	}
	state := &State{Agents: []int{0, 2}, PreviewOpen: false}
	var showCalls, closeCalls int
	actions := Actions{
		ShowPreview:  func() { showCalls++; state.PreviewOpen = true },
		ClosePreview: func() { closeCalls++; state.PreviewOpen = false },
	}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, state, actions)
	}, 1200, 1200)
	tt.Frame()

	// PreviewOpen=false：不渲染弹窗；有 Files 的目标块显示「查看配置」。
	if tt.HasText("配置预览") || tt.HasText(jushuContent) || tt.HasText(authContent) {
		t.Fatalf("preview modal must not render when PreviewOpen=false: %q", tt.Texts())
	}
	btn, ok := tt.AccessByRole(ui.RoleButton, "查看配置")
	if !ok || btn.Disabled {
		t.Fatalf("target with Files must show enabled secondary button 查看配置: ok=%v info=%+v", ok, btn)
	}
	if err := tt.Click("查看配置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if showCalls != 1 {
		t.Fatalf("ShowPreview calls = %d, want 1", showCalls)
	}

	// PreviewOpen=true：标题、按 target 顺序的各文件路径行与原文片段、关闭按钮。
	state.PreviewOpen = true
	tt.Frame()
	for _, want := range []string{
		"配置预览",
		"jushu：/p/.jushu/models.json", jushuContent,
		"codex：/p/.codex/config.toml", tomlContent,
		"codex：/p/.codex/auth.json", authContent,
	} {
		if !tt.HasText(want) {
			t.Fatalf("preview modal missing %q: %q", want, tt.Texts())
		}
	}
	if !tt.HasText(plain) {
		t.Fatal("preview modal is expected to render plaintext inside file.Content")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "关闭"); !ok {
		t.Fatal("preview modal missing 关闭 button")
	}
	if err := tt.Click("关闭"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if closeCalls != 1 || state.PreviewOpen {
		t.Fatalf("ClosePreview must run once and close state, calls=%d open=%v", closeCalls, state.PreviewOpen)
	}

	// 背景点击/Escape 关闭（Dismissed）也走 ClosePreview。
	state.PreviewOpen = true
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if closeCalls != 2 || state.PreviewOpen || tt.HasText("配置预览") {
		t.Fatalf("Dismissed (Escape) must invoke ClosePreview and close modal, calls=%d open=%v", closeCalls, state.PreviewOpen)
	}
}
