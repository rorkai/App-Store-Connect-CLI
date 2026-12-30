package cmdtest

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestLocalizationsScreenshotSetsListInclude(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantQuery string
		wantErr   string
	}{
		{name: "include screenshots", args: []string{"--include", "appScreenshots"}, wantQuery: "include=appScreenshots&limit%5BappScreenshots%5D=50"},
		{name: "include screenshots paginated", args: []string{"--include", "appScreenshots", "--paginate"}, wantQuery: "include=appScreenshots&limit=200&limit%5BappScreenshots%5D=50"},
		{name: "include with next", args: []string{"--include", "appScreenshots", "--next", "https://api.appstoreconnect.apple.com/v1/appStoreVersionLocalizations/loc-1/appScreenshotSets?cursor=AQ"}, wantErr: "Error: localizations screenshot-sets list: --next cannot be combined with --include"},
		{name: "unsupported include", args: []string{"--include", "appStoreVersionLocalization"}, wantErr: "Error: localizations screenshot-sets list: --include must be appScreenshots"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotQuery string
			installScreenshotsListTestClient(t, func(w http.ResponseWriter, req *http.Request) {
				if tt.wantErr != "" || req.URL.Path != "/v1/appStoreVersionLocalizations/loc-1/appScreenshotSets" {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				}
				gotQuery = req.URL.RawQuery
				writeScreenshotsListJSON(t, w, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"},"relationships":{"appScreenshots":{"data":[{"type":"appScreenshots","id":"shot-1"}]}}}],"included":[{"type":"appScreenshots","id":"shot-1","attributes":{"fileName":"home.png"}}],"links":{}}`)
			})

			stdout, stderr, err := runRootCommand(t, append([]string{"localizations", "screenshot-sets", "list", "--localization-id", "loc-1", "--output", "json"}, tt.args...))
			if tt.wantErr != "" {
				if !isUsageClassError(err) || stdout != "" || !strings.HasPrefix(stderr, tt.wantErr) {
					t.Fatalf("expected usage error, got err=%v stdout=%q stderr=%q", err, stdout, stderr)
				}
				return
			}
			if err != nil {
				t.Fatalf("list error: %v (stderr %q)", err, stderr)
			}
			if gotQuery != tt.wantQuery {
				t.Fatalf("query = %q, want %q", gotQuery, tt.wantQuery)
			}
			if !strings.Contains(stdout, `"included":[{"type":"appScreenshots","id":"shot-1"`) {
				t.Fatalf("stdout lost included screenshots: %s", stdout)
			}
		})
	}
}

func TestLocalizationsPreviewSetsListInclude(t *testing.T) {
	const previews = `"included":[{"type":"appPreviews","id":"preview-1","attributes":{"fileName":"home.mov"}}]`
	const next = "https://api.appstoreconnect.apple.com/v1/appStoreVersionLocalizations/loc-1/appPreviewSets?cursor=AQ"
	args := []string{"localizations", "preview-sets", "list", "--localization-id", "loc-1", "--output", "json", "--include"}
	requests := 0
	installScreenshotsListTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		requests++
		if got, want := req.URL.RequestURI(), "/v1/appStoreVersionLocalizations/loc-1/appPreviewSets?include=appPreviews&limit%5BappPreviews%5D=50"; got != want {
			t.Errorf("request = %s, want %s", got, want)
		}
		writeScreenshotsListJSON(t, w, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"},"relationships":{"appPreviews":{"data":[{"type":"appPreviews","id":"preview-1"}]}}}],`+previews+`,"links":{}}`)
	})

	stdout, stderr, err := runRootCommand(t, append(args, "appPreviews"))
	if err != nil || !strings.Contains(stdout, previews) {
		t.Fatalf("list error: %v (stdout %q, stderr %q)", err, stdout, stderr)
	}
	for value, extra := range map[string][]string{"appScreenshots": nil, "appPreviews": {"--next", next}} {
		if _, stderr, err := runRootCommand(t, append(append(slices.Clone(args), value), extra...)); !isUsageClassError(err) {
			t.Errorf("--include %s %v: err = %v, stderr = %q, want a usage error", value, extra, err, stderr)
		}
	}
	if requests != 1 {
		t.Fatalf("requests = %d, want 1", requests)
	}
}

func TestLocalizationsMediaSetViewInclude(t *testing.T) {
	tests := []struct {
		name      string
		group     string
		include   string
		wantPath  string
		wantQuery string
		included  string
		wantErr   string
	}{
		{name: "screenshots", group: "screenshot-sets", include: "appScreenshots", wantPath: "/v1/appScreenshotSets/set-1", wantQuery: "include=appScreenshots&limit%5BappScreenshots%5D=50", included: `{"type":"appScreenshots","id":"media-1","attributes":{"fileName":"home.png"}}`},
		{name: "previews and parent", group: "preview-sets", include: "appStoreVersionLocalization,appPreviews", wantPath: "/v1/appPreviewSets/set-1", wantQuery: "include=appStoreVersionLocalization%2CappPreviews&limit%5BappPreviews%5D=50", included: `{"type":"appPreviews","id":"media-1","attributes":{"fileName":"home.mov"}}`},
		{name: "parent only", group: "screenshot-sets", include: "appCustomProductPageLocalization", wantPath: "/v1/appScreenshotSets/set-1", wantQuery: "include=appCustomProductPageLocalization", included: `{"type":"appCustomProductPageLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}`},
		{name: "previews on screenshot set", group: "screenshot-sets", include: "appPreviews", wantErr: "Error: localizations screenshot-sets view: --include must be one of: appStoreVersionLocalization, appCustomProductPageLocalization, appStoreVersionExperimentTreatmentLocalization, appScreenshots"},
		{name: "screenshots on preview set", group: "preview-sets", include: "appScreenshots", wantErr: "Error: localizations preview-sets view: --include must be one of: appStoreVersionLocalization, appCustomProductPageLocalization, appStoreVersionExperimentTreatmentLocalization, appPreviews"},
		{name: "empty", group: "screenshot-sets", include: "", wantErr: "Error: localizations screenshot-sets view: --include must not be empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotPath, gotQuery string
			installScreenshotsListTestClient(t, func(w http.ResponseWriter, req *http.Request) {
				gotPath, gotQuery = req.URL.Path, req.URL.RawQuery
				setType := strings.Split(req.URL.Path, "/")[2]
				writeScreenshotsListJSON(t, w, `{"data":{"type":"`+setType+`","id":"set-1","attributes":{}},"included":[`+tt.included+`],"links":{}}`)
			})

			stdout, stderr, err := runRootCommand(t, []string{"localizations", tt.group, "view", "--id", "set-1", "--include", tt.include, "--output", "json"})
			if tt.wantErr != "" {
				if !isUsageClassError(err) || gotPath != "" || stdout != "" || !strings.HasPrefix(stderr, tt.wantErr) {
					t.Fatalf("expected usage error before any request, got err=%v path=%q stdout=%q stderr=%q", err, gotPath, stdout, stderr)
				}
				return
			}
			if err != nil {
				t.Fatalf("view error: %v (stderr %q)", err, stderr)
			}
			if gotPath != tt.wantPath || gotQuery != tt.wantQuery {
				t.Fatalf("request = %s?%s, want %s?%s", gotPath, gotQuery, tt.wantPath, tt.wantQuery)
			}
			if !strings.Contains(stdout, `"included":[`+tt.included+`]`) {
				t.Fatalf("stdout lost included resources: %s", stdout)
			}
		})
	}
}
