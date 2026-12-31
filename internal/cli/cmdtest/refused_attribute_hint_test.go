package cmdtest

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestRefusedAttributeHintNamesTheInput(t *testing.T) {
	refusal := func(errors ...string) string { return `{"errors":[` + strings.Join(errors, ",") + `]}` }
	attributeError := func(code, attribute string) string {
		return `{"status":"409","code":"` + code + `","title":"Refused.","detail":"Apple conflict detail.","source":{"pointer":"/data/attributes/` + attribute + `"}}`
	}
	editBetaDetail := []string{"testflight", "review", "edit", "--id", "detail-1", "--notes", "Guest flow"}
	setDetails := []string{"review", "details", "set", "--version-id", "version-1", "--file", reviewDetailsFile(t, `{"contactPhone":"555"}`)}
	setupIAP := []string{"iap", "setup", "--app", "100000001", "--type", "CONSUMABLE", "--reference-name", "Pro", "--product-id", "com.example.pro", "--review-note", "Settings"}

	betaDetail := asctest.PATCH("/v1/betaAppReviewDetails/detail-1")
	reviewDetail := asctest.PATCH("/v1/appStoreReviewDetails/detail-1")
	iap := asctest.POST("/v2/inAppPurchases")
	reviewDetailRead := `{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"contactPhone":"+1 408 555 0100"}}}`
	reviewDetailReads := []conflictLookup{
		{asctest.GET("/v1/appStoreVersions/version-1"), `{"data":{"type":"appStoreVersions","id":"version-1"}}`},
		{asctest.GET("/v1/appStoreVersions/version-1/appStoreReviewDetail"), reviewDetailRead},
		{asctest.GET("/v1/appStoreVersions/version-1/appStoreReviewDetail"), reviewDetailRead},
		{asctest.GET("/v1/appStoreVersions/version-1/appStoreReviewDetail"), reviewDetailRead},
	}
	iapReads := []conflictLookup{{asctest.GET("/v1/apps/100000001/inAppPurchasesV2", "fields[inAppPurchases]=name,productId,inAppPurchaseType,familySharable,reviewNote", "filter[productId]=com.example.pro", "limit=200"), `{"data":[]}`}}

	tests := []struct {
		name     string
		args     []string
		lookups  []conflictLookup
		request  asctest.Matcher
		body     string
		wantHint string
	}{
		{
			name: "missing contact fields", args: editBetaDetail, request: betaDetail,
			body:     refusal(attributeError("ENTITY_ERROR.ATTRIBUTE.REQUIRED", "contactEmail"), attributeError("ENTITY_ERROR.ATTRIBUTE.REQUIRED", "contactPhone")),
			wantHint: "App Store Connect needs a value for --contact-email: add it and run the command again. App Store Connect needs a value for --contact-phone: add it and run the command again.",
		},
		{
			name: "beta detail in a refused state", args: editBetaDetail, request: betaDetail,
			body: refusal(attributeError("ENTITY_ERROR.ATTRIBUTE.INVALID.INVALID_STATE", "notes")),
		},
		{
			name: "invalid phone in the file", args: setDetails, lookups: reviewDetailReads, request: reviewDetail,
			body:     refusal(attributeError("ENTITY_ERROR.ATTRIBUTE.INVALID", "contactPhone")),
			wantHint: "App Store Connect did not accept the value of contactPhone in the --file JSON: correct it and run the command again. Write the phone number with a plus sign and country code, for example +1 408 555 0100.",
		},
		{
			name: "review note not taken", args: setupIAP, lookups: iapReads, request: iap,
			body:     refusal(attributeError("ENTITY_ERROR.ATTRIBUTE.NOT_ALLOWED", "reviewNote")),
			wantHint: "App Store Connect does not allow --review-note in this request and saved nothing from it. If the command makes other changes and does not require it, run it again without it.",
		},
		{
			name: "product ID taken", args: setupIAP, lookups: iapReads, request: iap,
			body:     refusal(attributeError("ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE", "productId")),
			wantHint: "it may belong to a deleted product",
		},
	}
	for _, test := range tests {
		for _, mode := range []string{"text", "json"} {
			t.Run(test.name+"/"+mode, func(t *testing.T) {
				t.Setenv("ASC_APP_ID", "")
				t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
				reg := asctest.NewRegistry(t)
				for _, lookup := range test.lookups {
					reg.Register(lookup.request, asctest.JSON(http.StatusOK, lookup.body))
				}
				reg.Register(test.request, asctest.JSON(http.StatusConflict, test.body))

				_, stderr, code := runWithDeps(t, stubClient(t, reg), append([]string{"--error-format", mode}, test.args...)...)

				if code != cmd.ExitConflict {
					t.Fatalf("exit code = %d, want %d (stderr %q)", code, cmd.ExitConflict, stderr)
				}
				hint := stderr
				if mode == "json" {
					var envelope struct {
						Error struct {
							Hint string `json:"hint"`
						} `json:"error"`
					}
					if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
						t.Fatalf("decode stderr %q: %v", stderr, err)
					}
					hint = envelope.Error.Hint
				}
				if test.wantHint == "" {
					if strings.Contains(hint, "run the command again") || strings.Contains(hint, "run it again without it") {
						t.Fatalf("hint = %q, want no advice about an attribute", hint)
					}
				} else if !strings.Contains(hint, test.wantHint) {
					t.Fatalf("hint = %q, want %q", hint, test.wantHint)
				}
			})
		}
	}
}
