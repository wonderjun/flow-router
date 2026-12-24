package app

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"flow-router/internal/domain/member"
	"flow-router/internal/ports"
)

// TestCallRefreshesOnceAndRetriesOnce 首次未登录 ⇒ 恰好一次刷新 + 恰好一次重试。
func TestCallRefreshesOnceAndRetriesOnce(t *testing.T) {
	h := newHarness(t)
	h.withSaveRecorder()
	h.a.storeTokens(h.tokens)
	attempts := 0
	err := h.a.call(context.Background(), func(ctx context.Context) error {
		attempts++
		if attempts == 1 {
			return ports.NewUnauthenticatedError(5004, "访问令牌无效", "")
		}
		if ports.AccessTokenFrom(ctx) == h.tokens.Token {
			t.Fatal("重试应携带新访问令牌")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("call 应成功, err = %v", err)
	}
	if attempts != 2 {
		t.Fatalf("原调用应恰好 2 次（初次+重试）, got %d", attempts)
	}
	assertCounts(t, h.calls, map[string]int{"refresh": 1, "save": 1})
}

// TestCallOrderSaveBeforeRetry Save（持久化）必须发生在重试调用之前
// （call 记录顺序里 save 出现在第二次 fn 之前）。
func TestCallOrderSaveBeforeRetry(t *testing.T) {
	h := newHarness(t)
	h.withSaveRecorder()
	h.a.storeTokens(h.tokens)
	sawRetry := false
	err := h.a.call(context.Background(), func(ctx context.Context) error {
		if ports.AccessTokenFrom(ctx) != h.tokens.Token {
			// 重试：此刻 save 必须已发生。
			sawRetry = true
			for _, c := range h.calls {
				if c == "save" {
					return nil
				}
			}
			t.Fatal("重试发起前 save 必须已发生（先持久化再重试）")
		}
		return ports.NewUnauthenticatedError(5004, "访问令牌无效", "")
	})
	if err != nil {
		t.Fatalf("call 应成功, err = %v", err)
	}
	if !sawRetry {
		t.Fatal("未观察到重试")
	}
}

// TestCallConcurrentSingleFlight 两个并发 call 同时未登录 ⇒ 总共恰好一次
// Refresh，两个调用都以新令牌重试成功。闸门确保第二个调用已进入单飞等待，
// 不依赖 goroutine 调度或 sleep。
func TestCallConcurrentSingleFlight(t *testing.T) {
	h := newHarness(t)
	h.a.storeTokens(h.tokens)
	epoch := h.a.currentEpoch()
	initial := make(chan struct{}, 2)
	releaseInitial := make(chan struct{})
	refreshStarted, releaseRefresh := make(chan struct{}), make(chan struct{})
	var refreshes atomic.Int32
	h.gw.RefreshFunc = func(_ context.Context, _ string) (ports.Tokens, error) {
		refreshes.Add(1)
		close(refreshStarted)
		<-releaseRefresh
		return h.tokens2, nil
	}
	// 先压住单飞锁，确保两个调用都完成首次 401 后才竞争刷新。
	h.a.refreshMu.Lock()
	var wg sync.WaitGroup
	results := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = h.a.call(context.Background(), func(ctx context.Context) error {
				if ports.AccessTokenFrom(ctx) == h.tokens.Token {
					initial <- struct{}{}
					<-releaseInitial
					return ports.NewUnauthenticatedError(5004, "访问令牌无效", "")
				}
				return nil
			})
		}(i)
	}
	waitSignal(t, initial, "第一个调用 401")
	waitSignal(t, initial, "第二个调用 401")
	close(releaseInitial)
	h.a.refreshMu.Unlock()
	waitSignal(t, refreshStarted, "单飞刷新")
	// 单飞领导者不持锁做 IO；等另一调用明确加入 flight，不靠调度猜测。
	waitForRefreshWaiters(t, h.a, epoch, 1)
	close(releaseRefresh)
	wg.Wait()
	for i, err := range results {
		if err != nil {
			t.Fatalf("call[%d] 应成功, err = %v", i, err)
		}
	}
	if got := refreshes.Load(); got != 1 {
		t.Fatalf("Refresh 次数 = %d, want 1", got)
	}
}

// TestLate401ReusesRotatedPair 第二个请求的 T0 401 在首轮刷新完成后才释放；
// 它必须复用已保存的 T1，不能拿旧 R0 再刷新一次。
func TestLate401ReusesRotatedPair(t *testing.T) {
	h := newHarness(t)
	h.a.storeTokens(h.tokens)
	secondInitial, releaseSecond := make(chan struct{}), make(chan struct{})
	secondRetry := make(chan string, 1)
	refreshTokens := make(chan string, 2)
	var refreshes atomic.Int32
	h.gw.RefreshFunc = func(_ context.Context, refresh string) (ports.Tokens, error) {
		refreshes.Add(1)
		refreshTokens <- refresh
		return h.tokens2, nil
	}
	secondResult := make(chan error, 1)
	go func() {
		secondResult <- h.a.call(context.Background(), func(ctx context.Context) error {
			if ports.AccessTokenFrom(ctx) == h.tokens.Token {
				close(secondInitial)
				<-releaseSecond
				return ports.NewUnauthenticatedError(5004, "迟到的 T0 401", "")
			}
			secondRetry <- ports.AccessTokenFrom(ctx)
			return nil
		})
	}()
	waitSignal(t, secondInitial, "第二个请求压住 T0 401")

	if err := h.a.call(context.Background(), func(ctx context.Context) error {
		if ports.AccessTokenFrom(ctx) == h.tokens.Token {
			return ports.NewUnauthenticatedError(5004, "T0 过期", "")
		}
		return nil
	}); err != nil {
		t.Fatalf("首个请求应刷新并重试成功: %v", err)
	}
	close(releaseSecond)
	if err := waitCall(t, secondResult); err != nil {
		t.Fatalf("迟到请求应复用 T1 重试成功: %v", err)
	}
	if got := refreshes.Load(); got != 1 {
		t.Fatalf("Refresh 次数 = %d, want 1", got)
	}
	if got := <-refreshTokens; got != h.tokens.RefreshToken {
		t.Fatalf("Refresh 使用了错误令牌: %q", got)
	}
	if got := <-secondRetry; got != h.tokens2.Token {
		t.Fatalf("第二个请求重试令牌 = %q, want T1 %q", got, h.tokens2.Token)
	}
}

// TestCanceledRefreshWaiterKeepsSharedSession 等待方取消只退出自身调用，
// 领导者仍完成 Save/T1，不能因等待方的 ctx 取消失效共享会话。
func TestCanceledRefreshWaiterKeepsSharedSession(t *testing.T) {
	h := newHarness(t)
	h.withSaveRecorder()
	h.a.storeTokens(h.tokens)
	epoch := h.a.currentEpoch()
	refreshStarted, releaseRefresh := make(chan struct{}), make(chan struct{})
	var refreshes atomic.Int32
	h.gw.RefreshFunc = func(context.Context, string) (ports.Tokens, error) {
		refreshes.Add(1)
		close(refreshStarted)
		<-releaseRefresh
		return h.tokens2, nil
	}
	leaderResult := make(chan error, 1)
	go func() {
		leaderResult <- h.a.call(context.Background(), func(ctx context.Context) error {
			if ports.AccessTokenFrom(ctx) == h.tokens.Token {
				return ports.NewUnauthenticatedError(5004, "expired", "")
			}
			return nil
		})
	}()
	waitSignal(t, refreshStarted, "领导者刷新")

	waiterCtx, cancelWaiter := context.WithCancel(context.Background())
	defer cancelWaiter()
	waiterResult := make(chan error, 1)
	go func() {
		waiterResult <- h.a.call(waiterCtx, func(context.Context) error {
			return ports.NewUnauthenticatedError(5004, "expired", "")
		})
	}()
	waitForRefreshWaiters(t, h.a, epoch, 1)
	cancelWaiter()
	if err := waitCall(t, waiterResult); !errors.Is(err, context.Canceled) {
		t.Fatalf("等待方取消应返回 context.Canceled, got %v", err)
	}
	if !h.a.sessionCurrent(epoch) {
		t.Fatal("等待方取消不得失效共享会话")
	}
	if got, ok := h.a.loadTokens(); !ok || got != h.tokens {
		t.Fatalf("等待方取消清掉了旧对: tokens=%+v loaded=%v", got, ok)
	}

	close(releaseRefresh)
	if err := waitCall(t, leaderResult); err != nil {
		t.Fatalf("领导者不应受等待方取消影响: %v", err)
	}
	if got, ok := h.a.loadTokens(); !ok || got != h.tokens2 {
		t.Fatalf("领导者应保存并采用 T1: tokens=%+v loaded=%v", got, ok)
	}
	if refreshes.Load() != 1 || countOf(h.calls, "save") != 1 {
		t.Fatalf("refresh=%d save=%d calls=%v", refreshes.Load(), countOf(h.calls, "save"), h.calls)
	}
}

// TestRefreshFailureClosesEntryBeforeCleanup 失败领导者在关闭 flight 前原子
// 失效身份/版本；并发等待者与紧贴 done 的重入都不能触发第二次 Refresh。
func TestRefreshFailureClosesEntryBeforeCleanup(t *testing.T) {
	for _, tc := range []struct {
		name        string
		saveFailure bool
		notice      string
	}{
		{"refresh failure", false, sessionLostNotice},
		{"save failure", true, saveNotice},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			if err := h.store.Save(context.Background(), h.tokens); err != nil {
				t.Fatal(err)
			}
			h.a.storeTokens(h.tokens)
			epoch := h.a.currentEpoch()
			refreshStarted, releaseRefresh := make(chan struct{}), make(chan struct{})
			wantSaveErr := errors.New("keychain unavailable")
			var refreshes, saves, clears atomic.Int32
			h.gw.RefreshFunc = func(context.Context, string) (ports.Tokens, error) {
				if refreshes.Add(1) == 1 {
					close(refreshStarted)
				}
				<-releaseRefresh
				if tc.saveFailure {
					return h.tokens2, nil
				}
				return ports.Tokens{}, ports.NewUnavailableError(errors.New("refresh failed"))
			}
			h.a.tokens = tokenStoreHooks{TokenStore: h.store,
				save: func(ctx context.Context, tokens ports.Tokens) error {
					saves.Add(1)
					if tc.saveFailure {
						return wantSaveErr
					}
					return h.store.Save(ctx, tokens)
				},
				clear: func(ctx context.Context) error {
					clears.Add(1)
					return h.store.Clear(ctx)
				},
			}
			leaderResult := make(chan error, 1)
			go func() {
				leaderResult <- h.a.call(context.Background(), func(context.Context) error {
					return ports.NewUnauthenticatedError(5004, "expired", "")
				})
			}()
			waitSignal(t, refreshStarted, "失败刷新在途")
			waiterResult := make(chan error, 1)
			go func() {
				waiterResult <- h.a.call(context.Background(), func(context.Context) error {
					return ports.NewUnauthenticatedError(5004, "expired", "")
				})
			}()
			flight := waitForRefreshWaiters(t, h.a, epoch, 1)
			reentryResult := make(chan error, 1)
			go func() {
				<-flight.done
				_, err := h.a.refresh(context.Background(), epoch, h.tokens.RefreshToken)
				reentryResult <- err
			}()

			close(releaseRefresh)
			if err := waitCall(t, leaderResult); err == nil {
				t.Fatal("刷新/Save 失败应返回错误")
			}
			if err := waitCall(t, waiterResult); err == nil {
				t.Fatal("等待者应收到共享失败")
			}
			if err := waitCall(t, reentryResult); !errors.Is(err, ports.ErrUnauthenticated) {
				t.Fatalf("失败后重入应被原子失效拦住, got %v", err)
			}
			if refreshes.Load() != 1 || clears.Load() != 1 {
				t.Fatalf("refresh=%d clear=%d, want 各 1", refreshes.Load(), clears.Load())
			}
			wantSaves := int32(0)
			if tc.saveFailure {
				wantSaves = 1
			}
			if saves.Load() != wantSaves {
				t.Fatalf("Save 次数 = %d, want %d", saves.Load(), wantSaves)
			}
			h.runAll()
			if h.a.phase != PhaseAnonymous || !h.tt.HasText(tc.notice) {
				t.Fatalf("失败提示/匿名态错误: phase=%v texts=%q", h.a.phase, h.tt.Texts())
			}
			if _, err := h.store.Load(context.Background()); !errors.Is(err, ports.ErrNoSession) {
				t.Fatalf("失败后旧持久化对应已清空, err=%v", err)
			}
		})
	}
}

// TestLateRetry401DoesNotClearNewerPair T1 重试在途时另一请求已轮换到 T2；
// 迟到的 T1 401 只能返回错误，不得清掉较新的 T2。
func TestLateRetry401DoesNotClearNewerPair(t *testing.T) {
	h := newHarness(t)
	h.a.storeTokens(h.tokens)
	epoch := h.a.currentEpoch()
	tokens3 := ports.Tokens{Token: "at-rotated-again", RefreshToken: "rt-rotated-again"}
	retryStarted, releaseRetry := make(chan struct{}), make(chan struct{})
	h.gw.RefreshFunc = func(_ context.Context, refresh string) (ports.Tokens, error) {
		if refresh == h.tokens.RefreshToken {
			return h.tokens2, nil
		}
		if refresh == h.tokens2.RefreshToken {
			return tokens3, nil
		}
		return ports.Tokens{}, errors.New("unexpected refresh token")
	}
	lateResult := make(chan error, 1)
	go func() {
		lateResult <- h.a.call(context.Background(), func(ctx context.Context) error {
			switch ports.AccessTokenFrom(ctx) {
			case h.tokens.Token:
				return ports.NewUnauthenticatedError(5004, "T0 expired", "")
			case h.tokens2.Token:
				close(retryStarted)
				<-releaseRetry
				return ports.NewUnauthenticatedError(5004, "late T1 401", "")
			default:
				return nil
			}
		})
	}()
	waitSignal(t, retryStarted, "T1 重试在途")
	if err := h.a.call(context.Background(), func(ctx context.Context) error {
		if ports.AccessTokenFrom(ctx) == h.tokens2.Token {
			return ports.NewUnauthenticatedError(5004, "T1 expired", "")
		}
		return nil
	}); err != nil {
		t.Fatalf("另一请求应轮换到 T2 并成功: %v", err)
	}
	close(releaseRetry)
	if err := waitCall(t, lateResult); !ports.IsUnauthenticated(err) {
		t.Fatalf("迟到 T1 重试应返回未登录错误, got %v", err)
	}
	if !h.a.sessionCurrent(epoch) {
		t.Fatal("迟到 T1 401 不得失效已轮换的会话身份")
	}
	if got, ok := h.a.loadTokens(); !ok || got != tokens3 {
		t.Fatalf("较新 T2 被旧 401 清掉: tokens=%+v loaded=%v", got, ok)
	}
	if got, err := h.store.Load(context.Background()); err != nil || got != tokens3 {
		t.Fatalf("较新 T2 持久化被破坏: tokens=%+v err=%v", got, err)
	}
}

// TestCallRefreshFailureClearsSession 刷新失败（网络错误）⇒ 主线程回匿名 +
// 存储清空；绝不带旧刷新令牌二次刷新。
func TestCallRefreshFailureClearsSession(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	h.gw.RefreshFunc = func(_ context.Context, _ string) (ports.Tokens, error) {
		h.calls = append(h.calls, "refresh")
		return ports.Tokens{}, ports.NewUnavailableError(errors.New("timeout"))
	}
	err := h.a.call(context.Background(), func(ctx context.Context) error {
		// Me 失败为未登录类（模拟令牌已被服务端收缴）。
		return ports.NewUnauthenticatedError(5004, "访问令牌无效", "")
	})
	if err == nil {
		t.Fatal("刷新失败应返回错误")
	}
	h.runAll()
	if h.a.phase != PhaseAnonymous {
		t.Fatalf("刷新失败后 phase = %v, want anonymous", h.a.phase)
	}
	if _, lerr := h.store.Load(context.Background()); !errors.Is(lerr, ports.ErrNoSession) {
		t.Fatalf("刷新失败应清空存储, err = %v", lerr)
	}
	if got := countOf(h.calls, "refresh"); got != 1 {
		t.Fatalf("应恰好一次刷新, refresh 次数 = %d (calls %v)", got, h.calls)
	}
	if !h.tt.HasText("登录状态已失效，请重新登录") {
		t.Fatalf("失效提示缺失, texts %q", h.tt.Texts())
	}
}

// TestCallNoTokensFails 无令牌时 call 直接返回 ErrUnauthenticated 且不执行 fn。
func TestCallNoTokensFails(t *testing.T) {
	h := newHarness(t)
	called := false
	err := h.a.call(context.Background(), func(_ context.Context) error {
		called = true
		return nil
	})
	if !errors.Is(err, ports.ErrUnauthenticated) {
		t.Fatalf("err = %v, want ErrUnauthenticated", err)
	}
	if called {
		t.Fatal("无令牌不应执行 fn")
	}
}

// TestCallNonUnauthErrorPassthrough 业务/网络错误原样透传，不触发刷新。
func TestCallNonUnauthErrorPassthrough(t *testing.T) {
	h := newHarness(t)
	h.a.storeTokens(h.tokens)
	want := ports.NewBusinessError(1002, "用户名或密码错误", "")
	err := h.a.call(context.Background(), func(_ context.Context) error { return want })
	if !errors.Is(err, want) {
		t.Fatalf("业务错误应透传, got %v", err)
	}
	if got := countOf(h.calls, "refresh"); got != 0 {
		t.Fatalf("业务错误不应触发刷新, refresh = %d", got)
	}
}

// TestCallTimeout 每次端口调用带 30 秒超时（call 内 ctx 有 deadline）。
func TestCallTimeout(t *testing.T) {
	h := newHarness(t)
	h.a.storeTokens(h.tokens)
	var deadline time.Time
	err := h.a.call(context.Background(), func(ctx context.Context) error {
		d, ok := ctx.Deadline()
		deadline = d
		if !ok {
			t.Fatal("call 应为端口调用注入 deadline")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("call 应成功, err = %v", err)
	}
	if until := time.Until(deadline); until > 31*time.Second {
		t.Fatalf("deadline 超过 30s: %v", until)
	}
}

// TestStaleLoadDropped 更早发起的加载，其结果在新加载开始后被丢弃。
// 等待的是 dispatcher 已收到发布，不是仅等待 fetch 返回。
func TestStaleLoadDropped(t *testing.T) {
	h := newHarness(t)
	h.a.phase = PhaseAuthenticated
	h.a.storeTokens(h.tokens)
	st := &Loaded[string]{}
	h.a.track(st)
	published := make(chan struct{}, 2)
	h.a.dispatch = notifyingDispatcher{Dispatcher: h.disp, published: published}
	// 真异步：Load 的 fetch 在 goroutine 里跑。
	h.a.async = func(fn func()) { go fn() }
	gate := make(chan string, 1)
	Load(h.a, st, func(_ context.Context) (string, error) {
		return <-gate, nil
	})
	if st.Status() != StatusLoading {
		t.Fatalf("加载中状态 = %v", st.Status())
	}
	// 第二次加载立即完成；等其发布真正进入 dispatcher 队列。
	Load(h.a, st, func(_ context.Context) (string, error) {
		return "second", nil
	})
	waitSignal(t, published, "第二次加载发布")
	h.runAll()
	if got := st.Data(); got != "second" || st.Status() != StatusReady {
		t.Fatalf("新加载应生效: status=%v data=%q", st.Status(), st.Data())
	}
	// 第一次加载的结果此刻到达 ⇒ 世代号过期 ⇒ 丢弃。
	gate <- "stale-first"
	waitSignal(t, published, "第一次加载迟到发布")
	h.runAll()
	if got := st.Data(); got != "second" {
		t.Fatalf("过期结果应被丢弃, data = %q", got)
	}
}

// TestLateAuthFailureDoesNotUseNewSession 旧调用迟到 401 时，即使新账号
// 已持有凭据，也绝不能刷新或重试新账号。
func TestLateAuthFailureDoesNotUseNewSession(t *testing.T) {
	h := newHarness(t)
	oldEpoch := h.a.beginSession()
	h.a.adoptTokens(oldEpoch, h.tokens)
	started, release := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- h.a.callBound(context.Background(), sessionSnapshot{epoch: oldEpoch, tokens: h.tokens}, func(context.Context) error {
			close(started)
			<-release
			return ports.NewUnauthenticatedError(5004, "旧访问令牌无效", "")
		})
	}()
	waitSignal(t, started, "旧调用进入 fn")

	newTokens := ports.Tokens{Token: "at-new", RefreshToken: "rt-new"}
	newEpoch := h.a.beginSession()
	if err := h.store.Save(context.Background(), newTokens); err != nil {
		t.Fatal(err)
	}
	h.a.adoptTokens(newEpoch, newTokens)
	var refreshes atomic.Int32
	h.gw.RefreshFunc = func(context.Context, string) (ports.Tokens, error) {
		refreshes.Add(1)
		return h.tokens2, nil
	}
	close(release)
	if err := waitCall(t, result); !errors.Is(err, ports.ErrUnauthenticated) {
		t.Fatalf("旧调用应被丢弃, err = %v", err)
	}
	if refreshes.Load() != 0 {
		t.Fatal("旧会话迟到 401 不得触发刷新")
	}
	got, ok := h.a.loadTokens()
	if !ok || got != newTokens || !h.a.sessionCurrent(newEpoch) {
		t.Fatalf("新会话被旧调用覆盖: tokens=%+v loaded=%v", got, ok)
	}
}

// TestLateRefreshCannotSaveOrClearNewSession 旧会话刷新在途时新账号已保存；
// 旧 refresh 无论成功还是失败，都不得保存旧轮换对或清掉新账号。
func TestLateRefreshCannotSaveOrClearNewSession(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "success"
		if fail {
			name = "failure"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			oldEpoch := h.a.beginSession()
			h.a.adoptTokens(oldEpoch, h.tokens)
			if err := h.store.Save(context.Background(), h.tokens); err != nil {
				t.Fatal(err)
			}
			var saves, clears atomic.Int32
			h.a.tokens = tokenStoreHooks{TokenStore: h.store,
				save: func(ctx context.Context, tokens ports.Tokens) error {
					saves.Add(1)
					return h.store.Save(ctx, tokens)
				},
				clear: func(ctx context.Context) error {
					clears.Add(1)
					return h.store.Clear(ctx)
				},
			}
			started, release := make(chan struct{}), make(chan struct{})
			h.gw.RefreshFunc = func(context.Context, string) (ports.Tokens, error) {
				close(started)
				<-release
				if fail {
					return ports.Tokens{}, ports.NewUnavailableError(errors.New("old refresh failed"))
				}
				return h.tokens2, nil
			}
			result := make(chan error, 1)
			go func() {
				result <- h.a.callBound(context.Background(), sessionSnapshot{epoch: oldEpoch, tokens: h.tokens}, func(context.Context) error {
					return ports.NewUnauthenticatedError(5004, "expired", "")
				})
			}()
			waitSignal(t, started, "旧 refresh 进入网关")

			newTokens := ports.Tokens{Token: "at-new", RefreshToken: "rt-new"}
			newEpoch := h.a.beginSession()
			if err := h.store.Save(context.Background(), newTokens); err != nil {
				t.Fatal(err)
			}
			h.a.adoptTokens(newEpoch, newTokens)
			close(release)
			if err := waitCall(t, result); err == nil {
				t.Fatal("旧会话刷新结果不应成功")
			}
			if saves.Load() != 0 || clears.Load() != 0 {
				t.Fatalf("旧刷新触及新存储: saves=%d clears=%d", saves.Load(), clears.Load())
			}
			persisted, err := h.store.Load(context.Background())
			if err != nil || persisted != newTokens {
				t.Fatalf("新账号持久化被破坏: tokens=%+v err=%v", persisted, err)
			}
		})
	}
}

// TestLogoutReturnsWhileRefreshInFlight 登出不能等在途刷新；UI 立即匿名，
// 旧刷新随后完成也只能保持持久化为空。
func TestLogoutReturnsWhileRefreshInFlight(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	st := &Loaded[string]{status: StatusReady, data: "old"}
	h.a.track(st)
	started, release := make(chan struct{}), make(chan struct{})
	cleared := make(chan struct{})
	h.a.tokens = tokenStoreHooks{TokenStore: h.store, clear: func(ctx context.Context) error {
		err := h.store.Clear(ctx)
		close(cleared)
		return err
	}}
	h.gw.RefreshFunc = func(context.Context, string) (ports.Tokens, error) {
		close(started)
		<-release
		return h.tokens2, nil
	}
	h.a.async = func(fn func()) { go fn() }
	result := make(chan error, 1)
	go func() {
		result <- h.a.call(context.Background(), func(context.Context) error {
			return ports.NewUnauthenticatedError(5004, "expired", "")
		})
	}()
	waitSignal(t, started, "refresh 在途")
	returned := make(chan struct{})
	go func() {
		h.a.Logout()
		close(returned)
	}()
	waitSignal(t, returned, "Logout 返回")
	if h.a.phase != PhaseAnonymous || h.a.profile.UserName != "" || st.Status() != StatusIdle {
		t.Fatalf("登出未立即清 UI: phase=%v profile=%+v st=%+v", h.a.phase, h.a.profile, st)
	}
	h.tt.Frame()
	if !h.tt.HasText("登录 Flow 会员") {
		t.Fatalf("登出后未立即回登录页: %q", h.tt.Texts())
	}
	close(release)
	_ = waitCall(t, result)
	waitSignal(t, cleared, "登出清理")
	if _, err := h.store.Load(context.Background()); !errors.Is(err, ports.ErrNoSession) {
		t.Fatalf("旧刷新完成后仍应无持久化会话, err=%v", err)
	}
}

// TestLogoutDuringTokenSaveThenNewLogin Save 在途时登出立即返回；旧 Save
// 释放后，无论 Clear/Save 调度顺序如何，新登录都必须成为最终持久化 owner。
func TestLogoutDuringTokenSaveThenNewLogin(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	oldSaveStarted, releaseOldSave := make(chan struct{}), make(chan struct{})
	newSaveStarted := make(chan struct{})
	h.a.tokens = tokenStoreHooks{TokenStore: h.store, save: func(ctx context.Context, tokens ports.Tokens) error {
		if tokens == h.tokens2 {
			close(oldSaveStarted)
			<-releaseOldSave
		}
		if tokens.Token == "at-new-login" {
			close(newSaveStarted)
		}
		return h.store.Save(ctx, tokens)
	}}
	h.gw.RefreshFunc = func(context.Context, string) (ports.Tokens, error) { return h.tokens2, nil }
	h.a.async = func(fn func()) { go fn() }
	oldResult := make(chan error, 1)
	go func() {
		oldResult <- h.a.call(context.Background(), func(context.Context) error {
			return ports.NewUnauthenticatedError(5004, "expired", "")
		})
	}()
	waitSignal(t, oldSaveStarted, "旧轮换 Save 在途")
	returned := make(chan struct{})
	go func() {
		h.a.Logout()
		close(returned)
	}()
	waitSignal(t, returned, "Save 在途时 Logout 返回")
	if h.a.phase != PhaseAnonymous {
		t.Fatal("Save 在途时登出应立即回匿名")
	}

	newTokens := ports.Tokens{Token: "at-new-login", RefreshToken: "rt-new-login"}
	h.gw.LoginFunc = func(context.Context, member.LoginInput) (ports.Tokens, error) { return newTokens, nil }
	h.gw.MeFunc = func(context.Context) (member.Profile, error) {
		return member.Profile{UserID: "new", UserName: "new-account"}, nil
	}
	published := make(chan struct{}, 1)
	h.a.dispatch = notifyingDispatcher{Dispatcher: h.disp, published: published}
	h.a.Login("new-account", "{{SECRET_7ay74bie}}")
	close(releaseOldSave)
	waitSignal(t, newSaveStarted, "新登录 Save")
	waitSignal(t, published, "新登录 UI 发布")
	h.runAll()
	_ = waitCall(t, oldResult)
	if h.a.phase != PhaseAuthenticated || h.a.profile.UserName != "new-account" {
		t.Fatalf("新登录未进入外壳: phase=%v profile=%+v", h.a.phase, h.a.profile)
	}
	persisted, err := h.store.Load(context.Background())
	if err != nil || persisted != newTokens {
		t.Fatalf("最终持久化应为新账号: tokens=%+v err=%v", persisted, err)
	}
}

// TestBlockedRemoteLogoutDoesNotBlockNewLogin 远端 Logout 阻塞时本地清理与
// 新登录照常完成；远端只处理发起时捕获的旧令牌快照。
func TestBlockedRemoteLogoutDoesNotBlockNewLogin(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	remoteStarted, releaseRemote, remoteDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var gotRefresh string
	h.gw.LogoutFunc = func(_ context.Context, refresh string) error {
		gotRefresh = refresh
		close(remoteStarted)
		<-releaseRemote
		close(remoteDone)
		return nil
	}
	h.a.async = func(fn func()) { go fn() }
	h.a.Logout()
	if h.a.phase != PhaseAnonymous {
		t.Fatal("远端 Logout 阻塞不应延迟本地匿名")
	}
	waitSignal(t, remoteStarted, "远端 Logout")
	newTokens := ports.Tokens{Token: "at-new", RefreshToken: "rt-new"}
	h.gw.LoginFunc = func(context.Context, member.LoginInput) (ports.Tokens, error) { return newTokens, nil }
	h.gw.MeFunc = func(context.Context) (member.Profile, error) {
		return member.Profile{UserID: "new", UserName: "new-account"}, nil
	}
	published := make(chan struct{}, 1)
	h.a.dispatch = notifyingDispatcher{Dispatcher: h.disp, published: published}
	h.a.Login("new-account", "{{SECRET_7ay74bie}}")
	waitSignal(t, published, "远端阻塞时的新登录发布")
	h.runAll()
	if h.a.phase != PhaseAuthenticated || h.a.profile.UserName != "new-account" {
		t.Fatalf("新登录被远端 Logout 阻塞: phase=%v profile=%+v", h.a.phase, h.a.profile)
	}
	close(releaseRemote)
	waitSignal(t, remoteDone, "远端 Logout 完成")
	if gotRefresh != h.tokens.RefreshToken {
		t.Fatalf("远端 Logout 使用了错误快照: %q", gotRefresh)
	}
	persisted, err := h.store.Load(context.Background())
	if err != nil || persisted != newTokens {
		t.Fatalf("远端迟到完成破坏新会话: tokens=%+v err=%v", persisted, err)
	}
}

// TestLateDispatcherAndGenerationCollision 登出 reset 后 gen 从 0 重新到 1，
// 与旧加载碰撞；旧回调虽然后执行，也必须被 epoch 丢弃。
func TestLateDispatcherAndGenerationCollision(t *testing.T) {
	h := newHarness(t)
	h.a.phase = PhaseAuthenticated
	h.a.storeTokens(h.tokens)
	st := &Loaded[string]{}
	h.a.track(st)
	published := make(chan struct{}, 2)
	h.a.dispatch = notifyingDispatcher{Dispatcher: h.disp, published: published}
	h.a.async = func(fn func()) { go fn() }
	oldGate := make(chan struct{})
	Load(h.a, st, func(context.Context) (string, error) {
		<-oldGate
		return "old-account", nil
	})
	cleared := make(chan struct{})
	h.a.tokens = tokenStoreHooks{TokenStore: h.store, clear: func(ctx context.Context) error {
		err := h.store.Clear(ctx)
		close(cleared)
		return err
	}}
	h.a.Logout()
	waitSignal(t, cleared, "登出清理")
	newTokens := ports.Tokens{Token: "at-new", RefreshToken: "rt-new"}
	newEpoch := h.a.beginSession()
	if err := h.store.Save(context.Background(), newTokens); err != nil {
		t.Fatal(err)
	}
	h.a.adoptTokens(newEpoch, newTokens)
	h.a.phase = PhaseAuthenticated
	Load(h.a, st, func(context.Context) (string, error) { return "new-account", nil })
	if st.gen != 1 {
		t.Fatalf("测试前置未形成 gen 碰撞: gen=%d", st.gen)
	}
	waitSignal(t, published, "新账号加载发布")
	close(oldGate)
	waitSignal(t, published, "旧账号迟到发布")
	h.runAll()
	if got := st.Data(); got != "new-account" || st.Status() != StatusReady {
		t.Fatalf("迟到旧回调覆盖新页: status=%v data=%q", st.Status(), got)
	}
}

// TestLoad401SingleFlightSaveAndRetry 两个 Load 的旧令牌 401 共用一次
// Refresh；Save 完成后才各重试一次，并携带新访问令牌。
func TestLoad401SingleFlightSaveAndRetry(t *testing.T) {
	h := newHarness(t)
	epoch := h.a.beginSession()
	h.a.adoptTokens(epoch, h.tokens)
	h.a.phase = PhaseAuthenticated
	if err := h.store.Save(context.Background(), h.tokens); err != nil {
		t.Fatal(err)
	}
	var saved atomic.Int32
	h.a.tokens = tokenStoreHooks{TokenStore: h.store, save: func(ctx context.Context, tokens ports.Tokens) error {
		if err := h.store.Save(ctx, tokens); err != nil {
			return err
		}
		saved.Add(1)
		return nil
	}}
	initial := make(chan struct{}, 2)
	refreshStarted, releaseRefresh := make(chan struct{}), make(chan struct{})
	var refreshes, attempts atomic.Int32
	h.gw.RefreshFunc = func(context.Context, string) (ports.Tokens, error) {
		if refreshes.Add(1) == 1 {
			close(refreshStarted)
		}
		<-releaseRefresh
		return h.tokens2, nil
	}
	fetch := func(ctx context.Context) (string, error) {
		attempts.Add(1)
		if ports.AccessTokenFrom(ctx) == h.tokens.Token {
			initial <- struct{}{}
			return "", ports.NewUnauthenticatedError(5004, "expired", "")
		}
		if ports.AccessTokenFrom(ctx) != h.tokens2.Token || saved.Load() != 1 {
			return "", errors.New("重试令牌或 Save 次序错误")
		}
		return "loaded", nil
	}
	published := make(chan struct{}, 2)
	h.a.dispatch = notifyingDispatcher{Dispatcher: h.disp, published: published}
	h.a.async = func(fn func()) { go fn() }
	st1, st2 := &Loaded[string]{}, &Loaded[string]{}
	h.a.track(st1)
	h.a.track(st2)
	Load(h.a, st1, fetch)
	Load(h.a, st2, fetch)
	waitSignal(t, initial, "第一个 Load 401")
	waitSignal(t, initial, "第二个 Load 401")
	waitSignal(t, refreshStarted, "Load 单飞刷新")
	close(releaseRefresh)
	waitSignal(t, published, "第一个 Load 重试发布")
	waitSignal(t, published, "第二个 Load 重试发布")
	h.runAll()
	if refreshes.Load() != 1 || saved.Load() != 1 || attempts.Load() != 4 {
		t.Fatalf("refresh=%d save=%d attempts=%d", refreshes.Load(), saved.Load(), attempts.Load())
	}
	if st1.Data() != "loaded" || st2.Data() != "loaded" {
		t.Fatalf("Load 重试结果未落槽: %q / %q", st1.Data(), st2.Data())
	}
}

// TestRefreshSaveFailureClearsOldPairAndShowsNotice 轮换 Save 失败必须清旧
// 持久化对，不能继续保留已经可能在服务端轮换掉的旧刷新令牌。
func TestRefreshSaveFailureClearsOldPairAndShowsNotice(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	want := errors.New("keychain unavailable")
	h.a.tokens = tokenStoreHooks{TokenStore: h.store, save: func(context.Context, ports.Tokens) error { return want }}
	err := h.a.call(context.Background(), func(context.Context) error {
		return ports.NewUnauthenticatedError(5004, "expired", "")
	})
	if !errors.Is(err, want) {
		t.Fatalf("call err = %v, want save error", err)
	}
	h.runAll()
	if h.a.phase != PhaseAnonymous {
		t.Fatal("刷新 Save 失败应回匿名")
	}
	if _, err := h.store.Load(context.Background()); !errors.Is(err, ports.ErrNoSession) {
		t.Fatalf("旧持久化对应已清空, err=%v", err)
	}
	if !h.tt.HasText(saveNotice) {
		t.Fatalf("Save 失败提示缺失: %q", h.tt.Texts())
	}
}

// TestCallBudgetsCancelAndHonorParent 首次调用、Refresh、重试各有 deadline，
// 返回后全部 cancel；显式上游 deadline 保持为最终上限。
func TestCallBudgetsCancelAndHonorParent(t *testing.T) {
	h := newHarness(t)
	h.a.storeTokens(h.tokens)
	var mu sync.Mutex
	var contexts []context.Context
	record := func(ctx context.Context) {
		mu.Lock()
		contexts = append(contexts, ctx)
		mu.Unlock()
	}
	h.gw.RefreshFunc = func(ctx context.Context, _ string) (ports.Tokens, error) {
		record(ctx)
		return h.tokens2, nil
	}
	parent, cancelParent := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelParent()
	err := h.a.call(parent, func(ctx context.Context) error {
		record(ctx)
		if ports.AccessTokenFrom(ctx) == h.tokens2.Token {
			return nil
		}
		return ports.NewUnauthenticatedError(5004, "expired", "")
	})
	if err != nil {
		t.Fatal(err)
	}
	parentDeadline, _ := parent.Deadline()
	mu.Lock()
	defer mu.Unlock()
	if len(contexts) != 3 { // 首次调用 + Refresh + 重试
		t.Fatalf("上下文数量 = %d, want 3", len(contexts))
	}
	for i, ctx := range contexts {
		if ctx.Err() == nil {
			t.Fatalf("contexts[%d] 返回后未 cancel", i)
		}
		deadline, ok := ctx.Deadline()
		if !ok || !deadline.Equal(parentDeadline) {
			t.Fatalf("contexts[%d] 未沿用显式上游 deadline", i)
		}
	}
}

// TestExpiredRefreshUsesFreshCleanupContext refresh ctx 超时后，Clear 必须
// 使用新的有界 ctx，而不是继承已过期的刷新上下文。
func TestExpiredRefreshUsesFreshCleanupContext(t *testing.T) {
	h := newHarness(t)
	h.a.storeTokens(h.tokens)
	parent, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	h.gw.RefreshFunc = func(ctx context.Context, _ string) (ports.Tokens, error) {
		<-ctx.Done()
		return ports.Tokens{}, ctx.Err()
	}
	var clearCtx context.Context
	var clearExpired bool
	h.a.tokens = tokenStoreHooks{TokenStore: h.store, clear: func(ctx context.Context) error {
		clearCtx = ctx
		clearExpired = ctx.Err() != nil
		return h.store.Clear(ctx)
	}}
	err := h.a.call(parent, func(context.Context) error {
		return ports.NewUnauthenticatedError(5004, "expired", "")
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if clearCtx == nil || clearExpired {
		t.Fatalf("清理复用了过期 ctx: %v", clearCtx)
	}
	if _, ok := clearCtx.Deadline(); !ok {
		t.Fatal("清理 ctx 必须有界")
	}
}

// TestSidebarNavigationAllRoutes 六条路由的侧边栏导航都切换页标题。
func TestSidebarNavigationAllRoutes(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	for _, tc := range []struct{ path, title string }{
		{RouteOverview, "总览"},
		{RouteBilling, "消耗账单"},
		{RouteAPIKeys, "API Key 管理"},
		{RouteAgentSync, "Agent 同步"},
		{RouteProfile, "个人信息"},
		{RouteSubscription, "订阅管理"},
	} {
		h.a.navigate(tc.path)
		h.tt.Frame()
		if !h.tt.HasText(tc.title) {
			t.Errorf("路由 %s 标题 %q 未渲染, texts %q", tc.path, tc.title, h.tt.Texts())
		}
		if got := h.a.router.Path(); got != tc.path {
			t.Errorf("router.Path() = %q, want %q", got, tc.path)
		}
	}
}

// TestShellUnknownRoute 未知路径显示「页面不存在」。
func TestShellUnknownRoute(t *testing.T) {
	h := newHarness(t)
	h.startAuthenticated()
	h.a.navigate("/no-such-page")
	h.tt.Frame()
	if !h.tt.HasText("页面不存在") {
		t.Fatalf("未知路径应显示占位, texts %q", h.tt.Texts())
	}
}

// ---- 小工具 ----

// notifyingDispatcher 在回调真正入队后发信号，避免用 sleep 猜测发布时序。
type notifyingDispatcher struct {
	ports.Dispatcher
	published chan<- struct{}
}

func (d notifyingDispatcher) Update(fn func()) {
	d.Dispatcher.Update(fn)
	select {
	case d.published <- struct{}{}:
	default:
	}
}

// tokenStoreHooks 为特定存储 IO 安装确定性闸门/错误。
type tokenStoreHooks struct {
	ports.TokenStore
	load  func(context.Context) (ports.Tokens, error)
	save  func(context.Context, ports.Tokens) error
	clear func(context.Context) error
}

func (s tokenStoreHooks) Load(ctx context.Context) (ports.Tokens, error) {
	if s.load != nil {
		return s.load(ctx)
	}
	return s.TokenStore.Load(ctx)
}

func (s tokenStoreHooks) Save(ctx context.Context, tokens ports.Tokens) error {
	if s.save != nil {
		return s.save(ctx, tokens)
	}
	return s.TokenStore.Save(ctx, tokens)
}

func (s tokenStoreHooks) Clear(ctx context.Context) error {
	if s.clear != nil {
		return s.clear(ctx)
	}
	return s.TokenStore.Clear(ctx)
}

// waitForRefreshWaiters 用 flight 的等待计数作为同步闸门，不依赖 sleep。
func waitForRefreshWaiters(t *testing.T, a *App, epoch uint64, want int) *refreshFlight {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		a.refreshMu.Lock()
		flight := a.refreshFlights[epoch]
		joined := flight != nil && flight.waiters >= want
		a.refreshMu.Unlock()
		if joined {
			return flight
		}
		if time.Now().After(deadline) {
			t.Fatalf("epoch %d 的调用未进入单飞等待", epoch)
		}
		runtime.Gosched()
	}
}

func waitSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("等待超时: %s", what)
	}
}

func waitCall(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("等待 call 超时")
		return nil
	}
}

// countOf 统计 calls 里某名字出现次数。
func countOf(calls []string, name string) int {
	n := 0
	for _, c := range calls {
		if c == name {
			n++
		}
	}
	return n
}

// assertCounts 断言各名字出现次数。
func assertCounts(t *testing.T, calls []string, want map[string]int) {
	t.Helper()
	for name, n := range want {
		if got := countOf(calls, name); got != n {
			t.Fatalf("%s 次数 = %d, want %d (calls %v)", name, got, n, calls)
		}
	}
}

// 编译期引用守护（member 在 harness 中使用）。
var _ = member.Profile{}
