package ports

import (
	"context"
	"io"
	"time"
)

// UpdateMirror 更新下载源偏好。
type UpdateMirror string

const (
	MirrorAuto   UpdateMirror = "auto"   // 自动探测：首次并发探测，之后沿用胜出者，失败再回退
	MirrorGitee  UpdateMirror = "gitee"  // 国内源优先
	MirrorGithub UpdateMirror = "github" // 国际源优先
)

// UpdateSource 是更新 manifest 与更新文件的来源；实现只做传输，签名校验由 MyGo 用构建期内嵌公钥完成。
// 方法会发起网络 IO，只由 MyGo 在后台 goroutine 调用，禁止在主线程或视图构建中调用；实现须并发安全并尊重 ctx 取消。
type UpdateSource interface {
	// Manifest 返回本平台更新 manifest（不超过 1 MiB）；返回的 body 由调用方 Close。
	Manifest(ctx context.Context, prereleases bool) (io.ReadCloser, error)
	// Open 返回 manifest 中 url 指向的更新归档或增量包；返回的 body 由调用方 Close。
	Open(ctx context.Context, url string) (io.ReadCloser, error)
}

// Updater 是应用层可见的更新能力：检查入口、更新插件偏好与下载源偏好。
// 实现须保证方法可从各自约定的线程并发调用，UI 状态仍只由主线程写。
type Updater interface {
	// LoadPrefs 从磁盘读取下载源偏好与探测缓存。可能阻塞（读文件），只能在后台 goroutine 调用。
	LoadPrefs(ctx context.Context) error
	// Enabled 当前构建能否自更新（开发构建为 false）。只做本地状态与目录探测，主线程或后台 goroutine 均可调用。
	Enabled() bool
	// Check 打开更新窗口并发起检查；主线程调用（与控件回调同线程，窗口创建由更新插件驱动）。
	Check()
	// AutomaticChecks 返回是否开启后台自动检查；插件内部加锁，主线程或后台 goroutine 均可调用（首次调用可能懒加载读盘）。
	AutomaticChecks() bool
	// SetAutomaticChecks 开关后台自动检查；插件内部加锁并同步写入小偏好文件，主线程控件回调或后台 goroutine 均可调用。
	SetAutomaticChecks(on bool)
	// LastCheck 上次成功检查时间；插件内部加锁，主线程或后台 goroutine 均可调用（首次调用可能懒加载读盘）。
	LastCheck() time.Time
	// AvailableVersion 已发现的新版本；空串表示无。插件内部加锁，主线程或后台 goroutine 均可调用。
	AvailableVersion() string
	// Mirror 返回当前下载源偏好；只读内存，主线程（视图投影/控件回调）或后台 goroutine 均可调用。
	Mirror() UpdateMirror
	// SetMirror 立即生效，持久化在后台完成；主线程控件回调调用，本身只做内存更新不等待磁盘 IO。
	SetMirror(mirror UpdateMirror)
}
