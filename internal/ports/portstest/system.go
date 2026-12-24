package portstest

import (
	"context"

	"flow-router/internal/ports"
)

// SystemStub 是桌面系统能力的函数字段桩，供剪贴板等显式操作测试使用。
type SystemStub struct {
	PickDirectoryFunc  func(ctx context.Context) (string, error)
	WriteClipboardFunc func(text string) error
	OpenExternalFunc   func(url string) error
	UserDataDirFunc    func() (string, error)
}

func (s *SystemStub) PickDirectory(ctx context.Context) (string, error) {
	if s.PickDirectoryFunc != nil {
		return s.PickDirectoryFunc(ctx)
	}
	return "", nil
}

func (s *SystemStub) WriteClipboard(text string) error {
	if s.WriteClipboardFunc != nil {
		return s.WriteClipboardFunc(text)
	}
	return nil
}

func (s *SystemStub) OpenExternal(url string) error {
	if s.OpenExternalFunc != nil {
		return s.OpenExternalFunc(url)
	}
	return nil
}

func (s *SystemStub) UserDataDir() (string, error) {
	if s.UserDataDirFunc != nil {
		return s.UserDataDirFunc()
	}
	return "", nil
}

var _ ports.System = (*SystemStub)(nil)
