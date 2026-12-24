package updatefeed

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"flow-router/internal/ports"
)

func newPrefsSource(t *testing.T, dirFn func() (string, error)) *Source {
	t.Helper()
	opts := testOpts(nil, "https://github.com", "https://gitee.com", "https://gitee.com/api/v5")
	opts.UserDataDir = dirFn
	src, err := NewSource(opts)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestPrefsSaveLoadRoundTripAndPermissions(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "nested", "user-data") // 尚不存在的多级目录
	dirFn := func() (string, error) { return dir, nil }

	clock := newFakeClock(time.Date(2026, 12, 20, 8, 30, 0, 0, time.UTC))
	opts := testOpts(nil, "https://github.com", "https://gitee.com", "https://gitee.com/api/v5")
	opts.UserDataDir = dirFn
	opts.Now = clock.Now
	src1, err := NewSource(opts)
	if err != nil {
		t.Fatal(err)
	}
	src1.SetMirror(ports.MirrorGitee)
	src1.mu.Lock()
	src1.probedMirror = mirrorGitee
	src1.probedAt = clock.Now()
	src1.mu.Unlock()

	if err := src1.SavePrefs(context.Background()); err != nil {
		t.Fatalf("SavePrefs: %v", err)
	}

	path := filepath.Join(dir, prefsFileName)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("偏好文件不存在: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("偏好文件权限 = %o, want 600", perm)
	}
	dirInfo, err := os.Stat(dir)
	if err != nil || !dirInfo.IsDir() {
		t.Fatalf("目录未创建: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("新建目录权限 = %o, want 700", perm)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != prefsFileName {
		t.Fatalf("目录中残留临时文件: entries=%v err=%v", entries, err)
	}

	// 已有宽权限文件时原子替换后仍收紧为 0600。
	if err := os.WriteFile(path, []byte(`{"mirror":"github"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := src1.SavePrefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("覆盖已有文件后权限未收紧到 0600: info=%v err=%v", info, err)
	}

	src2 := newPrefsSource(t, dirFn)
	if err := src2.LoadPrefs(context.Background()); err != nil {
		t.Fatalf("LoadPrefs: %v", err)
	}
	if src2.Mirror() != ports.MirrorGitee || src1.Mirror() != src2.Mirror() {
		t.Fatalf("重载 mirror 不一致: got=%s", src2.Mirror())
	}
	src2.mu.Lock()
	loadedProbed, loadedAt := src2.probedMirror, src2.probedAt
	src2.mu.Unlock()
	if loadedProbed != mirrorGitee || !loadedAt.Equal(clock.Now()) {
		t.Fatalf("重载探测缓存不一致: mirror=%q at=%v, want %s at %v", loadedProbed, loadedAt, mirrorGitee, clock.Now())
	}
}

func TestPrefsPersistedProbedWinnerDrivesAuto(t *testing.T) {
	client, _ := newTestClient(t)
	clock := newFakeClock(time.Date(2026, 12, 20, 8, 30, 0, 0, time.UTC))
	dir := t.TempDir()

	var ghHits, giteeHits atomic.Int32
	ghSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ghHits.Add(1)
		time.Sleep(15 * time.Millisecond)
		_, _ = io.WriteString(w, testGHManifest)
	}))
	giteeSrv := newLoopbackServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		giteeHits.Add(1)
		if strings.HasPrefix(r.URL.Path, "/api/v5/") {
			_, _ = io.WriteString(w, `{"tag_name":"v1.2.0"}`)
			return
		}
		_, _ = io.WriteString(w, testGiteeManifest)
	}))

	// 第一次 auto 探测：GitHub 慢 15ms、Gitee 先返回，胜出者 gitee 随 Source 落盘。
	opts1 := testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5")
	opts1.UserDataDir = func() (string, error) { return dir, nil }
	opts1.Now = clock.Now
	src1, err := NewSource(opts1)
	if err != nil {
		t.Fatal(err)
	}
	rc, err := src1.Manifest(context.Background(), false)
	if got := readBodyString(t, rc, err); got != testGiteeManifest {
		t.Fatalf("首次 auto 应由 Gitee 胜出: %q", got)
	}

	// 第二次：新实例 LoadPrefs 后直接走持久化的 gitee 胜出者，不再并发探测 GitHub。
	opts2 := testOpts(client, ghSrv.URL, giteeSrv.URL, giteeSrv.URL+"/api/v5")
	opts2.UserDataDir = func() (string, error) { return dir, nil }
	opts2.Now = clock.Now
	src2, err := NewSource(opts2)
	if err != nil {
		t.Fatal(err)
	}
	if err := src2.LoadPrefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	giteeBefore := giteeHits.Load()
	ghBefore := ghHits.Load()
	rc, err = src2.Manifest(context.Background(), false)
	if got := readBodyString(t, rc, err); got != testGiteeManifest {
		t.Fatalf("LoadPrefs 后 auto 未沿用 gitee 胜出者: %q", got)
	}
	if ghHits.Load() != ghBefore {
		t.Fatalf("持久化胜出者生效期间仍探测了 GitHub: gh+%d", ghHits.Load()-ghBefore)
	}
	if giteeHits.Load() <= giteeBefore {
		t.Fatal("LoadPrefs 后未请求 Gitee manifest")
	}
}

func TestPrefsMissingEmptyAndInvalidFile(t *testing.T) {
	dir := t.TempDir()
	src := newPrefsSource(t, func() (string, error) { return dir, nil })
	src.SetMirror(ports.MirrorGithub)

	// 文件不存在：返回 nil 且恢复零值（Mirror 为空视为 auto）。
	if err := src.LoadPrefs(context.Background()); err != nil {
		t.Fatalf("文件不存在应返回 nil: %v", err)
	}
	if src.Mirror() != ports.MirrorAuto {
		t.Fatalf("缺失文件未恢复 auto: %s", src.Mirror())
	}

	// 显式空 mirror 字段同样视为 auto。
	path := filepath.Join(dir, prefsFileName)
	if err := os.WriteFile(path, []byte(`{"mirror":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	src.SetMirror(ports.MirrorGitee)
	if err := src.LoadPrefs(context.Background()); err != nil || src.Mirror() != ports.MirrorAuto {
		t.Fatalf("空 mirror 字段未视为 auto: mirror=%s err=%v", src.Mirror(), err)
	}

	// 非法 probedMirror 值不进入有效缓存。
	if err := os.WriteFile(path, []byte(`{"mirror":"github","probedMirror":"ftp","probedAt":"2026-12-20T08:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := src.LoadPrefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if src.Mirror() != ports.MirrorGithub || src.cachedProbeWinner() != "" {
		t.Fatalf("非法 probedMirror 未忽略: mirror=%s probed=%q", src.Mirror(), src.cachedProbeWinner())
	}

	// 损坏 JSON 返回错误且不修改当前内存值。
	if err := os.WriteFile(path, []byte(`{"mirror":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := src.LoadPrefs(context.Background()); err == nil {
		t.Fatal("损坏 JSON 未报错")
	}
	if src.Mirror() != ports.MirrorGithub {
		t.Fatalf("解析失败不应改变内存 mirror: %s", src.Mirror())
	}
}

func TestPrefsNilDirNoOpAndErrorPaths(t *testing.T) {
	ctx := context.Background()
	noPersist := newPrefsSource(t, nil)
	noPersist.SetMirror(ports.MirrorGitee)
	if err := noPersist.SavePrefs(ctx); err != nil {
		t.Fatalf("UserDataDir=nil 时 SavePrefs 应为 no-op: %v", err)
	}
	if err := noPersist.LoadPrefs(ctx); err != nil {
		t.Fatalf("UserDataDir=nil 时 LoadPrefs 应为 no-op: %v", err)
	}
	if noPersist.Mirror() != ports.MirrorGitee {
		t.Fatalf("no-op 不应改变 Mirror: %s", noPersist.Mirror())
	}

	sentinel := errors.New("无法获取用户数据目录")
	badDir := newPrefsSource(t, func() (string, error) { return "", sentinel })
	if err := badDir.SavePrefs(ctx); !errors.Is(err, sentinel) {
		t.Fatalf("SavePrefs 未透传目录错误: %v", err)
	}
	if err := badDir.LoadPrefs(ctx); !errors.Is(err, sentinel) {
		t.Fatalf("LoadPrefs 未透传目录错误: %v", err)
	}

	emptyDir := newPrefsSource(t, func() (string, error) { return "", nil })
	if err := emptyDir.SavePrefs(ctx); err == nil {
		t.Fatal("空目录字符串不应允许 SavePrefs 写入 cwd")
	}
	if err := emptyDir.LoadPrefs(ctx); err == nil {
		t.Fatal("空目录字符串不应允许 LoadPrefs 读取 cwd")
	}

	// 目录被取消的 ctx：不写文件。
	cancelDir := filepath.Join(t.TempDir(), "canceled")
	canceledSrc := newPrefsSource(t, func() (string, error) { return cancelDir, nil })
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := canceledSrc.SavePrefs(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消 ctx 的 SavePrefs 应返回 Canceled: %v", err)
	}
	if err := canceledSrc.LoadPrefs(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消 ctx 的 LoadPrefs 应返回 Canceled: %v", err)
	}
	if _, err := os.Stat(cancelDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("取消的 SavePrefs 不应创建目录: %v", err)
	}

	// SavePrefs 序列化内容字段符合 Prefs 标签。
	dir := t.TempDir()
	src := newPrefsSource(t, func() (string, error) { return dir, nil })
	src.SetMirror(ports.MirrorGithub)
	if err := src.SavePrefs(ctx); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, prefsFileName))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["mirror"] != "github" {
		t.Fatalf("JSON 字段名 mirror 不符: %s", raw)
	}
}
