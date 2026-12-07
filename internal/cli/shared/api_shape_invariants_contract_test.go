package shared

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// TestAPIResponseIndexingContract catches `resp.Data[0]`-style reads of an
// App Store Connect response slice that nothing length-checks first. A filter
// that legitimately matches nothing returns `"data": []`, so an unguarded
// fixed index panics on a valid response.
func TestAPIResponseIndexingContract(t *testing.T) {
	t.Parallel()

	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate API response indexing contract test")
	}
	repoRoot := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(currentFile))))

	fset := token.NewFileSet()
	var (
		violations     []string
		fixedIndexes   int
		inspectedFiles int
	)
	for _, dir := range []string{"cmd", "internal"} {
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
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				lengthChecks := lengthCheckPositions(fn.Body)
				ast.Inspect(fn.Body, func(node ast.Node) bool {
					index, ok := node.(*ast.IndexExpr)
					if !ok || !isResponseSlice(index.X) || !isFixedIndex(index.Index) {
						return true
					}
					fixedIndexes++
					slice := types.ExprString(index.X)
					for _, pos := range lengthChecks[slice] {
						if pos < index.Pos() {
							return true
						}
					}
					position := fset.Position(index.Pos())
					rel, relErr := filepath.Rel(repoRoot, position.Filename)
					if relErr != nil {
						rel = position.Filename
					}
					violations = append(violations, fmt.Sprintf("%s:%d: %s", rel, position.Line, types.ExprString(index)))
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", dir, err)
		}
	}

	if inspectedFiles == 0 || fixedIndexes == 0 {
		t.Fatalf("inspected %d files and %d fixed response indexes; contract test would pass vacuously", inspectedFiles, fixedIndexes)
	}
	sort.Strings(violations)
	if len(violations) > 0 {
		t.Errorf("fixed index into a response Data/Included slice with no earlier len() check in the same function (an empty page panics):\n%s", strings.Join(violations, "\n"))
	}
}

// lengthCheckPositions maps each len(x) argument in body to where it appears.
func lengthCheckPositions(body *ast.BlockStmt) map[string][]token.Pos {
	positions := make(map[string][]token.Pos)
	ast.Inspect(body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return true
		}
		if ident, ok := call.Fun.(*ast.Ident); ok && ident.Name == "len" {
			key := types.ExprString(call.Args[0])
			positions[key] = append(positions[key], call.Pos())
		}
		return true
	})
	return positions
}

func isResponseSlice(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	return ok && (sel.Sel.Name == "Data" || sel.Sel.Name == "Included")
}

// isFixedIndex reports constant indexes and len(x)-n tails, the forms that do
// not come from ranging over the slice.
func isFixedIndex(expr ast.Expr) bool {
	switch index := expr.(type) {
	case *ast.BasicLit:
		return index.Kind == token.INT
	case *ast.BinaryExpr:
		call, ok := index.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		ident, ok := call.Fun.(*ast.Ident)
		return ok && ident.Name == "len" && index.Op == token.SUB
	}
	return false
}
