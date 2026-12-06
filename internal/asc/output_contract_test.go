package asc

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var camelCaseJSONKey = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*$`)

func TestOutputStructsUseCamelCaseJSONTags(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read internal/asc directory: %v", err)
	}

	fset := token.NewFileSet()
	var (
		violations []string
		inspected  int
	)

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "output_") || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		inspected++

		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || !ts.Name.IsExported() {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok || st.Fields == nil {
					continue
				}
				for _, field := range st.Fields.List {
					if field.Tag == nil {
						continue
					}
					rawTag, err := strconv.Unquote(field.Tag.Value)
					if err != nil {
						continue
					}
					jsonTag := reflect.StructTag(rawTag).Get("json")
					if jsonTag == "" || jsonTag == "-" {
						continue
					}
					key := strings.Split(jsonTag, ",")[0]
					if key != "" && !camelCaseJSONKey.MatchString(key) {
						pos := fset.Position(field.Pos())
						violations = append(violations, fmt.Sprintf("%s:%d: %s field json tag %q is not camelCase", name, pos.Line, ts.Name.Name, key))
					}
				}
			}
		}
	}

	if inspected == 0 {
		t.Fatal("inspected 0 output_*.go files; contract test would pass vacuously")
	}
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Fatalf("exported structs in internal/asc/output_*.go must use camelCase JSON tags:\n%s", strings.Join(violations, "\n"))
	}
}
