package app

import (
	"context"
	"testing"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/ports"
)

func TestB4LateCreateAfterSamePageReturnRefreshesMetadataWithoutSecret(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, nil)
	const secret = "fk-LATE-DEMO-ONLY-NOT-A-REAL-KEY"
	creates, lists := 0, 0
	h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
		creates++
		return b4AppKey(), secret, nil
	}
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) {
		lists++
		return []apikey.Key{b4AppKey()}, nil
	}
	var jobs b4JobQueue
	h.a.async = jobs.async
	h.a.openCreateAPIKey()
	h.a.apiKeyPage.view.Create.Draft.Name = "late-same-page"
	h.a.apiKeyPage.view.Create.Draft.GroupIDs = []string{"g1"}
	h.a.submitCreateAPIKey()
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAPIKeys)
	oldRouteSeq := h.a.apiKeyPage.routeSeq

	jobs.runNext(t)
	h.disp.RunAll()
	h.tt.Frame()
	if creates != 1 || h.a.apiKeyPage.routeSeq != oldRouteSeq || h.a.apiKeyPage.plaintext != "" || h.a.apiKeyPage.view.SecretOpen {
		t.Fatalf("late same-page create revived transient output: creates=%d state=%+v", creates, h.a.apiKeyPage)
	}
	// 同页完成直接排元数据刷新（不依赖 dirty）；经由总览的往返现在还会排一个
	// 总览刷新任务，跑完全部排队任务后再核对列表只刷新了一次。
	if len(jobs.jobs) < 1 || h.a.apiKeyPage.dirty {
		t.Fatalf("same-page completion did not schedule metadata refresh: jobs=%d dirty=%v", len(jobs.jobs), h.a.apiKeyPage.dirty)
	}
	for i := 0; i < 10 && len(jobs.jobs) > 0; i++ {
		jobs.runNext(t)
		h.disp.RunAll()
	}
	h.tt.Frame()
	if len(jobs.jobs) != 0 {
		t.Fatalf("drain left queued jobs: %d", len(jobs.jobs))
	}
	if lists != 1 || !h.tt.HasText("生产密钥") || b4SecretVisible(h) {
		t.Fatalf("same-page metadata did not refresh without another navigation: lists=%d texts=%q", lists, h.tt.Texts())
	}
}

func TestB4MutationCompletionDuringListLoadKeepsDirtyAndRefreshesAfterward(t *testing.T) {
	h := newHarness(t)
	oldKey := b4AppKey()
	startB4App(t, h, []apikey.Key{oldKey})
	updated := oldKey
	updated.Name = "刷新后密钥"
	updated.Description = "后台写操作已完成"
	lists := 0
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) {
		lists++
		if lists == 1 {
			return []apikey.Key{oldKey}, nil
		}
		return []apikey.Key{updated}, nil
	}
	h.gw.UpdateKeyFunc = func(context.Context, string, apikey.UpdateInput) error {
		return nil
	}
	var jobs b4JobQueue
	h.a.async = jobs.async
	h.a.openEditAPIKey("key-1")
	h.a.apiKeyPage.view.Edit.Draft.Name = updated.Name
	h.a.submitEditAPIKey()
	h.a.loadAPIKeys()

	jobs.runNext(t)
	h.disp.RunAll()
	h.tt.Frame()
	if !h.a.apiKeyPage.dirty || h.a.apiKeyPage.keys.Status() != StatusLoading || len(jobs.jobs) != 1 {
		t.Fatalf("completion dirty state was swallowed during list load: dirty=%v status=%v jobs=%d", h.a.apiKeyPage.dirty, h.a.apiKeyPage.keys.Status(), len(jobs.jobs))
	}
	jobs.runNext(t)
	h.disp.RunAll()
	h.tt.Frame()
	if h.a.apiKeyPage.dirty || len(jobs.jobs) != 1 {
		t.Fatalf("settled pre-mutation list did not queue a follow-up refresh: dirty=%v jobs=%d", h.a.apiKeyPage.dirty, len(jobs.jobs))
	}
	jobs.runNext(t)
	h.disp.RunAll()
	h.tt.Frame()
	if lists != 2 || !h.tt.HasText("刷新后密钥") || !h.tt.HasText("后台写操作已完成") {
		t.Fatalf("follow-up metadata refresh missing: lists=%d texts=%q", lists, h.tt.Texts())
	}
}

func TestB4LateUpdateErrorAfterSamePageReturnDoesNotReopenFeedback(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, []apikey.Key{b4AppKey()})
	h.gw.UpdateKeyFunc = func(context.Context, string, apikey.UpdateInput) error {
		return ports.NewBusinessError(5002, "旧路由合成错误", "")
	}
	var jobs b4JobQueue
	h.a.async = jobs.async
	h.a.openEditAPIKey("key-1")
	h.a.apiKeyPage.view.Edit.Draft.Description = "late-error"
	h.a.submitEditAPIKey()
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAPIKeys)
	jobs.runNext(t)
	h.disp.RunAll()
	h.tt.Frame()
	if h.tt.HasText("旧路由合成错误") || h.a.apiKeyPage.view.Edit.Open || h.a.apiKeyPage.plaintext != "" {
		t.Fatalf("old route error or secret reopened: texts=%q state=%+v", h.tt.Texts(), h.a.apiKeyPage.view)
	}
	h.a.openEditAPIKey("key-1")
	if h.a.apiKeyPage.view.Edit.ServerError != "" {
		t.Fatalf("old error contaminated a later dialog: %q", h.a.apiKeyPage.view.Edit.ServerError)
	}
}
