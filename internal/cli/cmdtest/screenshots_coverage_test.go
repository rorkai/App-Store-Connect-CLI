package cmdtest

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// coverageSets builds an appScreenshotSets response whose sets include n
// screenshots each, keyed by display type.
func coverageSets(counts map[string]int) string {
	var sets, included []string
	for _, displayType := range slices.Sorted(maps.Keys(counts)) {
		var linkage []string
		for i := range counts[displayType] {
			id := displayType + "-" + string(rune('a'+i))
			linkage = append(linkage, `{"type":"appScreenshots","id":"`+id+`"}`)
			included = append(included, `{"type":"appScreenshots","id":"`+id+`","attributes":{"fileName":"`+id+`.png"}}`)
		}
		sets = append(sets, `{"type":"appScreenshotSets","id":"set-`+displayType+`","attributes":{"screenshotDisplayType":"`+displayType+`"},"relationships":{"appScreenshots":{"data":[`+strings.Join(linkage, ",")+`]}}}`)
	}
	return `{"data":[` + strings.Join(sets, ",") + `],"included":[` + strings.Join(included, ",") + `],"links":{}}`
}

func runScreenshotsCoverage(t *testing.T, setsByLocale map[string]map[string]int, args ...string) (asc.ScreenshotCoverageResult, error) {
	t.Helper()
	return runScreenshotsCoverageArgs(t, setsByLocale, append([]string{"--app", "123456789", "--version", "1.0"}, args...))
}

func runScreenshotsCoverageArgs(t *testing.T, setsByLocale map[string]map[string]int, args []string) (asc.ScreenshotCoverageResult, error) {
	t.Helper()
	result, _, err := runScreenshotsCoverageAt(t, time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC), setsByLocale, args)
	return result, err
}

func runScreenshotsCoverageAt(t *testing.T, now time.Time, setsByLocale map[string]map[string]int, args []string) (asc.ScreenshotCoverageResult, string, error) {
	t.Helper()
	setupAuth(t)
	t.Setenv("ASC_APP_ID", "")

	locales := slices.Sorted(maps.Keys(setsByLocale))
	client := newAppEventsTestClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := ""
		switch path := req.URL.Path; {
		case path == "/v1/apps/123456789/appStoreVersions":
			body = `{"data":[{"type":"appStoreVersions","id":"ver-1","attributes":{"versionString":"1.0","platform":"IOS"}}],"links":{}}`
		case path == "/v1/appStoreVersions/ver-1":
			body = `{"data":{"type":"appStoreVersions","id":"ver-1","attributes":{"versionString":"1.0","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}}}`
		case path == "/v1/apps/123456789":
			body = `{"data":{"type":"apps","id":"123456789","attributes":{"bundleId":"` + validateIPABundleID + `","primaryLocale":"en-US"}}}`
		case path == "/v1/appStoreVersions/ver-1/appStoreVersionLocalizations":
			var items []string
			for _, locale := range locales {
				items = append(items, `{"type":"appStoreVersionLocalizations","id":"loc-`+locale+`","attributes":{"locale":"`+locale+`"}}`)
			}
			body = `{"data":[` + strings.Join(items, ",") + `],"links":{}}`
		case strings.HasPrefix(path, "/v1/appStoreVersionLocalizations/loc-") && strings.HasSuffix(path, "/appScreenshotSets"):
			locale := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/appStoreVersionLocalizations/loc-"), "/appScreenshotSets")
			body = coverageSets(setsByLocale[locale])
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{"errors":[]}`)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
	}))

	d, stdoutBuffer, stderr := newTestDeps(t, func() (*asc.Client, error) { return client, nil })
	d.Now = func() time.Time { return now }
	args = append([]string{"screenshots", "coverage", "--output", "json"}, args...)
	root := rootcmd.RootCommandForArgs("1.2.3", d, args)
	if err := root.Parse(args); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	err := root.Run(context.Background())
	stdout := stdoutBuffer.String()
	var result asc.ScreenshotCoverageResult
	if strings.TrimSpace(stdout) != "" {
		if jsonErr := json.Unmarshal([]byte(stdout), &result); jsonErr != nil {
			t.Fatalf("parse JSON output %q: %v", stdout, jsonErr)
		}
	}
	return result, stderr.String(), err
}

func TestScreenshotsCoverageIPhoneDuo(t *testing.T) {
	before := time.Date(2027, time.March, 31, 23, 0, 0, 0, time.UTC)
	from := time.Date(2027, time.April, 1, 0, 0, 0, 0, time.UTC)
	iphone := map[string]map[string]int{"en-US": {"APP_IPHONE_65": 2}}

	tests := []struct {
		name        string
		sdk         string
		families    []int
		sets        map[string]map[string]int
		now         time.Time
		wantMissing []string
		wantNote    string
	}{
		{name: "noted before April 2027", sdk: "iphoneos27.1", families: []int{1}, sets: iphone, now: before, wantNote: "Starting April 2027"},
		{name: "required from April 2027", sdk: "iphoneos27.1", families: []int{1}, sets: iphone, now: from, wantMissing: []string{"APP_IPHONE_DUO"}},
		{name: "unreadable SDK cannot be told", families: []int{1}, sets: iphone, now: from, wantNote: "could not be determined"},
		{name: "earlier SDK needs none", sdk: "iphoneos26.4", families: []int{1}, sets: iphone, now: from},
		{name: "iPad-only app needs none", sdk: "iphoneos27.1", families: []int{2}, sets: map[string]map[string]int{"en-US": {"APP_IPAD_PRO_3GEN_129": 1}}, now: from},
		{name: "existing set passes", sdk: "iphoneos27.1", families: []int{1}, sets: map[string]map[string]int{"en-US": {"APP_IPHONE_65": 2, "APP_IPHONE_DUO": 1}}, now: from},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			info := validateIPAInfo(test.families)
			if test.sdk != "" {
				info["DTSDKName"] = test.sdk
			}
			result, stderr, err := runScreenshotsCoverageAt(t, test.now, test.sets, []string{"--app", "123456789", "--version", "1.0", "--ipa", writeValidateIPA(t, info), "--strict"})
			if (err != nil) != (len(test.wantMissing) > 0) {
				t.Fatalf("--strict error = %v, want missing %v", err, test.wantMissing)
			}
			if !slices.Equal(result.Missing, test.wantMissing) {
				t.Fatalf("missing = %v, want %v", result.Missing, test.wantMissing)
			}
			if test.wantNote == "" && strings.Contains(stderr, "iPhone Duo") || !strings.Contains(stderr, test.wantNote) {
				t.Fatalf("stderr = %q, want note %q", stderr, test.wantNote)
			}
		})
	}
}

func TestScreenshotsCoverageRequirementsFromIPA(t *testing.T) {
	tests := []struct {
		name         string
		families     []int
		sets         map[string]map[string]int
		wantMissing  []string
		wantByLocale map[string][]string
	}{
		{
			name:         "iPhone-only build needs no iPad set",
			families:     []int{1},
			sets:         map[string]map[string]int{"en-US": {"APP_IPHONE_67": 3}},
			wantMissing:  []string{},
			wantByLocale: map[string][]string{"en-US": {}},
		},
		{
			name:         "universal build with iPhone and iPad sets",
			families:     []int{1, 2},
			sets:         map[string]map[string]int{"en-US": {"APP_IPHONE_65": 2, "APP_IPAD_PRO_3GEN_129": 1}},
			wantMissing:  []string{},
			wantByLocale: map[string][]string{"en-US": {}},
		},
		{
			name:         "universal build missing the iPad set in a secondary locale",
			families:     []int{1, 2},
			sets:         map[string]map[string]int{"en-US": {"APP_IPHONE_65": 2, "APP_IPAD_PRO_3GEN_129": 1}, "fr-FR": {"APP_IPHONE_65": 2}},
			wantMissing:  []string{},
			wantByLocale: map[string][]string{"en-US": {}, "fr-FR": {"APP_IPAD_PRO_3GEN_129"}},
		},
		{
			name:         "universal build missing the iPad set in the primary locale",
			families:     []int{1, 2},
			sets:         map[string]map[string]int{"en-US": {"APP_IPHONE_65": 2, "APP_IPAD_PRO_3GEN_129": 0}, "de-DE": {"APP_IPHONE_65": 2, "APP_IPAD_PRO_3GEN_129": 1}},
			wantMissing:  []string{"APP_IPAD_PRO_3GEN_129"},
			wantByLocale: map[string][]string{"de-DE": {}, "en-US": {"APP_IPAD_PRO_3GEN_129"}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ipa := writeValidateIPA(t, validateIPAInfo(test.families))

			result, err := runScreenshotsCoverage(t, test.sets, "--ipa", ipa)
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if result.DeviceFamilySource != "ipa" || !slices.Equal(result.Missing, test.wantMissing) || result.Complete != (len(test.wantMissing) == 0) {
				t.Fatalf("result = %+v, want missing %v from ipa", result, test.wantMissing)
			}
			if len(result.Localizations) != len(test.wantByLocale) {
				t.Fatalf("localizations = %+v, want %v", result.Localizations, test.wantByLocale)
			}
			for _, localization := range result.Localizations {
				if want := test.wantByLocale[localization.Locale]; !slices.Equal(localization.Missing, want) {
					t.Fatalf("%s missing = %v, want %v", localization.Locale, localization.Missing, want)
				}
			}
		})
	}
}

func TestScreenshotsCoverageStrictExitsWhenPrimaryLocaleMissesRequiredSet(t *testing.T) {
	ipa := writeValidateIPA(t, validateIPAInfo([]int{1, 2}))
	sets := map[string]map[string]int{"en-US": {"APP_IPHONE_65": 2}}

	result, err := runScreenshotsCoverage(t, sets, "--ipa", ipa, "--strict")
	if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitError {
		t.Fatalf("exit code = %d, want %d; err=%v", got, rootcmd.ExitError, err)
	}
	if !slices.Equal(result.Missing, []string{"APP_IPAD_PRO_3GEN_129"}) {
		t.Fatalf("missing = %v, want APP_IPAD_PRO_3GEN_129", result.Missing)
	}

	if _, err := runScreenshotsCoverage(t, sets, "--ipa", ipa); err != nil {
		t.Fatalf("without --strict, run error = %v, want nil", err)
	}
}

func TestScreenshotsCoverageReadsTheAppFromAVersionID(t *testing.T) {
	result, err := runScreenshotsCoverageArgs(t, map[string]map[string]int{"en-US": {"APP_IPHONE_67": 3}}, []string{"--version", "ver-1"})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if result.AppID != "123456789" || result.VersionID != "ver-1" || result.PrimaryLocale != "en-US" || !result.Complete {
		t.Fatalf("result = %+v, want app 123456789 read from version ver-1", result)
	}
}

func TestScreenshotsCoverageIPAErrorDiagnostics(t *testing.T) {
	badIPA := filepath.Join(t.TempDir(), "bad.ipa")
	if err := os.WriteFile(badIPA, []byte("not-a-zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	wrongVersionInfo := validateIPAInfo([]int{1})
	wrongVersionInfo["CFBundleShortVersionString"] = "9.9"
	wrongVersionIPA := writeValidateIPA(t, wrongVersionInfo)

	tests := []struct {
		name     string
		ipa      string
		wantCode shared.DiagnosticCode
	}{
		{name: "missing ipa", ipa: filepath.Join(t.TempDir(), "missing.ipa"), wantCode: shared.DiagnosticFileNotFound},
		{name: "invalid ipa", ipa: badIPA, wantCode: shared.DiagnosticFileInvalidFormat},
		{name: "version mismatch", ipa: wrongVersionIPA, wantCode: shared.DiagnosticInvalidInput},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runScreenshotsCoverage(t, map[string]map[string]int{"en-US": {"APP_IPHONE_67": 1}}, "--ipa", tc.ipa)
			if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitError {
				t.Fatalf("exit code = %d, want %d; err=%v", got, rootcmd.ExitError, err)
			}
			if !shared.IsValidationError(err) {
				t.Fatalf("expected validation error, got %v", err)
			}
			diag, ok := shared.DiagnosticFromError(err)
			if !ok || diag.Code != tc.wantCode || diag.Parameter != "--ipa" {
				t.Fatalf("diagnostic = %+v (ok=%v), want code %q parameter --ipa", diag, ok, tc.wantCode)
			}
		})
	}
}
