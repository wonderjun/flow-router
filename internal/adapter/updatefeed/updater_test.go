package updatefeed

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"flow-router/internal/ports"
	"flow-router/internal/ports/portstest"
)

func TestUpdaterForwardsPluginFunctions(t *testing.T) {
	src := newPrefsSource(t, func() (string, error) { return t.TempDir(), nil })
	u := NewUpdater(src)
	if u == nil {
		t.Fatal("NewUpdater 返回 nil")
	}
	internal, ok := u.(*updater)
	if !ok {
		t.Fatalf("NewUpdater 具体类型 = %T, want *updater", u)
	}

	// 替换全部插件函数接缝：若误触插件全局单例会因未注册插件直接 panic。
	var (
		checkCalls   int
		autoState    = true
		autoSetArgs  []bool
		enabledCalls int
		lastTime     = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	)
	internal.enabled = func() bool { enabledCalls++; return enabledCalls == 1 }
	internal.check = func() { checkCalls++ }
	internal.automaticChecks = func() bool { return autoState }
	internal.setAutomaticChecks = func(on bool) {
		autoSetArgs = append(autoSetArgs, on)
		autoState = on
	}
	internal.lastCheck = func() time.Time { return lastTime }
	internal.availableVersion = func() string { return "1.4.0" }

	if !u.Enabled() || enabledCalls != 1 {
		t.Fatalf("Enabled 首次转发异常: calls=%d", enabledCalls)
	}
	if u.Enabled() || enabledCalls != 2 {
		t.Fatalf("Enabled 第二次转发异常: calls=%d", enabledCalls)
	}
	u.Check()
	u.Check()
	if checkCalls != 2 {
		t.Fatalf("Check 转发次数 = %d, want 2", checkCalls)
	}
	if !u.AutomaticChecks() {
		t.Fatal("AutomaticChecks 初值转发异常")
	}
	u.SetAutomaticChecks(false)
	u.SetAutomaticChecks(true)
	if !u.AutomaticChecks() || !slices.Equal(autoSetArgs, []bool{false, true}) {
		t.Fatalf("SetAutomaticChecks 转发异常: args=%v now=%v", autoSetArgs, u.AutomaticChecks())
	}
	if !u.LastCheck().Equal(lastTime) {
		t.Fatalf("LastCheck 转发异常: %v", u.LastCheck())
	}
	if u.AvailableVersion() != "1.4.0" {
		t.Fatalf("AvailableVersion 转发异常: %q", u.AvailableVersion())
	}
}

func TestUpdaterDefaultEnabledBindsMyGo(t *testing.T) {
	// go test 未注入 mygo build 的 packageUpdateFeed/packageUpdateKey，mygo.Updater.Enabled() 恒为 false。
	src := newPrefsSource(t, nil)
	u := NewUpdater(src)
	if u.Enabled() {
		t.Fatal("默认 enabled 字段未绑定 mygo.Updater.Enabled")
	}
}

func TestUpdaterSetMirrorImmediateAndPersistsAsync(t *testing.T) {
	dir := t.TempDir()
	src := newPrefsSource(t, func() (string, error) { return dir, nil })
	u := NewUpdater(src).(*updater)

	var asyncCalls atomic.Int32
	u.async = func(fn func()) {
		asyncCalls.Add(1)
		fn() // 测试同步执行注入点
	}

	u.SetMirror(ports.MirrorGitee)
	if u.Mirror() != ports.MirrorGitee || src.Mirror() != ports.MirrorGitee {
		t.Fatalf("SetMirror 后 Mirror() 未立即变化: %v", u.Mirror())
	}
	path := filepath.Join(dir, prefsFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("SetMirror 后偏好文件未写入: %v", err)
	}
	var p Prefs
	if err := json.Unmarshal(raw, &p); err != nil || p.Mirror != ports.MirrorGitee {
		t.Fatalf("落盘 mirror 不符: %s err=%v", raw, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("偏好文件权限异常: info=%v err=%v", info, err)
	}

	u.SetMirror(ports.MirrorGithub)
	if u.Mirror() != ports.MirrorGithub || asyncCalls.Load() != 2 {
		t.Fatalf("第二次 SetMirror 状态/async 计数异常: mirror=%s async=%d", u.Mirror(), asyncCalls.Load())
	}
}

func TestUpdaterLoadPrefsAppliesSavedMirror(t *testing.T) {
	dir := t.TempDir()
	writer := newPrefsSource(t, func() (string, error) { return dir, nil })
	writer.SetMirror(ports.MirrorGitee)
	if err := writer.SavePrefs(context.Background()); err != nil {
		t.Fatal(err)
	}

	src := newPrefsSource(t, func() (string, error) { return dir, nil })
	u := NewUpdater(src)
	if u.Mirror() != ports.MirrorAuto {
		t.Fatalf("新实例默认 Mirror 应为 auto: %s", u.Mirror())
	}
	if err := u.LoadPrefs(context.Background()); err != nil {
		t.Fatalf("LoadPrefs: %v", err)
	}
	if u.Mirror() != ports.MirrorGitee || src.Mirror() != ports.MirrorGitee {
		t.Fatalf("LoadPrefs 未把文件 mirror 应用到 Mirror(): %s", u.Mirror())
	}
}

func TestUpdaterSetMirrorBackgroundAsyncConvergesAndSaveErrorSafe(t *testing.T) {
	// 并发多次 SetMirror 走真实后台 goroutine（wg 跟踪确保测试结束前全部退出）。
	t.Run("并发后台保存收敛到最新值", func(t *testing.T) {
		dir := t.TempDir()
		src := newPrefsSource(t, func() (string, error) { return dir, nil })
		u := NewUpdater(src).(*updater)
		var wg sync.WaitGroup
		u.async = func(fn func()) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				fn()
			}()
		}

		u.SetMirror(ports.MirrorGitee)
		u.SetMirror(ports.MirrorGithub)
		if u.Mirror() != ports.MirrorGithub {
			t.Fatalf("连续 SetMirror 后内存 mirror 应立即为最新值: %s", u.Mirror())
		}
		wg.Wait()

		raw, err := os.ReadFile(filepath.Join(dir, prefsFileName))
		if err != nil {
			t.Fatal(err)
		}
		var p Prefs
		if err := json.Unmarshal(raw, &p); err != nil || p.Mirror != ports.MirrorGithub {
			t.Fatalf("后台并发落盘未收敛到最新值: %s err=%v", raw, err)
		}
	})

	// 完全不替换 async（默认 go fn()）单次写入也能落盘。
	t.Run("默认 async 单次落盘", func(t *testing.T) {
		dir := t.TempDir()
		src := newPrefsSource(t, func() (string, error) { return dir, nil })
		u := NewUpdater(src)
		u.SetMirror(ports.MirrorGitee)

		path := filepath.Join(dir, prefsFileName)
		deadline := time.Now().Add(3 * time.Second)
		for {
			raw, err := os.ReadFile(path)
			if err == nil {
				var p Prefs
				if json.Unmarshal(raw, &p) == nil && p.Mirror == ports.MirrorGitee {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatal("默认 async 未在超时内完成偏好落盘")
			}
			time.Sleep(5 * time.Millisecond)
		}
		// 等待 prefsMu 空闲，确保后台 SavePrefs 关键区已完成。
		src.prefsMu.Lock()
		src.prefsMu.Unlock()
	})

	// SavePrefs 失败只记日志，不影响 SetMirror 立即生效且不 panic。
	broken := newPrefsSource(t, func() (string, error) { return "", errors.New("无目录") })
	bu := NewUpdater(broken).(*updater)
	bu.async = func(fn func()) { fn() }
	bu.SetMirror(ports.MirrorGitee)
	if bu.Mirror() != ports.MirrorGitee {
		t.Fatalf("持久化失败时 Mirror 仍应立即生效: %s", bu.Mirror())
	}
}

func TestUpdaterStubImplementsPort(t *testing.T) {
	last := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	sentinelErr := errors.New("load failed")
	stub := &portstest.UpdaterStub{
		Enable:       true,
		Automatic:    true,
		LastChecked:  last,
		Available:    "2.0.0",
		LoadPrefsErr: sentinelErr,
	}
	var u ports.Updater = stub

	if !u.Enabled() || !u.AutomaticChecks() || !u.LastCheck().Equal(last) || u.AvailableVersion() != "2.0.0" {
		t.Fatal("UpdaterStub 预设字段透传异常")
	}
	if err := u.LoadPrefs(context.Background()); !errors.Is(err, sentinelErr) {
		t.Fatalf("UpdaterStub LoadPrefsErr 未透传: %v", err)
	}
	u.Check()
	u.Check()
	if stub.CheckCalls != 2 {
		t.Fatalf("CheckCalls = %d, want 2", stub.CheckCalls)
	}
	u.SetAutomaticChecks(false)
	if u.AutomaticChecks() || !slices.Equal(stub.AutoChecks, []bool{false}) {
		t.Fatalf("AutoChecks 记录异常: %v", stub.AutoChecks)
	}
	if u.Mirror() != ports.MirrorAuto {
		t.Fatalf("未设置 mirror 时 Stub 应默认 auto: %s", u.Mirror())
	}
	u.SetMirror(ports.MirrorGitee)
	u.SetMirror(ports.MirrorGithub)
	if u.Mirror() != ports.MirrorGithub || !reflect.DeepEqual(stub.Mirrors, []ports.UpdateMirror{ports.MirrorGitee, ports.MirrorGithub}) {
		t.Fatalf("Stub SetMirror/Mirrors 异常: now=%s list=%v", u.Mirror(), stub.Mirrors)
	}
}
