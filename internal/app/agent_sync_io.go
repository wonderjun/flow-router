package app

import (
	"context"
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
// 页面写入是全局单任务：任一写入/Inspect 进行中其余开关禁用（行内错误仍逐行
// 显示），已提交的写入不因离页取消。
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

// 目标 Inspect 生命周期：一次后台 IO 覆盖全部 Agent，逐目标独立记录失败。

type agentInspectOutcome struct {
	agent  int
	status ports.AgentTargetStatus
	err    error
}

// inspectOutcome 是一次 Inspect（+ 可选连接记录读取）后台 IO 的载荷。
type inspectOutcome struct {
	targets   []agentInspectOutcome
	conns     []ports.AgentConnection
	connErr   error
	loadConns bool
}

// inspectAgentTargets 一次后台 IO 覆盖全部 Agent（逐目标独立记录失败）；
// loadConns 为 true 时同批读取连接记录（进入页面/显式刷新），写入完成后的
// 补读传 false —— 内存中的连接记录已由写入路径推进，不重新读盘。
func (a *App) inspectAgentTargets(loadConns bool) {
	p := &a.agentSyncPage
	if a.profile.UserID == "" || a.agentTarget == nil || pBusy(p) {
		return
	}
	agents := make([]int, 0, len(ports.AgentOrder))
	for i := range ports.AgentOrder {
		agents = append(agents, i)
		p.agentSyncTarget(i).inspect = Loaded[ports.AgentTargetStatus]{status: StatusLoading}
	}
	userID, target, conns := a.profile.UserID, a.agentTarget, a.agentConnections
	loadConns = loadConns && conns != nil
	mut := p.connMut
	a.runAgentSyncIO(agentsync.BusyInspecting, func(ctx context.Context) (any, error) {
		out := inspectOutcome{targets: make([]agentInspectOutcome, 0, len(agents)), loadConns: loadConns}
		for _, agent := range agents {
			kind, _ := agentKindForIndex(agent)
			status, err := target.Inspect(ctx, ports.AgentLocation{UserID: userID, Agent: kind})
			out.targets = append(out.targets, agentInspectOutcome{agent: agent, status: status, err: err})
		}
		if loadConns {
			loaded, err := conns.Load(ctx)
			out.conns, out.connErr = loaded, err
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
		outcome, _ := value.(inspectOutcome)
		for _, oc := range outcome.targets {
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
		if !outcome.loadConns || mut != p.connMut {
			return // 已有开关写入推进了连接状态，丢弃过期读取。
		}
		if outcome.connErr != nil {
			if p.opErr == "" {
				// 严格校验错误自带「开关状态文件损坏：」前缀，不再叠加。
				msg := ports.ErrorMessage(outcome.connErr)
				if !strings.HasPrefix(msg, "开关状态文件损坏") {
					msg = "开关状态读取失败：" + msg
				}
				p.opErr = msg
			}
			return
		}
		p.connections = make(map[ports.AgentKind]ports.AgentConnection, len(outcome.conns))
		for _, conn := range outcome.conns {
			p.connections[conn.Agent] = conn
		}
		p.connLoaded = true
	})
}

func (a *App) needsAgentSyncInspect() bool {
	p := &a.agentSyncPage
	for i := range ports.AgentOrder {
		if t := p.targets[i]; t == nil || t.inspect.Status() == StatusIdle {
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
		a.inspectAgentTargets(false)
	}
}

// 开关写入流水线：打开/关闭各是一次后台 IO ——
// 读明文 → Plan → 冲突裁决/空预览短路 → Apply → 连接记录持久化。明文只在
// 该后台闭包里出现，行内状态、连接记录与提示文案永不携带明文。

const (
	agentSyncNoModelsHint     = "接入开关需要至少选择一个模型。"
	agentSyncOverwriteHint    = "存在未托管冲突项：勾选「允许覆盖未托管配置项」后重新打开开关。"
	agentSyncConnStoreMissing = "开关状态存储未装配，无法接入 Agent。"
)

// agentSyncSelection 是当前密钥与模型选择的校验结果（不含明文）。
type agentSyncSelection struct {
	userID string
	keyID  string
	models []catalog.Model
}

// buildAgentSyncSelection 校验登录态、密钥、授权、模型 ID 与（可选的）明文
// 可用性；密钥合法时放行空模型选择，由开关动作按打开/关闭各自裁决。
func (a *App) buildAgentSyncSelection(gateSecret bool) (agentSyncSelection, string, bool) {
	p := &a.agentSyncPage
	if a.profile.UserID == "" {
		return agentSyncSelection{}, "当前用户无效，无法同步。", false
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
	return sel, "", true
}

// agentToggleOutcome 是开关后台 IO 的逐行结果；errSave/errRemove 表示配置
// 已写入/已移除但连接记录持久化失败。
type agentToggleOutcome struct {
	previewEmpty bool
	applied      bool
	previewPath  string
	path         string
	backupPath   string
	added        int
	updated      int
	removed      int
	conflicts    []string
	planErr      error
	applyErr     error
	errSave      error
	errRemove    error
}

// toggleAgentSyncAgent 是行开关主线程动作：前置校验失败在行内红字提示且
// 开关保持关闭/打开（连接记录不变）；通过后启动一次后台写入。
func (a *App) toggleAgentSyncAgent(agent int, on bool) {
	p := &a.agentSyncPage
	if a.phase != PhaseAuthenticated || a.activeRoute != RouteAgentSync {
		return
	}
	kind, ok := agentKindForIndex(agent)
	if !ok {
		return
	}
	// 每次拨动开关都从干净的消息开始：同一条错误再次出现时 Toast 会重新弹出。
	p.opErr, p.notice = "", ""
	t := p.agentSyncTarget(agent)
	connected := false
	if _, ok := p.connections[kind]; ok {
		connected = true
	}
	if connected == on {
		return // 与连接记录一致的重叠点击无事可做。
	}
	t.err = ""
	if a.agentConnections == nil {
		t.err = agentSyncConnStoreMissing
		return
	}
	if pBusy(p) {
		t.err = "有写入或检查正在进行，请稍候。"
		return
	}
	if a.agentTarget == nil {
		t.err = "Agent 同步端口未装配。"
		return
	}
	var keyID string
	var models []catalog.Model
	if on {
		sel, hint, valid := a.buildAgentSyncSelection(true)
		if !valid {
			t.err = hint
			return
		}
		if len(sel.models) == 0 {
			t.err = agentSyncNoModelsHint
			return
		}
		if len(t.conflicts) > 0 && !p.overwrite[agent] {
			t.err = agentSyncOverwriteHint
			return
		}
		keyID = sel.keyID
		models = slices.Clone(sel.models)
	} else {
		// 关闭只清理本应用托管项：不依赖密钥有效、目录就绪或明文可用。
		// KeyID 取连接记录（写入时的身份），缺失时退回当前选中密钥，再缺省为空。
		if a.profile.UserID == "" {
			t.err = "当前用户无效，无法同步。"
			return
		}
		if conn, ok := p.connections[kind]; ok && conn.KeyID != "" {
			keyID = conn.KeyID
		} else {
			keyID = p.view.KeyID
		}
	}
	req := ports.AgentSyncRequest{
		Location: ports.AgentLocation{UserID: a.profile.UserID, Agent: kind},
		KeyID:    keyID,
		Models:   models,
	}
	allowOverwrite := on && len(t.conflicts) > 0 && p.overwrite[agent]
	write := connWrite{agent: agent, on: on}
	p.write = &write
	p.connMut++
	modelIDs := make([]string, 0, len(models))
	for _, m := range models {
		modelIDs = append(modelIDs, m.ModelKey)
	}
	connBase := ports.AgentConnection{Agent: kind, KeyID: keyID, ModelIDs: modelIDs, UpdatedAt: a.now()}
	vault, target, conns := a.keyVault, a.agentTarget, a.agentConnections
	a.runAgentSyncIO(agentsync.BusyApplying, func(ctx context.Context) (any, error) {
		out := agentToggleOutcome{}
		if on {
			// 只有打开才需要明文；关闭的 Plan/Apply 不渲染 provider、不写 apiKey。
			secret, err := readAgentSyncSecret(ctx, vault, keyID)
			if err != nil {
				return nil, err
			}
			req.APIKey = secret
		}
		preview, err := target.Plan(ctx, req)
		if err != nil {
			out.planErr = err
			return out, nil
		}
		out.previewPath = preview.Path
		if previewEmpty(preview) {
			out.previewEmpty = true
		} else {
			if on && len(preview.Conflicts) > 0 && !allowOverwrite {
				out.conflicts = append([]string(nil), preview.Conflicts...)
				return out, nil
			}
			if err := ctx.Err(); err != nil {
				return nil, err // 会话已失效：不写配置，也不登记连接记录。
			}
			result, err := target.Apply(ctx, req, preview.Revision, allowOverwrite)
			if err != nil {
				out.applyErr = err
				return out, nil
			}
			out.applied = true
			out.path, out.backupPath = result.Path, result.BackupPath
			out.added, out.updated, out.removed = result.Added, result.Updated, result.Removed
		}
		conn := connBase
		conn.Path = out.path
		if conn.Path == "" {
			conn.Path = out.previewPath
		}
		conn.BackupPath = out.backupPath
		if err := ctx.Err(); err != nil {
			// 会话已失效：连接记录是机器级文件，不得携带死会话账号的密钥归属落盘；
			// 行内结果经 opSeq/epoch 丢弃，目标配置保持已写入的原子状态。
			return nil, err
		}
		if on {
			out.errSave = conns.Save(ctx, conn)
		} else {
			out.errRemove = conns.Remove(ctx, kind)
		}
		return out, nil
	}, func(value any, err error) {
		if p.write == nil || p.write.agent != agent || p.write.on != on {
			return
		}
		p.write = nil
		if a.activeRoute == RouteAgentSync && p.data.Status() == StatusIdle {
			a.loadAgentSyncData()
		}
		if err != nil {
			if msg, isSecret := agentSyncSecretError(err); on && isSecret {
				t.err = msg
				a.cacheAgentSyncSecret(keyID, false)
			} else {
				t.err = "写入失败，未自动重试：" + ports.ErrorMessage(err)
			}
			a.invalidateAgentSyncTargets()
			return
		}
		out, _ := value.(agentToggleOutcome)
		switch {
		case out.planErr != nil:
			t.err = "写入失败，未自动重试：" + ports.ErrorMessage(out.planErr)
		case len(out.conflicts) > 0:
			t.conflicts = out.conflicts
			t.err = agentSyncOverwriteHint
		case out.applyErr != nil:
			t.err = "写入失败，未自动重试：" + ports.ErrorMessage(out.applyErr)
		case out.errSave != nil:
			t.err = "配置已写入，但开关状态保存失败：" + ports.ErrorMessage(out.errSave)
		case out.errRemove != nil:
			t.err = "托管项已移除，但连接记录删除失败：" + ports.ErrorMessage(out.errRemove)
		default:
			t.err, t.conflicts = "", nil
			t.result = &agentsync.WriteResult{
				On: on, Applied: out.applied,
				Path: firstNonEmpty(out.path, out.previewPath), BackupPath: out.backupPath,
				Added: out.added, Updated: out.updated, Removed: out.removed,
			}
			delete(p.overwrite, agent)
			p.connMut++
			if on {
				conn := ports.AgentConnection{
					Agent: kind, KeyID: keyID, ModelIDs: append([]string(nil), modelIDs...),
					Path: firstNonEmpty(out.path, out.previewPath), BackupPath: out.backupPath, UpdatedAt: connBase.UpdatedAt,
				}
				if p.connections == nil {
					p.connections = make(map[ports.AgentKind]ports.AgentConnection)
				}
				p.connections[kind] = conn
				p.connLoaded = true
				a.cacheAgentSyncSecret(keyID, true)
			} else {
				delete(p.connections, kind)
			}
		}
		a.invalidateAgentSyncTargets()
	})
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// previewEmpty 表示没有可提交的差异；空预览在打开时视为已接入，在关闭时
// 视为目标已无托管项，均不产生写入。
func previewEmpty(p ports.AgentPreview) bool {
	return p.Revision == "" ||
		(len(p.Added)+len(p.Updated)+len(p.Removed)+len(p.Conflicts) == 0 && !p.AvailableModelsChanged)
}

// setAgentSyncOverwrite 记录行内「允许覆盖未托管配置项」勾选；勾选本身不产生
// 任何 IO，只作为下一次打开开关的显式覆盖许可。
func (a *App) setAgentSyncOverwrite(agent int, allowed bool) {
	p := &a.agentSyncPage
	if pBusy(p) {
		return
	}
	if _, ok := agentKindForIndex(agent); !ok {
		return
	}
	if p.overwrite == nil {
		p.overwrite = make(map[int]bool)
	}
	p.overwrite[agent] = allowed
}

// 连接记录在进入页面/显式刷新时随 Inspect 的同一后台 IO 读取（见
// inspectAgentTargets）；写入完成后的内存记录由写入路径推进，connMut 代次
// 保证过期读取不会覆盖较新的状态。
