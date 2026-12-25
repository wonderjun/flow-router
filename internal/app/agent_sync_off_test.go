package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"flow-router/internal/ports"
	"flow-router/internal/views/agentsync"
)

// connectAgentForTest 用默认桩把一个 Agent 接入（连接记录+内存状态就绪）。
func connectAgentForTest(t *testing.T, h *harness, agent int) {
	t.Helper()
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "r", Added: []string{"chat-g1"}}, nil
	}
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		return ports.AgentSyncResult{Path: "/demo/agent-home/.jushu/models.json", Added: 1}, nil
	}
	h.a.toggleAgentSyncAgent(agent, true)
	h.runAll()
	kind, _ := agentKindForIndex(agent)
	if _, ok := h.a.agentSyncPage.connections[kind]; !ok {
		t.Fatalf("precondition: agent %d must be connected: %s", agent, b6SafePageSummary(&h.a.agentSyncPage))
	}
}

// TestB6ToggleOffNeverReadsVaultAndIgnoresKeyAndCatalogState 锁定关闭路径的
// 独立前置：密钥已撤销、模型目录未就绪、本机明文缺失都不影响清理托管项；
// 后台闭包不读取 KeyVault，KeyID 取连接记录里的身份。
func TestB6ToggleOffNeverReadsVaultAndIgnoresKeyAndCatalogState(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	connectAgentForTest(t, h, 0)
	p := &h.a.agentSyncPage

	// 明文缺失 + 密钥选择清空 + 目录回到未就绪：打开开关会被拒，关闭必须仍可用。
	pv := newProbeCountingVault()
	pv.set("key-1", "", errors.New("vault must never be read on toggle off"))
	h.a.keyVault = pv
	p.secretAvail = map[string]bool{"key-1": false}
	p.view.KeyID = ""
	p.data = Loaded[agentSyncData]{}

	var plannedReq, appliedReq ports.AgentSyncRequest
	plans, applies := 0, 0
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		plans++
		plannedReq = req
		return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "r", Removed: []string{"flow"}}, nil
	}
	h.target.ApplyFunc = func(_ context.Context, req ports.AgentSyncRequest, _ string, allowOverwrite bool) (ports.AgentSyncResult, error) {
		applies++
		appliedReq = req
		if allowOverwrite {
			t.Error("toggle off must never pass allowOverwrite")
		}
		return ports.AgentSyncResult{Path: "/demo/agent-home/.jushu/models.json", Removed: 1}, nil
	}
	removesBefore := h.conns.Removes
	h.a.toggleAgentSyncAgent(0, false)
	h.runAll()

	if pv.count() != 0 {
		t.Fatalf("toggle off read the vault: gets=%d", pv.count())
	}
	if plans != 1 || applies != 1 {
		t.Fatalf("cleanup pipeline must still Plan+Apply: plans=%d applies=%d", plans, applies)
	}
	if plannedReq.KeyID != "key-1" || appliedReq.KeyID != "key-1" {
		t.Fatalf("cleanup must reuse the connection record KeyID: plan=%q apply=%q", plannedReq.KeyID, appliedReq.KeyID)
	}
	if len(plannedReq.Models) != 0 || plannedReq.APIKey != "" || appliedReq.APIKey != "" {
		t.Fatalf("cleanup request must carry nil models and empty APIKey: %+v", plannedReq)
	}
	if _, ok := p.connections[ports.AgentJushu]; ok {
		t.Fatal("connection record must be removed after cleanup")
	}
	if h.conns.Removes != removesBefore+1 {
		t.Fatalf("connections Remove must run once: %d -> %d", removesBefore, h.conns.Removes)
	}
	row := p.targets[0]
	if row.err != "" || row.result == nil || row.result.On || !row.result.Applied || row.result.Removed != 1 {
		t.Fatalf("cleanup row result wrong: err=%q result=%+v", row.err, row.result)
	}
	assertNoB6Plaintext(t, h)
}

// TestB6InFlightPersistDroppedOnSessionInvalidation 锁定：Apply 在途时登出，
// 连接持久化被 ctx 取消短路——agent-sync.json 不得写入死会话账号的记录。
func TestB6InFlightPersistDroppedOnSessionInvalidation(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/x.json", Revision: "r", Added: []string{"chat-g1"}}, nil
	}
	started, release := make(chan struct{}), make(chan struct{})
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		close(started)
		<-release
		return ports.AgentSyncResult{Path: "/demo/x.json", Added: 1}, nil
	}
	h.a.async = func(fn func()) { go fn() }
	h.a.toggleAgentSyncAgent(0, true)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("write did not reach Apply")
	}
	savesBefore := h.conns.Saves
	h.a.Logout()
	close(release)
	h.runAll()
	if h.conns.Saves != savesBefore {
		t.Fatal("dead-session write must not persist into agent-sync.json")
	}
	if len(h.a.agentSyncPage.connections) != 0 {
		t.Fatal("anonymous state must not keep connection records")
	}
}

// TestB6ApplySkippedWhenContextCanceledAfterPlan 锁定：Plan 完成后、Apply 之前
// 会话失效（ctx 取消）时不得调用 Apply——目标配置文件不被写入。
func TestB6ApplySkippedWhenContextCanceledAfterPlan(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	started, allowReturn := make(chan struct{}), make(chan struct{})
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		close(started)
		<-allowReturn
		return ports.AgentPreview{Path: "/demo/x.json", Revision: "r", Added: []string{"chat-g1"}}, nil
	}
	applies := 0
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		applies++
		return ports.AgentSyncResult{Path: "/demo/x.json", Added: 1}, nil
	}
	h.a.async = func(fn func()) { go fn() }
	h.a.toggleAgentSyncAgent(0, true)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("write did not reach Plan")
	}
	h.a.Logout() // 取消 ctx 的时刻恰在 Plan 返回之前。
	close(allowReturn)
	h.runAll()
	if applies != 0 {
		t.Fatal("Apply must be skipped when ctx is canceled after Plan")
	}
	if h.conns.Saves != 0 {
		t.Fatal("canceled pipeline must not persist connections")
	}
}

// TestB6BatchInspectFailurePaintsEveryRow 锁定批量 Inspect 整体失败（如会话
// 接缝拒绝）时每个目标行都进入错误态并渲染「检查失败：」。
func TestB6BatchInspectFailurePaintsEveryRow(t *testing.T) {
	h := startB6(t)
	h.a.clearTokens() // 模拟后台已终结身份、匿名 UI 尚未投递的窗口。
	h.a.inspectAgentTargets(false)
	h.runAll()
	p := &h.a.agentSyncPage
	for i := range ports.AgentOrder {
		tg := p.targets[i]
		if tg == nil || tg.inspect.Status() != StatusError || tg.inspect.Err() == nil {
			t.Fatalf("batch failure must paint every row as error: target %d %+v", i, tg)
		}
	}
	h.tt.Frame()
	found := 0
	for _, text := range h.tt.Texts() {
		if strings.HasPrefix(text, "检查失败：") {
			found++
		}
	}
	if found == 0 {
		t.Fatalf("no row-level inspect failure text rendered: %q", h.tt.Texts())
	}
}

// TestB6ToggleOffPreflightDoesNotRequireSelection 锁定：未选密钥、未选模型时
// 关闭开关不被选择校验拦截（打开仍要求至少一个模型）。
func TestB6ToggleOffPreflightDoesNotRequireSelection(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	connectAgentForTest(t, h, 0)
	p := &h.a.agentSyncPage

	// 清空模型选择：打开行内拒绝，关闭照常走流水线。
	h.a.setAllAgentSyncModels(false)
	h.runAll()
	h.a.toggleAgentSyncAgent(1, true)
	if p.targets[1].err != agentSyncNoModelsHint {
		t.Fatalf("toggle on with empty models must be rejected: %q", p.targets[1].err)
	}
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "r", Removed: []string{"flow"}}, nil
	}
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		return ports.AgentSyncResult{Path: "/demo/agent-home/.jushu/models.json", Removed: 1}, nil
	}
	h.a.toggleAgentSyncAgent(0, false)
	h.runAll()
	if _, ok := p.connections[ports.AgentJushu]; ok {
		t.Fatal("toggle off must succeed without any model selection")
	}
	if p.targets[0].err != "" {
		t.Fatalf("toggle off row err must be empty: %q", p.targets[0].err)
	}
	if p.write != nil || p.busy != agentsync.BusyNone {
		t.Fatalf("pipeline did not settle: %s", b6SafePageSummary(p))
	}
}
