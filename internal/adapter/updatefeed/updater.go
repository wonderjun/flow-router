package updatefeed

import (
	"context"
	"log"
	"time"

	"github.com/egoist/mygo"
	pluginupdater "github.com/egoist/mygo/plugins/updater"

	"flow-router/internal/ports"
)

// updater 把 MyGo 更新插件与 mygo.Updater 的能力包装成 ports.Updater。
// 对插件全局函数的调用收敛到内部字段，测试可替换以避免依赖插件单例；
// 字段只在构造后、暴露给调用方之前（或测试初始化时）替换，运行期只读。
type updater struct {
	src *Source

	enabled            func() bool
	check              func()
	automaticChecks    func() bool
	setAutomaticChecks func(bool)
	lastCheck          func() time.Time
	availableVersion   func() string
	async              func(func())
}

// NewUpdater 构造应用层更新能力；src 同时供端口检查与 main.go 注入
// mygo.Updater.SetSource 使用，保证检查的 manifest 来源与镜像偏好一致。
func NewUpdater(src *Source) ports.Updater {
	return &updater{
		src:                src,
		enabled:            mygo.Updater.Enabled,
		check:              pluginupdater.CheckForUpdates,
		automaticChecks:    pluginupdater.AutomaticChecks,
		setAutomaticChecks: pluginupdater.SetAutomaticChecks,
		lastCheck:          pluginupdater.LastCheck,
		availableVersion:   pluginupdater.AvailableVersion,
		async:              func(fn func()) { go fn() },
	}
}

// 编译期契约。
var _ ports.Updater = (*updater)(nil)

// LoadPrefs 读取镜像偏好；可能阻塞读文件，只能在后台 goroutine 调用。
func (u *updater) LoadPrefs(ctx context.Context) error {
	return u.src.LoadPrefs(ctx)
}

// Enabled 当前构建能否自更新（开发构建为 false）；主线程或后台 goroutine 均可调用。
func (u *updater) Enabled() bool {
	return u.enabled()
}

// Check 打开更新窗口并发起检查；主线程调用。
func (u *updater) Check() {
	u.check()
}

// AutomaticChecks 是否开启后台自动检查；插件内部加锁，主线程或后台 goroutine 均可调用。
func (u *updater) AutomaticChecks() bool {
	return u.automaticChecks()
}

// SetAutomaticChecks 开关后台自动检查；插件内部加锁并写偏好文件，主线程控件回调或后台调用。
func (u *updater) SetAutomaticChecks(on bool) {
	u.setAutomaticChecks(on)
}

// LastCheck 上次成功检查时间；插件内部加锁，主线程或后台 goroutine 均可调用。
func (u *updater) LastCheck() time.Time {
	return u.lastCheck()
}

// AvailableVersion 已发现的新版本；空串表示无。插件内部加锁，主线程或后台均可调用。
func (u *updater) AvailableVersion() string {
	return u.availableVersion()
}

// Mirror 当前下载源偏好；只读内存，主线程或后台 goroutine 均可调用。
func (u *updater) Mirror() ports.UpdateMirror {
	return u.src.Mirror()
}

// SetMirror 立即在内存生效，并交给 async（默认后台 goroutine）持久化；
// 供主线程控件回调调用，不阻塞主线程等待磁盘 IO。
func (u *updater) SetMirror(mirror ports.UpdateMirror) {
	u.src.SetMirror(mirror)
	u.async(func() {
		if err := u.src.SavePrefs(context.Background()); err != nil {
			log.Printf("保存下载源偏好失败: %v", err)
		}
	})
}
