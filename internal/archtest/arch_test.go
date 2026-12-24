package archtest

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// repoRoot 从本测试文件的位置回推模块根，并校验锚点：锚点缺失说明定位
// 到了错误目录，宁可失败也不让门禁空跑变绿。
func repoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法取得测试文件路径")
	}
	// internal/archtest → internal → 模块根。
	root := filepath.Dir(filepath.Dir(filepath.Dir(thisFile)))
	for _, anchor := range []string{"main.go", "internal"} {
		if !fileExists(filepath.Join(root, anchor)) {
			t.Fatalf("仓库根定位失败：锚点 %s 不存在于 %s", anchor, root)
		}
	}
	return root
}

// TestImportRules 对真实仓库执行 import 依赖规则（分层 + IO 禁令 + 包名）。
func TestImportRules(t *testing.T) {
	vs, err := scanImports(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		t.Error(v.Error())
	}
}

// TestBudgets 对真实仓库执行三个体量门禁。
func TestBudgets(t *testing.T) {
	vs, err := scanBudgets(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		t.Error(v.Error())
	}
}

// fileExists 报告路径是否存在。
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
