package app

import (
	"context"
	"errors"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
	apikeysview "flow-router/internal/views/apikeys"
)

// apiKeyPageState 是 App 持有的 B4 状态。明文只存在于此处的 plaintext，且
// 关闭、路由离开、登出或会话失效都会清零；Loadered 元数据与草稿分开登记。
type apiKeyPageState struct {
	keys        Loaded[[]apikey.Key]
	groups      Loaded[[]catalog.Group]
	view        apikeysview.State
	plaintext   string
	routeSeq    uint64
	dialogSeq   uint64
	mutationSeq uint64
	busy        apikeysview.MutationKind
	busyKeyID   string
	dirty       bool
}

func (p *apiKeyPageState) resetPage() { *p = apiKeyPageState{} }

func (a *App) enterAPIKeys() {
	if a.apiKeyPage.keys.Status() == StatusIdle || (a.apiKeyPage.dirty && a.apiKeyPage.keys.Status() != StatusLoading) {
		a.apiKeyPage.dirty = false
		a.loadAPIKeys()
	}
	if a.apiKeyPage.groups.Status() == StatusIdle {
		a.loadAPIKeyGroups()
	}
}

func (a *App) refreshAPIKeys() {
	if a.phase != PhaseAuthenticated || a.apiKeyPage.busy != apikeysview.MutationNone {
		return
	}
	a.loadAPIKeys()
	a.loadAPIKeyGroups()
}

func (a *App) loadAPIKeys() {
	st := &a.apiKeyPage.keys
	if a.phase != PhaseAuthenticated || st.Status() == StatusLoading {
		return
	}
	gen, snapshot := beginLoad(a, st)
	a.async(func() {
		var keys []apikey.Key
		err := a.callBound(context.Background(), snapshot, func(ctx context.Context) error {
			var callErr error
			keys, callErr = a.gateway.List(ctx)
			return callErr
		})
		slot := slotOf[[]apikey.Key]{app: a, st: st}
		a.publish(func() {
			if slot.apply(loadResult[[]apikey.Key]{epoch: snapshot.epoch, gen: gen, data: keys, err: err}) {
				a.apiKeysLoaded()
			}
		})
	})
}

func (a *App) apiKeysLoaded() {
	p := &a.apiKeyPage
	if !p.dirty || a.activeRoute != RouteAPIKeys || p.keys.Status() == StatusLoading {
		return
	}
	p.dirty = false
	a.loadAPIKeys()
}

func (a *App) refreshAPIKeysAfterMutation() {
	p := &a.apiKeyPage
	p.dirty = true
	if a.activeRoute != RouteAPIKeys || p.keys.Status() == StatusLoading {
		return
	}
	p.dirty = false
	a.loadAPIKeys()
}

func (a *App) loadAPIKeyGroups() {
	st := &a.apiKeyPage.groups
	if a.phase != PhaseAuthenticated || st.Status() == StatusLoading {
		return
	}
	gen, snapshot := beginLoad(a, st)
	if a.apiKeyPage.view.Create.Open {
		a.apiKeyPage.view.Create.Draft.GroupsReady = false
	}
	if a.apiKeyPage.view.Edit.Open {
		a.apiKeyPage.view.Edit.Draft.GroupsReady = false
	}
	a.async(func() {
		var groups []catalog.Group
		err := a.callBound(context.Background(), snapshot, func(ctx context.Context) error {
			models, callErr := a.gateway.Models(ctx)
			if callErr != nil {
				return callErr
			}
			groups = catalog.FlattenGroups(models)
			return nil
		})
		slot := slotOf[[]catalog.Group]{app: a, st: st}
		a.publish(func() {
			if slot.apply(loadResult[[]catalog.Group]{epoch: snapshot.epoch, gen: gen, data: groups, err: err}) {
				a.apiKeyGroupsLoaded()
			}
		})
	})
}

func (a *App) apiKeyGroupsLoaded() {
	ready := a.apiKeyPage.groups.Status() == StatusReady
	if a.apiKeyPage.view.Create.Open {
		a.apiKeyPage.view.Create.Draft.GroupsReady = ready
	}
	if a.apiKeyPage.view.Edit.Open {
		a.apiKeyPage.view.Edit.Draft.GroupsReady = ready
	}
}

func (a *App) apiKeyModel() apikeysview.Model {
	keys := &a.apiKeyPage.keys
	groups := &a.apiKeyPage.groups
	return apikeysview.Model{
		Keys:         keys.Data(),
		Groups:       groups.Data(),
		KeyLoading:   keys.Status() == StatusLoading,
		KeyReady:     keys.Status() == StatusReady,
		KeyHasData:   keys.HasData(),
		KeyErr:       keys.Err(),
		GroupLoading: groups.Status() == StatusLoading,
		GroupReady:   groups.Status() == StatusReady,
		GroupHasData: groups.HasData(),
		GroupErr:     groups.Err(),
		Busy:         a.apiKeyPage.busy,
		BusyKeyID:    a.apiKeyPage.busyKeyID,
	}
}

func (a *App) apiKeyActions() apikeysview.Actions {
	return apikeysview.Actions{
		Refresh:            a.refreshAPIKeys,
		RetryKeys:          a.loadAPIKeys,
		RetryGroups:        a.loadAPIKeyGroups,
		OpenCreate:         a.openCreateAPIKey,
		CloseCreate:        a.closeCreateAPIKey,
		SubmitCreate:       a.submitCreateAPIKey,
		OpenEdit:           a.openEditAPIKey,
		CloseEdit:          a.closeEditAPIKey,
		SubmitEdit:         a.submitEditAPIKey,
		AskRevoke:          a.askRevokeAPIKey,
		AskDelete:          a.askDeleteAPIKey,
		ConfirmAction:      a.confirmAPIKeyAction,
		CancelConfirm:      a.cancelAPIKeyConfirm,
		ConfirmClearGroups: a.confirmClearAPIKeyGroups,
		CancelClearGroups:  a.cancelClearAPIKeyGroups,
		Sync:               a.syncAPIKeyToAgent,
		OpenExamples:       a.openAPIKeyExamples,
		CloseExamples:      a.closeAPIKeyExamples,
		CopyText:           a.copyAPIKeyText,
		CopySecret:         a.copyAPIKeySecret,
		CloseSecret:        a.closeAPIKeySecret,
	}
}

func (a *App) openCreateAPIKey() {
	if a.phase != PhaseAuthenticated || a.apiKeyPage.busy != apikeysview.MutationNone {
		return
	}
	a.closeAPIKeySecret()
	a.apiKeyPage.dialogSeq++
	a.apiKeyPage.view.Create = apikeysview.CreateForm(a.apiKeyPage.groups.Status() == StatusReady)
	a.apiKeyPage.view.Edit = apikeysview.FormState{}
	if a.apiKeyPage.groups.Status() == StatusIdle || a.apiKeyPage.groups.Status() == StatusError {
		a.loadAPIKeyGroups()
	}
}

func (a *App) closeCreateAPIKey() {
	if a.apiKeyPage.busy != apikeysview.MutationNone {
		return
	}
	a.apiKeyPage.dialogSeq++
	a.apiKeyPage.view.Create = apikeysview.FormState{}
}

func (a *App) submitCreateAPIKey() {
	p := &a.apiKeyPage
	st := &p.view.Create
	if a.phase != PhaseAuthenticated || !st.Open || p.busy != apikeysview.MutationNone {
		return
	}
	st.Touched = true
	validation := apikey.ValidateDraft(st.Draft, true, a.now())
	if !validation.OK() {
		return
	}
	if p.groups.Status() != StatusReady || !validCatalogGroups(st.Draft.GroupIDs, p.groups.Data()) {
		st.ServerError = "授权分组已变化，请重新选择有效分组"
		return
	}
	input := apikey.CreateInputOf(st.Draft)
	epoch, routeSeq, dialogSeq, mutationSeq := a.beginAPIKeyMutation(apikeysview.MutationCreate, "")
	st.ServerError = ""
	a.async(func() {
		var created apikey.Key
		var plaintext string
		err := a.callBound(context.Background(), sessionSnapshot{epoch: epoch}, func(ctx context.Context) error {
			var callErr error
			created, plaintext, callErr = a.gateway.Create(ctx, input)
			return callErr
		})
		if err == nil && plaintext == "" {
			err = errors.New("网关未返回密钥明文")
		}
		if err == nil {
			a.saveKeySecret(epoch, created.KeyID, plaintext)
		}
		a.publishIf(epoch, func() {
			if !a.finishAPIKeyMutation(mutationSeq) {
				return
			}
			if err != nil {
				if routeSeq == p.routeSeq && a.activeRoute == RouteAPIKeys && dialogSeq == p.dialogSeq && st.Open {
					st.ServerError = ports.ErrorMessage(err)
				}
				return
			}
			if routeSeq == p.routeSeq && a.activeRoute == RouteAPIKeys && dialogSeq == p.dialogSeq && st.Open {
				p.plaintext = plaintext
				p.view.SecretOpen = true
				p.view.Create = apikeysview.FormState{}
			}
			a.refreshAPIKeysAfterMutation()
		})
	})
}

func (a *App) openEditAPIKey(keyID string) {
	if a.phase != PhaseAuthenticated || a.apiKeyPage.busy != apikeysview.MutationNone {
		return
	}
	key, ok := a.findAPIKey(keyID)
	if !ok || key.Status != apikey.StatusActive {
		return
	}
	a.closeAPIKeySecret()
	a.apiKeyPage.dialogSeq++
	a.apiKeyPage.view.Create = apikeysview.FormState{}
	a.apiKeyPage.view.Edit = apikeysview.EditForm(key, a.apiKeyPage.groups.Status() == StatusReady, a.now().Location())
	a.apiKeyPage.view.ClearGroupsOpen = false
	if a.apiKeyPage.groups.Status() == StatusIdle || a.apiKeyPage.groups.Status() == StatusError {
		a.loadAPIKeyGroups()
	}
}

func (a *App) closeEditAPIKey() {
	if a.apiKeyPage.busy != apikeysview.MutationNone {
		return
	}
	a.apiKeyPage.dialogSeq++
	a.apiKeyPage.view.Edit = apikeysview.FormState{}
	a.apiKeyPage.view.ClearGroupsOpen = false
}

func (a *App) submitEditAPIKey() { a.submitEditAPIKeyConfirmed(false) }

func (a *App) confirmClearAPIKeyGroups() {
	if a.apiKeyPage.busy != apikeysview.MutationNone {
		return
	}
	a.apiKeyPage.view.ClearGroupsOpen = false
	a.submitEditAPIKeyConfirmed(true)
}

func (a *App) cancelClearAPIKeyGroups() {
	if a.apiKeyPage.busy == apikeysview.MutationNone {
		a.apiKeyPage.view.ClearGroupsOpen = false
	}
}

func (a *App) submitEditAPIKeyConfirmed(confirmed bool) {
	p := &a.apiKeyPage
	st := &p.view.Edit
	if a.phase != PhaseAuthenticated || !st.Open || p.busy != apikeysview.MutationNone {
		return
	}
	st.Touched = true
	if !apikey.ValidateDraft(st.Draft, false, a.now()).OK() {
		return
	}
	if st.Draft.GroupsTouched && (!st.Draft.GroupsReady || p.groups.Status() != StatusReady) {
		st.ServerError = "授权目录正在刷新或加载失败；请刷新或重试成功后再保存，已修改授权不会丢弃"
		return
	}
	if apikey.NeedsClearGroupConfirmation(st.Draft) && !confirmed {
		p.view.ClearGroupsOpen = true
		return
	}
	input := apikey.UpdateInputOf(st.Draft)
	if input.PlatformGroupIDs != nil && len(*input.PlatformGroupIDs) > 0 && !validCatalogGroups(*input.PlatformGroupIDs, p.groups.Data()) {
		st.ServerError = "授权分组已变化；请先移除所有目录外项，再选择当前有效分组"
		return
	}
	if input.Name == nil && input.Description == nil && input.CreditLimit == nil && input.ExpireAt == nil && input.PlatformGroupIDs == nil {
		p.view.Notice = "没有需要保存的修改"
		return
	}
	keyID := st.Draft.Original.KeyID
	epoch, routeSeq, dialogSeq, mutationSeq := a.beginAPIKeyMutation(apikeysview.MutationUpdate, keyID)
	st.ServerError = ""
	a.async(func() {
		err := a.callBound(context.Background(), sessionSnapshot{epoch: epoch}, func(ctx context.Context) error {
			return a.gateway.Update(ctx, keyID, input)
		})
		a.publishIf(epoch, func() {
			if !a.finishAPIKeyMutation(mutationSeq) {
				return
			}
			if err != nil {
				if routeSeq == p.routeSeq && a.activeRoute == RouteAPIKeys && dialogSeq == p.dialogSeq && st.Open {
					st.ServerError = ports.ErrorMessage(err)
				}
				return
			}
			if routeSeq == p.routeSeq && a.activeRoute == RouteAPIKeys && dialogSeq == p.dialogSeq && st.Open {
				p.view.Edit = apikeysview.FormState{}
				p.view.Notice = "密钥已更新"
			}
			a.refreshAPIKeysAfterMutation()
		})
	})
}

func (a *App) askRevokeAPIKey(keyID string) { a.askAPIKeyAction(keyID, apikeysview.ConfirmRevoke) }
func (a *App) askDeleteAPIKey(keyID string) { a.askAPIKeyAction(keyID, apikeysview.ConfirmDelete) }

func (a *App) askAPIKeyAction(keyID string, kind apikeysview.MutationKind) {
	if a.phase != PhaseAuthenticated || a.apiKeyPage.busy != apikeysview.MutationNone || a.apiKeyPage.keys.Status() == StatusLoading {
		return
	}
	key, ok := a.findAPIKey(keyID)
	if !ok || (kind == apikeysview.ConfirmRevoke && key.Status != apikey.StatusActive) {
		return
	}
	a.closeAPIKeySecret()
	a.apiKeyPage.dialogSeq++
	a.apiKeyPage.view.Confirm = apikeysview.ConfirmState{Open: true, Kind: kind, KeyID: keyID, Name: key.Name}
}

func (a *App) confirmAPIKeyAction() {
	p := &a.apiKeyPage
	confirm := &p.view.Confirm
	if a.phase != PhaseAuthenticated || p.busy != apikeysview.MutationNone {
		return
	}
	kind, keyID := confirm.Kind, confirm.KeyID
	if !confirm.Open || keyID == "" || (kind != apikeysview.ConfirmRevoke && kind != apikeysview.ConfirmDelete) {
		return
	}
	confirm.Err = nil
	epoch, routeSeq, dialogSeq, mutationSeq := a.beginAPIKeyMutation(kind, keyID)
	a.async(func() {
		var err error
		err = a.callBound(context.Background(), sessionSnapshot{epoch: epoch}, func(ctx context.Context) error {
			if kind == apikeysview.ConfirmRevoke {
				return a.gateway.Revoke(ctx, keyID)
			}
			return a.gateway.Delete(ctx, keyID)
		})
		if err == nil {
			a.deleteKeySecret(epoch, keyID)
		}
		a.publishIf(epoch, func() {
			if !a.finishAPIKeyMutation(mutationSeq) {
				return
			}
			if err != nil {
				if routeSeq == p.routeSeq && a.activeRoute == RouteAPIKeys && dialogSeq == p.dialogSeq && confirm.Open && confirm.Kind == kind && confirm.KeyID == keyID {
					confirm.Err = err
				}
				return
			}
			if routeSeq == p.routeSeq && a.activeRoute == RouteAPIKeys && dialogSeq == p.dialogSeq && confirm.Open && confirm.Kind == kind && confirm.KeyID == keyID {
				p.view.Confirm = apikeysview.ConfirmState{}
				if kind == apikeysview.ConfirmRevoke {
					p.view.Notice = "密钥已撤销"
				} else {
					p.view.Notice = "密钥已删除"
				}
			}
			a.refreshAPIKeysAfterMutation()
		})
	})
}

func (a *App) cancelAPIKeyConfirm() {
	if a.apiKeyPage.busy == apikeysview.MutationNone {
		a.apiKeyPage.view.Confirm = apikeysview.ConfirmState{}
	}
}

func (a *App) beginAPIKeyMutation(kind apikeysview.MutationKind, keyID string) (epoch, routeSeq, dialogSeq, mutationSeq uint64) {
	p := &a.apiKeyPage
	p.busy = kind
	p.busyKeyID = keyID
	p.mutationSeq++
	return a.currentEpoch(), p.routeSeq, p.dialogSeq, p.mutationSeq
}

func (a *App) finishAPIKeyMutation(seq uint64) bool {
	if seq != a.apiKeyPage.mutationSeq {
		return false
	}
	a.apiKeyPage.busy = apikeysview.MutationNone
	a.apiKeyPage.busyKeyID = ""
	return true
}

func (a *App) findAPIKey(keyID string) (apikey.Key, bool) {
	for _, key := range a.apiKeyPage.keys.Data() {
		if key.KeyID == keyID {
			return key, true
		}
	}
	return apikey.Key{}, false
}

func validCatalogGroups(ids []string, groups []catalog.Group) bool {
	if len(ids) == 0 {
		return false
	}
	known := make(map[string]bool, len(groups))
	for _, group := range groups {
		known[group.PlatformGroupID] = true
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || !known[id] || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (a *App) openAPIKeyExamples(keyID string) {
	if a.phase != PhaseAuthenticated || a.apiKeyPage.busy != apikeysview.MutationNone {
		return
	}
	if _, ok := a.findAPIKey(keyID); !ok {
		return
	}
	a.closeAPIKeySecret()
	a.apiKeyPage.view.Examples = apikeysview.ExamplesState{Open: true, KeyID: keyID, APIBase: a.apiBase, Protocol: apikeysview.ExampleOpenAI, Language: "curl"}
}

func (a *App) closeAPIKeyExamples() { a.apiKeyPage.view.Examples = apikeysview.ExamplesState{} }

func (a *App) syncAPIKeyToAgent(keyID string) {
	key, ok := a.findAPIKey(keyID)
	if !ok || apikey.ResolveStatus(key, a.now()) != apikey.DisplayActive || a.apiKeyPage.busy != apikeysview.MutationNone {
		return
	}
	a.agentSyncKeyID = keyID
	a.navigate(RouteAgentSync)
}

func (a *App) copyAPIKeySecret() {
	secret := a.apiKeyPage.plaintext
	if secret == "" || a.system == nil {
		return
	}
	epoch, routeSeq, dialogSeq := a.currentEpoch(), a.apiKeyPage.routeSeq, a.apiKeyPage.dialogSeq
	a.async(func() {
		err := a.system.WriteClipboard(secret)
		a.publishIf(epoch, func() {
			if routeSeq != a.apiKeyPage.routeSeq || dialogSeq != a.apiKeyPage.dialogSeq || !a.apiKeyPage.view.SecretOpen || a.apiKeyPage.plaintext != secret {
				return
			}
			if err != nil {
				a.apiKeyPage.view.Notice = "复制失败，请手动选择明文复制"
			} else {
				a.apiKeyPage.view.Notice = "已复制到剪贴板"
			}
		})
	})
}

func (a *App) copyAPIKeyText(text string) {
	if text == "" || a.system == nil {
		return
	}
	epoch, routeSeq := a.currentEpoch(), a.apiKeyPage.routeSeq
	a.async(func() {
		err := a.system.WriteClipboard(text)
		a.publishIf(epoch, func() {
			if routeSeq != a.apiKeyPage.routeSeq || a.activeRoute != RouteAPIKeys || !a.apiKeyPage.view.Examples.Open {
				return
			}
			if err != nil {
				a.apiKeyPage.view.Examples.Notice = "复制失败，请手动选择代码"
			} else {
				a.apiKeyPage.view.Examples.Notice = "示例已复制"
			}
		})
	})
}

func (a *App) closeAPIKeySecret() {
	a.apiKeyPage.plaintext = ""
	a.apiKeyPage.view.SecretOpen = false
	a.apiKeyPage.view.Notice = ""
}

// leaveAPIKeys 在路由离开时清掉一次性明文和对话框；后台写操作可继续完成，
// 其回调绝不在新路由展示明文或旧错误，仅在当前页刷新元数据，否则标脏。
func (a *App) leaveAPIKeys() {
	p := &a.apiKeyPage
	p.plaintext = ""
	p.routeSeq++
	p.dialogSeq++
	p.view.Create = apikeysview.FormState{}
	p.view.Edit = apikeysview.FormState{}
	p.view.Confirm = apikeysview.ConfirmState{}
	p.view.ClearGroupsOpen = false
	p.view.Examples = apikeysview.ExamplesState{}
	p.view.SecretOpen = false
	p.view.Notice = ""
}
