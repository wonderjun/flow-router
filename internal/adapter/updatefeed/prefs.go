package updatefeed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"flow-router/internal/ports"
)

// prefsFileName 是下载源偏好文件名，位于 Options.UserDataDir 目录下。
const prefsFileName = "update-mirror.json"

// Prefs 持久化的下载源偏好与自动探测胜出者缓存。
type Prefs struct {
	Mirror       ports.UpdateMirror `json:"mirror"`
	ProbedMirror string             `json:"probedMirror,omitempty"`
	ProbedAt     time.Time          `json:"probedAt,omitempty"`
}

// LoadPrefs 从 UserDataDir 读取偏好并应用到内存；文件不存在时恢复零值（Mirror 视为 auto）。
// 会阻塞读文件，只能在后台 goroutine 调用；UserDataDir 为 nil 时是 no-op。
func (s *Source) LoadPrefs(ctx context.Context) error {
	if s.userDataDir == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("LoadPrefs 的 context 不能为空")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	s.prefsMu.Lock()
	defer s.prefsMu.Unlock()

	dir, err := s.userDataDir()
	if err != nil {
		return fmt.Errorf("获取用户数据目录失败: %w", err)
	}
	if dir == "" {
		return errors.New("用户数据目录为空")
	}
	data, err := os.ReadFile(filepath.Join(dir, prefsFileName))
	if errors.Is(err, os.ErrNotExist) {
		data = nil
	} else if err != nil {
		return fmt.Errorf("读取更新源偏好失败: %w", err)
	}
	var p Prefs
	if len(data) > 0 {
		if err := json.Unmarshal(data, &p); err != nil {
			return fmt.Errorf("解析更新源偏好失败: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	s.mirror = normalizeMirror(p.Mirror)
	s.probedMirror = ""
	s.probedAt = time.Time{}
	s.probedTTL = 0
	if (p.ProbedMirror == mirrorGitee || p.ProbedMirror == mirrorGithub) && !p.ProbedAt.IsZero() {
		s.probedMirror = p.ProbedMirror
		s.probedAt = p.ProbedAt
		s.probedTTL = probeWinnerTTL
	}
	s.mu.Unlock()
	return nil
}

// SavePrefs 原子写入偏好文件（0600，目录不存在则按 0700 创建）。
// 会阻塞写文件，只能在后台 goroutine 调用；UserDataDir 为 nil 时是 no-op。
// 快照在 prefsMu 内生成，保证并发的后台保存按锁顺序写最新状态，不会旧值覆盖新值。
func (s *Source) SavePrefs(ctx context.Context) error {
	if s.userDataDir == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("SavePrefs 的 context 不能为空")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	s.prefsMu.Lock()
	defer s.prefsMu.Unlock()

	dir, err := s.userDataDir()
	if err != nil {
		return fmt.Errorf("获取用户数据目录失败: %w", err)
	}
	if dir == "" {
		return errors.New("用户数据目录为空")
	}

	s.mu.Lock()
	p := Prefs{
		Mirror:       normalizeMirror(s.mirror),
		ProbedMirror: s.probedMirror,
		ProbedAt:     s.probedAt,
	}
	s.mu.Unlock()
	data, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("编码更新源偏好失败: %w", err)
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建偏好目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".update-mirror-*.tmp")
	if err != nil {
		return fmt.Errorf("创建偏好临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()

	if err := tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("设置偏好临时文件权限失败: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("写入偏好临时文件失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("同步偏好临时文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭偏好临时文件失败: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(dir, prefsFileName)); err != nil {
		return fmt.Errorf("替换偏好文件失败: %w", err)
	}
	syncDirBestEffort(dir)
	return nil
}

// syncDirBestEffort 在 rename 后 fsync 目录使目录项落盘；不支持目录 fsync 的平台只记日志不影响结果。
func syncDirBestEffort(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		log.Printf("打开偏好目录用于同步失败: %v", err)
		return
	}
	if err := d.Sync(); err != nil {
		log.Printf("同步偏好目录失败: %v", err)
	}
	if err := d.Close(); err != nil {
		log.Printf("关闭偏好目录失败: %v", err)
	}
}
