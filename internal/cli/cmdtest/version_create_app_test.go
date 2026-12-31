package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestVersionCommandsCheckTheGivenApp(t *testing.T) {
	const app = "123456789"
	const appLink = "https://api.appstoreconnect.apple.com/v1/apps/" + app
	const owned = "8000000001"
	const foreign = "8000000002"
	iaps := `{"data":[{"type":"inAppPurchases","id":"` + owned + `","attributes":{"name":"Lifetime","productId":"com.example.lifetime"}}],"links":{}}`
	groups := `{"data":[{"type":"subscriptionGroups","id":"` + owned + `"}],"links":{}}`
	created := func(kind string) asctest.Responder {
		return asctest.JSON(http.StatusCreated, `{"data":{"type":"`+kind+`","id":"version-1"}}`)
	}
	for _, test := range []struct {
		name     string
		args     []string
		register func(*asctest.Registry)
		wantErr  string
	}{
		{"iap product ID", []string{"iap", "versions", "create", "--app", app, "--iap-id", "com.example.lifetime"}, func(reg *asctest.Registry) {
			reg.Register(asctest.GET("/v1/apps/"+app+"/inAppPurchasesV2", "filter[productId]=com.example.lifetime", "limit=200"), asctest.JSON(http.StatusOK, iaps))
			reg.Register(asctest.POST("/v1/inAppPurchaseVersions").JSONBody(`{"data":{"type":"inAppPurchaseVersions","relationships":{"inAppPurchase":{"data":{"type":"inAppPurchases","id":"`+owned+`"}}}}}`), created("inAppPurchaseVersions"))
		}, ""},
		{"iap of another app", []string{"iap", "versions", "create", "--app", app, "--iap-id", foreign}, func(reg *asctest.Registry) {
			reg.Register(asctest.GET("/v1/apps/"+app+"/inAppPurchasesV2", "filter[productId]="+foreign, "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))
			reg.Register(asctest.GET("/v1/apps/"+app+"/inAppPurchasesV2", "limit=200"), asctest.JSON(http.StatusOK, iaps))
		}, "not a member of selected app"},
		{"number of two purchases", []string{"iap", "versions", "create", "--app", app, "--iap-id", owned}, func(reg *asctest.Registry) {
			second := `{"type":"inAppPurchases","id":"` + foreign + `","attributes":{"name":"Second","productId":"` + owned + `"}}`
			reg.Register(asctest.GET("/v1/apps/"+app+"/inAppPurchasesV2", "filter[productId]="+owned, "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+second+`],"links":{}}`))
			reg.Register(asctest.GET("/v1/apps/"+app+"/inAppPurchasesV2", "limit=200"), asctest.JSON(http.StatusOK, strings.Replace(iaps, `],"links"`, `,`+second+`],"links"`, 1)))
		}, "is the ID of"},
		{"iap without --app", []string{"iap", "versions", "create", "--iap-id", foreign}, func(reg *asctest.Registry) {
			reg.Register(asctest.POST("/v1/inAppPurchaseVersions"), created("inAppPurchaseVersions"))
		}, ""},
		{"group", []string{"subscriptions", "groups", "versions", "create", "--app", appLink, "--group-id", owned}, func(reg *asctest.Registry) {
			reg.Register(asctest.GET("/v1/apps/"+app+"/subscriptionGroups", "limit=200"), asctest.JSON(http.StatusOK, groups))
			reg.Register(asctest.POST("/v1/subscriptionGroupVersions"), created("subscriptionGroupVersions"))
		}, ""},
		{"group of another app", []string{"subscriptions", "groups", "versions", "create", "--app", app, "--group-id", foreign}, func(reg *asctest.Registry) {
			reg.Register(asctest.GET("/v1/apps/"+app+"/subscriptionGroups", "limit=200"), asctest.JSON(http.StatusOK, groups))
		}, "does not belong to app"},
		{"group list of another app", []string{"subscriptions", "groups", "versions", "list", "--app", appLink, "--group-id", foreign}, func(reg *asctest.Registry) {
			reg.Register(asctest.GET("/v1/apps/"+app+"/subscriptionGroups", "limit=200"), asctest.JSON(http.StatusOK, groups))
		}, "does not belong to app"},
	} {
		t.Run(test.name, func(t *testing.T) {
			// An app that only comes from the environment is not checked.
			t.Setenv("ASC_APP_ID", "999999999")
			reg := asctest.NewRegistry(t)
			test.register(reg)
			_, stderr, err := runRootWithDeps(t, stubClient(t, reg), test.args...)
			if test.wantErr == "" && err != nil {
				t.Fatalf("run error: %v, stderr %q", err, stderr)
			}
			if test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("error = %v, want %q", err, test.wantErr)
			}
		})
	}
}
