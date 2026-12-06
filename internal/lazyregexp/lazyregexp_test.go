package lazyregexp

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const lazyRegexpImportPath = "github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"

func TestRegexpCompilesOnceConcurrently(t *testing.T) {
	pattern := &Regexp{Expr: `^([a-z]+)-([0-9]+)$`}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !pattern.MatchString("asc-42") {
				t.Errorf("expected match for asc-42")
			}
			got := pattern.FindStringSubmatch("asc-42")
			if len(got) != 3 || got[1] != "asc" || got[2] != "42" {
				t.Errorf("unexpected submatch %v", got)
			}
		}()
	}
	wg.Wait()
}

func TestAllLazyRegexpLiteralsCompile(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(repoRoot, "go.mod")); err != nil {
		t.Fatalf("locate repository root: %v", err)
	}

	compiled := 0
	var failures []string
	err := filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "vendor", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		src, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if !bytes.Contains(src, []byte("lazyregexp")) {
			return nil
		}
		count, errs, err := validateLazyRegexpFile(path, src)
		if err != nil {
			return err
		}
		compiled += count
		failures = append(failures, errs...)
		return nil
	})
	if err != nil {
		t.Fatalf("walk repository: %v", err)
	}
	for _, failure := range failures {
		t.Error(failure)
	}
	if compiled == 0 {
		t.Fatal("expected at least one lazyregexp.Regexp literal in repository")
	}
	t.Logf("verified %d lazyregexp.Regexp literals across repository", compiled)

	// Verify the guard catches invalid patterns in both explicit and slice-elided literals.
	badSource := `package sample
import "github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
var a = &lazyregexp.Regexp{Expr: "[unclosed"}
var b = []*lazyregexp.Regexp{{Expr: "(also-bad"}}
`
	_, badErrs, err := validateLazyRegexpFile("sample.go", badSource)
	if err != nil {
		t.Fatalf("parse synthetic sample: %v", err)
	}
	if len(badErrs) != 2 {
		t.Fatalf("expected 2 invalid-pattern errors on synthetic sample, got %d: %v", len(badErrs), badErrs)
	}
}

func validateLazyRegexpFile(filename string, src any) (int, []string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return 0, nil, fmt.Errorf("parse %s: %w", filename, err)
	}

	aliases := lazyRegexpAliases(file)
	if len(aliases) == 0 {
		return 0, nil, nil
	}
	consts := collectStringConsts(file)

	count := 0
	var errs []string
	checkLit := func(lit *ast.CompositeLit) {
		count++
		pos := fset.Position(lit.Pos())
		exprNode, ok := extractRegexpExpr(lit)
		if !ok {
			errs = append(errs, fmt.Sprintf("%s: lazyregexp.Regexp literal is missing Expr", pos))
			return
		}
		pattern, ok := evalStringExpr(exprNode, consts)
		if !ok {
			errs = append(errs, fmt.Sprintf("%s: lazyregexp.Regexp Expr must be a compile-time string literal", pos))
			return
		}
		if _, err := regexp.Compile(pattern); err != nil {
			errs = append(errs, fmt.Sprintf("%s: invalid regex %q: %v", pos, pattern, err))
		}
	}

	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok || lit.Type == nil {
			return true
		}
		if isLazyRegexpType(lit.Type, aliases) {
			checkLit(lit)
			return false
		}
		switch container := lit.Type.(type) {
		case *ast.ArrayType:
			if isLazyRegexpElemType(container.Elt, aliases) {
				for _, elt := range lit.Elts {
					if child := unwrapElidedCompositeLit(elt); child != nil {
						checkLit(child)
					}
				}
			}
		case *ast.MapType:
			if isLazyRegexpElemType(container.Value, aliases) {
				for _, elt := range lit.Elts {
					if kv, ok := elt.(*ast.KeyValueExpr); ok {
						if child := unwrapElidedCompositeLit(kv.Value); child != nil {
							checkLit(child)
						}
					}
				}
			}
		}
		return true
	})

	return count, errs, nil
}

func lazyRegexpAliases(file *ast.File) map[string]bool {
	aliases := map[string]bool{}
	for _, imp := range file.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || importPath != lazyRegexpImportPath {
			continue
		}
		name := "lazyregexp"
		if imp.Name != nil {
			name = imp.Name.Name
		}
		aliases[name] = true
	}
	return aliases
}

func isLazyRegexpType(expr ast.Expr, aliases map[string]bool) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Regexp" {
		return false
	}
	ident, ok := sel.X.(*ast.Ident)
	return ok && aliases[ident.Name]
}

func isLazyRegexpElemType(expr ast.Expr, aliases map[string]bool) bool {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	return isLazyRegexpType(expr, aliases)
}

func unwrapElidedCompositeLit(expr ast.Expr) *ast.CompositeLit {
	if unary, ok := expr.(*ast.UnaryExpr); ok && unary.Op == token.AND {
		expr = unary.X
	}
	lit, ok := expr.(*ast.CompositeLit)
	if !ok || lit.Type != nil {
		return nil
	}
	return lit
}

func extractRegexpExpr(lit *ast.CompositeLit) (ast.Expr, bool) {
	if len(lit.Elts) == 0 {
		return nil, false
	}
	if _, keyed := lit.Elts[0].(*ast.KeyValueExpr); !keyed {
		return lit.Elts[0], true
	}
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Expr" {
			return kv.Value, true
		}
	}
	return nil, false
}

func collectStringConsts(file *ast.File) map[string]string {
	consts := map[string]string{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				if val, ok := evalStringExpr(vs.Values[i], consts); ok {
					consts[name.Name] = val
				}
			}
		}
	}
	return consts
}

func evalStringExpr(expr ast.Expr, consts map[string]string) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		val, err := strconv.Unquote(e.Value)
		if err != nil {
			return "", false
		}
		return val, true
	case *ast.Ident:
		val, ok := consts[e.Name]
		return val, ok
	case *ast.ParenExpr:
		return evalStringExpr(e.X, consts)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		left, okL := evalStringExpr(e.X, consts)
		right, okR := evalStringExpr(e.Y, consts)
		if !okL || !okR {
			return "", false
		}
		return left + right, true
	default:
		return "", false
	}
}
