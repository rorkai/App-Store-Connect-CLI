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
	)
	tests := []struct {
		name     string
		args     []string
		handler  func(w http.ResponseWriter, r *http.Request)
		wantType string
		wantHint string
	}{
		{
			name: "create invalid state",
			args: []string{"--error-format", "json", "asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "img", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, invalidStateBody)
			},
			wantType: string(shared.DiagnosticStateNotReady),
			wantHint: "not editable",
		},
		{
			name: "create limit exceeded with if-exists skip and different media",
			args: []string{"--error-format", "json", "asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "img", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET", "--if-exists", "skip"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					fmt.Fprint(w, emptyPlacementsOK)
					return
				}
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, limitExceededBody)
			},
			wantType: string(shared.DiagnosticResourceConflict),
			wantHint: "asc asset-library placements delete",
		},
		{
			name: "create experiment in progress",
			args: []string{"--error-format", "json", "asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "img", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, experimentRunningBody)
			},
			wantType: string(shared.DiagnosticStateNotReady),
			wantHint: "experiment",
		},
		{
			name: "create relationship invalid",
			args: []string{"--error-format", "json", "asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "img", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, relationshipBody)
			},
			wantType: string(shared.DiagnosticResourceConflict),
			wantHint: "asc asset-library specs",
		},
		{
			name: "swap invalid state",
			args: []string{"--error-format", "json", "asset-library", "placements", "swap", "--version-localization-id", "loc", "--placement-id", "old", "--image-id", "img", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET", "--confirm"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					fmt.Fprint(w, swapPlacementOK)
					return
				}
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, invalidStateBody)
			},
			wantType: string(shared.DiagnosticStateNotReady),
			wantHint: "not editable",
		},
		{
			name: "delete experiment in progress",
			args: []string{"--error-format", "json", "asset-library", "placements", "delete", "--id", "pl-1", "--confirm"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, experimentRunningBody)
			},
			wantType: string(shared.DiagnosticStateNotReady),
			wantHint: "experiment",
		},
		{
			name: "bulk delete experiment in progress",
			args: []string{"--error-format", "json", "asset-library", "placements", "delete", "--placement-ids", "pl-1,pl-2", "--confirm"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, experimentRunningBody)
			},
			wantType: string(shared.DiagnosticStateNotReady),
			wantHint: "experiment",
		},
		{
			name: "reorder invalid state",
			args: []string{"--error-format", "json", "asset-library", "placements", "reorder", "--version-localization-id", "loc", "--placement-group", "IPHONE_DUO_PROFILE", "--placement-ids", "pl-1,pl-2"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, invalidStateBody)
			},
			wantType: string(shared.DiagnosticStateNotReady),
			wantHint: "not editable",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resetReportFlags(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				tc.handler(w, r)
			}))
			defer server.Close()

			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

			_, stderr := captureCommandOutput(t, func() {
				if code := Run(tc.args, "test"); code != ExitConflict {
					t.Errorf("exit = %d, want %d", code, ExitConflict)
				}
			})

			var result struct{ Error jsonError }
			if err := json.Unmarshal([]byte(stderr), &result); err != nil {
				t.Fatalf("unmarshal stderr %q: %v", stderr, err)
			}
			if result.Error.HTTPStatus != http.StatusConflict || result.Error.Type != tc.wantType || !strings.Contains(result.Error.Hint, tc.wantHint) {
				t.Fatalf("error = %+v, want status=409 type=%q hint containing %q", result.Error, tc.wantType, tc.wantHint)
			}
		})
	}
}
