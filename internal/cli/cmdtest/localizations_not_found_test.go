package cmdtest

import (
	"errors"
	"net/http"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestLocalizationsNotFoundRecoveryNamesThePassedFlag(t *testing.T) {
	const notFound = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`
	type stub struct {
		matcher asctest.Matcher
		status  int
		body    string
	}
	for _, test := range []struct {
		name      string
		args      []string
		stubs     []stub
		wantParam string
	}{
		{
			name: "wrong version ID",
			args: []string{"localizations", "list", "--version", "missing-version"},
			stubs: []stub{
				{asctest.GET("/v1/appStoreVersions/missing-version/appStoreVersionLocalizations"), http.StatusNotFound, notFound},
			},
			wantParam: "--version",
		},
		{
			name: "version selected from app",
			args: []string{"localizations", "list", "--app", "1234567890"},
			stubs: []stub{
				{asctest.GET("/v1/apps/1234567890/appStoreVersions", editableVersionStateQuery, "limit=200"), http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"ver-1","attributes":{"platform":"IOS","versionString":"1.2.3","appVersionState":"PREPARE_FOR_SUBMISSION"}}],"links":{}}`},
				{asctest.GET("/v1/appStoreVersions/ver-1/appStoreVersionLocalizations"), http.StatusNotFound, notFound},
			},
		},
		{
			name: "wrong app info ID",
			args: []string{"localizations", "list", "--type", "app-info", "--app", "1234567890", "--app-info", "missing-info"},
			stubs: []stub{
				{asctest.GET("/v1/appInfos/missing-info", "include=app"), http.StatusNotFound, notFound},
			},
			wantParam: "--app-info",
		},
		{
			name: "wrong localization ID",
			args: []string{"localizations", "view", "--id", "missing-loc"},
			stubs: []stub{
				{asctest.GET("/v1/appStoreVersionLocalizations/missing-loc"), http.StatusNotFound, notFound},
			},
			wantParam: "--id",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_APP_ID", "")
			reg := asctest.NewRegistry(t)
			for _, stub := range test.stubs {
				reg.Register(stub.matcher, asctest.JSON(stub.status, stub.body))
			}

			_, _, err := runRootWithDeps(t, stubClient(t, reg), append(test.args, "--output", "json")...)
			if err == nil {
				t.Fatal("expected a not-found error")
			}
			diagnostic, _ := shared.DiagnosticFromError(err)
			_, hinted := errors.AsType[*shared.HintedError](err)
			if diagnostic.Parameter != test.wantParam || hinted != (test.wantParam != "") {
				t.Fatalf("diagnostic = %+v, hinted = %v, want parameter %q; err = %v", diagnostic, hinted, test.wantParam, err)
			}
		})
	}
}
