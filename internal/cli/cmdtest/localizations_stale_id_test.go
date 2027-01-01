package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestLocalizationsUpdateStaleIDNamesTheSelectionByLocale(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.PATCH("/v1/appInfoLocalizations/loc-1"),
		asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'appInfoLocalizations' with id 'loc-1'"}]}`))
	_, stderr, code := runWithDeps(t, stubClient(t, reg), "localizations", "update", "--id", "loc-1", "--privacy-policy-url", "https://example.com/privacy")
	if code != cmd.ExitNotFound || !strings.Contains(stderr, "replace --id with --type app-info --app APP_ID --locale LOCALE.") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

func TestAppsInfoViewExplainsAnAppIDAsInfoID(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appInfos/123456789"),
		asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'appInfos' with id '123456789'"}]}`))
	_, stderr, code := runWithDeps(t, stubClient(t, reg), "apps", "info", "view", "--info-id", "123456789")
	if code != cmd.ExitNotFound || !strings.Contains(stderr, "With an app ID, use --app APP_ID") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}
