package cmdtest

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestAgeRatingEditConflictNamesRejectedFlag(t *testing.T) {
	tests := []struct {
		name          string
		body          string
		wantMessage   string
		wantCode      shared.DiagnosticCode
		wantParameter string
	}{
		{
			name:          "attribute pointer maps to its flag",
			body:          `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"socialMedia requires userGeneratedContent.","source":{"pointer":"/data/attributes/socialMedia"}}]}`,
			wantMessage:   "age-rating edit: App Store Connect rejected --social-media (ENTITY_ERROR.ATTRIBUTE.INVALID): An attribute value is invalid.: socialMedia requires userGeneratedContent.",
			wantCode:      shared.DiagnosticInvalidInput,
			wantParameter: "--social-media",
		},
		{
			name:          "pointer on a later entry still names its flag",
			body:          `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"The request entity is invalid.","detail":"First."},{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"Second.","source":{"pointer":"/data/attributes/gracRatingClassificationNumber"}}]}`,
			wantMessage:   "age-rating edit: App Store Connect rejected --grac-rating-classification-number (ENTITY_ERROR.ATTRIBUTE.INVALID): The request entity is invalid.: First.",
			wantCode:      shared.DiagnosticInvalidInput,
			wantParameter: "--grac-rating-classification-number",
		},
		{
			name:        "state error without a pointer",
			body:        `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Not editable."}]}`,
			wantMessage: "age-rating edit: The request cannot be fulfilled because of the state of another resource.: Not editable.",
			wantCode:    shared.DiagnosticStateNotReady,
		},
		{
			name:        "entity error without a pointer",
			body:        `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"The request entity is invalid.","detail":"Invalid."}]}`,
			wantMessage: "age-rating edit: The request entity is invalid.: Invalid.",
			wantCode:    shared.DiagnosticResourceConflict,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(
				asctest.PATCH("/v1/ageRatingDeclarations/decl-1").JSONBody(`{"data":{"type":"ageRatingDeclarations","id":"decl-1","attributes":{"socialMedia":true}}}`),
				asctest.JSON(http.StatusConflict, test.body),
			)

			stdout, _, runErr := runRootWithDeps(t, stubClient(t, reg), "age-rating", "edit", "--id", "decl-1", "--social-media", "true")

			if !errors.Is(runErr, asc.ErrConflict) {
				t.Fatalf("run error = %v, want it to wrap asc.ErrConflict", runErr)
			}
			if got := runErr.Error(); !strings.HasPrefix(got, test.wantMessage) {
				t.Fatalf("error = %q, want prefix %q", got, test.wantMessage)
			}
			diagnostic, ok := shared.DiagnosticFromError(runErr)
			if !ok || diagnostic.Code != test.wantCode || diagnostic.Parameter != test.wantParameter {
				t.Fatalf("diagnostic = %+v (ok=%t), want code %q parameter %q", diagnostic, ok, test.wantCode, test.wantParameter)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
		})
	}
}

func TestAgeRatingEditStateConflictNamesEditableAppInfo(t *testing.T) {
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appInfos/info-live", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"appInfos","id":"info-live","relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}}}`))
	reg.Register(asctest.GET("/v1/appInfos/info-live/ageRatingDeclaration"), asctest.JSON(http.StatusOK, `{"data":{"type":"ageRatingDeclarations","id":"decl-live","attributes":{}}}`))
	reg.Register(asctest.PATCH("/v1/ageRatingDeclarations/decl-live"), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Not editable."}]}`))
	reg.Register(asctest.GET("/v1/apps/100000001/appInfos", "fields[appInfos]=state", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfos","id":"info-live","attributes":{"state":"READY_FOR_DISTRIBUTION"}},{"type":"appInfos","id":"info-edit","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}],"links":{}}`))

	_, _, runErr := runRootWithDeps(t, stubClient(t, reg), "age-rating", "edit", "--app", "100000001", "--app-info-id", "info-live", "--shared-location", "false")

	wantHint := "App info info-live is not editable; the app's editable app info is info-edit. Retry with --app-info-id info-edit, or omit --app-info-id to let --app select it."
	hinted, ok := errors.AsType[*shared.HintedError](runErr)
	if !ok || hinted.Hint != wantHint {
		t.Fatalf("hint = %+v (ok=%t), want %q; error %v", hinted, ok, wantHint, runErr)
	}
	if got := shared.JSONRecoveryHint(runErr); got != "App info APP_INFO_ID is not editable; the app's editable app info is EDITABLE_APP_INFO_ID. Retry with --app-info-id EDITABLE_APP_INFO_ID, or omit --app-info-id to let --app select it." {
		t.Fatalf("JSON hint = %q", got)
	}
	diagnostic, ok := shared.DiagnosticFromError(runErr)
	if !ok || diagnostic.Code != shared.DiagnosticStateNotReady {
		t.Fatalf("diagnostic = %+v (ok=%t), want %q", diagnostic, ok, shared.DiagnosticStateNotReady)
	}
}
