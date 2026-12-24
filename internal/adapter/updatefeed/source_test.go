package updatefeed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"flow-router/internal/ports"
)

// ports.UpdateSource 的方法集须与 mygo.UpdateSource 完全一致，使 main.go 可直接传给 SetSource。
var (
	_ mygo.UpdateSource        = (ports.UpdateSource)(nil)
	_ func(ports.UpdateSource) = func(s ports.UpdateSource) { mygo.Updater.SetSource(s) } // 仅编译期类型检查，不执行
)

const (
	testGHManifest    = `{"version":"1.2.0","src":"github"}`
	testGiteeManifest = `{"version":"1.2.0","src":"gitee"}`
)

// loopbackGuardTransport 拦截一切非 loopback 请求并计数，确保测试绝不触达外部网络。
type loopbackGuardTransport struct {
	base   *http.Transport
	denied atomic.Int32
}

func (t *loopbackGuardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil || !isLoopbackHost(req.URL.Hostname()) {
		t.denied.Add(1)
		return nil, fmt.Errorf("测试禁止非 loopback 请求: %s", req.URL)
	}
	return t.base.RoundTrip(req)
}

func newTestClient(t *testing.T) (*http.Client, *loopbackGuardTransport) {
	t.Helper()
	guard := &loopbackGuardTransport{base: &http.Transport{}}
	t.Cleanup(guard.base.CloseIdleConnections)
	return &http.Client{Transport: guard}, guard
}

func newLoopbackServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{t: t} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func testOpts(client *http.Client, ghBase, giteeBase, apiBase string) Options {
	return Options{
		Github:       "o/r",
		Gitee:        "o/r",
		Target:       "darwin-arm64",
		Client:       client,
		GithubBase:   ghBase,
		GiteeBase:    giteeBase,
		GiteeAPIBase: apiBase,
	}
}

func instantWaitRetry(ctx context.Context, _ time.Duration) error {
	return ctx.Err()
}

func readBodyString(t *testing.T, rc io.ReadCloser, err error) string {
	t.Helper()
	if err != nil {
		t.Fatalf("Manifest/Open 返回错误: %v", err)
	}
	if rc == nil {
		t.Fatal("返回的 body 为 nil")
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("读取 body 失败: %v", err)
	}
	return string(data)
}

func TestNewSourceValidationAndDefaultTarget(t *testing.T) {
	client, _ := newTestClient(t)
	for _, tc := range []struct {
		name   string
		github string
		gitee  string
		target string
	}{
		{name: "github 空", github: "", gitee: "o/r"},
		{name: "github 无斜杠", github: "owner", gitee: "o/r"},
		{name: "github 两个斜杠", github: "a/b/c", gitee: "o/r"},
		{name: "github owner 空", github: "/r", gitee: "o/r"},
		{name: "github repo 空", github: "o/", gitee: "o/r"},
		{name: "github 含空格", github: "o w/r", gitee: "o/r"},
		{name: "gitee 无斜杠", github: "o/r", gitee: "gitee"},
		{name: "gitee 两个斜杠", github: "o/r", gitee: "a/b/c"},
		{name: "gitee owner 空", github: "o/r", gitee: "/r"},
		{name: "target 全空格", github: "o/r", gitee: "o/r", target: "   "},
		{name: "target 含斜杠", github: "o/r", gitee: "o/r", target: "darwin/arm64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := testOpts(client, "https://github.com", "https://gitee.com", "https://gitee.com/api/v5")
			opts.Github = tc.github
			opts.Gitee = tc.gitee
			opts.Target = tc.target
			if src, err := NewSource(opts); err == nil || src != nil {
				t.Fatalf("非法参数未报错: src=%v err=%v", src, err)
			}
		})
	}

	var gotPath atomic.Value
	ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath.Store(r.URL.Path)
		_, _ = io.WriteString(w, testGHManifest)
	}))
	opts := testOpts(client, ghSrv.URL, "http://127.0.0.1:1", "http://127.0.0.1:1")
	opts.Target = ""
	src, err := NewSource(opts)
	if err != nil {
		t.Fatalf("Target 为空应使用默认目标名: %v", err)
	}
	src.SetMirror(ports.MirrorGithub)
	rc, err := src.Manifest(context.Background(), false)
	readBodyString(t, rc, err)
	wantPath := "/o/r/releases/latest/download/update-" + runtime.GOOS + "-" + runtime.GOARCH + ".json"
	if p, _ := gotPath.Load().(string); p != wantPath {
		t.Fatalf("默认 Target 请求路径 = %q, want %q", p, wantPath)
	}
}

func TestGiteeManifestFlowAndUserAgent(t *testing.T) {
	client, _ := newTestClient(t)
	var apiCalls, dlCalls, ghCalls, badUA atomic.Int32

	ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ghCalls.Add(1)
		_, _ = io.WriteString(w, testGHManifest)
	}))
	giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dlCalls.Add(1)
		if r.Header.Get("User-Agent") != "flow-router-updater" {
			badUA.Add(1)
		}
		if r.URL.Path != "/o/r/releases/download/v1.2.0/update-darwin-arm64.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, testGiteeManifest)
	}))
	apiSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls.Add(1)
		if r.Header.Get("User-Agent") != "flow-router-updater" {
			badUA.Add(1)
		}
		if r.URL.Path != "/api/v5/repos/o/r/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"tag_name":"v1.2.0","prerelease":false}`)
	}))

	src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, apiSrv.URL+"/api/v5"))
	if err != nil {
		t.Fatal(err)
	}
	if src.LastServed() != "" || src.Mirror() != ports.MirrorAuto {
		t.Fatalf("初始状态不符: LastServed=%q Mirror=%v", src.LastServed(), src.Mirror())
	}
	src.SetMirror(ports.MirrorGitee)
	if src.Mirror() != ports.MirrorGitee {
		t.Fatalf("SetMirror 未生效: %v", src.Mirror())
	}
	rc, err := src.Manifest(context.Background(), false)
	got := readBodyString(t, rc, err)
	if got != testGiteeManifest || src.LastServed() != "gitee" {
		t.Fatalf("Gitee manifest = %q, LastServed=%q", got, src.LastServed())
	}
	if apiCalls.Load() != 1 || dlCalls.Load() != 1 || ghCalls.Load() != 0 || badUA.Load() != 0 {
		t.Fatalf("请求计数异常: api=%d dl=%d gh=%d badUA=%d", apiCalls.Load(), dlCalls.Load(), ghCalls.Load(), badUA.Load())
	}
}

func TestGiteePrereleaseOrEmptyTagFallsBackToGithub(t *testing.T) {
	for _, body := range []string{
		`{"tag_name":"v1.3.0-beta.1","prerelease":true}`,
		`{"tag_name":"","prerelease":false}`,
		`{"tag_name":"v1.2.0","prerelease":false,"broken"`,
	} {
		client, _ := newTestClient(t)
		var giteeDL, ghCalls atomic.Int32
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ghCalls.Add(1)
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			giteeDL.Add(1)
			_, _ = io.WriteString(w, testGiteeManifest)
		}))
		apiSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		}))

		src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, apiSrv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		src.SetMirror(ports.MirrorGitee)
		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGHManifest || src.LastServed() != "github" {
			t.Fatalf("API=%s 时应回退 GitHub: got=%q LastServed=%s", body, got, src.LastServed())
		}
		if giteeDL.Load() != 0 || ghCalls.Load() != 1 {
			t.Fatalf("预发布/异常 tag 不应请求 Gitee 下载: giteeDL=%d gh=%d", giteeDL.Load(), ghCalls.Load())
		}
	}
}

func TestGiteeTagCacheWithinAndPastWindow(t *testing.T) {
	client, _ := newTestClient(t)
	clock := newFakeClock(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	var apiCalls, dlCalls atomic.Int32

	giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dlCalls.Add(1)
		_, _ = io.WriteString(w, testGiteeManifest)
	}))
	apiSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls.Add(1)
		_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
	}))
	opts := testOpts(client, "http://127.0.0.1:1", giteeSrv.URL, apiSrv.URL+"/api/v5")
	opts.Now = clock.Now
	src, err := NewSource(opts)
	if err != nil {
		t.Fatal(err)
	}
	src.SetMirror(ports.MirrorGitee)

	check := func() {
		t.Helper()
		rc, err := src.Manifest(context.Background(), false)
		readBodyString(t, rc, err)
	}
	check() // t0：API=1
	clock.Advance(3 * time.Hour)
	check() // t0+3h：命中缓存 API=1
	clock.Advance(2*time.Hour + 59*time.Minute)
	check() // t0+5h59m：仍命中缓存 API=1
	if apiCalls.Load() != 1 || dlCalls.Load() != 3 {
		t.Fatalf("6h 内重复请求了 tag API: api=%d dl=%d", apiCalls.Load(), dlCalls.Load())
	}
	clock.Advance(2 * time.Minute)
	check() // t0+6h01m：过期重新拉取 API=2
	if apiCalls.Load() != 2 || dlCalls.Load() != 4 {
		t.Fatalf("tag 缓存过期后未重新请求 API: api=%d dl=%d", apiCalls.Load(), dlCalls.Load())
	}
}

func TestGiteeAPI429AndNetworkFailureFallback(t *testing.T) {
	t.Run("HTTP 429", func(t *testing.T) {
		client, _ := newTestClient(t)
		var dlCalls, apiCalls atomic.Int32
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			dlCalls.Add(1)
			_, _ = io.WriteString(w, testGiteeManifest)
		}))
		apiSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiCalls.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, apiSrv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		src.waitRetry = instantWaitRetry
		src.SetMirror(ports.MirrorGitee)
		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGHManifest || src.LastServed() != "github" || dlCalls.Load() != 0 || apiCalls.Load() != 3 {
			t.Fatalf("429 重试后回退失败: body=%q LastServed=%s dl=%d api=%d", got, src.LastServed(), dlCalls.Load(), apiCalls.Load())
		}
	})

	t.Run("连接失败", func(t *testing.T) {
		client, _ := newTestClient(t)
		deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		deadAPI := deadSrv.URL + "/api/v5"
		deadSrv.Close() // 关闭后端口拒绝连接，且仍是 loopback 地址

		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, testGiteeManifest)
		}))
		src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, deadAPI))
		if err != nil {
			t.Fatal(err)
		}
		src.waitRetry = instantWaitRetry
		src.SetMirror(ports.MirrorGitee)
		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGHManifest || src.LastServed() != "github" {
			t.Fatalf("连接失败回退异常: %q LastServed=%s", got, src.LastServed())
		}
	})

	t.Run("Gitee API 超 1 MiB 视为失败回退", func(t *testing.T) {
		client, _ := newTestClient(t)
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, testGiteeManifest)
		}))
		apiSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte("a"), maxManifestSize+1))
		}))
		src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, apiSrv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		src.SetMirror(ports.MirrorGitee)
		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGHManifest || src.LastServed() != "github" {
			t.Fatalf("超大 API 响应未回退: %q LastServed=%s", got, src.LastServed())
		}
	})
}

func TestGithubPathDirectAndFallbackOrder(t *testing.T) {
	t.Run("直接 latest/download", func(t *testing.T) {
		client, _ := newTestClient(t)
		var ghHits, giteeHits atomic.Int32
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ghHits.Add(1)
			if r.URL.Path != "/o/r/releases/latest/download/update-darwin-arm64.json" {
				t.Errorf("GitHub manifest 路径 = %s", r.URL.Path)
			}
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			giteeHits.Add(1)
		}))
		src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		src.SetMirror(ports.MirrorGithub)
		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGHManifest || src.LastServed() != "github" || ghHits.Load() != 1 || giteeHits.Load() != 0 {
			t.Fatalf("GitHub 直连异常: got=%q LastServed=%s gh=%d gitee=%d", got, src.LastServed(), ghHits.Load(), giteeHits.Load())
		}
	})

	t.Run("MirrorGithub 失败按序回退 Gitee", func(t *testing.T) {
		client, _ := newTestClient(t)
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "not found", http.StatusNotFound)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/v5/") {
				_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
				return
			}
			_, _ = io.WriteString(w, testGiteeManifest)
		}))
		src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		src.SetMirror(ports.MirrorGithub)
		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGiteeManifest || src.LastServed() != "gitee" {
			t.Fatalf("GitHub 优先失败回退 Gitee 异常: %q LastServed=%s", got, src.LastServed())
		}
	})
}

func TestAutoRaceConcurrentFirstSuccessAndWinnerTTL(t *testing.T) {
	client, _ := newTestClient(t)
	clock := newFakeClock(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	dir := t.TempDir()

	var ghHits, giteeAPICalls, giteeDLHits atomic.Int32
	var ghDelayNanos, giteeDelayNanos atomic.Int64
	ghDelayNanos.Store(0)
	giteeDelayNanos.Store(int64(20 * time.Millisecond)) // Gitee 慢于 GitHub 但会在宽限内完成 → 结局为成功（7 天）

	giteeStarted := make(chan struct{})
	var startOnce sync.Once

	ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ghHits.Add(1) == 1 {
			select {
			case <-giteeStarted:
			case <-time.After(2 * time.Second):
				t.Error("GitHub handler 未等到 Gitee 并发启动（疑似串行）")
			}
		}
		if d := ghDelayNanos.Load(); d > 0 {
			time.Sleep(time.Duration(d))
		}
		_, _ = io.WriteString(w, testGHManifest)
	}))
	giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v5/") {
			giteeAPICalls.Add(1)
			_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
			return
		}
		giteeDLHits.Add(1)
		startOnce.Do(func() { close(giteeStarted) })
		if d := giteeDelayNanos.Load(); d > 0 {
			time.Sleep(time.Duration(d))
		}
		_, _ = io.WriteString(w, testGiteeManifest)
	}))
	opts := testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5")
	opts.Now = clock.Now
	opts.UserDataDir = func() (string, error) { return dir, nil }
	src, err := NewSource(opts)
	if err != nil {
		t.Fatal(err)
	}

	// 首次：并发竞速，GitHub 先返回，Gitee 稍慢但在宽限内完成（另一路结局成功 → 7 天缓存）。
	start := time.Now()
	rc, err := src.Manifest(context.Background(), false)
	got := readBodyString(t, rc, err)
	elapsed := time.Since(start)
	if got != testGHManifest || src.LastServed() != "github" {
		t.Fatalf("auto 首次胜出者不是 GitHub: %q LastServed=%s", got, src.LastServed())
	}
	if elapsed >= 200*time.Millisecond {
		t.Fatalf("auto 未按首个成功者返回（等待过久）: %v", elapsed)
	}

	// 第二次（7 天有效期内）：直接走胜出者 github，另一路请求计数增量为 0。
	ghBefore, giteeDLBefore, apiBefore := ghHits.Load(), giteeDLHits.Load(), giteeAPICalls.Load()
	rc, err = src.Manifest(context.Background(), false)
	got = readBodyString(t, rc, err)
	if got != testGHManifest || ghHits.Load() != ghBefore+1 || giteeDLHits.Load() != giteeDLBefore || giteeAPICalls.Load() != apiBefore {
		t.Fatalf("胜出者缓存内第二次未直接走 github: gh +%d, giteeDL +%d, api +%d",
			ghHits.Load()-ghBefore, giteeDLHits.Load()-giteeDLBefore, giteeAPICalls.Load()-apiBefore)
	}

	// 偏好文件也记录了探测胜出者，新实例 LoadPrefs 后同样直接走胜出者。
	reloadOpts := testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5")
	reloadOpts.Now = clock.Now
	reloadOpts.UserDataDir = func() (string, error) { return dir, nil }
	reloaded, err := NewSource(reloadOpts)
	if err != nil {
		t.Fatal(err)
	}
	if err := reloaded.LoadPrefs(context.Background()); err != nil {
		t.Fatalf("LoadPrefs: %v", err)
	}
	ghBefore, giteeDLBefore = ghHits.Load(), giteeDLHits.Load()
	rc, err = reloaded.Manifest(context.Background(), false)
	got = readBodyString(t, rc, err)
	if got != testGHManifest || ghHits.Load() != ghBefore+1 || giteeDLHits.Load() != giteeDLBefore {
		t.Fatalf("持久化的胜出者缓存未生效: gh +%d giteeDL +%d", ghHits.Load()-ghBefore, giteeDLHits.Load()-giteeDLBefore)
	}

	// 缓存有效期内即使胜出者变慢（150ms）也不重新竞速：仍顺序走 github 成功返回，Gitee 不被请求。
	ghDelayNanos.Store(int64(150 * time.Millisecond))
	giteeDelayNanos.Store(0)
	ghBefore, giteeDLBefore = ghHits.Load(), giteeDLHits.Load()
	rc, err = src.Manifest(context.Background(), false)
	got = readBodyString(t, rc, err)
	if got != testGHManifest || ghHits.Load() != ghBefore+1 || giteeDLHits.Load() != giteeDLBefore {
		t.Fatalf("有效期内未沿用胜出者而改为竞速: %q gh+%d giteeDL+%d", got, ghHits.Load()-ghBefore, giteeDLHits.Load()-giteeDLBefore)
	}

	// 推进 8 天（超过 7×24h）：胜出者缓存过期，重新并发探测；此时 Gitee 快、GitHub 略慢（40ms 宽限内完成），胜出者翻转为 gitee。
	clock.Advance(8 * 24 * time.Hour)
	ghDelayNanos.Store(int64(40 * time.Millisecond))
	rc, err = src.Manifest(context.Background(), false)
	got = readBodyString(t, rc, err)
	if got != testGiteeManifest || src.LastServed() != "gitee" {
		t.Fatalf("8 天后未重新探测并选出更快的 Gitee: %q LastServed=%s", got, src.LastServed())
	}
	src.mu.Lock()
	probedAt, probedWinner := src.probedAt, src.probedMirror
	src.mu.Unlock()
	if !probedAt.Equal(clock.Now()) || probedWinner != mirrorGitee {
		t.Fatalf("8 天后重新探测未刷新胜出者缓存: probedAt=%v probedMirror=%q", probedAt, probedWinner)
	}
}

func TestAutoRaceSkipsFastFailureAndFallsBackWhenWinnerFails(t *testing.T) {
	client, _ := newTestClient(t)
	var giteeMode atomic.Int32 // 0=429, 1=正常返回 Gitee manifest
	var ghStatus atomic.Int32
	ghStatus.Store(http.StatusOK)

	ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ghStatus.Load() != http.StatusOK {
			w.WriteHeader(int(ghStatus.Load()))
			return
		}
		time.Sleep(60 * time.Millisecond)
		_, _ = io.WriteString(w, testGHManifest)
	}))
	giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v5/") {
			if giteeMode.Load() == 0 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
			return
		}
		_, _ = io.WriteString(w, testGiteeManifest)
	}))
	src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5"))
	if err != nil {
		t.Fatal(err)
	}
	src.waitRetry = instantWaitRetry

	// Gitee 429（重试仍失败），GitHub 60ms 后成功：取首个「成功」者而非首个返回。
	rc, err := src.Manifest(context.Background(), false)
	got := readBodyString(t, rc, err)
	if got != testGHManifest || src.LastServed() != "github" {
		t.Fatalf("auto 竞速未忽略快速失败的一路: %q LastServed=%s", got, src.LastServed())
	}

	// 胜出者 github 在缓存有效期内失败（500）：回退另一镜像 gitee 并清除胜出者缓存。
	giteeMode.Store(1)
	ghStatus.Store(http.StatusInternalServerError)
	rc, err = src.Manifest(context.Background(), false)
	got = readBodyString(t, rc, err)
	if got != testGiteeManifest || src.LastServed() != "gitee" {
		t.Fatalf("缓存胜出者失败后未回退: %q LastServed=%s", got, src.LastServed())
	}
	if src.cachedProbeWinner() != "" {
		t.Fatal("缓存胜出者失败靠兜底成功后未清除胜出者缓存")
	}
}

func TestAutoRaceGiteeWinsAndCaches(t *testing.T) {
	client, _ := newTestClient(t)
	var ghHits atomic.Int32

	ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ghHits.Add(1)
		time.Sleep(15 * time.Millisecond) // 慢于 Gitee 但宽限内完成 → 另一路结局成功
		_, _ = io.WriteString(w, testGHManifest)
	}))
	giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v5/") {
			_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
			return
		}
		_, _ = io.WriteString(w, testGiteeManifest)
	}))
	src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5"))
	if err != nil {
		t.Fatal(err)
	}
	rc, err := src.Manifest(context.Background(), false)
	got := readBodyString(t, rc, err)
	if got != testGiteeManifest || src.LastServed() != "gitee" {
		t.Fatalf("Gitee 竞速胜出异常: %q LastServed=%s", got, src.LastServed())
	}
	ghBefore := ghHits.Load()
	rc, err = src.Manifest(context.Background(), false)
	got = readBodyString(t, rc, err)
	if got != testGiteeManifest || ghHits.Load() != ghBefore {
		t.Fatalf("Gitee 胜出后第二次仍请求了 GitHub: gh=%d", ghHits.Load())
	}
}

func serveManifestFrom(t *testing.T, src *Source, mirror ports.UpdateMirror) {
	t.Helper()
	src.SetMirror(mirror)
	rc, err := src.Manifest(context.Background(), false)
	readBodyString(t, rc, err)
}

type openFixture struct {
	src         *Source
	ghBase      string
	giteeHits   *atomic.Int32
	ghHits      *atomic.Int32
	ghPaths     *[]string
	pathsMu     *sync.Mutex
	giteeAssets func(w http.ResponseWriter, r *http.Request) // 可选覆盖
}

func newOpenFixture(t *testing.T) *openFixture {
	t.Helper()
	client, _ := newTestClient(t)
	f := &openFixture{
		giteeHits: &atomic.Int32{},
		ghHits:    &atomic.Int32{},
		ghPaths:   &[]string{},
		pathsMu:   &sync.Mutex{},
	}
	ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.pathsMu.Lock()
		*f.ghPaths = append(*f.ghPaths, r.URL.Path)
		f.pathsMu.Unlock()
		if strings.Contains(r.URL.Path, "/releases/latest/download/") {
			_, _ = io.WriteString(w, testGHManifest)
			return
		}
		f.ghHits.Add(1)
		_, _ = io.WriteString(w, "github-asset-body")
	}))
	giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v5/") {
			_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
			return
		}
		if f.giteeAssets != nil {
			f.giteeAssets(w, r)
			return
		}
		f.giteeHits.Add(1)
		_, _ = io.WriteString(w, "gitee-asset-body")
	}))
	src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5"))
	if err != nil {
		t.Fatal(err)
	}
	src.waitRetry = instantWaitRetry
	f.src = src
	f.ghBase = ghSrv.URL
	return f
}

func TestOpenRewritesGiteePrefixAndFallbacks(t *testing.T) {
	t.Run("LastServed=gitee 时改写为本仓库 Gitee 资产", func(t *testing.T) {
		f := newOpenFixture(t)
		serveManifestFrom(t, f.src, ports.MirrorGitee)
		f.giteeHits.Store(0)

		asset := f.ghBase + "/o/r/releases/download/v1.2.0/pkg.tar.gz"
		rc, err := f.src.Open(context.Background(), asset)
		got := readBodyString(t, rc, err)
		if got != "gitee-asset-body" || f.giteeHits.Load() != 1 || f.ghHits.Load() != 0 {
			t.Fatalf("Open 未走 Gitee 改写: %q gitee=%d gh=%d", got, f.giteeHits.Load(), f.ghHits.Load())
		}
	})

	t.Run("Gitee 资产 500 时回退 GitHub 原 URL", func(t *testing.T) {
		f := newOpenFixture(t)
		f.giteeAssets = func(w http.ResponseWriter, r *http.Request) {
			f.giteeHits.Add(1)
			if strings.Contains(r.URL.Path, "update-") {
				_, _ = io.WriteString(w, testGiteeManifest)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
		}
		serveManifestFrom(t, f.src, ports.MirrorGitee)
		f.giteeHits.Store(0)

		asset := f.ghBase + "/o/r/releases/download/v1.2.0/pkg.tar.gz"
		rc, err := f.src.Open(context.Background(), asset)
		got := readBodyString(t, rc, err)
		// Gitee 资产 500 先经完整 3 次重试，再回退原 GitHub URL（1 次成功）。
		if got != "github-asset-body" || f.giteeHits.Load() != 3 || f.ghHits.Load() != 1 {
			t.Fatalf("Gitee 500 重试后回退 GitHub 异常: %q gitee=%d gh=%d", got, f.giteeHits.Load(), f.ghHits.Load())
		}
	})

	t.Run("Gitee 资产连接失败回退 GitHub 原 URL", func(t *testing.T) {
		f := newOpenFixture(t)
		serveManifestFrom(t, f.src, ports.MirrorGitee)

		dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		deadBase := dead.URL
		dead.Close()
		// 用新 Source 指定不可达的 GiteeBase，并预置 LastServed 为 gitee。
		opts := testOpts(f.src.client, f.ghBase, deadBase, f.src.giteeAPIBase)
		src2, err := NewSource(opts)
		if err != nil {
			t.Fatal(err)
		}
		src2.waitRetry = instantWaitRetry
		src2.setLastServed("gitee")

		asset := f.ghBase + "/o/r/releases/download/v1.2.0/pkg.tar.gz"
		rc, err := src2.Open(context.Background(), asset)
		got := readBodyString(t, rc, err)
		if got != "github-asset-body" || f.ghHits.Load() != 1 {
			t.Fatalf("Gitee 资产连接失败未回退 GitHub: %q gh=%d", got, f.ghHits.Load())
		}
	})

	t.Run("LastServed 非 gitee（空或 github）不改写", func(t *testing.T) {
		f := newOpenFixture(t)
		asset := f.ghBase + "/o/r/releases/download/v1.2.0/pkg.tar.gz"
		rc, err := f.src.Open(context.Background(), asset)
		got := readBodyString(t, rc, err)
		if got != "github-asset-body" || f.giteeHits.Load() != 0 {
			t.Fatalf("LastServed 为空时不应改写: %q gitee=%d", got, f.giteeHits.Load())
		}
		serveManifestFrom(t, f.src, ports.MirrorGithub)
		ghBefore := f.ghHits.Load()
		rc, err = f.src.Open(context.Background(), asset)
		got = readBodyString(t, rc, err)
		if got != "github-asset-body" || f.giteeHits.Load() != 0 || f.ghHits.Load() != ghBefore+1 {
			t.Fatalf("LastServed=github 时不应改写: %q gitee=%d gh+%d", got, f.giteeHits.Load(), f.ghHits.Load()-ghBefore)
		}
	})

	t.Run("别的 owner/repo 或相似前缀不改写", func(t *testing.T) {
		f := newOpenFixture(t)
		serveManifestFrom(t, f.src, ports.MirrorGitee)
		giteeBefore, ghBefore := f.giteeHits.Load(), f.ghHits.Load()

		candidates := []string{
			f.ghBase + "/other/repo/releases/download/v1.2.0/a.zip",
			f.ghBase + "/o/r2/releases/download/v1.2.0/a.zip",
			f.ghBase + "/o/r/releases/download-other/v1.2.0/a.zip",
			f.ghBase + "/o/r/latest/download/v1.2.0/a.zip",
		}
		for _, u := range candidates {
			rc, err := f.src.Open(context.Background(), u)
			got := readBodyString(t, rc, err)
			if got != "github-asset-body" {
				t.Fatalf("不应改写的 URL %s 返回 %q", u, got)
			}
		}
		if f.giteeHits.Load() != giteeBefore || f.ghHits.Load() != ghBefore+int32(len(candidates)) {
			t.Fatalf("非目标前缀触发了改写: gitee+%d gh+%d", f.giteeHits.Load()-giteeBefore, f.ghHits.Load()-ghBefore)
		}
		f.pathsMu.Lock()
		defer f.pathsMu.Unlock()
		paths := *f.ghPaths
		last := paths[len(paths)-len(candidates):]
		for i, u := range candidates {
			wantPath := strings.TrimPrefix(u, f.ghBase)
			if last[i] != wantPath {
				t.Fatalf("第 %d 个请求路径 = %q, want %q", i, last[i], wantPath)
			}
		}
	})

	t.Run("Gitee 资产 302 跟随到另一 loopback 路径", func(t *testing.T) {
		client, _ := newTestClient(t)
		var cdnHits atomic.Int32
		cdnSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cdnHits.Add(1)
			if r.URL.Path != "/cdn/v1.2.0/pkg.tar.gz" || r.Header.Get("User-Agent") != "flow-router-updater" {
				t.Errorf("CDN 请求异常: path=%s UA=%s", r.URL.Path, r.Header.Get("User-Agent"))
			}
			_, _ = io.WriteString(w, "cdn-redirected-body")
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasPrefix(r.URL.Path, "/api/v5/"):
				_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
			case strings.Contains(r.URL.Path, "update-"):
				_, _ = io.WriteString(w, testGiteeManifest)
			case strings.HasPrefix(r.URL.Path, "/o/r/releases/download/"):
				http.Redirect(w, r, cdnSrv.URL+"/cdn/v1.2.0/pkg.tar.gz", http.StatusFound)
			default:
				http.NotFound(w, r)
			}
		}))
		src, err := NewSource(testOpts(client, "http://127.0.0.1:1", giteeSrv.URL, giteeSrv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		serveManifestFrom(t, src, ports.MirrorGitee)

		ghLike := src.githubBase + "/o/r/releases/download/v1.2.0/pkg.tar.gz"
		rc, err := src.Open(context.Background(), ghLike)
		got := readBodyString(t, rc, err)
		if got != "cdn-redirected-body" || cdnHits.Load() != 1 {
			t.Fatalf("302 跟随失败: %q cdnHits=%d", got, cdnHits.Load())
		}
	})

}

func TestOpenUsesGiteeRepoPathForRewrite(t *testing.T) {
	client, _ := newTestClient(t)
	var gotGiteePath atomic.Value
	giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotGiteePath.Store(r.URL.Path)
		_, _ = io.WriteString(w, "from-gitee-cn-repo")
	}))
	src, err := NewSource(Options{
		Github: "gh-owner/app", Gitee: "gitee-owner/app", Target: "darwin-arm64", Client: client,
		GithubBase: "https://github.com", GiteeBase: giteeSrv.URL, GiteeAPIBase: giteeSrv.URL + "/api/v5",
	})
	if err != nil {
		t.Fatal(err)
	}
	src.setLastServed("gitee")
	asset := "https://github.com/gh-owner/app/releases/download/v1.0.0/pkg.tar.gz"
	rc, err := src.Open(context.Background(), asset)
	got := readBodyString(t, rc, err)
	if got != "from-gitee-cn-repo" {
		t.Fatalf("不同 owner/repo 改写失败: %q", got)
	}
	if p, _ := gotGiteePath.Load().(string); p != "/gitee-owner/app/releases/download/v1.0.0/pkg.tar.gz" {
		t.Fatalf("改写后的 Gitee 路径 = %q", p)
	}
}

func TestOpenNon200ReturnsError(t *testing.T) {
	client, _ := newTestClient(t)
	srv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	src, err := NewSource(testOpts(client, srv.URL, srv.URL, srv.URL+"/api/v5"))
	if err != nil {
		t.Fatal(err)
	}
	rc, err := src.Open(context.Background(), srv.URL+"/o/r/releases/download/v1/a.tar.gz")
	if err == nil || rc != nil {
		t.Fatalf("非 200 的 Open 应报错: rc=%v err=%v", rc, err)
	}
}

func TestSecuritySchemeLoopbackAndRedirectPolicy(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{raw: "https://github.com/o/r", want: true},
		{raw: "http://localhost:8080/x", want: true},
		{raw: "http://LOCALHOST:8080/x", want: true},
		{raw: "http://127.0.0.1:8080/x", want: true},
		{raw: "http://[::1]:8080/x", want: true},
		{raw: "http://example.com/x", want: false},
		{raw: "http://localhost.example.com/x", want: false},
		{raw: "http://127.0.0.1.evil.example/x", want: false},
		{raw: "http://192.168.1.10/x", want: false},
		{raw: "http://[2001:db8::1]/x", want: false},
		{raw: "ftp://example.com/x", want: false},
		{raw: "file:///etc/passwd", want: false},
		{raw: "example.com/x", want: false},
	} {
		if err := checkFeedURL(tc.raw); (err == nil) != tc.want {
			t.Errorf("checkFeedURL(%q) err=%v, wantOK=%v", tc.raw, err, tc.want)
		}
	}

	client, guard := newTestClient(t)
	src, err := NewSource(testOpts(client, "https://github.com", "https://gitee.com", "https://gitee.com/api/v5"))
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"http://example.com/x", "ftp://example.com/x", "file:///etc/passwd"} {
		rc, err := src.Open(context.Background(), u)
		if err == nil || rc != nil {
			t.Fatalf("Open 未拒绝非安全地址 %s", u)
		}
	}

	// 302 跳转到非回环 http：CheckRedirect 在发起新传输前拦截。
	jumpSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/never", http.StatusFound)
	}))
	rc, err := src.Open(context.Background(), jumpSrv.URL+"/start")
	if err == nil || rc != nil {
		t.Fatal("302 到非回环 HTTP 未被拒绝")
	}
	if guard.denied.Load() != 0 {
		t.Fatalf("存在到达 RoundTrip 的非 loopback 请求: %d", guard.denied.Load())
	}

	// Manifest 自身 Base 为公网 HTTP 也在请求前拒绝。
	src2, err := NewSource(testOpts(client, "http://example.com", "http://example.com", "http://example.com/api/v5"))
	if err != nil {
		t.Fatal(err)
	}
	src2.SetMirror(ports.MirrorGithub)
	if _, err := src2.Manifest(context.Background(), false); err == nil || src2.LastServed() != "" {
		t.Fatalf("http 公网 Base 未被拒绝: err=%v LastServed=%s", err, src2.LastServed())
	}
	if guard.denied.Load() != 0 {
		t.Fatalf("公网 HTTP 请求泄漏到传输层: %d", guard.denied.Load())
	}

	// loopback http（127.0.0.1 与 localhost）均允许。
	ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, testGHManifest)
	}))
	src3, err := NewSource(testOpts(client, ghSrv.URL, ghSrv.URL, ghSrv.URL+"/api/v5"))
	if err != nil {
		t.Fatal(err)
	}
	src3.SetMirror(ports.MirrorGithub)
	rc, err = src3.Manifest(context.Background(), false)
	readBodyString(t, rc, err)
	localhostURL := strings.Replace(ghSrv.URL, "127.0.0.1", "localhost", 1) + "/o/r/releases/latest/download/update-darwin-arm64.json"
	rc, err = src3.Open(context.Background(), localhostURL)
	if got := readBodyString(t, rc, err); got != testGHManifest {
		t.Fatalf("localhost loopback 请求失败: %q", got)
	}

	// 尊重 ctx 取消。
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := src3.Manifest(canceled, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("Manifest 未尊重 ctx 取消: %v", err)
	}
	if _, err := src3.Open(canceled, localhostURL); !errors.Is(err, context.Canceled) {
		t.Fatalf("Open 未尊重 ctx 取消: %v", err)
	}
}

func TestManifestSizeLimit(t *testing.T) {
	t.Run("超过 1 MiB 报错且不记 LastServed", func(t *testing.T) {
		client, _ := newTestClient(t)
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte("x"), maxManifestSize+1))
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/v5/") {
				_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
				return
			}
			_, _ = w.Write(bytes.Repeat([]byte("y"), maxManifestSize+1))
		}))
		src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range []ports.UpdateMirror{ports.MirrorGithub, ports.MirrorGitee, ports.MirrorAuto} {
			src.SetMirror(m)
			rc, err := src.Manifest(context.Background(), false)
			if err == nil {
				if rc != nil {
					rc.Close()
				}
				t.Fatalf("超过 1 MiB 的 manifest 未报错（mirror=%s）", m)
			}
		}
		if src.LastServed() != "" {
			t.Fatalf("超限 manifest 不应更新 LastServed: %s", src.LastServed())
		}
	})

	t.Run("恰好 1 MiB 允许返回完整内容", func(t *testing.T) {
		client, _ := newTestClient(t)
		exact := make([]byte, maxManifestSize)
		for i := range exact {
			exact[i] = ' '
		}
		copy(exact, testGHManifest)
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(exact)
		}))
		src, err := NewSource(testOpts(client, ghSrv.URL, "http://127.0.0.1:1", "http://127.0.0.1:1/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		src.SetMirror(ports.MirrorGithub)
		rc, err := src.Manifest(context.Background(), false)
		if err != nil {
			t.Fatalf("恰好 1 MiB 应允许: %v", err)
		}
		defer rc.Close()
		got, err := io.ReadAll(rc)
		if err != nil || !bytes.Equal(got, exact) {
			t.Fatalf("恰好 1 MiB 内容读取不符: len=%d err=%v", len(got), err)
		}
	})

	t.Run("auto 竞速中超限一路不算成功", func(t *testing.T) {
		client, _ := newTestClient(t)
		ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(50 * time.Millisecond)
			_, _ = io.WriteString(w, testGHManifest)
		}))
		giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/v5/") {
				_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
				return
			}
			_, _ = w.Write(bytes.Repeat([]byte("x"), maxManifestSize+2))
		}))
		src, err := NewSource(testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5"))
		if err != nil {
			t.Fatal(err)
		}
		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if got != testGHManifest || src.LastServed() != "github" {
			t.Fatalf("auto 竞速未跳过超限镜像: %q LastServed=%s", got, src.LastServed())
		}
	})
}

func TestDebugEnvOverrideRules(t *testing.T) {
	client, _ := newTestClient(t)
	debugSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"version":"1.2.0","src":"debug"}`)
	}))
	giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v5/") {
			_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
			return
		}
		if strings.Contains(r.URL.Path, "update-") {
			_, _ = io.WriteString(w, testGiteeManifest)
			return
		}
		_, _ = io.WriteString(w, "gitee-asset-from-debug-prefix-test")
	}))

	t.Run("loopback http 生效覆盖 manifest 与资产前缀", func(t *testing.T) {
		t.Setenv(debugEnv, debugSrv.URL)
		opts := testOpts(client, "", giteeSrv.URL, giteeSrv.URL+"/api/v5")
		src, err := NewSource(opts)
		if err != nil {
			t.Fatal(err)
		}
		if src.githubBase != debugSrv.URL {
			t.Fatalf("githubBase 未被 debug 钩子覆盖: %s", src.githubBase)
		}
		src.SetMirror(ports.MirrorGithub)
		rc, err := src.Manifest(context.Background(), false)
		got := readBodyString(t, rc, err)
		if !strings.Contains(got, `"debug"`) {
			t.Fatalf("manifest 未从 debug 服务获取: %q", got)
		}

		// manifest 来自 Gitee 后，以 debug 地址拼接的 GitHub 资产前缀同样参与改写。
		serveManifestFrom(t, src, ports.MirrorGitee)
		ghStyleAsset := src.githubBase + "/o/r/releases/download/v1.2.0/a.zip"
		rc, err = src.Open(context.Background(), ghStyleAsset)
		assetGot := readBodyString(t, rc, err)
		if assetGot != "gitee-asset-from-debug-prefix-test" {
			t.Fatalf("资产前缀未按 debug 覆盖的 GithubBase 拼接: %q", assetGot)
		}
	})

	for _, bad := range []string{
		"http://example.com:8080",
		"https://127.0.0.1:8080",
		"http://localhost.evil.example:8080",
		"not-a-url",
	} {
		t.Run("忽略非法钩子 "+bad, func(t *testing.T) {
			t.Setenv(debugEnv, bad)
			src, err := NewSource(testOpts(client, "https://gh.example.test", giteeSrv.URL, giteeSrv.URL+"/api/v5"))
			if err != nil {
				t.Fatal(err)
			}
			if src.githubBase != "https://gh.example.test" {
				t.Fatalf("非法 debug 值不应覆盖 GithubBase: %s", src.githubBase)
			}
			srcDefault, err := NewSource(testOpts(client, "", giteeSrv.URL, giteeSrv.URL+"/api/v5"))
			if err != nil {
				t.Fatal(err)
			}
			if srcDefault.githubBase != defaultGithubBase {
				t.Fatalf("默认 GithubBase 被非法 debug 值改变: %s", srcDefault.githubBase)
			}
		})
	}
}
