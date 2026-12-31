package cmdtest

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestAppsInfoEditVersionIDScopesSelectedApp(t *testing.T) {
	const selectedAppID = "100000001"
	tests := []struct {
		name         string
		appFlag      string
		envApp       string
		versionID    string
		ownerAppID   string
		wantError    string
		wantRequests int
	}{
		{
			name:         "foreign version refuses before localization read",
			appFlag:      selectedAppID,
			versionID:    "version-foreign",
			ownerAppID:   "100000002",
			wantError:    `version "version-foreign" belongs to app "100000002", not "100000001"`,
			wantRequests: 1,
		},
		{
			name:         "matching selected app writes",
			appFlag:      selectedAppID,
			versionID:    "version-owned",
			ownerAppID:   selectedAppID,
			wantRequests: 3,
		},
		{
			name:         "configured app provenance writes",
			envApp:       "com.example.app",
			versionID:    "version-configured",
			ownerAppID:   selectedAppID,
			wantRequests: 4,
		},
		{
			name:         "unscoped direct version ID remains supported",
			versionID:    "version-direct",
			wantRequests: 3,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			if test.envApp != "" {
				t.Setenv("ASC_APP_ID", test.envApp)
			}

			reg := asctest.NewRegistry(t)
			reg.Install()
			if test.envApp != "" {
				reg.Register(
					asctest.GET("/v1/apps", "filter[bundleId]="+test.envApp, "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"apps","id":"100000001","attributes":{"bundleId":"com.example.app"}}],"links":{}}`),
				)
			}

			versionPath := "/v1/appStoreVersions/" + test.versionID
			versionBody := `{"data":{"type":"appStoreVersions","id":"` + test.versionID + `","attributes":{"platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION"}`
			if test.ownerAppID != "" {
				versionBody += `,"relationships":{"app":{"data":{"type":"apps","id":"` + test.ownerAppID + `"}}}`
			}
			versionBody += "}}"
			versionMatcher := asctest.GET(versionPath)
			if test.appFlag != "" || test.envApp != "" {
				versionMatcher = asctest.GET(versionPath, "include=app")
			}
			reg.Register(versionMatcher, asctest.JSON(http.StatusOK, versionBody))

			if test.wantError == "" {
				reg.Register(
					asctest.GET(versionPath+"/appStoreVersionLocalizations", "filter[locale]=en-US", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US","whatsNew":"Old"}}],"links":{"next":""}}`),
				)
				reg.Register(
					asctest.PATCH("/v1/appStoreVersionLocalizations/loc-1"),
					asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US","whatsNew":"Bug fixes"}}}`),
				)
			}

			args := []string{"apps", "info", "edit"}
			if test.appFlag != "" {
				args = append(args, "--app", test.appFlag)
			}
			if test.wantError == "" {
				args = append(args, "--platform", "IOS", "--state", "PREPARE_FOR_SUBMISSION")
			}
			args = append(args, "--version-id", test.versionID, "--locale", "en-US", "--whats-new", "Bug fixes", "--output", "json")
			stdout, _, err := runRootWithDeps(t, stubClient(t, reg), args...)

			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("err = %v, want %q", err, test.wantError)
				}
				if stdout != "" {
					t.Fatalf("stdout = %q, want empty output", stdout)
				}
				for _, request := range reg.Requests() {
					if strings.Contains(request.URL.Path, "appStoreVersionLocalizations") {
						t.Fatalf("request %s reached localization path after ownership refusal", request.URL.Path)
					}
				}
			} else if err != nil {
				t.Fatalf("run error: %v", err)
			}
			requests := reg.Requests()
			if len(requests) != test.wantRequests {
				t.Fatalf("requests = %v, want %d requests", requests, test.wantRequests)
			}
			if test.wantError == "" && requests[len(requests)-1].Method != http.MethodPatch {
				t.Fatalf("last request = %v, want PATCH", requests[len(requests)-1])
			}
		})
	}
}

func TestAppsInfoViewVersionIDRefusesForeignVersionBeforeLocalizationRead(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(
		asctest.GET("/v1/appStoreVersions/version-foreign", "include=app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-foreign","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"100000002"}}}}}`),
	)

	stdout, _, err := runRootWithDeps(
		t,
		stubClient(t, reg),
		"apps", "info", "view",
		"--app", "100000001",
		"--version-id", "version-foreign",
		"--output", "json",
	)
	if err == nil || !strings.Contains(err.Error(), `version "version-foreign" belongs to app "100000002", not "100000001"`) {
		t.Fatalf("err = %v, want foreign-version refusal", err)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty output", stdout)
	}
	requests := reg.Requests()
	if len(requests) != 1 || requests[0].URL.Path != "/v1/appStoreVersions/version-foreign" {
		t.Fatalf("requests = %v, want only the ownership read", requests)
	}
}

func TestAppsInfoViewNextUsesOwnedCursorVersion(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(
		asctest.GET("/v1/appStoreVersions/version-old", "include=app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-old","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}}}`),
	)
	reg.Register(
		asctest.GET("/v1/appStoreVersions/version-old/appStoreVersionLocalizations", "cursor=older"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-old","attributes":{"locale":"en-US"}}],"links":{}}`),
	)

	nextURL := "https://api.appstoreconnect.apple.com/v1/appStoreVersions/version-old/appStoreVersionLocalizations?cursor=older"
	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "apps", "info", "view", "--app", "100000001", "--next", nextURL, "--output", "json")
	if err != nil || stderr != "" || !strings.Contains(stdout, `"id":"loc-old"`) {
		t.Fatalf("run error=%v stdout=%q stderr=%q, want owned older-version cursor output", err, stdout, stderr)
	}
	requests := reg.Requests()
	if len(requests) != 2 || requests[0].URL.Path != "/v1/appStoreVersions/version-old" || requests[1].URL.Path != "/v1/appStoreVersions/version-old/appStoreVersionLocalizations" {
		t.Fatalf("requests=%v, want ownership then older-version localization reads", requests)
	}
}

func TestAppsInfoViewNextRefusesForeignCursorVersionBeforeLocalizationRead(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(
		asctest.GET("/v1/appStoreVersions/version-foreign", "include=app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-foreign","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"100000002"}}}}}`),
	)

	nextURL := "https://api.appstoreconnect.apple.com/v1/appStoreVersions/version-foreign/appStoreVersionLocalizations?cursor=foreign"
	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "apps", "info", "view", "--app", "100000001", "--next", nextURL, "--output", "json")
	if err == nil || !strings.Contains(err.Error(), `version "version-foreign" belongs to app "100000002", not "100000001"`) {
		t.Fatalf("err=%v, want foreign cursor-version refusal", err)
	}
	if stdout != "" || stderr != "" {
		t.Fatalf("stdout=%q stderr=%q, want no output", stdout, stderr)
	}
	requests := reg.Requests()
	if len(requests) != 1 || requests[0].URL.Path != "/v1/appStoreVersions/version-foreign" {
		t.Fatalf("requests=%v, want only foreign-version ownership read", requests)
	}
}

func TestAppsInfoViewNextSupportsStandaloneCursor(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(
		asctest.GET("/v1/appStoreVersions/version-old/appStoreVersionLocalizations", "cursor=standalone"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-standalone","attributes":{"locale":"en-US"}}],"links":{}}`),
	)

	nextURL := "https://api.appstoreconnect.apple.com/v1/appStoreVersions/version-old/appStoreVersionLocalizations?cursor=standalone"
	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "apps", "info", "view", "--next", nextURL, "--output", "json")
	if err != nil || stderr != "" || !strings.Contains(stdout, `"id":"loc-standalone"`) {
		t.Fatalf("run error=%v stdout=%q stderr=%q, want standalone cursor output", err, stdout, stderr)
	}
	requests := reg.Requests()
	if len(requests) != 1 || requests[0].URL.Path != "/v1/appStoreVersions/version-old/appStoreVersionLocalizations" {
		t.Fatalf("requests=%v, want one standalone cursor read", requests)
	}
}

func TestAppsInfoViewCursorHonorsPlatformAndStateFilters(t *testing.T) {
	const versionPath = "/v1/appStoreVersions/version-old"
	const localizationPath = versionPath + "/appStoreVersionLocalizations"
	for _, test := range []struct {
		name   string
		args   []string
		flag   string
		states string
	}{
		{name: "matching state without legacy attribute", args: []string{"--state", "PREPARE_FOR_SUBMISSION"}, states: `"appVersionState":"PREPARE_FOR_SUBMISSION"`},
		{name: "conflicting state attributes", args: []string{"--state", "PENDING_DEVELOPER_RELEASE"}, flag: "--state", states: `"appStoreState":"PREORDER_READY_FOR_SALE","appVersionState":"PENDING_DEVELOPER_RELEASE"`},
		{name: "platform mismatch", args: []string{"--platform", "MAC_OS"}, flag: "--platform"},
		{name: "legacy state mismatch", args: []string{"--state", "READY_FOR_SALE"}, flag: "--state"},
		{name: "modern state mismatch", args: []string{"--state", "PROCESSING_FOR_DISTRIBUTION"}, flag: "--state"},
		{name: "matching legacy state", args: []string{"--state", "PREPARE_FOR_SUBMISSION"}},
		{name: "matching modern state and platform", args: []string{"--state", "READY_FOR_DISTRIBUTION", "--platform", "IOS"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.states == "" {
				test.states = `"appStoreState":"PREPARE_FOR_SUBMISSION","appVersionState":"READY_FOR_DISTRIBUTION"`
			}
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET(versionPath, "include=app"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-old","attributes":{"platform":"IOS",`+test.states+`},"relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}}}`))
			if test.flag == "" {
				reg.Register(asctest.GET(localizationPath, "cursor=older"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-old"}]}`))
			}
			args := []string{"apps", "info", "view", "--app", "100000001", "--next", "https://api.appstoreconnect.apple.com" + localizationPath + "?cursor=older"}
			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), append(args, test.args...)...)
			count := len(reg.Requests())
			if test.flag == "" {
				if err != nil || count != 2 || !strings.Contains(stdout, `"id":"loc-old"`) {
					t.Fatalf("stdout=%q stderr=%q err=%v requests=%d, want filtered page", stdout, stderr, err, count)
				}
			} else if err == nil || stdout != "" || count != 1 || !strings.Contains(err.Error()+stderr, "does not match "+test.flag) {
				t.Fatalf("stdout=%q stderr=%q err=%v requests=%d, want filter refusal", stdout, stderr, err, count)
			}
		})
	}
}

func TestAppsInfoEditVersionSelectorsHonorPlatformAndStateFilters(t *testing.T) {
	const version = `{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.0","appStoreState":"PREPARE_FOR_SUBMISSION","appVersionState":"PREPARE_FOR_SUBMISSION"},"relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}}`
	for _, test := range []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"app and version ID on another platform", []string{"--app", "100000001", "--version-id", "version-1", "--platform", "MAC_OS"}, `is on platform "IOS", not MAC_OS`},
		{"version ID alone in another state", []string{"--version-id", "version-1", "--state", "READY_FOR_SALE"}, "is PREPARE_FOR_SUBMISSION, not READY_FOR_SALE"},
		{"version number in another state", []string{"--app", "100000001", "--version", "1.0", "--platform", "IOS", "--state", "READY_FOR_SALE"}, "is PREPARE_FOR_SUBMISSION, not READY_FOR_SALE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/appStoreVersions/version-1":
					return cloudKitJSONResponse(http.StatusOK, `{"data":`+version+`}`), nil
				case "GET /v1/apps/100000001/appStoreVersions":
					return cloudKitJSONResponse(http.StatusOK, `{"data":[`+version+`]}`), nil
				}
				return nil, fmt.Errorf("unexpected request after the version was read: %s %s", req.Method, req.URL)
			}))
			_, stderr, err := runCommand(t, append([]string{"apps", "info", "edit", "--locale", "en-US", "--whats-new", "Fixes"}, test.args...))
			if err == nil || !strings.Contains(err.Error()+stderr, test.wantErr) {
				t.Fatalf("err=%v stderr=%q, want %q", err, stderr, test.wantErr)
			}
		})
	}
}

func TestAppsInfoEditRejectsTwoSpellingsOfOneLocale(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"en-US.json", "EN-us.json"} {
		writeFile(t, filepath.Join(dir, name), `{"description":"`+name+`"}`)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		args []string
		want string
		skip bool
	}{
		{"files", []string{"--from-dir", dir}, "duplicate locale", len(entries) < 2},
		{"list", []string{"--locales", "en-US,EN-us", "--description", "New"}, "--locales names EN-us more than once", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.skip {
				t.Skip("needs a case-sensitive file system")
			}
			_, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), append([]string{"apps", "info", "edit", "--app", "100000001"}, test.args...)...)
			if code != cmd.ExitUsage || !strings.Contains(stderr, test.want) {
				t.Fatalf("code=%d stderr=%q, want %q", code, stderr, test.want)
			}
		})
	}
}

func TestAppsInfoEditRejectsTwoSpellingsOfOneField(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "en-US.json"), `{"whatsNew":"Draft","whats-new":"Approved"}`)
	_, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "apps", "info", "edit", "--version-id", "version-1", "--from-dir", dir)
	if code != cmd.ExitUsage || !strings.Contains(stderr, `"whats-new" and "whatsNew" in "en-US.json" set the same field`) {
		t.Fatalf("code=%d stderr=%q, want both spellings refused before any request", code, stderr)
	}

	writeFile(t, filepath.Join(dir, "en-US.json"), `{"whatsNew":"Ready","whats-new":" Ready ","nope":"x"}`)
	_, stderr, _ = runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "apps", "info", "edit", "--version-id", "version-1", "--from-dir", dir)
	if strings.Contains(stderr, "set the same field") || !strings.Contains(stderr, "nope") {
		t.Fatalf("stderr=%q, want two spellings with one value accepted", stderr)
	}
}
