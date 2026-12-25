package app

import (
	"context"
	"errors"
	"testing"

	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports/portstest"
)

func modelsFlowCatalog() []catalog.Model {
	return []catalog.Model{
		{ModelKey: "flow-claude-sonnet", ModelName: "Claude Sonnet", SupportsReasoning: true,
			ContextWindow: 200000, MaxOutputTokens: 64000,
			Protocols: []catalog.Protocol{{ProtocolType: catalog.ProtocolOpenAI, ApiFormat: catalog.ApiFormatChatCompletions}},
			Groups: []catalog.Group{
				{PlatformGroupID: "grp-a", GroupCode: "pool-a", GroupName: "优选线路", BillingMode: "flat",
					Tiers: []catalog.Tier{{CreditInput: "1.2", CreditOutput: "4.8", CreditCacheRead: "0.12", CreditCacheWrite: "1.2"}}},
			}},
		{ModelKey: "flow-deepseek-v3", ModelName: "DeepSeek V3", SupportsToolCall: true,
			ContextWindow: 128000, MaxOutputTokens: 16384,
			Protocols: []catalog.Protocol{{ProtocolType: catalog.ProtocolOpenAI, ApiFormat: catalog.ApiFormatChatCompletions}},
			Groups: []catalog.Group{
				{PlatformGroupID: "grp-a", GroupCode: "pool-a", GroupName: "优选线路", BillingMode: "flat",
					Tiers: []catalog.Tier{{CreditInput: "1.2", CreditOutput: "4.8", CreditCacheRead: "0.12", CreditCacheWrite: "1.2"}}},
			}},
	}
}

func startModelsApp(t *testing.T, h *harness) {
	t.Helper()
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) { return modelsFlowCatalog(), nil }
	h.startAuthenticated()
	h.a.navigate(RouteModels)
	h.runAll()
	if h.a.modelsPage.data.Status() != StatusReady {
		t.Fatalf("models first load failed: %v", h.a.modelsPage.data.Err())
	}
}

func TestModelsFirstNavigationRendersCards(t *testing.T) {
	h := newHarness(t)
	startModelsApp(t, h)
	for _, want := range []string{"模型", "Claude Sonnet", "flow-claude-sonnet", "DeepSeek V3", "优选线路", "积分消耗"} {
		if !h.tt.HasText(want) {
			t.Fatalf("missing %q: %q", want, h.tt.Texts())
		}
	}
	// 再次进入同一页面重新拉取目录（切换菜单即刷新；加载中不重复发起）。
	calls := 0
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		calls++
		return modelsFlowCatalog(), nil
	}
	h.a.navigate(RouteOverview)
	h.runAll()
	h.a.navigate(RouteModels)
	h.runAll()
	if calls != 1 {
		t.Fatalf("re-entering must reload the catalog once, calls=%d", calls)
	}
	if h.a.modelsPage.data.Status() != StatusReady {
		t.Fatalf("re-entering reload failed: %v", h.a.modelsPage.data.Err())
	}
}

func TestModelsRefreshReloadsCatalog(t *testing.T) {
	h := newHarness(t)
	startModelsApp(t, h)
	calls := 0
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		calls++
		return modelsFlowCatalog(), nil
	}
	h.a.refreshModels()
	h.runAll()
	if calls != 1 {
		t.Fatalf("refresh must reload once, calls=%d", calls)
	}
	if !h.tt.HasText("Claude Sonnet") {
		t.Fatalf("cards lost after refresh: %q", h.tt.Texts())
	}
}

func TestModelsFailureRetryAndRecovery(t *testing.T) {
	h := newHarness(t)
	calls := 0
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("catalog offline")
		}
		return modelsFlowCatalog(), nil
	}
	h.startAuthenticated()
	h.a.navigate(RouteModels)
	h.runAll()
	if !h.tt.HasText("模型目录加载失败：catalog offline") {
		t.Fatalf("error state missing: %q", h.tt.Texts())
	}
	_ = h.tt.Click("重试")
	h.runAll()
	if calls != 2 {
		t.Fatalf("retry must call gateway again, calls=%d", calls)
	}
	if !h.tt.HasText("Claude Sonnet") || !h.tt.HasText("推理") {
		t.Fatalf("recovered render missing: %q", h.tt.Texts())
	}
}

func TestModelsCopyWritesClipboardViaAppLayer(t *testing.T) {
	h := newHarness(t)
	startModelsApp(t, h)
	copied := ""
	h.a.system = &portstest.SystemStub{WriteClipboardFunc: func(text string) error { copied = text; return nil }}
	h.a.copyModelsText("flow-deepseek-v3")
	h.runAll()
	if copied != "flow-deepseek-v3" {
		t.Fatalf("clipboard copy mismatch: %q", copied)
	}
	if !h.tt.HasText("已复制到剪贴板") {
		t.Fatalf("copy notice missing: %q", h.tt.Texts())
	}
}

func TestModelsLogoutResetsPageState(t *testing.T) {
	h := newHarness(t)
	startModelsApp(t, h)
	h.a.modelsPage.view.Query = "claude"
	h.a.modelsPage.view.GroupExcluded = map[string]bool{"grp-a": true}
	h.a.Logout()
	h.runAll()
	if h.a.modelsPage.data.Status() != StatusIdle || h.a.modelsPage.data.HasData() {
		t.Fatalf("logout must reset models data: %+v", h.a.modelsPage.data)
	}
	if h.a.modelsPage.view.Query != "" || h.a.modelsPage.view.GroupExcluded != nil {
		t.Fatalf("logout must reset models view state: %+v", h.a.modelsPage.view)
	}
	// 重新登录后首次进入重新加载目录。
	calls := 0
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		calls++
		return modelsFlowCatalog(), nil
	}
	h.a.Login("user", "password")
	h.runAll()
	h.a.navigate(RouteModels)
	h.runAll()
	if calls != 1 || !h.tt.HasText("Claude Sonnet") {
		t.Fatalf("re-login reload mismatch: calls=%d texts=%q", calls, h.tt.Texts())
	}
}
