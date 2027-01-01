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
	"strconv"
	"strings"
	"testing"
)

// JSON recovery hints reach agents and logs, so they must stay source-defined.
// Untyped string constants become JSONHint implicitly; anything else needs an
// explicit JSONHint conversion. A new or moved conversion fails here until it
// is listed with the reason its value cannot carry invocation values or
// provider text.
var reviewedJSONHintConversions = map[string]string{
	"cmd/run.go:tagMissingApp":                                                                    "errfmt.AppIDNotFoundHint returns a source constant or empty",
	"internal/cli/ads/endpoints.go:executeEndpoint":                                               "spec.BodyHint comes from the source-defined Apple Ads endpoint table",
	"internal/cli/ads/endpoints.go:readAdsPayload":                                                "kind is a JSONPayloadKind source enum",
	"internal/cli/ads/endpoints.go:validatePlatformQueryMigration":                                "migrations holds only source literals naming legacy fields",
	"internal/cli/ads/endpoints.go:withBodyHint":                                                  "spec comes from the source-defined Apple Ads endpoint table and bodyRule holds source text without values from the file",
	"internal/cli/ads/v5_removal.go:removedAdsV5UsageError":                                       "guidance is a literal or a replacement from the source v5 replacement table",
	"internal/cli/agerating/age_rating.go:explainAgeRatingEditError":                              "flag names come from the source table ageRatingAttributeFlags and the flag lists of --all-none",
	"internal/cli/analytics/analytics_compare.go:compareDateUsageError":                           "reportDateError hints hold source flag names and formats, plus dates re-rendered from time.Parse as YYYY-MM-DD, never raw input",
	"internal/cli/analytics/analytics_sales.go:newAnalyticsSalesCommand":                          "normalizer errors are fixed text listing allowed values, and reportDateError hints add only dates re-rendered from time.Parse as YYYY-MM-DD; salesType is a validated enum and the combinations come from the source table",
	"internal/cli/analytics/analytics_sales_range.go:runSalesReportRange":                         "reportDateError hints hold source flag names and formats, plus dates re-rendered from time.Parse or the clock, never raw input",
	"internal/cli/analytics/analytics_sales_range.go:salesReportRangeFailure":                     "the hint is source text around a validated frequency enum and the source flag name",
	"internal/cli/api/api.go:requestError":                                                        "recovery holds only the resend literal and command templates from firstClassCommands",
	"internal/cli/assetlibrary/lifecycle_conflict.go:resolveLifecycleConflict":                    "group and idFlag are source constants chosen by resource type",
	"internal/cli/assets/assets_screenshots.go:NewAssetsScreenshotsListCommand":                   "selected holds only source flag names",
	"internal/cli/assets/assets_screenshots_discovery.go:limitScreenshotUploadFiles":              "formats only the source constant appScreenshotSetMaxScreenshots",
	"internal/cli/assets/assets_screenshots_validate.go:screenshotFilesError":                     "alpha_channel and duplicate_content issues carry literal remediation text",
	"internal/cli/bundleids/bundle_ids_capabilities.go:capabilitiesAddConflictEntryHints":         "jsonMode renders only the BUNDLE_ID placeholder and capability names from the API table",
	"internal/cli/cloudkit/client.go:explainError":                                                "LoginHint names only the source env var and token type",
	"internal/cli/cloudkit/records.go:backend":                                                    "LoginHint names only the source env var and token type",
	"internal/cli/cloudkit/records.go:explainRecordsError":                                        "index is QUERYABLE or SORTABLE by the regex; the fallback hint is set only from constants and LoginHint, and the Apple field-name path sets jsonHint itself",
	"internal/cli/cloudkit/records.go:userTokenClient":                                            "LoginHint and the key hint name only source env vars and token types",
	"internal/cli/cloudkit/subscriptions.go:explainSubscriptionsError":                            "hint is empty, containerNotFoundHint, or a literal here",
	"internal/cli/gamecenter/game_center_image_exists.go:withGameCenterImageExistsHint":           "formats the template with source command templates that carry placeholders only",
	"internal/cli/localizations/localizations.go:appInfoRequiresAppInfoTypeError":                 "action is list, download or upload, fixed at each call site",
	"internal/cli/localizations/localizations.go:newLocalizationsListCommand":                     "AppInfoSparseFields is a source list",
	"internal/cli/metadata/diagnostics.go:metadataLocaleFileError":                                "candidates are locale codes from the source catalog",
	"internal/cli/metadata/push.go:loadLocalMetadataWithAssets":                                   "dirFlag is a source flag name",
	"internal/cli/metadata/settings.go:readMetadataSettingFile":                                   "settingsSchemaError.hint returns source text for the scope",
	"internal/cli/metadata/settings.go:requireMetadataDir":                                        "dirFlag and scope names are source constants",
	"internal/cli/metadata/validate.go:RequireVersionDir":                                         "dirFlag is a source flag name",
	"internal/cli/metadata/validate.go:newMetadataValidateCommand":                                "formats source constants only",
	"internal/cli/shared/ambiguous.go:jsonRecoveryHint":                                           "e.Flag is one of the three case labels",
	"internal/cli/shared/beta_review_readiness.go:describeMissingBetaReviewInfo":                  "appendMissingBetaReviewDetailInfo adds only source field labels to missing and returns only source flags and placeholders",
	"internal/cli/shared/bundle_id_lookup.go:ResolveBundleIDResource":                             "flag is a source flag name",
	"internal/cli/shared/errors.go:recoveryHint":                                                  "InvalidFlagValueError.Flag and Allowed come from the normalizer's source flag name and allowed list",
	"internal/cli/shared/creative_placement_writes.go:creativePlacementWriteCommand":              "MediaType is IMAGE or VIDEO by the guard",
	"internal/cli/shared/default_app_store_version.go:resolveAndAnnounceDefaultAppStoreVersionTo": "overrideFlag is a source flag name",
	"internal/cli/shared/include_helpers.go:explainInclude":                                       "the names come from the source allow-list and the commands from a source table",
	"internal/cli/shared/included_fields.go:resolveTo":                                            "flag names, fields and includes come from the command's source definition",
	"internal/cli/shared/localization_include_flags.go:resolveTo":                                 "allowed is the command's source include list",
	"internal/cli/shots/shots_frame.go:classifyFrameError":                                        "KoubouSetupError.NextStep holds source install commands with pinned versions",
	"internal/cli/status/status_all_apps.go:runAllApps":                                           "errfmt.AppIDNotFoundHint returns a source constant or empty",
	"internal/cli/storekit/server_api.go:notFoundInEnvironmentError":                              "the Apple code is one of transactionNotFoundCodes, environments are the validated enum, and command is a source path",
	"internal/cli/submit/review_item_not_reviewable.go:NotReviewableHints":                        "retry is a source literal passed by each caller",
	"internal/cli/subscriptions/introductory_offers.go:withIntroductoryOfferExistsHint":           "formats the template with placeholders only",
	"internal/cli/subscriptions/subscriptions.go:newSubscriptionsListCommand":                     "selected holds only source flag names",
	"internal/cli/subscriptions/subscriptions.go:priceListSelectionUsageError":                    "name and allowed are source constants",
	"internal/cli/subscriptions/price_points.go:normalizeOptionalSelection":                       "name is a source flag name",
	"internal/cli/subscriptions/version_selections.go:normalizeSelectionFlag":                     "callers pass source flag names and allowed lists",
	"internal/cli/testflight/beta_groups.go:newBetaGroupsListCommand":                             "buildConflicts holds only source flag names",
	"internal/cli/web/web_review_subscriptions.go:reviewSubscriptionProgressError":                "adds only a count of acknowledged changes",
	"internal/cli/web/web_session_flags.go:webForbiddenError":                                     "RequiredAgreementRemediation returns fixed text per Apple code",
	"internal/cli/web/web_session_flags.go:explainWebError":                                       "webSignInAdvice returns one of two literals; RequiredAgreementRemediation returns fixed text per Apple code",
	"internal/cli/xcodecloud/xcode_cloud_trigger_conflict.go:triggerConflictRecovery":             "formats placeholders and source lookup commands only",
	"internal/cli/xcodecloud/xcode_cloud_workflow_update.go:validateWorkflowUpdate":               "name ranges over a source list of relationship names",
}

func TestJSONHintConversionsAreReviewed(t *testing.T) {
	t.Parallel()

	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate JSON hint conversions contract test")
	}
	repoRoot := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(currentFile))))

	fset := token.NewFileSet()
	found := map[string]bool{}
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
			sharedName := ""
			if file.Name.Name == "shared" && filepath.ToSlash(filepath.Dir(rel)) == "internal/cli/shared" {
				sharedName = "."
			}
			for _, imp := range file.Imports {
				importPath, _ := strconv.Unquote(imp.Path.Value)
				if importPath != "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared" {
					continue
				}
				sharedName = "shared"
				if imp.Name != nil {
					sharedName = imp.Name.Name
				}
			}
			if sharedName == "" {
				return nil
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				site := rel + ":" + fn.Name.Name
				ast.Inspect(fn.Body, func(node ast.Node) bool {
					call, ok := node.(*ast.CallExpr)
					if !ok || len(call.Args) != 1 || isStringLiteralExpr(call.Args[0]) {
						return true
					}
					switch f := call.Fun.(type) {
					case *ast.Ident:
						if sharedName == "." && f.Name == "JSONHint" {
							found[site] = true
						}
					case *ast.SelectorExpr:
						if x, ok := f.X.(*ast.Ident); ok && sharedName != "." && x.Name == sharedName && f.Sel.Name == "JSONHint" {
							found[site] = true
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

	var violations []string
	for site := range found {
		if _, ok := reviewedJSONHintConversions[site]; !ok {
			violations = append(violations, site+": unreviewed JSONHint conversion; confirm the value is source-defined text and list it with the reason")
		}
	}
	for site := range reviewedJSONHintConversions {
		if !found[site] {
			violations = append(violations, site+": listed JSONHint conversion no longer exists; remove it")
		}
	}
	sort.Strings(violations)
	for _, violation := range violations {
		t.Error(violation)
	}
}

// isStringLiteralExpr reports whether expr is string literals joined by +,
// which is source text by construction.
func isStringLiteralExpr(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.BasicLit:
		return e.Kind == token.STRING
	case *ast.ParenExpr:
		return isStringLiteralExpr(e.X)
	case *ast.BinaryExpr:
		return e.Op == token.ADD && isStringLiteralExpr(e.X) && isStringLiteralExpr(e.Y)
	}
	return false
}
