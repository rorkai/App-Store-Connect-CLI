package cmdtest

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// registerLiveVersionLocalization serves the localization loc-116 of the
// live version 1.16 and an editable 1.17 copied from it, whose en-US
// localization is loc-117.
func registerLiveVersionLocalization(reg *asctest.Registry) {
	reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/loc-116", "include=appStoreVersion", "fields[appStoreVersionLocalizations]=locale,appStoreVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-116","attributes":{"locale":"en-US"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"ver-116"}}}},"links":{"self":"x"}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/ver-116", "include=app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"ver-116","attributes":{"platform":"IOS","versionString":"1.16","appStoreState":"READY_FOR_SALE","appVersionState":"READY_FOR_DISTRIBUTION"},"relationships":{"app":{"data":{"type":"apps","id":"100"}}}},"links":{"self":"x"}}`))
	reg.Register(asctest.GET("/v1/apps/100/appStoreVersions", "filter[platform]=IOS", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"ver-117","attributes":{"platform":"IOS","versionString":"1.17","appStoreState":"PREPARE_FOR_SUBMISSION","appVersionState":"PREPARE_FOR_SUBMISSION"}},{"type":"appStoreVersions","id":"ver-116","attributes":{"platform":"IOS","versionString":"1.16","appStoreState":"READY_FOR_SALE","appVersionState":"READY_FOR_DISTRIBUTION"}}],"links":{"self":"x"}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/ver-117/appStoreVersionLocalizations", "filter[locale]=en-US"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-117","attributes":{"locale":"en-US"}}],"links":{"self":"x"}}`))
}

// registerInFlightVersionLocalization serves the localization loc-116 of
// version 1.16, which is waiting for review, on an app whose other version
// is live, so no version is editable and none can be created yet.
func registerInFlightVersionLocalization(reg *asctest.Registry) {
	reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/loc-116", "include=appStoreVersion", "fields[appStoreVersionLocalizations]=locale,appStoreVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-116","attributes":{"locale":"en-US"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"ver-116"}}}},"links":{"self":"x"}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/ver-116", "include=app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"ver-116","attributes":{"platform":"IOS","versionString":"1.16","appStoreState":"WAITING_FOR_REVIEW","appVersionState":"WAITING_FOR_REVIEW"},"relationships":{"app":{"data":{"type":"apps","id":"100"}}}},"links":{"self":"x"}}`))
	reg.Register(asctest.GET("/v1/apps/100/appStoreVersions", "filter[platform]=IOS", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"ver-116","attributes":{"platform":"IOS","versionString":"1.16","appStoreState":"WAITING_FOR_REVIEW","appVersionState":"WAITING_FOR_REVIEW"}},{"type":"appStoreVersions","id":"ver-115","attributes":{"platform":"IOS","versionString":"1.15","appStoreState":"READY_FOR_SALE","appVersionState":"READY_FOR_DISTRIBUTION"}}],"links":{"self":"x"}}`))
}

// registerOnlyLiveVersionLocalization serves the localization loc-116 of
// the live version 1.16 on an app with no other version, so the next
// version has to be created.
func registerOnlyLiveVersionLocalization(reg *asctest.Registry) {
	reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/loc-116", "include=appStoreVersion", "fields[appStoreVersionLocalizations]=locale,appStoreVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-116","attributes":{"locale":"en-US"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"ver-116"}}}},"links":{"self":"x"}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/ver-116", "include=app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"ver-116","attributes":{"platform":"IOS","versionString":"1.16","appStoreState":"READY_FOR_SALE","appVersionState":"READY_FOR_DISTRIBUTION"},"relationships":{"app":{"data":{"type":"apps","id":"100"}}}},"links":{"self":"x"}}`))
	reg.Register(asctest.GET("/v1/apps/100/appStoreVersions", "filter[platform]=IOS", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"ver-116","attributes":{"platform":"IOS","versionString":"1.16","appStoreState":"READY_FOR_SALE","appVersionState":"READY_FOR_DISTRIBUTION"}}],"links":{"self":"x"}}`))
}

const liveVersionFacts = "belongs to version 1.16 (IOS, id ver-116), which is READY_FOR_DISTRIBUTION, and App Store Connect changes screenshots only on an editable version. A version created with --copy-metadata-from has its own localizations and screenshots with different IDs.\nVersion 1.17 (PREPARE_FOR_SUBMISSION) is editable: use its en-US localization, listed with `asc screenshots list --version-localization \"loc-117\"`."

// A screenshot ID listed from the live version, not from a draft copied from
// it, gets a 409 on delete. The error names the version that owns it and the
// draft's localization, so the caller does not retry against the live one.
func TestScreenshotsDeleteConflictNamesOwningVersion(t *testing.T) {
	tests := []struct {
		name       string
		screenshot asctest.Responder
		owner      func(*asctest.Registry)
		jsonErrors bool
		wantHint   string
	}{
		{
			name:       "owning version read back",
			screenshot: asctest.JSON(http.StatusOK, `{"data":{"type":"appScreenshots","id":"shot-1","relationships":{"appScreenshotSet":{"data":{"type":"appScreenshotSets","id":"set-1"}}}},"links":{"self":"x"}}`),
			owner:      registerLiveVersionLocalization,
			wantHint:   "Hint: Screenshot shot-1 " + liveVersionFacts,
		},
		{
			name:       "owning version in review and no editable version",
			screenshot: asctest.JSON(http.StatusOK, `{"data":{"type":"appScreenshots","id":"shot-1","relationships":{"appScreenshotSet":{"data":{"type":"appScreenshotSets","id":"set-1"}}}},"links":{"self":"x"}}`),
			owner:      registerInFlightVersionLocalization,
			wantHint:   "\nNo IOS version is editable, and App Store Connect refuses a new IOS version until version 1.16 is released or leaves review. Version 1.16 is WAITING_FOR_REVIEW; wait until review finishes or it is released, or inspect it: asc versions view --version-id \"ver-116\"\n",
		},
		{
			name:       "owning version in review and no editable version, JSON error",
			screenshot: asctest.JSON(http.StatusOK, `{"data":{"type":"appScreenshots","id":"shot-1","relationships":{"appScreenshotSet":{"data":{"type":"appScreenshotSets","id":"set-1"}}}},"links":{"self":"x"}}`),
			owner:      registerInFlightVersionLocalization,
			jsonErrors: true,
			wantHint:   `"hint":"The screenshot's App Store version is not editable, no version on its platform is editable, and App Store Connect creates no new version there until the version in progress is released or leaves review. Find that version and its state with asc versions list --app APP_ID --platform PLATFORM, then see its next step with asc review status --app APP_ID --version-id VERSION_ID."`,
		},
		{
			name:       "owning version live and no other version, JSON error",
			screenshot: asctest.JSON(http.StatusOK, `{"data":{"type":"appScreenshots","id":"shot-1","relationships":{"appScreenshotSet":{"data":{"type":"appScreenshotSets","id":"set-1"}}}},"links":{"self":"x"}}`),
			owner:      registerOnlyLiveVersionLocalization,
			jsonErrors: true,
			wantHint:   "create the next one with asc versions create --app APP_ID --version NEXT_VERSION --platform PLATFORM --copy-metadata-from VERSION",
		},
		{
			name:       "owning version unreadable",
			screenshot: asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'appScreenshots' with id 'shot-1'"}]}`),
			wantHint:   "Hint: App Store Connect changes screenshots only while their App Store version is editable.",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.DELETE("/v1/appScreenshots/shot-1"), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"The screenshot cannot be deleted in its current state."}]}`))
			reg.Register(asctest.GET("/v1/appScreenshots/shot-1", "include=appScreenshotSet"), test.screenshot)
			if test.owner != nil {
				reg.Register(asctest.GET("/v1/appScreenshotSets/set-1", "include=appStoreVersionLocalization"),
					asctest.JSON(http.StatusOK, `{"data":{"type":"appScreenshotSets","id":"set-1","relationships":{"appStoreVersionLocalization":{"data":{"type":"appStoreVersionLocalizations","id":"loc-116"}}}},"links":{"self":"x"}}`))
				test.owner(reg)
			}

			args := []string{"screenshots", "delete", "--id", "shot-1", "--confirm"}
			if test.jsonErrors {
				args = append([]string{"--error-format", "json"}, args...)
			}
			_, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
			if code == cmd.ExitSuccess {
				t.Fatalf("screenshots delete exited 0, want the conflict; stderr: %s", stderr)
			}
			wants := []string{test.wantHint}
			if !test.jsonErrors {
				wants = append(wants, "The screenshot cannot be deleted in its current state.")
			}
			for _, want := range wants {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
				}
			}
		})
	}
}

// A replacement previewed against the live version's localization fails on
// the live screenshots; the error names the live version and the draft's
// localization to target instead.
func TestScreenshotsUploadStateErrorNamesOwningVersion(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	dir := t.TempDir()
	t.Chdir(dir)
	writeCmdtestScreenshotPNG(t, dir, "01-home.png")
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/loc-116", "include=appStoreVersion", "fields[appStoreVersionLocalizations]=appStoreVersion", "fields[appStoreVersions]=app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-116","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"ver-116"}}}},"links":{"self":"x"}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/ver-116", "include=app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"ver-116","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"100"}}}},"links":{"self":"x"}}`))
	reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/loc-116/appScreenshotSets"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{"self":"x"}}`))
	reg.Register(asctest.GET("/v1/appScreenshotSets/set-1/appScreenshots"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"live-shot","attributes":{"fileName":"old.png","assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}],"links":{"self":"x"}}`))
	reg.Register(asctest.GET("/v1/appScreenshotSets/set-1/relationships/appScreenshots", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"live-shot"}],"links":{"self":"x"}}`))
	registerLiveVersionLocalization(reg)

	_, stderr, code := runWithDeps(t, stubClient(t, reg), "screenshots", "upload", "--app", "100", "--version-localization", "loc-116", "--path", dir, "--device-type", "IPHONE_65", "--replace", "--dry-run")
	if code == cmd.ExitSuccess {
		t.Fatalf("screenshots upload exited 0, want the state error; stderr: %s", stderr)
	}
	if want := fmt.Sprintf("Hint: Localization loc-116 %s", liveVersionFacts); !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
	}
}

func TestScreenshotsUploadSetConflictNamesOwningVersion(t *testing.T) {
	for _, test := range []struct {
		name     string
		target   []string
		setThere bool
	}{
		{"localization", []string{"--version-localization", "loc-116"}, false},
		{"version and locale", []string{"--version-id", "ver-116", "--locale", "en-US"}, false},
		{"screenshot refused in a set", []string{"--version-localization", "loc-116"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			dir := t.TempDir()
			t.Chdir(dir)
			writeCmdtestScreenshotPNG(t, dir, "01-home.png")
			reg := asctest.NewRegistry(t)
			if test.target[0] == "--version-id" {
				reg.Register(asctest.GET("/v1/appStoreVersions/ver-116", "include=app"),
					asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"ver-116","attributes":{"platform":"IOS","versionString":"1.16"},"relationships":{"app":{"data":{"type":"apps","id":"100"}}}},"links":{"self":"x"}}`))
				reg.Register(asctest.GET("/v1/appStoreVersions/ver-116/appStoreVersionLocalizations", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-116","attributes":{"locale":"en-US"}}],"links":{"self":"x"}}`))
			}
			sets, create := "", "/v1/appScreenshotSets"
			if test.setThere {
				sets, create = `{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}`, "/v1/appScreenshots"
				reg.Register(asctest.GET("/v1/appScreenshotSets/set-1/appScreenshots"), asctest.JSON(http.StatusOK, `{"data":[],"links":{"self":"x"}}`))
				reg.Register(asctest.GET("/v1/appScreenshotSets/set-1/relationships/appScreenshots", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{"self":"x"}}`))
			}
			reg.Register(asctest.GET("/v1/appStoreVersionLocalizations/loc-116/appScreenshotSets"),
				asctest.JSON(http.StatusOK, `{"data":[`+sets+`],"links":{"self":"x"}}`))
			reg.Register(asctest.POST(create),
				asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.INVALID_STATE","title":"An attribute value is not acceptable for the current resource state."}]}`))
			registerLiveVersionLocalization(reg)

			_, stderr, code := runWithDeps(t, stubClient(t, reg), append([]string{"screenshots", "upload", "--path", dir, "--device-type", "IPHONE_65"}, test.target...)...)
			if code == cmd.ExitSuccess {
				t.Fatalf("screenshots upload exited 0, want the conflict; stderr: %s", stderr)
			}
			if want := "Localization loc-116 " + liveVersionFacts; !strings.Contains(stderr, want) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
			}
		})
	}
}
