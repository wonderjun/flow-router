package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"flow-router/internal/domain/apikey"
	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
	"flow-router/internal/views/agentsync"
)

// agentIOMu 只保护可取消接缝；页面数据仍只在主线程写。会话失效可能来自
// 后台 goroutine，因此取消函数不能依赖 dispatcher 才触发。
type agentIOCancel struct {
	mu     sync.Mutex
	cancel context.CancelFunc
}

func (c *agentIOCancel) set(cancel context.CancelFunc) {
	c.mu.Lock()
	old := c.cancel
	c.cancel = cancel
	c.mu.Unlock()
	if old != nil {
		old()
	}
}

func (c *agentIOCancel) stop() {
	c.set(nil)
}

// runAgentSyncIO 将本地端口调用绑定 epoch + 请求代次。work 只写自己的局部
// 变量；done 是唯一能把结果写回 App 的回调，且在 dispatcher 真正执行时复核。
// 已经提交的 Apply 不因离页取消，applySeq 则保证返回页不能并发第二次写。
// 多目标批次（Inspect/Plan/Apply）共享同一个有界预算（portCallTimeout）：
// 前面的目标耗尽预算时，本批剩余目标以超时错误结束，不会另开预算。
func (a *App) runAgentSyncIO(kind agentsync.Busy, work func(context.Context) (any, error), done func(any, error)) {
	p := &a.agentSyncPage
	a.agentIOCancel.stop()
	p.opSeq++
	seq, epoch := p.opSeq, a.currentEpoch()
	p.busy = kind
	ctx, cancel := a.boundedContext(context.Background())
	// 注册取消与捕获身份必须对会话失效原子：否则失效可能发生在两者之间，
	// 旧请求在 cancel 注册后才启动。锁顺序与 invalidateSessionLocked 一致。
	a.tokMu.Lock()
	if a.phase != PhaseAuthenticated || epoch != a.sessionEpoch || !a.tokLoaded {
		a.tokMu.Unlock()
		cancel()
		p.busy = agentsync.BusyNone
		done(nil, errSessionChanged)
		return
	}
	a.agentIOCancel.set(cancel)
	a.tokMu.Unlock()
	a.async(func() {
		var value any
		var err error
		if a.sessionCurrent(epoch) {
			value, err = work(ctx)
		} else {
			err = errSessionChanged
		}
		cancel()
		a.publishIf(epoch, func() {
			if seq != p.opSeq || a.phase != PhaseAuthenticated {
				return
			}
			a.agentIOCancel.set(nil)
			p.busy = agentsync.BusyNone
			done(value, err)
		})
	})
}

func (a *App) stopAgentSyncIO() {
	a.agentIOCancel.stop()
}

// cancelAgentSyncIO 是会话失效安全接缝：只取消上下文，不读后台 UI 字段。
func (a *App) cancelAgentSyncIO() {
	a.agentIOCancel.stop()
}

// 目标 Inspect/Plan/Apply 生命周期：均在一次后台 IO 内按顺序处理多个选中目标。

type agentInspectOutcome struct {
	agent  int
	status ports.AgentTargetStatus
	err    error
}

type agentApplyItem struct {
	agent     int
	req       ports.AgentSyncRequest
	revision  string
	overwrite bool
}

type agentApplyOutcome struct {
	agent  int
	result ports.AgentSyncResult
	err    error
}

func (a *App) inspectAgentTargets() {
	p := &a.agentSyncPage
	if a.profile.UserID == "" || a.agentTarget == nil || pBusy(p) || p.applying {
		return
	}
	agents := slices.Clone(p.view.Agents)
	if len(agents) == 0 {
		return
	}
	for _, agent := range agents {
		p.agentSyncTarget(agent).inspect = Loaded[ports.AgentTargetStatus]{status: StatusLoading}
	}
	userID, target := a.profile.UserID, a.agentTarget
	a.runAgentSyncIO(agentsync.BusyInspecting, func(ctx context.Context) (any, error) {
		out := make([]agentInspectOutcome, 0, len(agents))
		for _, agent := range agents {
			kind, _ := agentKindForIndex(agent)
			status, err := target.Inspect(ctx, ports.AgentLocation{UserID: userID, Agent: kind})
			out = append(out, agentInspectOutcome{agent: agent, status: status, err: err})
		}
		return out, nil
	}, func(value any, err error) {
		if err != nil {
			for _, agent := range agents {
				if t := p.targets[agent]; t != nil {
					t.inspect = Loaded[ports.AgentTargetStatus]{status: StatusError, err: err}
				}
			}
			return
		}
		outcomes, _ := value.([]agentInspectOutcome)
		for _, oc := range outcomes {
			t := p.targets[oc.agent]
			if t == nil {
				continue
			}
			if oc.err != nil {
				t.inspect = Loaded[ports.AgentTargetStatus]{status: StatusError, data: oc.status, err: oc.err}
			} else {
				t.inspect = Loaded[ports.AgentTargetStatus]{status: StatusReady, data: oc.status, settled: true}
			}
		}
	})
}

func (a *App) needsAgentSyncInspect() bool {
	p := &a.agentSyncPage
	for _, agent := range p.view.Agents {
		if t := p.targets[agent]; t == nil || t.inspect.Status() == StatusIdle {
			return true
		}
	}
	return false
}

// invalidateAgentSyncTargets 在写入终态统一失效全部目标 Inspect 缓存：仍在 Agent
// 页时立即补读，离页则保持 Idle 由回页补读。必须在 invalidateAgentSyncSelection
// 之后调用 —— 后者会取消并推进 opSeq，先于它发起的 Inspect 会被当作过期操作丢弃。
func (a *App) invalidateAgentSyncTargets() {
	p := &a.agentSyncPage
	for _, t := range p.targets {
		t.inspect = Loaded[ports.AgentTargetStatus]{}
	}
	if a.activeRoute == RouteAgentSync {
		a.inspectAgentTargets()
	}
}

type agentSyncSelection struct {
	userID string
	keyID  string
	models []catalog.Model
}

// buildAgentSyncSelection 校验登录态、密钥、授权、模型与（可选的）明文可用性；
// 不绑定单个目标 Agent，因此空模型选择在密钥合法时仍放行，由逐目标规则决定跳过。
func (a *App) buildAgentSyncSelection(gateSecret bool) (agentSyncSelection, string, bool) {
	p := &a.agentSyncPage
	if a.profile.UserID == "" {
		return agentSyncSelection{}, "当前用户或目标 Agent 无效，无法同步。", false
	}
	if a.phase != PhaseAuthenticated || p.data.Status() != StatusReady {
		return agentSyncSelection{}, "密钥元数据与模型目录尚未就绪。", false
	}
	data := p.data.Data()
	key, ok := apikey.SelectActive(data.keys, p.view.KeyID, a.now())
	if !ok {
		return agentSyncSelection{}, "请选择当前有效、未过期且未撤销的密钥。", false
	}
	if !apikey.ValidAuthorization(key) {
		return agentSyncSelection{}, "密钥授权分组为空或含空/重复 ID，不能同步。", false
	}
	models := agentSyncModels(data, key.KeyID, a.now())
	selected := make([]catalog.Model, 0, len(p.view.ModelIDs))
	for _, id := range p.view.ModelIDs {
		if id == "" || slices.ContainsFunc(selected, func(m catalog.Model) bool { return m.ModelKey == id }) {
			return agentSyncSelection{}, "模型 ID 为空或重复，不能同步。", false
		}
		idx := slices.IndexFunc(models, func(m catalog.Model) bool { return m.ModelKey == id })
		if idx < 0 {
			return agentSyncSelection{}, "所选模型已不在有效授权目录中，请重新选择。", false
		}
		selected = append(selected, models[idx])
	}
	if a.agentTarget == nil {
		return agentSyncSelection{}, "Agent 同步端口未装配。", false
	}
	sel := agentSyncSelection{userID: a.profile.UserID, keyID: key.KeyID, models: selected}
	if gateSecret {
		if a.keyVault == nil {
			return agentSyncSelection{}, agentSyncMissingSecretHint, false
		}
		available, known := p.secretAvail[key.KeyID]
		if !known {
			return agentSyncSelection{}, agentSyncCheckingSecretHint, false
		}
		if !available {
			return agentSyncSelection{}, agentSyncMissingSecretHint, false
		}
	}
	if len(selected) == 0 {
		return sel, "未选择模型：预览将列出并清空已有托管项，请逐项核对后确认。", true
	}
	return sel, "", true
}

// buildAgentSyncRequests 为每个选中的目标 Agent 生成独立请求；APIKey 恒为空。
func (a *App) buildAgentSyncRequests(sel agentSyncSelection) (map[int]ports.AgentSyncRequest, string, bool) {
	p := &a.agentSyncPage
	if len(p.view.Agents) == 0 {
		return nil, "请选择至少一个目标 Agent。", false
	}
	if sel.userID == "" {
		return nil, "当前用户或目标 Agent 无效，无法同步。", false
	}
	reqs := make(map[int]ports.AgentSyncRequest, len(p.view.Agents))
	for _, agent := range p.view.Agents {
		kind, ok := agentKindForIndex(agent)
		if !ok {
			return nil, "当前用户或目标 Agent 无效，无法同步。", false
		}
		reqs[agent] = ports.AgentSyncRequest{
			Location: ports.AgentLocation{UserID: sel.userID, Agent: kind},
			KeyID:    sel.keyID,
			Models:   slices.Clone(sel.models),
		}
	}
	if len(sel.models) == 0 {
		return reqs, "未选择模型：预览将列出并清空已有托管项，请逐项核对后确认。", true
	}
	return reqs, "", true
}

func agentSyncTargetPlannable(t *agentSyncTarget, modelCount int) bool {
	if modelCount > 0 {
		return true
	}
	return t != nil && t.inspect.Status() == StatusReady && t.inspect.data.Exists
}

func (a *App) confirmAgentSyncApply() {
	p := &a.agentSyncPage
	if !a.agentSyncCanApply() || !p.view.ConfirmOpen || p.applying {
		return
	}
	sel, _, selOK := a.buildAgentSyncSelection(true)
	reqs, _, reqOK := a.buildAgentSyncRequests(sel)
	if !selOK || !reqOK || !agentSyncRequestsMatch(p, reqs) {
		a.invalidateAgentSyncSelection()
		p.opErr = "密钥、授权或模型选择已变化，请重新预览。"
		return
	}
	items := make([]agentApplyItem, 0, len(p.view.Agents))
	for _, agent := range p.view.Agents {
		t := p.targets[agent]
		if t == nil || t.preview == nil {
			continue // 无预览目标保留其 Plan 失败原因，不进入写入列表。
		}
		t.err, t.skipped, t.result = "", "", nil
		if len(t.preview.Conflicts) > 0 && !p.view.Overwrite[agent] {
			t.skipped = "存在未托管冲突项且未勾选覆盖，本次未写入。"
			continue
		}
		if agentsync.PreviewEmpty(t.preview) {
			continue
		}
		overwrite := len(t.preview.Conflicts) > 0 && p.view.Overwrite[agent]
		items = append(items, agentApplyItem{agent: agent, req: reqs[agent], revision: t.preview.Revision, overwrite: overwrite})
	}
	p.applySeq++
	seq := p.applySeq
	p.applying = true
	p.opErr, p.notice = "", ""
	vault, target, keyID := a.keyVault, a.agentTarget, sel.keyID
	a.runAgentSyncIO(agentsync.BusyApplying, func(ctx context.Context) (any, error) {
		secret, err := readAgentSyncSecret(ctx, vault, keyID)
		if err != nil {
			return nil, err
		}
		out := make([]agentApplyOutcome, 0, len(items))
		for _, item := range items {
			req := item.req
			req.APIKey = secret
			result, err := target.Apply(ctx, req, item.revision, item.overwrite)
			out = append(out, agentApplyOutcome{agent: item.agent, result: result, err: err})
		}
		return out, nil
	}, func(value any, err error) {
		p.applying = false
		p.view.ConfirmOpen = false
		if seq != p.applySeq {
			return
		}
		if a.activeRoute == RouteAgentSync && p.data.Status() == StatusIdle {
			a.loadAgentSyncData()
		}
		if err != nil {
			if msg, isSecret := agentSyncSecretError(err); isSecret {
				p.opErr = msg
				a.cacheAgentSyncSecret(keyID, false)
			} else {
				p.opErr = "写入失败，未自动重试：" + ports.ErrorMessage(err)
			}
			a.invalidateAgentSyncTargets()
			return
		}
		outcomes, _ := value.([]agentApplyOutcome)
		anySuccess := false
		for _, oc := range outcomes {
			t := p.targets[oc.agent]
			if t == nil {
				continue
			}
			kind, _ := agentKindForIndex(oc.agent)
			switch {
			case errors.Is(oc.err, ports.ErrAgentConfigChanged):
				t.preview, t.result, t.err = nil, nil, "配置或选择已变化，请重新生成预览；本次未写入。"
			case oc.err != nil:
				t.result, t.err = nil, "写入失败，未自动重试："+ports.ErrorMessage(oc.err)
			case oc.result.Path == "":
				t.result, t.err = nil, "写入未返回有效结果，请检查预览后由你决定是否重试。"
			default:
				result := oc.result
				t.result, t.preview, t.err, t.skipped = &result, nil, "", ""
				delete(p.view.Overwrite, oc.agent)
				p.history = append([]agentsync.Record{{
					At: a.now(), KeyID: keyID, Agent: string(kind), Path: result.Path,
					BackupPath: result.BackupPath, Added: result.Added, Updated: result.Updated, Removed: result.Removed,
				}}, p.history...)
				if len(p.history) > agentSyncHistoryLimit {
					p.history = p.history[:agentSyncHistoryLimit]
				}
				anySuccess = true
			}
		}
		if anySuccess {
			a.cacheAgentSyncSecret(keyID, true)
		}
		partial := false
		for _, agent := range p.view.Agents {
			if t := p.targets[agent]; t != nil && (t.err != "" || t.skipped != "") {
				partial = true
				break
			}
		}
		if partial {
			p.notice = "部分 Agent 未写入，详见各 Agent 结果。"
		} else {
			p.notice = "同步完成。"
		}
		a.invalidateAgentSyncTargets()
	})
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
		// 离页期间回页会因 saving 跳过目标 Inspect，这里补发。
		if a.activeRoute == RouteAgentSync && a.needsAgentSyncInspect() {
			a.inspectAgentTargets()
		}
	})
}

// readAgentSyncSecret 只在后台动作任务里调用：读取一次明文供同批多个目标请求副本注入。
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

// injectAgentSyncSecret 只在后台动作任务里调用：返回带明文的请求副本，
// 调用方保存的 t.request 始终保持 APIKey 为空。
func injectAgentSyncSecret(ctx context.Context, vault ports.KeyVault, req ports.AgentSyncRequest) (ports.AgentSyncRequest, error) {
	secret, err := readAgentSyncSecret(ctx, vault, req.KeyID)
	if err != nil {
		return req, err
	}
	req.APIKey = secret
	return req, nil
}

func agentSyncSecretError(err error) (string, bool) {
	if errors.Is(err, errAgentSyncSecretMissing) || errors.Is(err, errAgentSyncSecretUnreadable) {
		return err.Error(), true
	}
	return "", false
}
