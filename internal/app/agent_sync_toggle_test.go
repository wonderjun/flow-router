package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
)

// 开关写入主路径回归：打开写入并保存连接记录、关闭移除托管项并删除记录、
// 冲突行内确认与显式覆盖、密钥明文边界。

func b6ToggleOn(t *testing.T, h *harness, agent int) {
	t.Helper()
	h.a.toggleAgentSyncAgent(agent, true)
	h.runAll()
}

func toggleRowErr(p *agentSyncPageState, agent int) string {
	if t0 := p.targets[agent]; t0 != nil {
		return t0.err
	}
	return ""
}

func TestToggleOnWritesAndSavesConnectionRecord(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1", "chat-both")

	var gotReq ports.AgentSyncRequest
	var gotRev string
	var gotOverwrite bool
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		if req.APIKey != b6VaultKey1Secret {
			t.Errorf("Plan request missing injected plaintext")
		}
		return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "rev-1", Added: []string{"chat-g1"}}, nil
	}
	h.target.ApplyFunc = func(_ context.Context, req ports.AgentSyncRequest, rev string, allow bool) (ports.AgentSyncResult, error) {
		gotReq, gotRev, gotOverwrite = req, rev, allow
		return ports.AgentSyncResult{Path: "/demo/agent-home/.jushu/models.json", BackupPath: "/demo/agent-home/.jushu/models.json.bak", Added: 2, Updated: 1}, nil
	}
	b6ToggleOn(t, h, 0)

	p := &h.a.agentSyncPage
	conn, ok := p.connections[ports.AgentJushu]
	if !ok {
		t.Fatalf("connection record missing after toggle on: %+v", p.connections)
	}
	if conn.KeyID != "key-1" || len(conn.ModelIDs) != 2 || conn.Path != "/demo/agent-home/.jushu/models.json" || conn.BackupPath == "" || conn.UpdatedAt.IsZero() {
		t.Fatalf("connection record content wrong: %+v", conn)
	}
	if gotRev != "rev-1" || gotOverwrite || gotReq.APIKey != b6VaultKey1Secret || len(gotReq.Models) != 2 {
		t.Fatalf("apply inputs wrong: rev=%q overwrite=%v models=%d", gotRev, gotOverwrite, len(gotReq.Models))
	}
	if h.conns.Saves != 1 {
		t.Fatalf("connections Save must run exactly once: %d", h.conns.Saves)
	}
	t0 := p.targets[0]
	if t0.result == nil || !t0.result.Applied || t0.result.Added != 2 || t0.err != "" {
		t.Fatalf("row result missing: %+v err=%q", t0.result, t0.err)
	}
	// 投影：已接入副标题 + 已写入行内结果。
	m := h.a.agentSyncModel()
	if !m.Targets[0].Connected || m.Targets[0].ConnectedModels != 2 {
		t.Fatalf("model projection lost connection: %+v", m.Targets[0])
	}
	h.tt.Frame()
	if !h.tt.HasText("已接入 · 2 个模型 · /demo/agent-home/.jushu/models.json") || !h.tt.HasText("已写入 · 新增 2 · 更新 1 · 删除 0") {
		t.Fatalf("row UI missing connected subtitle/result: %q", h.tt.Texts())
	}
	assertNoB6Plaintext(t, h)
}

func TestToggleOnNoOpPreviewRegistersConnectionWithoutApply(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	applies := 0
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "rev-noop"}, nil
	}
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		applies++
		return ports.AgentSyncResult{}, nil
	}
	b6ToggleOn(t, h, 0)

	p := &h.a.agentSyncPage
	if applies != 0 {
		t.Fatalf("no-op preview must not write: applies=%d", applies)
	}
	conn, ok := p.connections[ports.AgentJushu]
	if !ok || conn.Path != "/demo/agent-home/.jushu/models.json" {
		t.Fatalf("no-op preview must still register connection: %+v", p.connections)
	}
	t0 := p.targets[0]
	if t0.result == nil || t0.result.Applied || !t0.result.On {
		t.Fatalf("row result must record the registered no-op: %+v", t0.result)
	}
	if h.conns.Saves != 1 {
		t.Fatalf("no-op connection must be persisted once: %d", h.conns.Saves)
	}
	assertNoB6Plaintext(t, h)
}

func TestToggleOffPlansNilModelsRemovesManagedAndDeletesRecord(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "rev-1", Added: []string{"chat-g1"}}, nil
	}
	b6ToggleOn(t, h, 0)
	p := &h.a.agentSyncPage
	if _, ok := p.connections[ports.AgentJushu]; !ok {
		t.Fatal("precondition: connection must exist before toggle off")
	}

	var offReq ports.AgentSyncRequest
	var offOverwrite bool
	planCalls := 0
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		planCalls++
		offReq = req
		return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "rev-2", Removed: []string{"chat-g1", "availableModels"}}, nil
	}
	h.target.ApplyFunc = func(_ context.Context, req ports.AgentSyncRequest, rev string, allow bool) (ports.AgentSyncResult, error) {
		offOverwrite = allow
		if rev != "rev-2" {
			t.Errorf("apply revision = %q, want rev-2", rev)
		}
		return ports.AgentSyncResult{Path: "/demo/agent-home/.jushu/models.json", Removed: 2}, nil
	}
	removesBefore := h.conns.Removes
	h.a.toggleAgentSyncAgent(0, false)
	h.runAll()

	if len(offReq.Models) != 0 {
		t.Fatalf("toggle off must plan with nil models: %+v", offReq.Models)
	}
	if offOverwrite {
		t.Fatal("toggle off must never allow overwrite")
	}
	if _, ok := p.connections[ports.AgentJushu]; ok {
		t.Fatal("toggle off must delete the connection record")
	}
	if h.conns.Removes != removesBefore+1 {
		t.Fatalf("connections Remove must run once: %d", h.conns.Removes)
	}
	t0 := p.targets[0]
	if t0.result == nil || t0.result.On || !t0.result.Applied || t0.result.Removed != 2 {
		t.Fatalf("row removal result missing: %+v", t0.result)
	}
	h.tt.Frame()
	if !h.tt.HasText("已移除托管项 · 删除 2") {
		t.Fatalf("row UI missing removal copy: %q", h.tt.Texts())
	}
	assertNoB6Plaintext(t, h)
}

func TestToggleOffEmptyPreviewStillDeletesRecord(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	b6ToggleOn(t, h, 0)
	applies := 0
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "rev-empty"}, nil
	}
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		applies++
		return ports.AgentSyncResult{}, nil
	}
	h.a.toggleAgentSyncAgent(0, false)
	h.runAll()

	p := &h.a.agentSyncPage
	if applies != 0 {
		t.Fatalf("empty removal preview must not write: applies=%d", applies)
	}
	if _, ok := p.connections[ports.AgentJushu]; ok {
		t.Fatal("empty removal preview must still delete the record")
	}
	t0 := p.targets[0]
	if t0.result == nil || t0.result.On || t0.result.Applied {
		t.Fatalf("row result must record the no-op removal: %+v", t0.result)
	}
}

func TestToggleOnConflictRequiresOverwriteThenWrites(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	var applies atomic.Int32
	var overwriteFlags []bool
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{
			Path: "/demo/agent-home/.jushu/models.json", Revision: "rev-c",
			Updated: []string{"chat-g1"}, Conflicts: []string{"foreign-model-id"},
		}, nil
	}
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		applies.Add(1)
		return ports.AgentSyncResult{}, errors.New("must not write without consent")
	}

	// 第一次打开：冲突未确认 → 不写入、开关保持关闭（无记录）、行内冲突+提示。
	b6ToggleOn(t, h, 0)
	p := &h.a.agentSyncPage
	t0 := p.targets[0]
	if applies.Load() != 0 || len(t0.conflicts) != 1 || t0.conflicts[0] != "foreign-model-id" || t0.err != agentSyncOverwriteHint {
		t.Fatalf("conflict must block writing inline: applies=%d conflicts=%v err=%q", applies.Load(), t0.conflicts, t0.err)
	}
	if _, ok := p.connections[ports.AgentJushu]; ok {
		t.Fatal("conflict must not register a connection")
	}
	m := h.a.agentSyncModel()
	if m.Targets[0].Connected {
		t.Fatal("switch must stay off (no connection) while conflicts unconfirmed")
	}
	h.tt.Frame()
	if !h.tt.HasText("冲突项（默认保留）：foreign-model-id") || !h.tt.HasText("允许覆盖未托管配置项") {
		t.Fatalf("inline conflict UI missing: %q", h.tt.Texts())
	}

	// 勾选覆盖后再次打开：以 allowOverwrite=true 写入并登记连接。
	h.target.ApplyFunc = func(_ context.Context, req ports.AgentSyncRequest, rev string, allow bool) (ports.AgentSyncResult, error) {
		applies.Add(1)
		overwriteFlags = append(overwriteFlags, allow)
		return ports.AgentSyncResult{Path: "/demo/agent-home/.jushu/models.json", Updated: 1}, nil
	}
	h.a.setAgentSyncOverwrite(0, true)
	b6ToggleOn(t, h, 0)
	if applies.Load() != 1 || len(overwriteFlags) != 1 || !overwriteFlags[0] {
		t.Fatalf("overwrite write mismatch: applies=%d flags=%v", applies.Load(), overwriteFlags)
	}
	if _, ok := p.connections[ports.AgentJushu]; !ok {
		t.Fatal("overwrite write must register connection")
	}
	if p.overwrite[0] {
		t.Fatal("overwrite consent must be consumed after a successful write")
	}
	assertNoB6Plaintext(t, h)
}

func TestToggleOnRejectsPreconditionsInlineWithoutIO(t *testing.T) {
	plans, applies := 0, 0
	guardPorts := func(h *harness) {
		h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
			plans++
			return ports.AgentPreview{}, nil
		}
		h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
			applies++
			return ports.AgentSyncResult{}, nil
		}
	}

	t.Run("no models selected", func(t *testing.T) {
		h := startB6(t)
		guardPorts(h)
		h.a.selectAgentSyncKey("key-1")
		h.runAll()
		h.a.toggleAgentSyncAgent(0, true)
		h.runAll()
		if got := toggleRowErr(&h.a.agentSyncPage, 0); got != agentSyncNoModelsHint {
			t.Fatalf("no-model toggle err = %q", got)
		}
		if plans != 0 || applies != 0 {
			t.Fatal("precondition failure must not start IO")
		}
	})

	t.Run("secret missing", func(t *testing.T) {
		h := startB6(t)
		guardPorts(h)
		h.a.keyVault = &emptyToggleVault{}
		h.a.agentSyncPage.secretAvail = nil
		h.a.selectAgentSyncKey("key-1")
		h.runAll()
		h.a.toggleAgentSyncModel("chat-g1", true)
		h.runAll()
		h.a.toggleAgentSyncAgent(0, true)
		h.runAll()
		if got := toggleRowErr(&h.a.agentSyncPage, 0); got != agentSyncMissingSecretHint {
			t.Fatalf("missing secret toggle err = %q", got)
		}
		if plans != 0 || applies != 0 {
			t.Fatal("secret-missing toggle must not start IO")
		}
	})

	t.Run("key invalid", func(t *testing.T) {
		h := startB6(t)
		guardPorts(h)
		// 未选择任何密钥：view.KeyID 为空。
		h.a.toggleAgentSyncAgent(0, true)
		h.runAll()
		if got := toggleRowErr(&h.a.agentSyncPage, 0); got == "" {
			t.Fatal("no-key toggle must surface an inline error")
		}
		if plans != 0 || applies != 0 {
			t.Fatal("no-key toggle must not start IO")
		}
	})

	t.Run("connections not wired", func(t *testing.T) {
		h := startB6(t)
		guardPorts(h)
		h.a.agentConnections = nil
		b6Choose(t, h, "key-1", "chat-g1")
		h.a.toggleAgentSyncAgent(0, true)
		h.runAll()
		if got := toggleRowErr(&h.a.agentSyncPage, 0); got != agentSyncConnStoreMissing {
			t.Fatalf("unwired toggle err = %q", got)
		}
		if plans != 0 || applies != 0 {
			t.Fatal("unwired toggle must not start IO")
		}
		m := h.a.agentSyncModel()
		if m.Wired {
			t.Fatal("nil AgentConnections must project Wired=false")
		}
		h.tt.Frame()
		if !h.tt.HasText("开关状态存储未装配") {
			t.Fatalf("unwired page hint missing: %q", h.tt.Texts())
		}
	})

	t.Run("busy blocks second write", func(t *testing.T) {
		h := startB6(t)
		guardPorts(h)
		b6Choose(t, h, "key-1", "chat-g1")
		var jobs b4JobQueue
		h.a.async = jobs.async
		h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
			return ports.AgentPreview{Path: "/demo/x", Revision: "r", Added: []string{"chat-g1"}}, nil
		}
		h.a.toggleAgentSyncAgent(0, true)
		if len(jobs.jobs) != 1 || h.a.agentSyncPage.write == nil {
			t.Fatalf("first toggle must start write: jobs=%d", len(jobs.jobs))
		}
		h.a.toggleAgentSyncAgent(1, true)
		if len(jobs.jobs) != 1 {
			t.Fatal("busy must not queue a second write")
		}
		if got := toggleRowErr(&h.a.agentSyncPage, 1); got == "" {
			t.Fatal("busy-blocked row must surface an inline error")
		}
	})
}

type emptyToggleVault struct{}

func (v *emptyToggleVault) Get(context.Context, string) (string, error) {
	return "", ports.ErrNoKeySecret
}
func (v *emptyToggleVault) Put(context.Context, string, string) error { return nil }
func (v *emptyToggleVault) Delete(context.Context, string) error      { return nil }

func TestToggleWriteFailureKeepsRecordAndNeverRetries(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	var applies atomic.Int32
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "rev-1", Added: []string{"chat-g1"}}, nil
	}
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		applies.Add(1)
		return ports.AgentSyncResult{}, errors.New("原子替换失败")
	}
	b6ToggleOn(t, h, 0)

	p := &h.a.agentSyncPage
	t0 := p.targets[0]
	if applies.Load() != 1 {
		t.Fatalf("write must not auto-retry: applies=%d", applies.Load())
	}
	if t0.err != "写入失败，未自动重试：原子替换失败" {
		t.Fatalf("row write error wrong: %q", t0.err)
	}
	if _, ok := p.connections[ports.AgentJushu]; ok {
		t.Fatal("failed write must not register connection")
	}
	if h.conns.Saves != 0 {
		t.Fatalf("failed write must not persist: saves=%d", h.conns.Saves)
	}
	h.tt.Frame()
	if !h.tt.HasText("写入失败，未自动重试：原子替换失败") {
		t.Fatalf("row error not rendered: %q", h.tt.Texts())
	}

	// 用户手动再次打开：允许重新尝试（revision 由新一轮 Plan 重新计算）。
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		applies.Add(1)
		return ports.AgentSyncResult{Path: "/demo/agent-home/.jushu/models.json", Added: 1}, nil
	}
	b6ToggleOn(t, h, 0)
	if applies.Load() != 2 {
		t.Fatalf("manual retry must run once more: applies=%d", applies.Load())
	}
	if _, ok := p.connections[ports.AgentJushu]; !ok {
		t.Fatal("manual retry success must register connection")
	}
}

func TestTogglePlanFailureAndConfigChangedSurfaceInline(t *testing.T) {
	for _, tc := range []struct {
		name    string
		planErr error
		wantErr string
	}{
		{name: "plan fails", planErr: errors.New("读取配置失败"), wantErr: "写入失败，未自动重试：读取配置失败"},
		{name: "config changed", planErr: ports.ErrAgentConfigChanged, wantErr: "写入失败，未自动重试：Agent 配置或选择已变化，请重新预览"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := startB6(t)
			b6Choose(t, h, "key-1", "chat-g1")
			applies := 0
			h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
				return ports.AgentPreview{}, tc.planErr
			}
			h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
				applies++
				return ports.AgentSyncResult{}, nil
			}
			b6ToggleOn(t, h, 0)
			if applies != 0 {
				t.Fatal("plan failure must not apply")
			}
			if got := toggleRowErr(&h.a.agentSyncPage, 0); got != tc.wantErr {
				t.Fatalf("row err = %q, want %q", got, tc.wantErr)
			}
			if _, ok := h.a.agentSyncPage.connections[ports.AgentJushu]; ok {
				t.Fatal("plan failure must not register connection")
			}
		})
	}
}

func TestToggleSecretReadFailureCachesAndRejects(t *testing.T) {
	h := startB6(t)
	pv := newProbeCountingVault()
	pv.set("key-1", b6VaultKey1Secret, nil)
	h.a.keyVault = pv
	b6Choose(t, h, "key-1", "chat-g1")

	plans := 0
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		plans++
		return ports.AgentPreview{Path: "/demo/x", Revision: "r", Added: []string{"chat-g1"}}, nil
	}
	// 缓存为可用但权威读取失败：行内固定提示、缓存翻 false、不调用 Plan。
	pv.set("key-1", b6VaultKey1Secret, ports.ErrNoKeySecret)
	b6ToggleOn(t, h, 0)
	p := &h.a.agentSyncPage
	if plans != 0 {
		t.Fatal("secret read failure must not reach Plan")
	}
	if got := toggleRowErr(p, 0); got != agentSyncMissingSecretHint {
		t.Fatalf("row err = %q", got)
	}
	if p.secretAvail["key-1"] {
		t.Fatal("authoritative read failure must flip availability cache false")
	}
	assertNoB6Plaintext(t, h)
}

func TestTogglePersistenceFailureKeepsConfigWriteButReportsInline(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "rev-1", Added: []string{"chat-g1"}}, nil
	}
	h.conns.SaveFunc = func(context.Context, ports.AgentConnection) error {
		return errors.New("磁盘只读")
	}
	b6ToggleOn(t, h, 0)

	p := &h.a.agentSyncPage
	if got := toggleRowErr(p, 0); !strings.HasPrefix(got, "配置已写入，但开关状态保存失败：") {
		t.Fatalf("persistence failure err = %q", got)
	}
	if _, ok := p.connections[ports.AgentJushu]; ok {
		t.Fatal("unsaved connection must not appear in memory state")
	}

	// 持久化恢复后再次打开：无差异预览也要重试保存。
	h.conns.SaveFunc = nil
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "rev-noop"}, nil
	}
	b6ToggleOn(t, h, 0)
	if _, ok := p.connections[ports.AgentJushu]; !ok {
		t.Fatal("retry after persistence recovery must register connection")
	}
	if h.conns.Saves != 1 {
		t.Fatalf("persistence retry saves = %d, want 1", h.conns.Saves)
	}
}

func TestConnectionsLoadOnEnterAndResetOnLogout(t *testing.T) {
	h := startB6(t)
	p := &h.a.agentSyncPage
	if !p.connLoaded || len(p.connections) != 0 {
		t.Fatalf("first entry must load empty connections: loaded=%v conns=%v", p.connLoaded, p.connections)
	}

	// 预置文件记录：重新进页（模拟另一实例写入后的新鲜读取）。
	h.conns.Save(context.Background(), ports.AgentConnection{
		Agent: ports.AgentCodex, KeyID: "key-9", ModelIDs: []string{"m"}, Path: "/demo/agent-home/.codex/config.toml",
	})
	p.connLoaded = false
	p.connections = nil
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.runAll()
	conn, ok := p.connections[ports.AgentCodex]
	if !ok || conn.KeyID != "key-9" {
		t.Fatalf("re-entry must reload connections from disk: %+v", p.connections)
	}
	h.tt.Frame()
	if !h.tt.HasText("已接入 · 1 个模型 · /demo/agent-home/.codex/config.toml") {
		t.Fatalf("reloaded connection subtitle missing: %q", h.tt.Texts())
	}
	// 开关投影为开。
	m := h.a.agentSyncModel()
	if !m.Targets[2].Connected {
		t.Fatal("reloaded connection must project switch on")
	}
	// 与记录一致的打开点击无事可做。
	plans := 0
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		plans++
		return ports.AgentPreview{}, nil
	}
	h.a.toggleAgentSyncAgent(2, true)
	h.runAll()
	if plans != 0 {
		t.Fatal("toggle matching current state must be a no-op")
	}

	// 登出清零。
	h.a.Logout()
	h.runAll()
	if len(h.a.agentSyncPage.connections) != 0 || h.a.agentSyncPage.connLoaded {
		t.Fatal("logout must reset connection state with the page")
	}
}

func TestConnectionsLoadFailureSurfacesError(t *testing.T) {
	h := newHarness(t)
	h.a.router.Transition = ui.TransitionNone
	h.now = b4AppNow()
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) {
		return []apikey.Key{b6Key("key-1", "g1")}, nil
	}
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) { return b6Catalog(), nil }
	h.conns.LoadFunc = func(context.Context) ([]ports.AgentConnection, error) {
		return nil, errors.New("版本不受支持")
	}
	h.startAuthenticated()
	h.a.navigate(RouteAgentSync)
	h.runAll()
	p := &h.a.agentSyncPage
	if p.connLoaded {
		t.Fatal("failed load must not mark connections loaded")
	}
	if !strings.Contains(p.opErr, "开关状态读取失败") {
		t.Fatalf("load failure opErr missing: %q", p.opErr)
	}
}

// TestToggleRowFeedbackIsolatedPerAgent 锁定行隔离：一个 Agent 的错误/冲突/结果
// 不影响其他行的副标题与开关状态。
func TestToggleRowFeedbackIsolatedPerAgent(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		if req.Location.Agent == ports.AgentWorkbuddy {
			return ports.AgentPreview{}, errors.New("workbuddy 配置格式不受支持")
		}
		return ports.AgentPreview{Path: "/demo/" + string(req.Location.Agent), Revision: "r", Added: []string{"chat-g1"}}, nil
	}
	b6ToggleOn(t, h, 0)
	b6ToggleOn(t, h, 1)
	p := &h.a.agentSyncPage
	if _, ok := p.connections[ports.AgentJushu]; !ok {
		t.Fatal("jushu success lost")
	}
	if got := toggleRowErr(p, 0); got != "" {
		t.Fatalf("jushu row must stay clean: %q", got)
	}
	if got := toggleRowErr(p, 1); !strings.Contains(got, "workbuddy 配置格式不受支持") {
		t.Fatalf("workbuddy row err missing: %q", got)
	}
	m := h.a.agentSyncModel()
	if !m.Targets[0].Connected || m.Targets[1].Connected {
		t.Fatalf("row connection projection leaked across agents: %+v", m.Targets[:2])
	}
	if m.Targets[2].Connected || m.Targets[7].Connected {
		t.Fatal("untouched rows must stay unconnected")
	}
}

func TestToggleOverwriteConsentInvalidatedOnSelectionChange(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/x", Revision: "r", Updated: []string{"chat-g1"}, Conflicts: []string{"foreign"}}, nil
	}
	b6ToggleOn(t, h, 0) // 冲突阻断
	h.a.setAgentSyncOverwrite(0, true)
	if !h.a.agentSyncPage.overwrite[0] {
		t.Fatal("precondition: consent recorded")
	}
	h.a.toggleAgentSyncModel("chat-both", true)
	h.runAll()
	p := &h.a.agentSyncPage
	if p.overwrite[0] || len(p.targets[0].conflicts) != 0 || toggleRowErr(p, 0) != "" {
		t.Fatal("selection change must invalidate row feedback and overwrite consent")
	}
}
