package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestPlacementSwapRelationshipFailures(t *testing.T) {
	for _, test := range []struct {
		media, flag string
		exit        int
		hint        string
	}{
		{"IMAGE", "--video-id", ExitUsage, "--image-id"},
		{"VIDEO", "--image-id", ExitUsage, "--video-id"},
		{"IMAGE", "--image-id", ExitConflict, "asc asset-library placements view"},
	} {
		t.Run(test.media+test.flag, func(t *testing.T) {
			resetReportFlags(t)
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				key := r.Method + " " + r.URL.Path
				requests = append(requests, key)
				w.Header().Set("Content-Type", "application/json")
				switch key {
				case "GET /v1/appAssetLibraryPlacements/old":
					fmt.Fprintf(w, `{"data":{"id":"old","type":"appAssetLibraryPlacements","attributes":{"mediaType":"%s","placementGroup":"DEFAULT_PROFILE","placementType":"PRODUCT_PAGE_HEADER_ASSET"}}}`, test.media)
				case "POST /v1/appAssetLibraryPlacements":
					w.WriteHeader(http.StatusConflict)
					fmt.Fprint(w, `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"Invalid relationship","detail":"The relationship is invalid."}]}`)
				default:
					t.Errorf("unexpected request %s", key)
					w.WriteHeader(400)
				}
			}))
			defer server.Close()
			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))
			stdout, stderr := captureCommandOutput(t, func() {
				code := Run([]string{"--error-format", "json", "asset-library", "placements", "swap", "--version-localization-id", "loc", "--placement-id", "old", test.flag, "new", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET", "--confirm"}, "test")
				if code != test.exit {
					t.Errorf("exit %d, want %d", code, test.exit)
				}
			})
			want := "GET /v1/appAssetLibraryPlacements/old"
			if test.exit == ExitConflict {
				want += ",POST /v1/appAssetLibraryPlacements"
			}
			if strings.Join(requests, ",") != want {
				t.Errorf("requests %v, want %s", requests, want)
			}
			var result struct{ Error jsonError }
			if stdout != "" || json.Unmarshal([]byte(stderr), &result) != nil || !strings.Contains(result.Error.Hint, test.hint) || (test.exit == ExitConflict && result.Error.HTTPStatus != 409) {
				t.Errorf("stdout %q, stderr %q, want %q", stdout, stderr, test.hint)
			}
		})
	}
}

func TestCreativePlacementConflictDiagnostics(t *testing.T) {
	const (
		invalidStateBody      = `{"errors":[{"status":"409","code":"STATE_ERROR.INVALID_STATE","title":"Invalid state","detail":"The localization is not editable."}]}`
		limitExceededBody     = `{"errors":[{"status":"409","code":"STATE_ERROR.ASSETS_PER_PLACEMENT_LIMIT_EXCEEDED","title":"Limit exceeded","detail":"Maximum placements reached."}]}`
		experimentRunningBody = `{"errors":[{"status":"409","code":"STATE_ERROR.EXPERIMENT_IN_PROGRESS","title":"Experiment running","detail":"An experiment is in progress."}]}`
		relationshipBody      = `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"Invalid relationship","detail":"The relationship is invalid."}]}`
		swapPlacementOK       = `{"data":{"id":"old","type":"appAssetLibraryPlacements","attributes":{"mediaType":"IMAGE","placementGroup":"DEFAULT_PROFILE","placementType":"PRODUCT_PAGE_HEADER_ASSET"}}}`
		emptyPlacementsOK     = `{"data":[]}`
		otherRetentionBody    = `{"data":{"type":"appAssetLibraryPlacements","id":"placement-existing","attributes":{"placementType":"RETENTION_MESSAGE_ASSET","placementGroup":"DEFAULT_PROFILE","state":"PARENT_PREPARE_FOR_SUBMISSION"},"relationships":{"image":{"data":{"type":"appAssetLibraryImages","id":"other-img"}}}}}`
		forbiddenBody         = `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden","detail":"Access denied."}]}`
	)
	tests := []struct {
		name           string
		args           []string
		handler        func(t *testing.T, w http.ResponseWriter, r *http.Request)
		wantRequests   []string
		wantExit       int
		wantHTTPStatus int
		wantType       string
		wantHints      []string
		avoidHint      string
	}{
		{
			name: "create invalid state",
			args: []string{"--error-format", "json", "asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "img", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, invalidStateBody)
			},
			wantExit:       ExitConflict,
			wantHTTPStatus: http.StatusConflict,
			wantType:       string(shared.DiagnosticStateNotReady),
			wantHints:      []string{"not editable"},
		},
		{
			name: "create limit exceeded default fail preserves skip and replacement guidance",
			args: []string{"--error-format", "json", "asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "img", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, limitExceededBody)
			},
			wantExit:       ExitConflict,
			wantHTTPStatus: http.StatusConflict,
			wantType:       string(shared.DiagnosticResourceConflict),
			wantHints:      []string{"--if-exists skip", "asc asset-library placements swap --version-localization-id LOCALIZATION_ID"},
		},
		{
			name: "create limit exceeded with if-exists skip and different media",
			args: []string{"--error-format", "json", "asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "img", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET", "--if-exists", "skip"},
			handler: func(_ *testing.T, w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					fmt.Fprint(w, emptyPlacementsOK)
					return
				}
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, limitExceededBody)
			},
			wantExit:       ExitConflict,
			wantHTTPStatus: http.StatusConflict,
			wantType:       string(shared.DiagnosticResourceConflict),
			wantHints:      []string{"asc asset-library placements swap --version-localization-id LOCALIZATION_ID"},
		},
		{
			name: "create event limit exceeded uses event localization flag",
			args: []string{"--error-format", "json", "asset-library", "placements", "create", "--event-localization-id", "ev-loc", "--image-id", "img", "--placement-type", "EVENT_CARD_ASSET", "--if-exists", "skip"},
			handler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					if r.URL.Path != "/v1/appEventLocalizations/ev-loc/placements" {
						t.Errorf("GET path = %q, want event localization placements path", r.URL.Path)
					}
					q := r.URL.Query()
					if q.Get("filter[image]") != "img" || q.Get("filter[placementGroup]") != "DEFAULT_PROFILE" || q.Get("filter[placementType]") != "EVENT_CARD_ASSET" {
						t.Errorf("GET query = %q, want image, group, and placementType filters", r.URL.RawQuery)
					}
					fmt.Fprint(w, emptyPlacementsOK)
					return
				}
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, limitExceededBody)
			},
			wantRequests:   []string{"POST /v1/appAssetLibraryPlacements", "GET /v1/appEventLocalizations/ev-loc/placements"},
			wantExit:       ExitConflict,
			wantHTTPStatus: http.StatusConflict,
			wantType:       string(shared.DiagnosticResourceConflict),
			wantHints:      []string{"asc asset-library placements list --event-localization-id EVENT_LOCALIZATION_ID --placement-group GROUP --placement-type PLACEMENT_TYPE", "asc asset-library placements swap --event-localization-id EVENT_LOCALIZATION_ID"},
			avoidHint:      "--version-localization-id",
		},
		{
			name: "create retention limit exceeded omits swap",
			args: []string{"--error-format", "json", "asset-library", "placements", "create", "--retention-message-version-id", "ver", "--image-id", "img", "--placement-type", "RETENTION_MESSAGE_ASSET", "--if-exists", "skip"},
			handler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					if r.URL.Path != "/v1/retentionMessageVersions/ver/placement" {
						t.Errorf("GET path = %q, want singular retention placement path", r.URL.Path)
					}
					fmt.Fprint(w, otherRetentionBody)
					return
				}
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, limitExceededBody)
			},
			wantExit:       ExitConflict,
			wantHTTPStatus: http.StatusConflict,
			wantType:       string(shared.DiagnosticResourceConflict),
			wantHints:      []string{"asc asset-library placements list --retention-message-version-id VERSION_ID"},
			avoidHint:      "placements swap",
		},
		{
			name: "create limit exceeded preserves read-back authorization failure",
			args: []string{"--error-format", "json", "asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "img", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET", "--if-exists", "skip"},
			handler: func(_ *testing.T, w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					w.WriteHeader(http.StatusForbidden)
					fmt.Fprint(w, forbiddenBody)
					return
				}
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, limitExceededBody)
			},
			wantExit:       ExitAuth,
			wantHTTPStatus: http.StatusConflict,
			wantType:       "authentication_required",
			wantHints:      []string{"asc auth status"},
			avoidHint:      "placements delete",
		},
		{
			name: "create experiment in progress",
			args: []string{"--error-format", "json", "asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "img", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, experimentRunningBody)
			},
			wantExit:       ExitConflict,
			wantHTTPStatus: http.StatusConflict,
			wantType:       string(shared.DiagnosticStateNotReady),
			wantHints:      []string{"experiment"},
		},
		{
			name: "create relationship invalid",
			args: []string{"--error-format", "json", "asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "img", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, relationshipBody)
			},
			wantExit:       ExitConflict,
			wantHTTPStatus: http.StatusConflict,
			wantType:       string(shared.DiagnosticResourceConflict),
			wantHints:      []string{"asc asset-library specs"},
		},
		{
			name: "swap invalid state",
			args: []string{"--error-format", "json", "asset-library", "placements", "swap", "--version-localization-id", "loc", "--placement-id", "old", "--image-id", "img", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET", "--confirm"},
			handler: func(_ *testing.T, w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					fmt.Fprint(w, swapPlacementOK)
					return
				}
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, invalidStateBody)
			},
			wantExit:       ExitConflict,
			wantHTTPStatus: http.StatusConflict,
			wantType:       string(shared.DiagnosticStateNotReady),
			wantHints:      []string{"not editable"},
		},
		{
			name: "swap lowercase relationship invalid",
			args: []string{"--error-format", "json", "asset-library", "placements", "swap", "--version-localization-id", "loc", "--placement-id", "old", "--image-id", "img", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET", "--confirm"},
			handler: func(_ *testing.T, w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					fmt.Fprint(w, swapPlacementOK)
					return
				}
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, `{"errors":[{"status":"409","code":"entity_error.relationship.invalid","title":"Invalid relationship","detail":"The relationship is invalid."}]}`)
			},
			wantExit:       ExitConflict,
			wantHTTPStatus: http.StatusConflict,
			wantType:       string(shared.DiagnosticResourceConflict),
			wantHints:      []string{"asc asset-library placements view --id PLACEMENT_ID"},
		},
		{
			name: "reorder invalid state",
			args: []string{"--error-format", "json", "asset-library", "placements", "reorder", "--version-localization-id", "loc", "--placement-group", "IPHONE_DUO_PROFILE", "--placement-ids", "pl-1,pl-2"},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, invalidStateBody)
			},
			wantExit:       ExitConflict,
			wantHTTPStatus: http.StatusConflict,
			wantType:       string(shared.DiagnosticStateNotReady),
			wantHints:      []string{"not editable"},
		},
		{
			name: "reorder experiment in progress",
			args: []string{"--error-format", "json", "asset-library", "placements", "reorder", "--version-localization-id", "loc", "--placement-group", "IPHONE_DUO_PROFILE", "--placement-ids", "pl-1,pl-2"},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, experimentRunningBody)
			},
			wantExit:       ExitConflict,
			wantHTTPStatus: http.StatusConflict,
			wantType:       string(shared.DiagnosticStateNotReady),
			wantHints:      []string{"experiment"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resetReportFlags(t)
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests = append(requests, r.Method+" "+r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				tc.handler(t, w, r)
			}))
			defer server.Close()

			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

			_, stderr := captureCommandOutput(t, func() {
				if code := Run(tc.args, "test"); code != tc.wantExit {
					t.Errorf("exit = %d, want %d", code, tc.wantExit)
				}
			})
			if len(tc.wantRequests) > 0 && strings.Join(requests, ",") != strings.Join(tc.wantRequests, ",") {
				t.Fatalf("requests = %v, want %v", requests, tc.wantRequests)
			}

			var result struct{ Error jsonError }
			if err := json.Unmarshal([]byte(stderr), &result); err != nil {
				t.Fatalf("unmarshal stderr %q: %v", stderr, err)
			}
			if result.Error.HTTPStatus != tc.wantHTTPStatus || result.Error.Type != tc.wantType {
				t.Fatalf("error = %+v, want status=%d type=%q", result.Error, tc.wantHTTPStatus, tc.wantType)
			}
			for _, wantHint := range tc.wantHints {
				if !strings.Contains(result.Error.Hint, wantHint) {
					t.Fatalf("error hint = %q, want substring %q", result.Error.Hint, wantHint)
				}
			}
			if tc.avoidHint != "" && strings.Contains(result.Error.Hint, tc.avoidHint) {
				t.Fatalf("error hint = %q, must not contain %q", result.Error.Hint, tc.avoidHint)
			}
		})
	}
}
