package agentcfg

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const stateFileName = "state.json"

type targetFile struct {
	Data   []byte
	Exists bool
}

func cleanAbsDir(fn func() (string, error), label string) (string, error) {
	if fn == nil {
		return "", fmt.Errorf("未提供%s", label)
	}
	dir, err := fn()
	if err != nil {
		return "", fmt.Errorf("获取%s失败: %w", label, err)
	}
	if dir == "" || !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%s必须是绝对路径", label)
	}
	return filepath.Clean(dir), nil
}

func openRootIfExists(path string) (*os.Root, error) {
	root, err := os.OpenRoot(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return root, nil
}

func openReadOnlyDir(ctx context.Context, base *os.Root, parts []string) (*os.Root, error) {
	if base == nil {
		return nil, nil
	}
	current := base
	for _, part := range parts {
		if err := checkContext(ctx); err != nil {
			closeIntermediate(current, base)
			return nil, err
		}
		info, err := current.Lstat(part)
		if errors.Is(err, os.ErrNotExist) {
			closeIntermediate(current, base)
			return nil, nil
		}
		if err != nil {
			closeIntermediate(current, base)
			return nil, errors.New("检查目标目录失败")
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			closeIntermediate(current, base)
			return nil, errors.New("目标目录不是普通目录")
		}
		next, err := current.OpenRoot(part)
		if err != nil {
			closeIntermediate(current, base)
			return nil, errors.New("打开目标目录失败")
		}
		openedInfo, err := next.Stat(".")
		if err != nil || !os.SameFile(info, openedInfo) {
			next.Close()
			closeIntermediate(current, base)
			return nil, errors.New("目标目录在检查期间发生变化")
		}
		closeIntermediate(current, base)
		current = next
	}
	return current, nil
}

func closeIntermediate(current, base *os.Root) {
	if current != nil && current != base {
		current.Close()
	}
}

func openWritableDir(ctx context.Context, base *os.Root, parts []string) (*os.Root, error) {
	current := base
	for _, part := range parts {
		if err := checkContext(ctx); err != nil {
			closeIntermediate(current, base)
			return nil, err
		}
		info, err := current.Lstat(part)
		if errors.Is(err, os.ErrNotExist) {
			if err := current.Mkdir(part, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
				closeIntermediate(current, base)
				return nil, errors.New("创建目标目录失败")
			}
			info, err = current.Lstat(part)
		}
		if err != nil {
			closeIntermediate(current, base)
			return nil, errors.New("检查目标目录失败")
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			closeIntermediate(current, base)
			return nil, errors.New("目标目录不是普通目录")
		}
		next, err := current.OpenRoot(part)
		if err != nil {
			closeIntermediate(current, base)
			return nil, errors.New("打开目标目录失败")
		}
		if err := next.Chmod(".", 0o700); err != nil {
			next.Close()
			closeIntermediate(current, base)
			return nil, errors.New("收紧目标目录权限失败")
		}
		closeIntermediate(current, base)
		current = next
	}
	return current, nil
}

func readRegularFile(ctx context.Context, root *os.Root, name string, limit int) ([]byte, bool, error) {
	if err := checkContext(ctx); err != nil {
		return nil, false, err
	}
	if root == nil {
		return nil, false, nil
	}
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, errors.New("检查配置文件失败")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return nil, false, errors.New("配置文件不是可接受的普通文件或超出限制")
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, false, errors.New("读取配置文件失败")
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
		return nil, false, errors.New("配置文件在检查期间发生变化")
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(data) > limit {
		return nil, false, errors.New("配置文件超出限制或读取失败")
	}
	if err := checkContext(ctx); err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func atomicWriteFile(ctx context.Context, root *os.Root, name string, data []byte) (err error) {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if info, err := root.Lstat(name); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New("拒绝写入非普通文件")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("检查写入目标失败")
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return errors.New("创建临时文件失败")
	}
	tempName := ".tmp-" + hex.EncodeToString(random[:])
	file, err := root.OpenFile(tempName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("创建临时文件失败")
	}
	defer func() {
		file.Close()
		if err != nil {
			root.Remove(tempName)
		}
	}()
	if _, err = file.Write(data); err != nil {
		return errors.New("写入临时文件失败")
	}
	if err = file.Sync(); err != nil {
		return errors.New("同步临时文件失败")
	}
	if err = file.Close(); err != nil {
		return errors.New("关闭临时文件失败")
	}
	if err = checkContext(ctx); err != nil {
		return err
	}
	if err = root.Rename(tempName, name); err != nil {
		return errors.New("替换配置文件失败")
	}
	return nil
}

func checkContext(ctx context.Context) error {
	if ctx == nil {
		return errors.New("上下文不能为空")
	}
	return ctx.Err()
}

func limitedWrite(data []byte, limit int) error {
	if len(data) > limit {
		return errors.New("配置文件超出限制")
	}
	return nil
}
