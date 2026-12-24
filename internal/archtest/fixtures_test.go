package archtest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCleanFixtureHasNoViolations 先验证干净项目零违规：证明扫描器不是
// 恒报错，后续负例才有意义。
func TestCleanFixtureHasNoViolations(t *testing.T) {
	root := writeFakeProject(t)
	assertNoViolations(t, mustScanImports(t, root))
	assertNoViolations(t, mustScanBudgets(t, root))
}

// TestScannerDetectsImportViolations 构造各类 import 违规样本，逐一证明
// 扫描器真的能抓到（理念同 flow-core 的 tree_scan_test 负例）。
func TestScannerDetectsImportViolations(t *testing.T) {
	cases := []struct {
		name     string
		rel      string // 违规文件相对模块根的路径
		content  string
		wantText string // 期望违规信息包含的关键片段
	}{
		{
			name:     "domain 禁止 import mygo",
			rel:      "internal/domain/bad.go",
			content:  "package domain\n\nimport \"github.com/egoist/mygo/ui\"\n",
			wantText: "禁止 import \"github.com/egoist/mygo/ui\"",
		},
		{
			name:     "domain 禁止 import internal 其它层",
			rel:      "internal/domain/bad.go",
			content:  "package domain\n\nimport \"fake/internal/ports\"\n",
			wantText: "禁止 import internal/ports",
		},
		{
			name:     "ports 禁止 import views",
			rel:      "internal/ports/bad.go",
			content:  "package ports\n\nimport \"fake/internal/views\"\n",
			wantText: "禁止 import internal/views",
		},
		{
			name:     "views 禁止 IO 包 net/http",
			rel:      "internal/views/bad.go",
			content:  "package views\n\nimport \"net/http\"\n",
			wantText: `禁止 IO 包 "net/http"`,
		},
		{
			name:     "views 禁止 IO 包 os",
			rel:      "internal/views/bad.go",
			content:  "package views\n\nimport \"os\"\n",
			wantText: `禁止 IO 包 "os"`,
		},
		{
			name:     "views 只允许 mygo 的 ui 子树",
			rel:      "internal/views/bad.go",
			content:  "package views\n\nimport \"github.com/egoist/mygo\"\n",
			wantText: "仅允许 github.com/egoist/mygo/ui 子树",
		},
		{
			name:     "views 禁止 import adapter",
			rel:      "internal/views/bad.go",
			content:  "package views\n\nimport \"fake/internal/adapter\"\n",
			wantText: "禁止 import internal/adapter",
		},
		{
			name:     "app 禁止 import adapter",
			rel:      "internal/app/bad.go",
			content:  "package app\n\nimport \"fake/internal/adapter\"\n",
			wantText: "禁止 import internal/adapter",
		},
		{
			name:     "adapter 禁止 import views",
			rel:      "internal/adapter/bad.go",
			content:  "package adapter\n\nimport \"fake/internal/views\"\n",
			wantText: "禁止 import internal/views",
		},
		{
			name:     "adapter 禁止 import app",
			rel:      "internal/adapter/bad.go",
			content:  "package adapter\n\nimport \"fake/internal/app\"\n",
			wantText: "禁止 import internal/app",
		},
		{
			name:     "禁止第三方依赖",
			rel:      "internal/domain/bad.go",
			content:  "package domain\n\nimport \"golang.org/x/text/encoding\"\n",
			wantText: "禁止第三方依赖",
		},
		{
			name:     "测试文件同规则",
			rel:      "internal/views/bad_test.go",
			content:  "package views\n\nimport \"net/http\"\n",
			wantText: `禁止 IO 包 "net/http"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeFakeProject(t)
			writeFixtureFile(t, root, tc.rel, tc.content)
			vs := mustScanImports(t, root)
			v := expectOneViolation(t, vs)
			if !strings.Contains(v.Error(), tc.wantText) {
				t.Fatalf("违规信息 %q 未包含期望片段 %q", v.Error(), tc.wantText)
			}
		})
	}
}

// TestScannerDetectsStructuralViolations 覆盖包名、未登记层与三个体量门禁。
func TestScannerDetectsStructuralViolations(t *testing.T) {
	t.Run("internal 下禁止名为 ui 的包", func(t *testing.T) {
		root := writeFakeProject(t)
		writeFixtureFile(t, root, "internal/ui/bad.go", "package ui\n")
		vs := mustScanImports(t, root)
		// 该样本同时命中两条规则（目录撞名 + ui 未登记为层），两条都算抓到。
		if len(vs) < 1 {
			t.Fatal("期望至少 1 条违规，实际 0 条")
		}
		if !anyContains(vs, "名为 ui 的包") {
			t.Fatalf("违规清单 %v 未提及 ui 撞名", vs)
		}
	})

	t.Run("未登记的层", func(t *testing.T) {
		root := writeFakeProject(t)
		writeFixtureFile(t, root, "internal/util/bad.go", "package util\n")
		vs := mustScanImports(t, root)
		v := expectOneViolation(t, vs)
		if !strings.Contains(v.Error(), "未在 archtest 规则表登记") {
			t.Fatalf("违规信息 %q 未提及未登记层", v.Error())
		}
	})

	t.Run("单文件 501 有效行", func(t *testing.T) {
		root := writeFakeProject(t)
		var b strings.Builder
		b.WriteString("package views\n")
		// package 行之外再写 500 行代码，合计 501 有效行，恰好越线。
		for i := 0; i < 500; i++ {
			fmt.Fprintf(&b, "var v%d = %d\n", i, i)
		}
		writeFixtureFile(t, root, "internal/views/big.go", b.String())

		vs := mustScanBudgets(t, root)
		v := expectOneViolation(t, vs)
		if !strings.Contains(v.Error(), "有效行 501 行") {
			t.Fatalf("违规信息 %q 未指出 501 有效行", v.Error())
		}
	})

	t.Run("单目录 16 个生产文件", func(t *testing.T) {
		root := writeFakeProject(t)
		// 底板已有 1 个生产文件（view.go），再补 15 个凑到 16，恰好越线。
		for i := 0; i < 15; i++ {
			writeFixtureFile(t, root, fmt.Sprintf("internal/views/f%02d.go", i), "package views\n")
		}
		vs := mustScanBudgets(t, root)
		v := expectOneViolation(t, vs)
		if !strings.Contains(v.Error(), "生产 .go 文件 16 个") {
			t.Fatalf("违规信息 %q 未指出 16 个文件", v.Error())
		}
	})

	t.Run("单目录 13 个子目录", func(t *testing.T) {
		root := writeFakeProject(t)
		for i := 0; i < 13; i++ {
			writeFixtureFile(t, root, fmt.Sprintf("internal/views/sub%02d/x.go", i), "package sub\n")
		}
		vs := mustScanBudgets(t, root)
		v := expectOneViolation(t, vs)
		if !strings.Contains(v.Error(), "直接子目录 13 个") {
			t.Fatalf("违规信息 %q 未指出 13 个子目录", v.Error())
		}
	})

	t.Run("测试文件不计入文件数与有效行", func(t *testing.T) {
		root := writeFakeProject(t)
		// 16 个 _test.go + 1 个 501 有效行的测试文件都应被豁免。
		for i := 0; i < 16; i++ {
			writeFixtureFile(t, root, fmt.Sprintf("internal/views/f%02d_test.go", i), "package views\n")
		}
		var b strings.Builder
		b.WriteString("package views\n")
		for i := 0; i < 520; i++ {
			fmt.Fprintf(&b, "var v%d = %d\n", i, i)
		}
		writeFixtureFile(t, root, "internal/views/big_test.go", b.String())
		assertNoViolations(t, mustScanBudgets(t, root))
	})
}

// writeFakeProject 写一个最小但完整的合规假项目：go.mod、根 main.go 与
// 五个 internal 层，作为负例 fixture 的底板。内容只需能通过解析，不必可编译。
func writeFakeProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod":                      "module fake\n\ngo 1.27\n\ntool github.com/egoist/mygo/cmd/mygo\n",
		"main.go":                     "package main\n\nimport (\n\t\"github.com/egoist/mygo\"\n\t\"github.com/egoist/mygo/ui\"\n\n\t\"fake/internal/adapter\"\n\t\"fake/internal/app\"\n)\n\nfunc main() {\n\t_ = mygo.App\n\t_ = ui.View\n\t_ = adapter.X\n\t_ = app.X\n}\n",
		"internal/domain/model.go":    "package domain\n",
		"internal/ports/port.go":      "package ports\n\nimport \"fake/internal/domain\"\n",
		"internal/views/view.go":      "package views\n\nimport (\n\t\"github.com/egoist/mygo/ui\"\n\n\t\"fake/internal/domain\"\n)\n",
		"internal/views/view_test.go": "package views\n\nimport (\n\t\"testing\"\n\n\t\"github.com/egoist/mygo/ui\"\n)\n",
		"internal/app/app.go":         "package app\n\nimport (\n\t\"github.com/egoist/mygo/ui\"\n\n\t\"fake/internal/views\"\n)\n",
		"internal/adapter/adapter.go": "package adapter\n\nimport \"fake/internal/domain\"\n",
		"internal/archtest/scan.go":   "package archtest\n\nimport \"go/parser\"\n",
	}
	for rel, content := range files {
		writeFixtureFile(t, root, rel, content)
	}
	return root
}

// writeFixtureFile 在 fixture 项目里写一个文件（含建父目录）。
func writeFixtureFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// mustScanImports / mustScanBudgets 包装扫描入口，扫描出错直接失败。
func mustScanImports(t *testing.T, root string) []violation {
	t.Helper()
	vs, err := scanImports(root)
	if err != nil {
		t.Fatalf("scanImports(%s): %v", root, err)
	}
	return vs
}

func mustScanBudgets(t *testing.T, root string) []violation {
	t.Helper()
	vs, err := scanBudgets(root)
	if err != nil {
		t.Fatalf("scanBudgets(%s): %v", root, err)
	}
	return vs
}

// expectOneViolation 断言恰好一条违规并返回它：底板项目是干净的，
// 负例样本只应贡献这一条。
func expectOneViolation(t *testing.T, vs []violation) violation {
	t.Helper()
	if len(vs) != 1 {
		t.Fatalf("期望恰好 1 条违规，实际 %d 条：%v", len(vs), vs)
	}
	t.Log("scanner 命中:", vs[0].Error())
	return vs[0]
}

// assertNoViolations 断言零违规。
func assertNoViolations(t *testing.T, vs []violation) {
	t.Helper()
	if len(vs) != 0 {
		t.Fatalf("期望零违规，实际 %d 条：%v", len(vs), vs)
	}
}

// anyContains 报告违规清单里是否有任一条包含 want。
func anyContains(vs []violation, want string) bool {
	for _, v := range vs {
		if strings.Contains(v.Error(), want) {
			return true
		}
	}
	return false
}
