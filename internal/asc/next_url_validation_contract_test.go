package asc

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNextURLRequestTargetsAreValidatedFirst guards credential handling:
// Client.newRequest attaches the bearer token to any absolute URL outside the
// App Store Connect hosts, so a links.next value may become a request target
// only after validateNextURL rejected untrusted hosts, insecure schemes,
// userinfo, and fragments. Every assignment of a caller-supplied next URL to
// a request target in this package must follow a validateNextURL call on the
// same expression in the same function.
func TestNextURLRequestTargetsAreValidatedFirst(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, name, source, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			validated := map[string]token.Pos{}
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if ok {
					arg := map[string]int{"validateNextURL": 0, "ValidateNextPage": 1}
					ident, _ := call.Fun.(*ast.Ident)
					if ident == nil {
						return true
					}
					if index, ok := arg[ident.Name]; ok {
						key := nodeSource(t, fset, call.Args[index])
						if _, seen := validated[key]; !seen {
							validated[key] = call.Pos()
						}
					}
				}
				return true
			})
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				assign, ok := node.(*ast.AssignStmt)
				if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
					return true
				}
				target, ok := assign.Lhs[0].(*ast.Ident)
				if !ok || (target.Name != "path" && target.Name != "target") {
					return true
				}
				if !isNextURLExpr(assign.Rhs[0]) {
					return true
				}
				checked++
				value := nodeSource(t, fset, assign.Rhs[0])
				if pos, ok := validated[value]; !ok || pos > assign.Pos() {
					t.Errorf("%s: %s = %s is used as a request target without a prior validateNextURL(%s)",
						fset.Position(assign.Pos()), target.Name, value, value)
				}
				return true
			})
		}
	}
	// The scan must keep matching the package's pagination call sites; a
	// rename that hides them all would otherwise pass vacuously.
	if checked < 30 {
		t.Fatalf("checked %d next-URL request targets, want at least 30", checked)
	}
}

func isNextURLExpr(expr ast.Expr) bool {
	switch value := expr.(type) {
	case *ast.SelectorExpr:
		switch value.Sel.Name {
		case "nextURL", "NextURL", "Next":
			return true
		}
	case *ast.Ident:
		switch value.Name {
		case "next", "nextURL":
			return true
		}
	}
	return false
}

func nodeSource(t *testing.T, fset *token.FileSet, node ast.Node) string {
	t.Helper()
	var out strings.Builder
	if err := printer.Fprint(&out, fset, node); err != nil {
		t.Fatal(err)
	}
	return out.String()
}
