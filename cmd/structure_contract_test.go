package cmd

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
)

func TestCmdPackageContainsNoPerCommandWrappers(t *testing.T) {
	t.Parallel()

	allowedCommandConstructors := map[string]bool{
		"RootCommand":         true,
		"RootCommandWithDeps": true,
		"RootCommandForArgs":  true,
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read cmd directory: %v", err)
	}

	fset := token.NewFileSet()
	var (
		violations []string
		inspected  int
	)

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		inspected++

		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !fn.Name.IsExported() {
				continue
			}
			if strings.HasSuffix(fn.Name.Name, "Command") && !allowedCommandConstructors[fn.Name.Name] {
				pos := fset.Position(fn.Pos())
				violations = append(violations, fmt.Sprintf("%s:%d: exported command wrapper %s belongs in internal/cli/<domain>", name, pos.Line, fn.Name.Name))
			}
		}
	}

	if inspected == 0 {
		t.Fatal("inspected 0 cmd/*.go files; contract test would pass vacuously")
	}
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Fatalf("cmd/ must only hold root dispatch, not per-command wrappers:\n%s", strings.Join(violations, "\n"))
	}
}
