package portstest

import (
	"context"
	"sync"
	"time"

	"flow-router/internal/ports"
)

// UpdaterStub 是 ports.Updater 的内存桩：记录检查、自动检查与镜像切换调用，
// 不访问插件全局状态、网络或真实用户目录。字段命名沿用 Available/Automatic
// 的简化风格；Enable/LastChecked 分别对应 Enabled()/LastCheck()（Go 不允许
// 同一类型上字段与方法同名）。方法内读写由互斥锁保护。
type UpdaterStub struct {
	Enable       bool
	Automatic    bool
	LastChecked  time.Time
	Available    string
	LoadPrefsErr error

	CheckCalls int
	Mirrors    []ports.UpdateMirror
	AutoChecks []bool

	mu     sync.Mutex
	mirror ports.UpdateMirror
}

// LoadPrefs 返回预设的 LoadPrefsErr，不读文件。
func (s *UpdaterStub) LoadPrefs(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.LoadPrefsErr
}

// Enabled 返回预设的 Enable。
func (s *UpdaterStub) Enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Enable
}

// Check 累加 CheckCalls。
func (s *UpdaterStub) Check() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.CheckCalls++
}

// AutomaticChecks 返回预设的 Automatic。
func (s *UpdaterStub) AutomaticChecks() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Automatic
}

// SetAutomaticChecks 更新 Automatic 并记录本次入参到 AutoChecks。
func (s *UpdaterStub) SetAutomaticChecks(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Automatic = on
	s.AutoChecks = append(s.AutoChecks, on)
}

// LastCheck 返回预设的 LastChecked。
func (s *UpdaterStub) LastCheck() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.LastChecked
}

// AvailableVersion 返回预设的 Available。
func (s *UpdaterStub) AvailableVersion() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Available
}

// Mirror 返回最近一次 SetMirror 的值；未设置过（或值为空）时返回 MirrorAuto。
func (s *UpdaterStub) Mirror() ports.UpdateMirror {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mirror == "" {
		return ports.MirrorAuto
	}
	return s.mirror
}

// SetMirror 记录镜像到 Mirrors 并立即更新 Mirror()。
func (s *UpdaterStub) SetMirror(mirror ports.UpdateMirror) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mirror = mirror
	s.Mirrors = append(s.Mirrors, mirror)
}

var _ ports.Updater = (*UpdaterStub)(nil)
