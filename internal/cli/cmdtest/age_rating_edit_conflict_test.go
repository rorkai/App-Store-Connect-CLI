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
