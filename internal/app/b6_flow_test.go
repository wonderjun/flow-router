package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
	"flow-router/internal/ports/portstest"

	"github.com/egoist/mygo/ui"
)

const (
	b6VaultKey1Secret = "fk-b6-local-plain-key1-9f8e7d6c5b"
	b6VaultKey2Secret = "fk-b6-local-plain-key2-1a2b3c4d5e"
)

func b6SafePageSummary(p *agentSyncPageState) string {
	targets := make([]string, 0, len(p.targets))
	for agent, t := range p.targets {
		targets = append(targets, fmt.Sprintf("%d:inspect=%v,conflicts=%v,err=%q,hasResult=%v", agent, t.inspect.Status(), len(t.conflicts), t.err, t.result != nil))
	}
	slices.Sort(targets)
	return fmt.Sprintf("key=%s models=%v data=%v targets=%v busy=%s conns=%v opErr=%q notice=%q",
		p.view.KeyID, p.view.ModelIDs, p.data.Status(), targets, p.busy, p.connections, p.opErr, p.notice)
}

// assertNoB6Plaintext 扫描全部主线程状态、投影与 UI 文本：明文只允许出现在
// 后台 IO 闭包里（注入适配器请求），绝不进入 State、行内错误、连接记录、
// notice/opErr、日志或任何渲染文本。开关流水线不在内存保存预览原文，
// 因此不存在例外文本。
func assertNoB6Plaintext(t *testing.T, h *harness) {
	t.Helper()
	p := &h.a.agentSyncPage
	m := h.a.agentSyncModel()
	parts := []string{
		p.opErr, p.notice, p.view.KeyID,
		strings.Join(p.view.ModelIDs, " "), m.KeyInvalid, m.RequestHint, m.OperationErr, m.Notice,
		fmt.Sprint(m.DataErr), fmt.Sprint(m.Keys), fmt.Sprint(m.Models),
	}
	for _, conn := range p.connections {
		parts = append(parts, conn.Path, conn.BackupPath, conn.KeyID, strings.Join(conn.ModelIDs, " "))
	}
	for _, tg := range p.targets {
		parts = append(parts, tg.err, strings.Join(tg.conflicts, " "), tg.inspect.data.Path, fmt.Sprint(tg.inspect.Err()))
		if tg.result != nil {
			parts = append(parts, tg.result.Path, tg.result.BackupPath)
		}
	}
	for _, tg := range m.Targets {
		parts = append(parts, tg.Kind, tg.Path, tg.Err, strings.Join(tg.Conflicts, " "), fmt.Sprint(tg.InspectErr))
		if tg.Result != nil {
			parts = append(parts, tg.Result.Path, tg.Result.BackupPath)
		}
	}
	if m.Key != nil {
		parts = append(parts, m.Key.KeyID, m.Key.Name, m.Key.KeyPrefix, m.Key.Description, m.Key.CreditUsed)
	}
	parts = append(parts, h.tt.Texts()...)
	joined := strings.Join(parts, "\n")
	if strings.Contains(joined, b6VaultKey1Secret) || strings.Contains(joined, b6VaultKey2Secret) {
		t.Fatal("plaintext leaked into UI, state, connections, notice, or errors")
	}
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

func TestB6InspectCoversAllAgentsInOrder(t *testing.T) {
	h := startB6(t)
	var kinds []ports.AgentKind
	h.target.InspectFunc = func(_ context.Context, loc ports.AgentLocation) (ports.AgentTargetStatus, error) {
		kinds = append(kinds, loc.Agent)
		return ports.AgentTargetStatus{Path: "/demo/" + string(loc.Agent) + "/config", Exists: true}, nil
	}
	h.a.refreshAgentSync()
	h.runAll()
	if !slices.Equal(kinds, ports.AgentOrder) {
		t.Fatalf("inspect must cover all agents in AgentOrder: %v", kinds)
	}
	p := &h.a.agentSyncPage
	for i := range ports.AgentOrder {
		if tg := p.targets[i]; tg == nil || tg.inspect.Status() != StatusReady {
			t.Fatalf("target %d inspect not ready: %+v", i, tg)
		}
	}
	h.tt.Frame()
	h.tt.Frame()
	if len(kinds) != len(ports.AgentOrder) {
		t.Fatalf("render frames repeated Inspect: %d", len(kinds))
	}
}

func TestB6MultiAgentInspectFailureIsolatedPerTarget(t *testing.T) {
	h := startB6(t)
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
	for _, agent := range []int{0, 2, 7} {
		if p.targets[agent].inspect.Status() != StatusReady || !p.targets[agent].inspect.Data().Exists {
			t.Fatalf("workbuddy inspect failure affected target %d: %+v", agent, p.targets[agent].inspect)
		}
	}
	h.tt.Frame()
	for _, want := range []string{"检查失败：workbuddy 目录不可读", "未接入（检测到已有配置 /demo/jushu.json）"} {
		if !h.tt.HasText(want) {
			t.Fatalf("missing isolated inspect UI text %q: %q", want, h.tt.Texts())
		}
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
	sel, hint, ok := h.a.buildAgentSyncSelection(true)
	if !ok || sel.keyID != "key-1" || len(sel.models) != 1 || sel.models[0].ModelKey != "chat-g1" {
		t.Fatalf("selection mismatch: ok=%v hint=%q sel=%+v", ok, hint, sel)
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
	}
}

func TestB6BulkModelButtonsReplaceSelectionAndInvalidateRowsOnce(t *testing.T) {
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
			// 模型勾选只使行内反馈失效：不触发任何 Inspect IO，opSeq 只随失效推进一步。
			if inspectCalls != 0 || h.a.agentSyncPage.opSeq != seq+1 {
				t.Fatalf("bulk action triggered Inspect IO: inspects=%d opSeq=%d wantSeq=%d", inspectCalls, h.a.agentSyncPage.opSeq, seq+1)
			}
		})
	}
}

func TestB6BulkModelSelectionCannotChangeDuringWrite(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/x", Revision: "r", Added: []string{"chat-g1"}}, nil
	}
	var jobs b4JobQueue
	h.a.async = jobs.async
	h.a.toggleAgentSyncAgent(0, true)
	if h.a.agentSyncPage.write == nil {
		t.Fatal("write did not start")
	}
	before := slices.Clone(h.a.agentSyncPage.view.ModelIDs)

	h.a.setAllAgentSyncModels(true)
	h.a.setAllAgentSyncModels(false)
	h.a.selectAgentSyncKey("key-2")
	if !slices.Equal(h.a.agentSyncPage.view.ModelIDs, before) || len(jobs.jobs) != 1 {
		t.Fatalf("in-flight write allowed selection changes: ids=%v jobs=%d state=%s", h.a.agentSyncPage.view.ModelIDs, len(jobs.jobs), b6SafePageSummary(&h.a.agentSyncPage))
	}
	if h.a.agentSyncPage.view.KeyID != "key-1" {
		t.Fatal("in-flight write allowed key change")
	}
}

// TestB6ModelSelectionNeverInspectsButEntryAndRefreshDo 锁定
// “行内反馈失效/目标 Inspect 失效”拆分：连续勾选、全选、换密钥不发起任何
// Inspect IO；进入页面与显式刷新才对全部 Agent 批量 Inspect。
func TestB6ModelSelectionNeverInspectsButEntryAndRefreshDo(t *testing.T) {
	h := startB6(t)
	inspectCalls := 0
	h.target.InspectFunc = func(_ context.Context, loc ports.AgentLocation) (ports.AgentTargetStatus, error) {
		inspectCalls++
		return ports.AgentTargetStatus{Path: "/demo/agent-home/" + string(loc.Agent) + "/config", Exists: true}, nil
	}
	h.a.refreshAgentSync()
	h.runAll()
	if inspectCalls != len(ports.AgentOrder) {
		t.Fatalf("explicit refresh did not inspect all agents once: %d", inspectCalls)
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
	if inspectCalls != len(ports.AgentOrder) {
		t.Fatalf("key/model selection triggered Inspect IO: %d", inspectCalls)
	}
	if len(h.a.agentSyncModel().Models) == 0 {
		t.Fatal("catalog disappeared after selection churn")
	}

	h.a.refreshAgentSync()
	h.runAll()
	if inspectCalls != 2*len(ports.AgentOrder) {
		t.Fatalf("second refresh did not inspect all agents: %d", inspectCalls)
	}
	h.tt.Frame()
	h.tt.Frame()
	if inspectCalls != 2*len(ports.AgentOrder) {
		t.Fatalf("render frames repeated Inspect: %d", inspectCalls)
	}
}

// TestB6FailedWriteCrossRouteRefreshesTargetOnReturn 锁定回归：
// 离页发生在写入失败完成之前或之后，回页都必须重新 Inspect ——
// 目标失效与写入取消解耦，不得因错误分支提前返回而沿用陈旧缓存。
func TestB6FailedWriteCrossRouteRefreshesTargetOnReturn(t *testing.T) {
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
			exists := false
			inspectCalls := 0
			h.target.InspectFunc = func(context.Context, ports.AgentLocation) (ports.AgentTargetStatus, error) {
				inspectCalls++
				return ports.AgentTargetStatus{Path: "/demo/agent-home/.jushu/models.json", Exists: exists}, nil
			}
			h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
				return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "r", Added: []string{"chat-g1"}}, nil
			}
			h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
				return ports.AgentSyncResult{}, ports.ErrAgentConfigChanged
			}
			var jobs b4JobQueue
			h.a.async = jobs.async
			h.a.toggleAgentSyncAgent(0, true)
			if h.a.agentSyncPage.write == nil {
				t.Fatal("write did not start")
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
				// 写入在途（busy）：即使已回页也不得发起 Inspect。
				if inspectCalls != 0 {
					t.Fatalf("in-flight write allowed inspect: %d", inspectCalls)
				}
				before := inspectCalls
				drain() // 失败完成释放 busy → 仍在 Agent 页，立即补发 Inspect。
				if inspectCalls <= before {
					t.Fatal("failed write did not re-inspect on the agent route")
				}
			} else {
				drain() // 写入失败完成（离页状态）：保持 Idle，回页再补读。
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
			if h.a.agentSyncPage.write != nil {
				t.Fatalf("write did not settle: %+v", b6SafePageSummary(&h.a.agentSyncPage))
			}
			if t0.inspect.Status() != StatusReady || !t0.inspect.Data().Exists {
				t.Fatalf("stale target state survived failed write round trip: %+v", t0.inspect)
			}
			if _, ok := h.a.agentSyncPage.connections[ports.AgentJushu]; ok {
				t.Fatal("failed write leaked a connection record")
			}
		})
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
	if p.data.Status() != StatusReady || p.view.KeyID != "" || h.a.agentSyncKeyID != "" || !strings.Contains(p.notice, "无效、已过期或已撤销") {
		t.Fatalf("revoked key was accepted from stale Sync cache: data=%+v view=%+v model=%+v", p.data, p.view, h.a.agentSyncModel())
	}
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if p.view.KeyID != "" || h.a.agentSyncKeyID != "" {
		t.Fatalf("ordinary return restored revoked handoff: selected=%q pending=%q", p.view.KeyID, h.a.agentSyncKeyID)
	}
}

func TestB6B4HandoffDuringWriteKeepsSingleWrite(t *testing.T) {
	h := startB6(t)
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	h.a.navigate(RouteAgentSync)
	h.runAll()
	b6Choose(t, h, "key-1", "chat-g1")
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/applied-a.json", Revision: "r", Added: []string{"chat-g1"}}, nil
	}
	var jobs b4JobQueue
	h.a.async = jobs.async
	applies := 0
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		applies++
		return ports.AgentSyncResult{Path: "/demo/applied-a.json", Added: 1}, nil
	}
	h.a.toggleAgentSyncAgent(0, true)
	h.a.navigate(RouteAPIKeys)
	h.a.syncAPIKeyToAgent("key-2")
	if h.a.agentSyncPage.write == nil || h.a.agentSyncPage.view.KeyID != "key-2" {
		t.Fatalf("handoff disturbed in-flight write gate: %s", b6SafePageSummary(&h.a.agentSyncPage))
	}
	// 在途写入期间开第二个开关：必须被行内拒绝，不新增任何后台 job
	//（交接导航自身的元数据/Probe job 已计入计数，用差值断言）。
	jobsBefore := len(jobs.jobs)
	h.a.toggleAgentSyncAgent(1, true)
	if len(jobs.jobs) != jobsBefore {
		t.Fatal("concurrent write executed or queued on caller thread")
	}
	if h.a.agentSyncPage.targets[1].err == "" {
		t.Fatal("concurrent write must be rejected with a row error")
	}
	drainB6Jobs(t, h, &jobs)
	if applies != 1 || h.a.agentSyncPage.write != nil {
		t.Fatalf("in-flight write result mismatch: applies=%d state=%s", applies, b6SafePageSummary(&h.a.agentSyncPage))
	}
	if _, ok := h.a.agentSyncPage.connections[ports.AgentJushu]; !ok {
		t.Fatal("in-flight write success must register connection")
	}
	if h.a.agentSyncPage.data.Status() != StatusReady || h.a.agentSyncPage.view.KeyID != "key-2" {
		t.Fatalf("handoff metadata did not settle after write: %s", b6SafePageSummary(&h.a.agentSyncPage))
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
			h.a.toggleAgentSyncAgent(0, true)
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("local write IO did not start")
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
			if h.a.phase != PhaseAnonymous || len(h.a.agentSyncPage.connections) != 0 {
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
			if p.data.Status() != StatusReady || len(p.connections) != 0 || p.write != nil {
				t.Fatalf("late result entered new session: %+v", b6SafePageSummary(p))
			}
		})
	}
}

func TestB6LateWriteSuccessCannotEnterNewAccount(t *testing.T) {
	h := startB6(t)
	b6Choose(t, h, "key-1", "chat-g1")
	h.target.PlanFunc = func(context.Context, ports.AgentSyncRequest) (ports.AgentPreview, error) {
		return ports.AgentPreview{Path: "/demo/old-account.json", Revision: "r", Added: []string{"chat-g1"}}, nil
	}
	started, release := make(chan struct{}), make(chan struct{})
	h.target.ApplyFunc = func(context.Context, ports.AgentSyncRequest, string, bool) (ports.AgentSyncResult, error) {
		close(started)
		<-release
		return ports.AgentSyncResult{Path: "/demo/old-account.json", Added: 1}, nil
	}
	h.a.async = func(fn func()) { go fn() }
	h.a.toggleAgentSyncAgent(0, true)
	<-started
	h.a.Logout()
	close(release)
	h.runAll()
	if len(h.a.agentSyncPage.connections) != 0 {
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
	if len(h.a.agentSyncPage.connections) != 0 || h.a.agentSyncPage.write != nil {
		t.Fatal("old write result entered new account")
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
	h.a.inspectAgentTargets(false)
	h.runAll()
	if calls.Load() != 0 || h.a.agentSyncPage.targets[0].inspect.Status() != StatusError {
		t.Fatalf("local IO started without a session: calls=%d inspect=%+v", calls.Load(), h.a.agentSyncPage.targets[0].inspect)
	}
}

func TestB6LateInspectIsCanceledAndCannotPaintReturnedPage(t *testing.T) {
	h := startB6(t)
	started, canceled := make(chan struct{}), make(chan struct{})
	h.target.InspectFunc = func(ctx context.Context, _ ports.AgentLocation) (ports.AgentTargetStatus, error) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-ctx.Done()
		select {
		case <-canceled:
		default:
			close(canceled)
		}
		return ports.AgentTargetStatus{Path: "/demo/stale-inspect.json", Exists: true}, ctx.Err()
	}
	// 后台 IO 真正跑在 goroutine 上；记录其退出，改桩前先等它们结束，
	// 否则与后台读取 InspectFunc 形成数据竞争（go test -race 可复现）。
	// 离开页面去总览还会排队一次总览刷新（切换菜单即刷新），用 WaitGroup
	// 跟踪全部在途任务，不能假设只有一个。
	var ioWG sync.WaitGroup
	h.a.async = func(fn func()) {
		ioWG.Add(1)
		go func() {
			defer ioWG.Done()
			fn()
		}()
	}
	h.a.inspectAgentTargets(false)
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
	ioStopped := make(chan struct{})
	go func() {
		ioWG.Wait()
		close(ioStopped)
	}()
	select {
	case <-ioStopped:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled Inspect did not stop")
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

func TestB6QueuedOldInspectCannotPaintNewRouteGeneration(t *testing.T) {
	h := startB6(t)
	var jobs b4JobQueue
	h.a.async = jobs.async
	inspectCalls := 0
	h.target.InspectFunc = func(context.Context, ports.AgentLocation) (ports.AgentTargetStatus, error) {
		inspectCalls++
		path := "/demo/stale-inspect.json"
		if inspectCalls > len(ports.AgentOrder) {
			path = "/demo/fresh-inspect.json"
		}
		return ports.AgentTargetStatus{Path: path, Exists: true}, nil
	}
	h.a.inspectAgentTargets(false)
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	// 旧 Inspect + 总览刷新（切换菜单即刷新）+ 回页元数据 + 回页 Inspect（含连接读取）。
	const wantJobs = 4
	if len(jobs.jobs) != wantJobs {
		t.Fatalf("want old Inspect, overview refresh and fresh metadata/Inspect jobs, got %d", len(jobs.jobs))
	}
	for i := 0; i < wantJobs; i++ {
		jobs.runNext(t)
	}
	h.runAll()
	t0 := h.a.agentSyncPage.targets[0]
	if inspectCalls != 2*len(ports.AgentOrder) || t0.inspect.Status() != StatusReady || t0.inspect.Data().Path != "/demo/fresh-inspect.json" {
		t.Fatalf("old Inspect painted new generation: calls=%d inspect=%+v", inspectCalls, t0.inspect)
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
	h.a.refreshAgentSync()
	h.runAll()
	before := inspectCalls
	h.tt.Frame()
	// 不存在的目标副标题是「未接入」，不带路径。
	if !h.tt.HasText("未接入") {
		t.Fatalf("absent target subtitle missing: %q", h.tt.Texts())
	}

	exists = true
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if inspectCalls <= before {
		t.Fatal("return did not re-inspect targets")
	}
	h.tt.Frame()
	if !h.tt.HasText("未接入（检测到已有配置 /demo/agent-home/.jushu/models.json）") {
		t.Fatalf("existing target subtitle missing: %q", h.tt.Texts())
	}
}
