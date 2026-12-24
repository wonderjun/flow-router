package archtest

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// mygoModule 是 MyGo 的 import 路径前缀。
const mygoModule = "github.com/egoist/mygo"

// 体量门禁阈值，与 flow-core 的门禁同数值。
const (
	// maxFilesPerDir 单目录生产 .go 文件数上限。
	maxFilesPerDir = 15
	// maxEffectiveLines 单文件有效行上限（非空、非注释）。
	maxEffectiveLines = 500
	// maxSubdirsPerDir 单目录直接子目录上限。
	maxSubdirsPerDir = 12
)

// violation 是一条违规：定位（相对仓库根的文件与行号）加说明。
type violation struct {
	file string
	line int // 0 表示该违规不指向具体行
	msg  string
}

// Error 实现 error，便于测试直接逐条打印。
func (v violation) Error() string {
	if v.line > 0 {
		return fmt.Sprintf("%s:%d: %s", v.file, v.line, v.msg)
	}
	return fmt.Sprintf("%s: %s", v.file, v.msg)
}

// layerRule 描述一个 internal 子层的依赖规则。标准库对所有层开放
// （含 go/parser、testing 这类工具与测试依赖）；mygo 子树与 internal
// 白名单按层收紧。
type layerRule struct {
	// internal 允许 import 的 internal 子层名（如 {"domain","ports"}）。
	// 同层内部的互相引用一律放行，不在此列。
	internal []string
	// mygoPrefix 允许的 mygo import 前缀子树；空串表示禁止 mygo。
	mygoPrefix string
	// ioBan 禁止 os/io/net/bufio 等执行 IO 的标准库包。
	ioBan bool
}

// rules 是分层依赖规则的唯一权威表，与 docs/architecture.md 保持一致；
// 两处必须同步修改。未登记的 internal 子包一律判违规：宁可报错逼着登记，
// 也不静默放行。
var rules = map[string]layerRule{
	// domain 只许标准库。
	"domain": {},
	// ports 在 domain 之上，仍不接触 UI 框架。
	"ports": {internal: []string{"domain"}},
	// views 允许 mygo 的 ui 子树；UI 层不做任何 IO。
	"views": {internal: []string{"domain", "ports"}, mygoPrefix: mygoModule + "/ui", ioBan: true},
	// app 编排层：可看整个 mygo 模块（窗口、App 级服务）。
	"app": {internal: []string{"domain", "ports", "views"}, mygoPrefix: mygoModule},
	// adapter 只可向下依赖，不得反向引用 views/app。
	"adapter": {internal: []string{"domain", "ports"}, mygoPrefix: mygoModule},
	// archtest 自身只用标准库（go/parser 等）。
	"archtest": {},
}

// mainRule 是模块根 main.go 的规则：装配点，唯一同时认识 app 与 adapter。
var mainRule = layerRule{internal: []string{"app", "adapter"}, mygoPrefix: mygoModule}

// adapterThirdParty 是 adapter 层按包登记的第三方依赖白名单（路径为相对模块根的包目录）。
// 登记前须评审，并在 docs/architecture.md 记录用途；未登记的第三方 import 一律报错。
var adapterThirdParty = map[string][]string{
	// MiniMax Code 的 config.yaml 需要 YAML 解析与保留注释的 Node 级读写。
	"internal/adapter/agentcfg": {"gopkg.in/yaml.v3"},
}

// agentSyncAdapters 是已批准并装配的 Agent 同步适配器目录；它们统一受
// rules["adapter"] 分层规则约束，目录锚点防止退役实现或漏建目录混入。
var agentSyncAdapters = []string{"agentcfg"}

func TestAgentSyncAdaptersRegistered(t *testing.T) {
	if len(agentSyncAdapters) == 0 {
		t.Fatal("未登记 Agent 同步适配器目录")
	}
	root := repoRoot(t)
	for _, name := range agentSyncAdapters {
		if name == "" || filepath.Base(name) != name || name == "." {
			t.Fatalf("非法 Agent 适配器目录名: %q", name)
		}
		entries, err := os.ReadDir(filepath.Join(root, "internal", "adapter", name))
		if err != nil {
			t.Fatalf("Agent 适配器目录不可读 %s: %v", name, err)
		}
		prodFiles := 0
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
				prodFiles++
			}
		}
		if prodFiles == 0 {
			t.Fatalf("Agent 适配器目录缺少生产 Go 文件: %s", name)
		}
	}
}

// ioBannedPackages 是视图层禁用的 IO 标准库包前缀；net 前缀覆盖
// net/http、net/url 等整个家族。
var ioBannedPackages = []string{"os", "io", "net", "bufio"}

// ioBanned 判断一个 import 路径是否属于禁用的 IO 包。
func ioBanned(importPath string) bool {
	for _, p := range ioBannedPackages {
		if importPath == p || strings.HasPrefix(importPath, p+"/") {
			return true
		}
	}
	return false
}

// scanImports 扫描 root（模块根，须含 go.mod）下的 internal/** 与根
// main.go，返回全部 import 依赖违规。目录名 testdata 按 Go 惯例跳过。
func scanImports(root string) ([]violation, error) {
	modulePath, err := goModulePath(root)
	if err != nil {
		return nil, err
	}
	var vs []violation

	// 根 main.go：装配点规则；文件缺失不算它的违规（锚点测试另行把关）。
	if b, err := os.ReadFile(filepath.Join(root, "main.go")); err == nil {
		vs = append(vs, scanFileImports("main.go", b, mainRule, "main", modulePath)...)
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	internalDir := filepath.Join(root, "internal")
	err = filepath.WalkDir(internalDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// testdata 按 Go 惯例整体跳过（其中可能放故意违规的样本）。
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			// internal 下禁止名为 ui 的包：会与 github.com/egoist/mygo/ui 撞名。
			if d.Name() == "ui" {
				vs = append(vs, violation{file: relGoPath(root, path), msg: "internal 下禁止名为 ui 的包（与 mygo/ui 撞名）"})
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel := relGoPath(root, path)
		// 层名取 internal/ 后的首段；直属 internal 根的文件（不存在于本项目）
		// 以文件名（去后缀）为层名，落入「未登记」报错。
		layer, _, _ := strings.Cut(strings.TrimPrefix(rel, "internal/"), "/")
		layer = strings.TrimSuffix(layer, ".go")
		rule, known := rules[layer]
		if !known {
			vs = append(vs, violation{file: rel, msg: fmt.Sprintf("internal/%s 未在 archtest 规则表登记；先登记规则再使用", layer)})
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		vs = append(vs, scanFileImports(rel, b, rule, layer, modulePath)...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return vs, nil
}

// scanFileImports 解析单个 Go 文件的 import 块（生产与测试文件同规则）并逐条校验。
func scanFileImports(relFile string, src []byte, rule layerRule, layer, modulePath string) []violation {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, relFile, src, parser.ImportsOnly|parser.SkipObjectResolution)
	if err != nil {
		return []violation{{file: relFile, msg: "解析失败: " + err.Error()}}
	}
	var vs []violation
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			vs = append(vs, violation{file: relFile, line: fset.Position(imp.Pos()).Line, msg: "import 路径无法解析: " + imp.Path.Value})
			continue
		}
		if layer == "adapter" && slices.Contains(adapterThirdParty[filepath.Dir(relFile)], path) {
			continue
		}
		if msg, ok := checkImport(rule, layer, path, modulePath); !ok {
			vs = append(vs, violation{file: relFile, line: fset.Position(imp.Pos()).Line, msg: msg})
		}
	}
	return vs
}

// checkImport 校验单个 import；第二个返回值为 false 时，第一个返回值给
// 出违规说明。判断顺序敏感：internal 与 IO 前缀必须先于标准库判断
// （本模块首段 flow-router 不含点号，会被标准库启发式误判为 std）。
func checkImport(rule layerRule, layer, path, modulePath string) (string, bool) {
	internalPrefix := modulePath + "/internal/"
	if strings.HasPrefix(path, internalPrefix) {
		rest := path[len(internalPrefix):]
		target, _, _ := strings.Cut(rest, "/")
		if target == layer {
			return "", true // 同层内部互相引用
		}
		for _, allowed := range rule.internal {
			if target == allowed {
				return "", true
			}
		}
		return fmt.Sprintf("%s 层禁止 import internal/%s（白名单：%s）", layer, target, orNone(rule.internal)), false
	}
	if rule.ioBan && ioBanned(path) {
		return fmt.Sprintf("%s 层禁止 IO 包 %q（网络与磁盘访问必须经 ports）", layer, path), false
	}
	if isStdImport(path) {
		return "", true
	}
	if rule.mygoPrefix != "" && mygoAllowed(rule.mygoPrefix, path) {
		return "", true
	}
	if strings.HasPrefix(path, mygoModule) {
		return fmt.Sprintf("%s 层禁止 import %q（仅允许 %s 子树）", layer, path, rule.mygoPrefix), false
	}
	return fmt.Sprintf("%s 层禁止第三方依赖 %q；如确需引入，先评审并登记规则表", layer, path), false
}

// isStdImport 判断 import 是否标准库：非标准库路径的首段必含域名点号。
func isStdImport(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return !strings.Contains(first, ".")
}

// mygoAllowed 判断 import 是否落在允许的 mygo 前缀子树内。
func mygoAllowed(prefix, path string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// orNone 把空白名单渲染成「无」。
func orNone(list []string) string {
	if len(list) == 0 {
		return "无"
	}
	return strings.Join(list, ", ")
}

// goModulePath 从 go.mod 读 module 路径（本项目的 go.mod 极简，不做完整解析）。
func goModulePath(root string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(rest), nil
		}
	}
	return "", fmt.Errorf("%s: go.mod 缺少 module 指令", root)
}

// scanBudgets 扫描 root 下所有目录，检查三个体量门禁：单目录生产 .go
// 文件数、单文件有效行数、单目录直接子目录数。产物目录（build/bin）、
// 点开头目录与 testdata 不参与统计。
func scanBudgets(root string) ([]violation, error) {
	var vs []violation
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if path != root && skipBudgetDir(d.Name()) {
			return filepath.SkipDir
		}
		rel := relGoPath(root, path)
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		subdirs, goFiles := 0, 0
		for _, e := range entries {
			switch {
			case e.IsDir() && !skipBudgetDir(e.Name()):
				subdirs++
			case e.IsDir():
				// 点开头目录不计入子目录数。
			case strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go"):
				goFiles++
			}
		}
		if subdirs > maxSubdirsPerDir {
			vs = append(vs, violation{file: rel, msg: fmt.Sprintf("直接子目录 %d 个，超过上限 %d", subdirs, maxSubdirsPerDir)})
		}
		if goFiles > maxFilesPerDir {
			vs = append(vs, violation{file: rel, msg: fmt.Sprintf("生产 .go 文件 %d 个，超过上限 %d", goFiles, maxFilesPerDir)})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// 逐文件有效行门禁（生产文件；_test.go 全豁免，与 flow-core 同口径）。
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && skipBudgetDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(fset, path, src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			vs = append(vs, violation{file: relGoPath(root, path), msg: "解析失败: " + err.Error()})
			return nil
		}
		if n := countEffectiveLines(src, fset, f); n > maxEffectiveLines {
			vs = append(vs, violation{
				file: relGoPath(root, path),
				msg:  fmt.Sprintf("有效行 %d 行，超过上限 %d（非空非注释行）", n, maxEffectiveLines),
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return vs, nil
}

// skipBudgetDir 判断目录是否不参与体量统计：点开头目录、构建产物与测试数据。
func skipBudgetDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "build" || name == "bin" || name == "testdata"
}

// countEffectiveLines 统计有效行：把注释按字节区间挖空后，统计仍非空的行。
// 这样行尾注释不会把所在行误判为注释行。
func countEffectiveLines(src []byte, fset *token.FileSet, f *ast.File) int {
	stripped := bytes.Clone(src)
	for _, g := range f.Comments {
		start := fset.Position(g.Pos()).Offset
		end := fset.Position(g.End()).Offset
		for i := start; i < end && i < len(stripped); i++ {
			stripped[i] = ' '
		}
	}
	count := 0
	for _, line := range strings.Split(string(stripped), "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}

// relGoPath 把绝对路径转成相对 root 的正斜杠路径（与 import 路径口径一致）。
func relGoPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}
