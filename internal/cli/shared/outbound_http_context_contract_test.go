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

// TestOutboundHTTPRequestsCarryAContext guards the timeout contract: every
// outbound request is bounded by ContextWithTimeout or ContextWithUploadTimeout
// through its context, so a request built without one can hang forever. The
// net/http helpers below build requests on context.Background.
func TestOutboundHTTPRequestsCarryAContext(t *testing.T) {
	t.Parallel()

	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate outbound HTTP contract test")
	}
	repoRoot := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(currentFile))))

	contextless := []string{"Get", "Head", "Post", "PostForm", "NewRequest"}
	fset := token.NewFileSet()
	var violations []string
	inspected := 0
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(repoRoot, dir), func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				if entry.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return fmt.Errorf("parse %s: %w", path, err)
			}
			inspected++
			httpName := importName(file, "net/http")
			if httpName == "" {
				return nil
			}
			ast.Inspect(file, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				viaDefaultClient := false
				if inner, ok := sel.X.(*ast.SelectorExpr); ok && isPackageSelector(inner, httpName, "DefaultClient") {
					viaDefaultClient = true
				}
				if !isPackageSelector(sel, httpName, contextless...) && (!viaDefaultClient || sel.Sel.Name == "Do") {
					return true
				}
				pos := fset.Position(call.Pos())
				rel, relErr := filepath.Rel(repoRoot, pos.Filename)
				if relErr != nil {
					rel = pos.Filename
				}
				violations = append(violations, fmt.Sprintf("%s:%d", rel, pos.Line))
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", dir, err)
		}
	}
	if inspected == 0 {
		t.Fatal("inspected 0 Go files; contract test would pass vacuously")
	}
	sort.Strings(violations)
	if len(violations) > 0 {
		t.Errorf("outbound HTTP requests built without a context (use http.NewRequestWithContext with a context from shared.ContextWithTimeout or shared.ContextWithUploadTimeout):\n%s", strings.Join(violations, "\n"))
	}
}
