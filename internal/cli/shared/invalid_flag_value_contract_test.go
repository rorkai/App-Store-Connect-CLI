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

// invalidFlagValueNormalizers return *InvalidFlagValueError for a rejected
// value. Their errors must reach the usage writer as values, through UsageErr,
// so the flag and its allowed values survive into the JSON error.
var invalidFlagValueNormalizers = map[string]bool{
	"NormalizeSelection":                  true,
	"NormalizeAppStoreVersionPlatform":    true,
	"NormalizeAppStoreVersionPlatforms":   true,
	"NormalizeAppStoreVersionStates":      true,
	"ValidateBetaFeedbackPlatformFilters": true,
	"NormalizePlatform":                   true,
	"NormalizeBundleIDPlatform":           true,
	"NormalizeReviewSubmissionStates":     true,
	"NormalizeVersionMetadataCopyFields":  true,
	"NormalizeOfferCodeEnvironment":       true,
	"ValidateSort":                        true,
	"CanonicalCertificateTypes":           true,
}

var textUsageWriters = map[string]bool{
	"UsageError":             true,
	"UsageErrorf":            true,
	"UsageErrorCtx":          true,
	"UsageErrorfCtx":         true,
	"InvalidUsageError":      true,
	"InvalidUsageErrorf":     true,
	"MissingUsageError":      true,
	"MissingUsageErrorf":     true,
	"InvalidValueUsageError": true,
}

// errorTextSinks take a usage message as text. An error's text passed to one
// loses the error's type, and with it the kind and diagnostic UsageErr reads.
var errorTextSinks = map[string]bool{
	"UsageError":        true,
	"UsageErrorCtx":     true,
	"InvalidUsageError": true,
	"MissingUsageError": true,
	// metadataUsageHintError takes the error now; listing it keeps a return
	// to a message parameter from passing err.Error() unseen.
	"metadataUsageHintError": true,
}

// errorValueSinks take the error itself. Rebuilding it from its own text,
// as errors.New(err.Error()), drops the same type.
var errorValueSinks = map[string]bool{
	"UsageErr":               true,
	"WithUsageHint":          true,
	"metadataUsageHintError": true,
}

func TestUsageErrorsKeepErrorValues(t *testing.T) {
	t.Parallel()

	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate invalid flag value contract test")
	}
	cliDir := filepath.Dir(filepath.Dir(currentFile))
	fset := token.NewFileSet()
	var violations []string
	report := func(node ast.Node, reason string) {
		position := fset.Position(node.Pos())
		relative, err := filepath.Rel(cliDir, position.Filename)
		if err != nil {
			relative = position.Filename
		}
		violations = append(violations, fmt.Sprintf("%s:%d: %s", relative, position.Line, reason))
	}

	err := filepath.WalkDir(cliDir, func(path string, entry fs.DirEntry, walkErr error) error {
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
		ast.Inspect(file, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.CallExpr:
				name := calledName(node.Fun)
				for _, arg := range node.Args {
					if errorTextSinks[name] && concatenatesErrorText(arg) {
						report(node, "pass the error to UsageErr instead of its text to "+name)
					}
					if inner, ok := arg.(*ast.CallExpr); ok && errorValueSinks[name] && calledName(inner.Fun) == "New" {
						for _, innerArg := range inner.Args {
							if concatenatesErrorText(innerArg) {
								report(node, "pass the error to "+name+" instead of a new error built from its text")
							}
						}
					}
				}
			case *ast.BlockStmt:
				for i, statement := range node.List {
					ifStmt, ok := statement.(*ast.IfStmt)
					if !ok || !checksErrorNotNil(ifStmt.Cond) {
						continue
					}
					source := ifStmt.Init
					if source == nil && i > 0 {
						source = node.List[i-1]
					}
					if !callsNormalizer(source) {
						continue
					}
					ast.Inspect(ifStmt.Body, func(inner ast.Node) bool {
						if call, ok := inner.(*ast.CallExpr); ok && textUsageWriters[calledName(call.Fun)] {
							report(call, "a normalizer error must reach UsageErr, not "+calledName(call.Fun))
						}
						return true
					})
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("scan usage error call sites: %v", err)
	}
	if len(violations) == 0 {
		return
	}
	sort.Strings(violations)
	const reportLimit = 25
	if len(violations) > reportLimit {
		violations = append(violations[:reportLimit], fmt.Sprintf("... and %d more", len(violations)-reportLimit))
	}
	t.Fatalf("usage errors built from error text drop *InvalidFlagValueError:\n%s", strings.Join(violations, "\n"))
}

func calledName(function ast.Expr) string {
	switch expression := function.(type) {
	case *ast.Ident:
		return expression.Name
	case *ast.SelectorExpr:
		return expression.Sel.Name
	default:
		return ""
	}
}

// concatenatesErrorText reports whether expression is x.Error() or a string
// concatenation ending in one.
func concatenatesErrorText(expression ast.Expr) bool {
	switch expression := expression.(type) {
	case *ast.CallExpr:
		selector, ok := expression.Fun.(*ast.SelectorExpr)
		return ok && selector.Sel.Name == "Error" && len(expression.Args) == 0
	case *ast.BinaryExpr:
		return expression.Op == token.ADD && (concatenatesErrorText(expression.X) || concatenatesErrorText(expression.Y))
	case *ast.ParenExpr:
		return concatenatesErrorText(expression.X)
	default:
		return false
	}
}

func checksErrorNotNil(condition ast.Expr) bool {
	binary, ok := condition.(*ast.BinaryExpr)
	if !ok || binary.Op != token.NEQ {
		return false
	}
	nilIdent, ok := binary.Y.(*ast.Ident)
	return ok && nilIdent.Name == "nil"
}

func callsNormalizer(statement ast.Stmt) bool {
	assign, ok := statement.(*ast.AssignStmt)
	if !ok {
		return false
	}
	for _, value := range assign.Rhs {
		if call, ok := value.(*ast.CallExpr); ok && invalidFlagValueNormalizers[calledName(call.Fun)] {
			return true
		}
	}
	return false
}
