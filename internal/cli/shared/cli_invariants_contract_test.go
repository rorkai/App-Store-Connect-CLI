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
	"strings"
	"testing"
)

func TestCLIAndASCInvariantsContract(t *testing.T) {
	t.Parallel()

	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate CLI invariants contract test")
	}
	internalDir := filepath.Dir(filepath.Dir(filepath.Dir(currentFile)))
	cliDir := filepath.Join(internalDir, "cli")
	ascDir := filepath.Join(internalDir, "asc")

	fset := token.NewFileSet()
	var (
		manualUsageCalls []string
		rawFmtPrints     []string
		osExitCalls      []string
		inspectedFiles   int
	)

	walkDir := func(root string, checkCLIOnly bool) error {
		return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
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
				rel, err := filepath.Rel(internalDir, pos.Filename)
				if err != nil {
					rel = pos.Filename
				}
				loc := fmt.Sprintf("%s:%d", rel, pos.Line)

				if ident, ok := sel.X.(*ast.Ident); ok {
					if ident.Name == "os" && sel.Sel.Name == "Exit" {
						osExitCalls = append(osExitCalls, loc)
					}
					if checkCLIOnly && ident.Name == "fmt" {
						switch sel.Sel.Name {
						case "Print", "Printf", "Println":
							rawFmtPrints = append(rawFmtPrints, loc)
						}
					}
				}

				if checkCLIOnly && sel.Sel.Name == "Usage" && len(call.Args) == 0 {
					manualUsageCalls = append(manualUsageCalls, loc)
				}
				return true
			})
			return nil
		})
	}

	if err := walkDir(cliDir, true); err != nil {
		t.Fatalf("scan internal/cli: %v", err)
	}
	if err := walkDir(ascDir, false); err != nil {
		t.Fatalf("scan internal/asc: %v", err)
	}
	if inspectedFiles == 0 {
		t.Fatal("inspected 0 Go files; contract test would pass vacuously")
	}

	sort.Strings(manualUsageCalls)
	sort.Strings(rawFmtPrints)
	sort.Strings(osExitCalls)

	if len(manualUsageCalls) > 0 {
		t.Errorf("manual FlagSet.Usage() calls in internal/cli (return flag.ErrHelp instead):\n%s", strings.Join(manualUsageCalls, "\n"))
	}
	if len(rawFmtPrints) > 0 {
		t.Errorf("raw fmt.Print* calls in internal/cli (write via shared.PrintOutput or deps.IO.Out):\n%s", strings.Join(rawFmtPrints, "\n"))
	}
	if len(osExitCalls) > 0 {
		t.Errorf("os.Exit calls in internal/cli or internal/asc (return errors to cmd/ dispatch):\n%s", strings.Join(osExitCalls, "\n"))
	}
}
