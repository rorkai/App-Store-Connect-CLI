package cmdtest

import (
	"cmp"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// Catches a read of an explicitly named resource that the default app refuses,
// redirects to another app, or filters, an explicit --app that is not checked,
// and a command that writes the files of another app next to those of the default app.
func TestDefaultAppGivesWayToExplicitResourceID(t *testing.T) {
	type stub struct {
		matcher asctest.Matcher
		body    string
	}
	const ownerApp, version = "200000002", "11111111-2222-3333-4444-555555555555"
	versionOwner := stub{
		asctest.GET("/v1/appStoreVersions/"+version, "include=app"),
		`{"data":{"type":"appStoreVersions","id":"` + version + `","attributes":{"versionString":"1.0","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"` + ownerApp + `"}}}}}`,
	}
	dir := t.TempDir()
	for _, test := range []struct {
		name string
		args []string
		// defaultApp replaces 100000001 as the default app.
		defaultApp string
		// read answers the command with the default app; empty means that the
		// command writes local files and refuses what another app owns.
		read []stub
		// refuse answers it with --app 100000001; empty skips that check.
		refuse []stub
		want   string
	}{
		{
			name: "localizations by version",
			args: []string{"localizations", "list", "--version", version},
			read: []stub{versionOwner, {
				asctest.GET("/v1/appStoreVersions/" + version + "/appStoreVersionLocalizations"),
				`{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}]}`,
			}},
			refuse: []stub{versionOwner},
			want:   "loc-1",
		},
		{
			name: "review attachments by version",
			args: []string{"review", "attachments-list", "--version-id", version},
			read: []stub{{
				asctest.GET("/v1/appStoreVersions/" + version + "/appStoreReviewDetail"),
				`{"data":{"type":"appStoreReviewDetails","id":"detail-1"}}`,
			}, {
				asctest.GET("/v1/appStoreReviewDetails/detail-1/appStoreReviewAttachments"),
				`{"data":[{"type":"appStoreReviewAttachments","id":"attachment-1"}]}`,
			}},
			refuse: []stub{versionOwner},
			want:   "attachment-1",
		},
		{
			name: "subscription",
			args: []string{"subscriptions", "offers", "introductory", "list", "--subscription-id", "300000003"},
			read: []stub{{
				asctest.GET("/v1/subscriptions/300000003/introductoryOffers"),
				`{"data":[{"type":"subscriptionIntroductoryOffers","id":"offer-1"}]}`,
			}},
			want: "offer-1",
		},
		{
			name: "in-app purchase territories",
			args: []string{"iap", "pricing", "availabilities", "available-territories", "--iap-id", "300000004"},
			read: []stub{{
				asctest.GET("/v2/inAppPurchases/300000004/inAppPurchaseAvailability"),
				`{"data":{"type":"inAppPurchaseAvailabilities","id":"availability-1"}}`,
			}, {
				asctest.GET("/v1/inAppPurchaseAvailabilities/availability-1/availableTerritories", "limit=200"),
				`{"data":[{"type":"territories","id":"NOR"}]}`,
			}},
			refuse: []stub{{
				asctest.GET("/v1/apps/100000001/inAppPurchasesV2", "filter[productId]=300000004", "limit=200"), `{"data":[]}`,
			}, {
				asctest.GET("/v1/apps/100000001/inAppPurchasesV2", "limit=200"), `{"data":[]}`,
			}},
			want: "NOR",
		},
		{
			name: "crash reports of a build",
			args: []string{"testflight", "crashes", "list", "--build-id", "build-1"},
			read: []stub{{
				asctest.GET("/v1/builds/build-1/relationships/app"),
				`{"data":{"type":"apps","id":"` + ownerApp + `"}}`,
			}, {
				asctest.GET("/v1/apps/"+ownerApp+"/betaFeedbackCrashSubmissions", "filter[build]=build-1"),
				`{"data":[{"type":"betaFeedbackCrashSubmissions","id":"crash-1"}]}`,
			}},
			want: "crash-1",
		},
		{
			name: "beta group",
			args: []string{"testflight", "groups", "list", "--id", "group-1"},
			read: []stub{{
				asctest.GET("/v1/betaGroups", "filter[id]=group-1"),
				`{"data":[{"type":"betaGroups","id":"group-1"}]}`,
			}},
			want: "group-1",
		},
		{
			name:       "review status of a default app name with a dot",
			args:       []string{"review", "status"},
			defaultApp: "Focus.app",
			read: []stub{{
				asctest.GET("/v1/apps", "filter[bundleId]=Focus.app", "limit=200"), `{"data":[]}`,
			}, {
				asctest.GET("/v1/apps", "filter[name]=Focus.app", "limit=200"),
				`{"data":[{"type":"apps","id":"100000001","attributes":{"name":"Focus.app","bundleId":"com.example.focus"}}]}`,
			}, {
				asctest.GET("/v1/apps/100000001/appStoreVersions", "limit=200"), `{"data":[]}`,
			}, {
				asctest.GET("/v1/apps/100000001/reviewSubmissions", "limit=200"), `{"data":[]}`,
			}},
			want: `"appId":"100000001"`,
		},
		{
			name:   "migrate export",
			args:   []string{"migrate", "export", "--version-id", version, "--output-dir", dir},
			refuse: []stub{versionOwner},
		},
		{
			name:   "metadata pull",
			args:   []string{"metadata", "pull", "--version", version, "--dir", dir},
			refuse: []stub{versionOwner},
		},
		{
			name:   "screenshots download",
			args:   []string{"screenshots", "download", "--version-id", version, "--output-dir", dir},
			refuse: []stub{versionOwner},
		},
		{
			name:   "localizations download by version",
			args:   []string{"localizations", "download", "--version", version, "--path", dir},
			refuse: []stub{versionOwner},
		},
		{
			name: "localizations download by app info",
			args: []string{"localizations", "download", "--app-info", "info-1", "--path", dir},
			refuse: []stub{{
				asctest.GET("/v1/appInfos/info-1", "include=app"),
				`{"data":{"type":"appInfos","id":"info-1","relationships":{"app":{"data":{"type":"apps","id":"` + ownerApp + `"}}}}}`,
			}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", cmp.Or(test.defaultApp, "100000001"))
			run := func(stubs []stub, args ...string) (string, string, error) {
				reg := asctest.NewRegistry(t)
				for _, stub := range stubs {
					reg.Register(stub.matcher, asctest.JSON(http.StatusOK, stub.body))
				}
				return runRootWithDeps(t, stubClient(t, reg), append([]string{}, args...)...)
			}
			if len(test.read) == 0 {
				want := `belongs to app "` + ownerApp + `", not "100000001"`
				if _, _, err := run(test.refuse, test.args...); err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("default app: err=%v, want %s", err, want)
				}
			} else if stdout, stderr, err := run(test.read, append(test.args, "--output", "json")...); err != nil || !strings.Contains(stdout, test.want) {
				t.Fatalf("default app: err=%v stdout=%q stderr=%q", err, stdout, stderr)
			}
			if len(test.refuse) == 0 {
				return
			}
			if stdout, _, err := run(test.refuse, append(test.args, "--app", "100000001")...); err == nil || stdout != "" {
				t.Fatalf("explicit app: err=%v stdout=%q, want a refusal", err, stdout)
			}
		})
	}
}
