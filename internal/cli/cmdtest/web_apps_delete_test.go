package cmdtest

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	webcmd "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestWebAppsDeleteRunRejectsIneligibleAppWithoutPatch(t *testing.T) {
	const (
		eligibleApp = `{"data": {"type": "apps", "id": "1234567890",
			"attributes": {"name": "Throwaway", "bundleId": "com.example.throwaway", "removed": false, "appStoreLegacyStatus": "PREPARE_FOR_SUBMISSION", "marketplace": "APP_STORE"},
			"relationships": {"displayableVersions": {"data": []}}}}`
		offSaleAvailability = `{"data": {"id": "avail-1", "type": "appAvailabilities",
			"attributes": {"availableInNewTerritories": false},
			"relationships": {"availableTerritories": {"data": []}}}}`
	)
	tests := []struct {
		name         string
		selector     string // empty: the numeric app ID
		app          string
		availability string // empty: the availability read must not happen
		extra        map[string]string
		wantCode     int // zero: cmd.ExitError
		wantStderr   []string
	}{
		{
			name:       "no app with the bundle ID",
			selector:   "com.example.missing",
			extra:      map[string]string{"/iris/v1/apps": `{"data": []}`},
			wantCode:   cmd.ExitNotFound,
			wantStderr: []string{`app "com.example.missing" not found by exact bundle ID`},
		},
		{
			name: "still on sale",
			app:  eligibleApp,
			availability: `{"data": {"id": "avail-1", "type": "appAvailabilities",
				"attributes": {"availableInNewTerritories": false},
				"relationships": {"availableTerritories": {"data": [{"type": "territories", "id": "USA"}]}}}}`,
			wantStderr: []string{"still available", "USA"},
		},
		{
			name: "blocking app version state",
			app: `{"data": {"type": "apps", "id": "1234567890",
				"attributes": {"name": "Throwaway", "bundleId": "com.example.throwaway", "removed": false, "appStoreLegacyStatus": "PREPARE_FOR_SUBMISSION", "marketplace": "APP_STORE"},
				"relationships": {"displayableVersions": {"data": [{"type": "appStoreVersions", "id": "version-1"}]}}},
				"included": [{"type": "appStoreVersions", "id": "version-1",
					"attributes": {"platform": "IOS", "versionString": "1.0", "appStoreState": "READY_FOR_SALE", "appVersionState": "WAITING_FOR_REVIEW"}}]}`,
			availability: offSaleAvailability,
			wantStderr:   []string{"WAITING_FOR_REVIEW"},
		},
		{
			name: "omitted territory linkage",
			app:  eligibleApp,
			availability: `{"data": {"id": "avail-1", "type": "appAvailabilities",
				"attributes": {"availableInNewTerritories": false},
				"relationships": {"territoryAvailabilities": {"links": {"related": "https://appstoreconnect.apple.com/iris/v2/appAvailabilities/avail-1/territoryAvailabilities"}}}}}`,
			extra: map[string]string{
				"/iris/v2/appAvailabilities/avail-1/territoryAvailabilities": `{"data": [{"type": "territoryAvailabilities", "id": "ta-usa", "attributes": {},
					"relationships": {"territory": {"data": {"type": "territories", "id": "USA"}}}}]}`,
			},
			wantStderr: []string{"could not read availability", "territoryAvailabilities"},
		},
		{
			name: "omitted displayable versions",
			app: `{"data": {"type": "apps", "id": "1234567890",
				"attributes": {"name": "Throwaway", "bundleId": "com.example.throwaway", "removed": false, "appStoreLegacyStatus": "PREPARE_FOR_SUBMISSION", "marketplace": "APP_STORE"}}}`,
			wantStderr: []string{"could not confirm", "displayableVersions"},
		},
		{
			name: "unknown new territories",
			app:  eligibleApp,
			availability: `{"data": {"id": "avail-1", "type": "appAvailabilities", "attributes": {},
				"relationships": {"availableTerritories": {"data": []}}}}`,
			wantStderr: []string{"could not confirm", "availableInNewTerritories"},
		},
		{
			name: "version without decoded state",
			app: `{"data": {"type": "apps", "id": "1234567890",
				"attributes": {"name": "Throwaway", "bundleId": "com.example.throwaway", "removed": false, "appStoreLegacyStatus": "PREPARE_FOR_SUBMISSION", "marketplace": "APP_STORE"},
				"relationships": {"displayableVersions": {"data": [{"type": "appStoreVersions", "id": "version-1"}]}}},
				"included": [{"type": "appStoreVersions", "id": "version-1", "attributes": {"platform": "IOS", "versionString": "1.0"}}]}`,
			wantStderr: []string{"could not confirm", "displayableVersions"},
		},
		{
			name: "mismatched app id",
			app: `{"data": {"type": "apps", "id": "9999999999",
				"attributes": {"name": "Other", "bundleId": "com.example.other", "removed": false, "appStoreLegacyStatus": "PREPARE_FOR_SUBMISSION", "marketplace": "APP_STORE"},
				"relationships": {"displayableVersions": {"data": []}}}}`,
			wantStderr: []string{"1234567890", "9999999999"},
		},
		{
			name: "unknown review status",
			app: `{"data": {"type": "apps", "id": "1234567890",
				"attributes": {"name": "Throwaway", "bundleId": "com.example.throwaway", "removed": false, "marketplace": "APP_STORE"},
				"relationships": {"displayableVersions": {"data": []}}}}`,
			wantStderr: []string{"could not confirm", "appStoreLegacyStatus"},
		},
		{
			name: "unknown removed",
			app: `{"data": {"type": "apps", "id": "1234567890",
				"attributes": {"name": "Throwaway", "bundleId": "com.example.throwaway", "appStoreLegacyStatus": "PREPARE_FOR_SUBMISSION", "marketplace": "APP_STORE"},
				"relationships": {"displayableVersions": {"data": []}}}}`,
			wantStderr: []string{"could not confirm", "removed"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			restoreSession := webcmd.SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
				return &webcore.AuthSession{
					Client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						switch {
						case req.Method == http.MethodPatch:
							t.Fatalf("did not expect PATCH: %s", req.URL.String())
						case req.Method == http.MethodGet && req.URL.Path == "/iris/v1/apps/1234567890" && tt.app != "":
							return webAppsDeleteJSONResponse(tt.app), nil
						case req.Method == http.MethodGet && req.URL.Path == "/iris/v1/apps/1234567890/appAvailabilityV2" && tt.availability != "":
							return webAppsDeleteJSONResponse(tt.availability), nil
						case req.Method == http.MethodGet && tt.extra[req.URL.Path] != "":
							return webAppsDeleteJSONResponse(tt.extra[req.URL.Path]), nil
						}
						t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
						return nil, nil
					})},
				}, "cache", nil
			})
			t.Cleanup(restoreSession)

			selector, wantCode := cmp.Or(tt.selector, "1234567890"), cmp.Or(tt.wantCode, cmd.ExitError)
			stdout, stderr, code := runWithDeps(t, nil, "web", "apps", "delete", "--app", selector, "--confirm", "--output", "json")
			if code != wantCode {
				t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", code, wantCode, stdout, stderr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			for _, want := range tt.wantStderr {
				if !strings.Contains(stderr, want) {
					t.Fatalf("expected stderr to contain %q, got %q", want, stderr)
				}
			}
		})
	}
}

func TestWebAppsDeleteRunReReadsAndFailsWhenPatchDoesNotRemove(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")
	var patchCalls, postPatchGets int
	restoreSession := webcmd.SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			Client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/iris/v1/apps/1234567890":
					if patchCalls > 0 {
						postPatchGets++
					}
					return webAppsDeleteJSONResponse(`{
						"data": {
							"type": "apps",
							"id": "1234567890",
							"attributes": {
								"name": "Throwaway",
								"bundleId": "com.example.throwaway",
								"removed": false,
								"appStoreLegacyStatus": "PREPARE_FOR_SUBMISSION",
								"marketplace": "APP_STORE"
							},
							"relationships": {
								"displayableVersions": {"data": []}
							}
						}
					}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/iris/v1/apps/1234567890/appAvailabilityV2":
					return webAppsDeleteJSONResponse(`{
						"data": {
							"id": "avail-1",
							"type": "appAvailabilities",
							"attributes": {"availableInNewTerritories": false},
							"relationships": {
								"availableTerritories": {"data": []}
							}
						}
					}`), nil
				case req.Method == http.MethodPatch && req.URL.Path == "/iris/v1/apps/1234567890":
					patchCalls++
					return webAppsDeleteJSONResponse(`{}`), nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			})},
		}, "cache", nil
	})
	t.Cleanup(restoreSession)

	d, stdoutBuf, stderrBuf := newTestDeps(t, nil)
	code := runWithDepsOnFakeClock(t, d, "1.2.3", "web", "apps", "delete", "--app", "1234567890", "--confirm", "--output", "json")
	stdout, stderr := stdoutBuf.String(), stderrBuf.String()
	if code != cmd.ExitError {
		t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", code, cmd.ExitError, stdout, stderr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout when removal is unverified, got %q", stdout)
	}
	if !strings.Contains(stderr, "did not confirm") || !strings.Contains(stderr, "removed") {
		t.Fatalf("expected stderr to say Apple did not confirm removal, got %q", stderr)
	}
	if patchCalls != 1 {
		t.Fatalf("expected one PATCH, got %d", patchCalls)
	}
	if postPatchGets != 10 {
		t.Fatalf("expected ten post-PATCH re-reads before giving up, got %d", postPatchGets)
	}
}

func TestWebAppsDeleteRunDryRunReportsEligibleWithoutPatch(t *testing.T) {
	var patchCalls int
	restoreSession := webcmd.SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			Client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/iris/v1/apps/1234567890":
					return webAppsDeleteJSONResponse(`{
						"data": {
							"type": "apps",
							"id": "1234567890",
							"attributes": {
								"name": "Throwaway",
								"bundleId": "com.example.throwaway",
								"removed": false,
								"appStoreLegacyStatus": "PREPARE_FOR_SUBMISSION",
								"marketplace": "APP_STORE"
							},
							"relationships": {
								"displayableVersions": {"data": []}
							}
						}
					}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/iris/v1/apps/1234567890/appAvailabilityV2":
					return webAppsDeleteJSONResponse(`{
						"data": {
							"id": "avail-1",
							"type": "appAvailabilities",
							"attributes": {"availableInNewTerritories": false},
							"relationships": {
								"availableTerritories": {"data": []}
							}
						}
					}`), nil
				case req.Method == http.MethodPatch:
					patchCalls++
					t.Fatalf("dry-run must not PATCH: %s %s", req.Method, req.URL.String())
					return nil, nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			})},
		}, "cache", nil
	})
	t.Cleanup(restoreSession)

	stdout, stderr, code := runWithDeps(t, nil, "web", "apps", "delete", "--app", "1234567890", "--dry-run", "--output", "json")
	if code != cmd.ExitSuccess {
		t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", code, cmd.ExitSuccess, stdout, stderr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	var payload struct {
		AppID    string `json:"appId"`
		Name     string `json:"name"`
		BundleID string `json:"bundleId"`
		Removed  bool   `json:"removed"`
		DryRun   bool   `json:"dryRun"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("json.Unmarshal() error: %v; stdout=%q", err, stdout)
	}
	if payload.AppID != "1234567890" || payload.Name != "Throwaway" || payload.BundleID != "com.example.throwaway" {
		t.Fatalf("unexpected dry-run identity: %+v", payload)
	}
	if payload.Removed {
		t.Fatal("dry-run must report current server removed=false")
	}
	if !payload.DryRun {
		t.Fatal("expected dryRun=true")
	}
	if patchCalls != 0 {
		t.Fatalf("expected no PATCH, got %d", patchCalls)
	}
}

func TestWebAppsDeleteRunSuccessReceiptUsesRereadState(t *testing.T) {
	for _, tc := range []struct {
		name       string
		staleReads int
	}{
		{name: "removed on the first re-read", staleReads: 0},
		{name: "removed after two stale re-reads", staleReads: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runWebAppsDeleteSuccessReceipt(t, tc.staleReads)
		})
	}
}

func runWebAppsDeleteSuccessReceipt(t *testing.T, staleReads int) {
	t.Helper()
	t.Setenv("ASC_TIMEOUT", "")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")
	var patchCalls, postPatchGets int
	restoreSession := webcmd.SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			Client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/iris/v1/apps/1234567890":
					if patchCalls > 0 {
						postPatchGets++
					}
					removed := patchCalls > 0 && postPatchGets > staleReads
					return webAppsDeleteJSONResponse(`{
						"data": {
							"type": "apps",
							"id": "1234567890",
							"attributes": {
								"name": "Throwaway",
								"bundleId": "com.example.throwaway",
								"removed": ` + strconv.FormatBool(removed) + `,
								"appStoreLegacyStatus": "PREPARE_FOR_SUBMISSION",
								"marketplace": "APP_STORE"
							},
							"relationships": {
								"displayableVersions": {"data": []}
							}
						}
					}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/iris/v1/apps/1234567890/appAvailabilityV2":
					return webAppsDeleteJSONResponse(`{
						"data": {
							"id": "avail-1",
							"type": "appAvailabilities",
							"attributes": {"availableInNewTerritories": false},
							"relationships": {
								"availableTerritories": {"data": []}
							}
						}
					}`), nil
				case req.Method == http.MethodPatch && req.URL.Path == "/iris/v1/apps/1234567890":
					patchCalls++
					return webAppsDeleteJSONResponse(`{}`), nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			})},
		}, "cache", nil
	})
	t.Cleanup(restoreSession)

	d, stdoutBuf, stderrBuf := newTestDeps(t, nil)
	code := runWithDepsOnFakeClock(t, d, "1.2.3", "web", "apps", "delete", "--app", "1234567890", "--confirm", "--output", "json")
	stdout, stderr := stdoutBuf.String(), stderrBuf.String()
	if code != cmd.ExitSuccess {
		t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", code, cmd.ExitSuccess, stdout, stderr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	var payload struct {
		AppID    string `json:"appId"`
		Name     string `json:"name"`
		BundleID string `json:"bundleId"`
		Removed  bool   `json:"removed"`
		DryRun   bool   `json:"dryRun"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("json.Unmarshal() error: %v; stdout=%q", err, stdout)
	}
	if payload.AppID != "1234567890" || payload.Name != "Throwaway" || payload.BundleID != "com.example.throwaway" {
		t.Fatalf("unexpected success identity: %+v", payload)
	}
	if !payload.Removed {
		t.Fatal("expected verified removed=true from the post-PATCH re-read")
	}
	if payload.DryRun {
		t.Fatal("did not expect dryRun on the mutation receipt")
	}
	if patchCalls != 1 {
		t.Fatalf("expected one PATCH, got %d", patchCalls)
	}
	if postPatchGets != staleReads+1 {
		t.Fatalf("expected %d post-PATCH re-reads, got %d", staleReads+1, postPatchGets)
	}
}

func TestWebAppsDeleteRunRequiresConfirmUnlessDryRun(t *testing.T) {
	_, stderr, runErr := runRootWithDeps(t, nil, "web", "apps", "delete", "--app", "1234567890")
	if runErr == nil {
		t.Fatal("expected usage error")
	}
	if !strings.Contains(stderr, "--confirm is required unless --dry-run is set") {
		t.Fatalf("expected confirm-unless-dry-run stderr, got %q", stderr)
	}
}

func TestWebAppsDeleteRunAlreadyRemovedSkipsEligibilityWithoutPatch(t *testing.T) {
	var patchCalls int
	restoreSession := webcmd.SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			Client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/iris/v1/apps/1234567890":
					return webAppsDeleteJSONResponse(`{
						"data": {
							"type": "apps",
							"id": "1234567890",
							"attributes": {
								"name": "Throwaway",
								"bundleId": "com.example.throwaway",
								"removed": true,
								"appStoreLegacyStatus": "WAITING_FOR_REVIEW",
								"marketplace": "ALT_MARKETPLACE"
							}
						}
					}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/iris/v1/apps/1234567890/appAvailabilityV2":
					t.Fatal("already-removed apps must not read availability")
					return nil, nil
				case req.Method == http.MethodPatch && req.URL.Path == "/iris/v1/apps/1234567890":
					patchCalls++
					t.Fatal("already-removed apps must not PATCH")
					return nil, nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			})},
		}, "cache", nil
	})
	t.Cleanup(restoreSession)

	stdout, stderr, code := runWithDeps(t, nil, "web", "apps", "delete", "--app", "1234567890", "--confirm", "--output", "json")
	if code != cmd.ExitSuccess {
		t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", code, cmd.ExitSuccess, stdout, stderr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"removed":true`) {
		t.Fatalf("expected success receipt with removed=true, got %q", stdout)
	}
	if patchCalls != 0 {
		t.Fatalf("expected no PATCH, got %d", patchCalls)
	}
}

func webAppsDeleteJSONResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}
