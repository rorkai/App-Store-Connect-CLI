package cmdtest

import (
	"errors"
	"net/http"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestLocalizationsNotFoundRecoveryNamesThePassedFlag(t *testing.T) {
	for _, test := range []struct {
		name      string
		envApp    string
		args      []string
		missing   asctest.Matcher
		wantParam string
	}{
		{"wrong version ID", "", []string{"list", "--version", "missing-version"}, asctest.GET("/v1/appStoreVersions/missing-version/appStoreVersionLocalizations"), "--version"},
		{"version selected from app", "", []string{"list", "--app", "1234567890"}, asctest.GET("/v1/appStoreVersions/ver-1/appStoreVersionLocalizations"), ""},
		{"wrong app info ID", "", []string{"list", "--type", "app-info", "--app", "1234567890", "--app-info", "missing-info"}, asctest.GET("/v1/appInfos/missing-info", "include=app"), "--app-info"},
		{"wrong app info ID next to a default app", "1234567890", []string{"list", "--type", "app-info", "--app-info", "missing-info"}, asctest.GET("/v1/appInfos/missing-info/appInfoLocalizations"), "--app-info"},
		{"wrong app info ID with every page", "1234567890", []string{"list", "--type", "app-info", "--app-info", "missing-info", "--paginate"}, asctest.GET("/v1/appInfos/missing-info/appInfoLocalizations", "limit=200"), "--app-info"},
		{"wrong localization ID", "", []string{"view", "--id", "missing-loc"}, asctest.GET("/v1/appStoreVersionLocalizations/missing-loc"), "--id"},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_APP_ID", test.envApp)
			reg := asctest.NewRegistry(t)
			if test.wantParam == "" {
				reg.Register(asctest.GET("/v1/apps/1234567890/appStoreVersions", editableVersionStateQuery, "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"ver-1","attributes":{"platform":"IOS","versionString":"1.2.3","appVersionState":"PREPARE_FOR_SUBMISSION"}}],"links":{}}`))
			}
			reg.Register(test.missing, asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`))

			_, _, err := runRootWithDeps(t, stubClient(t, reg), append(append([]string{"localizations"}, test.args...), "--output", "json")...)
			diagnostic, _ := shared.DiagnosticFromError(err)
			_, hinted := errors.AsType[*shared.HintedError](err)
			if err == nil || diagnostic.Parameter != test.wantParam || hinted != (test.wantParam != "") {
				t.Fatalf("diagnostic = %+v, hinted = %v, want parameter %q; err = %v", diagnostic, hinted, test.wantParam, err)
			}
		})
	}
}
