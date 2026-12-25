package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	"flow-router/internal/ports"
)

// 多 Agent 行模型回归：全部 8 个 Agent 都参与 Inspect，行与行之间的
// 开关、错误与连接记录互不干扰。

func TestB6MultiAgentLocationsMapToOrderedKinds(t *testing.T) {
	h := startB6(t)
	var inspectLocations []ports.AgentLocation
	h.target.InspectFunc = func(_ context.Context, loc ports.AgentLocation) (ports.AgentTargetStatus, error) {
		inspectLocations = append(inspectLocations, loc)
		return ports.AgentTargetStatus{Path: "/demo/agent-home/" + string(loc.Agent) + ".json", Exists: true}, nil
	}
	h.a.refreshAgentSync()
	h.runAll()

	if len(inspectLocations) != len(ports.AgentOrder) {
		t.Fatalf("inspect must cover every agent exactly once: %d", len(inspectLocations))
	}
	for i, kind := range ports.AgentOrder {
		loc := inspectLocations[i]
		if loc.UserID != "u1" || loc.Agent != kind {
			t.Fatalf("inspect location[%d] = %+v, want user u1 agent %s", i, loc, kind)
		}
	}
	m := h.a.agentSyncModel()
	if len(m.Targets) != len(ports.AgentOrder) {
		t.Fatalf("model must project all agents: %d", len(m.Targets))
	}
	for i, tg := range m.Targets {
		if tg.Agent != i || tg.Kind != string(ports.AgentOrder[i]) || tg.InspectErr != nil || !tg.Known {
			t.Fatalf("model target[%d] mismatch: %+v", i, tg)
		}
	}
}

func TestB6MultiAgentConnectionsCoexistIndependently(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/" + string(req.Location.Agent), Revision: "r", Added: []string{"chat-g1"}}, nil
	}
	h.target.ApplyFunc = func(_ context.Context, req ports.AgentSyncRequest, _ string, _ bool) (ports.AgentSyncResult, error) {
		return ports.AgentSyncResult{Path: "/demo/" + string(req.Location.Agent), Added: 1}, nil
	}
	// 逐个打开 jushu、codex、zcode：彼此独立成功。
	for _, agent := range []int{0, 2, 7} {
		b6ToggleOn(t, h, agent)
	}
	p := &h.a.agentSyncPage
	for _, agent := range []int{0, 2, 7} {
		kind, _ := agentKindForIndex(agent)
		if _, ok := p.connections[kind]; !ok {
			t.Fatalf("agent %d connection missing: %s", agent, b6SafePageSummary(p))
		}
	}
	if h.conns.Saves != 3 {
		t.Fatalf("each toggle must persist its own record: saves=%d", h.conns.Saves)
	}
	m := h.a.agentSyncModel()
	for i, tg := range m.Targets {
		want := slices.Contains([]int{0, 2, 7}, i)
		if tg.Connected != want {
			t.Fatalf("target[%d] connected=%v want %v", i, tg.Connected, want)
		}
	}

	// 关闭 codex 只删自己的记录。
	removesBefore := h.conns.Removes
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/codex", Revision: "r2", Removed: []string{"chat-g1"}}, nil
	}
	h.a.toggleAgentSyncAgent(2, false)
	h.runAll()
	if _, ok := p.connections[ports.AgentCodex]; ok {
		t.Fatal("codex record must be removed")
	}
	for _, kind := range []ports.AgentKind{ports.AgentJushu, ports.AgentZCode} {
		if _, ok := p.connections[kind]; !ok {
			t.Fatalf("sibling record %s lost after codex removal", kind)
		}
	}
	if h.conns.Removes != removesBefore+1 {
		t.Fatalf("exactly one Remove expected: %d", h.conns.Removes)
	}
}

func TestB6MultiAgentWriteFailureDoesNotAffectConnectedSiblings(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/" + string(req.Location.Agent), Revision: "r", Added: []string{"chat-g1"}}, nil
	}
	h.target.ApplyFunc = func(_ context.Context, req ports.AgentSyncRequest, _ string, _ bool) (ports.AgentSyncResult, error) {
		return ports.AgentSyncResult{Path: "/demo/" + string(req.Location.Agent), Added: 1}, nil
	}
	b6ToggleOn(t, h, 0)

	// workbuddy 写入失败：jushu 记录与结果原样保留。
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		return ports.AgentSyncResult{}, errors.New("原子替换失败")
	}
	b6ToggleOn(t, h, 1)
	p := &h.a.agentSyncPage
	if _, ok := p.connections[ports.AgentJushu]; !ok {
		t.Fatal("jushu connection must survive sibling failure")
	}
	if p.targets[0].result == nil || p.targets[0].err != "" {
		t.Fatalf("jushu row feedback disturbed: %+v err=%q", p.targets[0].result, p.targets[0].err)
	}
	if toggleRowErr(p, 1) == "" || p.targets[1].result != nil {
		t.Fatalf("workbuddy failure state wrong: err=%q", toggleRowErr(p, 1))
	}
	m := h.a.agentSyncModel()
	if !m.Targets[0].Connected || m.Targets[1].Connected {
		t.Fatalf("connection projection wrong after sibling failure: %+v %+v", m.Targets[0], m.Targets[1])
	}
	assertNoB6Plaintext(t, h)
}
