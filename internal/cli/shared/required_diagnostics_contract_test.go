package shared

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestRequiredUsageCallSitesDeclareParameterIntent(t *testing.T) {
	t.Parallel()

	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate required diagnostics contract test")
	}
	cliDir := filepath.Dir(filepath.Dir(currentFile))
	fset := token.NewFileSet()
	var missing []string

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
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) != 0 || !isMissingRequiredUsageErrorCall(call.Fun) {
				return true
			}
			position := fset.Position(call.Pos())
			relative, err := filepath.Rel(cliDir, position.Filename)
			if err != nil {
				relative = position.Filename
			}
			missing = append(missing, fmt.Sprintf("%s:%d", relative, position.Line))
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("scan required-input diagnostics: %v", err)
	}
	if len(missing) == 0 {
		return
	}

	sort.Strings(missing)
	const reportLimit = 25
	reported := missing
	if len(reported) > reportLimit {
		reported = reported[:reportLimit]
	}
	t.Fatalf(
		"found %d MissingRequiredUsageError calls without explicit parameter intent; pass a public flag name or an explicit empty string for multi-parameter requirements:\n%s",
		len(missing),
		strings.Join(reported, "\n"),
	)
}

func isMissingRequiredUsageErrorCall(function ast.Expr) bool {
	switch expression := function.(type) {
	case *ast.Ident:
		return expression.Name == "MissingRequiredUsageError"
	case *ast.SelectorExpr:
		return expression.Sel.Name == "MissingRequiredUsageError"
	default:
		return false
	}
}

// TestRequiredFlagErrorsAreTypedWhereCreated fails when a missing-flag error is
// written by hand ("--x is required") instead of with RequiredFlag,
// RequiredFlagError or MissingFlagError, which keep the flag for the JSON
// error type. Only helpers whose "%s" label is never a flag may write it.
func TestRequiredFlagErrorsAreTypedWhereCreated(t *testing.T) {
	t.Parallel()

	allowed := map[string]string{
		"appleads/client.go:expandPath":                                              "label is a URL path parameter",
		"asc/client_linkages_generic.go:getTypedResourceLinkages":                    "label is a resource ID argument",
		"asc/client_retention_messages.go:requireRetentionMessageID":                 "label is a resource ID argument",
		"cli/ads/endpoints.go:requireNonEmptyJSONString":                             "label is a JSON body field",
		"cli/distribute/device_observation.go:validateDeviceObservationText":         "label is a device result field",
		"cli/distribute/orchestration_state.go:validatePersistedDistributionPlan":    "label is a saved state field",
		"cli/distribute/orchestration_state.go:validatePersistedDistributionReceipt": "label is a saved state field",
		"cli/metadata/foundation.go:validatePathSegment":                             "label is a path segment name",
		"cli/signing/signing_resign_pipeline.go:validateSigningResignOptions":        "label is an option description",
		"cli/signing/signing_run.go:normalizeSigningRunExpectedSHA256":               "label is an option description",
		"storekit/server_api.go:pathWithID":                                          "label is a URL path parameter",
		"xcode/install.go:validateInstallText":                                       "label is a device result field; --device-id is checked first",
	}
	message := regexp.MustCompile(`^(?:(?:%s|[a-z][a-z0-9-]*(?: [a-z][a-z0-9-]*)*): )?(?:--[a-z0-9][a-z0-9-]*|--%s|%s) is required(?: \(.*\))?$`)
	suffix := regexp.MustCompile(`^ is required(?: \(.*\))?$`)
	constructors := map[string]bool{
		"Errorf": true, "New": true, "Sprintf": true,
		"UsageError": true, "UsageErrorf": true, "UsageErrorCtx": true, "UsageErrorfCtx": true,
		"InvalidInputError": true, "InvalidInputErrorf": true, "usageErrorTo": true, "usageErrorfTo": true,
		"MissingUsageError": true, "MissingUsageErrorf": true, "missingUsageErrorTo": true, "missingUsageErrorfTo": true,
	}

	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate required diagnostics contract test")
	}
	internalDir := filepath.Dir(filepath.Dir(filepath.Dir(currentFile)))
	fset := token.NewFileSet()
	var handWritten []string
	err := filepath.WalkDir(internalDir, func(path string, entry fs.DirEntry, walkErr error) error {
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
		relative, err := filepath.Rel(internalDir, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		for _, declaration := range file.Decls {
			function := "(package)"
			if decl, ok := declaration.(*ast.FuncDecl); ok {
				function = decl.Name.Name
			}
			ast.Inspect(declaration, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok || len(call.Args) == 0 || !constructors[calledName(call.Fun)] {
					return true
				}
				if !handWrittenRequiredFlag(call.Args, message, suffix) {
					return true
				}
				if _, ok := allowed[relative+":"+function]; ok {
					return true
				}
				handWritten = append(handWritten, fmt.Sprintf("%s:%d (%s)", relative, fset.Position(call.Pos()).Line, function))
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan required-flag errors: %v", err)
	}
	if len(handWritten) > 0 {
		sort.Strings(handWritten)
		t.Fatalf("found %d hand-written required-flag errors; use RequiredFlag, RequiredFlagError, or MissingFlagError:\n%s", len(handWritten), strings.Join(handWritten, "\n"))
	}
}

// handWrittenRequiredFlag reports whether a constructor's message argument is
// a required-flag message, either as a literal or as name + " is required".
func handWrittenRequiredFlag(args []ast.Expr, message, suffix *regexp.Regexp) bool {
	for _, arg := range args {
		if binary, ok := arg.(*ast.BinaryExpr); ok && binary.Op == token.ADD {
			if text, ok := stringLiteral(binary.Y); ok && suffix.MatchString(text) {
				return true
			}
		}
	}
	text, ok := stringLiteral(args[0])
	return ok && message.MatchString(text)
}

func stringLiteral(expression ast.Expr) (string, bool) {
	literal, ok := expression.(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return "", false
	}
	text, err := strconv.Unquote(literal.Value)
	return text, err == nil
}
