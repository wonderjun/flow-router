package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
	"flow-router/internal/views/agentsync"
)

const (
	agentSyncMissingSecretHint    = "该密钥明文不在本机，无法同步到 Agent"
	agentSyncUnreadableSecretHint = "无法读取本机密文，无法同步到 Agent；请检查本机密钥保险库后重试"
	agentSyncCheckingSecretHint   = "正在校验本机密文…"
)

// agentSyncData 一次加载同时取得密钥元数据与 JWT 模型目录；任一失败都不
// 发布部分数据，避免拿旧授权与新目录交叉计算。
type agentSyncData struct {
	keys   []apikey.Key
	models []catalog.Model
}

type agentSyncTarget struct {
	inspect   Loaded[ports.AgentTargetStatus]
	conflicts []string
	err       string
	result    *agentsync.WriteResult
}

// connWrite 是一次在途开关写入的身份；完成后从页面清除。
type connWrite struct {
	agent int
	on    bool
}

type agentSyncPageState struct {
	data          Loaded[agentSyncData]
	view          agentsync.State
	targets       map[int]*agentSyncTarget
	routeSeq      uint64
	opSeq         uint64
	connMut       uint64
	busy          agentsync.Busy
	saving        bool
	opErr, notice string

	connections map[ports.AgentKind]ports.AgentConnection
	connLoaded  bool
	write       *connWrite
	overwrite   map[int]bool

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
	handoff := a.agentSyncKeyID
	if handoff != "" {
		// B4 交接只消费一次；普通回页不得恢复旧指定密钥。
		a.agentSyncKeyID, p.view.KeyID = "", handoff
		if !pBusy(p) && !p.saving {
			a.invalidateAgentSyncSelection()
		}
	}
	if !pBusy(p) || handoff != "" {
		a.loadAgentSyncData()
	}
	a.probeAgentSyncSecret(p.view.KeyID, false)
	if !pBusy(p) && a.needsAgentSyncInspect() {
		a.inspectAgentTargets(true)
	}
}

func (a *App) refreshAgentSync() {
	if a.phase != PhaseAuthenticated || a.activeRoute != RouteAgentSync || pBusy(&a.agentSyncPage) {
		return
	}
	p := &a.agentSyncPage
	a.invalidateAgentSyncSelection()
	for _, t := range p.targets {
		t.inspect = Loaded[ports.AgentTargetStatus]{}
	}
	a.loadAgentSyncData()
	a.inspectAgentTargets(true)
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

func agentKindForIndex(agent int) (ports.AgentKind, bool) {
	if agent < 0 || agent >= len(ports.AgentOrder) {
		return "", false
	}
	return ports.AgentOrder[agent], true
}

// invalidateAgentSyncSelection 只使“选择产生的行内反馈”失效：密钥或模型勾选
// 变化不触碰目标 Inspect 缓存与连接记录，只清空行内错误/冲突/结果与覆盖勾选。
func (a *App) invalidateAgentSyncSelection() {
	p := &a.agentSyncPage
	a.stopAgentSyncIO()
	p.opSeq++
	for _, t := range p.targets {
		t.conflicts, t.err, t.result = nil, "", nil
	}
	clear(p.overwrite)
	p.opErr, p.notice = "", ""
	p.busy = agentsync.BusyNone
}

func (a *App) leaveAgentSync() {
	p := &a.agentSyncPage
	p.routeSeq++
	// 回页必须重新读取目录与目标存在状态；推进 gen 使离页前启用的旧加载失效。
	p.data.gen++
	for _, t := range p.targets {
		t.conflicts, t.err, t.result = nil, "", nil
	}
	clear(p.overwrite)
	p.data.status, p.opErr, p.notice = StatusIdle, "", ""
	// 只有写入在途（或补录明文）才不取消：写可离页完成并更新内存连接记录。
	// 其余在途 IO（Inspect 等）必须失效并推进 opSeq，否则陈旧结果会画到回页。
	if p.write == nil && !p.saving {
		a.invalidateAgentSyncSelection()
	}
	// 离页即全部目标失效，与写入取消解耦：即使写在途也重置目标缓存。
	for _, t := range p.targets {
		t.inspect = Loaded[ports.AgentTargetStatus]{}
	}
}

func (a *App) agentSyncModel() agentsync.Model {
	p := &a.agentSyncPage
	data := p.data.Data()
	model := agentsync.Model{
		DataLoading: p.data.Status() == StatusLoading, DataReady: p.data.Status() == StatusReady, DataErr: p.data.Err(),
		Busy: p.busy, OperationErr: p.opErr, Notice: p.notice, Wired: a.agentConnections != nil,
		Targets: make([]agentsync.Target, 0, len(ports.AgentOrder)),
	}
	for agent := range len(ports.AgentOrder) {
		kind, _ := agentKindForIndex(agent)
		tg := agentsync.Target{Agent: agent, Kind: string(kind), OverwriteAllowed: p.overwrite[agent]}
		if conn, ok := p.connections[kind]; ok {
			tg.Connected, tg.ConnectedModels, tg.ConnectedPath = true, len(conn.ModelIDs), conn.Path
		}
		if t := p.targets[agent]; t != nil {
			tg.InspectLoading, tg.InspectErr = t.inspect.Status() == StatusLoading, t.inspect.Err()
			if t.inspect.Status() == StatusReady {
				tg.Known, tg.Path, tg.Exists = true, t.inspect.data.Path, t.inspect.data.Exists
			}
			tg.Conflicts, tg.Err, tg.Result = slices.Clone(t.conflicts), t.err, t.result
		}
		if p.write != nil && p.write.agent == agent {
			tg.Writing, tg.WritingOn = true, p.write.on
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
	_, hint, valid := a.buildAgentSyncSelection(true)
	model.RequestValid, model.RequestHint = valid, hint
	return model
}

func (a *App) agentSyncActions() agentsync.Actions {
	return agentsync.Actions{Refresh: a.refreshAgentSync, Retry: a.refreshAgentSync, SelectKey: a.selectAgentSyncKey,
		ToggleModel: a.toggleAgentSyncModel, SetAllModels: a.setAllAgentSyncModels, ToggleAgent: a.toggleAgentSyncAgent,
		AllowOverwrite: a.setAgentSyncOverwrite, SaveSecret: a.saveAgentSyncSecret}
}

func pBusy(p *agentSyncPageState) bool { return p.busy != agentsync.BusyNone }

func agentSyncModels(data agentSyncData, keyID string, now time.Time) []catalog.Model {
	key, ok := apikey.SelectActive(data.keys, keyID, now)
	if !ok || !apikey.ValidAuthorization(key) {
		return nil
	}
	return catalog.SyncableModels(data.models, key.PlatformGroupIDs)
}

var (
	errAgentSyncSecretMissing    = errors.New(agentSyncMissingSecretHint)
	errAgentSyncSecretUnreadable = errors.New(agentSyncUnreadableSecretHint)
)

func ensureAgentSyncSecretMaps(p *agentSyncPageState) {
	if p.secretAvail == nil {
		p.secretAvail = make(map[string]bool)
	}
	if p.secretInFlight == nil {
		p.secretInFlight = make(map[string]bool)
	}
	if p.secretProbeSeq == nil {
		p.secretProbeSeq = make(map[string]uint64)
	}
}

// probeAgentSyncSecret 只在主线程发起与去重；vault.Get 在 a.async 中执行，
// 仅把布尔可用性经 publishIf 投递回主线程写入缓存，不携带明文回主线程。
func (a *App) probeAgentSyncSecret(keyID string, force bool) {
	p := &a.agentSyncPage
	if keyID == "" || a.phase != PhaseAuthenticated || a.activeRoute != RouteAgentSync {
		return
	}
	ensureAgentSyncSecretMaps(p)
	if !force {
		if p.secretInFlight[keyID] {
			return
		}
		if _, known := p.secretAvail[keyID]; known {
			return
		}
	}
	vault := a.keyVault
	if vault == nil {
		p.secretProbeNext++
		p.secretProbeSeq[keyID] = p.secretProbeNext
		delete(p.secretInFlight, keyID)
		p.secretAvail[keyID] = false
		return
	}
	if a.dispatch == nil {
		return
	}
	p.secretProbeNext++
	seq := p.secretProbeNext
	p.secretProbeSeq[keyID] = seq
	p.secretInFlight[keyID] = true
	epoch := a.currentEpoch()
	a.async(func() {
		ctx, cancel := a.boundedContext(context.Background())
		secret, err := vault.Get(ctx, keyID)
		cancel()
		ok := err == nil && secret != ""
		a.publishIf(epoch, func() {
			if p.secretProbeSeq[keyID] != seq {
				return
			}
			delete(p.secretInFlight, keyID)
			if a.phase != PhaseAuthenticated || a.activeRoute != RouteAgentSync {
				return
			}
			p.secretAvail[keyID] = ok
		})
	})
}

// cacheAgentSyncSecret 在主线程用动作路径的权威读取结果更新可用性缓存，
// 并推进序号使更早的在途探测回调失效。
func (a *App) cacheAgentSyncSecret(keyID string, ok bool) {
	if keyID == "" {
		return
	}
	p := &a.agentSyncPage
	ensureAgentSyncSecretMaps(p)
	p.secretProbeNext++
	p.secretProbeSeq[keyID] = p.secretProbeNext
	delete(p.secretInFlight, keyID)
	p.secretAvail[keyID] = ok
}

// saveAgentSyncSecret 在主线程校验补录明文格式与前缀后，把明文交给后台闭包
// 写入 KeyVault；明文只进入后台 work 闭包，不写入任何主线程状态字段。
func (a *App) saveAgentSyncSecret(plaintext string) {
	p := &a.agentSyncPage
	if a.phase != PhaseAuthenticated || a.activeRoute != RouteAgentSync || pBusy(p) || a.keyVault == nil || p.data.Status() != StatusReady {
		return
	}
	key, ok := apikey.SelectActive(p.data.Data().keys, p.view.KeyID, a.now())
	if !ok {
		return
	}
	secret := strings.TrimSpace(plaintext)
	if secret == "" || strings.ContainsAny(secret, " \t\r\n") {
		p.opErr = "请输入该密钥的完整明文。"
		return
	}
	if prefix := strings.TrimRight(key.KeyPrefix, "*"); prefix != "" && (len(secret) <= len(prefix) || !strings.HasPrefix(secret, prefix)) {
		p.opErr = "明文与该密钥前缀 " + key.KeyPrefix + " 不符，请核对后重试。"
		return
	}
	a.invalidateAgentSyncSelection()
	p.saving = true
	keyID, vault := key.KeyID, a.keyVault
	a.runAgentSyncIO(agentsync.BusySavingSecret, func(ctx context.Context) (any, error) {
		return nil, vault.Put(ctx, keyID, secret)
	}, func(_ any, err error) {
		p.saving = false
		if err != nil {
			a.cacheAgentSyncSecret(keyID, false)
			if a.activeRoute == RouteAgentSync {
				p.opErr = "明文保存失败：" + ports.ErrorMessage(err)
			}
		} else {
			a.cacheAgentSyncSecret(keyID, true)
			if a.activeRoute == RouteAgentSync {
				p.notice = "明文已保存到本机保险库。"
			}
		}
		// 离页期间回页会因 busy 跳过元数据加载与目标 Inspect，这里一并补发。
		if a.activeRoute == RouteAgentSync && p.data.Status() == StatusIdle {
			a.loadAgentSyncData()
		}
		if a.activeRoute == RouteAgentSync && a.needsAgentSyncInspect() {
			a.inspectAgentTargets(false)
		}
	})
}

// readAgentSyncSecret 只在后台动作任务里调用：读取一次明文供本次开关写入注入。
func readAgentSyncSecret(ctx context.Context, vault ports.KeyVault, keyID string) (string, error) {
	if vault == nil {
		return "", errAgentSyncSecretMissing
	}
	secret, err := vault.Get(ctx, keyID)
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		if errors.Is(err, ports.ErrNoKeySecret) {
			return "", errAgentSyncSecretMissing
		}
		return "", errAgentSyncSecretUnreadable
	}
	if secret == "" {
		return "", errAgentSyncSecretMissing
	}
	return secret, nil
}

func agentSyncSecretError(err error) (string, bool) {
	if errors.Is(err, errAgentSyncSecretMissing) || errors.Is(err, errAgentSyncSecretUnreadable) {
		return err.Error(), true
	}
	return "", false
}
