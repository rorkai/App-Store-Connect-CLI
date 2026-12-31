package cmdtest

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"howett.net/plist"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

const (
	validateIPAApp       = "Payload/Demo.app"
	validateIPAExtension = validateIPAApp + "/PlugIns/Widget.appex"
	validateIPAClip      = validateIPAApp + "/AppClips/Clip.app"
	validateIPAWatch     = validateIPAApp + "/Watch/Watch.app"
)

type ipaPlists map[string]map[string]any

// ipaProfileKey holds a bundle's embedded provisioning profile in ipaPlists.
const ipaProfileKey = "test:embedded.mobileprovision"

// uploadableIPA returns the Info.plists of an IPA that breaks no rule: an iPad
// app with an extension, an App Clip, and a watch app.
func uploadableIPA() ipaPlists {
	bundle := func(id string, extra map[string]any) map[string]any {
		info := map[string]any{
			"CFBundleIdentifier":         id,
			"CFBundleShortVersionString": "4.1.0",
			"CFBundleVersion":            "42",
			"DTSDKName":                  "iphoneos27.0",
			"MinimumOSVersion":           "17.0",
			"CFBundleSupportedPlatforms": []string{"iPhoneOS"},
			ipaProfileKey:                appStoreProfile(id),
		}
		maps.Copy(info, extra)
		return info
	}
	orientations := []string{
		"UIInterfaceOrientationPortrait", "UIInterfaceOrientationPortraitUpsideDown",
		"UIInterfaceOrientationLandscapeLeft", "UIInterfaceOrientationLandscapeRight",
	}
	return ipaPlists{
		validateIPAApp: bundle("com.example.demo", map[string]any{
			"UIDeviceFamily": []int{1, 2},
			// The iPad key overrides the iPhone one.
			"UISupportedInterfaceOrientations":      []string{"UIInterfaceOrientationPortrait"},
			"UISupportedInterfaceOrientations~ipad": orientations,
			"CFBundleIcons":                         map[string]any{"CFBundlePrimaryIcon": map[string]any{"CFBundleIconName": "AppIcon"}},
			"UIBackgroundModes":                     []string{"processing"},
			"BGTaskSchedulerPermittedIdentifiers":   []string{"com.example.demo.sync"},
		}),
		validateIPAExtension: bundle("com.example.demo.widget", nil),
		validateIPAClip: bundle("com.example.demo.Clip", map[string]any{
			"UIDeviceFamily": []int{1, 2}, "UISupportedInterfaceOrientations": orientations,
		}),
		validateIPAWatch: bundle("com.example.demo.watch", map[string]any{
			"DTSDKName": "watchos27.0", "CFBundleSupportedPlatforms": []string{"WatchOS"},
		}),
	}
}

func appStoreProfile(bundleID string) map[string]any {
	return map[string]any{
		"ApplicationIdentifierPrefix": []string{"TEAM123456"},
		"ExpirationDate":              time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC),
		"Entitlements":                map[string]any{"application-identifier": "TEAM123456." + bundleID, "get-task-allow": false, "beta-reports-active": true},
	}
}

func writeIPAPlists(t *testing.T, plists ipaPlists, flags uint16) string {
	t.Helper()
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	write := func(name string, value any, format int) {
		data, err := plist.Marshal(value, format)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := archive.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Flags: flags})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	for path, info := range plists {
		info = maps.Clone(info)
		if profile, ok := info[ipaProfileKey]; ok {
			delete(info, ipaProfileKey)
			write(path+"/embedded.mobileprovision", profile, plist.XMLFormat)
		}
		write(path+"/Info.plist", info, plist.BinaryFormat)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "App.ipa")
	if err := os.WriteFile(path, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func offlineIPAClient(t *testing.T) func() (*asc.Client, error) {
	return func() (*asc.Client, error) {
		t.Error("App Store Connect client requested without --app")
		return nil, errors.New("offline")
	}
}

func assertIPAReport(t *testing.T, stdout string, runErr error, want map[string]validation.Severity) {
	t.Helper()
	var report validation.IPAReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("parse JSON output %q: %v (run error %v)", stdout, err, runErr)
	}
	got := map[string]validation.Severity{}
	for _, check := range report.Checks {
		got[check.ID+" "+check.ResourceID] = check.Severity
	}
	if !maps.Equal(got, want) {
		t.Fatalf("checks = %v, want %v\n%s", got, want, stdout)
	}
	blocked := false
	for _, severity := range want {
		blocked = blocked || severity == validation.SeverityError
	}
	if _, reported := errors.AsType[ReportedError](runErr); reported != blocked || (!blocked && runErr != nil) {
		t.Fatalf("run error = %v, want blocked %v", runErr, blocked)
	}
}

func TestValidateIPACommandReportsOfflineRejections(t *testing.T) {
	// The environment's app must not turn an offline check into API requests.
	t.Setenv("ASC_APP_ID", "123")
	const app, clip = " com.example.demo", " com.example.demo.Clip"
	portrait := []string{"UIInterfaceOrientationPortrait"}
	profile := func(p ipaPlists, path string) map[string]any { return p[path][ipaProfileKey].(map[string]any) }

	tests := []struct {
		name   string
		mutate func(ipaPlists)
		want   map[string]validation.Severity
	}{
		{"nothing wrong", func(ipaPlists) {}, nil},
		{"processing without task identifiers", func(p ipaPlists) {
			delete(p[validateIPAApp], "BGTaskSchedulerPermittedIdentifiers")
		}, map[string]validation.Severity{validation.CheckIPABackgroundTasks + app: validation.SeverityError}},
		{"empty task identifiers", func(p ipaPlists) {
			p[validateIPAApp]["BGTaskSchedulerPermittedIdentifiers"] = []string{}
		}, map[string]validation.Severity{validation.CheckIPABackgroundTasks + app: validation.SeverityInfo}},
		{"no icon name", func(p ipaPlists) {
			delete(p[validateIPAApp], "CFBundleIcons")
		}, map[string]validation.Severity{validation.CheckIPAIconName + app: validation.SeverityError}},
		{"no icon name in a sticker pack", func(p ipaPlists) {
			delete(p[validateIPAApp], "CFBundleIcons")
			p[validateIPAApp]["LSApplicationLaunchProhibited"] = true
		}, map[string]validation.Severity{validation.CheckIPAIconName + app: validation.SeverityInfo}},
		{"top-level icon name", func(p ipaPlists) {
			delete(p[validateIPAApp], "CFBundleIcons")
			p[validateIPAApp]["CFBundleIconName"] = "AppIcon"
		}, nil},
		{"old SDKs", func(p ipaPlists) {
			p[validateIPAApp]["DTSDKName"] = "iphoneos18.5"
			p[validateIPAWatch]["DTSDKName"] = "watchos11.5"
		}, map[string]validation.Severity{
			validation.CheckIPASDK + app:                       validation.SeverityError,
			validation.CheckIPASDK + " com.example.demo.watch": validation.SeverityError,
		}},
		{"unknown SDK", func(p ipaPlists) {
			delete(p[validateIPAApp], "DTSDKName")
		}, map[string]validation.Severity{validation.CheckIPASDKUnverified + app: validation.SeverityInfo}},
		{"old deployment target", func(p ipaPlists) {
			p[validateIPAApp]["MinimumOSVersion"] = "12.0"
		}, map[string]validation.Severity{validation.CheckUploadRequirementMinOS + app: validation.SeverityError}},
		{"malformed numbers", func(p ipaPlists) {
			for _, info := range p {
				info["CFBundleShortVersionString"], info["CFBundleVersion"] = "4.1.0-beta", "42b"
			}
		}, map[string]validation.Severity{
			validation.CheckIPAVersionFormat + app: validation.SeverityError, validation.CheckIPABuildNumberFormat + app: validation.SeverityError,
		}},
		{"four integers", func(p ipaPlists) {
			for _, info := range p {
				info["CFBundleShortVersionString"], info["CFBundleVersion"] = "4.1.0.1", "42.1.0.1"
			}
		}, map[string]validation.Severity{
			validation.CheckIPAVersionFormat + app: validation.SeverityError, validation.CheckIPABuildNumberFormat + app: validation.SeverityWarning,
		}},
		{"nested bundles with other numbers", func(p ipaPlists) {
			p[validateIPAExtension]["CFBundleVersion"] = "41"
			p[validateIPAWatch]["CFBundleShortVersionString"] = "4.0.0"
			p[validateIPAClip]["CFBundleVersion"] = "41"
		}, map[string]validation.Severity{
			validation.CheckIPANestedVersion + " com.example.demo.widget": validation.SeverityWarning,
			validation.CheckIPANestedVersion + " com.example.demo.watch":  validation.SeverityWarning,
			validation.CheckIPANestedVersion + clip:                       validation.SeverityInfo,
		}},
		{"App Clip orientations", func(p ipaPlists) {
			p[validateIPAApp]["UIRequiresFullScreen"] = true
			p[validateIPAApp]["UISupportedInterfaceOrientations~ipad"] = portrait
			p[validateIPAClip]["UISupportedInterfaceOrientations"] = portrait
		}, map[string]validation.Severity{validation.CheckIPAOrientations + clip: validation.SeverityError}},
		{"iPad orientations override all four", func(p ipaPlists) {
			p[validateIPAApp]["UISupportedInterfaceOrientations"] = p[validateIPAClip]["UISupportedInterfaceOrientations"]
			p[validateIPAApp]["UISupportedInterfaceOrientations~ipad"] = portrait
		}, map[string]validation.Severity{validation.CheckIPAOrientations + app: validation.SeverityError}},
		{"old deployment target in a watch-only container", func(p ipaPlists) {
			p[validateIPAApp]["MinimumOSVersion"] = "12.0"
			p[validateIPAApp]["ITSWatchOnlyContainer"] = true
		}, nil},
		{"full screen as an integer", func(p ipaPlists) {
			p[validateIPAApp]["UIRequiresFullScreen"] = 1
			p[validateIPAApp]["UISupportedInterfaceOrientations~ipad"] = portrait
		}, nil},
		{"full screen only on iPhone", func(p ipaPlists) {
			p[validateIPAApp]["UIRequiresFullScreen"] = true
			p[validateIPAApp]["UIRequiresFullScreen~ipad"] = false
			p[validateIPAApp]["UISupportedInterfaceOrientations~ipad"] = portrait
		}, map[string]validation.Severity{validation.CheckIPAOrientations + app: validation.SeverityError}},
		{"unreadable device family", func(p ipaPlists) {
			p[validateIPAClip]["UIDeviceFamily"] = []any{2, "unknown"}
		}, map[string]validation.Severity{validation.CheckIPAOrientations + clip: validation.SeverityInfo}},
		{"no orientations", func(p ipaPlists) {
			delete(p[validateIPAClip], "UISupportedInterfaceOrientations")
		}, map[string]validation.Severity{validation.CheckIPAOrientations + clip: validation.SeverityInfo}},
		{"iPhone only orientations", func(p ipaPlists) {
			p[validateIPAClip]["UIDeviceFamily"] = []int{1}
			p[validateIPAClip]["UISupportedInterfaceOrientations"] = portrait
		}, nil},
		{"ad hoc profile", func(p ipaPlists) {
			profile(p, validateIPAApp)["ProvisionedDevices"] = []string{"device"}
		}, map[string]validation.Severity{validation.CheckIPAProfileType + app: validation.SeverityError}},
		{"development profile in an extension", func(p ipaPlists) {
			profile(p, validateIPAExtension)["ProvisionedDevices"] = []string{"device"}
			profile(p, validateIPAExtension)["Entitlements"].(map[string]any)["get-task-allow"] = true
		}, map[string]validation.Severity{validation.CheckIPAProfileType + " com.example.demo.widget": validation.SeverityError}},
		{"enterprise profile in an App Clip", func(p ipaPlists) {
			profile(p, validateIPAClip)["ProvisionsAllDevices"] = true
		}, map[string]validation.Severity{validation.CheckIPAProfileType + clip: validation.SeverityError}},
		{"expired profile in a watch app", func(p ipaPlists) {
			profile(p, validateIPAWatch)["ExpirationDate"] = time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
		}, map[string]validation.Severity{validation.CheckIPAProfileExpired + " com.example.demo.watch": validation.SeverityWarning}},
		{"profiles for other bundle IDs", func(p ipaPlists) {
			p[validateIPAApp][ipaProfileKey] = appStoreProfile("com.example.other")
			p[validateIPAClip][ipaProfileKey] = appStoreProfile("com.example.demo.Cl*")
		}, map[string]validation.Severity{
			validation.CheckIPAProfileBundleID + app: validation.SeverityWarning, validation.CheckIPAProfileBundleID + clip: validation.SeverityWarning,
		}},
		{"ad hoc profile for another bundle ID", func(p ipaPlists) {
			p[validateIPAApp][ipaProfileKey] = appStoreProfile("com.example.other")
			profile(p, validateIPAApp)["ProvisionedDevices"] = []string{"device"}
		}, map[string]validation.Severity{
			validation.CheckIPAProfileType + app: validation.SeverityError, validation.CheckIPAProfileBundleID + app: validation.SeverityWarning,
		}},
		{"debuggable profile without devices", func(p ipaPlists) {
			profile(p, validateIPAApp)["Entitlements"].(map[string]any)["get-task-allow"] = true
		}, map[string]validation.Severity{validation.CheckIPAProfileUnverified + app: validation.SeverityInfo}},
		{"wildcard profiles", func(p ipaPlists) {
			p[validateIPAApp][ipaProfileKey] = appStoreProfile("*")
			p[validateIPAExtension][ipaProfileKey] = appStoreProfile("com.example.demo.*")
		}, nil},
		{"no profiles", func(p ipaPlists) {
			for _, info := range p {
				delete(info, ipaProfileKey)
			}
		}, map[string]validation.Severity{validation.CheckIPAProfileMissing + app: validation.SeverityWarning}},
		{"unreadable profile", func(p ipaPlists) {
			p[validateIPAApp][ipaProfileKey] = "not a profile"
		}, map[string]validation.Severity{validation.CheckIPAProfileUnverified + app: validation.SeverityInfo}},
		{"tvOS app", func(p ipaPlists) {
			clear(p)
			p[validateIPAApp] = map[string]any{
				"CFBundleIdentifier": "com.example.demo", "CFBundleShortVersionString": "1.0", "CFBundleVersion": "1",
				"DTSDKName": "appletvos27.0", "MinimumOSVersion": "12.0", "CFBundleSupportedPlatforms": []string{"AppleTVOS"},
				ipaProfileKey: appStoreProfile("com.example.demo"),
			}
		}, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plists := uploadableIPA()
			test.mutate(plists)
			stdout, _, err := runRootWithDeps(t, offlineIPAClient(t), "validate", "ipa", "--ipa", writeIPAPlists(t, plists, 0), "--output", "json")
			assertIPAReport(t, stdout, err, test.want)
		})
	}
}

func TestValidateIPACommandRefusesUnreadableArchives(t *testing.T) {
	mac := uploadableIPA()
	mac[validateIPAApp]["CFBundleSupportedPlatforms"] = []string{"MacOSX"}
	notZip := filepath.Join(t.TempDir(), "App.ipa")
	if err := os.WriteFile(notZip, bytes.Repeat([]byte("x"), 100), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct{ path, want string }{
		"encrypted":     {writeIPAPlists(t, uploadableIPA(), 1), "IPA is encrypted"},
		"not a ZIP":     {notZip, "open IPA"},
		"no app":        {writeIPAPlists(t, ipaPlists{"Other/Demo.app": {}}, 0), "no top-level app Info.plist"},
		"two apps":      {writeIPAPlists(t, ipaPlists{"Payload/A.app": {}, "Payload/B.app": {}}, 0), "multiple top-level app"},
		"macOS app":     {writeIPAPlists(t, mac, 0), "built for macOS"},
		"no bundle ID":  {writeIPAPlists(t, ipaPlists{validateIPAApp: {"CFBundleVersion": "1"}}, 0), "no CFBundleIdentifier"},
		"missing file":  {filepath.Join(t.TempDir(), "missing.ipa"), "not found"},
		"huge metadata": {writeIPAPlists(t, ipaPlists{validateIPAApp: {"X": strings.Repeat("a", 5<<20)}}, 0), "exceeds"},
	} {
		t.Run(name, func(t *testing.T) {
			stdout, _, err := runRootWithDeps(t, offlineIPAClient(t), "validate", "ipa", "--ipa", test.path)
			if err == nil || !strings.Contains(err.Error(), test.want) || stdout != "" {
				t.Fatalf("stdout %q, error %v; want an error containing %q", stdout, err, test.want)
			}
		})
	}

	_, stderr, err := runRootWithDeps(t, offlineIPAClient(t), "validate", "ipa")
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "--ipa is required") {
		t.Fatalf("stderr %q, error %v; want a missing --ipa usage error", stderr, err)
	}
}

func TestValidateIPACommandComparesWithApp(t *testing.T) {
	preorder := `{"data":[{"type":"appStoreVersions","id":"v-1","attributes":{"platform":"IOS","versionString":"4.1.0","appStoreState":"PREORDER_READY_FOR_SALE"}}]}`
	version := func(value, state string) string {
		return `{"data":[{"type":"appStoreVersions","id":"v-1","attributes":{"platform":"IOS","versionString":"` + value + `","appVersionState":"` + state + `"}}]}`
	}
	upload := func(state string) string {
		return `{"data":[{"type":"buildUploads","id":"up-1","attributes":{"cfBundleShortVersionString":"4.1.0","cfBundleVersion":"42","platform":"IOS","state":{"state":"` + state + `"}}}]}`
	}
	const (
		train = `{"data":[{"type":"preReleaseVersions","id":"pre-1","attributes":{"version":"4.1.0","platform":"IOS"}}]}`
		app   = " 123"
	)
	build := func(state string) string {
		return `{"data":[{"type":"builds","id":"b-1","attributes":{"version":"42","processingState":"` + state + `"}}]}`
	}

	// Each response is keyed by path and, for lists the command reads twice, by
	// the state filter of the request that returns it.
	tests := []struct {
		name      string
		responses map[string]string
		want      map[string]validation.Severity
	}{
		{"free build number and higher version", map[string]string{
			"/v1/apps/123/appStoreVersions READY_FOR_DISTRIBUTION": version("4.0.9", "READY_FOR_DISTRIBUTION"),
		}, nil},
		{"other app", map[string]string{
			"/v1/apps/123": `{"data":{"type":"apps","id":"123","attributes":{"bundleId":"com.example.other"}}}`,
			"/v1/apps/123/appStoreVersions READY_FOR_DISTRIBUTION": version("9.0", "READY_FOR_DISTRIBUTION"),
		}, map[string]validation.Severity{validation.CheckIPABundleID + app: validation.SeverityError}},
		{"bundle ID in another case", map[string]string{
			"/v1/apps/123": `{"data":{"type":"apps","id":"123","attributes":{"bundleId":"com.example.Demo"}}}`,
		}, nil},
		{
			"pre-order listing",
			map[string]string{"/v1/apps/123/appStoreVersions ": preorder},
			map[string]validation.Severity{validation.CheckIPAVersionApproved + app: validation.SeverityInfo},
		},
		{
			"upload in progress",
			map[string]string{"/v1/apps/123/buildUploads PROCESSING": upload("PROCESSING")},
			map[string]validation.Severity{validation.CheckIPABuildNumberUsed + app: validation.SeverityError},
		},
		{
			"finished upload with an invalid build",
			map[string]string{"/v1/apps/123/buildUploads PROCESSING": upload("COMPLETE"), "/v1/preReleaseVersions": train, "/v1/builds": build("INVALID")},
			map[string]validation.Severity{validation.CheckIPABuildNumberUnverified + app: validation.SeverityInfo},
		},
		{
			"finished upload without a visible build",
			map[string]string{"/v1/apps/123/buildUploads PROCESSING": upload("COMPLETE")},
			map[string]validation.Severity{validation.CheckIPABuildNumberUsed + app: validation.SeverityError},
		},
		{
			"reserved upload",
			map[string]string{"/v1/apps/123/buildUploads AWAITING_UPLOAD": upload("AWAITING_UPLOAD")},
			map[string]validation.Severity{validation.CheckIPABuildNumberUnverified + app: validation.SeverityInfo},
		},
		{
			"existing build",
			map[string]string{"/v1/preReleaseVersions": train, "/v1/builds": build("VALID")},
			map[string]validation.Severity{validation.CheckIPABuildNumberUsed + app: validation.SeverityError},
		},
		{
			"invalid build",
			map[string]string{"/v1/preReleaseVersions": train, "/v1/builds": build("INVALID")},
			map[string]validation.Severity{validation.CheckIPABuildNumberUnverified + app: validation.SeverityInfo},
		},
		{
			"same version is live",
			map[string]string{"/v1/apps/123/appStoreVersions READY_FOR_DISTRIBUTION": version("4.1", "READY_FOR_DISTRIBUTION")},
			map[string]validation.Severity{validation.CheckIPAVersionNotHigher + app: validation.SeverityError},
		},
		{
			"higher version is live",
			map[string]string{"/v1/apps/123/appStoreVersions READY_FOR_DISTRIBUTION": version("10.0", "REPLACED_WITH_NEW_VERSION")},
			map[string]validation.Severity{validation.CheckIPAVersionNotHigher + app: validation.SeverityError},
		},
		{
			"same version waits for its release",
			map[string]string{"/v1/apps/123/appStoreVersions READY_FOR_DISTRIBUTION": version("4.1.0", "PENDING_DEVELOPER_RELEASE")},
			map[string]validation.Severity{validation.CheckIPAVersionApproved + app: validation.SeverityInfo},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := newValidateIPAClient(t, func(req *http.Request) (*http.Response, error) {
				query := req.URL.Query()
				if req.Method != http.MethodGet {
					t.Errorf("unexpected %s %s", req.Method, req.URL)
				}
				key := req.URL.Path
				switch key {
				case "/v1/apps/123":
					body := test.responses[key]
					if body == "" {
						body = `{"data":{"type":"apps","id":"123","attributes":{"bundleId":"com.example.demo"}}}`
					}
					return jsonResponse(http.StatusOK, body)
				case "/v1/apps/123/buildUploads":
					if query.Get("filter[cfBundleVersion]") != "42" || query.Get("filter[platform]") != "IOS" || query.Get("filter[cfBundleShortVersionString]") != "4.1.0,4.1" {
						t.Errorf("build uploads query = %v", query)
					}
					key += " " + strings.Split(query.Get("filter[state]"), ",")[0]
				case "/v1/apps/123/appStoreVersions":
					if query.Get("filter[platform]") != "IOS" {
						t.Errorf("versions query = %v", query)
					}
					key += " " + strings.Split(query.Get("filter[appVersionState]"), ",")[0]
				case "/v1/builds":
					if query.Get("filter[version]") != "42" || query.Get("filter[preReleaseVersion]") != "pre-1" {
						t.Errorf("builds query = %v", query)
					}
				case "/v1/preReleaseVersions":
				case "/v1/buildUploads/up-1":
					return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"up-1"}}`)
				default:
					t.Errorf("unexpected request %s", req.URL)
				}
				if body := test.responses[key]; body != "" {
					return jsonResponse(http.StatusOK, body)
				}
				return jsonResponse(http.StatusOK, `{"data":[]}`)
			})
			stdout, _, err := runRootWithDeps(t, func() (*asc.Client, error) { return client, nil },
				"validate", "ipa", "--ipa", writeIPAPlists(t, uploadableIPA(), 0), "--app", "123", "--output", "json")
			assertIPAReport(t, stdout, err, test.want)
		})
	}
}

func newValidateIPAClient(t *testing.T, transport roundTripFunc) *asc.Client {
	t.Helper()
	keyPath := filepath.Join(t.TempDir(), "key.p8")
	writeECDSAPEM(t, keyPath)
	client, err := asc.NewClientWithHTTPClient("KEY123", "ISS456", keyPath, &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	return client
}
