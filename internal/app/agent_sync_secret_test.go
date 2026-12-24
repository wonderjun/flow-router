package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"flow-router/internal/ports"
	"flow-router/internal/views/agentsync"
)

type probeCountingVault struct {
	mu      sync.Mutex
	secrets map[string]string
	errs    map[string]error
	putErr  error
	gets    int
}

func newProbeCountingVault() *probeCountingVault {
	return &probeCountingVault{
		secrets: make(map[string]string),
		errs:    make(map[string]error),
	}
}

func (v *probeCountingVault) Get(ctx context.Context, keyID string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.gets++
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := v.errs[keyID]; err != nil {
		return "", err
	}
	secret, ok := v.secrets[keyID]
	if !ok {
		return "", ports.ErrNoKeySecret
	}
	return secret, nil
}

func (v *probeCountingVault) Put(_ context.Context, keyID, secret string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.putErr != nil {
		return v.putErr
	}
	v.secrets[keyID] = secret
	delete(v.errs, keyID)
	return nil
}

func (v *probeCountingVault) Delete(_ context.Context, keyID string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.secrets, keyID)
	return nil
}

func (v *probeCountingVault) count() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.gets
}

func (v *probeCountingVault) set(keyID, secret string, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if secret != "" {
		v.secrets[keyID] = secret
	}
	if err != nil {
		v.errs[keyID] = err
	} else {
		delete(v.errs, keyID)
	}
}

func drainB6Jobs(t *testing.T, h *harness, q *b4JobQueue) {
	t.Helper()
	for round := 0; round < 50; round++ {
		for len(q.jobs) > 0 {
			q.runNext(t)
		}
		for h.disp.RunOne() {
		}
		if len(q.jobs) == 0 {
			h.tt.Frame()
			return
		}
	}
	t.Fatal("queued background jobs did not settle")
}

func TestB6RenderProjectionNeverReadsVault(t *testing.T) {
	h := startB6(t)
	pv := newProbeCountingVault()
	pv.set("key-1", b6VaultKey1Secret, nil)
	h.a.keyVault = pv
	var jobs b4JobQueue
	h.a.async = jobs.async

	h.a.selectAgentSyncKey("key-1")
	h.a.toggleAgentSyncModel("chat-g1", true)
	if pv.count() != 0 || len(jobs.jobs) != 1 {
		t.Fatalf("probe should queue background work without main-thread vault read: gets=%d jobs=%d", pv.count(), len(jobs.jobs))
	}

	const checkingHint = "正在校验本机密文…"
	for i := 0; i < 5; i++ {
		h.tt.Frame()
		m := h.a.agentSyncModel()
		if m.RequestHint != checkingHint || m.RequestValid || m.CanPlan {
			t.Fatalf("unknown secret availability must gate render projection: hint=%q valid=%v", m.RequestHint, m.RequestValid)
		}
		reqs, _, ok := b6BuildRequests(h.a, true)
		if ok || reqs[0].APIKey != "" {
			t.Fatal("buildAgentSyncSelection/buildAgentSyncRequests returned invalid state or plaintext")
		}
	}
	// 非 force 的重复探测触发在在途期间必须去重。
	for i := 0; i < 3; i++ {
		h.a.probeAgentSyncSecret("key-1", false)
	}
	if pv.count() != 0 || len(jobs.jobs) != 1 {
		t.Fatalf("render/repeated non-force probe triggered duplicate or synchronous vault IO: gets=%d jobs=%d", pv.count(), len(jobs.jobs))
	}

	jobs.runNext(t) // 执行后台 vault.Get，结果仅入 dispatcher 队列。
	if pv.count() != 1 {
		t.Fatalf("background job did not call vault once: %d", pv.count())
	}
	if _, known := h.a.agentSyncPage.secretAvail["key-1"]; known || h.a.agentSyncModel().RequestHint != checkingHint {
		t.Fatal("probe cache was written off dispatcher thread")
	}
	h.runAll() // 主线程 dispatcher 回调写缓存。
	if !h.a.agentSyncPage.secretAvail["key-1"] {
		t.Fatal("probe result not published to main-thread cache")
	}
	m := h.a.agentSyncModel()
	if !m.RequestValid || !m.CanPlan {
		t.Fatalf("probed available secret did not enable planning: valid=%v canPlan=%v hint=%q", m.RequestValid, m.CanPlan, m.RequestHint)
	}
	reqs, _, ok := b6BuildRequests(h.a, true)
	if !ok || reqs[0].APIKey != "" {
		t.Fatal("two-layer requests must be valid via cache and carry empty APIKey")
	}

	before := pv.count()
	for i := 0; i < 20; i++ {
		h.tt.Frame()
		_ = h.a.agentSyncModel()
		_, _, _ = b6BuildRequests(h.a, true)
	}
	if pv.count() != before {
		t.Fatalf("render path read vault: gets delta=%d", pv.count()-before)
	}

	// 无本机明文的 key 探测后记 false，渲染提示固定缺失文案。
	h.a.selectAgentSyncKey("key-2")
	drainB6Jobs(t, h, &jobs)
	h.a.toggleAgentSyncModel("chat-both", true)
	m = h.a.agentSyncModel()
	if m.RequestValid || m.RequestHint != agentSyncMissingSecretHint || h.a.agentSyncPage.secretAvail["key-2"] {
		t.Fatalf("missing secret cache=false projection wrong: hint=%q valid=%v", m.RequestHint, m.RequestValid)
	}

	// keyVault 为 nil 时不读 vault 且记不可用。
	h.a.keyVault = nil
	m = h.a.agentSyncModel()
	if m.RequestValid || m.RequestHint != agentSyncMissingSecretHint {
		t.Fatal("nil keyVault render gate wrong")
	}
}

func TestB6ProbeOffRouteDropsCacheWriteAndRecoversOnReturn(t *testing.T) {
	h := startB6(t)
	pv := newProbeCountingVault()
	pv.set("key-1", b6VaultKey1Secret, nil)
	h.a.keyVault = pv
	h.a.selectAgentSyncKey("key-1") // 同步 harness 已跑完首次探测并发布缓存，这里清掉缓存构造在途场景。
	h.runAll()
	h.a.agentSyncPage.secretAvail = nil

	var jobs b4JobQueue
	h.a.async = jobs.async
	h.a.probeAgentSyncSecret("key-1", true)
	if len(jobs.jobs) != 1 || pv.count() != 1 {
		// pv.count() 为 1：上面同步探测读过一次，强制探测尚未跑。
		t.Fatalf("expected one queued probe without new Get yet: jobs=%d gets=%d", len(jobs.jobs), pv.count())
	}
	h.a.navigate(RouteOverview) // 离页时导航本身不改 async，元数据 IO 也入队 jobs。
	drainB6Jobs(t, h, &jobs)
	if _, written := h.a.agentSyncPage.secretAvail["key-1"]; written {
		t.Fatal("off-route probe callback wrote secretAvail cache")
	}
	if h.a.agentSyncPage.secretInFlight["key-1"] {
		t.Fatal("off-route probe left inFlight stuck")
	}

	h.a.async = func(fn func()) { fn() }
	h.a.navigate(RouteAgentSync)
	h.runAll()
	if !h.a.agentSyncPage.secretAvail["key-1"] || h.a.agentSyncModel().RequestHint == agentSyncCheckingSecretHint {
		t.Fatal("return to Agent page did not re-probe and populate availability")
	}
}

func TestB6ProbeStaleResultDiscardedBySequence(t *testing.T) {
	h := startB6(t)
	pv := newProbeCountingVault()
	pv.set("key-1", b6VaultKey1Secret, nil)
	h.a.keyVault = pv
	var fns []func()
	h.a.async = func(fn func()) { fns = append(fns, fn) }

	h.a.probeAgentSyncSecret("key-1", true)
	h.a.probeAgentSyncSecret("key-1", true)
	if len(fns) != 2 {
		t.Fatalf("force probes did not both start: %d", len(fns))
	}
	fns[1]() // 新探测先执行并成功，结果入队 dispatcher。
	pv.set("key-1", "", errors.New("stale failure "+b6VaultKey1Secret))
	fns[0]() // 旧探测后执行且失败，结果入队 dispatcher（乱序到达）。
	for h.disp.RunOne() {
	}
	if !h.a.agentSyncPage.secretAvail["key-1"] || h.a.agentSyncPage.secretInFlight["key-1"] {
		t.Fatal("stale probe result overwrote newer cache or left inFlight stuck")
	}
	assertNoB6Plaintext(t, h)
}

func TestB6ActionPathsInjectPlaintextInBackgroundAndHandleFailure(t *testing.T) {
	h := startB6(t)
	pv := newProbeCountingVault()
	pv.set("key-1", b6VaultKey1Secret, nil)
	h.a.keyVault = pv
	var jobs b4JobQueue
	h.a.async = jobs.async
	h.a.selectAgentSyncKey("key-1")
	h.a.toggleAgentSyncModel("chat-g1", true)
	drainB6Jobs(t, h, &jobs)

	var plannedReq, appliedReq ports.AgentSyncRequest
	plans, applies := 0, 0
	h.target.PlanFunc = func(_ context.Context, req ports.AgentSyncRequest) (ports.AgentPreview, error) {
		plans++
		plannedReq = req
		return ports.AgentPreview{Path: "/demo/agent-home/.jushu/models.json", Revision: "rev-1", Added: []string{"chat-g1"}}, nil
	}
	h.target.ApplyFunc = func(_ context.Context, req ports.AgentSyncRequest, _ string, _ bool) (ports.AgentSyncResult, error) {
		applies++
		appliedReq = req
		return ports.AgentSyncResult{Path: "/demo/agent-home/.jushu/models.json", Added: 1}, nil
	}

	getsBefore := pv.count()
	h.a.planAgentSync()
	if pv.count() != getsBefore || plans != 0 {
		t.Fatal("Plan vault read or port Plan ran synchronously on action caller thread")
	}
	if h.a.agentSyncPage.targets[0].request.APIKey != "" || h.a.agentSyncPage.busy != "planning" {
		t.Fatal("t.request must stay non-plaintext during background Plan")
	}
	drainB6Jobs(t, h, &jobs)
	if pv.count() != getsBefore+1 || plans != 1 || plannedReq.APIKey != b6VaultKey1Secret {
		t.Fatal("background Plan did not read vault once and inject APIKey into adapter request")
	}
	if h.a.agentSyncPage.targets[0].request.APIKey != "" || h.a.agentSyncPage.targets[0].preview == nil || !h.a.agentSyncCanApply() {
		t.Fatal("t.request stored plaintext or non-plaintext equality check failed")
	}
	assertNoB6Plaintext(t, h)

	// Apply 动作在后台重新读取最新 vault 明文（即使明文已轮换，也注入最新值交给适配器校验 revision）。
	pv.set("key-1", b6VaultKey2Secret, nil)
	getsBefore = pv.count()
	h.a.askAgentSyncApply()
	h.a.confirmAgentSyncApply()
	if pv.count() != getsBefore || applies != 0 || !h.a.agentSyncPage.applying {
		t.Fatal("Apply vault read or adapter Apply ran synchronously on caller thread")
	}
	drainB6Jobs(t, h, &jobs)
	if pv.count() != getsBefore+1 || applies != 1 || appliedReq.APIKey != b6VaultKey2Secret {
		t.Fatal("background Apply did not inject fresh vault plaintext into adapter Apply")
	}
	if len(h.a.agentSyncPage.history) != 1 || h.a.agentSyncPage.history[0].Agent != "jushu" {
		t.Fatal("history missing or wrong agent")
	}
	assertNoB6Plaintext(t, h)

	// 缓存仍 true 时动作路径读取失败：不调用适配器，opErr 用安全中文提示且不泄漏原始错误或明文。
	h.a.planAgentSync()
	drainB6Jobs(t, h, &jobs)
	if h.a.agentSyncPage.targets[0].preview == nil {
		t.Fatal("re-plan before failure cases did not produce preview")
	}
	h.a.askAgentSyncApply()
	secretErr := errors.New("keychain backend down " + b6VaultKey2Secret)
	pv.set("key-1", b6VaultKey2Secret, secretErr)
	getsBefore = pv.count()
	h.a.confirmAgentSyncApply()
	if pv.count() != getsBefore {
		t.Fatal("Apply secret lookup ran on caller thread")
	}
	drainB6Jobs(t, h, &jobs)
	if applies != 1 {
		t.Fatal("Apply port was called despite vault read failure")
	}
	if h.a.agentSyncPage.opErr != agentSyncUnreadableSecretHint || strings.Contains(h.a.agentSyncPage.opErr, b6VaultKey2Secret) {
		t.Fatalf("Apply vault failure opErr wrong: %q", h.a.agentSyncPage.opErr)
	}
	if h.a.agentSyncPage.secretAvail["key-1"] || h.a.agentSyncModel().RequestHint != agentSyncMissingSecretHint {
		t.Fatal("failed authoritative vault read did not update availability cache false")
	}
	assertNoB6Plaintext(t, h)

	// Plan 动作遇 ErrNoKeySecret 时不调用 Plan 端口并给出固定缺失提示。
	pv.set("key-1", b6VaultKey1Secret, nil)
	h.a.probeAgentSyncSecret("key-1", true)
	drainB6Jobs(t, h, &jobs)
	pv.set("key-1", b6VaultKey1Secret, ports.ErrNoKeySecret)
	beforePlans := plans
	h.a.planAgentSync()
	drainB6Jobs(t, h, &jobs)
	if plans != beforePlans || h.a.agentSyncPage.opErr != agentSyncMissingSecretHint || h.a.agentSyncPage.targets[0].preview != nil {
		t.Fatalf("Plan ErrNoKeySecret did not fail before port Plan with exact hint: plans=%d opErr=%q", plans, h.a.agentSyncPage.opErr)
	}

	// keyVault 为 nil 时动作路径同样拒绝且不调用端口。
	h.a.keyVault = nil
	h.a.planAgentSync()
	drainB6Jobs(t, h, &jobs)
	if plans != beforePlans || h.a.agentSyncPage.opErr != agentSyncMissingSecretHint {
		t.Fatal("nil keyVault action path did not fail cleanly")
	}
	assertNoB6Plaintext(t, h)
}

func startB6MissingKey1(t *testing.T) (*harness, *probeCountingVault, *b4JobQueue) {
	t.Helper()
	h := startB6(t)
	pv := newProbeCountingVault()
	h.a.keyVault = pv
	p := &h.a.agentSyncPage
	p.secretAvail = nil
	p.secretInFlight = nil
	p.secretProbeSeq = nil
	h.a.selectAgentSyncKey("key-1")
	h.runAll()
	if avail, known := p.secretAvail["key-1"]; !known || avail {
		t.Fatalf("precondition: key-1 secret must be known missing: avail=%v known=%v", avail, known)
	}
	var jobs b4JobQueue
	h.a.async = jobs.async
	return h, pv, &jobs
}

func TestB6SaveAgentSyncSecretBackfillUnlocksSync(t *testing.T) {
	h, pv, jobs := startB6MissingKey1(t)
	p := &h.a.agentSyncPage

	m := h.a.agentSyncModel()
	if !m.SecretMissing || m.RequestValid {
		t.Fatalf("missing secret projection wrong: secretMissing=%v valid=%v hint=%q", m.SecretMissing, m.RequestValid, m.RequestHint)
	}
	h.a.toggleAgentSyncModel("chat-g1", true)
	m = h.a.agentSyncModel()
	if !m.SecretMissing || m.RequestValid || m.RequestHint != agentSyncMissingSecretHint {
		t.Fatalf("model selection alone must not bypass missing secret gate: secretMissing=%v valid=%v hint=%q", m.SecretMissing, m.RequestValid, m.RequestHint)
	}

	secret := strings.TrimRight(m.Key.KeyPrefix, "*") + "-backfilled-plain-8a7b"
	h.a.saveAgentSyncSecret("  " + secret + "  ")
	if p.busy != agentsync.BusySavingSecret || len(jobs.jobs) != 1 {
		t.Fatalf("save secret must run in background under BusySavingSecret: busy=%q jobs=%d", p.busy, len(jobs.jobs))
	}
	if _, err := pv.Get(context.Background(), "key-1"); !errors.Is(err, ports.ErrNoKeySecret) {
		t.Fatalf("vault written synchronously on caller thread: err=%v", err)
	}
	drainB6Jobs(t, h, jobs)

	if got, err := pv.Get(context.Background(), "key-1"); err != nil || got != secret {
		t.Fatalf("vault missing backfilled plaintext: got=%q err=%v", got, err)
	}
	m = h.a.agentSyncModel()
	if m.SecretMissing || !m.RequestValid || m.OperationErr != "" || !m.CanPlan {
		t.Fatalf("backfilled secret did not unlock sync: secretMissing=%v valid=%v canPlan=%v opErr=%q", m.SecretMissing, m.RequestValid, m.CanPlan, m.OperationErr)
	}
	if h.a.agentSyncActions().SaveSecret == nil {
		t.Fatal("agentSyncActions missing SaveSecret wiring")
	}
	for name, surface := range map[string]string{
		"view/State": fmt.Sprint(p.view),
		"Model":      fmt.Sprint(m),
		"opErr":      p.opErr,
		"notice":     p.notice,
		"history":    fmt.Sprint(p.history),
		"UI texts":   strings.Join(h.tt.Texts(), " "),
	} {
		if strings.Contains(surface, secret) {
			t.Fatalf("plaintext leaked into %s", name)
		}
	}
}

func TestB6SaveAgentSyncSecretRejectsBadInputAndPutError(t *testing.T) {
	t.Run("prefix mismatch", func(t *testing.T) {
		h, pv, jobs := startB6MissingKey1(t)
		bad := "fk-other-prefix-secret-123456"
		h.a.saveAgentSyncSecret(bad)
		m := h.a.agentSyncModel()
		if !strings.Contains(m.OperationErr, "前缀") || !strings.Contains(m.OperationErr, m.Key.KeyPrefix) {
			t.Fatalf("prefix mismatch opErr wrong: %q", m.OperationErr)
		}
		if strings.Contains(m.OperationErr, bad) {
			t.Fatal("prefix mismatch opErr leaked input plaintext")
		}
		if _, err := pv.Get(context.Background(), "key-1"); !errors.Is(err, ports.ErrNoKeySecret) || len(jobs.jobs) != 0 {
			t.Fatalf("prefix mismatch must not write vault or queue IO: err=%v jobs=%d", err, len(jobs.jobs))
		}
		if !m.SecretMissing || m.RequestValid {
			t.Fatal("SecretMissing must remain true after prefix mismatch")
		}
	})

	t.Run("prefix only", func(t *testing.T) {
		h, pv, jobs := startB6MissingKey1(t)
		h.a.saveAgentSyncSecret(strings.TrimRight(h.a.agentSyncModel().Key.KeyPrefix, "*"))
		m := h.a.agentSyncModel()
		if !strings.Contains(m.OperationErr, "前缀") {
			t.Fatalf("prefix-only input must be rejected: opErr=%q", m.OperationErr)
		}
		if _, err := pv.Get(context.Background(), "key-1"); !errors.Is(err, ports.ErrNoKeySecret) || len(jobs.jobs) != 0 {
			t.Fatalf("prefix-only input must not write vault: err=%v jobs=%d", err, len(jobs.jobs))
		}
	})

	t.Run("blank input", func(t *testing.T) {
		for _, input := range []string{"", "   ", "\t\r\n", "fk-demo bad-space"} {
			h, pv, jobs := startB6MissingKey1(t)
			h.a.saveAgentSyncSecret(input)
			m := h.a.agentSyncModel()
			if m.OperationErr != "请输入该密钥的完整明文。" {
				t.Fatalf("blank/whitespace input %q opErr = %q", input, m.OperationErr)
			}
			if _, err := pv.Get(context.Background(), "key-1"); !errors.Is(err, ports.ErrNoKeySecret) || len(jobs.jobs) != 0 {
				t.Fatalf("blank/whitespace input must not write vault: input=%q err=%v", input, err)
			}
			if !m.SecretMissing {
				t.Fatal("SecretMissing must remain true after blank input")
			}
		}
	})

	t.Run("vault put error", func(t *testing.T) {
		h, pv, jobs := startB6MissingKey1(t)
		pv.putErr = errors.New("keychain backend unavailable")
		secret := strings.TrimRight(h.a.agentSyncModel().Key.KeyPrefix, "*") + "-put-fail-plain-123"
		h.a.saveAgentSyncSecret(secret)
		drainB6Jobs(t, h, jobs)

		m := h.a.agentSyncModel()
		if !strings.HasPrefix(m.OperationErr, "明文保存失败：") || strings.Contains(m.OperationErr, secret) {
			t.Fatalf("put failure opErr wrong: %q", m.OperationErr)
		}
		if avail, known := h.a.agentSyncPage.secretAvail["key-1"]; !known || avail {
			t.Fatalf("put failure must cache secretAvail=false: avail=%v known=%v", avail, known)
		}
		if !m.SecretMissing || m.RequestValid {
			t.Fatalf("SecretMissing must stay true after put failure: secretMissing=%v valid=%v", m.SecretMissing, m.RequestValid)
		}
		if strings.Contains(fmt.Sprint(m), secret) || strings.Contains(h.a.agentSyncPage.notice, secret) {
			t.Fatal("failed backfill plaintext leaked into model or notice")
		}
	})
}

func TestB6SaveAgentSyncSecretSurvivesLeaveAndReturn(t *testing.T) {
	h, pv, jobs := startB6MissingKey1(t)
	p := &h.a.agentSyncPage
	secret := strings.TrimRight(h.a.agentSyncModel().Key.KeyPrefix, "*") + "-leave-plain-456"
	h.a.saveAgentSyncSecret(secret)
	// 保存仍在途时离页再回页：回页因 busy 跳过目标 Inspect，完成回调必须补发。
	h.a.navigate(RouteOverview)
	h.a.navigate(RouteAgentSync)
	drainB6Jobs(t, h, jobs)

	if got, err := pv.Get(context.Background(), "key-1"); err != nil || got != secret {
		t.Fatalf("vault missing plaintext after in-flight leave: got=%q err=%v", got, err)
	}
	if avail, known := p.secretAvail["key-1"]; !known || !avail {
		t.Fatalf("completed save must flip cache even when it finished off-route: avail=%v known=%v", avail, known)
	}
	if p.saving || pBusy(p) {
		t.Fatalf("saving/busy must reset after completion: saving=%v busy=%q", p.saving, p.busy)
	}
	if p.targets[0].inspect.Status() != StatusReady {
		t.Fatalf("inspect skipped during saving must be re-issued: status=%v", p.targets[0].inspect.Status())
	}
	h.a.toggleAgentSyncModel("chat-g1", true)
	m := h.a.agentSyncModel()
	if m.SecretMissing || !m.RequestValid || !m.CanPlan {
		t.Fatalf("returning page must see backfilled secret: secretMissing=%v valid=%v canPlan=%v", m.SecretMissing, m.RequestValid, m.CanPlan)
	}
}

func TestB6SaveAgentSyncSecretGuardsOffRouteAndBusy(t *testing.T) {
	t.Run("off route", func(t *testing.T) {
		h, pv, jobs := startB6MissingKey1(t)
		secret := "fk-demo-offroute-plain-123"
		h.a.activeRoute = RouteOverview
		h.a.saveAgentSyncSecret(secret)
		if _, err := pv.Get(context.Background(), "key-1"); !errors.Is(err, ports.ErrNoKeySecret) {
			t.Fatalf("off-route save wrote vault: err=%v", err)
		}
		if len(jobs.jobs) != 0 || pBusy(&h.a.agentSyncPage) {
			t.Fatalf("off-route save queued background IO: jobs=%d busy=%q", len(jobs.jobs), h.a.agentSyncPage.busy)
		}
	})

	t.Run("busy", func(t *testing.T) {
		h, pv, jobs := startB6MissingKey1(t)
		secret := "fk-demo-busy-plain-123"
		h.a.agentSyncPage.busy = agentsync.BusyPlanning
		h.a.saveAgentSyncSecret(secret)
		if _, err := pv.Get(context.Background(), "key-1"); !errors.Is(err, ports.ErrNoKeySecret) {
			t.Fatalf("busy save wrote vault: err=%v", err)
		}
		if len(jobs.jobs) != 0 || h.a.agentSyncPage.busy != agentsync.BusyPlanning {
			t.Fatalf("busy save disturbed in-flight IO: jobs=%d busy=%q", len(jobs.jobs), h.a.agentSyncPage.busy)
		}
	})
}
