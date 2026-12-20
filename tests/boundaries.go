package tests

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

const modulePath = "github.com/sinkerine/yeuta"

func boundaryIssues(root string, files []string) []string {
	var issues []string
	for _, file := range files {
		if !strings.HasSuffix(file, ".go") {
			continue
		}
		positions := token.NewFileSet()
		parsed, err := parser.ParseFile(positions, filepath.Join(root, file), nil, 0)
		if errors.Is(err, fs.ErrNotExist) {
			continue // Deleted from the working tree but still in the index.
		}
		if err != nil {
			issues = append(issues, fmt.Sprintf("%s: %v", file, err))
			continue
		}
		report := func(pos token.Pos, message string) {
			issues = append(issues, fmt.Sprintf("%s:%d: %s", file, positions.Position(pos).Line, message))
		}
		imports := make(map[string]string)
		for _, spec := range parsed.Imports {
			importPath, _ := strconv.Unquote(spec.Path.Value)
			name := path.Base(importPath)
			if spec.Name != nil {
				name = spec.Name.Name
			}
			imports[name] = importPath
			if inTree(importPath, "github.com/egoist/mygo") && !inTree(file, "ui") && !inTree(file, "cmd/yeuta") {
				report(spec.Pos(), "only ui/ and cmd/yeuta/ may import mygo")
			}
			if inTree(importPath, modulePath+"/internal/worker") && isCGOFreeCommand(file) {
				report(spec.Pos(), "the cgo-free commands may not import internal/worker")
			}
			if fileWorkPackage(file) && inTree(importPath, modulePath+"/internal/catalog") {
				report(spec.Pos(), "file work must use internal/host instead of importing internal/catalog")
			}
			if inTree(file, "api") && (inTree(importPath, modulePath+"/internal") || inTree(importPath, modulePath+"/cmd")) {
				report(spec.Pos(), "api must not import server packages")
			}
			if inTree(file, "develop") && !pureDevelopImport(importPath) {
				report(spec.Pos(), "develop must not import I/O-capable packages: "+importPath)
			}
		}
		if inTree(file, "develop") {
			ast.Inspect(parsed, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if ok {
					id, ok := call.Fun.(*ast.Ident)
					if ok && id.Obj == nil && (id.Name == "print" || id.Name == "println") {
						report(id.Pos(), "develop must not use builtin output")
					}
				}
				return true
			})
		}
		// The repository checker must inspect arbitrary tracked files and its optional config.
		if file != "tests/repository_checks.go" && (inTree(file, "tests") || strings.HasSuffix(file, "_test.go")) {
			checkTestPhotoPaths(file, parsed, imports, report)
		}
	}
	return issues
}

func inTree(name, prefix string) bool {
	return name == prefix || strings.HasPrefix(name, prefix+"/")
}

func fileWorkPackage(file string) bool {
	for _, dir := range []string{"host", "ingest", "storage", "local", "worker"} {
		if inTree(file, "internal/"+dir) {
			return true
		}
	}
	return false
}

func isCGOFreeCommand(file string) bool {
	return inTree(file, "cmd/yeutad") || inTree(file, "cmd/yeuta-local") || inTree(file, "cmd/yeuta")
}

// Keep develop's dependencies auditable, including local packages: only imports
// checked by this same rule can be added without reviewing the allowlist.
func pureDevelopImport(importPath string) bool {
	switch importPath {
	case "cmp", "errors", "math", "math/big", "math/bits", "slices", "sort", "strconv", "strings":
		return true
	default:
		return inTree(importPath, modulePath+"/develop")
	}
}

func checkTestPhotoPaths(file string, parsed *ast.File, imports map[string]string, report func(token.Pos, string)) {
	mutable := mutableTestPaths(parsed)
	checked := make(map[*ast.SelectorExpr]bool)
	ast.Inspect(parsed, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if ok && isTestFileReader(imports, selector) && safeTestPath(file, call.Args[0], imports, mutable) {
			checked[selector] = true
		}
		return true
	})
	for _, spec := range parsed.Imports {
		name, _ := strconv.Unquote(spec.Path.Value)
		if spec.Name != nil && spec.Name.Name == "." && (name == "os" || name == "io/ioutil" || name == "syscall" || name == "golang.org/x/sys/unix") {
			report(spec.Pos(), "use a named filesystem import so test photo opens can be checked")
		}
	}
	ast.Inspect(parsed, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if ok && isTestFileReader(imports, selector) && !checked[selector] {
			report(selector.Pos(), "test photo opens must use a fixture path or a path under t.TempDir()")
		}
		return true
	})
}

func isTestFileReader(imports map[string]string, selector *ast.SelectorExpr) bool {
	pkg, ok := selector.X.(*ast.Ident)
	if !ok || pkg.Obj != nil {
		return false
	}
	switch imports[pkg.Name] {
	case "os":
		return selector.Sel.Name == "Open" || selector.Sel.Name == "OpenFile" || selector.Sel.Name == "ReadFile" || selector.Sel.Name == "OpenRoot" || selector.Sel.Name == "DirFS"
	case "io/ioutil":
		return selector.Sel.Name == "ReadFile"
	case "syscall", "golang.org/x/sys/unix":
		return selector.Sel.Name == "Open" || selector.Sel.Name == "Openat" || selector.Sel.Name == "Openat2"
	default:
		return false
	}
}

func mutableTestPaths(parsed *ast.File) map[*ast.AssignStmt]bool {
	mutable := make(map[*ast.AssignStmt]bool)
	mark := func(expr ast.Expr, declaration ast.Node) {
		if id, ok := expr.(*ast.Ident); ok && id.Obj != nil {
			if original, ok := id.Obj.Decl.(*ast.AssignStmt); ok && original != declaration {
				mutable[original] = true
			}
		}
	}
	ast.Inspect(parsed, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.AssignStmt:
			for _, expr := range node.Lhs {
				mark(expr, node)
			}
		case *ast.RangeStmt:
			mark(node.Key, node)
			mark(node.Value, node)
		case *ast.UnaryExpr:
			if node.Op == token.AND {
				mark(node.X, nil)
			}
		}
		return true
	})
	return mutable
}

func safeTestPath(file string, expr ast.Expr, imports map[string]string, mutable map[*ast.AssignStmt]bool) bool {
	if literal, ok := expr.(*ast.BasicLit); ok && literal.Kind == token.STRING {
		value, err := strconv.Unquote(literal.Value)
		return err == nil && !path.IsAbs(value) && inTree(path.Join(path.Dir(file), value), "tests/fixtures/files")
	}
	if ident, ok := expr.(*ast.Ident); ok && ident.Obj != nil {
		// Only follow declarations. Limit the accepted shapes to ordinary test paths.
		decl, ok := ident.Obj.Decl.(*ast.AssignStmt)
		return ok && !mutable[decl] && decl.Tok == token.DEFINE && len(decl.Rhs) == 1 && isTempDir(decl.Rhs[0], imports)
	}
	if isTempDir(expr, imports) {
		return true
	}
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) < 2 {
		return false
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "Join" {
		return false
	}
	pkg, ok := selector.X.(*ast.Ident)
	if !ok || pkg.Obj != nil || (imports[pkg.Name] != "path/filepath" && imports[pkg.Name] != "path") {
		return false
	}
	if !safeTestPath(file, call.Args[0], imports, mutable) {
		return false
	}
	for _, arg := range call.Args[1:] {
		literal, ok := arg.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return false
		}
		value, err := strconv.Unquote(literal.Value)
		if err != nil || !filepath.IsLocal(value) || strings.Contains("/"+value+"/", "/../") {
			return false
		}
	}
	return true
}

func isTempDir(expr ast.Expr, imports map[string]string) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "TempDir" {
		return false
	}
	receiver, ok := selector.X.(*ast.Ident)
	if !ok || receiver.Obj == nil {
		return false
	}
	field, ok := receiver.Obj.Decl.(*ast.Field)
	if !ok {
		return false
	}
	receiverType := field.Type
	if pointer, ok := receiverType.(*ast.StarExpr); ok {
		receiverType = pointer.X
	}
	typeName, ok := receiverType.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := typeName.X.(*ast.Ident)
	return ok && imports[pkg.Name] == "testing" &&
		(typeName.Sel.Name == "T" || typeName.Sel.Name == "B" || typeName.Sel.Name == "F" || typeName.Sel.Name == "TB")
}
