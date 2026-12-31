package cmdtest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// runAssetLibrary runs args on a root built on test deps whose client is
// client, and returns the parse or run error with the deps streams.
func runAssetLibrary(t *testing.T, client func() (*asc.Client, error), args ...string) (string, string, error) {
	t.Helper()
	d, stdout, stderr := newTestDeps(t, client)
	root := rootcmd.RootCommandWithDeps("dev", d)
	runErr := root.Parse(args)
	if runErr == nil {
		runErr = root.Run(context.Background())
	}
	return stdout.String(), stderr.String(), runErr
}

func TestAssetLibraryReads(t *testing.T) {
	for _, tc := range []struct {
		args          []string
		path, payload string
		query         []string
	}{
		{[]string{"view", "--app", "123456789"}, "/v1/apps/123456789/assetLibrary", `{"data":{"type":"appAssetLibraries","id":"lib-1","relationships":{"images":{"links":{"related":"new"}}}},"future":null}`, nil},
		{[]string{"images", "list", "--library-id", "lib-1", "--limit", "1"}, "/v1/appAssetLibraries/lib-1/images", `{"data":[{"type":"appAssetLibraryImages","id":"img-1","attributes":{"referenceName":"Header","state":"APPROVED","future":{"new":true}}}],"links":{},"meta":{"paging":{"total":1}}}`, []string{"limit=1"}},
		{[]string{"images", "view", "--id", "img-1"}, "/v1/appAssetLibraryImages/img-1", `{"data":{"type":"appAssetLibraryImages","id":"img-1","attributes":{"imageAsset":null}}}`, nil},
		{[]string{"placements", "list", "--image-id", "img-1"}, "/v1/appAssetLibraryImages/img-1/placements", `{"data":[{"type":"appAssetLibraryPlacements","id":"place-1","attributes":{"placementType":"PRODUCT_PAGE_HEADER_ASSET"}}]}`, nil},
		{[]string{"videos", "list", "--library-id", "lib-1"}, "/v1/appAssetLibraries/lib-1/videos", `{"data":[]}`, nil},
		{[]string{"specs"}, "/v1/appAssetLibraryRefData", `{"data":[{"type":"appAssetLibraryRefData","id":"1","attributes":{"imageSpecs":[],"videoSpecs":[],"future":1}}]}`, nil},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			setupAuth(t)
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET(tc.path, tc.query...), asctest.JSON(200, tc.payload))
			stdout, stderr, err := runAssetLibrary(t, stubClient(t, reg), append([]string{"asset-library"}, tc.args...)...)
			if err != nil || stderr != "" {
				t.Fatalf("error=%v stderr=%q", err, stderr)
			}
			var got, want any
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatal(err)
			}
			_ = json.Unmarshal([]byte(tc.payload), &want)
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(want)
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("envelope changed: %s", stdout)
			}
		})
	}
}

func TestAssetLibraryValidationBeforeAuth(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	for _, args := range [][]string{
		{"view"},
		{"images", "list"},
		{"images", "view"},
		{"images", "list", "--library-id", "lib", "--limit", "-1"},
		{"images", "list", "--library-id", "lib", "--limit", "201"},
		{"videos", "list", "--library-id", "lib", "--limit", "201"},
		{"images", "placements", "--id", "img", "--limit", "201"},
		{"images", "placements", "--id", "img", "--placement-type", "HEADER"},
		{"videos", "placements", "--id", "vid", "--placement-group", "a/b"},
		{"images", "placements", "--id", "img", "--sort", "referenceName"},
		{"videos", "placements", "--id", "vid", "--state", "failed"},
		{"images", "placements", "--next", "https://api.appstoreconnect.apple.com/v1/apps", "--placement-type", "APP_SCREENSHOT"},
		{"videos", "placements", "--next", "https://api.appstoreconnect.apple.com/v1/apps", "--placement-group", "DEFAULT_PROFILE"},
		{"images", "placements", "--next", "https://api.appstoreconnect.apple.com/v1/apps", "--state", "FAILED"},
		{"videos", "placements", "--next", "https://api.appstoreconnect.apple.com/v1/apps", "--sort", "createdDate"},
		{"images", "placements", "--next", "https://api.appstoreconnect.apple.com/v1/apps", "--placement-id", "place"},
		{"images", "list", "--next", "https://evil.example/v1/apps"},
		{"images", "view", "--id", "../apps"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			_, stderr, err := runAssetLibrary(t, nil, append([]string{"asset-library"}, args...)...)
			if !isUsageClassError(err) || stderr == "" {
				t.Fatalf("expected reported usage error before auth, got %v, stderr=%q", err, stderr)
			}
		})
	}
}

func TestAssetLibraryPaginationAndTable(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appAssetLibraries/lib/images", "limit=200"),
		asctest.JSON(200, `{"data":[{"type":"appAssetLibraryImages","id":"first","attributes":{"referenceName":"First","state":"APPROVED"}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/appAssetLibraries/lib/images?cursor=next"},"future":42}`))
	reg.Register(asctest.GET("/v1/appAssetLibraries/lib/images", "cursor=next"),
		asctest.JSON(200, `{"data":[{"type":"appAssetLibraryImages","id":"second","attributes":{"referenceName":"Second","state":"PREPARE_FOR_SUBMISSION"}}]}`))
	stdout, _, err := runAssetLibrary(t, stubClient(t, reg), "asset-library", "images", "list", "--library-id", "lib", "--paginate", "--output", "table")
	calls := len(reg.Requests())
	if err != nil || calls != 2 || !strings.Contains(stdout, "First") || !strings.Contains(stdout, "Second") || !strings.Contains(stdout, "APPROVED") {
		t.Fatalf("stdout=%s calls=%d err=%v", stdout, calls, err)
	}
}

func TestAssetLibraryRejectsMalformedResponse(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/123456789/assetLibrary"), asctest.JSON(200, `{"oops":true}`))
	stdout, _, err := runAssetLibrary(t, stubClient(t, reg), "asset-library", "view", "--app", "123456789")
	if err == nil || stdout != "" {
		t.Fatalf("malformed response accepted: %q %v", stdout, err)
	}
}

func TestAssetLibrarySpecsPreserveUnmodeledJSONAndRenderObservedDimensions(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	body := `{"data":[{"type":"appAssetLibraryRefData","id":"1","attributes":{"imageSpecs":[{"specId":"header-spec","dimensions":{"minWidth":3840,"maxWidth":3840,"minHeight":1646,"maxHeight":1646},"aspectRatio":"21:9","compatiblePlacementTypes":["PRODUCT_PAGE_HEADER_ASSET"]}],"videoSpecs":[]}}]}`
	reg.Register(asctest.GET("/v1/appAssetLibraryRefData"), asctest.JSON(200, body))
	stdout, _, err := runAssetLibrary(t, stubClient(t, reg), "asset-library", "specs", "--output", "table")
	if err != nil || !strings.Contains(stdout, "3840-3840 x 1646-1646") || !strings.Contains(stdout, "PRODUCT_PAGE_HEADER_ASSET") {
		t.Fatalf("observed specs not rendered: %s %v", stdout, err)
	}
	body = strings.Replace(body, `"aspectRatio":"21:9"`, `"aspectRatio":{"width":21,"height":9}`, 1)
	reg.Register(asctest.GET("/v1/appAssetLibraryRefData"), asctest.JSON(200, body))
	stdout, _, err = runAssetLibrary(t, stubClient(t, reg), "asset-library", "specs", "--output", "json")
	if err != nil || !strings.Contains(stdout, `"aspectRatio":{"width":21,"height":9}`) {
		t.Fatalf("unmodeled JSON lost: %s %v", stdout, err)
	}
}

func TestAssetLibrarySpecsRenderOpaqueAspectRatio(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	body := `{"data":[{"type":"appAssetLibraryRefData","id":"1","attributes":{"imageSpecs":[{"specId":"header","aspectRatio": { "width":21, "height":9 }}],"videoSpecs":[]}}]}`
	for _, format := range []string{"table", "markdown"} {
		reg.Register(asctest.GET("/v1/appAssetLibraryRefData"), asctest.JSON(200, body))
		stdout, _, err := runAssetLibrary(t, stubClient(t, reg), "asset-library", "specs", "--output", format)
		if err != nil || !strings.Contains(stdout, `{"width":21,"height":9}`) {
			t.Fatalf("opaque ratio not rendered (%s): %s %v", format, stdout, err)
		}
	}
}

// Agents hold the app, not its Asset Library ID, so list resolves --app (an
// app ID, bundle ID or exact name) to the library the same way view --app
// reads it, keeps the filters, and prints Apple's list envelope unmodified.
func TestAssetLibraryListResolvesLibraryFromApp(t *testing.T) {
	for _, kind := range []string{"images", "videos"} {
		t.Run(kind, func(t *testing.T) {
			setupAuth(t)
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps", "filter[bundleId]=com.example.app", "limit=200"),
				asctest.JSON(200, `{"data":[{"type":"apps","id":"123456789","attributes":{"bundleId":"com.example.app"}}]}`))
			reg.Register(asctest.GET("/v1/apps/123456789/assetLibrary"), asctest.JSON(200, `{"data":{"type":"appAssetLibraries","id":"lib-9"}}`))
			payload := `{"data":[{"type":"appAssetLibrary","id":"asset-1"}],"links":{},"future":1}`
			reg.Register(asctest.GET("/v1/appAssetLibraries/lib-9/"+kind, "filter[state]=APPROVED"), asctest.JSON(200, payload))
			stdout, stderr, err := runAssetLibrary(t, stubClient(t, reg), "asset-library", kind, "list", "--app", "com.example.app", "--state", "APPROVED", "--output", "json")
			if err != nil || stderr != "" {
				t.Fatalf("error=%v stderr=%q", err, stderr)
			}
			if strings.TrimSpace(stdout) != payload {
				t.Fatalf("envelope changed: %s", stdout)
			}
		})
	}
}

// --app and --library-id name the same library two ways; accepting both would
// silently ignore one, so each command that takes both rejects the pair, and
// rejects neither, before any request.
func TestAssetLibraryLibrarySelectorUsageErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	for _, tc := range []struct {
		args       []string
		wantStderr string
	}{
		{[]string{"images", "list", "--app", "123456789", "--library-id", "lib"}, "Error: asset-library images list: --library-id and --app are mutually exclusive\n"},
		{[]string{"videos", "list", "--app", "123456789", "--library-id", "lib"}, "Error: asset-library videos list: --library-id and --app are mutually exclusive\n"},
		{[]string{"images", "upload", "--app", "123456789", "--library-id", "lib", "--file", "a.png"}, "Error: asset-library images upload: --library-id and --app are mutually exclusive\n"},
		{[]string{"videos", "upload", "--app", "123456789", "--library-id", "lib", "--file", "a.mp4"}, "Error: asset-library videos upload: --library-id and --app are mutually exclusive\n"},
		{[]string{"images", "list", "--library-id", "lib", "--next", "https://api.appstoreconnect.apple.com/v1/appAssetLibraries/other/images?cursor=next"}, "Error: asset-library images list: --next is a page of \"other\", not of --library-id \"lib\";"},
		{[]string{"images", "upload", "--file", "a.png"}, "Error: asset-library images upload: --library-id or --app is required\n"},
		{[]string{"videos", "upload", "--file", "a.mp4"}, "Error: asset-library videos upload: --library-id or --app is required\n"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			stdout, stderr, code := runWithDeps(t, nil, append([]string{"asset-library"}, tc.args...)...)
			if code != 2 || stdout != "" || !strings.HasPrefix(stderr, tc.wantStderr) {
				t.Fatalf("code=%d stdout=%q stderr=%q, want exit 2 and %q", code, stdout, stderr, tc.wantStderr)
			}
		})
	}
}
