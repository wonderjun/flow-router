package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
	"flow-router/internal/ports/portstest"
)

func b4AppNow() time.Time {
	return time.Date(2026, 11, 29, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
}

func b4AppKey() apikey.Key {
	limit := "100.25"
	last := b4AppNow().Add(-time.Hour)
	return apikey.Key{
		KeyID: "key-1", Name: "生产密钥", Description: "服务端调用", KeyPrefix: "fk-ab****",
		CreditLimit: &limit, CreditUsed: "12.5", ExpireAt: b4AppNow().AddDate(0, 0, 10),
		Status: apikey.StatusActive, LastUsedAt: &last, CreatedAt: b4AppNow().AddDate(0, 0, -2),
		PlatformGroupIDs: []string{"g1"},
	}
}

func b4AppGroups() []catalog.Model {
	return []catalog.Model{{ModelKey: "m1", Groups: []catalog.Group{
		{PlatformGroupID: "g1", GroupCode: "premium", GroupName: "优选线路"},
		{PlatformGroupID: "g2", GroupCode: "stable", GroupName: "稳定线路"},
	}}}
}

func b4SecretVisible(h *harness) bool {
	info, ok := h.tt.AccessByRole(ui.RoleTextField, "API Key 明文")
	return ok && info.Value != ""
}

func startB4App(t *testing.T, h *harness, keys []apikey.Key) {
	t.Helper()
	h.now = b4AppNow()
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) { return keys, nil }
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) { return b4AppGroups(), nil }
	h.startAuthenticated()
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	if h.a.apiKeyPage.keys.Status() != StatusReady || h.a.apiKeyPage.groups.Status() != StatusReady {
		t.Fatalf("B4 first load failed: keys=%v groups=%v", h.a.apiKeyPage.keys.Err(), h.a.apiKeyPage.groups.Err())
	}
}

func TestB4FirstNavigationEmptyAndRefreshLifecycle(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, nil)
	if !h.tt.HasText("还没有 API Key") {
		t.Fatalf("empty state missing: %q", h.tt.Texts())
	}
	h.a.navigate(RouteOverview)
	h.runAll()
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	if !h.tt.HasText("API Key 管理") {
		t.Fatalf("route did not return: %q", h.tt.Texts())
	}
}

func TestB4ListErrorRetryAndGroupFailurePreservesAuthorization(t *testing.T) {
	h := newHarness(t)
	h.now = b4AppNow()
	listCalls, groupCalls := 0, 0
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) {
		listCalls++
		if listCalls == 1 {
			return nil, errors.New("list offline")
		}
		return []apikey.Key{b4AppKey()}, nil
	}
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		groupCalls++
		if groupCalls == 1 {
			return nil, errors.New("groups offline")
		}
		return b4AppGroups(), nil
	}
	h.startAuthenticated()
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	if !h.tt.HasText("密钥加载失败：list offline") || !h.tt.HasText("重试授权目录") {
		t.Fatalf("failure states missing: %q", h.tt.Texts())
	}
	_ = h.tt.Click("重试")
	_ = h.tt.Click("重试授权目录")
	h.runAll()
	if listCalls != 2 || groupCalls != 2 || !h.tt.HasText("生产密钥") {
		t.Fatalf("retry did not recover: list=%d groups=%d texts=%q", listCalls, groupCalls, h.tt.Texts())
	}
	h.a.openEditAPIKey("key-1")
	h.tt.Frame()
	if !h.a.apiKeyPage.view.Edit.Draft.GroupsReady || len(h.a.apiKeyPage.view.Edit.Draft.GroupIDs) != 1 {
		t.Fatalf("edit authorization was not preserved: %+v", h.a.apiKeyPage.view.Edit.Draft)
	}
}

func TestB4GroupRetryInsideDialogEnablesCreate(t *testing.T) {
	h := newHarness(t)
	h.now = b4AppNow()
	calls := 0
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) { return nil, nil }
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("catalog offline")
		}
		return b4AppGroups(), nil
	}
	h.startAuthenticated()
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	h.a.openCreateAPIKey()
	h.tt.Frame()
	if h.a.apiKeyPage.view.Create.Draft.GroupsReady {
		t.Fatal("failed catalog must not enable create authorization")
	}
	_ = h.tt.Click("重试目录")
	h.runAll()
	if calls != 2 || !h.a.apiKeyPage.view.Create.Draft.GroupsReady {
		t.Fatalf("dialog retry did not enable groups: calls=%d draft=%+v", calls, h.a.apiKeyPage.view.Create.Draft)
	}
}

func TestB4CreateValidationSingleSubmitAndOneTimeSecret(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, nil)
	creates := 0
	var got apikey.CreateInput
	const secret = "fk-DEMO-ONLY-NOT-A-REAL-KEY"
	h.gw.CreateKeyFunc = func(_ context.Context, in apikey.CreateInput) (apikey.Key, string, error) {
		creates++
		got = in
		key := b4AppKey()
		key.Name = in.Name
		return key, secret, nil
	}
	h.a.openCreateAPIKey()
	h.a.submitCreateAPIKey()
	h.a.apiKeyPage.view.Create.Draft.Name = "生产"
	h.a.apiKeyPage.view.Create.Draft.CreditLimit = "0"
	h.a.submitCreateAPIKey()
	h.a.apiKeyPage.view.Create.Draft.CreditLimit = "0.0000000001"
	h.a.submitCreateAPIKey()
	if creates != 0 {
		t.Fatal("credit requiring more than four stored decimal places must not call create")
	}
	h.a.apiKeyPage.view.Create.Draft.GroupIDs = []string{"g2"}
	h.a.apiKeyPage.view.Create.Draft.HasExpiry = true
	h.a.apiKeyPage.view.Create.Draft.ExpireAt = b4AppNow().AddDate(0, 0, -1)
	h.a.submitCreateAPIKey()
	if creates != 0 {
		t.Fatal("non-future create date must not call gateway")
	}
	h.a.apiKeyPage.view.Create.Draft.ExpireAt = b4AppNow().AddDate(0, 0, 1)
	h.a.apiKeyPage.view.Create.Draft.CreditLimit = "0.0001"
	h.a.submitCreateAPIKey()
	h.a.submitCreateAPIKey()
	if creates != 1 || h.a.apiKeyPage.busy != "create" {
		t.Fatalf("create must submit once: calls=%d busy=%q", creates, h.a.apiKeyPage.busy)
	}
	h.runAll()
	if creates != 1 || got.Name != "生产" || got.CreditLimit == nil || *got.CreditLimit != "0.0001" || len(got.PlatformGroupIDs) != 1 || got.PlatformGroupIDs[0] != "g2" || got.ExpireAt == nil {
		t.Fatalf("create input mismatch: %+v", got)
	}
	if h.a.apiKeyPage.plaintext != secret || !h.a.apiKeyPage.view.SecretOpen || h.a.apiKeyPage.view.Create.Open {
		t.Fatalf("one-time display state mismatch: %+v", h.a.apiKeyPage)
	}
	h.tt.Frame()
	if !b4SecretVisible(h) || !h.tt.HasText("明文只显示这一次") {
		t.Fatalf("secret dialog missing: %q", h.tt.Texts())
	}
	copied := ""
	h.a.system = &portstest.SystemStub{WriteClipboardFunc: func(text string) error { copied = text; return nil }}
	h.a.copyAPIKeySecret()
	h.runAll()
	if copied != secret || strings.Contains(h.a.apiKeyPage.view.Toast.Msg, secret) {
		t.Fatal("clipboard copy must be explicit and notice must not contain secret")
	}
	h.a.closeAPIKeySecret()
	h.tt.Frame()
	if h.a.apiKeyPage.plaintext != "" || b4SecretVisible(h) {
		t.Fatal("closing one-time display did not clear plaintext")
	}
	h.a.navigate(RouteOverview)
	h.runAll()
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	if b4SecretVisible(h) {
		t.Fatal("secret reappeared after leaving and returning")
	}
}

func TestB4CreateNetworkErrorDoesNotAutoRetryButAuthRefreshesOnce(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, nil)
	calls := 0
	h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
		calls++
		return apikey.Key{}, "", ports.NewUnavailableError(errors.New("offline"))
	}
	h.a.openCreateAPIKey()
	h.a.apiKeyPage.view.Create.Draft.Name = "key"
	h.a.apiKeyPage.view.Create.Draft.GroupIDs = []string{"g1"}
	h.a.submitCreateAPIKey()
	h.runAll()
	if calls != 1 || !h.a.apiKeyPage.view.Create.Open || !strings.Contains(h.a.apiKeyPage.view.Create.ServerError, "网络连接失败") {
		t.Fatalf("network failure handling mismatch: calls=%d form=%+v", calls, h.a.apiKeyPage.view.Create)
	}
	calls = 0
	h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
		calls++
		if calls == 1 {
			return apikey.Key{}, "", ports.NewUnauthenticatedError(5004, "expired", "")
		}
		return b4AppKey(), "fk-refresh-demo", nil
	}
	h.a.submitCreateAPIKey()
	h.runAll()
	if calls != 2 || h.a.apiKeyPage.plaintext != "fk-refresh-demo" {
		t.Fatalf("auth retry mismatch: calls=%d plaintext=%q", calls, h.a.apiKeyPage.plaintext)
	}
}

func TestB4UpdateNilEmptyAndExplicitClearAllConfirmation(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, []apikey.Key{b4AppKey()})
	var inputs []apikey.UpdateInput
	h.gw.UpdateKeyFunc = func(_ context.Context, id string, in apikey.UpdateInput) error {
		if id != "key-1" {
			t.Fatalf("update id = %q", id)
		}
		inputs = append(inputs, in)
		return nil
	}
	h.a.openEditAPIKey("key-1")
	h.a.apiKeyPage.view.Edit.Draft.Description = ""
	h.a.apiKeyPage.view.Edit.Draft.CreditLimit = ""
	h.a.apiKeyPage.view.Edit.Draft.HasExpiry = false
	h.a.submitEditAPIKey()
	h.runAll()
	if len(inputs) != 1 || inputs[0].Name != nil || inputs[0].ExpireAt == nil || *inputs[0].ExpireAt != "" || inputs[0].PlatformGroupIDs != nil || inputs[0].Description == nil || *inputs[0].Description != "" || inputs[0].CreditLimit == nil || *inputs[0].CreditLimit != "" {
		t.Fatalf("update tri-state mismatch: %+v", inputs)
	}
	h.a.openEditAPIKey("key-1")
	h.a.apiKeyPage.view.Edit.Draft.GroupsTouched = true
	h.a.apiKeyPage.view.Edit.Draft.GroupIDs = []string{}
	h.a.apiKeyPage.view.Edit.Draft.Description = "changed"
	h.a.submitEditAPIKey()
	if len(inputs) != 1 || !h.a.apiKeyPage.view.ClearGroupsOpen {
		t.Fatal("clear-all must wait for explicit confirmation")
	}
	h.a.cancelClearAPIKeyGroups()
	if len(inputs) != 1 {
		t.Fatal("cancel clear-all must not call update")
	}
	h.a.submitEditAPIKey()
	h.a.confirmClearAPIKeyGroups()
	h.runAll()
	if len(inputs) != 2 || inputs[1].PlatformGroupIDs == nil || *inputs[1].PlatformGroupIDs == nil || len(*inputs[1].PlatformGroupIDs) != 0 {
		t.Fatalf("confirmed clear-all wire mismatch: %+v", inputs)
	}
}

func TestB4UpdateErrorStaysInDialog(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, []apikey.Key{b4AppKey()})
	calls := 0
	h.gw.UpdateKeyFunc = func(context.Context, string, apikey.UpdateInput) error {
		calls++
		return ports.NewBusinessError(5002, "网关拒绝本次修改", "")
	}
	h.a.openEditAPIKey("key-1")
	h.a.apiKeyPage.view.Edit.Draft.Description = "changed"
	h.a.submitEditAPIKey()
	h.runAll()
	if calls != 1 || !h.a.apiKeyPage.view.Edit.Open || h.a.apiKeyPage.view.Edit.ServerError != "网关拒绝本次修改" {
		t.Fatalf("dialog error mismatch: calls=%d form=%+v", calls, h.a.apiKeyPage.view.Edit)
	}
	h.tt.Frame()
	if !h.tt.HasText("网关拒绝本次修改") {
		t.Fatalf("gateway error not visible: %q", h.tt.Texts())
	}
}

func TestB4RevokeDeleteConfirmCancelErrorAndUserRetry(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, []apikey.Key{b4AppKey()})
	revokes, deletes := 0, 0
	h.gw.RevokeKeyFunc = func(context.Context, string) error { revokes++; return nil }
	h.gw.DeleteKeyFunc = func(context.Context, string) error {
		deletes++
		if deletes == 1 {
			return ports.NewBusinessError(5002, "存在未结算预留", "")
		}
		return nil
	}
	h.a.askRevokeAPIKey("key-1")
	h.tt.Frame()
	if !h.tt.HasText("无法恢复为可用状态") {
		t.Fatalf("revoke consequence missing: %q", h.tt.Texts())
	}
	h.a.cancelAPIKeyConfirm()
	if revokes != 0 {
		t.Fatal("cancel must not revoke")
	}
	h.a.askRevokeAPIKey("key-1")
	h.tt.Frame()
	_ = h.tt.Click("确认撤销")
	h.runAll()
	if revokes != 1 {
		t.Fatalf("revokes = %d", revokes)
	}
	h.a.askDeleteAPIKey("key-1")
	h.tt.Frame()
	_ = h.tt.Click("确认删除")
	h.runAll()
	if deletes != 1 || !h.a.apiKeyPage.view.Confirm.Open || h.a.apiKeyPage.view.Confirm.Err == nil || !h.tt.HasText("存在未结算预留") {
		t.Fatalf("delete failure must stay visible: deletes=%d confirm=%+v", deletes, h.a.apiKeyPage.view.Confirm)
	}
	_ = h.tt.Click("重试")
	h.runAll()
	if deletes != 2 || h.a.apiKeyPage.view.Confirm.Open {
		t.Fatalf("user retry mismatch: deletes=%d confirm=%+v", deletes, h.a.apiKeyPage.view.Confirm)
	}
}

func TestB4LateCreateAfterRouteLeaveNeverResurfacesSecret(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, nil)
	started, release := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	h.a.async = func(fn func()) { wg.Add(1); go func() { defer wg.Done(); fn() }() }
	h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
		close(started)
		<-release
		return b4AppKey(), "fk-late-demo", nil
	}
	h.a.openCreateAPIKey()
	h.a.apiKeyPage.view.Create.Draft.Name = "late"
	h.a.apiKeyPage.view.Create.Draft.GroupIDs = []string{"g1"}
	h.a.submitCreateAPIKey()
	<-started
	h.a.navigate(RouteOverview)
	close(release)
	wg.Wait()
	h.runAll()
	if h.a.apiKeyPage.plaintext != "" || b4SecretVisible(h) || !h.a.apiKeyPage.dirty {
		t.Fatalf("late route result leaked or was not marked dirty: %+v", h.a.apiKeyPage)
	}
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	if b4SecretVisible(h) {
		t.Fatal("late secret reappeared on return")
	}
}

func TestB4LogoutAndNewSessionRejectLateCreateAndResetDialogs(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, nil)
	started, release := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	h.a.async = func(fn func()) { wg.Add(1); go func() { defer wg.Done(); fn() }() }
	h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
		close(started)
		<-release
		return b4AppKey(), "fk-old-session-demo", nil
	}
	h.a.openCreateAPIKey()
	h.a.apiKeyPage.view.Create.Draft.Name = "old"
	h.a.apiKeyPage.view.Create.Draft.GroupIDs = []string{"g1"}
	h.a.apiKeyPage.plaintext = "fk-existing-demo"
	h.a.apiKeyPage.view.SecretOpen = true
	h.a.submitCreateAPIKey()
	<-started
	h.a.Logout()
	if h.a.apiKeyPage.plaintext != "" || h.a.apiKeyPage.busy != "" || h.a.apiKeyPage.view.Create.Open || h.a.apiKeyPage.view.SecretOpen {
		t.Fatalf("logout did not reset B4 transient state: %+v", h.a.apiKeyPage)
	}
	h.a.async = func(fn func()) { fn() }
	h.a.Login("new-user", "password")
	h.runAll()
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	close(release)
	wg.Wait()
	h.runAll()
	if h.a.phase != PhaseAuthenticated || h.a.apiKeyPage.plaintext != "" || b4SecretVisible(h) {
		t.Fatalf("old session create contaminated new account: phase=%v state=%+v", h.a.phase, h.a.apiKeyPage)
	}
}

func TestB4LateCreateErrorCannotOverwriteNewAccountDialog(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, nil)
	started, release := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	h.a.async = func(fn func()) { wg.Add(1); go func() { defer wg.Done(); fn() }() }
	h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
		close(started)
		<-release
		return apikey.Key{}, "", ports.NewBusinessError(5002, "旧账号拒绝", "")
	}
	h.a.openCreateAPIKey()
	h.a.apiKeyPage.view.Create.Draft.Name = "old"
	h.a.apiKeyPage.view.Create.Draft.GroupIDs = []string{"g1"}
	h.a.submitCreateAPIKey()
	<-started
	h.a.Logout()
	h.a.async = func(fn func()) { fn() }
	h.a.Login("new-user", "password")
	h.runAll()
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	h.a.openCreateAPIKey()
	h.a.apiKeyPage.view.Create.ServerError = "新账号本地错误"
	close(release)
	wg.Wait()
	h.runAll()
	if h.a.apiKeyPage.view.Create.ServerError != "新账号本地错误" {
		t.Fatalf("old dialog error overwrote new account: %q", h.a.apiKeyPage.view.Create.ServerError)
	}
}

func TestB4SyncNavigationPassesOnlyKeyID(t *testing.T) {
	h := newHarness(t)
	startB4App(t, h, []apikey.Key{b4AppKey()})
	h.a.apiKeyPage.plaintext = "fk-must-not-cross"
	h.a.apiKeyPage.view.SecretOpen = true
	h.a.syncAPIKeyToAgent("key-1")
	h.runAll()
	if h.a.router.Path() != RouteAgentSync || h.a.agentSyncKeyID != "" || h.a.agentSyncPage.view.KeyID != "key-1" || h.a.apiKeyPage.plaintext != "" {
		t.Fatalf("sync seam mismatch: path=%s pending-id=%q selected-id=%q plaintext-still-set=%v", h.a.router.Path(), h.a.agentSyncKeyID, h.a.agentSyncPage.view.KeyID, h.a.apiKeyPage.plaintext != "")
	}
	// 密钥下拉按“名称 · 前缀”显示，裸 KeyID 不再出现在页面上；选中
	// 身份由上面的状态断言（view.KeyID == "key-1"）验证。
	if !h.tt.HasText("生产密钥 · fk-ab****") || b4SecretVisible(h) {
		t.Fatalf("B6 seam leaked or lost selection: %q", h.tt.Texts())
	}
	vault := &portstest.MemKeyVault{}
	_ = vault.Put(context.Background(), "key-1", "fk-vault-source-for-agent-sync")
	h.a.keyVault = vault
	h.a.probeAgentSyncSecret("key-1", true)
	h.runAll()
	// 开关流水线不在主线程构造请求：明文只在后台闭包注入，选择校验结构体根本没有 APIKey 字段。
	_, hint, ok := h.a.buildAgentSyncSelection(true)
	if !h.a.agentSyncPage.secretAvail["key-1"] || !ok {
		t.Fatalf("render projection must use probed availability cache: valid=%v hint=%q", ok, hint)
	}
	if strings.Contains(strings.Join(h.tt.Texts(), " "), "fk-vault-source-for-agent-sync") {
		t.Fatal("vault secret leaked into page texts")
	}
	h.a.Logout()
	if h.a.agentSyncKeyID != "" {
		t.Fatal("logout must clear B6 selection")
	}
}
