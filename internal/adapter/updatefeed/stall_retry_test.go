package updatefeed

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"flow-router/internal/ports"
)

// writePartialAndHang 写出 200 响应头与部分 body 并 Flush，然后挂起直到请求 ctx 被取消，
// 退出前向 done 发送信号（证明 handler 是因客户端取消请求 ctx 而退出，无泄漏）。
func writePartialAndHang(w http.ResponseWriter, r *http.Request, partial []byte, done chan<- struct{}) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(partial)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	<-r.Context().Done()
	done <- struct{}{}
}

func waitSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("超时未收到信号（疑似 handler/goroutine 泄漏）: %s", what)
	}
}

func newStallSource(t *testing.T, client *http.Client, ghBase, giteeBase, apiBase string, stall time.Duration) *Source {
	t.Helper()
	opts := testOpts(client, ghBase, giteeBase, apiBase)
	opts.StallTimeout = stall
	src, err := NewSource(opts)
	if err != nil {
		t.Fatal(err)
	}
	src.waitRetry = instantWaitRetry
	return src
}

func TestStallBodyWatchdogAndCancelCause(t *testing.T) {
	t.Run("WithCancelCause cause 为 ErrStalled 且底层 Read 返回 ErrStalled", func(t *testing.T) {
		reqCtx, cancel := context.WithCancelCause(context.Background())
		rc := &ctxBlockingBody{ctx: reqCtx}
		b := newStallBody(rc, cancel, 40*time.Millisecond)

		start := time.Now()
		buf := make([]byte, 16)
		n, err := b.Read(buf)
		elapsed := time.Since(start)
		if err == nil || !errors.Is(err, ErrStalled) {
			t.Fatalf("停滞 Read 错误 = %v, 期望可 errors.Is ErrStalled", err)
		}
		if n != 0 || elapsed < 35*time.Millisecond || elapsed > 2*time.Second {
			t.Fatalf("停滞 Read 耗时异常: n=%d elapsed=%v", n, elapsed)
		}
		if got := context.Cause(reqCtx); !errors.Is(got, ErrStalled) {
			t.Fatalf("context.Cause = %v, want ErrStalled", got)
		}
		_ = b.Close()
		_ = b.Close() // 重复 Close 幂等
		if rc.closeCount.Load() != 1 {
			t.Fatalf("Close 次数 = %d, want 1", rc.closeCount.Load())
		}
	})

	t.Run("持续有字节刷新看门狗不误判，随后停滞才取消", func(t *testing.T) {
		client, _ := newTestClient(t)
		doneCh := make(chan struct{}, 1)
		srv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for range 10 {
				_, _ = w.Write([]byte("x"))
				w.(http.Flusher).Flush()
				time.Sleep(10 * time.Millisecond)
			}
			// 已发 100ms（>50ms 总超时）但字节间隔始终 10ms：不应提前判停滞；随后挂起触发停滞。
			<-r.Context().Done()
			doneCh <- struct{}{}
		}))
		src := newStallSource(t, client, srv.URL, srv.URL, srv.URL+"/api/v5", 50*time.Millisecond)
		body, err := src.getOK(context.Background(), srv.URL+"/stream")
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(body)
		_ = body.Close()
		if string(data) != "xxxxxxxxxx" {
			t.Fatalf("有数据流动期间被误取消或字节缺失: len=%d %q", len(data), data)
		}
		if readErr == nil || !errors.Is(readErr, ErrStalled) {
			t.Fatalf("后续停滞应返回 ErrStalled: %v", readErr)
		}
		waitSignal(t, doneCh, "流式 handler 请求 ctx 被取消")
	})

	t.Run("并发重复 Close 只关闭一次且不重启 timer", func(t *testing.T) {
		reqCtx, cancel := context.WithCancelCause(context.Background())
		rc := &ctxBlockingBody{ctx: reqCtx}
		b := newStallBody(rc, cancel, 50*time.Millisecond)

		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = b.Close()
			}()
		}
		wg.Wait()
		if rc.closeCount.Load() != 1 {
			t.Fatalf("底层 body 被重复 Close: %d", rc.closeCount.Load())
		}
		if got := context.Cause(reqCtx); !errors.Is(got, context.Canceled) {
			t.Fatalf("Close 未取消请求 ctx: %v", got)
		}
		b.mu.Lock()
		timerNil := b.timer == nil
		b.mu.Unlock()
		if !timerNil {
			t.Fatal("Close 后 timer 未清理")
		}
		// 给原 timer 触发窗口留时间，确认没有回调把 timer 重新武装或改成 ErrStalled。
		time.Sleep(80 * time.Millisecond)
		if got := context.Cause(reqCtx); !errors.Is(got, context.Canceled) {
			t.Fatalf("Close 后 cause 被覆盖或 timer 仍触发: %v", got)
		}
	})
}

type ctxBlockingBody struct {
	ctx        context.Context
	closeCount atomic.Int32
}

func (b *ctxBlockingBody) Read(p []byte) (int, error) {
	<-b.ctx.Done()
	return 0, context.Cause(b.ctx)
}

func (b *ctxBlockingBody) Close() error {
	b.closeCount.Add(1)
	return nil
}

func TestManifestStallFallbackAndError(t *testing.T) {
	t.Run("Gitee manifest 部分 body 挂起 → 看门狗超时判该路失败并回退 GitHub", func(t *testing.T) {
		client, _ := newTestClient(t)
		giteeDone := make(chan struct{}, 1)
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v5/repos/o/r/releases/latest" {
				_, _ = io.WriteString(w, `{"tag_name":"v1.2.0","prerelease":false}`)
				return
			}
			writePartialAndHang(w, r, []byte(testGiteeManifest[:8]), giteeDone)
		}))
		src := newStallSource(t, client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5", 50*time.Millisecond)
		src.SetMirror(ports.MirrorGitee)

		start := time.Now()
		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGHManifest || src.LastServed() != "github" {
			t.Fatalf("Gitee manifest 停滞未回退 GitHub: got=%q LastServed=%s", got, src.LastServed())
		}
		if time.Since(start) > 2*time.Second {
			t.Fatalf("停滞回退耗时过长: %v", time.Since(start))
		}
		waitSignal(t, giteeDone, "Gitee manifest 停滞 handler 的 ctx 取消")
	})

	t.Run("两路 manifest 都挂起 → Manifest 在超时后返回 ErrStalled 错误且两路 handler ctx 均取消", func(t *testing.T) {
		client, _ := newTestClient(t)
		ghDone := make(chan struct{}, 1)
		giteeDone := make(chan struct{}, 1)
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writePartialAndHang(w, r, []byte(`{"ver`), ghDone)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writePartialAndHang(w, r, []byte(`{"ver`), giteeDone)
		}))
		apiSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
		}))
		src := newStallSource(t, client, ghSrv.URL, giteeSrv.URL, apiSrv.URL+"/api/v5", 50*time.Millisecond)
		src.SetMirror(ports.MirrorGithub)

		start := time.Now()
		rc, err := src.Manifest(context.Background(), false)
		if err == nil || rc != nil {
			t.Fatalf("两路都停滞时 Manifest 应返回错误: rc=%v err=%v", rc, err)
		}
		if !errors.Is(err, ErrStalled) {
			t.Fatalf("错误链应可用 errors.Is 识别 ErrStalled: %v", err)
		}
		if src.LastServed() != "" {
			t.Fatalf("两路都失败不应记录 LastServed: %s", src.LastServed())
		}
		if time.Since(start) > 2*time.Second {
			t.Fatalf("两路停滞报错耗时过长: %v", time.Since(start))
		}
		waitSignal(t, ghDone, "GitHub 挂起 handler ctx 取消")
		waitSignal(t, giteeDone, "Gitee 挂起 handler ctx 取消")
	})
}

func TestOpenStallFallbackAndError(t *testing.T) {
	t.Run("LastServed=gitee 时改写 Gitee 资产部分 body 挂起 → Open 无缝回退原 GitHub 完整资产", func(t *testing.T) {
		client, _ := newTestClient(t)
		asset := []byte("0123456789abcdefghijklmnopqrstuvwxyz-full-asset-payload")
		giteeAssetDone := make(chan struct{}, 2)
		var ghAssetHits atomic.Int32

		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/o/r/releases/latest/download/update-darwin-arm64.json" {
				_, _ = io.WriteString(w, testGHManifest)
				return
			}
			ghAssetHits.Add(1)
			_, _ = w.Write(asset)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v5/repos/o/r/releases/latest":
				_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
			case "/o/r/releases/download/v1.2.0/update-darwin-arm64.json":
				_, _ = io.WriteString(w, testGiteeManifest)
			default:
				// 与真实制品前缀一致的前 10 字节 + Flush 后挂起
				writePartialAndHang(w, r, asset[:10], giteeAssetDone)
			}
		}))
		src := newStallSource(t, client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5", 50*time.Millisecond)
		serveManifestFrom(t, src, ports.MirrorGitee)
		if src.LastServed() != "gitee" {
			t.Fatalf("预置 LastServed 失败: %s", src.LastServed())
		}

		assetURL := ghSrv.URL + "/o/r/releases/download/v1.2.0/pkg.tar.gz"
		rc, err := src.Open(context.Background(), assetURL)
		if err != nil {
			t.Fatalf("Open 返回错误: %v", err)
		}
		got, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr != nil || string(got) != string(asset) {
			t.Fatalf("Open 停滞换源后未得到完整资产: len=%d/%d readErr=%v", len(got), len(asset), readErr)
		}
		if ghAssetHits.Load() != 1 {
			t.Fatalf("原 GitHub 资产请求次数 = %d, want 1", ghAssetHits.Load())
		}
		waitSignal(t, giteeAssetDone, "Gitee 资产停滞 handler ctx 取消")
	})

	t.Run("非改写场景单候选 Open 中途停滞 → Read 返回 ErrStalled 错误且不悬挂", func(t *testing.T) {
		client, _ := newTestClient(t)
		assetDone := make(chan struct{}, 1)
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/o/r/releases/latest/download/update-darwin-arm64.json" {
				_, _ = io.WriteString(w, testGHManifest)
				return
			}
			writePartialAndHang(w, r, []byte("partial-asset-"), assetDone)
		}))
		src := newStallSource(t, client, ghSrv.URL, ghSrv.URL, ghSrv.URL+"/api/v5", 50*time.Millisecond)
		serveManifestFrom(t, src, ports.MirrorGithub)

		rc, err := src.Open(context.Background(), ghSrv.URL+"/o/r/releases/download/v1.2.0/pkg.tar.gz")
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr == nil || !errors.Is(readErr, ErrStalled) {
			t.Fatalf("单候选停滞应在 Read 返回 ErrStalled: data=%q err=%v", data, readErr)
		}
		waitSignal(t, assetDone, "单候选资产停滞 handler ctx 取消")
	})
}

func TestRetryPolicyBackoffAndFallback(t *testing.T) {
	t.Run("Gitee API 首次 429（Retry-After: 0）第二次 200 → 成功且 tag 正确", func(t *testing.T) {
		client, _ := newTestClient(t)
		var apiCalls atomic.Int32
		var dlPath atomic.Value
		var waits []time.Duration
		var mu sync.Mutex

		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			dlPath.Store(r.URL.Path)
			_, _ = io.WriteString(w, testGiteeManifest)
		}))
		apiSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if apiCalls.Add(1) == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = io.WriteString(w, `{"tag_name":"v1.2.0","prerelease":false}`)
		}))
		src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, apiSrv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		src.waitRetry = func(ctx context.Context, d time.Duration) error {
			mu.Lock()
			waits = append(waits, d)
			mu.Unlock()
			return ctx.Err()
		}
		src.SetMirror(ports.MirrorGitee)

		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGiteeManifest || src.LastServed() != "gitee" {
			t.Fatalf("重试成功未返回 Gitee manifest: %q LastServed=%s", got, src.LastServed())
		}
		if apiCalls.Load() != 2 {
			t.Fatalf("API 请求次数 = %d, want 2", apiCalls.Load())
		}
		mu.Lock()
		gotWaits := append([]time.Duration(nil), waits...)
		mu.Unlock()
		if len(gotWaits) != 1 || gotWaits[0] != time.Second {
			t.Fatalf("Retry-After: 0 时等待应为基准 1s: %v", gotWaits)
		}
		if p, _ := dlPath.Load().(string); p != "/o/r/releases/download/v1.2.0/update-darwin-arm64.json" {
			t.Fatalf("未使用重试拿到的 tag 下载 manifest: %q", p)
		}
	})

	t.Run("连续 3 次 503 → 等待 1s/3s 后回退 GitHub", func(t *testing.T) {
		client, _ := newTestClient(t)
		var apiCalls, giteeDL atomic.Int32
		var waits []time.Duration
		var mu sync.Mutex

		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			giteeDL.Add(1)
			_, _ = io.WriteString(w, testGiteeManifest)
		}))
		apiSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiCalls.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, apiSrv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		src.waitRetry = func(ctx context.Context, d time.Duration) error {
			mu.Lock()
			waits = append(waits, d)
			mu.Unlock()
			return ctx.Err()
		}
		src.SetMirror(ports.MirrorGitee)

		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGHManifest || src.LastServed() != "github" {
			t.Fatalf("503×3 未回退 GitHub: %q LastServed=%s", got, src.LastServed())
		}
		mu.Lock()
		gotWaits := append([]time.Duration(nil), waits...)
		mu.Unlock()
		if apiCalls.Load() != 3 || giteeDL.Load() != 0 || len(gotWaits) != 2 || gotWaits[0] != time.Second || gotWaits[1] != 3*time.Second {
			t.Fatalf("重试次数/等待序列不符: api=%d dl=%d waits=%v", apiCalls.Load(), giteeDL.Load(), gotWaits)
		}
	})

	t.Run("Retry-After 秒数与 1s/3s 取大并封顶 30s", func(t *testing.T) {
		cases := []struct {
			base time.Duration
			hdr  string
			want time.Duration
		}{
			{time.Second, "", time.Second},
			{time.Second, "0", time.Second},
			{time.Second, "2", 2 * time.Second},
			{3 * time.Second, "2", 3 * time.Second},
			{3 * time.Second, "10", 10 * time.Second},
			{3 * time.Second, "120", 30 * time.Second},
			{3 * time.Second, "9999999999999999999", 30 * time.Second},
			{time.Second, "bad", time.Second},
		}
		for _, tc := range cases {
			if got := retryWaitDuration(tc.base, tc.hdr); got != tc.want {
				t.Errorf("retryWaitDuration(%v, %q) = %v, want %v", tc.base, tc.hdr, got, tc.want)
			}
		}
	})

	t.Run("非瞬时状态 404 不重试", func(t *testing.T) {
		client, _ := newTestClient(t)
		var hits, waitCalls atomic.Int32
		srv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}))
		src, err := NewSource(testOpts(client, srv.URL, srv.URL, srv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		src.waitRetry = func(ctx context.Context, d time.Duration) error {
			waitCalls.Add(1)
			return ctx.Err()
		}
		_, err = src.getOK(context.Background(), srv.URL+"/x")
		if err == nil || hits.Load() != 1 || waitCalls.Load() != 0 {
			t.Fatalf("404 不应重试: err=%v hits=%d waits=%d", err, hits.Load(), waitCalls.Load())
		}
	})

	t.Run("Open 改写 Gitee URL 完整重试后原 URL 也带重试", func(t *testing.T) {
		client, _ := newTestClient(t)
		var ghAssetHits, giteeAssetHits atomic.Int32
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := ghAssetHits.Add(1)
			if n < 3 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, "github-asset-final")
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			giteeAssetHits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		src.waitRetry = instantWaitRetry
		src.setLastServed("gitee")

		rc, err := src.Open(context.Background(), ghSrv.URL+"/o/r/releases/download/v1/a.tar.gz")
		got := readBodyString(t, rc, err)
		if got != "github-asset-final" || giteeAssetHits.Load() != 3 || ghAssetHits.Load() != 3 {
			t.Fatalf("Open 两段重试异常: got=%q gitee=%d gh=%d", got, giteeAssetHits.Load(), ghAssetHits.Load())
		}
	})

	t.Run("重试等待期间真实 ctx 取消立即返回（默认 waitRetry）", func(t *testing.T) {
		client, _ := newTestClient(t)
		var apiCalls atomic.Int32
		apiSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiCalls.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, testGHManifest)
		}))
		src, err := NewSource(testOpts(client, ghSrv.URL, ghSrv.URL, apiSrv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		src.SetMirror(ports.MirrorGitee)
		ctx, cancel := context.WithCancel(context.Background())
		timer := time.AfterFunc(30*time.Millisecond, cancel)
		defer timer.Stop()
		defer cancel()

		start := time.Now()
		rc, err := src.Manifest(ctx, false)
		elapsed := time.Since(start)
		if rc != nil {
			_ = rc.Close()
		}
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("取消应返回 context.Canceled: %v", err)
		}
		if elapsed > 700*time.Millisecond { // 未取消时要等满 1s 基准退避，取消应立即打断
			t.Fatalf("重试等待未响应 ctx 立即取消: 耗时 %v", elapsed)
		}
		if apiCalls.Load() != 1 {
			t.Fatalf("取消后仍发起了下一次重试: apiCalls=%d", apiCalls.Load())
		}
	})
}

func TestProbeOutcomeTTLRules(t *testing.T) {
	t.Run("另一路瞬时失败（429）→ 胜出者 github 但 TTL 1h，推进 2h 后重新竞速", func(t *testing.T) {
		client, _ := newTestClient(t)
		clock := newFakeClock(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
		var apiCalls, ghHits atomic.Int32
		var giteeMode atomic.Int32 // 0=429, 1=正常

		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ghHits.Add(1)
			if giteeMode.Load() == 1 {
				time.Sleep(15 * time.Millisecond) // 重竞速时让 Gitee 更快胜出
			}
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v5/repos/o/r/releases/latest" {
				apiCalls.Add(1)
				if giteeMode.Load() == 0 {
					w.Header().Set("Retry-After", "0")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
				return
			}
			_, _ = io.WriteString(w, testGiteeManifest)
		}))
		opts := testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5")
		opts.Now = clock.Now
		src, err := NewSource(opts)
		if err != nil {
			t.Fatal(err)
		}
		src.waitRetry = instantWaitRetry

		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGHManifest || src.LastServed() != "github" {
			t.Fatalf("首次 auto 应选 github: %q LastServed=%s", got, src.LastServed())
		}
		src.mu.Lock()
		pm, pat, pttl := src.probedMirror, src.probedAt, src.probedTTL
		src.mu.Unlock()
		if pm != "github" || !pat.Equal(clock.Now()) || pttl != time.Hour || src.cachedProbeWinner() != "github" {
			t.Fatalf("另一路瞬时失败应记 1h TTL: mirror=%s at=%v ttl=%v", pm, pat, pttl)
		}

		// 推进 30m（<1h）：仍沿用 github 胜出者，Gitee 不再请求。
		clock.Advance(30 * time.Minute)
		apiBefore := apiCalls.Load()
		rc, err = src.Manifest(context.Background(), false)
		got = readBodyString(t, rc, err)
		if got != testGHManifest || apiCalls.Load() != apiBefore {
			t.Fatalf("1h TTL 内未沿用胜出者: got=%q api+%d", got, apiCalls.Load()-apiBefore)
		}

		// 推进到累计 2h（>1h）：缓存失效重新竞速；恢复 Gitee 正常且 Gitee 更快 → 胜出者翻转 gitee。
		clock.Advance(90 * time.Minute)
		giteeMode.Store(1)
		rc, err = src.Manifest(context.Background(), false)
		got = readBodyString(t, rc, err)
		if got != testGiteeManifest || src.LastServed() != "gitee" {
			t.Fatalf("1h 过期后未重新竞速或结果不符: %q LastServed=%s", got, src.LastServed())
		}
		src.mu.Lock()
		pm, pat = src.probedMirror, src.probedAt
		src.mu.Unlock()
		if pm != "gitee" || !pat.Equal(clock.Now()) {
			t.Fatalf("重竞速未刷新胜出者与 ProbedAt: mirror=%s at=%v wantAt=%v", pm, pat, clock.Now())
		}
	})

	t.Run("两路都成功、gitee 慢 → 记 7d TTL（推进 2h 不失效）", func(t *testing.T) {
		client, _ := newTestClient(t)
		clock := newFakeClock(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
		var ghHits, giteeDL atomic.Int32

		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ghHits.Add(1)
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v5/repos/o/r/releases/latest" {
				_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
				return
			}
			time.Sleep(20 * time.Millisecond) // 慢于 GitHub 但会在宽限内完成
			_, _ = io.WriteString(w, testGiteeManifest)
		}))
		opts := testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5")
		opts.Now = clock.Now
		src, err := NewSource(opts)
		if err != nil {
			t.Fatal(err)
		}

		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGHManifest || src.LastServed() != "github" {
			t.Fatalf("首次 github 应先胜出: %q LastServed=%s", got, src.LastServed())
		}
		clock.Advance(2 * time.Hour) // 超过 1h 但远小于 7d
		ghBefore, giteeBefore := ghHits.Load(), giteeDL.Load()
		rc, err = src.Manifest(context.Background(), false)
		got = readBodyString(t, rc, err)
		if got != testGHManifest || ghHits.Load() != ghBefore+1 || giteeDL.Load() != giteeBefore {
			t.Fatalf("7d TTL 在 2h 后被错误过期: gh+%d giteeDL+%d", ghHits.Load()-ghBefore, giteeDL.Load()-giteeBefore)
		}
	})

	t.Run("另一路拿到非瞬时 HTTP 响应（404）→ 记 7d TTL", func(t *testing.T) {
		client, _ := newTestClient(t)
		clock := newFakeClock(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
		var giteeAPICalls atomic.Int32
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v5/repos/o/r/releases/latest" {
				giteeAPICalls.Add(1)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, testGiteeManifest)
		}))
		opts := testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5")
		opts.Now = clock.Now
		src, err := NewSource(opts)
		if err != nil {
			t.Fatal(err)
		}
		src.waitRetry = instantWaitRetry

		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGHManifest {
			t.Fatalf("首次应 github 胜出: %q", got)
		}
		clock.Advance(2 * time.Hour)
		apiBefore := giteeAPICalls.Load()
		rc, err = src.Manifest(context.Background(), false)
		got = readBodyString(t, rc, err)
		if got != testGHManifest || giteeAPICalls.Load() != apiBefore {
			t.Fatalf("404 结局应缓存 7d，2h 后不应重新探测 Gitee: got=%q api+%d", got, giteeAPICalls.Load()-apiBefore)
		}
	})

	t.Run("另一路无结局被取消 → 不记录缓存但本次胜出者可用且 loser 被取消", func(t *testing.T) {
		client, _ := newTestClient(t)
		giteeCanceled := make(chan struct{}, 1)
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v5/repos/o/r/releases/latest" {
				_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
				return
			}
			// 不写任何响应头直接挂起，直到 raceManifest 取消 raceCtx
			<-r.Context().Done()
			giteeCanceled <- struct{}{}
		}))
		src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		src.waitRetry = instantWaitRetry

		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGHManifest || src.LastServed() != "github" {
			t.Fatalf("胜出者本次仍应可用: got=%q LastServed=%s", got, src.LastServed())
		}
		if src.cachedProbeWinner() != "" {
			t.Fatalf("另一路被取消时不应写入胜出者缓存: %q", src.cachedProbeWinner())
		}
		waitSignal(t, giteeCanceled, "被取消的 Gitee 慢 handler ctx 取消退出")
	})

	t.Run("缓存的胜出者随后 500 失败并靠另一镜像兜底成功 → 清除缓存（含落盘）", func(t *testing.T) {
		client, _ := newTestClient(t)
		dir := t.TempDir()
		clock := newFakeClock(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
		var ghFail atomic.Bool
		var ghHits, giteeDL atomic.Int32

		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ghHits.Add(1)
			if ghFail.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v5/repos/o/r/releases/latest" {
				_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
				return
			}
			giteeDL.Add(1)
			_, _ = io.WriteString(w, testGiteeManifest)
		}))
		opts := testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5")
		opts.Now = clock.Now
		opts.UserDataDir = func() (string, error) { return dir, nil }
		src, err := NewSource(opts)
		if err != nil {
			t.Fatal(err)
		}
		src.waitRetry = instantWaitRetry

		// 先建立 7 天胜出者 github（Gitee 无延迟但手动直接设定模拟已缓存状态也可，这里走显式顺序建立缓存更直白）。
		src.SetMirror(ports.MirrorGithub)
		rc, err := src.Manifest(context.Background(), false)
		readBodyString(t, rc, err)
		// 显式写入一个有效的缓存胜出者（等价于此前竞速得到 github 胜出者），进入 auto 缓存胜出者分支。
		now := clock.Now()
		src.mu.Lock()
		src.mirror = ports.MirrorAuto
		src.probedMirror = mirrorGithub
		src.probedAt = now
		src.probedTTL = probeWinnerTTL
		src.mu.Unlock()
		if src.cachedProbeWinner() != "github" {
			t.Fatal("预置胜出者缓存失败")
		}

		ghFail.Store(true)
		ghBefore, giteeBefore := ghHits.Load(), giteeDL.Load()
		rc, err = src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGiteeManifest || src.LastServed() != "gitee" {
			t.Fatalf("缓存胜出者 500 后未靠 Gitee 兜底成功: %q LastServed=%s", got, src.LastServed())
		}
		if ghHits.Load() != ghBefore+3 || giteeDL.Load() <= giteeBefore {
			t.Fatalf("缓存胜出者未按 3 次重试或 Gitee 未兜底: gh+%d giteeDL+%d", ghHits.Load()-ghBefore, giteeDL.Load()-giteeBefore)
		}
		if src.cachedProbeWinner() != "" {
			t.Fatal("兜底成功后内存胜出者缓存未清除")
		}

		// 落盘的偏好文件也已清除 ProbedMirror。
		reloadOpts := testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5")
		reloadOpts.Now = clock.Now
		reloadOpts.UserDataDir = func() (string, error) { return dir, nil }
		reloaded, err := NewSource(reloadOpts)
		if err != nil {
			t.Fatal(err)
		}
		if err := reloaded.LoadPrefs(context.Background()); err != nil {
			t.Fatal(err)
		}
		if reloaded.cachedProbeWinner() != "" {
			t.Fatal("兜底成功后落盘的胜出者缓存未清除")
		}
	})
}

func TestSyncDirBestEffortAndSavePrefsRepeated(t *testing.T) {
	// 不存在的目录只记日志不 panic。
	syncDirBestEffort(t.TempDir() + "/nonexistent-subdir")

	dir := t.TempDir()
	src := newPrefsSource(t, func() (string, error) { return dir, nil })
	for i := 0; i < 10; i++ {
		if i%2 == 0 {
			src.SetMirror(ports.MirrorGitee)
		} else {
			src.SetMirror(ports.MirrorGithub)
		}
		if err := src.SavePrefs(context.Background()); err != nil {
			t.Fatalf("第 %d 次 SavePrefs: %v", i, err)
		}
	}
	dst := newPrefsSource(t, func() (string, error) { return dir, nil })
	if err := dst.LoadPrefs(context.Background()); err != nil || dst.Mirror() != ports.MirrorGithub {
		t.Fatalf("反复原子写+目录 fsync 后读取异常: mirror=%s err=%v", dst.Mirror(), err)
	}
}

// TestOpenFailoverShortCandidateIsError 回归：中途换源后新候选比已交付字节还短时，
// Read 必须返回 io.ErrUnexpectedEOF 这类错误，而不是把裸 io.EOF 当成正常结束，
// 否则调用方会把截断文件误认为完整文件。
func TestOpenFailoverShortCandidateIsError(t *testing.T) {
	client, _ := newTestClient(t)
	prefix := []byte("0123456789")
	giteeAssetDone := make(chan struct{}, 2)

	ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/o/r/releases/latest/download/update-darwin-arm64.json" {
			_, _ = io.WriteString(w, testGHManifest)
			return
		}
		// 回退候选只有 5 字节，不足以跳过已交付的 10 字节。
		_, _ = w.Write([]byte("abcde"))
	}))
	giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v5/repos/o/r/releases/latest":
			_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
		case "/o/r/releases/download/v1.2.0/update-darwin-arm64.json":
			_, _ = io.WriteString(w, testGiteeManifest)
		default:
			writePartialAndHang(w, r, prefix, giteeAssetDone)
		}
	}))
	src := newStallSource(t, client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5", 50*time.Millisecond)
	serveManifestFrom(t, src, ports.MirrorGitee)

	rc, err := src.Open(context.Background(), ghSrv.URL+"/o/r/releases/download/v1.2.0/pkg.tar.gz")
	if err != nil {
		t.Fatalf("Open 返回错误: %v", err)
	}
	got, readErr := io.ReadAll(rc)
	_ = rc.Close()
	if !errors.Is(readErr, io.ErrUnexpectedEOF) {
		t.Fatalf("短候选应返回 io.ErrUnexpectedEOF，got err=%v bytes=%q", readErr, got)
	}
	if string(got) != string(prefix) {
		t.Fatalf("应只交付首候选已到达的前缀，got %q", got)
	}
	waitSignal(t, giteeAssetDone, "Gitee 资产停滞 handler ctx 取消")
}
