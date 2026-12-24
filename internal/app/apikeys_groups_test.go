package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
)

func b4ClickDialogControl(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	var target, dialog ui.AccessInfo
	for range 8 {
		var current, currentDialog ui.AccessInfo
		for _, info := range tt.AccessAll() {
			if info.Name == label && current.Name == "" {
				current = info
			}
			if info.Role == ui.RoleDialog && currentDialog.Name == "" {
				currentDialog = info
			}
		}
		target, dialog = current, currentDialog
		if target.Name == "" || dialog.Bounds.H <= 0 {
			t.Fatalf("dialog control %q missing: %q", label, tt.Texts())
		}
		if !target.Offscreen {
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
			return
		}
		dy := float32(140)
		if target.Bounds.Y < dialog.Bounds.Y {
			dy = -140
		}
		tt.Scroll(850, 590, 0, dy)
		tt.Frame()
	}
	t.Fatalf("dialog control %q stayed outside visible area: target=%+v dialog=%+v", label, target, dialog)
}

func TestB4UnknownGroupCanBeRemovedBeforeValidReplacement(t *testing.T) {
	h := newHarness(t)
	key := b4AppKey()
	key.PlatformGroupIDs = []string{"g1", "legacy"}
	startB4App(t, h, []apikey.Key{key})
	var inputs []apikey.UpdateInput
	h.gw.UpdateKeyFunc = func(_ context.Context, id string, in apikey.UpdateInput) error {
		inputs = append(inputs, in)
		return nil
	}

	h.a.openEditAPIKey("key-1")
	h.a.apiKeyPage.view.Edit.Draft.Description = "name-only-change"
	h.a.submitEditAPIKey()
	h.runAll()
	if len(inputs) != 1 || inputs[0].PlatformGroupIDs != nil {
		t.Fatalf("untouched directory-external authorization must stay nil: %+v", inputs)
	}

	h.a.openEditAPIKey("key-1")
	h.tt.Frame()
	h.a.apiKeyPage.view.Edit.Draft.GroupIDs = []string{"g1", "legacy", "g2"}
	h.a.apiKeyPage.view.Edit.Draft.GroupsTouched = true
	h.a.submitEditAPIKey()
	if len(inputs) != 1 || !strings.Contains(h.a.apiKeyPage.view.Edit.ServerError, "先移除所有目录外项") {
		t.Fatalf("invalid whole-set replacement was not rejected: inputs=%+v form=%+v", inputs, h.a.apiKeyPage.view.Edit)
	}
	h.tt.Frame()
	b4ClickDialogControl(t, h.tt, "legacy（目录外/已停用；未修改授权时保留）")
	h.tt.Frame()
	if strings.Join(h.a.apiKeyPage.view.Edit.Draft.GroupIDs, ",") != "g1,g2" {
		t.Fatalf("directory-external item was not explicitly removed: %+v", h.a.apiKeyPage.view.Edit.Draft)
	}
	if err := h.tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	h.runAll()
	if len(inputs) != 2 || inputs[1].PlatformGroupIDs == nil || strings.Join(*inputs[1].PlatformGroupIDs, ",") != "g1,g2" {
		t.Fatalf("explicit removal and replacement mismatch: inputs=%+v form=%+v", inputs, h.a.apiKeyPage.view.Edit)
	}
}

func TestB4CatalogRefreshPreservesUntouchedAuthorizationAsNil(t *testing.T) {
	h := newHarness(t)
	key := b4AppKey()
	key.PlatformGroupIDs = []string{"g1"}
	modelCalls := 0
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) { return []apikey.Key{key}, nil }
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		modelCalls++
		if modelCalls == 1 {
			return b4AppGroups(), nil
		}
		return []catalog.Model{{ModelKey: "m1", Groups: []catalog.Group{{PlatformGroupID: "g2", GroupName: "新稳定线路"}}}}, nil
	}
	h.startAuthenticated()
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	var input apikey.UpdateInput
	h.gw.UpdateKeyFunc = func(_ context.Context, _ string, in apikey.UpdateInput) error {
		input = in
		return nil
	}

	h.a.openEditAPIKey("key-1")
	h.tt.Frame()
	if err := h.tt.Click("刷新目录"); err != nil {
		t.Fatal(err)
	}
	h.runAll()
	if modelCalls != 2 || !h.a.apiKeyPage.view.Edit.Draft.GroupsReady || !h.tt.HasText("g1（目录外/已停用；未修改授权时保留）") {
		t.Fatalf("catalog refresh did not update effective groups: calls=%d texts=%q", modelCalls, h.tt.Texts())
	}
	h.a.apiKeyPage.view.Edit.Draft.Description = "changed-after-refresh"
	h.a.submitEditAPIKey()
	h.runAll()
	if input.PlatformGroupIDs != nil {
		t.Fatalf("refresh alone must not replace now-external authorization: %+v", input)
	}
}

func TestB4CatalogRefreshDoesNotDropTouchedAuthorization(t *testing.T) {
	h := newHarness(t)
	key := b4AppKey()
	startB4App(t, h, []apikey.Key{key})
	modelCalls := 1
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		modelCalls++
		if modelCalls == 2 {
			return b4AppGroups(), nil
		}
		return []catalog.Model{{ModelKey: "m1", Groups: []catalog.Group{{PlatformGroupID: "g2", GroupName: "稳定线路"}}}}, nil
	}
	updates := 0
	var input apikey.UpdateInput
	h.gw.UpdateKeyFunc = func(_ context.Context, _ string, in apikey.UpdateInput) error {
		updates++
		input = in
		return nil
	}
	var jobs b4JobQueue
	h.a.async = jobs.async
	h.a.openEditAPIKey("key-1")
	h.tt.Frame()
	if err := h.tt.Click("刷新目录"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	h.a.apiKeyPage.view.Edit.Draft.GroupIDs = []string{"g2"}
	h.a.apiKeyPage.view.Edit.Draft.GroupsTouched = true
	if err := h.tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if updates != 0 || h.a.apiKeyPage.view.Edit.Draft.GroupsReady || len(h.a.apiKeyPage.view.Edit.Draft.GroupIDs) != 1 || !strings.Contains(h.a.apiKeyPage.view.Edit.ServerError, "不会丢弃") {
		t.Fatalf("touched authorization was dropped during refresh: updates=%d draft=%+v", updates, h.a.apiKeyPage.view.Edit.Draft)
	}
	jobs.runNext(t)
	h.disp.RunAll()
	h.tt.Frame()
	if err := h.tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	jobs.runNext(t)
	h.disp.RunAll()
	h.tt.Frame()
	if updates != 1 || input.PlatformGroupIDs == nil || strings.Join(*input.PlatformGroupIDs, ",") != "g2" {
		t.Fatalf("successful refreshed replacement mismatch: updates=%d input=%+v", updates, input)
	}
}

func TestB4CatalogFailureKeepsTouchedClearUntilRetry(t *testing.T) {
	h := newHarness(t)
	key := b4AppKey()
	startB4App(t, h, []apikey.Key{key})
	modelCalls := 1
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		modelCalls++
		if modelCalls == 2 {
			return nil, errors.New("合成目录失败")
		}
		return b4AppGroups(), nil
	}
	updates := 0
	var input apikey.UpdateInput
	h.gw.UpdateKeyFunc = func(_ context.Context, _ string, in apikey.UpdateInput) error {
		updates++
		input = in
		return nil
	}
	h.a.openEditAPIKey("key-1")
	h.tt.Frame()
	if err := h.tt.Click("清空授权"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.Click("刷新目录"); err != nil {
		t.Fatal(err)
	}
	h.runAll()
	h.a.submitEditAPIKey()
	if updates != 0 || len(h.a.apiKeyPage.view.Edit.Draft.GroupIDs) != 0 || h.a.apiKeyPage.view.Edit.Draft.GroupsReady {
		t.Fatalf("failed catalog dropped explicit clear: updates=%d draft=%+v", updates, h.a.apiKeyPage.view.Edit.Draft)
	}
	h.tt.Frame()
	b4ClickDialogControl(t, h.tt, "重试目录")
	h.runAll()
	if !h.a.apiKeyPage.view.Edit.Draft.GroupsReady || h.a.apiKeyPage.groups.Err() != nil {
		t.Fatalf("catalog retry did not recover: calls=%d draft=%+v err=%v texts=%q", modelCalls, h.a.apiKeyPage.view.Edit.Draft, h.a.apiKeyPage.groups.Err(), h.tt.Texts())
	}
	h.a.submitEditAPIKey()
	h.tt.Frame()
	if !h.a.apiKeyPage.view.ClearGroupsOpen {
		t.Fatalf("successful retry lost clear-all confirmation: form=%+v", h.a.apiKeyPage.view.Edit)
	}
	if err := h.tt.Click("确认撤销全部授权"); err != nil {
		t.Fatal(err)
	}
	h.runAll()
	if updates != 1 || input.PlatformGroupIDs == nil || len(*input.PlatformGroupIDs) != 0 {
		t.Fatalf("retried clear-all mismatch: updates=%d input=%+v", updates, input)
	}
}

func TestB4ReadyEmptyCatalogAllowsEditClearButNotCreate(t *testing.T) {
	h := newHarness(t)
	key := b4AppKey()
	h.gw.ListKeysFunc = func(context.Context) ([]apikey.Key, error) { return []apikey.Key{key}, nil }
	h.gw.ModelsFunc = func(context.Context) ([]catalog.Model, error) {
		return []catalog.Model{{ModelKey: "empty"}}, nil
	}
	h.startAuthenticated()
	h.a.navigate(RouteAPIKeys)
	h.runAll()
	creates := 0
	h.gw.CreateKeyFunc = func(context.Context, apikey.CreateInput) (apikey.Key, string, error) {
		creates++
		return key, "fk-empty-demo", nil
	}
	h.a.openCreateAPIKey()
	h.a.apiKeyPage.view.Create.Draft.Name = "cannot-create"
	h.a.submitCreateAPIKey()
	if creates != 0 {
		t.Fatal("create submitted with a ready but empty catalog")
	}
	h.tt.Frame()
	if !h.tt.HasText("请至少选择一个有效授权分组") {
		t.Fatalf("empty catalog create validation missing: %q", h.tt.Texts())
	}
	h.a.closeCreateAPIKey()

	var input apikey.UpdateInput
	h.gw.UpdateKeyFunc = func(_ context.Context, _ string, in apikey.UpdateInput) error {
		input = in
		return nil
	}
	h.a.openEditAPIKey("key-1")
	if !h.a.apiKeyPage.view.Edit.Draft.GroupsReady {
		t.Fatal("ready empty catalog must enable explicit edit clearing")
	}
	h.tt.Frame()
	if err := h.tt.Click("清空授权"); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	if err := h.tt.Click("确认撤销全部授权"); err != nil {
		t.Fatal(err)
	}
	h.runAll()
	if input.PlatformGroupIDs == nil || len(*input.PlatformGroupIDs) != 0 {
		t.Fatalf("ready empty catalog did not send explicit empty replacement: %+v", input)
	}
}
