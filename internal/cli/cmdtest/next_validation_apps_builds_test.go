package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestAppsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"apps", "list"}, wantErr: "apps list: --next", deps: true},
	})
}

func TestAppsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"apps", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps?cursor=AQ&limit=200",
			dataType: "apps",
			deps:     true,
		},
		{
			args:     []string{"apps", "search-keywords", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/searchKeywords?cursor=AQ&limit=200",
			dataType: "appKeywords",
			deps:     true,
		},
		{
			args:     []string{"apps", "app-encryption-declarations", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appEncryptionDeclarations?cursor=AQ&limit=200",
			dataType: "appEncryptionDeclarations",
			deps:     true,
		},
		{
			args:     []string{"apps", "info", "territory-age-ratings", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appInfos/app-info-1/territoryAgeRatings?cursor=AQ&limit=200",
			dataType: "appInfoTerritoryAgeRatings",
			deps:     true,
		},
	})
}

func TestAppEventsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"app-events", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/appEvents?cursor=AQ&limit=200",
			dataType: "appEvents",
			deps:     true,
		},
		{
			args:     []string{"app-events", "localizations", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appEvents/event-1/localizations?cursor=AQ&limit=200",
			dataType: "appEventLocalizations",
			deps:     true,
		},
		{
			args:     []string{"app-events", "screenshots", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appEventLocalizations/loc-1/appEventScreenshots?cursor=AQ&limit=200",
			dataType: "appEventScreenshots",
			deps:     true,
		},
		{
			args:     []string{"app-events", "video-clips", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appEventLocalizations/loc-1/appEventVideoClips?cursor=AQ&limit=200",
			dataType: "appEventVideoClips",
			deps:     true,
		},
	})
}

func TestAppEventsRelationshipsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"app-events", "links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appEvents/event-1/relationships/localizations?cursor=AQ&limit=200",
			dataType: "appEventLocalizations",
			deps:     true,
		},
		{
			args:     []string{"app-events", "screenshots", "links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appEventLocalizations/loc-1/relationships/appEventScreenshots?cursor=AQ&limit=200",
			dataType: "appEventScreenshots",
			deps:     true,
		},
		{
			args:     []string{"app-events", "video-clips", "links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appEventLocalizations/loc-1/relationships/appEventVideoClips?cursor=AQ&limit=200",
			dataType: "appEventVideoClips",
			deps:     true,
		},
		{
			args:     []string{"app-events", "localizations", "screenshots", "list", "--localization-id", "loc-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appEventLocalizations/loc-1/appEventScreenshots?cursor=AQ&limit=200",
			dataType: "appEventScreenshots",
			deps:     true,
		},
		{
			args:     []string{"app-events", "localizations", "video-clips", "list", "--localization-id", "loc-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appEventLocalizations/loc-1/appEventVideoClips?cursor=AQ&limit=200",
			dataType: "appEventVideoClips",
			deps:     true,
		},
	})
}

const appTagsTerritoriesDeprecationWarning = "Warning: App-tag territories are deprecated in API 4.5; remove territory selections and lookups. Requests are still forwarded for compatibility.\n"

func TestAppTagsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"app-tags", "list"}, wantErr: "app-tags list: --next", deps: true},
	})
}

func TestAppTagsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"app-tags", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/appTags?cursor=AQ&limit=200",
			dataType: "appTags",
			deps:     true,
		},
		{
			args:     []string{"app-tags", "links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/relationships/appTags?cursor=AQ&limit=200",
			dataType: "appTags",
			deps:     true,
		},
		{
			args:       []string{"app-tags", "territories"},
			firstURL:   "https://api.appstoreconnect.apple.com/v1/appTags/tag-1/territories?cursor=AQ&limit=200",
			dataType:   "territories",
			wantStderr: appTagsTerritoriesDeprecationWarning,
			deps:       true,
		},
		{
			args:       []string{"app-tags", "territories-links"},
			firstURL:   "https://api.appstoreconnect.apple.com/v1/appTags/tag-1/relationships/territories?cursor=AQ&limit=200",
			dataType:   "territories",
			wantStderr: appTagsTerritoriesDeprecationWarning,
			deps:       true,
		},
	})
}

func TestAppClipsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"app-clips", "list", "--app", "app-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/appClips?cursor=AQ&limit=200",
			dataType: "appClips",
			deps:     true,
		},
		{
			args:     []string{"app-clips", "advanced-experiences", "list", "--app-clip-id", "clip-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appClips/clip-1/appClipAdvancedExperiences?cursor=AQ&limit=200",
			dataType: "appClipAdvancedExperiences",
			deps:     true,
		},
		{
			args:     []string{"app-clips", "default-experiences", "list", "--app-clip-id", "clip-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appClips/clip-1/appClipDefaultExperiences?cursor=AQ&limit=200",
			dataType: "appClipDefaultExperiences",
			deps:     true,
		},
		{
			args:     []string{"app-clips", "invocations", "list", "--build-bundle-id", "bundle-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/buildBundles/bundle-1/betaAppClipInvocations?cursor=AQ&limit=200",
			dataType: "betaAppClipInvocations",
			deps:     true,
		},
	})
}

func TestAppClipsAppEventsRelationshipsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"app-clips", "advanced-experiences-links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appClips/clip-1/relationships/appClipAdvancedExperiences?cursor=AQ&limit=200",
			dataType: "appClipAdvancedExperiences",
			deps:     true,
		},
		{
			args:     []string{"app-clips", "default-experiences-links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appClips/clip-1/relationships/appClipDefaultExperiences?cursor=AQ&limit=200",
			dataType: "appClipDefaultExperiences",
			deps:     true,
		},
		{
			args:     []string{"app-clips", "default-experiences", "localizations", "list", "--experience-id", "exp-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appClipDefaultExperiences/exp-1/appClipDefaultExperienceLocalizations?cursor=AQ&limit=200",
			dataType: "appClipDefaultExperienceLocalizations",
			deps:     true,
		},
		{
			args:     []string{"app-events", "localizations", "screenshots-links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appEventLocalizations/loc-1/relationships/appEventScreenshots?cursor=AQ&limit=200",
			dataType: "appEventScreenshots",
			deps:     true,
		},
		{
			args:     []string{"app-events", "localizations", "video-clips-links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appEventLocalizations/loc-1/relationships/appEventVideoClips?cursor=AQ&limit=200",
			dataType: "appEventVideoClips",
			deps:     true,
		},
	})
}

func TestBackgroundAssetsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"background-assets", "list"}, wantErr: "background-assets list: --next", deps: true},
		{args: []string{"background-assets", "versions", "list"}, wantErr: "background-assets versions list: --next", deps: true},
		{args: []string{"background-assets", "upload-files", "list"}, wantErr: "background-assets upload-files list: --next", deps: true},
	})
}

func TestBackgroundAssetsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"background-assets", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/backgroundAssets?cursor=AQ&limit=200",
			dataType: "backgroundAssets",
			deps:     true,
		},
		{
			args:     []string{"background-assets", "versions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/backgroundAssets/asset-1/versions?cursor=AQ&limit=200",
			dataType: "backgroundAssetVersions",
			deps:     true,
		},
		{
			args:     []string{"background-assets", "upload-files", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/backgroundAssetVersions/version-1/backgroundAssetUploadFiles?cursor=AQ&limit=200",
			dataType: "backgroundAssetUploadFiles",
			deps:     true,
		},
	})
}

func TestBuildsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"builds", "icons", "list"}, wantErr: "builds icons list: --next", deps: true},
		{args: []string{"builds", "individual-testers", "list"}, wantErr: "builds individual-testers list: --next", deps: true},
		{args: []string{"builds", "metrics", "beta-usages"}, wantErr: "builds metrics beta-usages: --next", deps: true},
		{args: []string{"builds", "links", "view", "--type", "icons"}, wantErr: "builds links view: --next", deps: true},
		{args: []string{"builds", "test-notes", "list", "--build-id", "build-1"}, wantErr: "builds test-notes list: --next", deps: true},
		{args: []string{"builds", "uploads", "files", "list"}, wantErr: "builds uploads files list: --next", deps: true},
		{args: []string{"builds", "uploads", "list"}, wantErr: "builds uploads list: --next", deps: true},
	})
}

func TestBuildsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"builds", "icons", "list", "--build-id", "build-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/builds/build-1/icons?cursor=AQ&limit=200",
			dataType: "buildIcons",
			deps:     true,
		},
		{
			args:     []string{"builds", "icons", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/builds/build-1/icons?cursor=AQ&limit=200",
			dataType: "buildIcons",
			deps:     true,
		},
		{
			args:     []string{"builds", "individual-testers", "list", "--build-id", "build-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/builds/build-1/individualTesters?cursor=AQ&limit=200",
			dataType: "betaTesters",
			deps:     true,
		},
		{
			args:     []string{"builds", "individual-testers", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/builds/build-1/individualTesters?cursor=AQ&limit=200",
			dataType: "betaTesters",
			deps:     true,
		},
		{
			args:     []string{"builds", "links", "view", "--type", "icons"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/builds/build-1/relationships/icons?cursor=AQ&limit=200",
			dataType: "buildIcons",
			deps:     true,
		},
		{
			args:     []string{"builds", "test-notes", "list", "--build-id", "build-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/betaBuildLocalizations?cursor=AQ&limit=200",
			dataType: "betaBuildLocalizations",
			deps:     true,
		},
		{
			args:     []string{"builds", "uploads", "files", "list", "--upload", "upload-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/buildUploads/upload-1/buildUploadFiles?cursor=AQ&limit=200",
			dataType: "buildUploadFiles",
			deps:     true,
		},
		{
			args:     []string{"builds", "uploads", "files", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/buildUploads/upload-1/buildUploadFiles?cursor=AQ&limit=200",
			dataType: "buildUploadFiles",
			deps:     true,
		},
		{
			args:     []string{"builds", "uploads", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/buildUploads?cursor=AQ&limit=200",
			dataType: "buildUploads",
			deps:     true,
		},
	})
}

func TestBuildsRejectsExpiredFilterFromNextWithoutLatest(t *testing.T) {
	commands := []struct {
		args []string
		next string
	}{
		{[]string{"builds", "icons", "list"}, "https://api.appstoreconnect.apple.com/v1/builds/build-1/icons?cursor=AQ"},
		{[]string{"builds", "individual-testers", "list"}, "https://api.appstoreconnect.apple.com/v1/builds/build-1/individualTesters?cursor=AQ"},
		{[]string{"builds", "metrics", "beta-usages"}, "https://api.appstoreconnect.apple.com/v1/builds/build-1/metrics/betaBuildUsages?cursor=AQ"},
	}

	for _, command := range commands {
		for _, expiredFlag := range []string{"--exclude-expired", "--not-expired"} {
			t.Run(strings.Join(command.args, " ")+" "+expiredFlag, func(t *testing.T) {
				args := append(append([]string{}, command.args...), "--next", command.next, expiredFlag)

				root := RootCommand("1.2.3")
				root.FlagSet.SetOutput(io.Discard)

				var runErr error
				stdout, stderr := captureOutput(t, func() {
					if err := root.Parse(args); err != nil {
						t.Fatalf("parse error: %v", err)
					}
					runErr = root.Run(context.Background())
				})

				if !errors.Is(runErr, flag.ErrHelp) {
					t.Fatalf("expected flag.ErrHelp, got %v", runErr)
				}
				wantErr := "Error: --exclude-expired and --not-expired require --latest"
				if stdout != "" {
					t.Fatalf("expected empty stdout, got %q", stdout)
				}
				if !strings.Contains(stderr, wantErr) {
					t.Fatalf("expected stderr to contain %q, got %q", wantErr, stderr)
				}
			})
		}
	}
}

func TestBuildsMetricsBetaUsagesFetchFromNextWithoutBuild(t *testing.T) {
	const nextURL = "https://api.appstoreconnect.apple.com/v1/builds/build-1/metrics/betaBuildUsages?cursor=AQ&limit=50"
	const body = `{"data":[{"date":"2026-02-01","sessions":5}],"links":{"next":""}}`

	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/builds/build-1/metrics/betaBuildUsages", "cursor=AQ", "limit=50"),
		asctest.JSON(http.StatusOK, body))

	stdout, stderr, err := runCommand(t, []string{"builds", "metrics", "beta-usages", "--next", nextURL})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"date":"2026-02-01"`) {
		t.Fatalf("expected beta usage in output, got %q", stdout)
	}
}

// App Store Connect answers 400 "The parameter 'limit' can only be used together
// with 'groupBy' or 'filter' parameters", and this endpoint has neither.
func TestBuildsMetricsBetaUsagesDoesNotSendLimit(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/builds/build-1/metrics/betaBuildUsages"),
		asctest.JSON(http.StatusOK, `{"data":[{"dataPoints":[{"values":{"sessionCount":7}}]}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/builds/build-1/metrics/betaBuildUsages"}}`))

	stdout, stderr, err := runCommand(t, []string{"builds", "metrics", "beta-usages", "--build-id", "build-1", "--limit", "50"})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if query := reg.Requests()[0].URL.RawQuery; query != "" {
		t.Fatalf("query = %q, want none", query)
	}
	if !strings.Contains(stdout, `"sessionCount":7`) || !strings.Contains(stderr, "--limit has no effect") {
		t.Fatalf("stdout = %q, stderr = %q", stdout, stderr)
	}
}

func TestBuildBundlesRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"build-bundles", "file-sizes", "list", "--id", "bundle-1"}, wantErr: "build-bundles file-sizes list: --next", deps: true},
		{args: []string{"build-bundles", "app-clip", "invocations", "list", "--id", "bundle-1"}, wantErr: "build-bundles app-clip invocations list: --next", deps: true},
	})
}

func TestBuildBundlesPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"build-bundles", "file-sizes", "list", "--id", "bundle-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/buildBundles/bundle-1/buildBundleFileSizes?cursor=AQ&limit=200",
			dataType: "buildBundleFileSizes",
			deps:     true,
		},
		{
			args:     []string{"build-bundles", "app-clip", "invocations", "list", "--id", "bundle-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/buildBundles/bundle-1/betaAppClipInvocations?cursor=AQ&limit=200",
			dataType: "betaAppClipInvocations",
			deps:     true,
		},
	})
}

func TestCategoriesEncryptionRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"categories", "subcategories"}, wantErr: "categories subcategories: --next", deps: true},
		{args: []string{"encryption", "declarations", "list"}, wantErr: "encryption declarations list: --next", deps: true},
	})
}

func TestCategoriesEncryptionPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"categories", "subcategories"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appCategories/GAMES/subcategories?cursor=AQ&limit=200",
			dataType: "appCategories",
			deps:     true,
		},
		{
			args:     []string{"encryption", "declarations", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appEncryptionDeclarations?cursor=AQ&limit=200",
			dataType: "appEncryptionDeclarations",
			deps:     true,
		},
	})
}

func TestLocalizationsListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"localizations", "preview-sets", "list"}, wantErr: "localizations preview-sets list: --next", deps: true},
		{args: []string{"localizations", "preview-sets", "links"}, wantErr: "localizations preview-sets links: --next", deps: true},
		{args: []string{"localizations", "screenshot-sets", "list"}, wantErr: "localizations screenshot-sets list: --next", deps: true},
		{args: []string{"localizations", "screenshot-sets", "links"}, wantErr: "localizations screenshot-sets links: --next", deps: true},
		{args: []string{"testflight", "app-localizations", "list"}, wantErr: "testflight app-localizations list: --next", deps: true},
	})
}

func TestLocalizationsListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"localizations", "list", "--version", "version-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersions/version-1/appStoreVersionLocalizations?cursor=AQ&limit=200",
			dataType: "appStoreVersionLocalizations",
			deps:     true,
		},
		{
			args:     []string{"build-localizations", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersions/version-1/appStoreVersionLocalizations?cursor=AQ&limit=200",
			dataType: "appStoreVersionLocalizations",
			deps:     true,
		},
		{
			args:     []string{"localizations", "preview-sets", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersionLocalizations/localization-1/appPreviewSets?cursor=AQ&limit=200",
			dataType: "appPreviewSets",
			deps:     true,
		},
		{
			args:     []string{"localizations", "preview-sets", "links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersionLocalizations/localization-1/relationships/appPreviewSets?cursor=AQ&limit=200",
			dataType: "appPreviewSets",
			deps:     true,
		},
		{
			args:     []string{"localizations", "screenshot-sets", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersionLocalizations/localization-1/appScreenshotSets?cursor=AQ&limit=200",
			dataType: "appScreenshotSets",
			deps:     true,
		},
		{
			args:     []string{"localizations", "screenshot-sets", "links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersionLocalizations/localization-1/relationships/appScreenshotSets?cursor=AQ&limit=200",
			dataType: "appScreenshotSets",
			deps:     true,
		},
		{
			args:     []string{"testflight", "app-localizations", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/betaAppLocalizations?cursor=AQ&limit=200",
			dataType: "betaAppLocalizations",
		},
	})
}

func TestAppInfoLocalizationsNextBindsToSelectedAppInfo(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/appInfos/info-foreign", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"appInfos","id":"info-foreign","relationships":{"app":{"data":{"type":"apps","id":"100000002"}}}}}`))

	nextURL := "https://api.appstoreconnect.apple.com/v1/appInfos/info-foreign/appInfoLocalizations?cursor=AQ"
	stdout, _, runErr := runRootWithDeps(t, stubClient(t, reg), "localizations", "list", "--app", "100000001", "--type", "app-info", "--next", nextURL)
	if runErr == nil || stdout != "" || !strings.Contains(runErr.Error(), `belongs to app "100000002", not "100000001"`) {
		t.Fatalf("run error=%v stdout=%q, want app-info ownership refusal", runErr, stdout)
	}
	if requests := reg.Requests(); len(requests) != 1 || requests[0].URL.Path != "/v1/appInfos/info-foreign" {
		t.Fatalf("requests=%v, want only app-info ownership read", requests)
	}
}

func TestAppInfoLocalizationsNextAcceptsSelectedAppInfo(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/appInfos/info-1", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"appInfos","id":"info-1","relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}}}`))
	reg.Register(asctest.GET("/v1/appInfos/info-1/appInfoLocalizations", "cursor=AQ"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfoLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}],"links":{}}`))

	nextURL := "https://api.appstoreconnect.apple.com/v1/appInfos/info-1/appInfoLocalizations?cursor=AQ"
	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), "localizations", "list", "--app", "100000001", "--type", "app-info", "--next", nextURL, "--output", "json")
	if runErr != nil || stderr != "" || !strings.Contains(stdout, `"id":"loc-1"`) {
		t.Fatalf("run error=%v stdout=%q stderr=%q, want selected app-info page", runErr, stdout, stderr)
	}
	requests := reg.Requests()
	if len(requests) != 2 || requests[0].URL.Path != "/v1/appInfos/info-1" || requests[1].URL.String() != nextURL {
		t.Fatalf("requests=%v, want ownership then selected continuation", requests)
	}
}

func TestAppInfoLocalizationsDownloadNextBindsToSelectedAppInfo(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/appInfos/info-foreign", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"appInfos","id":"info-foreign","relationships":{"app":{"data":{"type":"apps","id":"100000002"}}}}}`))

	nextURL := "https://api.appstoreconnect.apple.com/v1/appInfos/info-foreign/appInfoLocalizations?cursor=AQ"
	stdout, _, runErr := runRootWithDeps(t, stubClient(t, reg), "localizations", "download", "--app", "100000001", "--type", "app-info", "--next", nextURL, "--path", filepath.Join(t.TempDir(), "localizations"))
	if runErr == nil || stdout != "" || !strings.Contains(runErr.Error(), `belongs to app "100000002", not "100000001"`) {
		t.Fatalf("run error=%v stdout=%q, want app-info ownership refusal", runErr, stdout)
	}
	if requests := reg.Requests(); len(requests) != 1 || requests[0].URL.Path != "/v1/appInfos/info-foreign" {
		t.Fatalf("requests=%v, want only app-info ownership read", requests)
	}
}

func TestAppInfoLocalizationsNextRequiresSelectedApp(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	reg := asctest.NewRegistry(t)
	reg.Install()
	nextURL := "https://api.appstoreconnect.apple.com/v1/appInfos/info-1/appInfoLocalizations?cursor=AQ"

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), "localizations", "list", "--type", "app-info", "--next", nextURL, "--output", "json")
	if rootcmd.ExitCodeFromError(runErr) != rootcmd.ExitUsage || stdout != "" || !strings.Contains(stderr, "--app is required") {
		t.Fatalf("run error=%v stdout=%q stderr=%q, want usage refusal before requests", runErr, stdout, stderr)
	}
	if requests := reg.Requests(); len(requests) != 0 {
		t.Fatalf("requests=%v, want zero requests", requests)
	}
}

func TestBuildLocalizationsListNextWithBuildID(t *testing.T) {
	const firstURL = "https://api.appstoreconnect.apple.com/v1/appStoreVersions/version-1/appStoreVersionLocalizations?cursor=AQ&limit=200"
	const secondURL = "https://api.appstoreconnect.apple.com/v1/appStoreVersions/version-1/appStoreVersionLocalizations?cursor=BQ&limit=200"

	tests := []struct {
		name      string
		next      string
		wantPages []string
		wantErr   string
	}{
		{name: "matching version", next: firstURL, wantPages: []string{firstURL, secondURL}},
		{
			name:    "other version",
			next:    "https://api.appstoreconnect.apple.com/v1/appStoreVersions/version-2/appStoreVersionLocalizations?cursor=AQ",
			wantErr: `build-localizations list: --next is not a page of the App Store version attached to --build-id "build-1"`,
		},
		{
			name:    "other collection",
			next:    "https://api.appstoreconnect.apple.com/v1/appStoreVersions/version-1/appStoreVersionPhasedRelease?cursor=AQ",
			wantErr: `build-localizations list: --next is not a page of the App Store version attached to --build-id "build-1"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			wantRequests := append([]string{"https://api.appstoreconnect.apple.com/v1/builds/build-1/appStoreVersion"}, tc.wantPages...)
			reg := asctest.NewRegistry(t)
			for _, want := range wantRequests {
				body := `{"data":{"type":"appStoreVersions","id":"version-1"}}`
				switch want {
				case firstURL:
					body = `{"data":[{"type":"appStoreVersionLocalizations","id":"page-1"}],"links":{"next":"` + secondURL + `"}}`
				case secondURL:
					body = `{"data":[{"type":"appStoreVersionLocalizations","id":"page-2"}],"links":{"next":""}}`
				}
				wantURL, err := url.Parse(want)
				if err != nil {
					t.Fatalf("parse %s: %v", want, err)
				}
				reg.Register(asctest.GET(wantURL.EscapedPath(), strings.Split(wantURL.RawQuery, "&")...), asctest.JSON(http.StatusOK, body))
			}

			stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), "build-localizations", "list", "--build-id", "build-1", "--paginate", "--next", tc.next)

			if tc.wantErr != "" {
				if got := rootcmd.ExitCodeFromError(runErr); got != rootcmd.ExitUsage {
					t.Fatalf("exit code = %d, want %d (err %v)", got, rootcmd.ExitUsage, runErr)
				}
				if stdout != "" {
					t.Fatalf("expected empty stdout, got %q", stdout)
				}
				assertUsageDiagnosticFirstLine(t, stderr, tc.wantErr)
				return
			}
			if runErr != nil {
				t.Fatalf("run error: %v", runErr)
			}
			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}
			requests := reg.Requests()
			if requestCount := len(requests); requestCount != len(wantRequests) {
				t.Fatalf("requests = %d, want %d", requestCount, len(wantRequests))
			}
			for index, req := range requests {
				if req.Method != http.MethodGet || req.URL.String() != wantRequests[index] {
					t.Fatalf("request %d = %s %s, want GET %s", index+1, req.Method, req.URL.String(), wantRequests[index])
				}
			}
			for _, needle := range []string{`"id":"page-1"`, `"id":"page-2"`} {
				if !strings.Contains(stdout, needle) {
					t.Fatalf("expected output to contain %q, got %q", needle, stdout)
				}
			}
		})
	}
}

func TestPreReleaseListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"testflight", "pre-release", "list"}, wantErr: "testflight pre-release list: --next", deps: true},
		{args: []string{"testflight", "pre-release", "builds", "list", "--id", "pr-1"}, wantErr: "testflight pre-release builds list: --next", deps: true},
		{args: []string{"testflight", "pre-release", "links", "view", "--type", "builds"}, wantErr: "testflight pre-release links view: --next", deps: true},
	})
}

func TestPreReleaseListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"testflight", "pre-release", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/preReleaseVersions?cursor=AQ&limit=200",
			dataType: "preReleaseVersions",
		},
		{
			args:     []string{"testflight", "pre-release", "builds", "list", "--id", "pr-1"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/preReleaseVersions/pr-1/builds?cursor=AQ&limit=200",
			dataType: "builds",
		},
		{
			args:     []string{"testflight", "pre-release", "builds", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/preReleaseVersions/pr-1/builds?cursor=AQ&limit=200",
			dataType: "builds",
		},
		{
			args:     []string{"testflight", "pre-release", "links", "view", "--type", "builds"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/preReleaseVersions/pr-1/relationships/builds?cursor=AQ&limit=200",
			dataType: "builds",
		},
	})
}

func TestCustomPagesListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"product-pages", "custom-pages", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/appCustomProductPages?cursor=AQ&limit=200",
			dataType: "appCustomProductPages",
			deps:     true,
		},
		{
			args:     []string{"product-pages", "custom-pages", "versions", "list", "--custom-page-id", "page-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appCustomProductPages/page-1/appCustomProductPageVersions?cursor=AQ&limit=200",
			dataType: "appCustomProductPageVersions",
			deps:     true,
		},
		{
			args:     []string{"product-pages", "custom-pages", "localizations", "list", "--custom-page-version-id", "version-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appCustomProductPageVersions/version-1/appCustomProductPageLocalizations?cursor=AQ&limit=200",
			dataType: "appCustomProductPageLocalizations",
			deps:     true,
		},
		{
			args:     []string{"product-pages", "custom-pages", "localizations", "preview-sets", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appCustomProductPageLocalizations/loc-1/appPreviewSets?cursor=AQ&limit=200",
			dataType: "appPreviewSets",
			deps:     true,
		},
		{
			args:     []string{"product-pages", "custom-pages", "localizations", "screenshot-sets", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appCustomProductPageLocalizations/loc-1/appScreenshotSets?cursor=AQ&limit=200",
			dataType: "appScreenshotSets",
			deps:     true,
		},
	})
}

func TestProfilesListProfileStateFilter(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantFilter string
		response   string
		wantIDs    []string
		wantStates []string
	}{
		{
			name:       "defaults to active and invalid",
			wantFilter: "ACTIVE,INVALID",
			response:   `{"data":[{"type":"profiles","id":"profile-active","attributes":{"name":"Active","profileType":"IOS_APP_STORE","profileState":"ACTIVE"}},{"type":"profiles","id":"profile-invalid","attributes":{"name":"Expired","profileType":"IOS_APP_ADHOC","profileState":"INVALID"}}]}`,
			wantIDs:    []string{"profile-active", "profile-invalid"},
			wantStates: []string{"ACTIVE", "INVALID"},
		},
		{
			name:       "normalizes an explicit state",
			args:       []string{"--profile-state", "invalid"},
			wantFilter: "INVALID",
			response:   `{"data":[{"type":"profiles","id":"profile-invalid","attributes":{"name":"Expired","profileType":"IOS_APP_ADHOC","profileState":"INVALID"}}]}`,
			wantIDs:    []string{"profile-invalid"},
			wantStates: []string{"INVALID"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/profiles", "filter[profileState]="+test.wantFilter), asctest.JSON(http.StatusOK, test.response))

			args := append([]string{"profiles", "list"}, test.args...)
			stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), append(args, "--output", "json")...)
			if runErr != nil {
				t.Fatalf("run error: %v", runErr)
			}
			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}
			var payload struct {
				Data []struct {
					ID         string `json:"id"`
					Attributes struct {
						ProfileState string `json:"profileState"`
					} `json:"attributes"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
				t.Fatalf("unmarshal profiles output: %v\n%s", err, stdout)
			}
			if len(payload.Data) != len(test.wantIDs) {
				t.Fatalf("profile count = %d, want %d", len(payload.Data), len(test.wantIDs))
			}
			for i, profile := range payload.Data {
				if profile.ID != test.wantIDs[i] || profile.Attributes.ProfileState != test.wantStates[i] {
					t.Fatalf("profile[%d] = %+v, want id %q and state %q", i, profile, test.wantIDs[i], test.wantStates[i])
				}
			}
		})
	}
}

func TestProfilesListProfileStateInvalidValueReturnsUsageError(t *testing.T) {
	reg := asctest.NewRegistry(t)

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), "profiles", "list", "--profile-state", "EXPIRED")

	if !errors.Is(runErr, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp usage error, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "--profile-state must be one of: ACTIVE, INVALID") {
		t.Fatalf("expected profile-state usage error, got %q", stderr)
	}
	if requestCount := len(reg.Requests()); requestCount != 0 {
		t.Fatalf("expected 0 requests, got %d", requestCount)
	}
}

func TestProfilesListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"profiles", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/profiles?cursor=AQ&limit=200",
			dataType: "profiles",
			deps:     true,
		},
		{
			args:     []string{"profiles", "links", "certificates"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/profiles/profile-1/relationships/certificates?cursor=AQ&limit=200",
			dataType: "certificates",
			deps:     true,
		},
		{
			args:     []string{"profiles", "links", "devices"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/profiles/profile-1/relationships/devices?cursor=AQ&limit=200",
			dataType: "devices",
			deps:     true,
		},
	})
}
