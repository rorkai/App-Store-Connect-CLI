package cmdtest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
)

func TestIAPReviewScreenshotsDeleteRefusalNamesIAPState(t *testing.T) {
	const refusal = `{"errors":[{"status":"409","code":"ENTITY_ERROR.MEDIA_ASSET_DELETE_NOT_ALLOWED","title":"Media asset delete not allowed","detail":"Apple conflict detail."}]}`
	tests := []struct {
		name       string
		deleteBody string
		readStatus int
		readBody   string
		wantText   []string
		wantJSON   string
		wantReads  int
	}{
		{
			name:       "state read",
			deleteBody: refusal,
			readStatus: http.StatusOK,
			readBody:   `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1","relationships":{"inAppPurchaseV2":{"data":{"type":"inAppPurchases","id":"6000000001"}}}},"included":[{"type":"inAppPurchases","id":"6000000001","attributes":{"state":"WAITING_FOR_REVIEW"}}]}`,
			wantText:   []string{"in-app purchase 6000000001", "WAITING_FOR_REVIEW", "asc iap view --id 6000000001"},
			wantJSON:   "asc iap view --id IAP_ID",
			wantReads:  1,
		},
		{
			name:       "state read fails",
			deleteBody: refusal,
			readStatus: http.StatusForbidden,
			readBody:   `{"errors":[{"status":"403","code":"FORBIDDEN","detail":"denied"}]}`,
			wantText:   []string{"asc iap view --id IAP_ID"},
			wantJSON:   "asc iap view --id IAP_ID",
			wantReads:  1,
		},
		{
			name:       "other conflict",
			deleteBody: `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"Conflict","detail":"Apple conflict detail."}]}`,
			wantReads:  0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_MAX_RETRIES", "0")
			originalTransport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = originalTransport })
			reads := 0
			http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodDelete && req.URL.Path == "/v1/inAppPurchaseAppStoreReviewScreenshots/shot-1":
					return jsonHTTPResponse(http.StatusConflict, tt.deleteBody), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/inAppPurchaseAppStoreReviewScreenshots/shot-1":
					reads++
					if req.URL.Query().Get("include") != "inAppPurchaseV2" || req.URL.Query().Get("fields[inAppPurchases]") != "state" {
						t.Errorf("unexpected state read query: %s", req.URL.RawQuery)
					}
					return jsonHTTPResponse(tt.readStatus, tt.readBody), nil
				}
				t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
				return nil, errors.New("test transport assertion failed")
			})

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)
			var err error
			captureOutput(t, func() {
				if parseErr := root.Parse([]string{"iap", "review-screenshots", "delete", "--screenshot-id", "shot-1", "--confirm", "--output", "json"}); parseErr != nil {
					t.Fatalf("parse: %v", parseErr)
				}
				err = root.Run(context.Background())
			})
			if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitConflict {
				t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.ExitConflict, err)
			}
			if reads != tt.wantReads {
				t.Fatalf("state reads = %d, want %d", reads, tt.wantReads)
			}
			text := errfmt.FormatCommandStderr("asc iap review-screenshots delete", err)
			jsonHint := shared.JSONRecoveryHint(err)
			if tt.wantReads == 0 {
				if strings.Contains(text, "refused to delete") || jsonHint != "" {
					t.Fatalf("unrelated conflict gained the refusal hint: text=%q json=%q", text, jsonHint)
				}
				return
			}
			for _, want := range tt.wantText {
				if !strings.Contains(text, want) {
					t.Fatalf("stderr = %q, missing %q", text, want)
				}
			}
			for _, hint := range []string{text, jsonHint} {
				if strings.Contains(hint, "review-screenshots delete --screenshot-id") {
					t.Fatalf("refusal hint sends the caller back to the refused delete: %q", hint)
				}
			}
			if !strings.Contains(jsonHint, tt.wantJSON) {
				t.Fatalf("JSON hint = %q, want %q", jsonHint, tt.wantJSON)
			}
		})
	}
}
