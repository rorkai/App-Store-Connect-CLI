package cmdtest

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type iapSetupOutput struct {
	Status               string `json:"status"`
	IAPID                string `json:"iapId"`
	LocalizationID       string `json:"localizationId,omitempty"`
	PriceScheduleID      string `json:"priceScheduleId,omitempty"`
	ResolvedPricePointID string `json:"resolvedPricePointId,omitempty"`
	Verification         struct {
		Status             string `json:"status"`
		IAPExists          bool   `json:"iapExists,omitempty"`
		LocalizationExists *bool  `json:"localizationExists,omitempty"`
		PriceVerified      *bool  `json:"priceVerified,omitempty"`
		BaseTerritory      string `json:"baseTerritory,omitempty"`
		CurrentPrice       *struct {
			Amount   string `json:"amount"`
			Currency string `json:"currency"`
		} `json:"currentPrice,omitempty"`
		ScheduledPrice *struct {
			Amount   string `json:"amount"`
			Currency string `json:"currency"`
		} `json:"scheduledPrice,omitempty"`
		ScheduledStartDate string `json:"scheduledStartDate,omitempty"`
	} `json:"verification,omitempty"`
	Error      string `json:"error,omitempty"`
	FailedStep string `json:"failedStep,omitempty"`
	Steps      []struct {
		Name    string `json:"name"`
		Status  string `json:"status"`
		Message string `json:"message,omitempty"`
	} `json:"steps"`
}

// withNewIAPVersion answers the product ID lookup that finds no existing
// in-app purchase, and the version lookup and create that setup sends after
// creating iap-1 the way App Store Connect does for a new in-app purchase: no
// version exists until one is created.
func withNewIAPVersion(t *testing.T, next roundTripFunc) roundTripFunc {
	t.Helper()
	return func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/inAppPurchasesV2":
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v2/inAppPurchases/iap-1/versions":
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{"self":"https://api.appstoreconnect.apple.com/v2/inAppPurchases/iap-1/versions"},"meta":{"paging":{"total":0,"limit":200}}}`), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/inAppPurchaseVersions":
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"inAppPurchaseVersions","id":"ver-1","attributes":{"version":1,"state":"PREPARE_FOR_SUBMISSION"}}}`), nil
		}
		return next(req)
	}
}

func TestIAPSetupValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name: "missing app",
			args: []string{
				"iap", "setup",
				"--type", "NON_CONSUMABLE",
				"--reference-name", "Pro Lifetime",
				"--product-id", "lifetime",
			},
			wantErr: "--app is required",
		},
		{
			name: "missing display name when localization requested",
			args: []string{
				"iap", "setup",
				"--app", "APP_ID",
				"--type", "NON_CONSUMABLE",
				"--reference-name", "Pro Lifetime",
				"--product-id", "lifetime",
				"--locale", "en-US",
			},
			wantErr: "--display-name is required when localization flags are provided",
		},
		{
			name: "missing locale when localization requested",
			args: []string{
				"iap", "setup",
				"--app", "APP_ID",
				"--type", "NON_CONSUMABLE",
				"--reference-name", "Pro Lifetime",
				"--product-id", "lifetime",
				"--display-name", "Second Draft Pro",
			},
			wantErr: "--locale is required when localization flags are provided",
		},
		{
			name: "missing base territory when pricing requested",
			args: []string{
				"iap", "setup",
				"--app", "APP_ID",
				"--type", "NON_CONSUMABLE",
				"--reference-name", "Pro Lifetime",
				"--product-id", "lifetime",
				"--price", "3.99",
			},
			wantErr: "--base-territory is required when pricing flags are provided",
		},
		{
			name: "missing pricing selector when pricing flags requested",
			args: []string{
				"iap", "setup",
				"--app", "APP_ID",
				"--type", "NON_CONSUMABLE",
				"--reference-name", "Pro Lifetime",
				"--product-id", "lifetime",
				"--base-territory", "USA",
			},
			wantErr: "one of --price-point-id, --tier, or --price is required when pricing flags are provided",
		},
		{
			name: "pricing selectors are mutually exclusive",
			args: []string{
				"iap", "setup",
				"--app", "APP_ID",
				"--type", "NON_CONSUMABLE",
				"--reference-name", "Pro Lifetime",
				"--product-id", "lifetime",
				"--base-territory", "USA",
				"--price", "3.99",
				"--price-point-id", "pp-1",
			},
			wantErr: "--price-point-id, --tier, and --price are mutually exclusive",
		},
		{
			name: "price point from another territory",
			args: []string{
				"iap", "setup",
				"--app", "APP_ID",
				"--type", "NON_CONSUMABLE",
				"--reference-name", "Pro Lifetime",
				"--product-id", "lifetime",
				"--base-territory", "USA",
				"--price-point-id", base64.RawURLEncoding.EncodeToString([]byte(`{"s":"iap-1","t":"CAN","p":"10035"}`)),
			},
			wantErr: "--price-point-id is a CAN price point, but --base-territory is USA",
		},
		{
			name: "invalid territory",
			args: []string{
				"iap", "setup",
				"--app", "app-1",
				"--type", "CONSUMABLE",
				"--reference-name", "Coins",
				"--product-id", "coins",
				"--territories", "US,Atlantis",
			},
			wantErr: `--territories: territory "Atlantis" could not be mapped to an App Store Connect territory ID`,
		},
		{
			name: "available in new territories without territories",
			args: []string{
				"iap", "setup",
				"--app", "app-1",
				"--type", "CONSUMABLE",
				"--reference-name", "Coins",
				"--product-id", "coins",
				"--available-in-new-territories",
			},
			wantErr: "--territories is required when --available-in-new-territories is provided",
		},
		{
			name: "territories with all territories",
			args: []string{
				"iap", "setup",
				"--app", "APP_ID",
				"--type", "CONSUMABLE",
				"--reference-name", "Coins",
				"--product-id", "coins",
				"--territories", "US",
				"--all-territories",
			},
			wantErr: "--territories and --all-territories are mutually exclusive",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse(test.args); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				err := root.Run(context.Background())
				if !errors.Is(err, flag.ErrHelp) {
					t.Fatalf("expected ErrHelp, got %v", err)
				}
			})

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected error %q, got %q", test.wantErr, stderr)
			}
		})
	}
}

func TestIAPSetupCreateOnlySuccess(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	requestCount := 0
	http.DefaultTransport = withNewIAPVersion(t, func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost || req.URL.Path != "/v2/inAppPurchases" {
				t.Fatalf("unexpected create request: %s %s", req.Method, req.URL.Path)
			}

			var payload asc.InAppPurchaseV2CreateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode create payload: %v", err)
			}
			if payload.Data.Attributes.Name != "Pro Lifetime" {
				t.Fatalf("expected reference name, got %q", payload.Data.Attributes.Name)
			}
			if payload.Data.Attributes.ProductID != "lifetime" {
				t.Fatalf("expected product id lifetime, got %q", payload.Data.Attributes.ProductID)
			}
			if payload.Data.Attributes.InAppPurchaseType != "NON_CONSUMABLE" {
				t.Fatalf("expected NON_CONSUMABLE type, got %q", payload.Data.Attributes.InAppPurchaseType)
			}

			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro Lifetime","productId":"lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1" {
				t.Fatalf("unexpected verify request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro Lifetime","productId":"lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.Path)
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result iapSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"iap", "setup",
			"--app", "app-1",
			"--type", "NON_CONSUMABLE",
			"--reference-name", "Pro Lifetime",
			"--product-id", "lifetime",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requestCount != 2 {
		t.Fatalf("expected create plus verify readback, got %d requests", requestCount)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok status, got %q", result.Status)
	}
	if result.IAPID != "iap-1" {
		t.Fatalf("expected iapId iap-1, got %q", result.IAPID)
	}
	if result.LocalizationID != "" || result.PriceScheduleID != "" || result.ResolvedPricePointID != "" {
		t.Fatalf("expected no localization/pricing ids for create-only run, got %+v", result)
	}
	if result.Verification.Status != "verified" || !result.Verification.IAPExists {
		t.Fatalf("expected verified create-only result, got %+v", result.Verification)
	}
}

func TestIAPSetupVerificationRequiresRequestedAttributes(t *testing.T) {
	for _, tc := range []struct {
		name       string
		flags      []string
		attributes string
		wantError  string
	}{
		{name: "family sharing confirmed", flags: []string{"--family-sharable"}, attributes: `,"familySharable":true`},
		{name: "family sharing false", flags: []string{"--family-sharable"}, attributes: `,"familySharable":false`, wantError: "readback did not confirm requested Family Sharing after creation. Inspect the returned iapId with asc iap view and repair with asc iap update"},
		{name: "family sharing omitted", flags: []string{"--family-sharable"}, wantError: "readback did not confirm requested Family Sharing"},
		{name: "family sharing null", flags: []string{"--family-sharable"}, attributes: `,"familySharable":null`, wantError: "readback did not confirm requested Family Sharing"},
		{name: "review note confirmed", flags: []string{"--review-note", "Open Upgrade"}, attributes: `,"reviewNote":"Open Upgrade"`},
		{name: "review note different", flags: []string{"--review-note", "Open Upgrade"}, attributes: `,"reviewNote":"Different instruction"`, wantError: "readback did not confirm requested review note"},
		{name: "review note empty", flags: []string{"--review-note", "Open Upgrade"}, attributes: `,"reviewNote":""`, wantError: "readback did not confirm requested review note"},
		{name: "review note omitted", flags: []string{"--review-note", "Open Upgrade"}, wantError: "readback did not confirm requested review note"},
		{name: "review note null", flags: []string{"--review-note", "Open Upgrade"}, attributes: `,"reviewNote":null`, wantError: "readback did not confirm requested review note"},
		{name: "both attributes confirmed", flags: []string{"--family-sharable", "--review-note", "Open Upgrade"}, attributes: `,"familySharable":true,"reviewNote":"Open Upgrade"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			client := stubClient(t, withNewIAPVersion(t, func(req *http.Request) (*http.Response, error) {
				requests++
				status := http.StatusOK
				if requests == 1 {
					if req.Method != http.MethodPost || req.URL.Path != "/v2/inAppPurchases" {
						t.Fatalf("unexpected create request: %s %s", req.Method, req.URL)
					}
					var payload asc.InAppPurchaseV2CreateRequest
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
						t.Fatal(err)
					}
					wantFamily := slices.Contains(tc.flags, "--family-sharable")
					wantNote := ""
					if slices.Contains(tc.flags, "--review-note") {
						wantNote = "Open Upgrade"
					}
					if payload.Data.Attributes.FamilySharable != wantFamily || payload.Data.Attributes.ReviewNote != wantNote {
						t.Fatalf("requested attributes were not sent: %+v", payload.Data.Attributes)
					}
					status = http.StatusCreated
				} else if requests != 2 || req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1" {
					t.Fatalf("unexpected verification or repair request: %s %s", req.Method, req.URL)
				}
				if requests == 2 {
					fields := strings.Split(req.URL.Query().Get("fields[inAppPurchases]"), ",")
					slices.Sort(fields)
					if strings.Join(fields, ",") != "familySharable,inAppPurchaseType,name,productId,reviewNote" {
						t.Fatalf("verification did not request its checked fields: %s", req.URL)
					}
				}
				body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro Lifetime","productId":"lifetime","inAppPurchaseType":"NON_CONSUMABLE"` + tc.attributes + `}}}`
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
			}))
			args := append([]string{"iap", "setup", "--app", "app-1", "--type", "NON_CONSUMABLE", "--reference-name", "Pro Lifetime", "--product-id", "lifetime", "--output", "json"}, tc.flags...)
			stdout, stderr, code := runWithDeps(t, client, args...)
			var result iapSetupOutput
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("decode receipt: %v; stdout=%q", err, stdout)
			}
			if requests != 2 || result.IAPID != "iap-1" || !result.Verification.IAPExists {
				t.Fatalf("created IAP identity or bounded readback lost: requests=%d receipt=%+v", requests, result)
			}
			if tc.wantError == "" {
				if code != 0 || stderr != "" || result.Status != "ok" || result.Verification.Status != "verified" {
					t.Fatalf("confirmed attributes failed: exit=%d stderr=%q receipt=%+v", code, stderr, result)
				}
				return
			}
			if code != 1 || result.Status != "error" || result.Verification.Status != "failed" || result.FailedStep != "verify_state" || !strings.Contains(result.Error, tc.wantError) {
				t.Fatalf("unconfirmed request reported success: exit=%d stderr=%q receipt=%+v", code, stderr, result)
			}
			last := result.Steps[len(result.Steps)-1]
			if last.Name != "verify_state" || last.Status != "failed" || !strings.Contains(last.Message, tc.wantError) || strings.Contains(stdout+stderr, "Open Upgrade") || strings.Contains(stdout+stderr, "Different instruction") {
				t.Fatalf("failure receipt or review-note privacy incorrect: stderr=%q receipt=%s", stderr, stdout)
			}
		})
	}
}

func TestIAPSetupCreateOnlyNoVerifySkipsReadback(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	requestCount := 0
	http.DefaultTransport = withNewIAPVersion(t, func(req *http.Request) (*http.Response, error) {
		requestCount++
		if req.Method != http.MethodPost || req.URL.Path != "/v2/inAppPurchases" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
		body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro Lifetime","productId":"lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
		return &http.Response{
			StatusCode: http.StatusCreated,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result iapSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"iap", "setup",
			"--app", "app-1",
			"--type", "NON_CONSUMABLE",
			"--reference-name", "Pro Lifetime",
			"--product-id", "lifetime",
			"--family-sharable",
			"--review-note", "Open Upgrade",
			"--no-verify",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requestCount != 1 {
		t.Fatalf("expected only create request with --no-verify, got %d", requestCount)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Verification.Status != "skipped" {
		t.Fatalf("expected skipped verification with --no-verify, got %+v", result.Verification)
	}
}

func TestIAPSetupClientInitFailureProducesStructuredError(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PROFILE", "")

	var result iapSetupOutput
	var code int
	stdout, stderr := captureOutput(t, func() {
		code = rootcmd.Run([]string{
			"iap", "setup",
			"--app", "app-1",
			"--type", "NON_CONSUMABLE",
			"--reference-name", "Pro Lifetime",
			"--product-id", "lifetime",
			"--output", "json",
		}, "1.2.3")
	})

	if code != rootcmd.ExitAuth {
		t.Fatalf("exit code = %d, want %d", code, rootcmd.ExitAuth)
	}
	if strings.Count(stderr, "Error:") != 1 || !strings.HasPrefix(stderr, "Error: iap setup:") {
		t.Fatalf("expected one stderr error line for reported json error, got %q", stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "error" || result.FailedStep != "create_iap" {
		t.Fatalf("expected create_iap failure result, got %+v", result)
	}
	if strings.TrimSpace(result.Error) == "" {
		t.Fatalf("expected top-level error message, got %+v", result)
	}
	if len(result.Steps) == 0 || result.Steps[0].Status != "failed" || strings.TrimSpace(result.Steps[0].Message) == "" {
		t.Fatalf("expected structured failed step message, got %+v", result.Steps)
	}
}

func TestIAPSetupCreateLocalizationAndPricingSuccess(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("HOME", t.TempDir())

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	requestCount := 0
	http.DefaultTransport = withNewIAPVersion(t, func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost || req.URL.Path != "/v2/inAppPurchases" {
				t.Fatalf("unexpected create request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.InAppPurchaseV2CreateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode create payload: %v", err)
			}
			if payload.Data.Attributes.Name != "Pro Lifetime" || payload.Data.Attributes.ProductID != "lifetime" || payload.Data.Attributes.InAppPurchaseType != "NON_CONSUMABLE" {
				t.Fatalf("unexpected create payload: %+v", payload.Data.Attributes)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro Lifetime","productId":"lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 2:
			if req.Method != http.MethodPost || req.URL.Path != "/v2/inAppPurchaseLocalizations" {
				t.Fatalf("unexpected localization request: %s %s", req.Method, req.URL.Path)
			}
			var payload struct {
				Data struct {
					Attributes struct {
						Name        string `json:"name"`
						Locale      string `json:"locale"`
						Description string `json:"description"`
					} `json:"attributes"`
					Relationships asc.InAppPurchaseLocalizationV2CreateRelationships `json:"relationships"`
				} `json:"data"`
			}
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode localization payload: %v", err)
			}
			if payload.Data.Relationships.Version.Data.ID != "ver-1" {
				t.Fatalf("expected localization to target version ver-1, got %q", payload.Data.Relationships.Version.Data.ID)
			}
			if payload.Data.Attributes.Name != "Second Draft Pro" || payload.Data.Attributes.Locale != "en-US" || payload.Data.Attributes.Description != "Lifetime access" {
				t.Fatalf("unexpected localization payload: %+v", payload.Data.Attributes)
			}
			body := `{"data":{"type":"inAppPurchaseLocalizations","id":"loc-1","attributes":{"name":"Second Draft Pro","locale":"en-US","description":"Lifetime access"}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 3:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected price-points request: %s %s", req.Method, req.URL.String())
			}
			if req.URL.Query().Get("filter[territory]") != "USA" {
				t.Fatalf("expected USA territory filter, got %q", req.URL.Query().Get("filter[territory]"))
			}
			body := `{"data":[
				{"type":"inAppPurchasePricePoints","id":"pp-199","attributes":{"customerPrice":"1.99","proceeds":"1.39"}},
				{"type":"inAppPurchasePricePoints","id":"pp-399","attributes":{"customerPrice":"3.99","proceeds":"2.79"}},
				{"type":"inAppPurchasePricePoints","id":"pp-499","attributes":{"customerPrice":"4.99","proceeds":"3.49"}}
			],"links":{"next":""}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 4:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/inAppPurchasePriceSchedules" {
				t.Fatalf("unexpected price schedule request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.InAppPurchasePriceScheduleCreateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode price schedule payload: %v", err)
			}
			if payload.Data.Relationships.InAppPurchase.Data.ID != "iap-1" {
				t.Fatalf("expected price schedule to target iap-1, got %q", payload.Data.Relationships.InAppPurchase.Data.ID)
			}
			if payload.Data.Relationships.BaseTerritory.Data.ID != "USA" {
				t.Fatalf("expected base territory USA, got %q", payload.Data.Relationships.BaseTerritory.Data.ID)
			}
			if len(payload.Included) != 1 || payload.Included[0].Relationships.InAppPurchasePricePoint.Data.ID != "pp-399" {
				t.Fatalf("expected resolved price point pp-399, got %+v", payload.Included)
			}
			if payload.Included[0].Attributes.StartDate != "2026-03-01" {
				t.Fatalf("expected start date 2026-03-01, got %q", payload.Included[0].Attributes.StartDate)
			}
			body := `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1","attributes":{}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 5:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1" {
				t.Fatalf("unexpected verify iap request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro Lifetime","productId":"lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 6:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/inAppPurchaseVersions/ver-1/localizations" {
				t.Fatalf("unexpected verify localizations request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":[{"type":"inAppPurchaseLocalizations","id":"loc-1","attributes":{"name":"Second Draft Pro","locale":"en-US","description":"Lifetime access"}}],"links":{"next":""}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 7:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/iapPriceSchedule" {
				t.Fatalf("unexpected verify schedule request: %s %s", req.Method, req.URL.String())
			}
			query := req.URL.Query()
			if query.Get("include") != "baseTerritory,manualPrices,automaticPrices" {
				t.Fatalf("unexpected schedule include query: %q", query.Get("include"))
			}
			body := `{
				"data":{
					"type":"inAppPurchasePriceSchedules",
					"id":"sched-1",
					"relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}
				},
				"included":[
					{
						"type":"inAppPurchasePrices",
						"id":"price-1",
						"attributes":{"startDate":"2026-03-01","manual":true},
						"relationships":{
							"territory":{"data":{"type":"territories","id":"USA"}},
							"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-399"}}
						}
					},
					{"type":"territories","id":"USA","attributes":{"currency":"USD"}}
				]
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 8:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected verify price-points request: %s %s", req.Method, req.URL.String())
			}
			if req.URL.Query().Get("filter[territory]") != "USA" {
				t.Fatalf("expected verify territory filter USA, got %q", req.URL.Query().Get("filter[territory]"))
			}
			body := `{"data":[{"type":"inAppPurchasePricePoints","id":"pp-399","attributes":{"customerPrice":"3.99","proceeds":"2.79"}}],"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],"links":{"next":""}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result iapSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"iap", "setup",
			"--app", "app-1",
			"--type", "NON_CONSUMABLE",
			"--reference-name", "Pro Lifetime",
			"--product-id", "lifetime",
			"--locale", "en-US",
			"--display-name", "Second Draft Pro",
			"--description", "Lifetime access",
			"--price", "3.99",
			"--base-territory", "USA",
			"--start-date", "2026-03-01",
			"--refresh",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requestCount != 8 {
		t.Fatalf("expected create, localization, resolution, schedule, and verify reads, got %d requests", requestCount)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok status, got %q", result.Status)
	}
	if result.IAPID != "iap-1" || result.LocalizationID != "loc-1" || result.PriceScheduleID != "sched-1" || result.ResolvedPricePointID != "pp-399" {
		t.Fatalf("unexpected setup result: %+v", result)
	}
	if result.Verification.Status != "verified" || !result.Verification.IAPExists {
		t.Fatalf("expected verified setup result, got %+v", result.Verification)
	}
	if result.Verification.LocalizationExists == nil || !*result.Verification.LocalizationExists {
		t.Fatalf("expected localization verification, got %+v", result.Verification)
	}
	if result.Verification.PriceVerified == nil || !*result.Verification.PriceVerified {
		t.Fatalf("expected pricing verification, got %+v", result.Verification)
	}
	if result.Verification.CurrentPrice == nil || result.Verification.CurrentPrice.Amount != "3.99" || result.Verification.CurrentPrice.Currency != "USD" {
		t.Fatalf("expected verified current price 3.99 USD, got %+v", result.Verification.CurrentPrice)
	}
}

func TestIAPSetupNormalizesBaseTerritory(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("HOME", t.TempDir())

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = withNewIAPVersion(t, func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost || req.URL.Path != "/v2/inAppPurchases" {
				t.Fatalf("unexpected create request: %s %s", req.Method, req.URL.Path)
			}
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro Lifetime","productId":"lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`), nil
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected price-points request: %s %s", req.Method, req.URL.String())
			}
			if got := req.URL.Query().Get("filter[territory]"); got != "USA" {
				t.Fatalf("expected normalized filter[territory]=USA, got %q", got)
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"inAppPurchasePricePoints","id":"pp-399","attributes":{"customerPrice":"3.99","proceeds":"2.79"}}],"links":{"next":""}}`), nil
		case 3:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/inAppPurchasePriceSchedules" {
				t.Fatalf("unexpected price schedule request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.InAppPurchasePriceScheduleCreateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode price schedule payload: %v", err)
			}
			if got := payload.Data.Relationships.BaseTerritory.Data.ID; got != "USA" {
				t.Fatalf("expected normalized base territory USA, got %q", got)
			}
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1","attributes":{}}}`), nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	if err := root.Parse([]string{
		"iap", "setup",
		"--app", "app-1",
		"--type", "NON_CONSUMABLE",
		"--reference-name", "Pro Lifetime",
		"--product-id", "lifetime",
		"--price", "3.99",
		"--base-territory", "United States",
		"--no-verify",
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if err := root.Run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
	if requestCount != 3 {
		t.Fatalf("expected 3 setup requests, got %d", requestCount)
	}
}

func TestIAPSetupRefreshesContextsAcrossPricingAndVerification(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ASC_TIMEOUT", "80ms")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")
	var priceScheduleDeadlineRemaining time.Duration
	var verifyDeadlineRemaining time.Duration
	requestCount := 0
	transport := withNewIAPVersion(t, func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost || req.URL.Path != "/v2/inAppPurchases" {
				t.Fatalf("unexpected create request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Budget Lifetime","productId":"budget.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected price-point lookup request: %s %s", req.Method, req.URL.String())
			}
			time.Sleep(60 * time.Millisecond)
			body := `{"data":[{"type":"inAppPurchasePricePoints","id":"pp-399","attributes":{"customerPrice":"3.99","proceeds":"2.79"}}],"links":{"next":""}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 3:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/inAppPurchasePriceSchedules" {
				t.Fatalf("unexpected price schedule request: %s %s", req.Method, req.URL.Path)
			}
			deadline, ok := req.Context().Deadline()
			if !ok {
				t.Fatal("expected price schedule request to carry a timeout deadline")
			}
			priceScheduleDeadlineRemaining = time.Until(deadline)
			if priceScheduleDeadlineRemaining < 35*time.Millisecond {
				t.Fatalf("expected fresh price schedule context after tier resolution, got only %v remaining", priceScheduleDeadlineRemaining)
			}
			body := `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1","attributes":{}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 4:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1" {
				t.Fatalf("unexpected verify iap request: %s %s", req.Method, req.URL.Path)
			}
			deadline, ok := req.Context().Deadline()
			if !ok {
				t.Fatal("expected verify request to carry a timeout deadline")
			}
			verifyDeadlineRemaining = time.Until(deadline)
			if verifyDeadlineRemaining < 35*time.Millisecond {
				t.Fatalf("expected fresh verify context after pricing setup, got only %v remaining", verifyDeadlineRemaining)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Budget Lifetime","productId":"budget.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 5:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/iapPriceSchedule" {
				t.Fatalf("unexpected verify schedule request: %s %s", req.Method, req.URL.String())
			}
			body := `{
				"data":{
					"type":"inAppPurchasePriceSchedules",
					"id":"sched-1",
					"relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}
				},
				"included":[
					{
						"type":"inAppPurchasePrices",
						"id":"price-1",
						"attributes":{"startDate":"2026-03-01","manual":true},
						"relationships":{
							"territory":{"data":{"type":"territories","id":"USA"}},
							"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-399"}}
						}
					},
					{"type":"territories","id":"USA","attributes":{"currency":"USD"}}
				]
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 6:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected verify price-points request: %s %s", req.Method, req.URL.String())
			}
			body := `{"data":[{"type":"inAppPurchasePricePoints","id":"pp-399","attributes":{"customerPrice":"3.99","proceeds":"2.79"}}],"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],"links":{"next":""}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	d, stdoutBuf, stderrBuf := newTestDeps(t, stubClient(t, transport))
	d.Now = func() time.Time { return time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC) }
	root := rootcmd.RootCommandWithDeps("1.2.3", d)

	var result iapSetupOutput
	if err := root.Parse([]string{
		"iap", "setup",
		"--app", "app-1",
		"--type", "NON_CONSUMABLE",
		"--reference-name", "Budget Lifetime",
		"--product-id", "budget.lifetime",
		"--price", "3.99",
		"--base-territory", "USA",
		"--start-date", "2026-03-01",
		"--refresh",
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	var runErr error
	synctest.Test(t, func(*testing.T) { runErr = root.Run(context.Background()) })
	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	stdout, stderr := stdoutBuf.String(), stderrBuf.String()

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if priceScheduleDeadlineRemaining == 0 {
		t.Fatal("expected price schedule request to run")
	}
	if verifyDeadlineRemaining == 0 {
		t.Fatal("expected verify request to run")
	}
	if requestCount != 6 {
		t.Fatalf("expected create, lookup, schedule, and verify reads, got %d requests", requestCount)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" || result.Verification.Status != "verified" {
		t.Fatalf("expected verified setup result, got %+v", result)
	}
}

func TestIAPSetupRefreshesContextsAcrossLocalizationCreationAndVerification(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_TIMEOUT", "80ms")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	var localizationCreateDeadlineRemaining time.Duration
	var localizationVerifyDeadlineRemaining time.Duration
	requestCount := 0
	http.DefaultTransport = withNewIAPVersion(t, func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost || req.URL.Path != "/v2/inAppPurchases" {
				t.Fatalf("unexpected create request: %s %s", req.Method, req.URL.Path)
			}
			// Consume most of the create-step timeout so follow-up requests only
			// succeed when setup refreshes request contexts between steps.
			time.Sleep(60 * time.Millisecond)
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Localized Lifetime","productId":"localized.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 2:
			if req.Method != http.MethodPost || req.URL.Path != "/v2/inAppPurchaseLocalizations" {
				t.Fatalf("unexpected localization create request: %s %s", req.Method, req.URL.Path)
			}
			deadline, ok := req.Context().Deadline()
			if !ok {
				t.Fatal("expected localization create request to carry a timeout deadline")
			}
			localizationCreateDeadlineRemaining = time.Until(deadline)
			if localizationCreateDeadlineRemaining < 35*time.Millisecond {
				t.Fatalf("expected fresh localization create context, got only %v remaining", localizationCreateDeadlineRemaining)
			}
			body := `{"data":{"type":"inAppPurchaseLocalizations","id":"loc-1","attributes":{"name":"Localized Pro","locale":"en-US","description":"Localized description"}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 3:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1" {
				t.Fatalf("unexpected verify iap request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Localized Lifetime","productId":"localized.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 4:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/inAppPurchaseVersions/ver-1/localizations" {
				t.Fatalf("unexpected localization verify request: %s %s", req.Method, req.URL.Path)
			}
			deadline, ok := req.Context().Deadline()
			if !ok {
				t.Fatal("expected localization verify request to carry a timeout deadline")
			}
			localizationVerifyDeadlineRemaining = time.Until(deadline)
			if localizationVerifyDeadlineRemaining < 35*time.Millisecond {
				t.Fatalf("expected fresh localization verify context, got only %v remaining", localizationVerifyDeadlineRemaining)
			}
			body := `{"data":[{"type":"inAppPurchaseLocalizations","id":"loc-1","attributes":{"name":"Localized Pro","locale":"en-US","description":"Localized description"}}],"links":{"next":""}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result iapSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"iap", "setup",
			"--app", "app-1",
			"--type", "NON_CONSUMABLE",
			"--reference-name", "Localized Lifetime",
			"--product-id", "localized.lifetime",
			"--locale", "en-US",
			"--display-name", "Localized Pro",
			"--description", "Localized description",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		var runErr error
		synctest.Test(t, func(*testing.T) { runErr = root.Run(context.Background()) })
		if runErr != nil {
			t.Fatalf("run error: %v", runErr)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requestCount != 4 {
		t.Fatalf("expected create, localization create, and verify reads, got %d requests", requestCount)
	}
	if localizationCreateDeadlineRemaining == 0 {
		t.Fatal("expected localization create request to run")
	}
	if localizationVerifyDeadlineRemaining == 0 {
		t.Fatal("expected localization verify request to run")
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" || result.Verification.Status != "verified" {
		t.Fatalf("expected verified setup result, got %+v", result)
	}
	if result.Verification.LocalizationExists == nil || !*result.Verification.LocalizationExists {
		t.Fatalf("expected localization verification success, got %+v", result.Verification)
	}
}

func TestIAPSetupFutureStartDateVerificationSucceeds(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("HOME", t.TempDir())

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	requestCount := 0
	http.DefaultTransport = withNewIAPVersion(t, func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost || req.URL.Path != "/v2/inAppPurchases" {
				t.Fatalf("unexpected create request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Future Lifetime","productId":"future.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected price-point lookup request: %s %s", req.Method, req.URL.String())
			}
			body := `{"data":[{"type":"inAppPurchasePricePoints","id":"pp-399","attributes":{"customerPrice":"3.99","proceeds":"2.79"}}],"links":{"next":""}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 3:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/inAppPurchasePriceSchedules" {
				t.Fatalf("unexpected price schedule request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1","attributes":{}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 4:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1" {
				t.Fatalf("unexpected verify iap request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Future Lifetime","productId":"future.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 5:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/iapPriceSchedule" {
				t.Fatalf("unexpected verify schedule request: %s %s", req.Method, req.URL.String())
			}
			body := `{
				"data":{
					"type":"inAppPurchasePriceSchedules",
					"id":"sched-1",
					"relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}
				},
				"included":[
					{
						"type":"inAppPurchasePrices",
						"id":"price-1",
						"attributes":{"startDate":"2099-01-01","manual":true},
						"relationships":{
							"territory":{"data":{"type":"territories","id":"USA"}},
							"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-399"}}
						}
					},
					{"type":"territories","id":"USA","attributes":{"currency":"USD"}}
				]
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 6:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/iapPriceSchedule" {
				t.Fatalf("unexpected scheduled verification schedule request: %s %s", req.Method, req.URL.String())
			}
			body := `{
				"data":{
					"type":"inAppPurchasePriceSchedules",
					"id":"sched-1",
					"relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}
				},
				"included":[
					{
						"type":"inAppPurchasePrices",
						"id":"price-1",
						"attributes":{"startDate":"2099-01-01","manual":true},
						"relationships":{
							"territory":{"data":{"type":"territories","id":"USA"}},
							"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-399"}}
						}
					},
					{"type":"territories","id":"USA","attributes":{"currency":"USD"}}
				]
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 7:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected scheduled verification price-point request: %s %s", req.Method, req.URL.String())
			}
			body := `{"data":[{"type":"inAppPurchasePricePoints","id":"pp-399","attributes":{"customerPrice":"3.99","proceeds":"2.79"}}],"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],"links":{"next":""}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result iapSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"iap", "setup",
			"--app", "app-1",
			"--type", "NON_CONSUMABLE",
			"--reference-name", "Future Lifetime",
			"--product-id", "future.lifetime",
			"--price", "3.99",
			"--base-territory", "USA",
			"--start-date", "2099-01-01",
			"--refresh",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requestCount != 7 {
		t.Fatalf("expected create, lookup, schedule, and future verification reads, got %d requests", requestCount)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok status, got %q", result.Status)
	}
	if result.Verification.Status != "verified" {
		t.Fatalf("expected verified future-schedule result, got %+v", result.Verification)
	}
	if result.Verification.PriceVerified == nil || !*result.Verification.PriceVerified {
		t.Fatalf("expected future scheduled price to be verified, got %+v", result.Verification)
	}
	if result.Verification.CurrentPrice != nil {
		t.Fatalf("expected no current price for future schedule, got %+v", result.Verification.CurrentPrice)
	}
	if result.Verification.ScheduledPrice == nil || result.Verification.ScheduledPrice.Amount != "3.99" || result.Verification.ScheduledPrice.Currency != "USD" {
		t.Fatalf("expected scheduled price 3.99 USD, got %+v", result.Verification.ScheduledPrice)
	}
	if result.Verification.ScheduledStartDate != "2099-01-01" {
		t.Fatalf("expected scheduled start date 2099-01-01, got %q", result.Verification.ScheduledStartDate)
	}
}

func TestIAPSetupCurrentPriceVerificationUsesNumericComparison(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("HOME", t.TempDir())

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	requestCount := 0
	http.DefaultTransport = withNewIAPVersion(t, func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost || req.URL.Path != "/v2/inAppPurchases" {
				t.Fatalf("unexpected create request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Numeric Lifetime","productId":"numeric.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected price-point lookup request: %s %s", req.Method, req.URL.String())
			}
			body := `{"data":[{"type":"inAppPurchasePricePoints","id":"pp-390","attributes":{"customerPrice":"3.90","proceeds":"2.72"}}],"links":{"next":""}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 3:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/inAppPurchasePriceSchedules" {
				t.Fatalf("unexpected price schedule request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1","attributes":{}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 4:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1" {
				t.Fatalf("unexpected verify iap request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Numeric Lifetime","productId":"numeric.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 5:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/iapPriceSchedule" {
				t.Fatalf("unexpected verify schedule request: %s %s", req.Method, req.URL.String())
			}
			body := `{
				"data":{
					"type":"inAppPurchasePriceSchedules",
					"id":"sched-1",
					"relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}
				},
				"included":[
					{
						"type":"inAppPurchasePrices",
						"id":"price-1",
						"attributes":{"startDate":"2026-03-01","manual":true},
						"relationships":{
							"territory":{"data":{"type":"territories","id":"USA"}},
							"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-390"}}
						}
					},
					{"type":"territories","id":"USA","attributes":{"currency":"USD"}}
				]
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case 6:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected verify price-points request: %s %s", req.Method, req.URL.String())
			}
			body := `{"data":[{"type":"inAppPurchasePricePoints","id":"pp-390","attributes":{"customerPrice":"3.90","proceeds":"2.72"}}],"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],"links":{"next":""}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result iapSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"iap", "setup",
			"--app", "app-1",
			"--type", "NON_CONSUMABLE",
			"--reference-name", "Numeric Lifetime",
			"--product-id", "numeric.lifetime",
			"--price", "3.9",
			"--base-territory", "USA",
			"--start-date", "2026-03-01",
			"--refresh",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requestCount != 6 {
		t.Fatalf("expected create, lookup, schedule, and verification reads, got %d requests", requestCount)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" || result.Verification.Status != "verified" {
		t.Fatalf("expected verified success result, got %+v", result)
	}
	if result.Verification.PriceVerified == nil || !*result.Verification.PriceVerified {
		t.Fatalf("expected numeric price verification success, got %+v", result.Verification)
	}
	if result.Verification.CurrentPrice == nil || result.Verification.CurrentPrice.Amount != "3.90" {
		t.Fatalf("expected verified current price 3.90, got %+v", result.Verification.CurrentPrice)
	}
}

func TestIAPSetupTierVerificationFailsOnWrongAppliedPrice(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("HOME", t.TempDir())

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	requestCount := 0
	http.DefaultTransport = withNewIAPVersion(t, func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost || req.URL.Path != "/v2/inAppPurchases" {
				t.Fatalf("unexpected create request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Tier Lifetime","productId":"tier.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected setup tier lookup request: %s %s", req.Method, req.URL.String())
			}
			body := `{"data":[
				{"type":"inAppPurchasePricePoints","id":"pp-199","attributes":{"customerPrice":"1.99","proceeds":"1.39"}},
				{"type":"inAppPurchasePricePoints","id":"pp-299","attributes":{"customerPrice":"2.99","proceeds":"2.09"}}
			],"links":{"next":""}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 3:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/inAppPurchasePriceSchedules" {
				t.Fatalf("unexpected price schedule request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1","attributes":{}}}`
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 4:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1" {
				t.Fatalf("unexpected verify iap request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Tier Lifetime","productId":"tier.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 5:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected verify tier lookup request: %s %s", req.Method, req.URL.String())
			}
			body := `{"data":[
				{"type":"inAppPurchasePricePoints","id":"pp-199","attributes":{"customerPrice":"1.99","proceeds":"1.39"}},
				{"type":"inAppPurchasePricePoints","id":"pp-299","attributes":{"customerPrice":"2.99","proceeds":"2.09"}}
			],"links":{"next":""}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 6:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/iapPriceSchedule" {
				t.Fatalf("unexpected verify schedule request: %s %s", req.Method, req.URL.String())
			}
			body := `{
				"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1","relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}},
				"included":[
					{"type":"inAppPurchasePrices","id":"price-1","attributes":{"startDate":"2026-03-01","manual":true},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-199"}}}},
					{"type":"territories","id":"USA","attributes":{"currency":"USD"}}
				]
			}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 7:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected verify current price-point request: %s %s", req.Method, req.URL.String())
			}
			body := `{"data":[{"type":"inAppPurchasePricePoints","id":"pp-199","attributes":{"customerPrice":"1.99","proceeds":"1.39"}}],"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],"links":{"next":""}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result iapSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"iap", "setup",
			"--app", "app-1",
			"--type", "NON_CONSUMABLE",
			"--reference-name", "Tier Lifetime",
			"--product-id", "tier.lifetime",
			"--tier", "2",
			"--base-territory", "USA",
			"--start-date", "2026-03-01",
			"--refresh",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err == nil {
			t.Fatal("expected verification error, got nil")
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "error" || result.FailedStep != "verify_state" {
		t.Fatalf("expected verify_state failure, got %+v", result)
	}
	if !strings.Contains(result.Error, "current price mismatch") {
		t.Fatalf("expected numeric verification mismatch, got %+v", result)
	}
}

func TestIAPSetupExplicitPricePointVerificationFailsOnWrongAppliedPrice(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("HOME", t.TempDir())

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	requestCount := 0
	http.DefaultTransport = withNewIAPVersion(t, func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost || req.URL.Path != "/v2/inAppPurchases" {
				t.Fatalf("unexpected create request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Point Lifetime","productId":"point.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 2:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/inAppPurchasePriceSchedules" {
				t.Fatalf("unexpected price schedule request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1","attributes":{}}}`
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 3:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1" {
				t.Fatalf("unexpected verify iap request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Point Lifetime","productId":"point.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 4:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected verify explicit point lookup request: %s %s", req.Method, req.URL.String())
			}
			body := `{"data":[{"type":"inAppPurchasePricePoints","id":"pp-399","attributes":{"customerPrice":"3.99","proceeds":"2.79"}}],"links":{"next":""}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 5:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/iapPriceSchedule" {
				t.Fatalf("unexpected verify schedule request: %s %s", req.Method, req.URL.String())
			}
			body := `{
				"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1","relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}},
				"included":[
					{"type":"inAppPurchasePrices","id":"price-1","attributes":{"startDate":"2026-03-01","manual":true},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-199"}}}},
					{"type":"territories","id":"USA","attributes":{"currency":"USD"}}
				]
			}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 6:
			if req.Method != http.MethodGet || req.URL.Path != "/v2/inAppPurchases/iap-1/pricePoints" {
				t.Fatalf("unexpected verify current price-point request: %s %s", req.Method, req.URL.String())
			}
			body := `{"data":[{"type":"inAppPurchasePricePoints","id":"pp-199","attributes":{"customerPrice":"1.99","proceeds":"1.39"}}],"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],"links":{"next":""}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result iapSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"iap", "setup",
			"--app", "app-1",
			"--type", "NON_CONSUMABLE",
			"--reference-name", "Point Lifetime",
			"--product-id", "point.lifetime",
			"--price-point-id", "pp-399",
			"--base-territory", "USA",
			"--start-date", "2026-03-01",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err == nil {
			t.Fatal("expected verification error, got nil")
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "error" || result.FailedStep != "verify_state" {
		t.Fatalf("expected verify_state failure, got %+v", result)
	}
	if !strings.Contains(result.Error, "current price mismatch") {
		t.Fatalf("expected explicit price-point mismatch, got %+v", result)
	}
}

// iapSetupVersionFake models the App Store Connect resources setup touches:
// a new in-app purchase has no version until one is created, and
// version-scoped localizations need an existing version.
type iapSetupVersionFake struct {
	t             *testing.T
	provisioned   bool
	versions      []string
	localizations map[string][]string
	createdLocale string
	description   string
}

func (f *iapSetupVersionFake) RoundTrip(req *http.Request) (*http.Response, error) {
	f.t.Helper()
	path := req.URL.Path
	switch {
	case req.Method == http.MethodGet && path == "/v1/apps/app-1/inAppPurchasesV2":
		return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
	case req.Method == http.MethodPost && path == "/v2/inAppPurchases":
		if f.provisioned {
			f.versions = append(f.versions, "ver-existing")
		}
		return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro Lifetime","productId":"lifetime","inAppPurchaseType":"NON_CONSUMABLE","state":"MISSING_METADATA"}}}`), nil
	case req.Method == http.MethodGet && path == "/v2/inAppPurchases/iap-1":
		return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro Lifetime","productId":"lifetime","inAppPurchaseType":"NON_CONSUMABLE","state":"MISSING_METADATA"}}}`), nil
	case req.Method == http.MethodGet && path == "/v2/inAppPurchases/iap-1/versions":
		items := make([]string, 0, len(f.versions))
		for _, id := range f.versions {
			items = append(items, `{"type":"inAppPurchaseVersions","id":"`+id+`","attributes":{"version":1,"state":"PREPARE_FOR_SUBMISSION"}}`)
		}
		return jsonHTTPResponse(http.StatusOK, `{"data":[`+strings.Join(items, ",")+`],"links":{"self":"https://api.appstoreconnect.apple.com/v2/inAppPurchases/iap-1/versions"}}`), nil
	case req.Method == http.MethodPost && path == "/v1/inAppPurchaseVersions":
		var payload asc.InAppPurchaseVersionCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			f.t.Fatalf("decode version payload: %v", err)
		}
		if payload.Data.Relationships.InAppPurchase.Data.ID != "iap-1" {
			f.t.Fatalf("version created for %q, want iap-1", payload.Data.Relationships.InAppPurchase.Data.ID)
		}
		f.versions = append(f.versions, "ver-created")
		return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"inAppPurchaseVersions","id":"ver-created","attributes":{"version":1,"state":"PREPARE_FOR_SUBMISSION"}}}`), nil
	case req.Method == http.MethodPost && path == "/v2/inAppPurchaseLocalizations":
		var payload struct {
			Data struct {
				Attributes struct {
					Locale      string `json:"locale"`
					Description string `json:"description"`
				} `json:"attributes"`
				Relationships asc.InAppPurchaseLocalizationV2CreateRelationships `json:"relationships"`
			} `json:"data"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			f.t.Fatalf("decode localization payload: %v", err)
		}
		versionID := payload.Data.Relationships.Version.Data.ID
		if !slices.Contains(f.versions, versionID) {
			return jsonHTTPResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`), nil
		}
		f.localizations[versionID] = append(f.localizations[versionID], "loc-1")
		f.createdLocale = payload.Data.Attributes.Locale
		f.description = payload.Data.Attributes.Description
		return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"inAppPurchaseLocalizations","id":"loc-1","attributes":{"name":"Pro","locale":"en-US","description":"`+f.description+`"}}}`), nil
	case req.Method == http.MethodGet && strings.HasPrefix(path, "/v1/inAppPurchaseVersions/") && strings.HasSuffix(path, "/localizations"):
		versionID := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/inAppPurchaseVersions/"), "/localizations")
		items := make([]string, 0)
		for _, id := range f.localizations[versionID] {
			items = append(items, `{"type":"inAppPurchaseLocalizations","id":"`+id+`","attributes":{"name":"Pro","locale":"en-US","description":"`+f.description+`"}}`)
		}
		return jsonHTTPResponse(http.StatusOK, `{"data":[`+strings.Join(items, ",")+`],"links":{}}`), nil
	}
	f.t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
	return nil, nil
}

func TestIAPSetupCreatesVersionAndVersionScopedLocalization(t *testing.T) {
	baseArgs := []string{"iap", "setup", "--app", "app-1", "--type", "NON_CONSUMABLE", "--reference-name", "Pro Lifetime", "--product-id", "lifetime", "--output", "json"}
	localizationArgs := []string{"--locale", "en-US", "--display-name", "Pro", "--description", "Lifetime access"}

	for _, tc := range []struct {
		name             string
		provisioned      bool
		args             []string
		wantVersionID    string
		wantLocalization bool
		wantStderr       string
	}{
		{name: "creates version without localization flags", wantVersionID: "ver-created"},
		{name: "localizes the created version", args: localizationArgs, wantVersionID: "ver-created", wantLocalization: true},
		{name: "reuses provisioned version", provisioned: true, args: localizationArgs, wantVersionID: "ver-existing", wantLocalization: true},
		{name: "warns about a missing description", args: localizationArgs[:4], wantVersionID: "ver-created", wantLocalization: true, wantStderr: "Warning: the en-US localization has no description, so the in-app purchase is not ready for review. Add one with `asc iap versions localizations update --localization-id loc-1 --description TEXT`.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			fake := &iapSetupVersionFake{t: t, provisioned: tc.provisioned, localizations: map[string][]string{}}
			asctest.SwapDefaultTransport(t, fake)

			stdout, stderr, err := runCommand(t, append(slices.Clone(baseArgs), tc.args...))
			if err != nil {
				t.Fatalf("run error: %v\nstderr=%s", err, stderr)
			}
			if stderr != tc.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, tc.wantStderr)
			}
			var result struct {
				iapSetupOutput
				VersionID string `json:"versionId"`
				Steps     []struct {
					Name   string `json:"name"`
					Status string `json:"status"`
					ID     string `json:"id"`
				} `json:"steps"`
			}
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
			}
			if len(fake.versions) != 1 || fake.versions[0] != tc.wantVersionID {
				t.Fatalf("versions after setup = %v, want [%s]", fake.versions, tc.wantVersionID)
			}
			if result.Status != "ok" || result.VersionID != tc.wantVersionID {
				t.Fatalf("status=%q versionId=%q, want ok and %q", result.Status, result.VersionID, tc.wantVersionID)
			}
			if len(result.Steps) < 2 || result.Steps[1].Name != "create_version" || result.Steps[1].Status != "completed" || result.Steps[1].ID != tc.wantVersionID {
				t.Fatalf("expected completed create_version step for %s after create_iap, got %+v", tc.wantVersionID, result.Steps)
			}
			gotLocalizations := fake.localizations[tc.wantVersionID]
			if tc.wantLocalization {
				if len(gotLocalizations) != 1 || result.LocalizationID != "loc-1" || fake.createdLocale != "en-US" {
					t.Fatalf("expected one en-US localization on %s reported as loc-1, got %v (receipt %q)", tc.wantVersionID, gotLocalizations, result.LocalizationID)
				}
				if result.Verification.LocalizationExists == nil || !*result.Verification.LocalizationExists {
					t.Fatalf("expected localization verified on the version, got %+v", result.Verification)
				}
			} else if len(gotLocalizations) != 0 || result.LocalizationID != "" {
				t.Fatalf("expected no localization, got %v (receipt %q)", gotLocalizations, result.LocalizationID)
			}
		})
	}
}

// iapSetupCatalogFake models one app's in-app purchase catalog with the
// resources setup creates, recording every write it receives.
type iapSetupCatalogFake struct {
	t      *testing.T
	writes []string

	iap           *asc.InAppPurchaseV2Attributes
	versionID     string
	localizations []asc.InAppPurchaseLocalizationAttributes

	availabilityID string
	availableInNew bool
	territories    []string
	catalog        []string

	priceScheduleID    string
	priceBaseTerritory string
	pricePointID       string
	priceID            string

	screenshotID       string
	screenshotName     string
	screenshotSize     int64
	screenshotChecksum string
	screenshotState    string
}

const iapSetupNotFoundBody = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`

func (f *iapSetupCatalogFake) RoundTrip(req *http.Request) (*http.Response, error) {
	f.t.Helper()
	path := req.URL.Path
	if req.Method != http.MethodGet {
		f.writes = append(f.writes, req.Method+" "+path)
	}
	switch {
	case req.Method == http.MethodGet && path == "/v1/apps/app-1/inAppPurchasesV2":
		if f.iap == nil || req.URL.Query().Get("filter[productId]") != f.iap.ProductID {
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		}
		return jsonHTTPResponse(http.StatusOK, `{"data":[`+strings.TrimSuffix(strings.TrimPrefix(f.iapJSON(), `{"data":`), "}")+`],"links":{}}`), nil
	case req.Method == http.MethodGet && path == "/v2/inAppPurchases/iap-1/iapPriceSchedule":
		if f.priceScheduleID == "" {
			return jsonHTTPResponse(http.StatusNotFound, iapSetupNotFoundBody), nil
		}
		return jsonHTTPResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"inAppPurchasePriceSchedules","id":%q,"relationships":{"baseTerritory":{"data":{"type":"territories","id":%q}}}},"included":[{"type":"inAppPurchasePrices","id":%q,"attributes":{"startDate":null,"manual":true},"relationships":{"territory":{"data":{"type":"territories","id":%q}},"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":%q}}}}]}`,
			f.priceScheduleID, f.priceBaseTerritory, f.priceID, f.priceBaseTerritory, f.pricePointID)), nil
	case req.Method == http.MethodPost && path == "/v2/inAppPurchases":
		var payload asc.InAppPurchaseV2CreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			f.t.Fatalf("decode create payload: %v", err)
		}
		attrs := payload.Data.Attributes
		f.iap = &asc.InAppPurchaseV2Attributes{Name: attrs.Name, ProductID: attrs.ProductID, InAppPurchaseType: attrs.InAppPurchaseType, FamilySharable: attrs.FamilySharable, ReviewNote: attrs.ReviewNote}
		return jsonHTTPResponse(http.StatusCreated, f.iapJSON()), nil
	case req.Method == http.MethodGet && path == "/v2/inAppPurchases/iap-1":
		return jsonHTTPResponse(http.StatusOK, f.iapJSON()), nil
	case req.Method == http.MethodGet && path == "/v2/inAppPurchases/iap-1/pricePoints":
		return jsonHTTPResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":"inAppPurchasePricePoints","id":%q,"attributes":{"customerPrice":"0.99","proceeds":"0.70"}},{"type":"inAppPurchasePricePoints","id":%q,"attributes":{"customerPrice":"1.99","proceeds":"1.40"}}],"links":{}}`,
			iapSetupPricePointID("10035"), iapSetupPricePointID("10036"))), nil
	case req.Method == http.MethodGet && path == "/v2/inAppPurchases/iap-1/versions":
		items := ""
		if f.versionID != "" {
			items = `{"type":"inAppPurchaseVersions","id":"` + f.versionID + `","attributes":{"version":1,"state":"PREPARE_FOR_SUBMISSION"}}`
		}
		return jsonHTTPResponse(http.StatusOK, `{"data":[`+items+`],"links":{}}`), nil
	case req.Method == http.MethodPost && path == "/v1/inAppPurchaseVersions":
		f.versionID = "ver-1"
		return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"inAppPurchaseVersions","id":"ver-1","attributes":{"version":1,"state":"PREPARE_FOR_SUBMISSION"}}}`), nil
	case req.Method == http.MethodPost && path == "/v2/inAppPurchaseLocalizations":
		var payload struct {
			Data struct {
				Attributes asc.InAppPurchaseLocalizationAttributes `json:"attributes"`
			} `json:"data"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			f.t.Fatalf("decode localization payload: %v", err)
		}
		f.localizations = append(f.localizations, payload.Data.Attributes)
		return jsonHTTPResponse(http.StatusCreated, f.localizationJSON(len(f.localizations)-1)), nil
	case req.Method == http.MethodGet && path == "/v1/inAppPurchaseVersions/"+f.versionID+"/localizations":
		items := make([]string, 0, len(f.localizations))
		for idx := range f.localizations {
			items = append(items, f.localizationJSON(idx))
		}
		return jsonHTTPResponse(http.StatusOK, `{"data":[`+strings.Join(items, ",")+`],"links":{}}`), nil
	case req.Method == http.MethodGet && path == "/v1/territories" && f.catalog != nil:
		items := make([]string, 0, len(f.catalog))
		for _, territory := range f.catalog {
			items = append(items, `{"type":"territories","id":"`+territory+`"}`)
		}
		return jsonHTTPResponse(http.StatusOK, `{"data":[`+strings.Join(items, ",")+`],"links":{}}`), nil
	case req.Method == http.MethodPost && path == "/v1/inAppPurchaseAvailabilities":
		var payload asc.InAppPurchaseAvailabilityCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			f.t.Fatalf("decode availability payload: %v", err)
		}
		f.availabilityID = "avail-1"
		f.availableInNew = payload.Data.Attributes.AvailableInNewTerritories
		f.territories = nil
		for _, territory := range payload.Data.Relationships.AvailableTerritories.Data {
			f.territories = append(f.territories, territory.ID)
		}
		return jsonHTTPResponse(http.StatusCreated, f.availabilityJSON()), nil
	case req.Method == http.MethodGet && path == "/v2/inAppPurchases/iap-1/inAppPurchaseAvailability":
		if f.availabilityID == "" {
			return jsonHTTPResponse(http.StatusNotFound, iapSetupNotFoundBody), nil
		}
		return jsonHTTPResponse(http.StatusOK, f.availabilityJSON()), nil
	case req.Method == http.MethodGet && path == "/v1/inAppPurchaseAvailabilities/"+f.availabilityID+"/availableTerritories":
		items := make([]string, 0, len(f.territories))
		for _, territory := range f.territories {
			items = append(items, `{"type":"territories","id":"`+territory+`"}`)
		}
		return jsonHTTPResponse(http.StatusOK, `{"data":[`+strings.Join(items, ",")+`],"links":{}}`), nil
	case req.Method == http.MethodPost && path == "/v1/inAppPurchaseAppStoreReviewScreenshots":
		var payload struct {
			Data struct {
				Attributes struct {
					FileName string `json:"fileName"`
					FileSize int64  `json:"fileSize"`
				} `json:"attributes"`
			} `json:"data"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			f.t.Fatalf("decode screenshot payload: %v", err)
		}
		f.screenshotID = "shot-1"
		f.screenshotName = payload.Data.Attributes.FileName
		f.screenshotSize = payload.Data.Attributes.FileSize
		f.screenshotChecksum = ""
		f.screenshotState = "AWAITING_UPLOAD"
		return jsonHTTPResponse(http.StatusCreated, f.screenshotJSON()), nil
	case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
	case req.Method == http.MethodPatch && path == "/v1/inAppPurchaseAppStoreReviewScreenshots/"+f.screenshotID:
		var payload asc.InAppPurchaseAppStoreReviewScreenshotUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			f.t.Fatalf("decode screenshot commit payload: %v", err)
		}
		if payload.Data.Attributes.SourceFileChecksum != nil {
			f.screenshotChecksum = *payload.Data.Attributes.SourceFileChecksum
		}
		f.screenshotState = "COMPLETE"
		return jsonHTTPResponse(http.StatusOK, f.screenshotJSON()), nil
	case req.Method == http.MethodGet && path == "/v1/inAppPurchaseAppStoreReviewScreenshots/"+f.screenshotID:
		return jsonHTTPResponse(http.StatusOK, f.screenshotJSON()), nil
	case req.Method == http.MethodGet && path == "/v2/inAppPurchases/iap-1/appStoreReviewScreenshot":
		if f.screenshotID == "" {
			return jsonHTTPResponse(http.StatusNotFound, iapSetupNotFoundBody), nil
		}
		return jsonHTTPResponse(http.StatusOK, f.screenshotJSON()), nil
	}
	f.t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
	return nil, nil
}

func (f *iapSetupCatalogFake) iapJSON() string {
	attrs, err := json.Marshal(f.iap)
	if err != nil {
		f.t.Fatalf("marshal iap: %v", err)
	}
	return `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":` + string(attrs) + `}}`
}

func (f *iapSetupCatalogFake) localizationJSON(idx int) string {
	attrs, err := json.Marshal(f.localizations[idx])
	if err != nil {
		f.t.Fatalf("marshal localization: %v", err)
	}
	return fmt.Sprintf(`{"type":"inAppPurchaseLocalizations","id":"loc-%d","attributes":%s}`, idx+1, attrs)
}

func (f *iapSetupCatalogFake) availabilityJSON() string {
	return fmt.Sprintf(`{"data":{"type":"inAppPurchaseAvailabilities","id":%q,"attributes":{"availableInNewTerritories":%t}}}`, f.availabilityID, f.availableInNew)
}

func (f *iapSetupCatalogFake) screenshotJSON() string {
	return fmt.Sprintf(`{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":%q,"attributes":{"fileName":%q,"fileSize":%d,"sourceFileChecksum":%q,"assetDeliveryState":{"state":%q},"uploadOperations":[{"method":"PUT","url":"https://upload.example.com/upload/%s","length":%d,"offset":0}]}}}`,
		f.screenshotID, f.screenshotName, f.screenshotSize, f.screenshotChecksum, f.screenshotState, f.screenshotID, f.screenshotSize)
}

type iapSetupAvailabilityOutput struct {
	iapSetupOutput
	AvailabilityID     string `json:"availabilityId"`
	ReviewScreenshotID string `json:"reviewScreenshotId"`
	Verification       struct {
		Status                   string   `json:"status"`
		AvailabilityVerified     *bool    `json:"availabilityVerified"`
		Territories              []string `json:"territories"`
		ReviewScreenshotVerified *bool    `json:"reviewScreenshotVerified"`
		ReviewScreenshotState    string   `json:"reviewScreenshotState"`
	} `json:"verification"`
}

func TestIAPSetupSetsAvailabilityAndUploadsReviewScreenshot(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	imagePath := filepath.Join(t.TempDir(), "review.png")
	writeReviewScreenshotPNG(t, imagePath)
	fake := &iapSetupCatalogFake{t: t}
	asctest.SwapDefaultTransport(t, fake)

	stdout, stderr, err := runCommand(t, []string{
		"iap", "setup", "--app", "app-1", "--type", "CONSUMABLE", "--reference-name", "Coins", "--product-id", "coins",
		"--territories", "US,Canada", "--available-in-new-territories", "--review-screenshot", imagePath, "--output", "json",
	})
	if err != nil {
		t.Fatalf("run error: %v\nstderr=%s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !slices.Equal(fake.territories, []string{"USA", "CAN"}) || !fake.availableInNew {
		t.Fatalf("availability = %v availableInNew=%t, want [USA CAN] and true", fake.territories, fake.availableInNew)
	}
	wantChecksum := fmt.Sprintf("%x", md5.Sum(reviewScreenshotPNG(t)))
	if fake.screenshotName != "review.png" || fake.screenshotSize != int64(len(reviewScreenshotPNG(t))) || fake.screenshotChecksum != wantChecksum {
		t.Fatalf("screenshot = %q/%d/%q, want review.png/%d/%q", fake.screenshotName, fake.screenshotSize, fake.screenshotChecksum, len(reviewScreenshotPNG(t)), wantChecksum)
	}

	var result iapSetupAvailabilityOutput
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" || result.AvailabilityID != "avail-1" || result.ReviewScreenshotID != "shot-1" {
		t.Fatalf("status=%q availabilityId=%q reviewScreenshotId=%q, want ok, avail-1, shot-1", result.Status, result.AvailabilityID, result.ReviewScreenshotID)
	}
	var stepNames []string
	for _, step := range result.Steps {
		stepNames = append(stepNames, step.Name+":"+step.Status)
	}
	wantSteps := []string{"create_iap:completed", "create_version:completed", "create_localization:skipped", "resolve_price_point:skipped", "create_price_schedule:skipped", "set_availability:completed", "upload_review_screenshot:completed", "verify_state:completed"}
	if !slices.Equal(stepNames, wantSteps) {
		t.Fatalf("steps = %v, want %v", stepNames, wantSteps)
	}
	verification := result.Verification
	if verification.Status != "verified" || verification.AvailabilityVerified == nil || !*verification.AvailabilityVerified || !slices.Equal(verification.Territories, []string{"CAN", "USA"}) {
		t.Fatalf("expected verified availability in CAN and USA, got %+v", verification)
	}
	if verification.ReviewScreenshotVerified == nil || !*verification.ReviewScreenshotVerified || verification.ReviewScreenshotState != "COMPLETE" {
		t.Fatalf("expected verified COMPLETE review screenshot, got %+v", verification)
	}
}

func TestIAPSetupRejectsBadReviewScreenshotBeforeAnyRequest(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	requests := failOnAnyRequest(t)

	path := filepath.Join(t.TempDir(), "missing.png")
	assertReviewScreenshotRejectedBeforeRequest(t, []string{
		"iap", "setup", "--app", "app-1", "--type", "CONSUMABLE", "--reference-name", "Coins", "--product-id", "coins",
		"--territories", "US", "--review-screenshot", path,
	}, requests, fmt.Sprintf("invalid --review-screenshot: lstat %s: no such file or directory", path))
}

// iapSetupPricePointID and iapSetupPriceID build price point and price IDs the
// way App Store Connect returns them: unpadded base64url JSON naming the tier.
func iapSetupPricePointID(tier string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(`{"s":"iap-1","t":"USA","p":"` + tier + `"}`))
}

func iapSetupPriceID(tier string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(`{"s":"iap-1","t":"USA","p":"` + tier + `","sd":0.0,"ed":0.0}`))
}

// newExistingIAPSetupCatalog returns a catalog whose in-app purchase "coins"
// already has everything existingIAPSetupArgs requests.
func newExistingIAPSetupCatalog(t *testing.T) *iapSetupCatalogFake {
	t.Helper()
	return &iapSetupCatalogFake{
		t:                  t,
		iap:                &asc.InAppPurchaseV2Attributes{Name: "Coins", ProductID: "coins", InAppPurchaseType: "CONSUMABLE", ReviewNote: "Buy from the shop"},
		versionID:          "ver-1",
		localizations:      []asc.InAppPurchaseLocalizationAttributes{{Locale: "en-US", Name: "Coins", Description: "A pile of coins"}},
		priceScheduleID:    "sched-1",
		priceBaseTerritory: "USA",
		pricePointID:       iapSetupPricePointID("10035"),
		priceID:            iapSetupPriceID("10035"),
		availabilityID:     "avail-1",
		availableInNew:     true,
		territories:        []string{"USA", "CAN", "GBR"},
		screenshotID:       "shot-1",
		screenshotName:     "review.png",
		screenshotSize:     int64(len(reviewScreenshotPNG(t))),
		screenshotChecksum: fmt.Sprintf("%x", md5.Sum(reviewScreenshotPNG(t))),
		screenshotState:    "COMPLETE",
	}
}

func existingIAPSetupArgs(t *testing.T) []string {
	t.Helper()
	imagePath := filepath.Join(t.TempDir(), "review.png")
	writeReviewScreenshotPNG(t, imagePath)
	return []string{
		"iap", "setup", "--app", "app-1", "--type", "CONSUMABLE", "--reference-name", "Coins", "--product-id", "coins", "--review-note", "Buy from the shop",
		"--locale", "en-US", "--display-name", "Coins", "--description", "A pile of coins",
		"--price-point-id", iapSetupPricePointID("10035"), "--base-territory", "USA",
		"--territories", "US,Canada", "--available-in-new-territories", "--review-screenshot", imagePath,
		"--no-verify", "--output", "json",
	}
}

func TestIAPSetupRerunReusesMatchingResourcesWithoutWrites(t *testing.T) {
	for _, tc := range []struct{ name, requestPricePointID string }{
		{name: "same price point", requestPricePointID: iapSetupPricePointID("10035")},
		{name: "same price copied from another in-app purchase", requestPricePointID: base64.RawURLEncoding.EncodeToString([]byte(`{"s":"iap-2","t":"USA","p":"10035"}`))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testIAPSetupRerunReusesMatchingResourcesWithoutWrites(t, tc.requestPricePointID)
		})
	}
}

// An older approved version with another display name comes first in the list,
// and the editable version is on the next page.
func TestIAPSetupRerunReconcilesTheNewestVersion(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	fake := newExistingIAPSetupCatalog(t)
	const versionsPath = "/v2/inAppPurchases/iap-1/versions"
	asctest.SwapDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == versionsPath && req.URL.Query().Get("cursor") == "":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"inAppPurchaseVersions","id":"ver-old","attributes":{"version":1,"state":"APPROVED"}}],"links":{"next":"https://api.appstoreconnect.apple.com`+versionsPath+`?cursor=2"}}`), nil
		case req.URL.Path == versionsPath:
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"inAppPurchaseVersions","id":"ver-1","attributes":{"version":2,"state":"PREPARE_FOR_SUBMISSION"}}],"links":{}}`), nil
		case req.URL.Path == "/v1/inAppPurchaseVersions/ver-old/localizations":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"inAppPurchaseLocalizations","id":"loc-old","attributes":{"name":"Old","locale":"en-US"}}],"links":{}}`), nil
		}
		return fake.RoundTrip(req)
	}))

	stdout, stderr, err := runCommand(t, existingIAPSetupArgs(t))
	if err != nil {
		t.Fatalf("run error: %v\nstderr=%s", err, stderr)
	}
	if !strings.Contains(stdout, `"versionId":"ver-1"`) || len(fake.writes) != 0 {
		t.Fatalf("expected ver-1 reused without writes, got writes %v and %s", fake.writes, stdout)
	}
}

func testIAPSetupRerunReusesMatchingResourcesWithoutWrites(t *testing.T, requestPricePointID string) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	fake := newExistingIAPSetupCatalog(t)
	asctest.SwapDefaultTransport(t, fake)
	args := existingIAPSetupArgs(t)
	args[slices.Index(args, "--price-point-id")+1] = requestPricePointID

	stdout, stderr, err := runCommand(t, args)
	if err != nil {
		t.Fatalf("run error: %v\nstderr=%s", err, stderr)
	}
	if len(fake.writes) != 0 {
		t.Fatalf("expected no writes for a matching re-run, got %v", fake.writes)
	}
	var result struct {
		iapSetupAvailabilityOutput
		LocalizationID  string `json:"localizationId"`
		PriceScheduleID string `json:"priceScheduleId"`
		Steps           []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			ID     string `json:"id"`
		} `json:"steps"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" || result.IAPID != "iap-1" || result.LocalizationID != "loc-1" || result.PriceScheduleID != "sched-1" || result.AvailabilityID != "avail-1" || result.ReviewScreenshotID != "shot-1" {
		t.Fatalf("expected the existing resource IDs, got %s", stdout)
	}
	var steps []string
	for _, step := range result.Steps {
		steps = append(steps, step.Name+":"+step.Status+":"+step.ID)
	}
	wantSteps := []string{
		"create_iap:completed:iap-1", "create_version:completed:ver-1", "create_localization:completed:loc-1", "resolve_price_point:completed:" + iapSetupPricePointID("10035"),
		"create_price_schedule:completed:sched-1", "set_availability:completed:avail-1", "upload_review_screenshot:completed:shot-1", "verify_state:skipped:",
	}
	if !slices.Equal(steps, wantSteps) {
		t.Fatalf("steps = %v, want %v", steps, wantSteps)
	}
}

// The suggested pricing commands name the product ID, because with --app a
// numeric resource ID can also be the product ID of another in-app purchase.
func TestIAPSetupRerunReportsConflictWithoutWrites(t *testing.T) {
	for _, tc := range []struct {
		name                string
		mutate              func(*iapSetupCatalogFake)
		requestPricePointID string
		args                []string
		failedStep          string
		wantViewPrices      bool
		wantError           string
	}{
		{name: "reference name", mutate: func(f *iapSetupCatalogFake) { f.iap.Name = "Gold" }, failedStep: "create_iap", wantError: "asc iap update --id iap-1 --ref-name"},
		{name: "localization description", mutate: func(f *iapSetupCatalogFake) { f.localizations[0].Description = "Old copy" }, failedStep: "create_localization", wantError: "asc iap versions localizations update --localization-id loc-1 --description"},
		{name: "price point", mutate: func(f *iapSetupCatalogFake) {
			f.pricePointID, f.priceID = iapSetupPricePointID("10036"), iapSetupPriceID("10036")
		}, failedStep: "create_price_schedule", wantError: "asc iap pricing schedules create --app app-1 --iap-id coins --base-territory TERRITORY --price PRICE"},
		{name: "price point from another in-app purchase at another price", requestPricePointID: base64.RawURLEncoding.EncodeToString([]byte(`{"s":"iap-2","t":"USA","p":"10036"}`)), failedStep: "create_price_schedule", wantError: "asc iap pricing schedules create --app app-1 --iap-id coins --base-territory TERRITORY --price PRICE"},
		{name: "price from a future date", args: []string{"--start-date", "2099-01-01"}, failedStep: "create_price_schedule", wantViewPrices: true, wantError: `asc iap pricing schedules create --app app-1 --iap-id coins --base-territory TERRITORY --prices "CURRENT_PRICE_POINT_ID::2099-01-01,NEW_PRICE_POINT_ID:2099-01-01"`},
		{name: "availability territory", mutate: func(f *iapSetupCatalogFake) { f.territories = []string{"USA"} }, failedStep: "set_availability", wantError: "asc iap pricing availability set --app app-1 --iap-id coins --territories TERRITORIES --available-in-new-territories=true`"},
		{name: "availability in all territories", mutate: func(f *iapSetupCatalogFake) { f.catalog = []string{"USA", "CAN", "JPN"} }, args: []string{"--all-territories"}, failedStep: "set_availability", wantError: "asc iap pricing availability set --app app-1 --iap-id coins --all-territories --available-in-new-territories=true`"},
		{name: "availability setting for new territories", args: []string{"--available-in-new-territories=false"}, failedStep: "set_availability", wantError: "asc iap pricing availability set --app app-1 --iap-id coins --territories TERRITORIES --available-in-new-territories=false`"},
		{name: "review screenshot checksum", mutate: func(f *iapSetupCatalogFake) { f.screenshotChecksum = "other" }, failedStep: "upload_review_screenshot", wantError: "asc iap review-screenshots delete --screenshot-id shot-1 --confirm"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			fake := newExistingIAPSetupCatalog(t)
			if tc.mutate != nil {
				tc.mutate(fake)
			}
			asctest.SwapDefaultTransport(t, fake)
			args := existingIAPSetupArgs(t)
			if tc.requestPricePointID != "" {
				args[slices.Index(args, "--price-point-id")+1] = tc.requestPricePointID
			}
			if slices.Contains(tc.args, "--all-territories") {
				i := slices.Index(args, "--territories")
				args = slices.Delete(args, i, i+2)
			}
			args = append(args, tc.args...)

			stdout, _, err := runCommand(t, args)
			if !errors.Is(err, asc.ErrConflict) {
				t.Fatalf("expected a conflict error, got %v", err)
			}
			if len(fake.writes) != 0 {
				t.Fatalf("expected no writes on conflict, got %v", fake.writes)
			}
			var result iapSetupOutput
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
			}
			if result.Status != "error" || result.FailedStep != tc.failedStep || !strings.Contains(result.Error, tc.wantError) {
				t.Fatalf("expected %s conflict naming %q, got status=%q failedStep=%q error=%q", tc.failedStep, tc.wantError, result.Status, result.FailedStep, result.Error)
			}
			if view := "asc iap pricing schedules view --app app-1 --iap-id coins --include manualPrices --manual-prices-limit 50 --price-fields startDate,endDate,inAppPurchasePricePoint,territory --output json`"; tc.wantViewPrices && !strings.Contains(result.Error, view) {
				t.Fatalf("error = %q, want it to show the price points with %q", result.Error, view)
			}
		})
	}
}

// Setup compares only what the caller gave, before it writes and when it
// verifies the result.
func TestIAPSetupRerunKeepsOptionsThatWereNotGiven(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	fake := newExistingIAPSetupCatalog(t)
	fake.iap.FamilySharable = true
	asctest.SwapDefaultTransport(t, fake)

	stdout, stderr, err := runCommand(t, []string{
		"iap", "setup", "--app", "app-1", "--type", "CONSUMABLE", "--reference-name", "Coins", "--product-id", "coins",
		"--locale", "en-US", "--display-name", "Coins", "--territories", "US", "--output", "json",
	})
	if err != nil {
		t.Fatalf("run error: %v\nstdout=%s\nstderr=%s", err, stdout, stderr)
	}
	if len(fake.writes) != 0 || !strings.Contains(stdout, `"localizationId":"loc-1"`) {
		t.Fatalf("writes = %v, stdout = %s", fake.writes, stdout)
	}
}

func TestIAPSetupRerunCreatesOnlyMissingAvailability(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	fake := &iapSetupCatalogFake{
		t:         t,
		iap:       &asc.InAppPurchaseV2Attributes{Name: "Coins", ProductID: "coins", InAppPurchaseType: "CONSUMABLE"},
		versionID: "ver-1",
	}
	asctest.SwapDefaultTransport(t, fake)

	stdout, stderr, err := runCommand(t, []string{
		"iap", "setup", "--app", "app-1", "--type", "CONSUMABLE", "--reference-name", "Coins", "--product-id", "coins",
		"--territories", "US", "--output", "json",
	})
	if err != nil {
		t.Fatalf("run error: %v\nstderr=%s", err, stderr)
	}
	if want := []string{"POST /v1/inAppPurchaseAvailabilities"}; !slices.Equal(fake.writes, want) {
		t.Fatalf("writes = %v, want %v", fake.writes, want)
	}
	var result iapSetupAvailabilityOutput
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" || result.IAPID != "iap-1" || result.AvailabilityID != "avail-1" || result.Verification.AvailabilityVerified == nil || !*result.Verification.AvailabilityVerified {
		t.Fatalf("expected verified new availability on the existing iap-1, got %s", stdout)
	}
}

// When the reply to the price schedule write is lost, setup reads the schedule
// back: it continues if the price is there and never sends the write again.
func TestIAPSetupSettlesALostPriceScheduleReply(t *testing.T) {
	for _, test := range []struct {
		applied   bool
		startDate string
		// replaced is another schedule saved in the meantime.
		replaced bool
	}{
		{applied: true},
		// App Store Connect returns a saved start date of today as null.
		{applied: true, startDate: "2026-03-10"},
		{applied: false},
		{applied: false, replaced: true},
	} {
		applied := test.applied
		t.Run(fmt.Sprintf("applied=%t start=%s replaced=%t", applied, test.startDate, test.replaced), func(t *testing.T) {
			t.Cleanup(setRootNow(func() time.Time { return time.Date(2026, 3, 10, 20, 0, 0, 0, time.UTC) }))
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			fake := newExistingIAPSetupCatalog(t)
			fake.priceScheduleID = ""
			writes := 0
			asctest.SwapDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if test.replaced && writes > 0 && req.URL.Path == "/v2/inAppPurchases/iap-1/iapPriceSchedule" {
					price := func(tier, dates string) string {
						return fmt.Sprintf(`{"type":"inAppPurchasePrices","id":%q,"attributes":{%s,"manual":true},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":%q}}}}`, iapSetupPriceID(tier), dates, iapSetupPricePointID(tier))
					}
					return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-2","relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}},"included":[`+
						price("10035", `"startDate":null,"endDate":"2026-03-11"`)+`,`+price("10036", `"startDate":"2026-03-11","endDate":null`)+`]}`), nil
				}
				if req.Method != http.MethodPost || req.URL.Path != "/v1/inAppPurchasePriceSchedules" {
					return fake.RoundTrip(req)
				}
				writes++
				if applied {
					fake.priceScheduleID = "sched-1"
				}
				return nil, context.DeadlineExceeded
			}))

			args := existingIAPSetupArgs(t)
			if test.startDate != "" {
				args = append(args, "--start-date", test.startDate)
			}
			stdout, _, err := runCommand(t, args)
			if writes != 1 {
				t.Fatalf("price schedule writes = %d, want 1", writes)
			}
			if _, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](err); unknown == applied || (err == nil) != applied {
				t.Fatalf("error = %v (unknown outcome: %t), want an unknown outcome only when the price is not there", err, unknown)
			}
			var result iapSetupOutput
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
			}
			if applied && (result.Status != "ok" || result.PriceScheduleID != "sched-1") {
				t.Fatalf("expected the applied schedule in the receipt, got %s", stdout)
			}
			if !applied && (result.Status != "error" || !strings.Contains(stdout, "read the current prices before retrying")) {
				t.Fatalf("expected advice to read the current prices, got %s", stdout)
			}
		})
	}
}

// A price that cannot be read back may change what customers pay, so setup must
// not report the schedule as confirmed.
func TestIAPSetupDoesNotConfirmAnUnreadablePrice(t *testing.T) {
	const unreadable = `{"type":"inAppPurchasePrices","id":"opaque-price","attributes":{"startDate":"2099-06-01","manual":true}}`
	for _, test := range []struct {
		name, startDate, failedStep string
		lostReply                   bool
	}{
		{name: "current price", failedStep: "verify_state"},
		{name: "scheduled price", startDate: "2099-01-01", failedStep: "verify_state"},
		{name: "lost reply", failedStep: "create_price_schedule", lostReply: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			fake := newExistingIAPSetupCatalog(t)
			fake.priceScheduleID = ""
			saved := fmt.Sprintf(`{"type":"inAppPurchasePrices","id":%q,"attributes":{"startDate":%q,"manual":true}}`, iapSetupPriceID("10035"), test.startDate)
			writes := 0
			asctest.SwapDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodPost && req.URL.Path == "/v1/inAppPurchasePriceSchedules":
					writes++
					if test.lostReply {
						return nil, context.DeadlineExceeded
					}
					return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1"}}`), nil
				case writes > 0 && req.URL.Path == "/v2/inAppPurchases/iap-1/iapPriceSchedule":
					return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1","relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}},"included":[`+saved+`,`+unreadable+`]}`), nil
				case req.URL.Path == "/v1/inAppPurchasePriceSchedules/sched-1/manualPrices":
					return jsonHTTPResponse(http.StatusOK, `{"data":[`+saved+`,`+unreadable+`],"links":{}}`), nil
				case req.URL.Path == "/v1/inAppPurchasePriceSchedules/sched-1/automaticPrices":
					return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
				}
				return fake.RoundTrip(req)
			}))

			args := slices.DeleteFunc(existingIAPSetupArgs(t), func(arg string) bool { return arg == "--no-verify" })
			if test.startDate != "" {
				args = append(args, "--start-date", test.startDate)
			}
			stdout, _, err := runCommand(t, args)
			if err == nil || writes != 1 {
				t.Fatalf("error = %v after %d writes, want an unconfirmed price after one write\nstdout=%s", err, writes, stdout)
			}
			var result iapSetupOutput
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
			}
			if result.Status != "error" || result.FailedStep != test.failedStep || !strings.Contains(result.Error, `"opaque-price"`) {
				t.Fatalf("status=%q failedStep=%q error=%q, want %s to name the unreadable price", result.Status, result.FailedStep, result.Error, test.failedStep)
			}
			want := "price schedule sched-1 is saved, but its prices could not be confirmed"
			if test.lostReply {
				want = "the price schedule may have been saved"
			}
			if !strings.Contains(result.Error, want) || result.Verification.PriceVerified != nil {
				t.Fatalf("error = %q priceVerified = %v, want %q", result.Error, result.Verification.PriceVerified, want)
			}
		})
	}
}

func TestIAPSetupRerunReusesAndVerifiesEquivalentValues(t *testing.T) {
	description := strings.Repeat("界", 50) + "👩‍🚀"
	for _, tc := range []struct {
		name   string
		mutate func(*iapSetupCatalogFake)
		locale string
	}{
		{name: "reference name with trailing space", mutate: func(f *iapSetupCatalogFake) { f.iap.Name = "Coins " }, locale: "en-US"},
		{name: "locale in different case", mutate: func(*iapSetupCatalogFake) {}, locale: "en-us"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			fake := &iapSetupCatalogFake{
				t:             t,
				iap:           &asc.InAppPurchaseV2Attributes{Name: "Coins", ProductID: "coins", InAppPurchaseType: "CONSUMABLE"},
				versionID:     "ver-1",
				localizations: []asc.InAppPurchaseLocalizationAttributes{{Locale: "en-US", Name: "Coins", Description: description}},
			}
			tc.mutate(fake)
			asctest.SwapDefaultTransport(t, fake)

			stdout, stderr, err := runCommand(t, []string{
				"iap", "setup", "--app", "app-1", "--type", "CONSUMABLE", "--reference-name", "Coins", "--product-id", "coins",
				"--locale", tc.locale, "--display-name", "Coins", "--description", description, "--output", "json",
			})
			if err != nil {
				t.Fatalf("run error: %v\nstdout=%s\nstderr=%s", err, stdout, stderr)
			}
			if len(fake.writes) != 0 {
				t.Fatalf("expected no writes, got %v", fake.writes)
			}
			var result struct {
				iapSetupOutput
				LocalizationID string `json:"localizationId"`
			}
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
			}
			if result.Status != "ok" || result.LocalizationID != "loc-1" {
				t.Fatalf("expected ok reusing loc-1, got %s", stdout)
			}
		})
	}
}

func TestIAPSetupAllTerritoriesUsesTerritoryCatalog(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	fake := &iapSetupCatalogFake{t: t, catalog: []string{"USA", "CAN", "JPN"}}
	asctest.SwapDefaultTransport(t, fake)

	stdout, stderr, err := runCommand(t, []string{
		"iap", "setup", "--app", "app-1", "--type", "CONSUMABLE", "--reference-name", "Coins", "--product-id", "coins",
		"--all-territories", "--available-in-new-territories", "--output", "json",
	})
	if err != nil {
		t.Fatalf("run error: %v\nstderr=%s", err, stderr)
	}
	if !slices.Equal(fake.territories, []string{"USA", "CAN", "JPN"}) || !fake.availableInNew {
		t.Fatalf("availability = %v availableInNew=%t, want [USA CAN JPN] and true", fake.territories, fake.availableInNew)
	}
	var result iapSetupAvailabilityOutput
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" || result.AvailabilityID != "avail-1" || result.Verification.AvailabilityVerified == nil || !*result.Verification.AvailabilityVerified || !slices.Equal(result.Verification.Territories, []string{"CAN", "JPN", "USA"}) {
		t.Fatalf("expected verified availability in every catalog territory, got status=%q availabilityId=%q verification=%+v", result.Status, result.AvailabilityID, result.Verification)
	}

	if _, stderr, err := runCommand(t, []string{
		"iap", "setup", "--app", "app-1", "--type", "CONSUMABLE", "--reference-name", "Coins", "--product-id", "coins",
		"--all-territories", "--available-in-new-territories", "--output", "json",
	}); err != nil {
		t.Fatalf("rerun error: %v\nstderr=%s", err, stderr)
	}
	if want := []string{"POST /v2/inAppPurchases", "POST /v1/inAppPurchaseVersions", "POST /v1/inAppPurchaseAvailabilities"}; !slices.Equal(fake.writes, want) {
		t.Fatalf("writes = %v, want %v (rerun must reuse the matching availability)", fake.writes, want)
	}
}

func TestIAPSetupAcceptsAFreePrice(t *testing.T) {
	freeID := iapSetupPricePointID("10000")
	for name, selector := range map[string][]string{
		"price":       {"--price", "0.00"},
		"price point": {"--price-point-id", freeID},
	} {
		t.Run(name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			fake := &iapSetupCatalogFake{t: t}
			asctest.SwapDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v2/inAppPurchases/iap-1/pricePoints" {
					return jsonHTTPResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":"inAppPurchasePricePoints","id":%q,"attributes":{"customerPrice":"0.0","proceeds":"0.0"}},{"type":"inAppPurchasePricePoints","id":%q,"attributes":{"customerPrice":"0.99","proceeds":"0.70"}}],"links":{}}`,
						freeID, iapSetupPricePointID("10035"))), nil
				}
				if req.Method == http.MethodPost && req.URL.Path == "/v1/inAppPurchasePriceSchedules" {
					body, err := io.ReadAll(req.Body)
					if err != nil || !strings.Contains(string(body), freeID) {
						t.Errorf("price schedule body = %s (%v), want price point %s", body, err, freeID)
					}
					fake.priceScheduleID, fake.priceBaseTerritory, fake.pricePointID, fake.priceID = "sched-1", "USA", freeID, iapSetupPriceID("10000")
					return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1"}}`), nil
				}
				return fake.RoundTrip(req)
			}))

			args := append([]string{"iap", "setup", "--app", "app-1", "--type", "CONSUMABLE", "--reference-name", "Coins", "--product-id", "coins", "--base-territory", "USA", "--output", "json"}, selector...)
			stdout, stderr, err := runCommand(t, args)
			if err != nil {
				t.Fatalf("run error: %v\nstderr=%s", err, stderr)
			}
			if fake.pricePointID != freeID || !strings.Contains(stdout, `"priceVerified":true`) {
				t.Fatalf("price point = %q, want %q; stdout = %s", fake.pricePointID, freeID, stdout)
			}
		})
	}
}
