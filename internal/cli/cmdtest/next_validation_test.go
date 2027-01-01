package cmdtest

import (
	"context"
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

type invalidNextURLCase struct {
	args        []string // command args without --next
	wantErr     string   // diagnostic prefix, e.g. "builds icons list: --next"
	wantWarning string   // stderr line printed before the diagnostic
	deps        bool     // the command is built on shared.Deps: stub its client and read its deps streams
}

// runInvalidNextURLCases runs each command with an http:// and a malformed
// --next URL and requires the command's own diagnostic.
func runInvalidNextURLCases(t *testing.T, cases []invalidNextURLCase) {
	t.Helper()

	nextCases := []struct {
		name    string
		next    string
		wantErr string
	}{
		{
			name:    "invalid scheme",
			next:    "http://api.appstoreconnect.apple.com/v1/apps?cursor=AQ",
			wantErr: " must be an App Store Connect URL",
		},
		{
			name:    "malformed URL",
			next:    "https://api.appstoreconnect.apple.com/%zz",
			wantErr: " must be a valid URL:",
		},
	}

	for _, tc := range cases {
		for _, nc := range nextCases {
			t.Run(strings.Join(tc.args, " ")+"/"+nc.name, func(t *testing.T) {
				args := append(append([]string{}, tc.args...), "--next", nc.next)
				assertInvalidNextURLRun(t, args, tc.wantErr+nc.wantErr, tc.wantWarning, tc.deps)
			})
		}
	}
}

func assertInvalidNextURLRun(t *testing.T, args []string, wantErr, wantWarning string, deps bool) {
	t.Helper()

	var stdout, stderr string
	var runErr error
	if deps {
		stdout, stderr, runErr = runRootWithDeps(t, stubClient(t, asctest.NewRegistry(t)), args...)
	} else {
		asctest.NewRegistry(t).Install()
		stdout, stderr, runErr = runCommand(t, args)
	}

	if runErr == nil || !strings.Contains(runErr.Error(), wantErr) {
		t.Fatalf("expected error %q, got %v", wantErr, runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if got := rootcmd.ExitCodeFromError(runErr); got != rootcmd.ExitUsage {
		t.Fatalf("exit code = %d, want %d", got, rootcmd.ExitUsage)
	}
	if wantWarning != "" {
		warning, rest, _ := strings.Cut(stderr, "\n")
		if warning != wantWarning {
			t.Fatalf("stderr first line = %q, want %q", warning, wantWarning)
		}
		stderr = rest
	}
	assertUsageDiagnosticFirstLine(t, stderr, wantErr)
}

type paginateFromNextCase struct {
	args       []string // command args without --paginate/--next
	firstURL   string   // must contain cursor=AQ; page two is served at cursor=BQ
	dataType   string
	wantStderr string
	env        map[string]string
	singlePage bool // run without --paginate and expect only the first page
	deps       bool // the command is built on shared.Deps: stub its client and read its deps streams
}

// runPaginateFromNextCases runs each command with --paginate --next firstURL
// against a two-page stub and requires both pages in stdout, so a command
// that still demands its parent selector alongside --next fails.
func runPaginateFromNextCases(t *testing.T, cases []paginateFromNextCase) {
	t.Helper()

	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			for key, value := range tc.env {
				t.Setenv(key, value)
			}

			secondURL := strings.Replace(tc.firstURL, "cursor=AQ", "cursor=BQ", 1)
			if secondURL == tc.firstURL {
				t.Fatalf("firstURL %q has no cursor=AQ", tc.firstURL)
			}
			pages := []struct{ url, body string }{
				{tc.firstURL, `{"data":[{"type":"` + tc.dataType + `","id":"page-1"}],"links":{"next":"` + secondURL + `"}}`},
				{secondURL, `{"data":[{"type":"` + tc.dataType + `","id":"page-2"}],"links":{"next":""}}`},
			}
			args := append(append([]string{}, tc.args...), "--paginate", "--next", tc.firstURL)
			if tc.singlePage {
				pages = pages[:1]
				pages[0].body = `{"data":[{"type":"` + tc.dataType + `","id":"page-1"}],"links":{"next":""}}`
				args = append(append([]string{}, tc.args...), "--next", tc.firstURL)
			}

			reg := asctest.NewRegistry(t)
			for _, page := range pages {
				pageURL, err := url.Parse(page.url)
				if err != nil {
					t.Fatalf("parse page URL %q: %v", page.url, err)
				}
				reg.Register(asctest.GET(pageURL.EscapedPath(), pageURL.RawQuery), asctest.JSON(http.StatusOK, page.body))
			}

			var stdout, stderr string
			var runErr error
			if tc.deps {
				stdout, stderr, runErr = runRootWithDeps(t, stubClient(t, reg), args...)
			} else {
				reg.Install()
				stdout, stderr, runErr = runCommand(t, args)
			}
			if runErr != nil {
				t.Fatalf("run error: %v", runErr)
			}

			if stderr != tc.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, tc.wantStderr)
			}
			for _, id := range []string{"page-1", "page-2"}[:len(pages)] {
				if needle := `"id":"` + id + `"`; !strings.Contains(stdout, needle) {
					t.Fatalf("expected output to contain %q, got %q", needle, stdout)
				}
			}
		})
	}
}

func TestCoreListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"certificates", "list"}, wantErr: "certificates list: --next", deps: true},
		{args: []string{"nominations", "list", "--status", "DRAFT"}, wantErr: "nominations list: --next", deps: true},
		{args: []string{"accessibility", "list"}, wantErr: "accessibility list: --next", deps: true},
		{args: []string{"actors", "list"}, wantErr: "actors list: --next", deps: true},
		{args: []string{"android-ios-mapping", "list", "--app", "app-1"}, wantErr: "android-ios-mapping list: --next", deps: true},
		{args: []string{"testflight", "feedback", "list"}, wantErr: "testflight feedback list: --next", deps: true},
		{args: []string{"testflight", "crashes", "list"}, wantErr: "testflight crashes list: --next", deps: true},
		{args: []string{"agreements", "territories", "list"}, wantErr: "agreements territories list: --next", deps: true},
	})
}

func TestCoreListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"certificates", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/certificates?cursor=AQ&limit=200",
			dataType: "certificates",
		},
		{
			args:     []string{"agreements", "territories", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/endUserLicenseAgreements/eula-1/territories?cursor=AQ&limit=200",
			dataType: "territories",
			deps:     true,
		},
		{
			args:     []string{"nominations", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/nominations?cursor=AQ&limit=200",
			dataType: "nominations",
		},
		{
			args:     []string{"accessibility", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/accessibilityDeclarations?cursor=AQ&limit=200",
			dataType: "accessibilityDeclarations",
			deps:     true,
		},
		{
			args:     []string{"actors", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/actors?cursor=AQ&limit=200",
			dataType: "actors",
			deps:     true,
		},
		{
			args:     []string{"android-ios-mapping", "list", "--app", "app-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/androidToIosAppMappingDetails?cursor=AQ&limit=200",
			dataType: "androidToIosAppMappingDetails",
			deps:     true,
		},
		{
			args:     []string{"testflight", "feedback", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/betaFeedbackScreenshotSubmissions?cursor=AQ&limit=200",
			dataType: "betaFeedbackScreenshotSubmissions",
		},
		{
			args:     []string{"testflight", "crashes", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/betaFeedbackCrashSubmissions?cursor=AQ&limit=200",
			dataType: "betaFeedbackCrashSubmissions",
		},
	})
}

func TestListsRejectNextURLWithEmptyParentID(t *testing.T) {
	tests := []struct {
		args    []string
		next    string
		wantErr string
		deps    bool // the command is built on shared.Deps: stub its client and read its deps streams
	}{
		{
			args:    []string{"agreements", "territories", "list"},
			next:    "https://api.appstoreconnect.apple.com/v1/endUserLicenseAgreements//territories?cursor=AQ",
			wantErr: "agreements territories list: invalid --next URL",
		},
		{
			args:    []string{"bundle-ids", "profiles", "list"},
			next:    "https://api.appstoreconnect.apple.com/v1/bundleIds//profiles?cursor=AQ",
			wantErr: "bundle-ids profiles list: invalid --next URL",
			deps:    true,
		},
		{
			args:    []string{"users", "visible-apps", "list"},
			next:    "https://api.appstoreconnect.apple.com/v1/users//visibleApps?cursor=AQ",
			wantErr: "users visible-apps list: invalid --next URL",
			deps:    true,
		},
		{
			args:    []string{"webhooks", "deliveries", "links"},
			next:    "https://api.appstoreconnect.apple.com/v1/webhooks//relationships/deliveries?cursor=AQ",
			wantErr: "webhooks deliveries links: invalid --next URL",
			deps:    true,
		},
	}

	for _, test := range tests {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			args := append(append([]string{}, test.args...), "--next", test.next)
			assertInvalidNextURLRun(t, args, test.wantErr, "", test.deps)
		})
	}
}

func TestIDsListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"merchant-ids", "certificates", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/merchantIds/merchant-1/certificates?cursor=AQ&limit=200",
			dataType: "certificates",
		},
		{
			args:     []string{"merchant-ids", "certificates", "view"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/merchantIds/merchant-1/relationships/certificates?cursor=AQ&limit=200",
			dataType: "certificates",
		},
		{
			args:     []string{"pass-type-ids", "certificates", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/passTypeIds/pass-1/certificates?cursor=AQ&limit=200",
			dataType: "certificates",
		},
		{
			args:     []string{"pass-type-ids", "certificates", "view"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/passTypeIds/pass-1/relationships/certificates?cursor=AQ&limit=200",
			dataType: "certificates",
		},
		{
			args:     []string{"pass-type-ids", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/passTypeIds?cursor=AQ&limit=200",
			dataType: "passTypeIds",
			deps:     true,
		},
		{
			args:     []string{"merchant-ids", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/merchantIds?cursor=AQ&limit=200",
			dataType: "merchantIds",
		},
	})
}

func TestPassTypeIDCertificatesListRejectsInvalidNextURL(t *testing.T) {
	tests := []struct {
		name    string
		next    string
		wantErr string
	}{
		{
			name:    "invalid scheme",
			next:    "http://api.appstoreconnect.apple.com/v1/passTypeIds/pass-1/certificates?cursor=AQ",
			wantErr: "pass-type-ids certificates list: --next must be an App Store Connect URL",
		},
		{
			name:    "malformed URL",
			next:    "https://api.appstoreconnect.apple.com/%zz",
			wantErr: "pass-type-ids certificates list: --next must be a valid URL:",
		},
		{
			name:    "wrong endpoint",
			next:    "https://api.appstoreconnect.apple.com/v1/users?cursor=AQ",
			wantErr: "--next must target the pass type ID certificates endpoint",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, code := runWithDeps(t, nil, "pass-type-ids", "certificates", "list", "--next", test.next)
			if code != rootcmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d", code, rootcmd.ExitUsage)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected stderr %q, got %q", test.wantErr, stderr)
			}
		})
	}
}

func TestPassTypeIDCertificatesRejectsConflictingPassTypeIDAndNext(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{
			name: "list",
			args: []string{"pass-type-ids", "certificates", "list", "--pass-type-id", "pass-2", "--next", "https://api.appstoreconnect.apple.com/v1/passTypeIds/pass-1/certificates?cursor=AQ"},
		},
		{
			name: "view",
			args: []string{"pass-type-ids", "certificates", "view", "--pass-type-id", "pass-2", "--next", "https://api.appstoreconnect.apple.com/v1/passTypeIds/pass-1/relationships/certificates?cursor=AQ"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, code := runWithDeps(t, nil, test.args...)
			if code != rootcmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d", code, rootcmd.ExitUsage)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, `--next is a page of "pass-1", not of --pass-type-id "pass-2"`) {
				t.Fatalf("unexpected stderr: %q", stderr)
			}
		})
	}
}

func TestPassTypeIDCertificatesGetRejectsInvalidNextURL(t *testing.T) {
	tests := []struct {
		name    string
		next    string
		wantErr string
	}{
		{
			name:    "invalid scheme",
			next:    "http://api.appstoreconnect.apple.com/v1/passTypeIds/pass-1/relationships/certificates?cursor=AQ",
			wantErr: "pass-type-ids certificates view: --next must be an App Store Connect URL",
		},
		{
			name:    "malformed URL",
			next:    "https://api.appstoreconnect.apple.com/%zz",
			wantErr: "pass-type-ids certificates view: --next must be a valid URL:",
		},
		{
			name:    "wrong endpoint",
			next:    "https://api.appstoreconnect.apple.com/v1/users?cursor=AQ",
			wantErr: "--next must target the pass type ID certificates endpoint",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, code := runWithDeps(t, nil, "pass-type-ids", "certificates", "view", "--next", test.next)
			if code != rootcmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d", code, rootcmd.ExitUsage)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected stderr %q, got %q", test.wantErr, stderr)
			}
		})
	}
}

func TestDevicesUsersVersionsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"devices", "list"}, wantErr: "devices list: --next", deps: true},
	})
}

func TestDevicesUsersVersionsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"devices", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/devices?cursor=AQ&limit=200",
			dataType: "devices",
			deps:     true,
		},
		{
			args:     []string{"users", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/users?cursor=AQ&limit=200",
			dataType: "users",
			deps:     true,
		},
		{
			args:     []string{"versions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/appStoreVersions?cursor=AQ&limit=200",
			dataType: "appStoreVersions",
			deps:     true,
		},
	})
}

func TestUsersVersionsListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"users", "visible-apps", "list"}, wantErr: "users visible-apps list: --next", deps: true},
		{args: []string{"versions", "links", "--type", "appStoreVersionExperiments"}, wantErr: "versions links: --next", deps: true},
	})
}

func TestUsersVersionsListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"users", "invites", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/userInvitations?cursor=AQ&limit=200",
			dataType: "userInvitations",
			deps:     true,
		},
		{
			args:     []string{"users", "visible-apps", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/users/user-1/visibleApps?cursor=AQ&limit=200",
			dataType: "apps",
			deps:     true,
		},
		{
			args:     []string{"users", "visible-apps", "view"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/users/user-1/relationships/visibleApps?cursor=AQ&limit=200",
			dataType: "apps",
			deps:     true,
		},
		{
			args:     []string{"users", "invites", "visible-apps", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/userInvitations/invite-1/visibleApps?cursor=AQ&limit=200",
			dataType: "apps",
			deps:     true,
		},
		{
			args:     []string{"versions", "links", "--type", "appStoreVersionExperiments"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersions/ver-1/relationships/appStoreVersionExperiments?cursor=AQ&limit=200",
			dataType: "appStoreVersionExperiments",
			deps:     true,
		},
		{
			args:     []string{"versions", "experiments-v2", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersions/ver-1/appStoreVersionExperimentsV2?cursor=AQ&limit=200",
			dataType: "appStoreVersionExperimentsV2",
			deps:     true,
		},
		{
			args:     []string{"versions", "customer-reviews", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersions/ver-1/customerReviews?cursor=AQ&limit=200",
			dataType: "customerReviews",
			deps:     true,
		},
	})
}

const marketplaceWebhooksDeprecationWarning = "Warning: marketplace webhooks endpoints are deprecated in App Store Connect API."

func TestAppInfoGetRejectsInvalidNextURLPhase63(t *testing.T) {
	tests := []struct {
		name    string
		next    string
		wantErr string
	}{
		{
			name:    "invalid scheme",
			next:    "http://api.appstoreconnect.apple.com/v1/appInfos?cursor=AQ",
			wantErr: "--next must be an App Store Connect URL",
		},
		{
			name:    "malformed URL",
			next:    "https://api.appstoreconnect.apple.com/%zz",
			wantErr: "--next must be a valid URL:",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse([]string{"apps", "info", "view", "--next", test.next}); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				err := root.Run(context.Background())
				if !errors.Is(err, flag.ErrHelp) {
					t.Fatalf("expected ErrHelp, got %v", err)
				}
			})
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected stderr to contain %q, got %q", test.wantErr, stderr)
			}
		})
	}
}

func TestRemainingListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"builds", "list"}, wantErr: "builds list: --next", deps: true},
		{args: []string{"marketplace", "webhooks", "list"}, wantErr: "marketplace webhooks list: --next", wantWarning: marketplaceWebhooksDeprecationWarning, deps: true},
		{args: []string{"pricing", "price-points"}, wantErr: "pricing price-points: --next", deps: true},
		{args: []string{"review", "items-list"}, wantErr: "review items-list: --next", deps: true},
		{args: []string{"review", "submissions-items-ids"}, wantErr: "review submissions-items-ids: --next", deps: true},
		{args: []string{"review", "submissions-list"}, wantErr: "review submissions-list: --next", deps: true},
		{args: []string{"review", "submissions", "list"}, wantErr: "review submissions list: --next", deps: true},
		{args: []string{"users", "invites", "visible-apps", "list"}, wantErr: "users invites visible-apps list: --next", deps: true},
		{args: []string{"users", "visible-apps", "view"}, wantErr: "users visible-apps view: --next", deps: true},
		{args: []string{"subscriptions", "offers", "win-back", "list"}, wantErr: "subscriptions offers win-back list: --next", deps: true},
		{args: []string{"subscriptions", "offers", "win-back", "prices"}, wantErr: "subscriptions offers win-back prices: --next", deps: true},
		{args: []string{"subscriptions", "offers", "win-back", "prices-links"}, wantErr: "subscriptions offers win-back prices-links: --next", deps: true},
		{args: []string{"subscriptions", "offers", "win-back", "links"}, wantErr: "subscriptions offers win-back links: --next", deps: true},
	})
}

func TestRemainingListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"builds", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/builds?cursor=AQ&limit=200",
			dataType: "builds",
			deps:     true,
		},
		{
			args:     []string{"product-pages", "experiments", "list", "--version-id", "version-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersions/version-1/appStoreVersionExperiments?cursor=AQ&limit=200",
			dataType: "appStoreVersionExperiments",
			deps:     true,
		},
		{
			args:     []string{"product-pages", "experiments", "treatments", "list", "--experiment-id", "experiment-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersionExperiments/experiment-1/appStoreVersionExperimentTreatments?cursor=AQ&limit=200",
			dataType: "appStoreVersionExperimentTreatments",
			deps:     true,
		},
		{
			args:     []string{"product-pages", "experiments", "treatments", "localizations", "list", "--treatment-id", "treatment-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersionExperimentTreatments/treatment-1/appStoreVersionExperimentTreatmentLocalizations?cursor=AQ&limit=200",
			dataType: "appStoreVersionExperimentTreatmentLocalizations",
			deps:     true,
		},
		{
			args:     []string{"product-pages", "experiments", "treatments", "localizations", "preview-sets", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersionExperimentTreatmentLocalizations/localization-1/appPreviewSets?cursor=AQ&limit=200",
			dataType: "appPreviewSets",
			deps:     true,
		},
		{
			args:     []string{"product-pages", "experiments", "treatments", "localizations", "screenshot-sets", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreVersionExperimentTreatmentLocalizations/localization-1/appScreenshotSets?cursor=AQ&limit=200",
			dataType: "appScreenshotSets",
			deps:     true,
		},
		{
			args:       []string{"marketplace", "webhooks", "list"},
			firstURL:   "https://api.appstoreconnect.apple.com/v1/marketplaceWebhooks?cursor=AQ&limit=200",
			dataType:   "marketplaceWebhooks",
			wantStderr: marketplaceWebhooksDeprecationWarning + "\n",
			deps:       true,
		},
		{
			args:     []string{"pricing", "price-points"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/appPricePoints?cursor=AQ&limit=200",
			dataType: "appPricePoints",
			deps:     true,
		},
		{
			args:     []string{"pricing", "territories", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/territories?cursor=AQ&limit=200",
			dataType: "territories",
			deps:     true,
		},
		{
			args:     []string{"review", "attachments-list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/appStoreReviewDetails/review-detail-1/appStoreReviewAttachments?cursor=AQ&limit=200",
			dataType: "appStoreReviewAttachments",
		},
		{
			args:     []string{"review", "items-list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/reviewSubmissions/submission-1/items?cursor=AQ&limit=200",
			dataType: "reviewSubmissionItems",
		},
		{
			args:     []string{"review", "submissions-list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/reviewSubmissions?cursor=AQ&limit=200",
			dataType: "reviewSubmissions",
		},
		{
			args:     []string{"review", "submissions-items-ids"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/reviewSubmissions/submission-1/relationships/items?cursor=AQ&limit=200",
			dataType: "reviewSubmissionItems",
		},
		{
			args:     []string{"users", "invites", "visible-apps", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/userInvitations/invite-1/visibleApps?cursor=AQ&limit=200",
			dataType: "apps",
			deps:     true,
		},
		{
			args:     []string{"users", "visible-apps", "view"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/users/user-1/relationships/visibleApps?cursor=AQ&limit=200",
			dataType: "apps",
			deps:     true,
		},
		{
			args:     []string{"subscriptions", "offers", "win-back", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/subscriptions/sub-1/winBackOffers?cursor=AQ&limit=200",
			dataType: "winBackOffers",
			deps:     true,
		},
		{
			args:     []string{"subscriptions", "offers", "win-back", "prices"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/winBackOffers/offer-1/prices?cursor=AQ&limit=200",
			dataType: "winBackOfferPrices",
			deps:     true,
		},
		{
			args:     []string{"subscriptions", "offers", "win-back", "prices-links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/winBackOffers/offer-1/relationships/prices?cursor=AQ&limit=200",
			dataType: "winBackOfferPrices",
			deps:     true,
		},
		{
			args:     []string{"subscriptions", "offers", "win-back", "links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/subscriptions/sub-1/relationships/winBackOffers?cursor=AQ&limit=200",
			dataType: "winBackOffers",
			deps:     true,
		},
	})
}
