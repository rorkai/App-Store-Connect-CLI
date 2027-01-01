package asc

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

// A retry wrapper replays its callback. Around a write whose response was lost,
// that sends the write twice, so every replay site must be reviewed for
// idempotency. A new or moved site fails here until it is listed with the
// reason its replay is safe.
var reviewedRetrySites = map[string]string{
	"internal/asc/client_core.go:WithRetry":                                                  "exported wrapper over withRetry; its callers are listed here",
	"internal/asc/client_http.go:doWithHTTPClient":                                           "replays only GET and HEAD; writes go through doMutation",
	"internal/asc/client_http.go:RetryGuardedMutation":                                       "replays only 429 rejections and a 401 for a key accepted before, and each attempt rechecks eligibility",
	"internal/asc/client_http.go:doAppBuildUploadsRead":                                      "GET",
	"internal/asc/client_http.go:doIdempotentMutation":                                       "full-replacement writes; its call sites are checked separately",
	"internal/asc/client_http.go:doMutation":                                                 "callers pass isRateLimitRejection, or IsRetryable from doIdempotentMutation; a 401 for a key accepted before was not applied",
	"internal/asc/client_http.go:doStream":                                                   "GET; only error responses are replayed, never a body handed to the caller",
	"internal/asc/download_retry.go:RetryDownload":                                           "unauthenticated download reads",
	"internal/asc/read_retry.go:RetryIdempotent":                                             "retries are disabled unless the method is GET or HEAD; its callers are listed here",
	"internal/asc/notary.go:doNotary":                                                        "RetryIdempotent; only Notary GET reads are replayed, submissions are sent once, and the notarization wait loop polls through doNotaryOnce so only it retries",
	"internal/storekit/client.go:request":                                                    "RetryIdempotent; only StoreKit GET reads are replayed, writes are sent once",
	"internal/web/auth.go:doRequestBaseWithHTTPClient":                                       "RetryIdempotent; only web GET and HEAD reads are replayed, writes and sign-in are sent once, and callers with their own retry loop use doRequestBaseOnce",
	"internal/asc/notary.go:uploadMultipartPart":                                             "replays only idempotent S3 PUT multipart part uploads with fresh SigV4 signing",
	"internal/asc/upload.go:executeUploadOperation":                                          "replays only PUT byte ranges to presigned upload URLs",
	"internal/itunes/retry.go:do":                                                            "retries are disabled unless the request is GET or HEAD",
	"internal/appleads/auth.go:refreshToken":                                                 "retries only idempotent OAuth client_credentials token exchanges and strips retryability before returning to API callers",
	"internal/appleads/client.go:requestForVersion":                                          "retries only GET, HEAD, and specs marked RetrySafe, which must be reads",
	"internal/cli/analytics/analytics_helpers.go:streamAnalyticsReport":                      "RetryDownload of a report",
	"internal/cli/xcodecloud/xcode_cloud_artifacts.go:newXcodeCloudArtifactsDownloadCommand": "RetryDownload of an artifact",
	"internal/cli/assets/assets_download_helpers.go:downloadURLToFileInRootWithEquivalence":  "RetryDownload of an asset",
	"internal/cli/assets/assets_previews.go:uploadPreviewFilesWithSetCleanup":                "RetryGuardedMutation; replays recheck preview set emptiness before deleting",
	"internal/cli/catalog/catalog.go:newCommand":                                             "RetryGuardedMutation around one write per item",
	"internal/cli/subscriptions/prices_delete_bulk.go:executeSubscriptionPriceBulkDeletes":   "the start date is checked before each attempt and only rejected deletes are replayed",
	"internal/cli/pricing/schedule_edit.go:newPricingScheduleEditCommand":                    "RetryGuardedMutation; replays recheck that the schedule is unchanged",
	"internal/cli/shared/price_schedule_ppp.go:replacePPPSchedule":                           "RetryGuardedMutation; replays recheck that the schedule is unchanged",
	"internal/cli/versions/phased_release_guard.go:step":                                     "RetryGuardedMutation; every attempt rechecks that the release is active",
	"internal/cli/subscriptions/subscriptions.go:newSubscriptionsPricesAddCommand":           "RetryGuardedMutation; replays recheck existing prices",
	"internal/cli/subscriptions/mutation_recovery.go:writeSubscriptionPrice":                 "RetryGuardedMutation; replays recheck matches and eligibility",
}

// Replaying a create can make a second resource, so the transient-failure
// policy is limited to methods whose exact payload converges on one state.
var idempotentMutationMethods = map[string]bool{"PATCH": true, "PUT": true, "DELETE": true}

func TestRetrySitesAreReviewedForIdempotency(t *testing.T) {
	t.Parallel()

	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate retry call sites contract test")
	}
	repoRoot := filepath.Dir(filepath.Dir(filepath.Dir(currentFile)))

	retryFuncs := map[string]bool{"WithRetry": true, "withRetry": true, "RetryGuardedMutation": true, "RetryDownload": true, "RetryIdempotent": true}
	fset := token.NewFileSet()
	found := map[string]bool{}
	var violations []string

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
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			ascName := ""
			if file.Name.Name == "asc" {
				ascName = "."
			}
			for _, imp := range file.Imports {
				importPath, _ := strconv.Unquote(imp.Path.Value)
				if importPath != "github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc" {
					continue
				}
				ascName = "asc"
				if imp.Name != nil {
					ascName = imp.Name.Name
				}
			}

			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				site := rel + ":" + fn.Name.Name
				ast.Inspect(fn.Body, func(node ast.Node) bool {
					call, ok := node.(*ast.CallExpr)
					if !ok {
						return true
					}
					fun := call.Fun
					if index, ok := fun.(*ast.IndexExpr); ok {
						fun = index.X
					}
					switch f := fun.(type) {
					case *ast.Ident:
						if ascName == "." && retryFuncs[f.Name] {
							found[site] = true
						}
					case *ast.SelectorExpr:
						if x, ok := f.X.(*ast.Ident); ok && ascName != "" && ascName != "." && x.Name == ascName && retryFuncs[f.Sel.Name] {
							found[site] = true
						}
						if ascName == "." && f.Sel.Name == "doIdempotentMutation" {
							method := "a non-literal"
							if len(call.Args) > 1 {
								if lit, ok := call.Args[1].(*ast.BasicLit); ok && lit.Kind == token.STRING {
									method, _ = strconv.Unquote(lit.Value)
								}
							}
							if !idempotentMutationMethods[method] {
								violations = append(violations, fmt.Sprintf("%s: doIdempotentMutation method must be a PATCH, PUT, or DELETE literal, got %s", fset.Position(call.Pos()), method))
							}
						}
					}
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}

	for site := range found {
		if _, ok := reviewedRetrySites[site]; !ok {
			violations = append(violations, fmt.Sprintf("%s: unreviewed retry site; confirm every replayed request is idempotent and list it with the reason", site))
		}
	}
	for site := range reviewedRetrySites {
		if !found[site] {
			violations = append(violations, fmt.Sprintf("%s: listed retry site no longer calls a retry wrapper; remove it", site))
		}
	}
	sort.Strings(violations)
	for _, violation := range violations {
		t.Error(violation)
	}
}
