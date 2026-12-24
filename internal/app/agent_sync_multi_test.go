package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"flow-router/internal/ports"
	"flow-router/internal/views/agentsync"

	"github.com/egoist/mygo/ui"
)

func b6SelectAgents(t *testing.T, h *harness, agents ...int) {
	t.Helper()
	for _, agent := range agents {
		h.a.toggleAgentSyncAgent(agent, true)
		h.runAll()
	}
}

func b6SelectAllThree(t *testing.T, h *harness) {
	t.Helper()
	b6SelectAgents(t, h, 1, 2)
	if !slices.Equal(h.a.agentSyncPage.view.Agents, []int{0, 1, 2}) {
		t.Fatalf("expected all three agents selected, got %v", h.a.agentSyncPage.view.Agents)
	}
}

func TestB6MultiAgentPlanAllThreeOncePerAgent(t *testing.T) {
	h := startB6(t)
	b6SelectAllThree(t, h)
	b6Choose(t, h, "key-1", "chat-g1", "chat-both")

	pv := newProbeCountingVault()
	pv.set("key-1", b6VaultKey1Secret, nil)
	h.a.keyVault = pv
	// 重新探测使可用性缓存反映新 vault。
	h.a.probeAgentSyncSecret("key-1", true)
	h.runAll()

	inspectCalls := 0
	var inspectKinds []ports.AgentKind
	h.target.InspectFunc = func(_ context.Context, loc ports.AgentLocation) (ports.AgentTargetStatus, error) {
		inspectCalls++
		inspectKinds = append(inspectKinds, loc.Agent)
		return ports.AgentTargetStatus{Path: "/demo/" + string(loc.Agent) + "/config", Exists: true}, nil
	}
	h.a.refreshAgentSync()
	h.runAll()
	if inspectCalls != 3 || !slices.Equal(inspectKinds, []ports.AgentKind{ports.AgentJushu, ports.AgentWorkbuddy, ports.AgentCodex}) {
		t.Fatalf("expected one batch inspecting all 3 in order, got calls=%d kinds=%v", inspectCalls, inspectKinds)
	}
	for _, agent := range []int{0, 1, 2} {
		if tg := h.a.agentSyncPage.targets[agent]; tg == nil || tg.inspect.Status() != StatusReady {
			t.Fatalf("target %d inspect not ready: %+v", agent, tg)
		}
	}

	planCalls := 0
	var planOrder []ports.AgentKind
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		planCalls++
		planOrder = append(planOrder, req.Location.Agent)
		if req.APIKey != b6VaultKey1Secret {
			t.Errorf("Plan request missing injected plaintext for %s", req.Location.Agent)
		}
		return ports.AgentPreview{
			Path: "/demo/" + string(req.Location.Agent) + "/config", Revision: "rev-" + string(req.Location.Agent),
			Added: []string{"chat-g1"},
		}, nil
	}
	getsBefore := pv.count()
	b6Plan(t, h)
	if planCalls != 3 || !slices.Equal(planOrder, []ports.AgentKind{ports.AgentJushu, ports.AgentWorkbuddy, ports.AgentCodex}) {
		t.Fatalf("expected 3 Plan calls in order, got calls=%d order=%v", planCalls, planOrder)
	}
	if pv.count() != getsBefore+1 {
		t.Fatalf("Plan batch must read vault secret once for all agents: gets delta=%d", pv.count()-getsBefore)
	}
	p := &h.a.agentSyncPage
	for _, agent := range []int{0, 1, 2} {
		tg := p.targets[agent]
		if tg.preview == nil || tg.err != "" || tg.request.APIKey != "" || tg.request.Location.Agent == "" {
			t.Fatalf("target %d preview/request wrong: %+v", agent, tg)
		}
		if tg.preview.Path != "/demo/"+string(tg.request.Location.Agent)+"/config" {
			t.Fatalf("target %d preview path mismatch: %q", agent, tg.preview.Path)
		}
	}
	m := h.a.agentSyncModel()
	if len(m.Targets) != 3 || m.Targets[0].Kind != "jushu" || m.Targets[1].Kind != "workbuddy" || m.Targets[2].Kind != "codex" || !m.CanApply {
		t.Fatalf("Targets projection order/content wrong: %+v", m.Targets)
	}
	assertNoB6Plaintext(t, h)
}

func TestB6MultiAgentInspectFailureIsolatedPerTarget(t *testing.T) {
	h := startB6(t)
	b6SelectAllThree(t, h)
	h.target.InspectFunc = func(_ context.Context, loc ports.AgentLocation) (ports.AgentTargetStatus, error) {
		if loc.Agent == ports.AgentWorkbuddy {
			return ports.AgentTargetStatus{}, errors.New("workbuddy 目录不可读")
		}
		return ports.AgentTargetStatus{Path: "/demo/" + string(loc.Agent) + ".json", Exists: true}, nil
	}
	h.a.refreshAgentSync()
	h.runAll()

	p := &h.a.agentSyncPage
	if p.targets[1].inspect.Status() != StatusError || p.targets[1].inspect.Err() == nil {
		t.Fatalf("workbuddy inspect error not recorded: %+v", p.targets[1].inspect)
	}
	for _, agent := range []int{0, 2} {
		if p.targets[agent].inspect.Status() != StatusReady || !p.targets[agent].inspect.Data().Exists {
			t.Fatalf("workbuddy inspect failure affected target %d: %+v", agent, p.targets[agent].inspect)
		}
	}
	h.tt.Frame()
	for _, want := range []string{"workbuddy：检查失败：workbuddy 目录不可读", "jushu：/demo/jushu.json · 目标配置已存在", "codex：/demo/codex.json · 目标配置已存在"} {
		if !h.tt.HasText(want) {
			t.Fatalf("missing isolated inspect UI text %q: %q", want, h.tt.Texts())
		}
	}
}

func TestB6MultiAgentPlanPartialFailureStillAppliesOthers(t *testing.T) {
	h := startB6(t)
	b6SelectAllThree(t, h)
	b6Choose(t, h, "key-1", "chat-g1")
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		if req.Location.Agent == ports.AgentWorkbuddy {
			return ports.AgentPreview{}, errors.New("workbuddy 配置格式不受支持")
		}
		path := "/demo/" + string(req.Location.Agent) + ".json"
		return ports.AgentPreview{Path: path, Revision: "rev-1", Added: []string{"chat-g1"}}, nil
	}
	h.a.planAgentSync()
	h.runAll()

	p := &h.a.agentSyncPage
	if p.targets[1].err == "" || p.targets[1].preview != nil || !strings.Contains(p.targets[1].err, "workbuddy 配置格式不受支持") {
		t.Fatalf("failed target missing per-target Plan error: %+v", p.targets[1])
	}
	if p.opErr != "" {
		t.Fatalf("single target Plan failure must not set global OperationErr: %q", p.opErr)
	}
	if p.targets[0].preview == nil || p.targets[2].preview == nil || p.targets[0].err != "" || p.targets[2].err != "" {
		t.Fatal("other targets lost previews after sibling Plan failure")
	}
	if !h.a.agentSyncCanApply() || !h.a.agentSyncModel().CanApply {
		t.Fatal("remaining targets should still allow Apply")
	}
	h.tt.Frame()
	if !h.tt.HasText(p.targets[1].err) {
		t.Fatalf("per-target Plan error not rendered in its block: %q", h.tt.Texts())
	}

	var applied []ports.AgentKind
	h.target.ApplyFunc = func(_ context.Context, req ports.AgentSyncRequest, _ string, _ bool) (ports.AgentSyncResult, error) {
		applied = append(applied, req.Location.Agent)
		return ports.AgentSyncResult{Path: "/demo/" + string(req.Location.Agent) + ".json", Added: 1}, nil
	}
	h.a.askAgentSyncApply()
	h.tt.Frame()
	if !p.view.ConfirmOpen || !h.tt.HasText("jushu → /demo/jushu.json") || !h.tt.HasText("codex → /demo/codex.json") || h.tt.HasText("workbuddy →") {
		t.Fatalf("confirm modal should list only writable agents: %q", h.tt.Texts())
	}
	h.a.confirmAgentSyncApply()
	h.runAll()

	if !slices.Equal(applied, []ports.AgentKind{ports.AgentJushu, ports.AgentCodex}) {
		t.Fatalf("Apply must skip Plan-failed target and keep order, got %v", applied)
	}
	if len(p.history) != 2 || p.targets[0].result == nil || p.targets[2].result == nil || p.targets[1].result != nil {
		t.Fatalf("partial apply results/history wrong: history=%d state=%s", len(p.history), b6SafePageSummary(p))
	}
	if p.notice != "部分 Agent 未写入，详见各 Agent 结果。" {
		t.Fatalf("partial apply notice = %q", p.notice)
	}
}

func TestB6MultiAgentConflictSkipAndOverwriteThenWrite(t *testing.T) {
	h := startB6(t)
	b6SelectAllThree(t, h)
	b6Choose(t, h, "key-1", "chat-g1")
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		preview := ports.AgentPreview{
			Path: "/demo/" + string(req.Location.Agent) + ".json", Revision: "rev-" + string(req.Location.Agent),
			Added: []string{"chat-g1"},
		}
		if req.Location.Agent == ports.AgentWorkbuddy {
			preview.Conflicts = []string{"wb-unmanaged"}
		}
		return preview, nil
	}
	var applied []ports.AgentKind
	var wbOverwrite []bool
	h.target.ApplyFunc = func(_ context.Context, req ports.AgentSyncRequest, _ string, allow bool) (ports.AgentSyncResult, error) {
		applied = append(applied, req.Location.Agent)
		if req.Location.Agent == ports.AgentWorkbuddy {
			wbOverwrite = append(wbOverwrite, allow)
		}
		return ports.AgentSyncResult{Path: "/demo/" + string(req.Location.Agent) + ".json", Added: 1}, nil
	}
	b6Plan(t, h)
	if !h.a.agentSyncCanApply() {
		t.Fatal("conflict-free siblings must make CanApply true even before overwrite consent")
	}
	h.a.askAgentSyncApply()
	h.tt.Frame()
	if !h.tt.HasText("workbuddy：本次跳过（存在未托管冲突项且未勾选覆盖）") {
		t.Fatalf("confirm modal missing skipped conflict line: %q", h.tt.Texts())
	}
	h.a.confirmAgentSyncApply()
	h.runAll()

	p := &h.a.agentSyncPage
	if !slices.Equal(applied, []ports.AgentKind{ports.AgentJushu, ports.AgentCodex}) {
		t.Fatalf("conflict-unconfirmed target must not be applied: %v", applied)
	}
	if p.targets[1].skipped == "" || p.targets[1].result != nil || p.targets[0].result == nil || p.targets[2].result == nil {
		t.Fatalf("skip/result state wrong: %s", b6SafePageSummary(p))
	}
	if p.notice != "部分 Agent 未写入，详见各 Agent 结果。" {
		t.Fatalf("notice after skip = %q", p.notice)
	}

	// 勾选 workbuddy 覆盖后重新预览并写入：三个全部写入。
	applied = nil
	b6Plan(t, h)
	h.a.setAgentSyncOverwrite(1, true)
	if !p.view.Overwrite[1] || !h.a.agentSyncCanApply() {
		t.Fatal("setAgentSyncOverwrite(1, true) did not record per-agent consent")
	}
	h.a.askAgentSyncApply()
	h.a.confirmAgentSyncApply()
	h.runAll()
	if !slices.Equal(applied, []ports.AgentKind{ports.AgentJushu, ports.AgentWorkbuddy, ports.AgentCodex}) || !slices.Equal(wbOverwrite, []bool{true}) {
		t.Fatalf("overwrite apply order/flag wrong: applied=%v wbOverwrite=%v", applied, wbOverwrite)
	}
	if p.targets[1].result == nil || p.targets[1].skipped != "" || p.notice != "同步完成。" {
		t.Fatalf("overwrite apply did not settle cleanly: %s notice=%q", b6SafePageSummary(p), p.notice)
	}
}

func TestB6MultiAgentUncheckAllDisablesPlanAndSkipsIO(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	inspectCalls, planCalls := 0, 0
	h.target.InspectFunc = func(context.Context, ports.AgentLocation) (ports.AgentTargetStatus, error) {
		inspectCalls++
		return ports.AgentTargetStatus{Path: "/demo/jushu.json", Exists: true}, nil
	}
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		planCalls++
		return ports.AgentPreview{Path: "/demo/jushu.json", Revision: "r", Added: []string{"chat-g1"}}, nil
	}

	h.a.toggleAgentSyncAgent(0, false)
	h.runAll()
	p := &h.a.agentSyncPage
	if len(p.view.Agents) != 0 || p.targets[0] != nil {
		t.Fatalf("uncheck all left Agents/targets: %+v", p.view)
	}
	if inspectCalls != 0 {
		t.Fatalf("unchecking last agent must not trigger Inspect: %d", inspectCalls)
	}
	m := h.a.agentSyncModel()
	if m.RequestHint != "请选择至少一个目标 Agent。" || m.CanPlan || m.CanApply || m.RequestValid || len(m.Targets) != 0 {
		t.Fatalf("empty Agents model projection wrong: hint=%q canPlan=%v valid=%v", m.RequestHint, m.CanPlan, m.RequestValid)
	}
	h.tt.Frame()
	if !h.tt.HasText("请选择至少一个目标 Agent。") {
		t.Fatal("empty Agents warning not rendered")
	}
	if btn, ok := h.tt.AccessByRole(ui.RoleButton, "生成预览"); !ok || !btn.Disabled {
		t.Fatal("生成预览 button must be disabled when no agent selected")
	}
	if btn, ok := h.tt.AccessByRole(ui.RoleButton, "确认写入…"); !ok || !btn.Disabled {
		t.Fatal("确认写入… button must be disabled when no agent selected")
	}

	h.a.planAgentSync()
	h.a.askAgentSyncApply()
	h.a.confirmAgentSyncApply()
	h.runAll()
	if inspectCalls != 0 || planCalls != 0 || p.view.ConfirmOpen {
		t.Fatalf("empty selection initiated IO or confirm: inspect=%d plan=%d", inspectCalls, planCalls)
	}

	// 全部取消后离页再回页：非首次进入不强制恢复 jushu，也不发起 Inspect。
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if len(p.view.Agents) != 0 || inspectCalls != 0 {
		t.Fatalf("ordinary return forced default agent or inspected with empty selection: %v calls=%d", p.view.Agents, inspectCalls)
	}

	// SecretMissing 优先级不变：明文缺失提示优先于无 Agent 提示，且显示补录控件。
	pv := newProbeCountingVault()
	h.a.keyVault = pv
	p.secretAvail = nil
	h.a.selectAgentSyncKey("key-1") // 重新选中并发起探测；下一行强制探测确保本用例从「明文已知缺失」开始
	h.a.probeAgentSyncSecret("key-1", true)
	h.runAll()
	m = h.a.agentSyncModel()
	if !m.SecretMissing || m.RequestHint != agentSyncMissingSecretHint || m.CanPlan {
		t.Fatalf("SecretMissing must take priority over empty-agent hint: secretMissing=%v hint=%q", m.SecretMissing, m.RequestHint)
	}
}

func TestB6MultiAgentUncheckDeletesTargetAndRecheckReinspects(t *testing.T) {
	h := startB6(t)
	b6SelectAgents(t, h, 1)
	if h.a.agentSyncPage.targets[1] == nil {
		t.Fatal("workbuddy target missing after check")
	}
	var inspected []ports.AgentKind
	h.target.InspectFunc = func(_ context.Context, loc ports.AgentLocation) (ports.AgentTargetStatus, error) {
		inspected = append(inspected, loc.Agent)
		return ports.AgentTargetStatus{Path: "/demo/" + string(loc.Agent) + ".json", Exists: true}, nil
	}

	h.a.toggleAgentSyncAgent(1, false)
	h.runAll()
	p := &h.a.agentSyncPage
	if _, ok := p.targets[1]; ok {
		t.Fatal("uncheck did not delete p.targets[1]")
	}
	if !slices.Equal(p.view.Agents, []int{0}) || !slices.Equal(inspected, []ports.AgentKind{ports.AgentJushu}) {
		t.Fatalf("uncheck selection/re-inspect wrong: agents=%v inspected=%v", p.view.Agents, inspected)
	}

	inspected = nil
	h.a.toggleAgentSyncAgent(1, true)
	h.runAll()
	if p.targets[1] == nil || p.targets[1].inspect.Status() != StatusReady {
		t.Fatal("re-check did not recreate workbuddy target with ready inspect")
	}
	if !slices.Equal(inspected, []ports.AgentKind{ports.AgentJushu, ports.AgentWorkbuddy}) {
		t.Fatalf("re-check did not re-inspect selected agents: %v", inspected)
	}
}

func TestB6MultiAgentApplyFailureContinuesWithoutRetry(t *testing.T) {
	h := startB6(t)
	b6SelectAllThree(t, h)
	b6Choose(t, h, "key-1", "chat-g1")

	pv := newProbeCountingVault()
	pv.set("key-1", b6VaultKey1Secret, nil)
	h.a.keyVault = pv
	h.a.probeAgentSyncSecret("key-1", true)
	h.runAll()

	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{
			Path: "/demo/" + string(req.Location.Agent) + ".json", Revision: "rev-" + string(req.Location.Agent),
			Added: []string{"chat-g1"},
		}, nil
	}
	b6Plan(t, h)
	getsBeforePlanEnd := pv.count()

	applyCalls := make(map[ports.AgentKind]int)
	var applyOrder []ports.AgentKind
	h.target.ApplyFunc = func(_ context.Context, req ports.AgentSyncRequest, rev string, _ bool) (ports.AgentSyncResult, error) {
		applyCalls[req.Location.Agent]++
		applyOrder = append(applyOrder, req.Location.Agent)
		if req.APIKey != b6VaultKey1Secret || rev != "rev-"+string(req.Location.Agent) {
			t.Errorf("Apply immutable input wrong for %s: rev=%q hasKey=%v", req.Location.Agent, rev, req.APIKey == b6VaultKey1Secret)
		}
		if req.Location.Agent == ports.AgentWorkbuddy {
			return ports.AgentSyncResult{}, errors.New("原子替换失败")
		}
		path := "/demo/" + string(req.Location.Agent) + ".json"
		return ports.AgentSyncResult{Path: path, BackupPath: path + ".bak", Added: 1}, nil
	}
	p := &h.a.agentSyncPage
	p.history = make([]agentsync.Record, 19) // 预置历史验证上限仍为 20。

	h.a.askAgentSyncApply()
	h.a.confirmAgentSyncApply()
	h.runAll()

	wantOrder := []ports.AgentKind{ports.AgentJushu, ports.AgentWorkbuddy, ports.AgentCodex}
	if !slices.Equal(applyOrder, wantOrder) {
		t.Fatalf("Apply must run sequentially jushu→workbuddy→codex without stopping on failure: %v", applyOrder)
	}
	for kind, n := range applyCalls {
		if n != 1 {
			t.Fatalf("Apply auto-retried %s: calls=%d", kind, n)
		}
	}
	if pv.count() != getsBeforePlanEnd+1 {
		t.Fatalf("Apply batch must read vault secret once for all agents: gets delta=%d", pv.count()-getsBeforePlanEnd)
	}
	if p.targets[0].result == nil || p.targets[0].err != "" || p.targets[2].result == nil || p.targets[2].err != "" {
		t.Fatalf("successful sibling results lost: %s", b6SafePageSummary(p))
	}
	if p.targets[1].result != nil || p.targets[1].err != "写入失败，未自动重试：原子替换失败" {
		t.Fatalf("failed target error wrong: %q", p.targets[1].err)
	}
	// 预置 19 条 + 2 条成功前插 → 上限 20，前两条为最新写入（codex、jushu）。
	if len(p.history) != 20 || p.history[0].Agent != "codex" || p.history[1].Agent != "jushu" {
		t.Fatalf("history records/limit wrong: len=%d first=%+v", len(p.history), p.history[:2])
	}
	if p.notice != "部分 Agent 未写入，详见各 Agent 结果。" {
		t.Fatalf("partial failure notice = %q", p.notice)
	}
	h.tt.Frame()
	for _, want := range []string{"已写入 · 新增 1 · 更新 0 · 删除 0", "写入失败，未自动重试：原子替换失败", "部分 Agent 未写入，详见各 Agent 结果。"} {
		if !h.tt.HasText(want) {
			t.Fatalf("block result/error or summary notice missing %q: %q", want, h.tt.Texts())
		}
	}
	assertNoB6Plaintext(t, h)
}

func TestB6MultiAgentApplyConfigChangedAndEmptyResultPerTarget(t *testing.T) {
	h := startB6(t)
	b6SelectAllThree(t, h)
	b6Choose(t, h, "key-1", "chat-g1")
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/" + string(req.Location.Agent), Revision: "r1", Added: []string{"chat-g1"}}, nil
	}
	b6Plan(t, h)
	h.target.ApplyFunc = func(_ context.Context, req ports.AgentSyncRequest, _ string, _ bool) (ports.AgentSyncResult, error) {
		switch req.Location.Agent {
		case ports.AgentJushu:
			return ports.AgentSyncResult{}, ports.ErrAgentConfigChanged
		case ports.AgentWorkbuddy:
			return ports.AgentSyncResult{Path: ""}, nil // 返回空 Path
		default:
			return ports.AgentSyncResult{Path: "/demo/codex-ok.json", Added: 1}, nil
		}
	}
	h.a.askAgentSyncApply()
	h.a.confirmAgentSyncApply()
	h.runAll()

	p := &h.a.agentSyncPage
	if p.targets[0].err != "配置或选择已变化，请重新生成预览；本次未写入。" || p.targets[0].preview != nil || p.targets[0].result != nil {
		t.Fatalf("ErrAgentConfigChanged target handling wrong: %+v", p.targets[0])
	}
	if p.targets[1].err != "写入未返回有效结果，请检查预览后由你决定是否重试。" || p.targets[1].result != nil {
		t.Fatalf("empty Path target handling wrong: %+v", p.targets[1])
	}
	if p.targets[2].result == nil || p.targets[2].err != "" || len(p.history) != 1 || p.history[0].Agent != "codex" {
		t.Fatalf("codex success should be recorded despite siblings failing: %+v", p.targets[2])
	}
	if p.notice != "部分 Agent 未写入，详见各 Agent 结果。" || p.opErr != "" {
		t.Fatalf("summary notice/opErr wrong: notice=%q opErr=%q", p.notice, p.opErr)
	}
}

func TestB6MultiAgentApplyRequestMismatchInvalidatesAllPreviews(t *testing.T) {
	h := startB6(t)
	b6SelectAllThree(t, h)
	b6Choose(t, h, "key-1", "chat-g1")
	applies := 0
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		applies++
		return ports.AgentSyncResult{Path: "/demo/x.json"}, nil
	}
	b6Plan(t, h)
	h.a.askAgentSyncApply()
	if !h.a.agentSyncPage.view.ConfirmOpen {
		t.Fatal("confirm dialog did not open")
	}
	// 绕过动作直接篡改选择，模拟未走正常失效流程的选择漂移。
	h.a.agentSyncPage.view.ModelIDs = append([]string(nil), "chat-both")
	if h.a.agentSyncCanApply() {
		t.Fatal("agentSyncCanApply ignored request mismatch")
	}
	h.a.confirmAgentSyncApply()
	if applies != 0 {
		t.Fatalf("mismatched preview must never be applied: applies=%d", applies)
	}
	// 正常选择动作触发统一失效：清空全部 target 的预览/请求并关闭弹窗。
	h.a.toggleAgentSyncModel("chat-both", true)
	if b6AnyPreview(&h.a.agentSyncPage) || h.a.agentSyncPage.targets[0].request.KeyID != "" || h.a.agentSyncPage.view.ConfirmOpen {
		t.Fatalf("selection change did not invalidate multi previews: %s", b6SafePageSummary(&h.a.agentSyncPage))
	}
}

func TestB6MultiAgentSecretMissingPreservesBackfillAndDefaultInit(t *testing.T) {
	h := startB6(t)
	p := &h.a.agentSyncPage
	if !slices.Equal(p.view.Agents, []int{0}) || !p.agentsInit {
		t.Fatalf("agentsInit/default jushu invariant broken: %+v", p.view.Agents)
	}
	// 登出触发 resetPage 后 agentsInit 归零，新会话首次进入重新默认 jushu。
	p.view.Agents = []int{2}
	p.resetPage()
	if p.agentsInit || len(p.view.Agents) != 0 || p.targets != nil {
		t.Fatal("resetPage must clear agentsInit, Agents and targets")
	}
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if !p.agentsInit || !slices.Equal(p.view.Agents, []int{0}) {
		t.Fatalf("enterAgentSync after reset must re-init jushu: %v", p.view.Agents)
	}

	// 补录明文语义不受多选影响。
	pv := newProbeCountingVault()
	h.a.keyVault = pv
	p.secretAvail = nil
	h.a.selectAgentSyncKey("key-1")
	h.runAll()
	m := h.a.agentSyncModel()
	if !m.SecretMissing {
		t.Fatal("expected SecretMissing with empty backfill vault")
	}
	secret := strings.TrimRight(m.Key.KeyPrefix, "*") + "-multi-backfill-123"
	h.a.saveAgentSyncSecret(secret)
	h.runAll()
	if m2 := h.a.agentSyncModel(); m2.SecretMissing {
		t.Fatal("backfill secret must clear SecretMissing in multi-agent mode")
	}
}

func b6PlanWithFiles(t *testing.T, h *harness) {
	t.Helper()
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		if req.APIKey != b6VaultKey1Secret {
			t.Errorf("Plan request missing injected plaintext for %s", req.Location.Agent)
		}
		return ports.AgentPreview{
			Path: "/demo/agent-home/.jushu/models.json", Revision: "rev-files", Added: []string{"chat-g1"},
			Files: []ports.AgentPreviewFile{{
				Path: "/demo/agent-home/.jushu/models.json", Language: "json",
				Content: `{"apiKey":"` + req.APIKey + `","model":"chat-g1"}`,
			}},
		}, nil
	}
}

func TestB6AgentSyncPreviewAutoOpenShowCloseAndPlaintextBoundary(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	b6PlanWithFiles(t, h)
	b6Plan(t, h)

	p := &h.a.agentSyncPage
	if !p.view.PreviewOpen {
		t.Fatal("Plan completion on route with non-empty Files must auto-open PreviewOpen")
	}
	fileContent := p.targets[0].preview.Files[0].Content
	if !strings.Contains(fileContent, b6VaultKey1Secret) {
		t.Fatal("test fixture must place real plaintext into Files[].Content")
	}
	h.tt.Frame()
	if !h.tt.HasText("配置预览") || !h.tt.HasText(fileContent) {
		t.Fatalf("preview modal must render title and raw file content: %q", h.tt.Texts())
	}
	// 弹窗打开时 Files[].Content 与弹窗渲染文本允许含明文，其余面仍须无明文。
	assertNoB6Plaintext(t, h)

	actions := h.a.agentSyncActions()
	if actions.ShowPreview == nil || actions.ClosePreview == nil {
		t.Fatal("agentSyncActions must wire ShowPreview and ClosePreview")
	}
	actions.ClosePreview()
	h.tt.Frame()
	if p.view.PreviewOpen || h.tt.HasText("配置预览") || h.tt.HasText(fileContent) {
		t.Fatal("ClosePreview must close modal and stop rendering file content")
	}
	assertNoB6Plaintext(t, h)

	actions.ShowPreview()
	if !p.view.PreviewOpen {
		t.Fatal("ShowPreview with Files present on route must open modal")
	}
	p.applying = true
	actions.ClosePreview()
	if !p.view.PreviewOpen {
		t.Fatal("ClosePreview must not close while applying")
	}
	p.applying = false
	actions.ClosePreview()
	if p.view.PreviewOpen {
		t.Fatal("ClosePreview must close when not applying")
	}

	// ShowPreview 守卫：busy、离页、未登录、无 Files 均不得打开。
	p.busy = agentsync.BusyInspecting
	actions.ShowPreview()
	if p.view.PreviewOpen {
		t.Fatal("ShowPreview must be blocked while busy")
	}
	p.busy = agentsync.BusyNone
	h.a.activeRoute = RouteOverview
	actions.ShowPreview()
	if p.view.PreviewOpen {
		t.Fatal("ShowPreview must be blocked off route")
	}
	h.a.activeRoute = RouteAgentSync
	h.a.phase = PhaseAnonymous
	actions.ShowPreview()
	if p.view.PreviewOpen {
		t.Fatal("ShowPreview must be blocked when unauthenticated")
	}
	h.a.phase = PhaseAuthenticated
	savedFiles := p.targets[0].preview.Files
	p.targets[0].preview.Files = nil
	actions.ShowPreview()
	if p.view.PreviewOpen {
		t.Fatal("ShowPreview must not open when no target has Files")
	}
	p.targets[0].preview.Files = savedFiles

	// 选择变化复位 PreviewOpen。
	actions.ShowPreview()
	if !p.view.PreviewOpen {
		t.Fatal("precondition: modal reopened before selection change")
	}
	h.a.toggleAgentSyncModel("chat-g1", false)
	h.runAll()
	if p.view.PreviewOpen {
		t.Fatal("model selection change must reset PreviewOpen")
	}

	// 离页复位 PreviewOpen，且 close 时 UI 不再渲染弹窗文本。
	h.a.toggleAgentSyncModel("chat-g1", true)
	h.runAll()
	b6Plan(t, h)
	if !p.view.PreviewOpen {
		t.Fatal("precondition: re-plan reopened modal")
	}
	h.a.navigate(RouteOverview)
	h.runAll()
	if p.view.PreviewOpen {
		t.Fatal("leaveAgentSync must reset PreviewOpen")
	}
	h.tt.Frame()
	assertNoB6Plaintext(t, h)
}

func TestB6AgentSyncPreviewNotOpenedWithoutFilesOrOffRouteCompletion(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")

	h.target.PlanFunc = func(_ context.Context, _ ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "rev-empty-files", Added: []string{"chat-g1"}}, nil
	}
	b6Plan(t, h)
	if h.a.agentSyncPage.view.PreviewOpen {
		t.Fatal("Plan without Files must not auto-open PreviewOpen")
	}

	b6PlanWithFiles(t, h)
	var jobs b4JobQueue
	h.a.async = jobs.async
	h.a.planAgentSync()
	if h.a.agentSyncPage.busy != agentsync.BusyPlanning || len(jobs.jobs) == 0 {
		t.Fatalf("expected queued background Plan, busy=%v jobs=%d", h.a.agentSyncPage.busy, len(jobs.jobs))
	}
	h.a.navigate(RouteOverview)
	drainB6Jobs(t, h, &jobs)
	if h.a.agentSyncPage.view.PreviewOpen {
		t.Fatal("Plan completing after leaving route must not open PreviewOpen")
	}
	h.tt.Frame()
	assertNoB6Plaintext(t, h)
}
