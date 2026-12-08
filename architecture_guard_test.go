package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 架构守卫（方案 2 阶段 A）。在切到内核 dbcore.Open 之前，产品的驱动注册面与
// 连接入口面都被钉死在两个文件里；这两个文件是阶段 C 要删掉的全部内容。
// 此前没有守卫，任何人再加一处 sql.Open 或空导入三方驱动都不会被发现，
// 违规面会悄悄从 2 个文件长回 8 个文件。
//
// 守卫口径（2026-12-08 实测后收紧，见下）：
//   - 只覆盖根模块 tablepro-go；extensions/、plugins/navop-*、tableprosql/
//     等各自有 go.mod，是独立模块独立二进制，不在本守卫范围
//   - 只禁三方驱动空导入。标准库空导入（icon_embed.go 的 embed 是 //go:embed
//     所必需）与内核 dbcore/* 空导入都放行——后者正是阶段 C 的目标形态

// driverRegistrationFiles 是生产代码里唯一允许空导入三方驱动的文件。
// 阶段 C 之后这张表实际上没有内容可免检：三方驱动已全部由内核包取代。
var driverRegistrationFiles = map[string]bool{
	"drivers.go": true,
}

// maxSqlOpenAnywhere 是生产代码里允许出现的 database/sql.Open 调用数。
// 阶段 C 之后为 0：连接一律经内核 dbcore.Open 按 spec.Kind 分派、由内核解析
// 工厂，产品侧不再持有开连接的缝，也就没有旁路可绕。
const maxSqlOpenAnywhere = 0

// isStdlib reports whether an import path is Go's standard library: its first
// path element carries no dot.
func isStdlib(importPath string) bool {
	first := importPath
	if i := strings.IndexByte(first, '/'); i >= 0 {
		first = first[:i]
	}
	return !strings.Contains(first, ".")
}

// isKernelDriver reports whether a blank import registers the KERNEL's drivers,
// which is the architecture 方案 2 stage C converges on.
func isKernelDriver(importPath string) bool {
	return strings.HasPrefix(importPath, "github.com/Ben-guanzhi/dbcore/")
}

// productionGoFiles returns root-module production .go files keyed by path.
// Nested Go modules are skipped: they are separate binaries with their own
// dependency policy, not this one.
func productionGoFiles(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if p == "." {
				return nil
			}
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" {
				return fs.SkipDir
			}
			if name != "." {
				if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
					return fs.SkipDir // nested module
				}
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[p] = string(b)
		return nil
	})
	if err != nil {
		t.Fatalf("walk .: %v", err)
	}
	return out
}

// sqlOpenCalls returns the 1-based line numbers of every database/sql.Open call
// in f, resolving the local alias for the "database/sql" import rather than
// assuming it is always named `sql`.
func sqlOpenCalls(t *testing.T, fset *token.FileSet, f *ast.File) []int {
	t.Helper()
	sqlNames := map[string]bool{}
	for _, imp := range f.Imports {
		if imp.Path == nil || strings.Trim(imp.Path.Value, `"`) != "database/sql" {
			continue
		}
		if imp.Name != nil {
			sqlNames[imp.Name.Name] = true
		} else {
			sqlNames["sql"] = true
		}
	}
	if len(sqlNames) == 0 {
		return nil
	}
	var lines []int
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel == nil || sel.Sel.Name != "Open" {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok && sqlNames[id.Name] {
			lines = append(lines, fset.Position(call.Pos()).Line)
		}
		return true
	})
	return lines
}

// thirdPartyBlankImports returns blank imports that register a third-party
// driver: not stdlib and not the kernel's own dbcore driver packages.
func thirdPartyBlankImports(f *ast.File) []string {
	var out []string
	for _, imp := range f.Imports {
		if imp.Name == nil || imp.Name.Name != "_" || imp.Path == nil {
			continue
		}
		p := strings.Trim(imp.Path.Value, `"`)
		if isStdlib(p) || isKernelDriver(p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

func TestArchitectureNoStraySqlOpen(t *testing.T) {
	files := productionGoFiles(t)
	fset := token.NewFileSet()
	total := 0
	for p, src := range files {
		f, err := parser.ParseFile(fset, p, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		lines := sqlOpenCalls(t, fset, f)
		if len(lines) > 0 {
			t.Errorf("%s: 禁止直接调用 database/sql.Open（行 %v）。连接必须走 createConnectionAt，"+
				"否则方案 2 阶段 C 的内核切换会留下旁路。", p, lines)
		}
		total += len(lines)
	}
	if total != maxSqlOpenAnywhere {
		t.Errorf("生产代码应恰有 %d 处 database/sql.Open，实有 %d 处", maxSqlOpenAnywhere, total)
	}
}

func TestArchitectureNoStrayDriverBlankImport(t *testing.T) {
	files := productionGoFiles(t)
	fset := token.NewFileSet()
	for p, src := range files {
		f, err := parser.ParseFile(fset, p, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		if driverRegistrationFiles[filepath.Base(p)] {
			continue
		}
		if got := thirdPartyBlankImports(f); len(got) > 0 {
			t.Errorf("%s: 生产代码禁止空导入三方驱动 %v；三方驱动注册只允许出现在 drivers.go，"+
				"内核 dbcore/* 注册不限。", p, got)
		}
	}
}
