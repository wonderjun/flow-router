package agentsync

import (
	"errors"
	"testing"
	"time"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"

	"github.com/egoist/mygo/ui"
)

func switchTarget(agent int, mut func(*Target)) Target {
	tg := Target{Agent: agent, Kind: "kind-" + string(rune('0'+agent)), Known: true, Path: "/p/cfg"}
	if mut != nil {
		mut(&tg)
	}
	return tg
}

func allAgentTargets() []Target {
	out := make([]Target, 0, 8)
	for i := 0; i < 8; i++ {
		out = append(out, Target{Agent: i, Kind: "k", Known: true, Path: "/p/cfg"})
	}
	return out
}

func TestAgentSyncRowsRenderDisplayNamesSwitchesAndNoWizard(t *testing.T) {
	model := Model{
		DataReady: true, Wired: true,
		Models:  []catalog.Model{{ModelKey: "m1", ModelName: "Model One"}},
		Targets: allAgentTargets(),
	}
	state := &State{ModelIDs: []string{"m1"}}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, state, Actions{})
	}, 1200, 1600)
	tt.Frame()

	for _, want := range []string{"Jushu 聚数", "WorkBuddy", "Codex", "Kimi Code", "OpenCode", "MiniMax Code", "Qoder", "ZCode"} {
		if !tt.HasText(want) {
			t.Fatalf("missing display name %q: %q", want, tt.Texts())
		}
		info, ok := tt.AccessByRole(ui.RoleSwitch, want)
		if !ok {
			t.Fatalf("switch %q missing", want)
		}
		if info.Disabled {
			t.Fatalf("switch %q must be enabled when wired and idle", want)
		}
	}
	// 向导与弹窗退役：三步标题、确认/预览弹窗与历史卡一律不再出现。
	for _, retired := range []string{"1. 选择密钥与模型", "2. 选择 Agent", "3. 预览并确认", "生成预览", "确认写入", "配置预览", "本会话同步记录", "请选择至少一个目标 Agent"} {
		if tt.HasText(retired) {
			t.Fatalf("retired wizard copy still rendered: %q", retired)
		}
	}
	// 未接入且无配置的行副标题。
	if !tt.HasText("未接入") {
		t.Fatalf("missing 未接入 subtitle: %q", tt.Texts())
	}
	// 单选模型不显示 codex 多模型提示。
	if tt.HasText("通过 /model 切换") {
		t.Fatal("codex multi-model hint must not show for a single selected model")
	}
}

func TestAgentSyncRowSubtitlesByState(t *testing.T) {
	targets := allAgentTargets()
	targets[0] = switchTarget(0, func(tg *Target) {
		tg.Connected, tg.ConnectedModels, tg.ConnectedPath = true, 3, "/home/u/.jushu/models.json"
	})
	targets[1] = switchTarget(1, func(tg *Target) { tg.Exists, tg.Path = true, "/home/u/.workbuddy/models.json" })
	targets[2] = switchTarget(2, func(tg *Target) { tg.InspectLoading, tg.Known = true, false })
	targets[3] = switchTarget(3, func(tg *Target) { tg.Known = false; tg.InspectErr = errors.New("读取目录失败") })
	targets[4] = switchTarget(4, func(tg *Target) { tg.Writing, tg.WritingOn = true, true })
	targets[5] = switchTarget(5, func(tg *Target) { tg.Writing = true })
	model := Model{DataReady: true, Wired: true, Targets: targets}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, &State{}, Actions{})
	}, 1200, 1600)
	tt.Frame()

	for _, want := range []string{
		"已接入 · 3 个模型 · /home/u/.jushu/models.json",
		"未接入（检测到已有配置 /home/u/.workbuddy/models.json）",
		"正在检查…", "检查失败：读取目录失败", "正在接入…", "正在移除…",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing subtitle %q: %q", want, tt.Texts())
		}
	}
	// 密钥明文缺失覆盖未接入行的副标题。
	model.SecretMissing = true
	targets[1] = switchTarget(1, func(tg *Target) { tg.Exists, tg.Path = true, "/home/u/.workbuddy/models.json" })
	model.Targets = targets
	tt.Frame()
	if !tt.HasText("密钥明文不在本机") {
		t.Fatalf("missing secret subtitle: %q", tt.Texts())
	}
	// 已接入行仍显示接入状态。
	if !tt.HasText("已接入 · 3 个模型 · /home/u/.jushu/models.json") {
		t.Fatal("connected subtitle must win over secret-missing")
	}
}

func TestAgentSyncSwitchToggleWiringAndDisabledStates(t *testing.T) {
	targets := allAgentTargets()
	targets[0] = switchTarget(0, func(tg *Target) { tg.Connected = true })
	model := Model{DataReady: true, Wired: true, Targets: targets}
	var gotAgent, calls int
	var gotOn bool
	actions := Actions{ToggleAgent: func(agent int, on bool) {
		calls++
		gotAgent, gotOn = agent, on
	}}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, &State{}, actions)
	}, 1200, 1600)
	tt.Frame()

	// jushu 已接入：开关 checked；点击发出关闭动作。
	info, ok := tt.AccessByRole(ui.RoleSwitch, "Jushu 聚数")
	if !ok || !info.Checked {
		t.Fatalf("connected row switch must be checked: %+v ok=%v", info, ok)
	}
	wb, _ := tt.AccessByRole(ui.RoleSwitch, "WorkBuddy")
	if wb.Checked {
		t.Fatal("unconnected row switch must be unchecked")
	}
	// 行内标题与开关 Label 同名，直接点在开关控件的几何中心。
	center := wb.Bounds.X + wb.Bounds.W/2
	centerY := wb.Bounds.Y + wb.Bounds.H/2
	tt.ClickAt(center, centerY)
	tt.Frame()
	if calls != 1 || gotAgent != 1 || !gotOn {
		t.Fatalf("ToggleAgent args = (%d,%v) calls=%d, want (1,true) x1", gotAgent, gotOn, calls)
	}

	// 未装配存储：全部开关禁用且不发出动作。
	model.Wired = false
	tt.Frame()
	info, ok = tt.AccessByRole(ui.RoleSwitch, "WorkBuddy")
	if !ok || !info.Disabled {
		t.Fatalf("unwired switch must be disabled: %+v", info)
	}
	if !tt.HasText("开关状态存储未装配") {
		t.Fatalf("missing unwired hint: %q", tt.Texts())
	}

	// busy 时开关禁用。
	model.Wired = true
	model.Busy = BusyApplying
	tt.Frame()
	info, _ = tt.AccessByRole(ui.RoleSwitch, "WorkBuddy")
	if !info.Disabled {
		t.Fatal("busy must disable switches")
	}
}

func TestAgentSyncRowConflictsOverwriteInline(t *testing.T) {
	targets := allAgentTargets()
	targets[1] = switchTarget(1, func(tg *Target) { tg.Conflicts = []string{"foreign-model-id"} })
	model := Model{DataReady: true, Wired: true, Targets: targets}
	var gotAgent int
	var gotAllowed bool
	actions := Actions{AllowOverwrite: func(agent int, allowed bool) { gotAgent, gotAllowed = agent, allowed }}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, &State{}, actions)
	}, 1200, 1600)
	tt.Frame()

	for _, want := range []string{"冲突项（默认保留）：foreign-model-id", "允许覆盖未托管配置项"} {
		if !tt.HasText(want) {
			t.Fatalf("missing conflict copy %q: %q", want, tt.Texts())
		}
	}
	box, ok := tt.AccessByRole(ui.RoleCheckBox, "允许覆盖未托管配置项")
	if !ok || box.Checked {
		t.Fatalf("overwrite checkbox initial state wrong: %+v ok=%v", box, ok)
	}
	if err := tt.Click("允许覆盖未托管配置项"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if gotAgent != 1 || !gotAllowed {
		t.Fatalf("AllowOverwrite args = (%d,%v), want (1,true)", gotAgent, gotAllowed)
	}
	// 勾选状态投影为 true 后 checkbox 反映。
	targets[1].OverwriteAllowed = true
	model.Targets = targets
	tt.Frame()
	box, _ = tt.AccessByRole(ui.RoleCheckBox, "允许覆盖未托管配置项")
	if !box.Checked {
		t.Fatal("overwrite checkbox must reflect projection")
	}
}

func TestAgentSyncRowErrorsAndResults(t *testing.T) {
	targets := allAgentTargets()
	targets[0] = switchTarget(0, func(tg *Target) {
		tg.Connected = true
		tg.Result = &WriteResult{On: true, Applied: true, Path: "/p/cfg", BackupPath: "/p/cfg.bak", Added: 2, Updated: 3, Removed: 4}
	})
	targets[1] = switchTarget(1, func(tg *Target) {
		tg.Connected = true
		tg.Result = &WriteResult{On: false, Applied: true, Removed: 2}
	})
	targets[2] = switchTarget(2, func(tg *Target) { tg.Result = &WriteResult{On: true, Applied: false} })
	targets[3] = switchTarget(3, func(tg *Target) { tg.Err = "写入失败，未自动重试：原子替换失败" })
	targets[4] = switchTarget(4, func(tg *Target) { tg.Err = "接入开关需要至少选择一个模型。" })
	model := Model{DataReady: true, Wired: true, Targets: targets}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, &State{}, Actions{})
	}, 1200, 1600)
	tt.Frame()

	for _, want := range []string{
		"已写入 · 新增 2 · 更新 3 · 删除 4", "备份路径：/p/cfg.bak",
		"已移除托管项 · 删除 2",
		"目标配置已与所选一致，视为已接入。",
		"写入失败，未自动重试：原子替换失败",
		"接入开关需要至少选择一个模型。",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing row text %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("最近写入结果") {
		t.Fatal("retired standalone result card still rendered")
	}
}

func TestAgentSyncViewBackfillsMissingSecret(t *testing.T) {
	key := apikey.Key{
		KeyID: "key-1", Name: "default", KeyPrefix: "fk-ab****", Status: apikey.StatusActive,
		ExpireAt: time.Now().Add(time.Hour), PlatformGroupIDs: []string{"g1"},
	}
	model := Model{
		DataReady: true, Wired: true, Keys: []apikey.Key{key}, Key: &key,
		Models:      []catalog.Model{{ModelKey: "m1", ModelName: "Model One"}},
		Targets:     allAgentTargets(),
		RequestHint: "该密钥明文不在本机，无法同步到 Agent", SecretMissing: true,
	}
	state := &State{KeyID: "key-1", ModelIDs: []string{"m1"}}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, state, Actions{})
	}, 1200, 1600)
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

func TestAgentSyncSelectionCardKeepsKeyAndModelControls(t *testing.T) {
	key := apikey.Key{
		KeyID: "key-1", Name: "Default", KeyPrefix: "fk-ab****", Status: apikey.StatusActive,
		ExpireAt: time.Now().Add(time.Hour), PlatformGroupIDs: []string{"g1"},
	}
	model := Model{
		DataReady: true, Wired: true, Keys: []apikey.Key{key}, Key: &key,
		Models:  []catalog.Model{{ModelKey: "m1", ModelName: "Model One"}, {ModelKey: "m2", ModelName: "Model Two"}},
		Targets: allAgentTargets(),
	}
	state := &State{KeyID: "key-1", ModelIDs: []string{"m1", "m2"}}
	tt := ui.NewTester(func(c *ui.Context) {
		Build(c, model, state, Actions{})
	}, 1200, 1600)
	tt.Frame()
	for _, want := range []string{"API Key", "全选可用模型", "清空模型选择", "Model One · m1", "当前密钥：Default", "通过 /model 切换"} {
		if !tt.HasText(want) {
			t.Fatalf("missing selection copy %q: %q", want, tt.Texts())
		}
	}
	// 无模型选择时的警示文案。
	state.ModelIDs = nil
	tt.Frame()
	if !tt.HasText("接入开关需要至少选择一个模型") || tt.HasText("清空已有托管项") {
		t.Fatalf("empty selection warning mismatch: %q", tt.Texts())
	}
}
