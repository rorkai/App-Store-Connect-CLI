package shared

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestCLIAndASCInvariantsContract(t *testing.T) {
	t.Parallel()

	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate CLI invariants contract test")
	}
	repoRoot := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(currentFile))))

	fset := token.NewFileSet()
	var (
		manualUsageCalls []string
		processWrites    []string
		osExitCalls      []string
		inspectedFiles   int
	)

	for _, dir := range []string{"cmd", "internal/cli", "internal/asc"} {
		err := filepath.WalkDir(filepath.Join(repoRoot, dir), func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return fmt.Errorf("parse %s: %w", path, err)
			}
			inspectedFiles++

			fmtName := importName(file, "fmt")
			osName := importName(file, "os")

			ast.Inspect(file, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pos := fset.Position(call.Pos())
				rel, err := filepath.Rel(repoRoot, pos.Filename)
				if err != nil {
					rel = pos.Filename
				}
				loc := fmt.Sprintf("%s:%d", rel, pos.Line)

				switch {
				case isPackageSelector(sel, osName, "Exit"):
					osExitCalls = append(osExitCalls, loc)
				case isPackageSelector(sel, fmtName, "Print", "Printf", "Println"):
					processWrites = append(processWrites, loc)
				case isPackageSelector(sel, fmtName, "Fprint", "Fprintf", "Fprintln") && len(call.Args) > 0 && isProcessStream(call.Args[0], osName):
					processWrites = append(processWrites, loc)
				case sel.Sel.Name == "Usage" && len(call.Args) == 0:
					manualUsageCalls = append(manualUsageCalls, loc)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", dir, err)
		}
	}

	if inspectedFiles == 0 {
		t.Fatal("inspected 0 Go files; contract test would pass vacuously")
	}

	sort.Strings(manualUsageCalls)
	sort.Strings(processWrites)
	sort.Strings(osExitCalls)

	if len(manualUsageCalls) > 0 {
		t.Errorf("manual FlagSet.Usage() calls (return flag.ErrHelp instead):\n%s", strings.Join(manualUsageCalls, "\n"))
	}
	if len(processWrites) > 0 {
		t.Errorf("direct writes to the process stdout or stderr (write via shared.PrintOutput or deps.IO):\n%s", strings.Join(processWrites, "\n"))
	}
	if len(osExitCalls) > 0 {
		t.Errorf("os.Exit calls (return errors to cmd/ dispatch):\n%s", strings.Join(osExitCalls, "\n"))
	}
}

// importName returns the name a file uses for the package at importPath, or
// "" when the file does not import it by name.
func importName(file *ast.File, importPath string) string {
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil || path != importPath {
			continue
		}
		if spec.Name == nil {
			return filepath.Base(importPath)
		}
		if spec.Name.Name == "_" || spec.Name.Name == "." {
			return ""
		}
		return spec.Name.Name
	}
	return ""
}

func isPackageSelector(sel *ast.SelectorExpr, pkgName string, funcs ...string) bool {
	ident, ok := sel.X.(*ast.Ident)
	if !ok || pkgName == "" || ident.Name != pkgName || ident.Obj != nil {
		return false
	}
	for _, name := range funcs {
		if sel.Sel.Name == name {
			return true
		}
	}
	return false
}

func isProcessStream(expr ast.Expr, osName string) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	ident, ok := sel.X.(*ast.Ident)
	return ok && osName != "" && ident.Name == osName && ident.Obj == nil &&
		(sel.Sel.Name == "Stdout" || sel.Sel.Name == "Stderr")
}
