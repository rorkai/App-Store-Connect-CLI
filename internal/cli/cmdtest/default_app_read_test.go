package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// Catches a read of an explicitly named resource that the default app refuses,
// redirects to another app, or filters, and an explicit --app that is not checked.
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
	for _, test := range []struct {
		name string
		args []string
		// read answers the command with default app 100000001.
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
			name: "crash reports of two builds",
			args: []string{"testflight", "crashes", "list", "--build-id", "build-1,build-2"},
			read: []stub{{
				asctest.GET("/v1/builds/build-1/relationships/app"),
				`{"data":{"type":"apps","id":"` + ownerApp + `"}}`,
			}, {
				asctest.GET("/v1/builds/build-2/relationships/app"),
				`{"data":{"type":"apps","id":"` + ownerApp + `"}}`,
			}, {
				asctest.GET("/v1/apps/"+ownerApp+"/betaFeedbackCrashSubmissions", "filter[build]=build-1,build-2"),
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
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "100000001")
			run := func(stubs []stub, args ...string) (string, string, error) {
				reg := asctest.NewRegistry(t)
				for _, stub := range stubs {
					reg.Register(stub.matcher, asctest.JSON(http.StatusOK, stub.body))
				}
				return runRootWithDeps(t, stubClient(t, reg), append([]string{}, args...)...)
			}
			stdout, stderr, err := run(test.read, append(test.args, "--output", "json")...)
			if err != nil || !strings.Contains(stdout, test.want) {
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
