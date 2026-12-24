package app

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"time"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
	"flow-router/internal/views/agentsync"
)

const (
	agentSyncHistoryLimit         = 20
	agentSyncMissingSecretHint    = "该密钥明文不在本机，无法同步到 Agent"
	agentSyncUnreadableSecretHint = "无法读取本机密文，无法同步到 Agent；请检查本机密钥保险库后重试"
	agentSyncCheckingSecretHint   = "正在校验本机密文…"
)

const agentSyncNoEmptyHint = "未选择模型：不会创建空配置；已有配置可显式预览清空托管项。"

// agentSyncData 一次加载同时取得密钥元数据与 JWT 模型目录；任一失败都不
// 发布部分数据，避免拿旧授权与新目录交叉计算。
type agentSyncData struct {
	keys   []apikey.Key
	models []catalog.Model
}

type agentSyncTarget struct {
	inspect      Loaded[ports.AgentTargetStatus]
	request      ports.AgentSyncRequest // APIKey 恒空
	preview      *ports.AgentPreview
	err, skipped string
	result       *ports.AgentSyncResult
}

type agentSyncPageState struct {
	data                      Loaded[agentSyncData]
	view                      agentsync.State
	targets                   map[int]*agentSyncTarget
	agentsInit                bool
	routeSeq, opSeq, applySeq uint64
	history                   []agentsync.Record
	busy                      agentsync.Busy
	applying, saving          bool
	opErr, notice             string

	secretAvail, secretInFlight map[string]bool
	secretProbeSeq              map[string]uint64
	secretProbeNext             uint64
}

func (p *agentSyncPageState) agentSyncTarget(agent int) *agentSyncTarget {
	if p.targets == nil {
		p.targets = make(map[int]*agentSyncTarget)
	}
	t := p.targets[agent]
	if t == nil {
		t = &agentSyncTarget{}
		p.targets[agent] = t
	}
	return t
}

func (p *agentSyncPageState) resetPage() { *p = agentSyncPageState{} }

func (a *App) enterAgentSync() {
	p := &a.agentSyncPage
	if !p.agentsInit {
		p.agentsInit = true
		if len(p.view.Agents) == 0 {
			p.view.Agents = []int{0}
		}
	}
	handoff := a.agentSyncKeyID
	if handoff != "" {
		// B4 交接只消费一次；普通回页不得恢复旧指定密钥。
		a.agentSyncKeyID, p.view.KeyID = "", handoff
		// Apply/补录保存在途时预览已由离页清理；不推进 opSeq，也不取消已开始的写。
		if !p.applying && !p.saving {
			a.invalidateAgentSyncSelection()
		}
	}
	if !p.applying || handoff != "" {
		a.loadAgentSyncData()
	}
	a.probeAgentSyncSecret(p.view.KeyID, false)
	if !pBusy(p) && !p.applying && a.needsAgentSyncInspect() {
		a.inspectAgentTargets()
	}
}

func (a *App) refreshAgentSync() {
	if a.phase != PhaseAuthenticated || a.activeRoute != RouteAgentSync || pBusy(&a.agentSyncPage) || a.agentSyncPage.applying {
		return
	}
	p := &a.agentSyncPage
	a.invalidateAgentSyncSelection()
	for _, t := range p.targets {
		t.inspect = Loaded[ports.AgentTargetStatus]{}
	}
	a.loadAgentSyncData()
	a.inspectAgentTargets()
	a.probeAgentSyncSecret(p.view.KeyID, true)
}

func (a *App) loadAgentSyncData() {
	p := &a.agentSyncPage
	if a.phase != PhaseAuthenticated || p.data.Status() == StatusLoading {
		return
	}
	gen, snapshot := beginLoad(a, &p.data)
	a.async(func() {
		var data agentSyncData
		err := a.callBound(context.Background(), snapshot, func(ctx context.Context) error {
			var err error
			data.keys, err = a.gateway.List(ctx)
			if err == nil {
				data.models, err = a.gateway.Models(ctx)
			}
			return err
		})
		if err != nil {
			data = agentSyncData{} // 首次失败不发布半份密钥/目录数据。
		}
		slot := slotOf[agentSyncData]{app: a, st: &p.data}
		a.publish(func() {
			if slot.apply(loadResult[agentSyncData]{epoch: snapshot.epoch, gen: gen, data: data, err: err}) && err == nil {
				a.reconcileAgentSyncSelection()
				a.probeAgentSyncSecret(p.view.KeyID, false)
			}
		})
	})
}

func (a *App) reconcileAgentSyncSelection() {
	p := &a.agentSyncPage
	pruneAgentSyncTargets(p)
	data := p.data.Data()
	if p.view.KeyID != "" {
		if _, ok := apikey.SelectActive(data.keys, p.view.KeyID, a.now()); !ok {
			p.view.KeyID, p.notice = "", "预选或当前密钥无效、已过期或已撤销，请重新选择。"
		}
	}
	allowed := agentSyncModels(data, p.view.KeyID, a.now())
	p.view.ModelIDs = slices.DeleteFunc(slices.Clone(p.view.ModelIDs), func(id string) bool {
		return !slices.ContainsFunc(allowed, func(m catalog.Model) bool { return m.ModelKey == id })
	})
}

func pruneAgentSyncTargets(p *agentSyncPageState) {
	out := slices.DeleteFunc(slices.Clone(p.view.Agents), func(agent int) bool {
		_, ok := agentKindForIndex(agent)
		return !ok
	})
	slices.Sort(out)
	p.view.Agents = slices.Compact(out)
	for id := range p.targets {
		if !slices.Contains(p.view.Agents, id) {
			delete(p.targets, id)
		}
	}
	for id := range p.view.Overwrite {
		if !slices.Contains(p.view.Agents, id) {
			delete(p.view.Overwrite, id)
		}
	}
}

func (a *App) selectAgentSyncKey(keyID string) {
	if a.phase != PhaseAuthenticated || a.activeRoute != RouteAgentSync || pBusy(&a.agentSyncPage) || a.agentSyncPage.data.Status() != StatusReady {
		return
	}
	if _, ok := apikey.SelectActive(a.agentSyncPage.data.Data().keys, keyID, a.now()); !ok {
		return
	}
	a.agentSyncPage.view.KeyID = keyID
	a.reconcileAgentSyncSelection()
	a.invalidateAgentSyncSelection()
	a.probeAgentSyncSecret(keyID, true)
}

func (a *App) toggleAgentSyncModel(modelID string, selected bool) {
	p := &a.agentSyncPage
	if a.phase != PhaseAuthenticated || a.activeRoute != RouteAgentSync || pBusy(p) || p.data.Status() != StatusReady {
		return
	}
	models := agentSyncModels(p.data.Data(), p.view.KeyID, a.now())
	if !slices.ContainsFunc(models, func(m catalog.Model) bool { return m.ModelKey == modelID }) {
		return
	}
	if selected && !slices.Contains(p.view.ModelIDs, modelID) {
		p.view.ModelIDs = append(p.view.ModelIDs, modelID)
	} else if !selected {
		p.view.ModelIDs = slices.DeleteFunc(slices.Clone(p.view.ModelIDs), func(id string) bool { return id == modelID })
	}
	a.invalidateAgentSyncSelection()
}

func (a *App) setAllAgentSyncModels(selected bool) {
	p := &a.agentSyncPage
	if a.phase != PhaseAuthenticated || a.activeRoute != RouteAgentSync || pBusy(p) || p.data.Status() != StatusReady {
		return
	}
	models := agentSyncModels(p.data.Data(), p.view.KeyID, a.now())
	if len(models) == 0 {
		return
	}
	p.view.ModelIDs = nil
	if selected {
		p.view.ModelIDs = make([]string, 0, len(models))
		for _, m := range models {
			p.view.ModelIDs = append(p.view.ModelIDs, m.ModelKey)
		}
	}
	a.invalidateAgentSyncSelection()
}

func (a *App) toggleAgentSyncAgent(agent int, selected bool) {
	p := &a.agentSyncPage
	if a.phase != PhaseAuthenticated || a.activeRoute != RouteAgentSync || pBusy(p) || p.applying {
		return
	}
	if _, ok := agentKindForIndex(agent); !ok || slices.Contains(p.view.Agents, agent) == selected {
		return
	}
	if selected {
		p.view.Agents = append(p.view.Agents, agent)
	} else {
		p.view.Agents = slices.DeleteFunc(slices.Clone(p.view.Agents), func(v int) bool { return v == agent })
	}
	pruneAgentSyncTargets(p)
	a.invalidateAgentSyncSelection()
	a.inspectAgentTargets()
}

func agentKindForIndex(agent int) (ports.AgentKind, bool) {
	if agent < 0 || agent >= len(ports.AgentOrder) {
		return "", false
	}
	return ports.AgentOrder[agent], true
}

type agentPlanOutcome struct {
	agent   int
	preview ports.AgentPreview
	err     error
}

func (a *App) hasPlannableAgentSyncTarget(modelCount int) bool {
	p := &a.agentSyncPage
	for _, agent := range p.view.Agents {
		if agentSyncTargetPlannable(p.targets[agent], modelCount) {
			return true
		}
	}
	return false
}

func (a *App) planAgentSync() {
	p := &a.agentSyncPage
	sel, selHint, selOK := a.buildAgentSyncSelection(false)
	if !selOK {
		p.opErr = selHint
		return
	}
	reqs, reqHint, reqOK := a.buildAgentSyncRequests(sel)
	if !reqOK {
		p.opErr = reqHint
		return
	}
	if a.phase != PhaseAuthenticated || a.activeRoute != RouteAgentSync || pBusy(p) || p.applying || a.agentTarget == nil {
		return
	}
	if !a.hasPlannableAgentSyncTarget(len(sel.models)) {
		a.invalidateAgentSyncSelection()
		p.opErr = agentSyncNoEmptyHint
		return
	}
	agents := make([]int, 0, len(p.view.Agents))
	for _, agent := range p.view.Agents {
		t := p.agentSyncTarget(agent)
		t.request, t.preview, t.result, t.err, t.skipped = reqs[agent], nil, nil, "", ""
		if agentSyncTargetPlannable(t, len(sel.models)) {
			agents = append(agents, agent)
		} else {
			t.err = agentSyncNoEmptyHint
		}
	}
	clear(p.view.Overwrite)
	p.view.ConfirmOpen, p.view.PreviewOpen, p.opErr, p.notice = false, false, "", ""
	routeSeq, vault, target, keyID := p.routeSeq, a.keyVault, a.agentTarget, sel.keyID
	a.runAgentSyncIO(agentsync.BusyPlanning, func(ctx context.Context) (any, error) {
		secret, err := readAgentSyncSecret(ctx, vault, keyID)
		if err != nil {
			return nil, err
		}
		out := make([]agentPlanOutcome, 0, len(agents))
		for _, agent := range agents {
			req := reqs[agent]
			req.APIKey = secret
			preview, err := target.Plan(ctx, req)
			out = append(out, agentPlanOutcome{agent: agent, preview: preview, err: err})
		}
		return out, nil
	}, func(value any, err error) {
		if routeSeq != p.routeSeq || a.activeRoute != RouteAgentSync {
			return
		}
		if err != nil {
			if msg, isSecret := agentSyncSecretError(err); isSecret {
				p.opErr = msg
				a.cacheAgentSyncSecret(keyID, false)
			} else {
				p.opErr = "预览失败，未写入：" + ports.ErrorMessage(err)
			}
			return
		}
		outcomes, _ := value.([]agentPlanOutcome)
		for _, oc := range outcomes {
			t := p.targets[oc.agent]
			if t == nil {
				continue
			}
			t.result = nil
			switch {
			case errors.Is(oc.err, ports.ErrAgentConfigChanged):
				t.preview, t.err = nil, "配置或选择已变化，请重新生成预览。"
			case oc.err != nil:
				t.preview, t.err = nil, "预览失败，未写入："+ports.ErrorMessage(oc.err)
			case oc.preview.Path == "" || oc.preview.Revision == "":
				t.preview, t.err = nil, "预览为空或无效，未写入。"
			default:
				preview := oc.preview
				t.preview, t.err = &preview, ""
			}
		}
		a.cacheAgentSyncSecret(keyID, true)
		plannedAny, allEmpty, anyErr := false, true, false
		for _, agent := range p.view.Agents {
			t := p.targets[agent]
			if t == nil {
				continue
			}
			if t.err != "" {
				anyErr = true
			} else if t.preview != nil {
				plannedAny = true
				if !agentsync.PreviewEmpty(t.preview) {
					allEmpty = false
				}
			}
		}
		if plannedAny && allEmpty && !anyErr {
			p.notice = "预览没有差异，无需写入。"
		}
		p.view.PreviewOpen = a.activeRoute == RouteAgentSync && hasAgentSyncPreviewFiles(p) && !allEmpty
	})
}

func hasAgentSyncPreviewFiles(p *agentSyncPageState) bool {
	return slices.ContainsFunc(p.view.Agents, func(agent int) bool {
		t := p.targets[agent]
		return t != nil && t.preview != nil && len(t.preview.Files) > 0
	})
}

func (a *App) showAgentSyncPreview() {
	p := &a.agentSyncPage
	if a.phase == PhaseAuthenticated && a.activeRoute == RouteAgentSync && !pBusy(p) && hasAgentSyncPreviewFiles(p) {
		p.view.PreviewOpen = true
	}
}

func (a *App) closeAgentSyncPreview() {
	if !a.agentSyncPage.applying {
		a.agentSyncPage.view.PreviewOpen = false
	}
}

func (a *App) setAgentSyncOverwrite(agent int, allowed bool) {
	p := &a.agentSyncPage
	if pBusy(p) {
		return
	}
	t := p.targets[agent]
	if t == nil || t.preview == nil || len(t.preview.Conflicts) == 0 {
		return
	}
	if p.view.Overwrite == nil {
		p.view.Overwrite = make(map[int]bool)
	}
	p.view.Overwrite[agent] = allowed
}

func (a *App) askAgentSyncApply() {
	if a.agentSyncCanApply() {
		a.agentSyncPage.view.ConfirmOpen = true
	}
}

func (a *App) cancelAgentSyncApply() {
	if !a.agentSyncPage.applying {
		a.agentSyncPage.view.ConfirmOpen = false
	}
}

func agentSyncRequestsMatch(p *agentSyncPageState, reqs map[int]ports.AgentSyncRequest) bool {
	for _, agent := range p.view.Agents {
		if t := p.targets[agent]; t != nil && t.preview != nil && !reflect.DeepEqual(t.request, reqs[agent]) {
			return false
		}
	}
	return true
}

func (a *App) agentSyncCanApply() bool {
	p := &a.agentSyncPage
	if a.phase != PhaseAuthenticated || a.activeRoute != RouteAgentSync || pBusy(p) || p.applying || a.agentTarget == nil {
		return false
	}
	sel, _, selOK := a.buildAgentSyncSelection(true)
	if !selOK {
		return false
	}
	reqs, _, reqOK := a.buildAgentSyncRequests(sel)
	if !reqOK || !agentSyncRequestsMatch(p, reqs) {
		return false
	}
	writable := 0
	for _, agent := range p.view.Agents {
		t := p.targets[agent]
		if t == nil || t.preview == nil || agentsync.PreviewEmpty(t.preview) || (len(t.preview.Conflicts) > 0 && !p.view.Overwrite[agent]) {
			continue
		}
		writable++
	}
	return writable > 0
}

func clearAgentSyncPreviews(p *agentSyncPageState) {
	for _, t := range p.targets {
		if t != nil {
			t.request, t.preview, t.result, t.err, t.skipped = ports.AgentSyncRequest{}, nil, nil, "", ""
		}
	}
	clear(p.view.Overwrite)
	p.view.ConfirmOpen, p.view.PreviewOpen = false, false
}

// invalidateAgentSyncSelection 只使“选择产生的预览/结果”失效：密钥或模型
// 勾选变化不触碰目标 Inspect 缓存，逐目标 Inspect 由各目标独立保留。
func (a *App) invalidateAgentSyncSelection() {
	p := &a.agentSyncPage
	a.stopAgentSyncIO()
	p.opSeq++
	clearAgentSyncPreviews(p)
	p.busy, p.opErr, p.notice = agentsync.BusyNone, "", ""
}

func (a *App) leaveAgentSync() {
	p := &a.agentSyncPage
	p.routeSeq++
	// 回页必须重新读取目录与目标存在状态；推进 gen 使离页前启用的旧加载失效。
	p.data.gen++
	clearAgentSyncPreviews(p)
	p.data.status, p.opErr, p.notice = StatusIdle, "", ""
	if !p.applying && !p.saving {
		a.invalidateAgentSyncSelection()
	}
	// 离页即全部目标失效，与 Apply/Save 取消解耦：即使写在途也重置目标缓存。
	for _, t := range p.targets {
		t.inspect = Loaded[ports.AgentTargetStatus]{}
	}
}

func (a *App) agentSyncModel() agentsync.Model {
	p := &a.agentSyncPage
	data := p.data.Data()
	model := agentsync.Model{DataLoading: p.data.Status() == StatusLoading, DataReady: p.data.Status() == StatusReady, DataErr: p.data.Err(), Busy: p.busy,
		Applying: p.applying, OperationErr: p.opErr, Notice: p.notice, History: slices.Clone(p.history), Targets: make([]agentsync.Target, 0, len(p.view.Agents))}
	for _, agent := range p.view.Agents {
		kind, _ := agentKindForIndex(agent)
		tg := agentsync.Target{Agent: agent, Kind: string(kind), OverwriteAllowed: p.view.Overwrite[agent]}
		if t := p.targets[agent]; t != nil {
			tg.InspectLoading, tg.InspectErr, tg.Preview, tg.Err, tg.Skipped, tg.Result = t.inspect.Status() == StatusLoading, t.inspect.Err(), t.preview, t.err, t.skipped, t.result
			if t.inspect.Status() == StatusReady {
				tg.Known, tg.Path, tg.Exists = true, t.inspect.data.Path, t.inspect.data.Exists
			}
			if tg.Path == "" && t.preview != nil {
				tg.Path = t.preview.Path
			}
		}
		model.Targets = append(model.Targets, tg)
	}
	model.Keys = slices.DeleteFunc(slices.Clone(data.keys), func(key apikey.Key) bool {
		return apikey.ResolveStatus(key, a.now()) != apikey.DisplayActive
	})
	model.Models = agentSyncModels(data, p.view.KeyID, a.now())
	if key, ok := apikey.SelectActive(data.keys, p.view.KeyID, a.now()); ok {
		model.Key = &key
		if avail, known := p.secretAvail[key.KeyID]; a.keyVault != nil && known && !avail {
			model.SecretMissing = true
		}
	} else if p.view.KeyID != "" {
		model.KeyInvalid = "预选或当前密钥无效、已过期或已撤销，请重新选择。"
	}
	sel, selHint, selOK := a.buildAgentSyncSelection(true)
	_, reqHint, reqOK := a.buildAgentSyncRequests(sel)
	hint, valid := selHint, selOK && reqOK
	if selOK {
		hint = reqHint
	}
	if valid && len(sel.models) == 0 && !a.hasPlannableAgentSyncTarget(len(sel.models)) {
		hint, valid = agentSyncNoEmptyHint, false
	}
	model.RequestValid, model.RequestHint = valid, hint
	model.CanPlan, model.CanApply = valid && !pBusy(p) && !p.applying && a.phase == PhaseAuthenticated && a.activeRoute == RouteAgentSync, a.agentSyncCanApply()
	return model
}

func (a *App) agentSyncActions() agentsync.Actions {
	return agentsync.Actions{Refresh: a.refreshAgentSync, Retry: a.refreshAgentSync, SelectKey: a.selectAgentSyncKey,
		ToggleModel: a.toggleAgentSyncModel, SetAllModels: a.setAllAgentSyncModels, SelectAgent: a.toggleAgentSyncAgent,
		Plan: a.planAgentSync, AllowOverwrite: a.setAgentSyncOverwrite, AskApply: a.askAgentSyncApply, ShowPreview: a.showAgentSyncPreview,
		ConfirmApply: a.confirmAgentSyncApply, CancelApply: a.cancelAgentSyncApply, SaveSecret: a.saveAgentSyncSecret, ClosePreview: a.closeAgentSyncPreview}
}

func pBusy(p *agentSyncPageState) bool { return p.busy != agentsync.BusyNone }

func agentSyncModels(data agentSyncData, keyID string, now time.Time) []catalog.Model {
	key, ok := apikey.SelectActive(data.keys, keyID, now)
	if !ok || !apikey.ValidAuthorization(key) {
		return nil
	}
	return catalog.SyncableModels(data.models, key.PlatformGroupIDs)
}
