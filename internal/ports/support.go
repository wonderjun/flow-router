package ports

import (
	"context"
	"errors"
)

// ErrNoSession 本地无会话（TokenStore.Load 无令牌可读时返回）。
var ErrNoSession = errors.New("本地无登录会话")

// TokenStore 本地令牌存储端口（Keychain/安全存储等，实现放 adapter）。
// Save/Clear 可能阻塞，只能由 app 在后台串行调用；实现应尊重 ctx 的取消。
type TokenStore interface {
	// Load 读取已保存的令牌对；无会话时返回 ErrNoSession。
	Load(ctx context.Context) (Tokens, error)
	// Save 保存/覆盖令牌对（登录与刷新轮换后调用）。
	Save(ctx context.Context, tokens Tokens) error
	// Clear 清空会话（登出或登录态失效时调用）。
	Clear(ctx context.Context) error
}

// System 系统能力端口（桌面集成，实现放 adapter）。
// 除 UserDataDir 外的方法都可能阻塞，必须在后台 goroutine 调用，结果经
// Dispatcher 发布回主线程；视图构建与控件回调不得直接调用。
type System interface {
	// PickDirectory 弹出目录选择框；返回空串表示用户取消。
	// 原生对话框会阻塞到用户应答，必须在后台执行；ctx 用于调用方预算，
	// 但不能保证立即关闭已经打开的系统对话框。
	PickDirectory(ctx context.Context) (string, error)
	// WriteClipboard 写系统剪贴板。
	WriteClipboard(text string) error
	// OpenExternal 用系统默认程序打开外部链接。
	OpenExternal(url string) error
	// UserDataDir 返回用户数据目录（凭据、导出文件等的落盘根）。
	UserDataDir() (string, error)
}

// Dispatcher 把状态变更投递回主线程的端口。
//
// 后台 goroutine 完成 ports I/O 后不得直接写状态，应经本端口发布回调；
// 生产实现为 mygo.Window.Update（异步，随后重建视图），测试实现见
// internal/ports/portstest 的队列版 Dispatcher。
type Dispatcher interface {
	Update(fn func())
}
