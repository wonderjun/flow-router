// Package system 是 ports.System 的 MyGo 桌面实现：目录选择（原生对话框）、
// 系统剪贴板、外部链接与用户数据目录。
//
// 注意：mygo.Dialog.Open 阻塞到用户应答为止，只能从后台 goroutine 调用
// （调用方经 app 层发起），绝不能在视图构建代码里调用。
package system

import (
	"context"

	"github.com/egoist/mygo"

	"flow-router/internal/ports"
)

// Desktop 桌面系统能力实现：持有弹窗的父窗口（macOS 上以 sheet 附属）。
// 窗口在 main 里开窗后经 SetWindow 注入（构造期尚无窗口引用）。
type Desktop struct {
	// win 目录选择框的父窗口；nil 时弹独立对话框。
	win *mygo.Window
}

// New 构造桌面系统能力适配器（无父窗口；开窗后调 SetWindow 注入）。
func New() *Desktop {
	return &Desktop{}
}

// SetWindow 注入目录选择框的父窗口（开窗后调用一次）。
func (d *Desktop) SetWindow(win *mygo.Window) {
	d.win = win
}

// 编译期契约。
var _ ports.System = (*Desktop)(nil)

// PickDirectory 弹出目录选择框；取消返回空串。
func (d *Desktop) PickDirectory(_ context.Context) (string, error) {
	opts := mygo.OpenDialogOptions{
		Title:             "选择目录",
		Directory:         true,
		CreateDirectories: true,
	}
	if d.win != nil {
		opts.Parent = d.win
	}
	paths, err := mygo.Dialog.Open(opts)
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", nil
	}
	return paths[0], nil
}

// WriteClipboard 写系统剪贴板。
func (d *Desktop) WriteClipboard(text string) error {
	mygo.Clipboard.WriteText(text)
	return nil
}

// OpenExternal 用系统默认程序打开外部链接。
func (d *Desktop) OpenExternal(url string) error {
	return mygo.Shell.OpenExternal(url)
}

// UserDataDir 返回用户数据目录（mygo.App.Path(PathUserData)）。
func (d *Desktop) UserDataDir() (string, error) {
	return mygo.App.Path(mygo.PathUserData)
}
