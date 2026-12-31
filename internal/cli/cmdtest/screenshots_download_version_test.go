package cmdtest

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A version download must give each device folder the layout and order that
// screenshots upload --app reads back, keep equal file names apart, and say
// what it left out.
func TestScreenshotsDownloadVersionRoundTripsThroughUpload(t *testing.T) {
	setupAuth(t)
	source := t.TempDir()
	writePNG(t, filepath.Join(source, "large.png"), 1284, 2778)
	writePNG(t, filepath.Join(source, "small.png"), 1242, 2688)

	shot := func(id, name, asset string) string {
		return `{"type":"appScreenshots","id":"` + id + `","attributes":{"fileName":"` + name + `","imageAsset":{"templateUrl":"https://example.com/` + asset + `.{f}","width":1,"height":1}}}`
	}
	set := func(id, displayType string, shots ...string) string {
		refs := make([]string, len(shots))
		for i, shot := range shots {
			refs[i] = `{"type":"appScreenshots","id":"` + shot + `"}`
		}
		return `{"type":"appScreenshotSets","id":"` + id + `","attributes":{"screenshotDisplayType":"` + displayType + `"},"relationships":{"appScreenshots":{"data":[` + strings.Join(refs, ",") + `]}}}`
	}
	placement := func(id, image string) string {
		return `{"type":"appAssetLibraryPlacements","id":"` + id + `","attributes":{"placementType":"APP_SCREENSHOT","placementGroup":"group","state":"ACTIVE"},"relationships":{"image":{"data":{"type":"appAssetLibraryImages","id":"` + image + `"}}}}`
	}
	version := `{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}}`
	api := map[string]string{
		"/v1/apps/123456789/appStoreVersions":                         `{"data":[` + version + `]}`,
		"/v1/appStoreVersions/version-1":                              `{"data":` + version + `}`,
		"/v1/appStoreVersions/version-1/appStoreVersionLocalizations": `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-en","attributes":{"locale":"en-US"}},{"type":"appStoreVersionLocalizations","id":"loc-de","attributes":{"locale":"de-DE"}}]}`,
		"/v1/appStoreVersionLocalizations/loc-en/appScreenshotSets":   `{"data":[` + set("set-en", "APP_IPHONE_65", "shot-b", "shot-a") + `],"included":[` + shot("shot-a", "../../home.png", "small") + `,` + shot("shot-b", "../../home.png", "large") + `]}`,
		"/v1/appStoreVersionLocalizations/loc-de/appScreenshotSets":   `{"data":[` + set("set-de", "APP_IPAD_PRO_3GEN_129", "shot-gone") + `],"included":[` + shot("shot-gone", "01_ipad.png", "gone") + `]}`,
		"/v1/appStoreVersionLocalizations/loc-en/placements":          `{"data":[` + placement("place-a", "shot-a") + `,` + placement("place-library", "image-library") + `]}`,
		"/v1/appStoreVersionLocalizations/loc-de/placements":          `{"data":[]}`,
		"/v1/appScreenshotSets/set-en/appScreenshots":                 `{"data":[]}`,
	}
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "example.com" {
			data, err := os.ReadFile(filepath.Join(source, filepath.Base(req.URL.Path)))
			if err != nil {
				return jsonResponse(http.StatusNotFound, "")
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
		}
		body, ok := api[req.URL.Path]
		if !ok || req.Method != http.MethodGet {
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return jsonResponse(http.StatusNotFound, apiErrorJSONForStatus(http.StatusNotFound))
		}
		return jsonResponse(http.StatusOK, body)
	})

	outputDir := filepath.Join(t.TempDir(), "shots")
	if _, _, err := runRootWithHTTPTransport(t, stubClient(t, rt), rt, "screenshots", "download", "--app", "123456789", "--version", "1.2.3", "--locale", "ja", "--output-dir", outputDir); err == nil {
		t.Fatal("expected an error for a language the version does not have")
	}
	if _, err := os.Stat(outputDir); !os.IsNotExist(err) {
		t.Fatalf("a refused selection left the output directory behind: %v", err)
	}
	stdout, stderr, err := runRootWithHTTPTransport(t, stubClient(t, rt), rt, "screenshots", "download", "--app", "123456789", "--version", "1.2.3", "--output-dir", outputDir)
	if err == nil {
		t.Fatal("expected an error for the screenshot that could not be downloaded")
	}
	var receipt struct {
		VersionID, Platform       string
		Total, Downloaded, Failed int
		Items                     []struct{ Locale, ID, OutputPath string }
		Failures                  []struct{ Locale, ID string }
		SkippedPlacements         []struct{ Locale, PlacementID, ImageID string }
	}
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("decode receipt: %v\nstdout=%s\nstderr=%s", err, stdout, stderr)
	}
	if receipt.VersionID != "version-1" || receipt.Platform != "IOS" || receipt.Total != 3 || receipt.Downloaded != 2 || receipt.Failed != 1 {
		t.Fatalf("receipt = %+v", receipt)
	}
	if len(receipt.Failures) != 1 || receipt.Failures[0].Locale != "de-DE" || receipt.Failures[0].ID != "shot-gone" {
		t.Fatalf("failures = %+v", receipt.Failures)
	}
	if len(receipt.SkippedPlacements) != 1 || receipt.SkippedPlacements[0].PlacementID != "place-library" || receipt.SkippedPlacements[0].ImageID != "image-library" || receipt.SkippedPlacements[0].Locale != "en-US" {
		t.Fatalf("skipped placements = %+v", receipt.SkippedPlacements)
	}
	for _, item := range receipt.Items {
		if rel, err := filepath.Rel(outputDir, item.OutputPath); err != nil || !filepath.IsLocal(rel) {
			t.Fatalf("item %s left the output directory: %s", item.ID, item.OutputPath)
		}
	}

	deviceDir := filepath.Join(outputDir, "APP_IPHONE_65")
	stdout, stderr, err = runRootWithHTTPTransport(t, stubClient(t, rt), rt, "screenshots", "upload", "--app", "123456789", "--version", "1.2.3", "--path", deviceDir, "--device-type", "IPHONE_65", "--dry-run")
	if err != nil {
		t.Fatalf("upload dry run refused the download: %v\nstderr=%s", err, stderr)
	}
	var plan struct {
		Localizations []struct {
			Locale  string
			Results []struct{ FilePath, State string }
		}
	}
	if err := json.Unmarshal([]byte(stdout), &plan); err != nil {
		t.Fatalf("decode plan: %v\nstdout=%s", err, stdout)
	}
	if len(plan.Localizations) != 1 || plan.Localizations[0].Locale != "en-US" {
		t.Fatalf("plan = %+v", plan)
	}
	var uploaded []string
	for _, result := range plan.Localizations[0].Results {
		data, err := os.ReadFile(result.FilePath)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"large.png", "small.png"} {
			if want, _ := os.ReadFile(filepath.Join(source, name)); slices.Equal(want, data) {
				uploaded = append(uploaded, name)
			}
		}
	}
	if !slices.Equal(uploaded, []string{"large.png", "small.png"}) {
		t.Fatalf("upload order = %v, want the set's order", uploaded)
	}
}

// A blank or repeated selection must stop the command, not widen the download
// to the whole version or drop part of what was asked for.
func TestScreenshotsDownloadVersionRejectsBlankAndRepeatedFlags(t *testing.T) {
	for name, test := range map[string]struct {
		args []string
		want string
	}{
		"blank locale":            {[]string{"--version", "1.0", "--locale", ""}, "--locale must not be empty"},
		"only commas in locale":   {[]string{"--version", "1.0", "--locale", ","}, "--locale must not be empty"},
		"blank device type":       {[]string{"--version", "1.0", "--device-type", " "}, "--device-type must not be empty"},
		"blank platform":          {[]string{"--version", "1.0", "--platform", ""}, "--platform must not be empty"},
		"blank version":           {[]string{"--version-id", "11111111-1111-1111-1111-111111111111", "--version", ""}, "--version must not be empty"},
		"blank screenshot ID":     {[]string{"--version", "1.0", "--id", ""}, "--id must not be empty"},
		"blank localization ID":   {[]string{"--version", "1.0", "--version-localization", ""}, "--version-localization must not be empty"},
		"locale given twice":      {[]string{"--version", "1.0", "--locale", "en-US", "--locale", "de-DE"}, "--locale specified multiple times"},
		"device type given twice": {[]string{"--version", "1.0", "--device-type", "IPHONE_65", "--device-type", "IPHONE_67"}, "--device-type specified multiple times"},
	} {
		t.Run(name, func(t *testing.T) {
			setupAuth(t)
			rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Errorf("unexpected request %s %s", req.Method, req.URL)
				return jsonResponse(http.StatusNotFound, "")
			})
			args := append([]string{"screenshots", "download", "--app", "123456789", "--output-dir", t.TempDir()}, test.args...)
			_, stderr, code := runWithDeps(t, stubClient(t, rt), args...)
			if code != 2 || !strings.Contains(stderr, test.want) {
				t.Fatalf("exit code = %d, stderr = %q, want 2 and %q", code, stderr, test.want)
			}
		})
	}
}
