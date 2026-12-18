package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestTestFlightTestersAddBuildsNotFoundNamesMissingSide(t *testing.T) {
	const notFound = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'builds' with id 'build-1'"}]}`
	const activeTester = `{"data":{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com","state":"ACCEPTED"}}}`
	tests := []struct {
		name      string
		tester    asctest.Responder
		build     asctest.Responder
		wantParam string
		wantHint  string
	}{
		{
			name:      "tester removed",
			tester:    asctest.JSON(http.StatusOK, `{"data":{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com","state":"REVOKED"}}}`),
			wantParam: "--id",
			wantHint:  "asc testflight testers add --app APP_ID --email EMAIL --build-id BUILD_ID",
		},
		{
			name:      "build missing",
			tester:    asctest.JSON(http.StatusOK, activeTester),
			build:     asctest.JSON(http.StatusNotFound, notFound),
			wantParam: "--build-id",
			wantHint:  "asc builds list --app APP_ID",
		},
		{
			name:      "tester and build both exist",
			tester:    asctest.JSON(http.StatusOK, activeTester),
			build:     asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"10","processingState":"VALID"}}}`),
			wantParam: "--build-id",
			wantHint:  "asc builds add-groups --build-id BUILD_ID --group GROUP_ID",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.POST("/v1/betaTesters/tester-1/relationships/builds"), asctest.JSON(http.StatusNotFound, notFound))
			reg.Register(asctest.GET("/v1/betaTesters/tester-1"), test.tester)
			if test.build != nil {
				reg.Register(asctest.GET("/v1/builds/build-1"), test.build)
			}

			stdout, _, runErr := runRootWithDeps(t, stubClient(t, reg), "testflight", "testers", "add-builds", "--id", "tester-1", "--build-id", "build-1")

			if got := rootcmd.ExitCodeFromError(runErr); got != rootcmd.ExitNotFound || stdout != "" {
				t.Fatalf("exit code = %d, want %d; stdout=%q err=%v", got, rootcmd.ExitNotFound, stdout, runErr)
			}
			diag, ok := shared.DiagnosticFromError(runErr)
			if !ok || diag.Code != shared.DiagnosticResourceNotFound || diag.Parameter != test.wantParam {
				t.Fatalf("diagnostic = %+v (ok=%v), want resource_not_found on %q", diag, ok, test.wantParam)
			}
			if hint := shared.JSONRecoveryHint(runErr); !strings.Contains(hint, test.wantHint) {
				t.Fatalf("hint = %q, want it to contain %q", hint, test.wantHint)
			}
		})
	}
}
