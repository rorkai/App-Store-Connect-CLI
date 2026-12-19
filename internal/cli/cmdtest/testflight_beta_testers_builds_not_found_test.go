package cmdtest

import (
	"net/http"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestTestFlightTestersAddBuildsNamesFailingSide(t *testing.T) {
	const notFound = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'builds' with id 'build-1'"}]}`
	const activeTester = `{"data":{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com","state":"ACCEPTED"}}}`
	tests := []struct {
		name       string
		post       asctest.Responder
		tester     asctest.Responder
		build      asctest.Responder
		betaDetail asctest.Responder
		wantExit   int
		wantCode   shared.DiagnosticCode
		wantParam  string
		wantHint   string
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
		{
			name:       "build not yet ready for TestFlight",
			post:       asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"The build is not in a valid state."}]}`),
			betaDetail: asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":true,"internalBuildState":"PROCESSING","externalBuildState":"PROCESSING"}}}`),
			wantExit:   rootcmd.ExitConflict,
			wantCode:   shared.DiagnosticStateNotReady,
			wantParam:  "--build-id",
			wantHint:   "internalBuildState STATE",
		},
		{
			name:       "build missing export compliance",
			post:       asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"The build is not in a valid state."}]}`),
			betaDetail: asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":true,"internalBuildState":"MISSING_EXPORT_COMPLIANCE","externalBuildState":"MISSING_EXPORT_COMPLIANCE"}}}`),
			wantExit:   rootcmd.ExitConflict,
			wantCode:   shared.DiagnosticStateNotReady,
			wantParam:  "--build-id",
			wantHint:   "Build BUILD_ID has internalBuildState MISSING_EXPORT_COMPLIANCE, so",
		},
		{
			name:       "build expired",
			post:       asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"The build is not in a valid state."}]}`),
			betaDetail: asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":true,"internalBuildState":"EXPIRED","externalBuildState":"EXPIRED"}}}`),
			wantExit:   rootcmd.ExitConflict,
			wantCode:   shared.DiagnosticStateNotReady,
			wantParam:  "--build-id",
			wantHint:   "Build BUILD_ID has internalBuildState EXPIRED and",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			post, wantExit, wantCode := test.post, test.wantExit, test.wantCode
			if post == nil {
				post, wantExit, wantCode = asctest.JSON(http.StatusNotFound, notFound), rootcmd.ExitNotFound, shared.DiagnosticResourceNotFound
			}
			reg.Register(asctest.POST("/v1/betaTesters/tester-1/relationships/builds"), post)
			if test.tester != nil {
				reg.Register(asctest.GET("/v1/betaTesters/tester-1"), test.tester)
			}
			if test.build != nil {
				reg.Register(asctest.GET("/v1/builds/build-1"), test.build)
			}
			if test.betaDetail != nil {
				reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"), test.betaDetail)
			}

			stdout, _, runErr := runRootWithDeps(t, stubClient(t, reg), "testflight", "testers", "add-builds", "--id", "tester-1", "--build-id", "build-1")

			if got := rootcmd.ExitCodeFromError(runErr); got != wantExit || stdout != "" {
				t.Fatalf("exit code = %d, want %d; stdout=%q err=%v", got, wantExit, stdout, runErr)
			}
			diag, ok := shared.DiagnosticFromError(runErr)
			if !ok || diag.Code != wantCode || diag.Parameter != test.wantParam {
				t.Fatalf("diagnostic = %+v (ok=%v), want %s on %q", diag, ok, wantCode, test.wantParam)
			}
			if hint := shared.JSONRecoveryHint(runErr); !strings.Contains(hint, test.wantHint) {
				t.Fatalf("hint = %q, want it to contain %q", hint, test.wantHint)
			}
		})
	}
}
