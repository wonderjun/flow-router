package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
	"flow-router/internal/ports/portstest"
)

type keyVaultErrorWrapper struct {
	ports.KeyVault
	putErr    error
	deleteErr error
}

func (w keyVaultErrorWrapper) Put(ctx context.Context, keyID, secret string) error {
	if w.putErr != nil {
		return w.putErr
	}
	return w.KeyVault.Put(ctx, keyID, secret)
}

func (w keyVaultErrorWrapper) Delete(ctx context.Context, keyID string) error {
	if w.deleteErr != nil {
		return w.deleteErr
	}
	return w.KeyVault.Delete(ctx, keyID)
}

func TestLoginAutoCreatesDefaultKeyAndStoresSecret(t *testing.T) {
	h := newHarness(t)
	h.goAnonymous()
	vault := &portstest.MemKeyVault{}
	h.a.keyVault = vault

	listCalls, modelCalls, createCalls := 0, 0, 0
	var gotCreate apikey.CreateInput
	const secret = "fk-auto-default-secret"
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) {
		listCalls++
		return nil, nil
	}
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		modelCalls++
		return []catalog.Model{
			{ModelKey: "m1", Groups: []catalog.Group{{PlatformGroupID: "g1"}, {PlatformGroupID: "g2"}}},
			{ModelKey: "m2", Groups: []catalog.Group{{PlatformGroupID: "g2"}, {PlatformGroupID: "g3"}}},
		}, nil
	}
	h.gw.CreateKeyFunc = func(_ context.Context, in apikey.CreateInput) (apikey.Key, string, error) {
		createCalls++
		gotCreate = in
		return apikey.Key{KeyID: "key-default-1", Name: in.Name}, secret, nil
	}

	h.a.Login("demo", "demo123")
	if h.a.ensureDefaultKeyRunning {
		t.Fatal("ensure flag must only be set by login completion callback on main thread")
	}
	if !h.disp.RunOne() {
		t.Fatal("login completion callback was not queued")
	}
	if h.a.phase != PhaseAuthenticated {
		t.Fatalf("phase = %v, want authenticated", h.a.phase)
	}
	if !h.a.ensureDefaultKeyRunning {
		t.Fatal("ensureDefaultKeyRunning should stay true until completion publish runs")
	}
	if h.a.apiKeyPage.dirty {
		t.Fatal("dirty must only be published via publishIf on completion")
	}
	h.a.ensureDefaultAPIKey(h.a.currentEpoch())
	if listCalls != 1 || modelCalls != 1 || createCalls != 1 {
		t.Fatalf("reentrant ensure ran extra work: list=%d models=%d create=%d", listCalls, modelCalls, createCalls)
	}

	h.runAll()
	if h.a.ensureDefaultKeyRunning {
		t.Fatal("ensureDefaultKeyRunning must reset after completion")
	}
	if !h.a.apiKeyPage.dirty {
		t.Fatal("apiKeyPage.dirty must be set after auto-create")
	}
	if gotCreate.Name != "default" || !slices.Equal(gotCreate.PlatformGroupIDs, []string{"g1", "g2", "g3"}) {
		t.Fatalf("Create input = %+v", gotCreate)
	}
	if got, err := vault.Get(context.Background(), "key-default-1"); err != nil || got != secret {
		t.Fatalf("vault Get = %q, %v", got, err)
	}
	if h.a.auth.ServerError != "" || h.a.phase != PhaseAuthenticated {
		t.Fatalf("login state polluted: phase=%v serverErr=%q", h.a.phase, h.a.auth.ServerError)
	}

	h.a.navigate(RouteAPIKeys)
	h.runAll()
	if h.a.apiKeyPage.dirty {
		t.Fatal("dirty flag must be consumed on entering API Keys")
	}
}

func TestLoginEnsureDefaultKeySkipsWhenKeysExist(t *testing.T) {
	h := newHarness(t)
	h.goAnonymous()
	vault := &portstest.MemKeyVault{}
	h.a.keyVault = vault

	listCalls, modelCalls, createCalls := 0, 0, 0
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) {
		listCalls++
		return []apikey.Key{b4AppKey()}, nil
	}
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		modelCalls++
		return b4AppGroups(), nil
	}
	h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
		createCalls++
		return apikey.Key{KeyID: "unexpected"}, "unexpected-secret", nil
	}

	h.a.Login("demo", "demo123")
	h.runAll()
	if listCalls != 1 || modelCalls != 0 || createCalls != 0 {
		t.Fatalf("existing keys must skip models/create: list=%d models=%d create=%d", listCalls, modelCalls, createCalls)
	}
	if h.a.apiKeyPage.dirty || h.a.ensureDefaultKeyRunning {
		t.Fatalf("unexpected state after skip: dirty=%v running=%v", h.a.apiKeyPage.dirty, h.a.ensureDefaultKeyRunning)
	}
	if h.a.phase != PhaseAuthenticated {
		t.Fatalf("phase = %v", h.a.phase)
	}
}

func TestLoginEnsureDefaultKeyFailuresAreSilentAndNeverRetry(t *testing.T) {
	cases := []struct {
		name        string
		listErr     error
		models      []catalog.Model
		modelsErr   error
		createErr   error
		emptySecret bool
		putErr      error
		wantCreates int
		wantDirty   bool
	}{
		{name: "list-error", listErr: errors.New("list offline"), wantCreates: 0},
		{
			name: "models-error", modelsErr: errors.New("models offline"), wantCreates: 0,
		},
		{
			name: "empty-groups", models: []catalog.Model{{ModelKey: "m", Groups: []catalog.Group{{PlatformGroupID: ""}}}},
			wantCreates: 0,
		},
		{
			name: "create-error", models: b4AppGroups(), createErr: ports.NewBusinessError(5002, "创建额度不足合成文案", ""),
			wantCreates: 1,
		},
		{
			name: "empty-secret", models: b4AppGroups(), emptySecret: true,
			wantCreates: 1, wantDirty: true,
		},
		{
			name: "vault-put-fails", models: b4AppGroups(), putErr: errors.New("keychain locked"),
			wantCreates: 1, wantDirty: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.goAnonymous()
			memVault := &portstest.MemKeyVault{}
			h.a.keyVault = keyVaultErrorWrapper{KeyVault: memVault, putErr: tc.putErr}
			modelCalls, createCalls := 0, 0
			h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) { return nil, tc.listErr }
			h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
				modelCalls++
				if tc.models != nil {
					return tc.models, nil
				}
				return b4AppGroups(), tc.modelsErr
			}
			h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
				createCalls++
				if tc.emptySecret {
					return apikey.Key{KeyID: "key-no-secret"}, "", tc.createErr
				}
				return apikey.Key{KeyID: "key-created"}, "fk-created-secret", tc.createErr
			}

			h.a.Login("demo", "demo123")
			h.runAll()
			if h.a.phase != PhaseAuthenticated || h.a.auth.ServerError != "" || h.a.auth.Toast.Msg != "" {
				t.Fatalf("best-effort failure polluted login: phase=%v serverErr=%q notice=%q", h.a.phase, h.a.auth.ServerError, h.a.auth.Toast.Msg)
			}
			if h.a.apiKeyPage.dirty != tc.wantDirty || h.a.ensureDefaultKeyRunning {
				t.Fatalf("state mismatch: dirty=%v wantDirty=%v running=%v", h.a.apiKeyPage.dirty, tc.wantDirty, h.a.ensureDefaultKeyRunning)
			}
			if createCalls != tc.wantCreates {
				t.Fatalf("Create calls = %d, want %d (no retry)", createCalls, tc.wantCreates)
			}
			if tc.modelsErr != nil && modelCalls != 1 {
				t.Fatalf("Models must be called once, got %d", modelCalls)
			}
			if h.tt.HasText("创建额度不足合成文案") {
				t.Fatal("background Create failure surfaced in UI")
			}
			if _, err := memVault.Get(context.Background(), "key-created"); !errors.Is(err, ports.ErrNoKeySecret) {
				t.Fatalf("unexpected vault entry on failure: %v", err)
			}
		})
	}
}

func TestEnsureDefaultKeyStartRestoreAndNilVaultSkip(t *testing.T) {
	t.Run("Start restore never auto-creates", func(t *testing.T) {
		h := newHarness(t)
		vault := &portstest.MemKeyVault{}
		h.a.keyVault = vault
		listCalls, createCalls := 0, 0
		h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) {
			listCalls++
			return nil, nil
		}
		h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
			createCalls++
			return apikey.Key{KeyID: "key-x"}, "secret", nil
		}
		if err := h.store.Save(context.Background(), h.tokens); err != nil {
			t.Fatal(err)
		}
		h.a.Start()
		h.runAll()
		if h.a.phase != PhaseAuthenticated || listCalls != 0 || createCalls != 0 || h.a.ensureDefaultKeyRunning {
			t.Fatalf("Start must not auto-create: phase=%v list=%d create=%d running=%v", h.a.phase, listCalls, createCalls, h.a.ensureDefaultKeyRunning)
		}
	})

	t.Run("nil vault skips cleanly including New(Deps{})", func(t *testing.T) {
		h := newHarness(t)
		listCalls, createCalls := 0, 0
		h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) { listCalls++; return nil, nil }
		h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
			createCalls++
			return apikey.Key{}, "", nil
		}
		h.a.Login("demo", "demo123")
		h.runAll()
		if h.a.phase != PhaseAuthenticated || listCalls != 0 || createCalls != 0 {
			t.Fatalf("nil vault should skip auto-create: phase=%v list=%d create=%d", h.a.phase, listCalls, createCalls)
		}

		a := New(Deps{})
		a.ensureDefaultAPIKey(a.currentEpoch())
		a.saveKeySecret(0, "k", "s")
		a.deleteKeySecret(0, "k")
		if a.ensureDefaultKeyRunning {
			t.Fatal("New(Deps{}) must not start ensure task without vault")
		}
	})
}

func TestEnsureDefaultKeySessionIsolationAndEpochGuards(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	vault := &portstest.MemKeyVault{}
	h.a.keyVault = vault
	createCalls := 0
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) { return nil, nil }
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) { return b4AppGroups(), nil }
	h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
		createCalls++
		return apikey.Key{KeyID: "key-old-session"}, "fk-old-secret", nil
	}
	epoch := h.a.currentEpoch()
	h.a.ensureDefaultAPIKey(epoch)
	if !h.a.ensureDefaultKeyRunning {
		t.Fatal("guard must be set synchronously on main thread")
	}
	if err := vault.Put(context.Background(), "keep", "keep-secret"); err != nil {
		t.Fatal(err)
	}
	h.a.saveKeySecret(epoch-1, "stale-key", "stale-secret")
	h.a.deleteKeySecret(epoch-1, "keep")
	if _, err := vault.Get(context.Background(), "stale-key"); !errors.Is(err, ports.ErrNoKeySecret) {
		t.Fatal("stale epoch must not write vault")
	}
	if got, err := vault.Get(context.Background(), "keep"); err != nil || got != "keep-secret" {
		t.Fatal("stale epoch must not delete vault entry")
	}

	h.a.Logout()
	h.runAll()
	if h.a.phase != PhaseAnonymous || h.a.ensureDefaultKeyRunning || h.a.apiKeyPage.dirty {
		t.Fatalf("logout during ensure did not reset state: phase=%v running=%v dirty=%v", h.a.phase, h.a.ensureDefaultKeyRunning, h.a.apiKeyPage.dirty)
	}
	h.disp.RunAll()
	if h.a.phase != PhaseAnonymous || h.a.apiKeyPage.dirty {
		t.Fatalf("late ensure callback affected anonymous state: phase=%v dirty=%v", h.a.phase, h.a.apiKeyPage.dirty)
	}
	if got, err := vault.Get(context.Background(), "keep"); err != nil || got != "keep-secret" {
		t.Fatal("anonymous publish must not clear unrelated vault data")
	}
}

func TestEnsureDefaultKeyDropsDirtyWhenSessionChangesAfterWork(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	h.a.keyVault = &portstest.MemKeyVault{}
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) { return nil, nil }
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) { return b4AppGroups(), nil }
	h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
		return apikey.Key{KeyID: "key-race"}, "fk-race-secret", nil
	}
	var jobs b4JobQueue
	h.a.async = jobs.async
	epoch := h.a.currentEpoch()
	h.a.ensureDefaultAPIKey(epoch)
	h.a.apiKeyPage.dirty = false
	jobs.runNext(t)
	h.a.Logout()
	h.runAll()
	if h.a.phase != PhaseAnonymous || h.a.apiKeyPage.dirty || h.a.ensureDefaultKeyRunning {
		t.Fatalf("stale completion contaminated anonymous session: phase=%v dirty=%v running=%v", h.a.phase, h.a.apiKeyPage.dirty, h.a.ensureDefaultKeyRunning)
	}
}

func TestManualCreateRevokeDeleteMaintainKeyVault(t *testing.T) {
	h := newHarness(t)
	vault := &portstest.MemKeyVault{}
	h.a.keyVault = vault
	keys := []apikey.Key{b4AppKey()}
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) { return keys, nil }
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) { return b4AppGroups(), nil }
	h.startAuthenticated()
	h.a.navigate(RouteAPIKeys)
	h.runAll()

	const manualSecret = "fk-manual-create-secret"
	h.gw.CreateKeyFunc = func(_ context.Context, in apikey.CreateInput) (apikey.Key, string, error) {
		k := b4AppKey()
		k.KeyID = "key-manual"
		k.Name = in.Name
		return k, manualSecret, nil
	}
	h.a.openCreateAPIKey()
	h.a.apiKeyPage.view.Create.Draft.Name = "手动密钥"
	h.a.apiKeyPage.view.Create.Draft.GroupIDs = []string{"g1"}
	h.a.submitCreateAPIKey()
	h.runAll()
	if got, err := vault.Get(context.Background(), "key-manual"); err != nil || got != manualSecret {
		t.Fatalf("manual create secret not stored in vault: %q, %v", got, err)
	}
	h.a.closeAPIKeySecret()

	// 手动创建失败不写 vault。
	h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
		return apikey.Key{}, "", ports.NewBusinessError(5002, "创建被拒绝", "")
	}
	h.a.openCreateAPIKey()
	h.a.apiKeyPage.view.Create.Draft.Name = "失败密钥"
	h.a.apiKeyPage.view.Create.Draft.GroupIDs = []string{"g1"}
	h.a.submitCreateAPIKey()
	h.runAll()
	if _, err := vault.Get(context.Background(), "key-manual"); err != nil {
		t.Fatal("failed create must not disturb existing vault entries")
	}
	h.a.closeCreateAPIKey()

	// 撤销失败保留 vault，撤销成功删除 vault。
	ctx := context.Background()
	if err := vault.Put(ctx, "key-1", "fk-existing-secret"); err != nil {
		t.Fatal(err)
	}
	revokeCalls := 0
	h.gw.RevokeKeyFunc = func(context.Context, string) error {
		revokeCalls++
		if revokeCalls == 1 {
			return errors.New("revoke offline")
		}
		return nil
	}
	h.a.askRevokeAPIKey("key-1")
	h.a.confirmAPIKeyAction()
	h.runAll()
	if got, err := vault.Get(ctx, "key-1"); err != nil || got != "fk-existing-secret" {
		t.Fatalf("failed revoke must keep vault secret: %q, %v", got, err)
	}
	h.a.confirmAPIKeyAction()
	h.runAll()
	if _, err := vault.Get(ctx, "key-1"); !errors.Is(err, ports.ErrNoKeySecret) {
		t.Fatalf("successful revoke must delete vault secret: %v", err)
	}

	// 删除失败保留 vault，删除成功删除 vault。
	if err := vault.Put(ctx, "key-1", "fk-existing-secret"); err != nil {
		t.Fatal(err)
	}
	deleteCalls := 0
	h.gw.DeleteKeyFunc = func(context.Context, string) error {
		deleteCalls++
		if deleteCalls == 1 {
			return errors.New("delete offline")
		}
		return nil
	}
	h.a.askDeleteAPIKey("key-1")
	h.a.confirmAPIKeyAction()
	h.runAll()
	if _, err := vault.Get(ctx, "key-1"); err != nil {
		t.Fatalf("failed delete must keep vault secret: %v", err)
	}

	// vault Delete 失败静默，不影响删除 UI 成功。
	h.a.keyVault = keyVaultErrorWrapper{KeyVault: vault, deleteErr: errors.New("keychain unavailable")}
	h.a.confirmAPIKeyAction()
	h.runAll()
	if h.a.apiKeyPage.view.Confirm.Open || h.a.phase != PhaseAuthenticated || !strings.Contains(h.a.apiKeyPage.view.Toast.Msg, "已删除") {
		t.Fatalf("vault Delete failure must not affect UI delete success: confirm=%+v notice=%q", h.a.apiKeyPage.view.Confirm, h.a.apiKeyPage.view.Toast.Msg)
	}

	// nil vault 下手动创建/撤销/删除也不崩。
	h.a.keyVault = nil
	if err := vault.Delete(ctx, "key-1"); err != nil {
		t.Fatal(err)
	}
	h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
		return apikey.Key{KeyID: "key-nil-vault"}, "fk-nil-vault-secret", nil
	}
	h.a.openCreateAPIKey()
	h.a.apiKeyPage.view.Create.Draft.Name = "nil vault"
	h.a.apiKeyPage.view.Create.Draft.GroupIDs = []string{"g1"}
	h.a.submitCreateAPIKey()
	h.runAll()
	h.a.closeAPIKeySecret()
	h.a.askRevokeAPIKey("key-1")
	h.a.confirmAPIKeyAction()
	h.runAll()
	if _, err := vault.Get(ctx, "key-1"); !errors.Is(err, ports.ErrNoKeySecret) {
		t.Fatal("nil vault path must not panic or write old vault")
	}
}
