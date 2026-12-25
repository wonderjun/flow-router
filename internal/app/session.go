package app

import (
	"context"
	"errors"
	"time"

	"flow-router/internal/ports"
)

// 会话协调三条硬规则（docs/architecture.md §7）：
//  1. 调用绑定不可复用会话身份；令牌轮换不换身份，登出/新登录/失效会换身份。
//     迟到结果只可更新发起它的会话， dispatcher 回调在执行时再检查一次。
//  2. 刷新按会话身份+被拒令牌版本单飞：领跑前复核当前版本，已轮换就复用
//     最新对；原请求最多重试一次，新令牌对先 Save 成功再更新内存并重试。
//  3. 已尝试的刷新无论业务/网络/超时/无效对失败，都在重新开放入口前原子
//     失效对应身份/版本，由领导者清理旧持久化对并回登录页；清理使用新的
//     有界 ctx。等待者本地取消只退出，不清共享会话。
const (
	// portCallTimeout 单次端口或存储 I/O 的预算；显式上游 deadline 优先。
	portCallTimeout = 30 * time.Second
	// sessionLostNotice 刷新失败或轮换后仍未登录时展示。
	sessionLostNotice = "登录状态已失效，请重新登录"
	// restoreNotice 非认证恢复错误（Load/Me 网络等）展示，保留已存令牌对。
	restoreNotice = "无法恢复登录状态，请稍后重试"
	// saveNotice 登录/刷新令牌保存失败时展示。
	saveNotice = "无法保存登录状态，请重新登录"
)

var errSessionChanged = errors.New("会话身份已变化")

// tokenSaveError 区分轮换持久化失败与刷新传输失败，供登录页选择提示。
type tokenSaveError struct{ err error }

func (e *tokenSaveError) Error() string { return e.err.Error() }
func (e *tokenSaveError) Unwrap() error { return e.err }

// sessionSnapshot 是调用发起时绑定的身份与令牌快照。epoch 单调递增，
// 令牌字符串相同的不同账号也绝不会共享刷新结果；tokenVersion 标识同一
// 身份内实际发送/重试的令牌版本。
type sessionSnapshot struct {
	epoch        uint64
	tokenVersion uint64
	tokens       ports.Tokens
}

// refreshFlight 同一会话身份、同一被拒令牌版本的刷新单飞。领导者在外做
// IO，等待者 select done 或自己的 ctx，避免持锁等待网络，也避免新会话被
// 旧会话刷新阻塞。后一个版本不会误加入前一个版本的 flight。
type refreshFlight struct {
	done    chan struct{}
	version uint64
	tokens  ports.Tokens
	err     error
	waiters int // 已加入同一版本单飞的调用数（refreshMu 保护）
}

// boundedContext 为一次 IO 建立独立预算。已有显式 deadline 时沿用其上限，
// 但仍返回 cancel，调用方必须 defer；无 deadline 时使用端口默认预算。
func (a *App) boundedContext(parent context.Context) (context.Context, context.CancelFunc) {
	if _, ok := parent.Deadline(); ok {
		return context.WithCancel(parent)
	}
	return context.WithTimeout(parent, portCallTimeout)
}

// loadSession 读取主线程外允许触碰的令牌单元快照。
func (a *App) loadSession() (sessionSnapshot, bool) {
	a.tokMu.Lock()
	defer a.tokMu.Unlock()
	return sessionSnapshot{epoch: a.sessionEpoch, tokenVersion: a.tokenVersion, tokens: a.tok}, a.tokLoaded
}

// loadTokens 保留给测试与诊断读取当前令牌对。
func (a *App) loadTokens() (ports.Tokens, bool) {
	s, ok := a.loadSession()
	return s.tokens, ok
}

// takeSession 在一次 tokMu 操作内读取旧对并推进身份，避免后台失效与显式
// 登出并发时退出动作使用旧对，或旧清理误伤随后登录的新会话。
func (a *App) takeSession() (sessionSnapshot, bool, bool) {
	a.tokMu.Lock()
	defer a.tokMu.Unlock()
	snapshot := sessionSnapshot{epoch: a.sessionEpoch, tokenVersion: a.tokenVersion, tokens: a.tok}
	hasTokens := a.tokLoaded
	_, invalidated := a.invalidateSessionLocked(snapshot.epoch)
	return snapshot, hasTokens, invalidated
}

// currentEpoch 返回当前不可复用会话身份。
func (a *App) currentEpoch() uint64 {
	a.tokMu.Lock()
	defer a.tokMu.Unlock()
	return a.sessionEpoch
}

// sessionCurrent 判断调用/回调是否仍属于当前会话。
func (a *App) sessionCurrent(epoch uint64) bool {
	return a.currentEpoch() == epoch
}

// beginSession 在主线程预留一个新身份并清空内存令牌。它不等待任何 IO；
// 后续 Save/Clear 由 storeMu 与 durableEpoch 保证最终落盘归属。
func (a *App) beginSession() uint64 {
	a.tokMu.Lock()
	defer a.tokMu.Unlock()
	a.sessionEpoch++
	a.tok = ports.Tokens{}
	a.tokLoaded = false
	a.tokenVersion = 0
	return a.sessionEpoch
}

// adoptTokens 仅在身份未变化时采用已恢复的令牌（不重新持久化）。
func (a *App) adoptTokens(epoch uint64, t ports.Tokens) bool {
	a.tokMu.Lock()
	defer a.tokMu.Unlock()
	if epoch != a.sessionEpoch {
		return false
	}
	a.tok = t
	a.tokLoaded = true
	a.tokenVersion++
	return true
}

// storeTokens 在同一身份内更新内存令牌（测试预置与轮换辅助）。
func (a *App) storeTokens(t ports.Tokens) {
	a.tokMu.Lock()
	defer a.tokMu.Unlock()
	a.tok = t
	a.tokLoaded = true
	a.tokenVersion++
}

// clearTokens 清空当前内存令牌，不触碰持久化；生产清理走 invalidateSession。
func (a *App) clearTokens() {
	a.tokMu.Lock()
	defer a.tokMu.Unlock()
	a.tok = ports.Tokens{}
	a.tokLoaded = false
	a.tokenVersion = 0
}

// invalidateSession 原子地终结指定身份并返回匿名身份；旧身份无法再恢复。
func (a *App) invalidateSession(epoch uint64) (uint64, bool) {
	a.tokMu.Lock()
	defer a.tokMu.Unlock()
	return a.invalidateSessionLocked(epoch)
}

// invalidateSessionVersion 只终结指定身份与令牌版本，迟到旧版本的失败
// 不得清掉同一身份内已经轮换出的新对。
func (a *App) invalidateSessionVersion(epoch, version uint64) (uint64, bool) {
	a.tokMu.Lock()
	defer a.tokMu.Unlock()
	return a.invalidateSessionVersionLocked(epoch, version)
}

// invalidateSessionLocked 与 invalidateSessionVersionLocked 要求持有 tokMu。
func (a *App) invalidateSessionLocked(epoch uint64) (uint64, bool) {
	if epoch != a.sessionEpoch {
		return a.sessionEpoch, false
	}
	a.sessionEpoch++
	a.tok = ports.Tokens{}
	a.tokLoaded = false
	a.tokenVersion = 0
	// 本地文件 IO 的取消接缝只触碰独立 mutex，不读 UI 状态；身份在后台
	// 失效时也立即取消尚未提交的 Inspect/Plan/Pick/Apply。
	a.cancelAgentSyncIO()
	return a.sessionEpoch, true
}

func (a *App) invalidateSessionVersionLocked(epoch, version uint64) (uint64, bool) {
	if epoch != a.sessionEpoch || version != a.tokenVersion {
		return a.sessionEpoch, false
	}
	return a.invalidateSessionLocked(epoch)
}

// persistSession 串行保存令牌。storeMu 覆盖完整 Save，避免旧 Save 与新
// Clear 交叉覆盖；durableEpoch 是已完成存储操作的 owner，迟到 Clear 只能
// 清 <= 自己且不高于当前身份的内容，不能清掉更新账号的保存。
func (a *App) persistSession(ctx context.Context, epoch uint64, tokens ports.Tokens) error {
	a.storeMu.Lock()
	defer a.storeMu.Unlock()
	if !a.sessionCurrent(epoch) {
		return errSessionChanged
	}
	a.durableEpoch = epoch
	saveCtx, cancel := a.boundedContext(ctx)
	defer cancel()
	if err := a.tokens.Save(saveCtx, tokens); err != nil {
		return err
	}
	if !a.adoptTokens(epoch, tokens) {
		return errSessionChanged
	}
	return nil
}

// clearDurable 串行清理旧持久化对。新登录已 Save 时 owner 更新，旧清理
// 自动跳过；新登录刚开始但尚未 Save 时，旧清理仍可清掉上一个账号。
// 本方法只在后台调用，ctx 必须是新的有界上下文，不能复用已过期 refresh ctx。
func (a *App) clearDurable(ctx context.Context, epoch uint64) error {
	a.storeMu.Lock()
	defer a.storeMu.Unlock()
	if epoch > a.currentEpoch() || epoch < a.durableEpoch {
		return nil
	}
	a.durableEpoch = epoch
	clearCtx, cancel := a.boundedContext(ctx)
	defer cancel()
	return a.tokens.Clear(clearCtx)
}

// expireSession 终结当前身份、清旧持久化对并发布带提示的登录页。若期间
// 已换账号，则绝不清新会话或发布旧 UI；返回是否确实失效了指定身份。
func (a *App) expireSession(epoch uint64, notice string) bool {
	return a.expireSessionError(epoch, notice, "")
}

// expireSessionError 在同一匿名回调里重置 UI 并设置登录错误。新登录在
// 网关/Save 成功前失败时也必须走这里，不能因 epoch 已变化而留下旧持久化对。
func (a *App) expireSessionError(epoch uint64, notice, authErr string) bool {
	anonymousEpoch, ok := a.invalidateSession(epoch)
	if !ok {
		return false
	}
	a.finishExpiration(anonymousEpoch, epoch, notice, authErr)
	return true
}

// expireSessionVersion 只失效调用实际使用的令牌版本；同一身份已轮换到
// 更新版本时，迟到 401/刷新失败不清较新的对。
func (a *App) expireSessionVersion(epoch, version uint64, notice string) bool {
	anonymousEpoch, ok := a.invalidateSessionVersion(epoch, version)
	if !ok {
		return false
	}
	a.finishExpiration(anonymousEpoch, epoch, notice, "")
	return true
}

// finishExpiration 由已经原子失效身份的领导者/调用方负责清理与提示。
// call/动作只在后台执行；清理使用独立预算，不继承可能已过期的 ctx。
func (a *App) finishExpiration(anonymousEpoch, epoch uint64, notice, authErr string) {
	cleanupCtx, cancel := a.boundedContext(context.Background())
	_ = a.clearDurable(cleanupCtx, epoch)
	cancel()
	a.publishIf(anonymousEpoch, func() {
		a.resetToAnonymous()
		a.auth.Toast.Show(notice)
		a.auth.ServerError = authErr
	})
}

// call 捕获发起时身份；生产调用都在后台，所有结果仍须经 dispatcher 发布。
func (a *App) call(ctx context.Context, fn func(context.Context) error) error {
	snapshot, ok := a.loadSession()
	if !ok {
		return ports.ErrUnauthenticated
	}
	return a.callBound(ctx, snapshot, fn)
}

// callBound 执行绑定身份的调用：首次失败 ⇒ 按身份+被拒版本单飞刷新 ⇒ Save
// ⇒ 用当时同身份最新对重试一次。首次/重试记住实际发送的版本，迟到旧版本
// 的 401 不得失效较新的对；等待者本地取消只退出，不清共享会话。
func (a *App) callBound(ctx context.Context, snapshot sessionSnapshot, fn func(context.Context) error) error {
	cur, loaded := a.loadSession()
	if !loaded || cur.epoch != snapshot.epoch {
		return ports.ErrUnauthenticated
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	firstVersion := cur.tokenVersion
	firstCtx, cancelFirst := a.boundedContext(ctx)
	err := fn(ports.WithAccessToken(firstCtx, cur.tokens.Token))
	cancelFirst()
	if !ports.IsUnauthenticated(err) {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !a.sessionCurrent(snapshot.epoch) {
		return ports.ErrUnauthenticated
	}

	_, refreshErr := a.refreshVersion(ctx, snapshot.epoch, firstVersion)
	if refreshErr != nil {
		// 等待者自己的取消不是共享刷新失败，绝不触发会话清理。
		if ctx.Err() != nil {
			return ctx.Err()
		}
		notice := sessionLostNotice
		var saveErr *tokenSaveError
		if errors.As(refreshErr, &saveErr) {
			notice = saveNotice
		}
		// 领导者已在重新开放 flight 前原子失效对应版本；这里对等待者
		// 是幂等兜底，并且不会清掉同一身份内较新的令牌版本。
		a.expireSessionVersion(snapshot.epoch, firstVersion, notice)
		return refreshErr
	}
	cur, loaded = a.loadSession()
	if !loaded || cur.epoch != snapshot.epoch {
		return ports.ErrUnauthenticated
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	retryVersion := cur.tokenVersion
	retryCtx, cancelRetry := a.boundedContext(ctx)
	err = fn(ports.WithAccessToken(retryCtx, cur.tokens.Token))
	cancelRetry()
	if ports.IsUnauthenticated(err) {
		a.expireSessionVersion(snapshot.epoch, retryVersion, sessionLostNotice)
	}
	return err
}

// refresh 保留按刷新令牌定位当前版本的入口；令牌已轮换或身份变化时
// fail closed，绝不拿调用方快照里的旧 R0 刷新当前会话。
func (a *App) refresh(ctx context.Context, epoch uint64, refreshToken string) (ports.Tokens, error) {
	a.refreshMu.Lock()
	cur, loaded := a.loadSession()
	if !loaded || cur.epoch != epoch || cur.tokens.RefreshToken != refreshToken {
		a.refreshMu.Unlock()
		return ports.Tokens{}, ports.ErrUnauthenticated
	}
	version := cur.tokenVersion
	a.refreshMu.Unlock()
	return a.refreshVersion(ctx, epoch, version)
}

// refreshVersion 对同一 epoch 的被拒版本单飞；不同账号的刷新互不阻塞。
// 每次在 refreshMu 内复核当前身份与版本：已经轮换就复用最新对，后续版本
// 不会误加入前一个版本的 flight。刷新与 Save 各自使用独立有界预算。
func (a *App) refreshVersion(ctx context.Context, epoch, rejectedVersion uint64) (ports.Tokens, error) {
	for {
		if err := ctx.Err(); err != nil {
			return ports.Tokens{}, err
		}
		a.refreshMu.Lock()
		cur, loaded := a.loadSession()
		if !loaded || cur.epoch != epoch {
			a.refreshMu.Unlock()
			return ports.Tokens{}, ports.ErrUnauthenticated
		}
		if cur.tokenVersion != rejectedVersion {
			a.refreshMu.Unlock()
			return cur.tokens, nil
		}
		if a.refreshFlights == nil {
			a.refreshFlights = make(map[uint64]*refreshFlight)
		}
		if flight := a.refreshFlights[epoch]; flight != nil {
			if flight.version == rejectedVersion {
				flight.waiters++
			}
			a.refreshMu.Unlock()
			if !waitRefreshFlight(ctx, flight) {
				return ports.Tokens{}, ctx.Err()
			}
			if flight.err != nil {
				return flight.tokens, flight.err
			}
			// 成功后循环复核；若又有更新版本完成 Save，重试使用最新对。
			continue
		}
		flight := &refreshFlight{done: make(chan struct{}), version: rejectedVersion}
		a.refreshFlights[epoch] = flight
		refreshToken := cur.tokens.RefreshToken
		a.refreshMu.Unlock()

		fresh, err := a.runRefresh(ctx, epoch, refreshToken)
		var anonymousEpoch uint64
		var invalidated bool
		a.refreshMu.Lock()
		if err != nil {
			// 失效必须发生在删除/关闭 flight 之前，阻止旧 R0 在失败窗口
			// 重新进入。只终结仍持有该被拒版本的会话身份。
			a.tokMu.Lock()
			anonymousEpoch, invalidated = a.invalidateSessionVersionLocked(epoch, rejectedVersion)
			a.tokMu.Unlock()
		}
		flight.tokens, flight.err = fresh, err
		if a.refreshFlights[epoch] == flight {
			delete(a.refreshFlights, epoch)
		}
		close(flight.done)
		a.refreshMu.Unlock()

		if invalidated {
			notice := sessionLostNotice
			var saveErr *tokenSaveError
			if errors.As(err, &saveErr) {
				notice = saveNotice
			}
			// 只有实际领导者负责持久化清理与提示；等待者只读取结果。
			a.finishExpiration(anonymousEpoch, epoch, notice, "")
		}
		return fresh, err
	}
}

// waitRefreshFlight 等待共享刷新；ctx 同时取消时优先采用已完成结果。
func waitRefreshFlight(ctx context.Context, flight *refreshFlight) bool {
	select {
	case <-flight.done:
		return true
	case <-ctx.Done():
		select {
		case <-flight.done:
			return true
		default:
			return false
		}
	}
}

// runRefresh 是刷新领导者：只尝试一次 Refresh，完整令牌对先 Save 成功。
func (a *App) runRefresh(ctx context.Context, epoch uint64, refreshToken string) (ports.Tokens, error) {
	refreshCtx, cancel := a.boundedContext(ctx)
	fresh, err := a.gateway.Refresh(refreshCtx, refreshToken)
	cancel()
	if err != nil {
		return ports.Tokens{}, err
	}
	if fresh.Token == "" || fresh.RefreshToken == "" {
		return ports.Tokens{}, ports.NewUnauthenticatedError(0, "刷新返回令牌对不完整", "")
	}
	saveCtx, cancelSave := a.boundedContext(ctx)
	err = a.persistSession(saveCtx, epoch, fresh)
	cancelSave()
	if err != nil {
		if errors.Is(err, errSessionChanged) {
			return ports.Tokens{}, ports.ErrUnauthenticated
		}
		return ports.Tokens{}, &tokenSaveError{err: err}
	}
	return fresh, nil
}
