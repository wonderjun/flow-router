package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
	"flow-router/internal/ports/portstest"
	"flow-router/internal/views/agentsync"

	"github.com/egoist/mygo/ui"
)

const (
	b6VaultKey1Secret = "fk-b6-local-plain-key1-9f8e7d6c5b"
	b6VaultKey2Secret = "fk-b6-local-plain-key2-1a2b3c4d5e"
)

func b6SafePageSummary(p *agentSyncPageState) string {
	targets := make([]string, 0, len(p.targets))
	for agent, t := range p.targets {
		targets = append(targets, fmt.Sprintf("%d:inspect=%v,hasPreview=%v,hasResult=%v,err=%q,skipped=%q", agent, t.inspect.Status(), t.preview != nil, t.result != nil, t.err, t.skipped))
	}
	slices.Sort(targets)
	return fmt.Sprintf("key=%s agents=%v models=%v data=%v targets=%v busy=%s applying=%v history=%d opErr=%q notice=%q",
		p.view.KeyID, p.view.Agents, p.view.ModelIDs, p.data.Status(), targets, p.busy, p.applying, len(p.history), p.opErr, p.notice)
}

func b6AnyPreview(p *agentSyncPageState) bool {
	for _, t := range p.targets {
		if t != nil && t.preview != nil {
			return true
		}
	}
	return false
}

func b6PreviewSummaryFields(p *ports.AgentPreview) string {
	if p == nil {
		return ""
	}
	// 明文例外：AgentPreview.Files[].Content 是将要写入的文件原文，允许含 apiKey 明文；
	// 这里只拼接摘要字段，绝不拼接 Files[].Content。
	return strings.Join([]string{
		p.Path, p.Revision, strings.Join(p.Added, " "), strings.Join(p.Updated, " "),
		strings.Join(p.Removed, " "), strings.Join(p.Conflicts, " "), fmt.Sprint(p.AvailableModelsChanged),
	}, " ")
}

func assertNoB6Plaintext(t *testing.T, h *harness) {
	t.Helper()
	p := &h.a.agentSyncPage
	m := h.a.agentSyncModel()
	parts := []string{
		p.opErr, p.notice, p.view.KeyID, fmt.Sprint(p.view.Agents), fmt.Sprint(p.view.Overwrite),
		strings.Join(p.view.ModelIDs, " "), fmt.Sprint(p.history), m.KeyInvalid, m.RequestHint, m.OperationErr, m.Notice,
		fmt.Sprint(m.DataErr), fmt.Sprint(m.Keys), fmt.Sprint(m.Models),
	}
	for _, r := range p.history {
		parts = append(parts, r.Path, r.BackupPath, r.Agent, r.KeyID)
	}
	for agent, tg := range p.targets {
		if tg.request.APIKey != "" {
			t.Fatalf("p.targets[%d].request carried plaintext", agent)
		}
		parts = append(parts, tg.err, tg.skipped, tg.inspect.data.Path, fmt.Sprint(tg.inspect.Err()),
			tg.request.KeyID, fmt.Sprint(tg.request.Models), b6PreviewSummaryFields(tg.preview))
		if tg.result != nil {
			parts = append(parts, tg.result.Path, tg.result.BackupPath)
		}
	}
	// 弹窗允许把 Files[].Content 原文渲染到 UI；仅当弹窗打开时排除弹窗自身的文本节点，
	// 其余所有 UI 文本（含非弹窗页面文案）仍必须不含明文。弹窗关闭时扫描全部 UI 文本。
	modalTexts := map[string]bool{"配置预览": true}
	for _, tg := range m.Targets {
		parts = append(parts, tg.Kind, tg.Path, tg.Err, tg.Skipped, fmt.Sprint(tg.InspectErr), b6PreviewSummaryFields(tg.Preview))
		if tg.Result != nil {
			parts = append(parts, tg.Result.Path, tg.Result.BackupPath)
		}
		if tg.Preview != nil {
			for _, f := range tg.Preview.Files {
				modalTexts[f.Content] = true
				modalTexts[tg.Kind+"："+f.Path] = true
			}
		}
	}
	if m.Key != nil {
		parts = append(parts, m.Key.KeyID, m.Key.Name, m.Key.KeyPrefix, m.Key.Description, m.Key.CreditUsed)
	}
	for _, text := range h.tt.Texts() {
		if p.view.PreviewOpen && modalTexts[text] {
			continue
		}
		parts = append(parts, text)
	}
	joined := strings.Join(parts, "\n")
	if strings.Contains(joined, b6VaultKey1Secret) || strings.Contains(joined, b6VaultKey2Secret) {
		t.Fatal("plaintext leaked into UI, state, summary fields, notice, or history")
	}
}

// b6BuildRequests 测试辅助：串起两层选择校验与逐目标请求生成。
func b6BuildRequests(a *App, gateSecret bool) (map[int]ports.AgentSyncRequest, string, bool) {
	sel, hint, ok := a.buildAgentSyncSelection(gateSecret)
	if !ok {
		return nil, hint, false
	}
	reqs, reqHint, reqOK := a.buildAgentSyncRequests(sel)
	if reqHint != "" {
		hint = reqHint
	}
	return reqs, hint, reqOK
}

func b6Key(id string, groups ...string) apikey.Key {
	return apikey.Key{
		KeyID: id, Name: "密钥 " + id, KeyPrefix: "fk-demo****", Status: apikey.StatusActive,
		ExpireAt: b4AppNow().AddDate(0, 0, 10), PlatformGroupIDs: groups,
	}
}

func b6Model(id, format, protocol string, groups ...string) catalog.Model {
	return catalog.Model{
		ModelKey: id, ModelName: "模型 " + id,
		Protocols: []catalog.Protocol{{ProtocolType: protocol, ApiFormat: format}},
		Groups:    b6Groups(groups...),
	}
}

func b6Groups(ids ...string) []catalog.Group {
	out := make([]catalog.Group, 0, len(ids))
	for _, id := range ids {
		out = append(out, catalog.Group{PlatformGroupID: id, GroupName: "分组 " + id})
	}
	return out
}

func b6Catalog() []catalog.Model {
	return []catalog.Model{
		b6Model("chat-g1", catalog.ApiFormatChatCompletions, catalog.ProtocolOpenAI, "g1"),
		b6Model("responses-g1", catalog.ApiFormatResponses, catalog.ProtocolOpenAI, "g1"),
		b6Model("messages-g1", catalog.ApiFormatMessages, catalog.ProtocolAnthropic, "g1"),
		b6Model("wrong-protocol", catalog.ApiFormatChatCompletions, catalog.ProtocolAnthropic, "g1"),
		b6Model("chat-g2", catalog.ApiFormatChatCompletions, catalog.ProtocolOpenAI, "g2"),
		b6Model("chat-both", catalog.ApiFormatChatCompletions, catalog.ProtocolOpenAI, "g1", "g2"),
		b6Model("", catalog.ApiFormatChatCompletions, catalog.ProtocolOpenAI, "g1"),
		b6Model("duplicate", catalog.ApiFormatChatCompletions, catalog.ProtocolOpenAI, "g1"),
		b6Model("duplicate", catalog.ApiFormatChatCompletions, catalog.ProtocolOpenAI, "g2"),
	}
}

func startB6(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.a.router.Transition = ui.TransitionNone
	h.now = b4AppNow()
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) {
		return []apikey.Key{b6Key("key-1", "g1"), b6Key("key-2", "g2"), b6Key("key-empty")}, nil
	}
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) { return b6Catalog(), nil }
	h.startAuthenticated()
	vault := &portstest.MemKeyVault{}
	_ = vault.Put(context.Background(), "key-1", b6VaultKey1Secret)
	_ = vault.Put(context.Background(), "key-2", b6VaultKey2Secret)
	h.a.keyVault = vault
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if h.a.agentSyncPage.data.Status() != StatusReady || h.a.agentSyncPage.busy != "" {
		t.Fatalf("B6 first load failed: data=%v err=%v busy=%v", h.a.agentSyncPage.data.Status(), h.a.agentSyncPage.data.Err(), h.a.agentSyncPage.busy)
	}
	if !slices.Equal(h.a.agentSyncPage.view.Agents, []int{0}) {
		t.Fatalf("first entry must default to jushu only: %v", h.a.agentSyncPage.view.Agents)
	}
	return h
}

func b6Choose(t *testing.T, h *harness, keyID string, modelIDs ...string) {
	t.Helper()
	h.a.selectAgentSyncKey(keyID)
	h.runAll()
	for _, id := range modelIDs {
		h.a.toggleAgentSyncModel(id, true)
		h.runAll()
	}
}

func b6Plan(t *testing.T, h *harness) {
	t.Helper()
	h.a.planAgentSync()
	h.runAll()
	p := &h.a.agentSyncPage
	if t0 := p.targets[0]; t0 == nil || t0.preview == nil {
		t.Fatalf("jushu preview missing: %s texts=%q", b6SafePageSummary(p), h.tt.Texts())
	}
}

func TestB6FirstLoadRetryAndRouteRoundTrip(t *testing.T) {
	h := newHarness(t)
	h.a.router.Transition = ui.TransitionNone
	h.now = b4AppNow()
	listCalls, modelCalls := 0, 0
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) {
		listCalls++
		if listCalls == 1 {
			return nil, errors.New("目录暂时离线")
		}
		return []apikey.Key{b6Key("key-1", "g1")}, nil
	}
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		modelCalls++
		return b6Catalog(), nil
	}
	h.startAuthenticated()
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if listCalls != 1 || modelCalls != 0 || !h.tt.HasText("暂时无法加载同步目录") {
		t.Fatalf("first failure not isolated: list=%d models=%d texts=%q", listCalls, modelCalls, h.tt.Texts())
	}
	h.a.refreshAgentSync()
	h.runAll()
	if listCalls != 2 || modelCalls != 1 || h.a.agentSyncPage.data.Status() != StatusReady {
		t.Fatalf("retry failed: list=%d models=%d status=%v", listCalls, modelCalls, h.a.agentSyncPage.data.Status())
	}
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if listCalls != 3 || modelCalls != 2 {
		t.Fatalf("route round trip did not reload metadata: list=%d models=%d", listCalls, modelCalls)
	}
	h.tt.Frame()
	h.tt.Frame()
	if listCalls != 3 || modelCalls != 2 {
		t.Fatalf("render frames repeated metadata IO: list=%d models=%d", listCalls, modelCalls)
	}
}

func TestB6APIKeyPrefillAndProtocolGroupFiltering(t *testing.T) {
	h := startB6(t)
	h.a.agentSyncKeyID = "key-1"
	h.a.agentSyncPage.view.KeyID = ""
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if h.a.agentSyncPage.view.KeyID != "key-1" {
		t.Fatalf("APIKEY prefill lost: %+v", h.a.agentSyncPage.view)
	}
	got := make([]string, 0)
	for _, m := range h.a.agentSyncModel().Models {
		got = append(got, m.ModelKey)
	}
	if !slices.Equal(got, []string{"chat-g1", "chat-both"}) {
		t.Fatalf("protocol/group filtering = %v", got)
	}
	b6Choose(t, h, "key-1", "chat-g1")
	b6Plan(t, h)
	req := h.a.agentSyncPage.targets[0].request
	if req.KeyID != "key-1" || len(req.Models) != 1 || req.Models[0].ModelKey != "chat-g1" || req.APIKey != "" {
		t.Fatal("metadata request mismatch or t.request carried plaintext")
	}
	assertNoB6Plaintext(t, h)
}

func TestB6InvalidExpiredRevokedAndMalformedAuthorizationCannotSync(t *testing.T) {
	h := startB6(t)
	expired := b6Key("expired", "g1")
	expired.ExpireAt = h.now.Add(-time.Hour)
	revoked := b6Key("revoked", "g1")
	revoked.Status = apikey.StatusRevoked
	duplicateGroups := b6Key("duplicate-groups", "g1", "g1")
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) {
		return []apikey.Key{b6Key("key-1", "g1"), expired, revoked, b6Key("empty-groups"), duplicateGroups}, nil
	}
	for _, id := range []string{"missing", "expired", "revoked", "empty-groups", "duplicate-groups"} {
		h.a.agentSyncKeyID = id
		h.a.agentSyncPage.view.KeyID = ""
		h.a.refreshAgentSync()
		h.runAll()
		if h.a.agentSyncPage.view.KeyID != "" || len(h.a.agentSyncModel().Models) != 0 {
			t.Fatalf("invalid key %q remained selectable: %+v", id, h.a.agentSyncPage.view)
		}
		if _, _, ok := h.a.buildAgentSyncSelection(true); ok {
			t.Fatalf("invalid key %q produced a valid selection", id)
		}
		if _, _, ok := b6BuildRequests(h.a, true); ok {
			t.Fatalf("invalid key %q produced requests", id)
		}
	}
}

func TestB6AgentToggleInvalidatesPreviewAndGuardsSelection(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	b6Plan(t, h)
	inspectCalls := 0
	h.target.InspectFunc = func(_ context.Context, loc ports.AgentLocation) (ports.AgentTargetStatus, error) {
		inspectCalls++
		return ports.AgentTargetStatus{Path: "/demo/agent-home/" + string(loc.Agent) + ".json", Exists: true}, nil
	}

	h.a.toggleAgentSyncAgent(1, true)
	h.runAll()
	if !slices.Equal(h.a.agentSyncPage.view.Agents, []int{0, 1}) || b6AnyPreview(&h.a.agentSyncPage) || inspectCalls != 2 {
		t.Fatalf("agent toggle failed to invalidate/re-inspect: %s inspects=%d", b6SafePageSummary(&h.a.agentSyncPage), inspectCalls)
	}
	model := h.a.agentSyncModel()
	if len(model.Targets) != 2 || model.Targets[1].Agent != 1 || model.Targets[1].Kind != string(ports.AgentWorkbuddy) || !h.tt.HasText("workbuddy：/demo/agent-home/workbuddy.json · 目标配置已存在") {
		t.Fatalf("agent model target projection wrong: %+v", model.Targets)
	}

	h.a.toggleAgentSyncAgent(1, true)
	h.a.toggleAgentSyncAgent(-1, true)
	h.a.toggleAgentSyncAgent(len(ports.AgentOrder), true)
	h.a.toggleAgentSyncAgent(-1, false)
	h.runAll()
	if !slices.Equal(h.a.agentSyncPage.view.Agents, []int{0, 1}) || inspectCalls != 2 {
		t.Fatal("same or invalid agent index changed selection/inspected")
	}
	h.a.toggleAgentSyncAgent(1, false)
	h.runAll()
	if !slices.Equal(h.a.agentSyncPage.view.Agents, []int{0}) || inspectCalls != 3 {
		t.Fatalf("uncheck agent did not prune and inspect remaining: %s inspects=%d", b6SafePageSummary(&h.a.agentSyncPage), inspectCalls)
	}
	if _, ok := h.a.agentSyncPage.targets[1]; ok {
		t.Fatal("deselected agent target entry was not deleted")
	}

	h.a.agentSyncPage.busy = agentsync.BusyPlanning
	h.a.toggleAgentSyncAgent(2, true)
	h.a.toggleAgentSyncAgent(0, false)
	h.a.agentSyncPage.busy = agentsync.BusyNone
	if !slices.Equal(h.a.agentSyncPage.view.Agents, []int{0}) {
		t.Fatal("busy guard allowed agent toggle")
	}
}

func TestB6SelectionAndReloadInvalidatePreviewWithoutWriting(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1", "chat-both")
	b6Plan(t, h)
	h.a.toggleAgentSyncModel("chat-both", false)
	h.runAll()
	if b6AnyPreview(&h.a.agentSyncPage) || h.a.agentSyncCanApply() {
		t.Fatal("model change left an applicable preview")
	}
	b6Plan(t, h)
	h.a.refreshAgentSync()
	h.runAll()
	if p := &h.a.agentSyncPage; p.targets[0].preview != nil || p.targets[0].request.KeyID != "" {
		t.Fatal("reload left an old request/preview")
	}
	h.a.setAllAgentSyncModels(false)
	h.runAll()
	h.a.planAgentSync()
	h.runAll()
	if h.a.agentSyncPage.targets[0].preview != nil || h.a.agentSyncModel().CanPlan {
		t.Fatal("empty model selection on absent target produced a preview or canPlan")
	}
}

func TestB6BulkModelButtonsReplaceSelectionAndInvalidatePreviewOnce(t *testing.T) {
	for _, tc := range []struct {
		name    string
		button  string
		initial []string
		want    []string
	}{
		{name: "全选", button: "全选可用模型", initial: []string{"chat-g1"}, want: []string{"chat-g1", "chat-both"}},
		{name: "清空", button: "清空模型选择", initial: []string{"chat-g1", "chat-both"}, want: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := startB6(t)
			h.a.selectAgentSyncKey("key-1")
			h.runAll()
			inspectCalls := 0
			h.target.InspectFunc = func(context.Context, ports.AgentLocation) (ports.AgentTargetStatus, error) {
				inspectCalls++
				return ports.AgentTargetStatus{Path: "/demo/existing.json", Exists: true}, nil
			}
			for _, id := range tc.initial {
				h.a.toggleAgentSyncModel(id, true)
				h.runAll()
			}
			b6Plan(t, h)
			inspectCalls = 0
			seq := h.a.agentSyncPage.opSeq

			// 一次真实点击后只放行一次 dispatcher；不得逐项调用 ToggleModel 来绕过 busy 门。
			if err := h.tt.Click(tc.button); err != nil {
				t.Fatal(err)
			}
			h.runAll()
			if !slices.Equal(h.a.agentSyncPage.view.ModelIDs, tc.want) {
				t.Fatalf("bulk selection = %v, want %v", h.a.agentSyncPage.view.ModelIDs, tc.want)
			}
			// 模型勾选只使预览失效：不触发任何 Inspect IO，opSeq 只随失效推进一步。
			if inspectCalls != 0 || h.a.agentSyncPage.opSeq != seq+1 {
				t.Fatalf("bulk action triggered Inspect IO: inspects=%d opSeq=%d wantSeq=%d", inspectCalls, h.a.agentSyncPage.opSeq, seq+1)
			}
			if b6AnyPreview(&h.a.agentSyncPage) || h.a.agentSyncPage.targets[0].request.KeyID != "" || h.a.agentSyncCanApply() {
				t.Fatalf("bulk change retained old preview: %s", b6SafePageSummary(&h.a.agentSyncPage))
			}
		})
	}
}

func TestB6BulkModelSelectionCannotChangeDuringApply(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	b6Plan(t, h)
	var jobs b4JobQueue
	h.a.async = jobs.async
	h.a.askAgentSyncApply()
	h.a.confirmAgentSyncApply()
	before := slices.Clone(h.a.agentSyncPage.view.ModelIDs)

	h.a.setAllAgentSyncModels(true)
	h.a.setAllAgentSyncModels(false)
	if !slices.Equal(h.a.agentSyncPage.view.ModelIDs, before) || !h.a.agentSyncPage.applying || len(jobs.jobs) != 1 {
		t.Fatalf("in-flight Apply allowed selection changes: ids=%v jobs=%d state=%s", h.a.agentSyncPage.view.ModelIDs, len(jobs.jobs), b6SafePageSummary(&h.a.agentSyncPage))
	}
}

// TestB6ModelSelectionNeverInspectsButAgentAndRefreshDo 锁定
// “预览失效/目标 Inspect 失效”拆分：连续勾选、全选、换密钥不发起任何
// Inspect IO；进入页面、Agent 勾选变化与显式刷新才会按当前选中集合重新 Inspect。
func TestB6ModelSelectionNeverInspectsButAgentAndRefreshDo(t *testing.T) {
	h := startB6(t)
	inspectCalls := 0
	h.target.InspectFunc = func(_ context.Context, loc ports.AgentLocation) (ports.AgentTargetStatus, error) {
		inspectCalls++
		return ports.AgentTargetStatus{Path: "/demo/agent-home/" + string(loc.Agent) + "/config", Exists: true}, nil
	}
	h.a.refreshAgentSync()
	h.runAll()
	if inspectCalls != 1 {
		t.Fatalf("explicit refresh did not inspect once for single selection: %d", inspectCalls)
	}

	h.a.selectAgentSyncKey("key-1")
	h.runAll()
	for i := 0; i < 4; i++ {
		h.a.toggleAgentSyncModel("chat-g1", i%2 == 0)
		h.runAll()
	}
	h.a.setAllAgentSyncModels(true)
	h.runAll()
	h.a.setAllAgentSyncModels(false)
	h.runAll()
	if inspectCalls != 1 {
		t.Fatalf("key/model selection triggered Inspect IO: %d", inspectCalls)
	}
	if len(h.a.agentSyncModel().Models) == 0 {
		t.Fatal("catalog disappeared after selection churn")
	}

	h.a.toggleAgentSyncAgent(1, true)
	h.runAll()
	if inspectCalls != 3 || h.a.agentSyncPage.targets[1].inspect.data.Path != "/demo/agent-home/workbuddy/config" {
		t.Fatalf("agent toggle did not inspect all selected targets: %d", inspectCalls)
	}
	h.a.toggleAgentSyncAgent(0, false)
	h.runAll()
	if inspectCalls != 4 || h.a.agentSyncPage.targets[0] != nil {
		t.Fatalf("unchecking jushu left target entry or skipped inspect: calls=%d", inspectCalls)
	}
	h.a.refreshAgentSync()
	h.runAll()
	if inspectCalls != 5 || h.a.agentSyncPage.targets[1].inspect.data.Path != "/demo/agent-home/workbuddy/config" {
		t.Fatalf("refresh did not inspect selected agent target: %d", inspectCalls)
	}
	h.tt.Frame()
	h.tt.Frame()
	if inspectCalls != 5 {
		t.Fatalf("render frames repeated Inspect: %d", inspectCalls)
	}
}

// TestB6FailedApplyCrossRouteRefreshesTargetOnReturn 锁定 P2 回归：
// 离页发生在 Apply 失败完成之前或之后，回页都必须重新 Inspect ——
// 目标失效与 Apply 取消解耦，不得因错误分支提前返回而沿用陈旧缓存。
func TestB6FailedApplyCrossRouteRefreshesTargetOnReturn(t *testing.T) {
	for _, tc := range []struct {
		name            string
		returnBeforeEnd bool
	}{
		{name: "完成后回页", returnBeforeEnd: false},
		{name: "完成前回页", returnBeforeEnd: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := startB6(t)
			b6Choose(t, h, "key-1", "chat-g1")
			b6Plan(t, h)
			exists := false
			inspectCalls := 0
			h.target.InspectFunc = func(context.Context, ports.AgentLocation) (ports.AgentTargetStatus, error) {
				inspectCalls++
				return ports.AgentTargetStatus{Path: "/demo/agent-home/.jushu/models.json", Exists: exists}, nil
			}
			h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
				return ports.AgentSyncResult{}, ports.ErrAgentConfigChanged
			}
			var jobs b4JobQueue
			h.a.async = jobs.async
			h.a.askAgentSyncApply()
			h.a.confirmAgentSyncApply()
			if !h.a.agentSyncPage.applying {
				t.Fatal("apply did not start")
			}
			// 写入被拒的同时外部仍创建了配置：失败完成时必须能观察新状态。
			exists = true
			drain := func() {
				t.Helper()
				for len(jobs.jobs) > 0 {
					jobs.runNext(t)
					h.disp.RunAll()
				}
				h.runAll()
			}

			h.a.navigate(RouteOverview)
			if tc.returnBeforeEnd {
				h.a.navigate(RouteAgentSync)
				h.runAll()
				// Apply 在途（busy）：即使已回页也不得发起 Inspect。
				if inspectCalls != 0 {
					t.Fatalf("in-flight apply allowed inspect: %d", inspectCalls)
				}
				before := inspectCalls
				drain() // 失败完成释放 busy → 仍在 Agent 页，立即补发 Inspect。
				if inspectCalls <= before {
					t.Fatal("failed apply did not re-inspect on the agent route")
				}
			} else {
				drain() // Apply 失败完成（离页状态）：保持 Idle，回页再补读。
				if h.a.agentSyncPage.targets[0].inspect.Status() != StatusIdle {
					t.Fatalf("off-route completion must leave inspect idle: %+v", h.a.agentSyncPage.targets[0].inspect)
				}
				before := inspectCalls
				h.a.navigate(RouteAgentSync)
				h.runAll()
				drain()
				if inspectCalls <= before {
					t.Fatal("route return did not re-inspect after off-route failure")
				}
			}
			t0 := h.a.agentSyncPage.targets[0]
			if h.a.agentSyncPage.applying || t0.err == "" || h.a.agentSyncPage.notice == "" {
				t.Fatalf("apply failure did not settle: %+v", b6SafePageSummary(&h.a.agentSyncPage))
			}
			if t0.inspect.Status() != StatusReady || !t0.inspect.Data().Exists {
				t.Fatalf("stale target state survived failed apply round trip: %+v", t0.inspect)
			}
			// 新目标状态必须反映到空清空门控：先清空模型选择再校验。
			h.a.toggleAgentSyncModel("chat-g1", false)
			h.runAll()
			if len(h.a.agentSyncPage.view.ModelIDs) != 0 {
				t.Fatalf("model deselect failed: %+v", h.a.agentSyncPage.view.ModelIDs)
			}
			if _, hint, ok := b6BuildRequests(h.a, true); !ok || !strings.Contains(hint, "清空已有托管项") {
				t.Fatalf("empty clear still gated by stale state: ok=%v hint=%q", ok, hint)
			}
			if len(h.a.agentSyncPage.history) != 0 || t0.result != nil {
				t.Fatalf("failed apply leaked result/history: %+v", b6SafePageSummary(&h.a.agentSyncPage))
			}
		})
	}
}

func TestB6MultiAgentLocationsMapToSelectedKinds(t *testing.T) {
	h := startB6(t)
	var inspectLocations, planLocations []ports.AgentLocation
	h.target.InspectFunc = func(_ context.Context, loc ports.AgentLocation) (ports.AgentTargetStatus, error) {
		inspectLocations = append(inspectLocations, loc)
		return ports.AgentTargetStatus{Path: "/demo/agent-home/" + string(loc.Agent) + ".json", Exists: true}, nil
	}
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		planLocations = append(planLocations, req.Location)
		return ports.AgentPreview{Path: "/demo/" + string(req.Location.Agent) + ".json", Revision: "r1", Added: []string{"chat-g1"}}, nil
	}
	b6Choose(t, h, "key-1", "chat-g1")

	h.a.toggleAgentSyncAgent(2, true) // 乱序勾选，内部仍按升序规范
	h.a.toggleAgentSyncAgent(1, true) // Inspect 在途 busy 期间守卫拦截第二次 toggle
	if !slices.Equal(h.a.agentSyncPage.view.Agents, []int{0, 2}) {
		t.Fatalf("busy guard did not hold during Inspect: %v", h.a.agentSyncPage.view.Agents)
	}
	h.runAll()
	h.a.toggleAgentSyncAgent(1, true)
	h.runAll()
	if !slices.Equal(h.a.agentSyncPage.view.Agents, []int{0, 1, 2}) {
		t.Fatalf("Agents not normalized ascending: %v", h.a.agentSyncPage.view.Agents)
	}
	wantLocs := []ports.AgentLocation{
		{UserID: "u1", Agent: ports.AgentJushu},
		{UserID: "u1", Agent: ports.AgentWorkbuddy},
		{UserID: "u1", Agent: ports.AgentCodex},
	}
	if len(inspectLocations) != 5 || !slices.Equal(inspectLocations[len(inspectLocations)-3:], wantLocs) {
		t.Fatalf("inspect locations = %+v, want last three %+v", inspectLocations, wantLocs)
	}
	for i, tg := range h.a.agentSyncModel().Targets {
		if tg.Agent != i || tg.Kind != string(wantLocs[i].Agent) || tg.InspectErr != nil {
			t.Fatalf("model target[%d] mismatch: %+v", i, tg)
		}
	}
	b6Plan(t, h)
	if !slices.Equal(planLocations, wantLocs) || h.a.agentSyncPage.opErr != "" {
		t.Fatalf("plan locations = %+v, want %+v", planLocations, wantLocs)
	}

	h.a.refreshAgentSync()
	h.runAll()
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if !slices.Equal(h.a.agentSyncPage.view.Agents, []int{0, 1, 2}) || !slices.Equal(inspectLocations[len(inspectLocations)-3:], wantLocs) {
		t.Fatalf("refresh/return lost multi-agent selection: %v %v", h.a.agentSyncPage.view.Agents, inspectLocations)
	}
}

func TestB6ExistingConfigAllowsExplicitEmptySelectionClear(t *testing.T) {
	h := startB6(t)
	h.a.selectAgentSyncKey("key-1")
	h.runAll()
	if m := h.a.agentSyncModel(); m.CanPlan || !strings.Contains(m.RequestHint, "不会创建空配置") {
		t.Fatalf("empty selection on absent target allowed plan: canPlan=%v hint=%q", m.CanPlan, m.RequestHint)
	}
	var planCalls int
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		planCalls++
		if len(req.Models) != 0 {
			t.Fatalf("clear request carried models: %+v", req.Models)
		}
		return ports.AgentPreview{Path: "/demo/existing.json", Revision: "clear-r", Removed: []string{"managed-a", "managed-b"}}, nil
	}
	h.a.planAgentSync()
	h.runAll()
	if planCalls != 0 || h.a.agentSyncPage.targets[0].preview != nil {
		t.Fatalf("absent target ran empty Plan: calls=%d", planCalls)
	}

	h.target.InspectFunc = func(context.Context, ports.AgentLocation) (ports.AgentTargetStatus, error) {
		return ports.AgentTargetStatus{Path: "/demo/existing.json", Exists: true}, nil
	}
	// 目标状态变化后由显式刷新重新 Inspect；密钥重选只失效预览，不再 Inspect。
	h.a.refreshAgentSync()
	h.runAll()
	if len(h.a.agentSyncPage.view.ModelIDs) != 0 {
		t.Fatal("empty selection setup failed")
	}
	if _, hint, ok := b6BuildRequests(h.a, true); !ok || !strings.Contains(hint, "清空已有托管项") {
		t.Fatalf("existing config did not allow explicit clear request: ok=%v hint=%q", ok, hint)
	}
	if m := h.a.agentSyncModel(); !m.CanPlan || !strings.Contains(m.RequestHint, "清空已有托管项") {
		t.Fatalf("existing config did not enable clear preview: canPlan=%v hint=%q", m.CanPlan, m.RequestHint)
	}
	var applies atomic.Int32
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		applies.Add(1)
		return ports.AgentSyncResult{Path: "/demo/existing.json", Removed: 2}, nil
	}
	b6Plan(t, h)
	if applies.Load() != 0 || !h.a.agentSyncCanApply() || !h.tt.HasText("managed-a") || !h.tt.HasText("managed-b") {
		t.Fatalf("clear preview gating failed: applies=%d state=%s", applies.Load(), b6SafePageSummary(&h.a.agentSyncPage))
	}
	h.a.askAgentSyncApply()
	h.tt.Frame()
	if !h.tt.HasText("本次删除：managed-a、managed-b") || !h.tt.HasText("jushu → /demo/existing.json：新增 0 · 更新 0 · 删除 2") {
		t.Fatalf("final clear confirmation lacks summary: %q", h.tt.Texts())
	}
	h.a.confirmAgentSyncApply()
	h.runAll()
	if applies.Load() != 1 || len(h.a.agentSyncPage.history) != 1 || h.a.agentSyncPage.history[0].Removed != 2 {
		t.Fatalf("explicit clear mismatch: applies=%d history=%+v", applies.Load(), h.a.agentSyncPage.history)
	}
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/existing.json", Revision: "no-op-r"}, nil
	}
	b6Plan(t, h)
	if applies.Load() != 1 || h.a.agentSyncCanApply() || !strings.Contains(h.a.agentSyncPage.notice, "无需写入") {
		t.Fatalf("no-op clear performed a write: applies=%d notice=%q", applies.Load(), h.a.agentSyncPage.notice)
	}
}

func TestB6ConflictRequiresExplicitOverwriteAndFinalConfirmCanCancel(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	var plans, applies atomic.Int32
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		plans.Add(1)
		return ports.AgentPreview{Path: "/demo/config.json", Revision: "r1", Updated: []string{"chat-g1"}, Removed: []string{"old-managed"}, Conflicts: []string{"foreign-id"}}, nil
	}
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		applies.Add(1)
		return ports.AgentSyncResult{}, nil
	}
	b6Plan(t, h)
	if plans.Load() != 1 || applies.Load() != 0 || h.a.agentSyncCanApply() {
		t.Fatalf("conflict was not gated: plans=%d applies=%d", plans.Load(), applies.Load())
	}
	h.a.askAgentSyncApply()
	if h.a.agentSyncPage.view.ConfirmOpen {
		t.Fatal("conflict opened write confirmation without overwrite consent")
	}
	h.a.setAgentSyncOverwrite(0, true)
	if !h.a.agentSyncCanApply() {
		t.Fatal("explicit overwrite did not enable confirmation")
	}
	h.a.askAgentSyncApply()
	h.tt.Frame()
	if !h.tt.HasText("确认写入全局配置") || !h.tt.HasText("foreign-id") || !h.tt.HasText("old-managed") {
		t.Fatalf("final confirmation lacks safe summary: %q", h.tt.Texts())
	}
	h.a.cancelAgentSyncApply()
	if h.a.agentSyncPage.view.ConfirmOpen || applies.Load() != 0 {
		t.Fatal("cancel submitted a write")
	}
	b6Plan(t, h)
	if h.a.agentSyncPage.view.Overwrite[0] || h.a.agentSyncCanApply() {
		t.Fatal("new preview inherited overwrite consent")
	}
}

func TestB6PreviewThenSinglePendingSafeApplyAndHistory(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	var plans, applies atomic.Int32
	var appliedRequest ports.AgentSyncRequest
	var revision string
	var overwrite bool
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		plans.Add(1)
		return ports.AgentPreview{Path: "/demo/result.json", Revision: "revision-1", Added: []string{"chat-g1"}}, nil
	}
	h.target.ApplyFunc = func(_ context.Context, req ports.AgentSyncRequest, rev string, allow bool) (ports.AgentSyncResult, error) {
		applies.Add(1)
		appliedRequest, revision, overwrite = req, rev, allow
		return ports.AgentSyncResult{Path: "/demo/result.json", BackupPath: "/demo/result.json.bak", Added: 1}, nil
	}
	b6Plan(t, h)
	if applies.Load() != 0 {
		t.Fatal("preview performed a write")
	}
	var jobs b4JobQueue
	h.a.async = jobs.async
	h.a.askAgentSyncApply()
	h.a.confirmAgentSyncApply()
	h.a.confirmAgentSyncApply()
	if len(jobs.jobs) != 1 || applies.Load() != 0 || !h.a.agentSyncPage.applying {
		t.Fatalf("confirmation not single-flight: jobs=%d applies=%d state=%s", len(jobs.jobs), applies.Load(), b6SafePageSummary(&h.a.agentSyncPage))
	}
	h.tt.Frame()
	b4DismissPendingDialog(t, h)
	if !h.a.agentSyncPage.applying {
		t.Fatal("Escape dismissed a pending write")
	}
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.a.confirmAgentSyncApply()
	if len(jobs.jobs) != 1 {
		t.Fatal("route round trip queued a concurrent write")
	}
	jobs.runNext(t)
	h.runAll()
	if applies.Load() != 1 || revision != "revision-1" || overwrite || appliedRequest.KeyID != "key-1" || appliedRequest.Location.UserID != "u1" || appliedRequest.APIKey != b6VaultKey1Secret {
		t.Fatalf("immutable request mismatch: applies=%d rev=%q overwrite=%v key=%s agent=%s", applies.Load(), revision, overwrite, appliedRequest.KeyID, appliedRequest.Location.Agent)
	}
	t0 := h.a.agentSyncPage.targets[0]
	if len(h.a.agentSyncPage.history) != 1 || h.a.agentSyncPage.history[0].Agent != string(ports.AgentJushu) || t0.result == nil || t0.result.BackupPath == "" || t0.preview != nil ||
		!h.tt.HasText("已写入 · 新增 1 · 更新 0 · 删除 0") || h.tt.HasText("最近写入结果") {
		t.Fatalf("success/history missing: %s", b6SafePageSummary(&h.a.agentSyncPage))
	}
	assertNoB6Plaintext(t, h)
}

func TestB6EmptyFailedAndChangedPreviewNeverWrite(t *testing.T) {
	for _, tc := range []struct {
		name       string
		plan       ports.AgentPreview
		planErr    error
		applyErr   error
		wantErr    string
		wantReplan bool
	}{
		{name: "空预览", plan: ports.AgentPreview{Path: "/demo/empty", Revision: "r"}, wantErr: "没有差异"},
		{name: "预览失败", planErr: errors.New("只读失败"), wantErr: "预览失败"},
		{name: "配置变化", plan: ports.AgentPreview{Path: "/demo/config", Revision: "r", Added: []string{"chat-g1"}}, applyErr: ports.ErrAgentConfigChanged, wantErr: "重新生成预览", wantReplan: true},
		{name: "普通写失败", plan: ports.AgentPreview{Path: "/demo/config", Revision: "r", Added: []string{"chat-g1"}}, applyErr: errors.New("原子写失败"), wantErr: "未自动重试"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := startB6(t)
			b6Choose(t, h, "key-1", "chat-g1")
			var applies atomic.Int32
			h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) { return tc.plan, tc.planErr }
			h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
				applies.Add(1)
				return ports.AgentSyncResult{}, tc.applyErr
			}
			h.a.planAgentSync()
			h.runAll()
			if tc.applyErr == nil {
				h.a.askAgentSyncApply()
				h.a.confirmAgentSyncApply()
				h.runAll()
				t0 := h.a.agentSyncPage.targets[0]
				summary := t0.err + h.a.agentSyncPage.opErr + h.a.agentSyncPage.notice
				if applies.Load() != 0 || h.a.agentSyncCanApply() || !strings.Contains(summary, tc.wantErr) {
					t.Fatalf("empty/failed plan wrote or lost explanation: applies=%d summary=%q", applies.Load(), summary)
				}
				return
			}
			if h.a.agentSyncPage.targets[0].preview == nil {
				t.Fatal("valid preview missing")
			}
			h.a.askAgentSyncApply()
			h.a.confirmAgentSyncApply()
			h.runAll()
			t0 := h.a.agentSyncPage.targets[0]
			if applies.Load() != 1 || len(h.a.agentSyncPage.history) != 0 || !strings.Contains(t0.err, tc.wantErr) ||
				h.a.agentSyncPage.notice != "部分 Agent 未写入，详见各 Agent 结果。" {
				t.Fatalf("failure semantics mismatch: applies=%d history=%d targetErr=%q notice=%q", applies.Load(), len(h.a.agentSyncPage.history), t0.err, h.a.agentSyncPage.notice)
			}
			if tc.wantReplan && t0.preview != nil {
				t.Fatal("changed config kept a stale preview")
			}
		})
	}
}

func TestB6StalePlanCannotReplaceNewPreview(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	var jobs b4JobQueue
	h.a.async = jobs.async
	plans := 0
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		plans++
		return ports.AgentPreview{Path: "/demo/config", Revision: string(rune('0' + plans)), Added: []string{"chat-g1"}}, nil
	}
	h.a.planAgentSync()
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	if len(jobs.jobs) != 3 {
		t.Fatalf("want old Plan plus fresh metadata/Inspect jobs, got %d", len(jobs.jobs))
	}
	jobs.jobs[0], jobs.jobs[1] = jobs.jobs[1], jobs.jobs[0]
	jobs.runNext(t) // 先完成回页元数据，旧 Plan 仍留在队列中。
	jobs.jobs[0], jobs.jobs[1] = jobs.jobs[1], jobs.jobs[0]
	jobs.runNext(t) // 完成新回页 Inspect。
	h.runAll()
	h.a.async = func(fn func()) { fn() }
	h.a.planAgentSync()
	h.runAll()
	newRevision := h.a.agentSyncPage.targets[0].preview.Revision
	jobs.runNext(t) // 旧 Plan 的 dispatcher 回调此时才执行。
	h.runAll()
	if t0 := h.a.agentSyncPage.targets[0]; t0.preview == nil || t0.preview.Revision != newRevision {
		t.Fatalf("stale plan replaced current preview: %+v", t0.preview)
	}
}

func TestB6LocalIODoesNotStartAfterSessionInvalidated(t *testing.T) {
	h := startB6(t)
	var calls atomic.Int32
	h.target.InspectFunc = func(context.Context, ports.AgentLocation) (ports.AgentTargetStatus, error) {
		calls.Add(1)
		return ports.AgentTargetStatus{}, nil
	}
	h.a.clearTokens() // 模拟后台已终结身份、匿名 UI 尚未投递的窗口。
	h.a.inspectAgentTargets()
	h.runAll()
	if calls.Load() != 0 || h.a.agentSyncPage.targets[0].inspect.Status() != StatusError {
		t.Fatalf("local IO started without a session: calls=%d inspect=%+v", calls.Load(), h.a.agentSyncPage.targets[0].inspect)
	}
}

func TestB6LateInspectIsCanceledAndCannotPaintReturnedPage(t *testing.T) {
	h := startB6(t)
	started, canceled := make(chan struct{}), make(chan struct{})
	h.target.InspectFunc = func(ctx context.Context, _ ports.AgentLocation) (ports.AgentTargetStatus, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return ports.AgentTargetStatus{Path: "/demo/stale-inspect.json", Exists: true}, ctx.Err()
	}
	h.a.async = func(fn func()) { go fn() }
	h.a.inspectAgentTargets()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("Inspect did not start")
	}
	h.a.navigate(RouteOverview)
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("route leave did not cancel Inspect")
	}
	h.target.InspectFunc = nil
	h.a.async = func(fn func()) { fn() }
	h.a.navigate(RouteAgentSync)
	h.runAll()
	t0 := h.a.agentSyncPage.targets[0]
	if t0.inspect.Status() != StatusReady || t0.inspect.Data().Path != "/demo/agent-home/.jushu/models.json" {
		t.Fatalf("stale Inspect painted returned page: %+v", t0.inspect)
	}
}

func TestB6RouteReturnRefreshesTargetExistence(t *testing.T) {
	h := startB6(t)
	exists := false
	inspectCalls := 0
	h.target.InspectFunc = func(context.Context, ports.AgentLocation) (ports.AgentTargetStatus, error) {
		inspectCalls++
		return ports.AgentTargetStatus{Path: "/demo/agent-home/.jushu/models.json", Exists: exists}, nil
	}
	// 显式刷新触发一次目标 Inspect；此后的模型勾选只失效预览，不再 Inspect。
	h.a.refreshAgentSync()
	h.runAll()
	h.a.selectAgentSyncKey("key-1")
	h.runAll()
	if m := h.a.agentSyncModel(); m.CanPlan || !strings.Contains(m.RequestHint, "不会创建空配置") || inspectCalls != 1 {
		t.Fatalf("absent target allowed empty clear or selection re-inspected: canPlan=%v calls=%d", m.CanPlan, inspectCalls)
	}

	exists = true
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if m := h.a.agentSyncModel(); !m.CanPlan || !strings.Contains(m.RequestHint, "清空已有托管项") || inspectCalls != 2 {
		t.Fatalf("return did not observe created target: canPlan=%v hint=%q calls=%d", m.CanPlan, m.RequestHint, inspectCalls)
	}

	exists = false
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if m := h.a.agentSyncModel(); m.CanPlan || !strings.Contains(m.RequestHint, "不会创建空配置") || inspectCalls != 3 {
		t.Fatalf("return kept stale existing target: canPlan=%v hint=%q calls=%d", m.CanPlan, m.RequestHint, inspectCalls)
	}
	h.tt.Frame()
	h.tt.Frame()
	if inspectCalls != 3 {
		t.Fatalf("render frames repeated Inspect: calls=%d", inspectCalls)
	}
}

func TestB6QueuedOldInspectCannotPaintNewRouteGeneration(t *testing.T) {
	h := startB6(t)
	var jobs b4JobQueue
	h.a.async = jobs.async
	inspectCalls := 0
	h.target.InspectFunc = func(context.Context, ports.AgentLocation) (ports.AgentTargetStatus, error) {
		inspectCalls++
		path := "/demo/stale-inspect.json"
		if inspectCalls > 1 {
			path = "/demo/fresh-inspect.json"
		}
		return ports.AgentTargetStatus{Path: path, Exists: true}, nil
	}
	h.a.inspectAgentTargets()
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	if len(jobs.jobs) != 3 {
		t.Fatalf("want old Inspect plus fresh metadata/Inspect jobs, got %d", len(jobs.jobs))
	}
	for i := 0; i < 3; i++ {
		jobs.runNext(t)
	}
	h.runAll()
	t0 := h.a.agentSyncPage.targets[0]
	if inspectCalls != 2 || t0.inspect.Status() != StatusReady || t0.inspect.Data().Path != "/demo/fresh-inspect.json" {
		t.Fatalf("old Inspect painted new generation: calls=%d inspect=%+v", inspectCalls, t0.inspect)
	}
}

func TestB6B4HandoffReplacesSelectionAndConsumesID(t *testing.T) {
	h := startB6(t)
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	h.a.syncAPIKeyToAgent("key-1")
	h.runAll()
	if h.a.agentSyncPage.view.KeyID != "key-1" || h.a.agentSyncKeyID != "" {
		t.Fatalf("first B4 handoff was not consumed: selected=%q pending=%q", h.a.agentSyncPage.view.KeyID, h.a.agentSyncKeyID)
	}
	b6Choose(t, h, "key-1", "chat-g1", "chat-both")
	b6Plan(t, h)

	h.a.navigate(RouteAPIKeys)
	h.runAll()
	h.a.syncAPIKeyToAgent("key-2")
	h.runAll()
	p := &h.a.agentSyncPage
	if p.view.KeyID != "key-2" || h.a.agentSyncKeyID != "" {
		t.Fatalf("second B4 handoff kept old selection: selected=%q pending=%q", p.view.KeyID, h.a.agentSyncKeyID)
	}
	if !slices.Equal(p.view.ModelIDs, []string{"chat-both"}) {
		t.Fatalf("handoff did not prune incompatible models: %v", p.view.ModelIDs)
	}
	if b6AnyPreview(p) || p.targets[0].request.KeyID != "" || h.a.agentSyncCanApply() {
		t.Fatalf("handoff retained an applicable old preview: %s", b6SafePageSummary(p))
	}
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if p.view.KeyID != "key-2" || h.a.agentSyncKeyID != "" {
		t.Fatalf("ordinary return restored a consumed handoff: selected=%q pending=%q", p.view.KeyID, h.a.agentSyncKeyID)
	}
}

func TestB6OrdinaryReturnReconcilesChangedKeyAndModelMetadata(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	b6Plan(t, h)
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) {
		return []apikey.Key{b6Key("key-1", "g2")}, nil
	}
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		return []catalog.Model{b6Model("chat-g2", catalog.ApiFormatChatCompletions, catalog.ProtocolOpenAI, "g2")}, nil
	}
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.runAll()
	p := &h.a.agentSyncPage
	if p.data.Status() != StatusReady || p.view.KeyID != "key-1" || len(p.view.ModelIDs) != 0 || len(h.a.agentSyncModel().Models) != 1 || h.a.agentSyncModel().Models[0].ModelKey != "chat-g2" {
		t.Fatalf("ordinary return used stale metadata: data=%+v view=%+v models=%+v", p.data, p.view, h.a.agentSyncModel().Models)
	}
	if b6AnyPreview(p) || p.targets[0].request.KeyID != "" || h.a.agentSyncCanApply() {
		t.Fatalf("metadata change retained old preview: %s", b6SafePageSummary(p))
	}
}

func TestB6B4HandoffRejectsKeyRevokedAfterB4CachedIt(t *testing.T) {
	h := startB6(t)
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	revoked := b6Key("key-1", "g1")
	revoked.Status = apikey.StatusRevoked
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) { return []apikey.Key{revoked}, nil }
	h.a.syncAPIKeyToAgent("key-1") // B4 仍持有更新前的有效元数据，交接只传 ID。
	h.runAll()
	p := &h.a.agentSyncPage
	if p.data.Status() != StatusReady || p.view.KeyID != "" || h.a.agentSyncKeyID != "" || !strings.Contains(p.notice, "无效、已过期或已撤销") || h.a.agentSyncCanApply() {
		t.Fatalf("revoked key was accepted from stale Sync cache: data=%+v view=%+v model=%+v", p.data, p.view, h.a.agentSyncModel())
	}
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if p.view.KeyID != "" || h.a.agentSyncKeyID != "" {
		t.Fatalf("ordinary return restored revoked handoff: selected=%q pending=%q", p.view.KeyID, h.a.agentSyncKeyID)
	}
}

func TestB6B4HandoffDuringApplyKeepsSingleWrite(t *testing.T) {
	h := startB6(t)
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	h.a.navigate(RouteAgentSync)
	h.runAll()
	b6Choose(t, h, "key-1", "chat-g1")
	b6Plan(t, h)
	var jobs b4JobQueue
	h.a.async = jobs.async
	applies := 0
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		applies++
		return ports.AgentSyncResult{Path: "/demo/applied-a.json", Added: 1}, nil
	}
	h.a.askAgentSyncApply()
	h.a.confirmAgentSyncApply()
	h.a.navigate(RouteAPIKeys)
	h.a.syncAPIKeyToAgent("key-2")
	if !h.a.agentSyncPage.applying || h.a.agentSyncPage.view.KeyID != "key-2" {
		t.Fatalf("handoff disturbed in-flight Apply gate: %s", b6SafePageSummary(&h.a.agentSyncPage))
	}
	h.a.confirmAgentSyncApply()
	if applies != 0 {
		t.Fatal("concurrent Apply executed on caller thread")
	}
	drainB6Jobs(t, h, &jobs)
	if applies != 1 || h.a.agentSyncPage.applying || len(h.a.agentSyncPage.history) != 1 || h.a.agentSyncPage.history[0].KeyID != "key-1" {
		t.Fatalf("in-flight Apply result mismatch: applies=%d state=%s", applies, b6SafePageSummary(&h.a.agentSyncPage))
	}
	if h.a.agentSyncPage.data.Status() != StatusReady || h.a.agentSyncPage.view.KeyID != "key-2" || !slices.Equal(h.a.agentSyncPage.view.ModelIDs, []string{}) {
		t.Fatalf("handoff metadata did not settle after Apply: %s", b6SafePageSummary(&h.a.agentSyncPage))
	}
}

func TestB6LogoutCancelsLocalIOAndNewSessionRejectsLateResults(t *testing.T) {
	for _, mode := range []string{"logout", "expire"} {
		t.Run(mode, func(t *testing.T) {
			h := startB6(t)
			b6Choose(t, h, "key-1", "chat-g1")
			started, canceled := make(chan struct{}), make(chan struct{})
			h.target.PlanFunc = func(ctx context.Context, _ ports.AgentSyncRequest) (ports.AgentPreview, error) {
				close(started)
				<-ctx.Done()
				close(canceled)
				return ports.AgentPreview{}, ctx.Err()
			}
			h.a.async = func(fn func()) { go fn() }
			h.a.planAgentSync()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("local Plan did not start")
			}
			epoch := h.a.currentEpoch()
			if mode == "logout" {
				h.a.Logout()
			} else {
				go h.a.expireSession(epoch, "会话失效")
			}
			select {
			case <-canceled:
			case <-time.After(2 * time.Second):
				t.Fatal("session invalidation did not cancel local IO")
			}
			deadline := time.Now().Add(2 * time.Second)
			for h.a.phase != PhaseAnonymous && time.Now().Before(deadline) {
				h.runAll()
				time.Sleep(time.Millisecond)
			}
			h.runAll()
			if h.a.phase != PhaseAnonymous || len(h.a.agentSyncPage.history) != 0 || b6AnyPreview(&h.a.agentSyncPage) {
				t.Fatalf("old IO state survived %s: %+v", mode, b6SafePageSummary(&h.a.agentSyncPage))
			}
			// 直接预置新身份，模拟随后登录；旧回调即使仍在队列也不能落入新页。
			h.a.async = func(fn func()) { fn() }
			h.a.beginSession()
			h.a.storeTokens(ports.Tokens{Token: "new-token", RefreshToken: "new-refresh"})
			h.a.phase = PhaseAuthenticated
			h.a.profile = member.Profile{UserID: "u2", UserName: "new"}
			h.a.router.Replace(RouteAgentSync)
			h.a.activeRoute = RouteAgentSync
			h.a.enterAgentSync()
			h.runAll()
			p := &h.a.agentSyncPage
			if p.data.Status() != StatusReady || p.targets[0] == nil || p.targets[0].request.KeyID != "" || len(p.history) != 0 {
				t.Fatalf("late result entered new session: %+v", b6SafePageSummary(p))
			}
		})
	}
}

func TestB6LateApplySuccessCannotEnterNewAccount(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	b6Plan(t, h)
	started, release := make(chan struct{}), make(chan struct{})
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		close(started)
		<-release
		return ports.AgentSyncResult{Path: "/demo/old-account.json", Added: 1}, nil
	}
	h.a.async = func(fn func()) { go fn() }
	h.a.askAgentSyncApply()
	h.a.confirmAgentSyncApply()
	<-started
	h.a.Logout()
	close(release)
	h.runAll()
	if len(h.a.agentSyncPage.history) != 0 || (h.a.agentSyncPage.targets[0] != nil && h.a.agentSyncPage.targets[0].result != nil) {
		t.Fatal("committed old-account result entered anonymous state")
	}
	h.a.async = func(fn func()) { fn() }
	h.a.beginSession()
	h.a.storeTokens(ports.Tokens{Token: "new-token", RefreshToken: "new-refresh"})
	h.a.phase = PhaseAuthenticated
	h.a.profile = member.Profile{UserID: "u2", UserName: "new"}
	h.a.router.Replace(RouteAgentSync)
	h.a.activeRoute = RouteAgentSync
	h.a.enterAgentSync()
	h.runAll()
	if len(h.a.agentSyncPage.history) != 0 || (h.a.agentSyncPage.targets[0] != nil && h.a.agentSyncPage.targets[0].result != nil) {
		t.Fatal("old Apply result/history entered new account")
	}
}

func TestB6CodexMultiModelPreviewHint(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1", "chat-both")
	// 默认只勾 jushu：无 codex 提示。
	if h.tt.HasText("通过 /model 切换") {
		t.Fatal("codex hint shown before codex selected")
	}
	h.a.toggleAgentSyncAgent(2, true)
	h.runAll()
	if !h.tt.HasText("通过 /model 切换") {
		t.Fatalf("codex /model hint missing when codex+jushu both checked: %q", h.tt.Texts())
	}
	h.a.toggleAgentSyncAgent(0, false)
	h.runAll()
	if !h.tt.HasText("通过 /model 切换") {
		t.Fatal("codex /model hint missing for codex-only selection")
	}
	h.a.toggleAgentSyncAgent(2, false)
	h.a.toggleAgentSyncAgent(0, true)
	h.runAll()
	if h.tt.HasText("通过 /model 切换") {
		t.Fatal("codex /model hint survived unchecking codex")
	}
}
