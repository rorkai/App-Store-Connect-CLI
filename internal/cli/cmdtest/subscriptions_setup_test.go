package cmdtest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type subscriptionsSetupOutput struct {
	Status               string `json:"status"`
	GroupID              string `json:"groupId,omitempty"`
	GroupLocalizationID  string `json:"groupLocalizationId,omitempty"`
	SubscriptionID       string `json:"subscriptionId,omitempty"`
	LocalizationID       string `json:"localizationId,omitempty"`
	ReviewScreenshotID   string `json:"reviewScreenshotId,omitempty"`
	AvailabilityID       string `json:"availabilityId,omitempty"`
	ResolvedPricePointID string `json:"resolvedPricePointId,omitempty"`
	Error                string `json:"error,omitempty"`
	FailedStep           string `json:"failedStep,omitempty"`
	Verification         struct {
		Status                  string   `json:"status"`
		SubscriptionState       string   `json:"subscriptionState,omitempty"`
		GroupExists             *bool    `json:"groupExists,omitempty"`
		SubscriptionExists      bool     `json:"subscriptionExists,omitempty"`
		LocalizationExists      *bool    `json:"localizationExists,omitempty"`
		PriceVerified           *bool    `json:"priceVerified,omitempty"`
		AvailabilityVerified    *bool    `json:"availabilityVerified,omitempty"`
		PriceCoverageVerified   *bool    `json:"priceCoverageVerified,omitempty"`
		PricedTerritories       []string `json:"pricedTerritories,omitempty"`
		MissingPriceTerritories []string `json:"missingPriceTerritories,omitempty"`
		PriceTerritory          string   `json:"priceTerritory,omitempty"`
		CurrentPrice            *struct {
			Amount   string `json:"amount"`
			Currency string `json:"currency"`
		} `json:"currentPrice,omitempty"`
		ScheduledPrice *struct {
			Amount   string `json:"amount"`
			Currency string `json:"currency"`
		} `json:"scheduledPrice,omitempty"`
		ScheduledStartDate string `json:"scheduledStartDate,omitempty"`
	} `json:"verification,omitempty"`
	Steps []struct {
		Name    string `json:"name"`
		Status  string `json:"status"`
		Message string `json:"message,omitempty"`
	} `json:"steps"`
}

const subscriptionsSetupLegacyLocalizationWarning = "Warning: localization flags on `asc subscriptions setup` use deprecated v1 localization resources. Setup writes these localizations itself, so do not create them again after it succeeds.\n"

func TestSubscriptionsSetupValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name: "missing group target",
			args: []string{
				"subscriptions", "setup",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
			},
			wantErr: "one of --group-id or --group-reference-name is required",
		},
		{
			name: "group-id and group-reference-name mutually exclusive",
			args: []string{
				"subscriptions", "setup",
				"--app", "APP_ID",
				"--group-id", "GROUP_ID",
				"--group-reference-name", "Pro",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
			},
			wantErr: "--group-id and --group-reference-name are mutually exclusive",
		},
		{
			name: "missing app when creating group",
			args: []string{
				"subscriptions", "setup",
				"--group-reference-name", "Pro",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
			},
			wantErr: "--app is required when creating a new group",
		},
		{
			name: "missing display name when localization requested",
			args: []string{
				"subscriptions", "setup",
				"--group-id", "GROUP_ID",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
				"--locale", "en-US",
			},
			wantErr: "--display-name is required when localization flags are provided",
		},
		{
			name: "missing locale when localization requested",
			args: []string{
				"subscriptions", "setup",
				"--group-id", "GROUP_ID",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
				"--display-name", "Pro Monthly",
			},
			wantErr: "--locale is required when localization flags are provided",
		},
		{
			name: "missing price territory when pricing requested",
			args: []string{
				"subscriptions", "setup",
				"--group-id", "GROUP_ID",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
				"--price", "3.99",
			},
			wantErr: "--price-territory is required when pricing flags are provided",
		},
		{
			name: "missing pricing selector when pricing flags requested",
			args: []string{
				"subscriptions", "setup",
				"--group-id", "GROUP_ID",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
				"--price-territory", "USA",
			},
			wantErr: "one of --price-point-id, --tier, or --price is required when pricing flags are provided",
		},
		{
			name: "missing group display name when group localization requested",
			args: []string{
				"subscriptions", "setup",
				"--group-id", "GROUP_ID",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
				"--group-locale", "en-US",
			},
			wantErr: "--group-display-name is required when group localization flags are provided",
		},
		{
			name: "repair requires pricing",
			args: []string{
				"subscriptions", "setup",
				"--group-id", "GROUP_ID",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
				"--repair",
			},
			wantErr: "--repair requires pricing flags",
		},
		{
			name: "pricing selectors are mutually exclusive",
			args: []string{
				"subscriptions", "setup",
				"--group-id", "GROUP_ID",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
				"--price-territory", "USA",
				"--price", "3.99",
				"--price-point-id", "pp-1",
			},
			wantErr: "--price-point-id, --tier, and --price are mutually exclusive",
		},
		{
			name: "availability flag requires territories",
			args: []string{
				"subscriptions", "setup",
				"--group-id", "GROUP_ID",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
				"--available-in-new-territories",
			},
			wantErr: "--territories or --all-territories is required when availability flags are provided unless --price-territory can be used to derive availability",
		},
		{
			name: "territories with all territories",
			args: []string{
				"subscriptions", "setup",
				"--group-id", "GROUP_ID",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
				"--territories", "USA",
				"--all-territories",
			},
			wantErr: "--territories and --all-territories are mutually exclusive",
		},
		{
			name: "monthly commitment requires one year",
			args: []string{
				"subscriptions", "setup",
				"--group-id", "GROUP_ID",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
				"--subscription-period", "ONE_MONTH",
				"--enable-monthly-commitment",
			},
			wantErr: "--enable-monthly-commitment requires --subscription-period ONE_YEAR",
		},
		{
			name: "non-positive group level",
			args: []string{
				"subscriptions", "setup",
				"--group-id", "group-1",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
				"--group-level", "-1",
			},
			wantErr: "--group-level must be a positive integer",
		},
		{
			name: "price point from another territory",
			args: []string{
				"subscriptions", "setup",
				"--group-id", "group-1",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
				"--price-territory", "USA",
				"--price-point-id", base64.RawURLEncoding.EncodeToString([]byte(`{"s":"sub-1","t":"CAN","p":"10001"}`)),
			},
			wantErr: "--price-point-id is a CAN price point, but --price-territory is USA",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertUsageExit(t, test.args, test.wantErr)
		})
	}
}

func TestSubscriptionsSetupRejectsOverlongDescriptionBeforeRequests(t *testing.T) {
	registry := asctest.NewRegistry(t)
	args := []string{
		"subscriptions", "setup",
		"--group-id", "group-1",
		"--reference-name", "Pro Monthly",
		"--product-id", "com.example.pro.monthly",
		"--subscription-period", "ONE_MONTH",
		"--locale", "en-US",
		"--display-name", "Pro Monthly",
		"--description", strings.Repeat("x", 56),
	}
	assertUsageExitWithDeps(t, stubClient(t, registry), args, "--description must be at most 55 characters (got 56)")
	if got := registry.Requests(); len(got) != 0 {
		t.Fatalf("received %d API requests before validation", len(got))
	}
}

func TestSubscriptionsSetupCreateOnlySuccess(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/app-1/subscriptionGroups" {
				t.Fatalf("unexpected group lookup request: %s %s", req.Method, req.URL.String())
			}
			body := `{"data":[],"links":{"next":""}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 2:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptionGroups" {
				t.Fatalf("unexpected group create request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.SubscriptionGroupCreateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode group payload: %v", err)
			}
			if payload.Data.Attributes.ReferenceName != "Pro" {
				t.Fatalf("expected group reference Pro, got %q", payload.Data.Attributes.ReferenceName)
			}
			body := `{"data":{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}}}`
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 3:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptions" {
				t.Fatalf("unexpected subscription create request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.SubscriptionCreateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode subscription payload: %v", err)
			}
			if payload.Data.Relationships.Group.Data.ID != "group-1" {
				t.Fatalf("expected group-1 relationship, got %q", payload.Data.Relationships.Group.Data.ID)
			}
			if payload.Data.Attributes.Name != "Pro Monthly" || payload.Data.Attributes.ProductID != "com.example.pro.monthly" {
				t.Fatalf("unexpected subscription attrs: %+v", payload.Data.Attributes)
			}
			body := `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"READY_TO_SUBMIT","familySharable":false}}}`
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 4:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionGroups/group-1" {
				t.Fatalf("unexpected verify group request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 5:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1" {
				t.Fatalf("unexpected verify subscription request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"READY_TO_SUBMIT","familySharable":false}}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.Path)
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result subscriptionsSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "setup",
			"--app", "app-1",
			"--group-reference-name", "Pro",
			"--reference-name", "Pro Monthly",
			"--product-id", "com.example.pro.monthly",
			"--subscription-period", "ONE_MONTH",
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
	if requestCount != 5 {
		t.Fatalf("expected create and verify requests, got %d", requestCount)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" || result.GroupID != "group-1" || result.SubscriptionID != "sub-1" {
		t.Fatalf("unexpected create-only setup result: %+v", result)
	}
	if result.Verification.Status != "verified" || result.Verification.GroupExists == nil || !*result.Verification.GroupExists || !result.Verification.SubscriptionExists {
		t.Fatalf("expected verified group/subscription create-only result, got %+v", result.Verification)
	}
}

func TestSubscriptionsSetupRejectsAppleMissingMetadataState(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{"next":""}}`), nil
		case 2:
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"MISSING_METADATA"}}}`), nil
		case 3:
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}}}`), nil
		case 4:
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"MISSING_METADATA"}}}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	var result subscriptionsSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "setup",
			"--group-id", "group-1",
			"--reference-name", "Pro Monthly",
			"--product-id", "com.example.pro.monthly",
			"--subscription-period", "ONE_MONTH",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		err := root.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "MISSING_METADATA") {
			t.Fatalf("expected MISSING_METADATA failure, got %v", err)
		}
	})
	if want := "Error: subscriptions setup: verify_state: apple reports subscription state MISSING_METADATA after setup\nHint: Run asc validate subscriptions --app APP_ID to list the metadata Apple still needs, add it, and run the validation again.\n"; stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "error" || result.FailedStep != "verify_state" || result.Verification.Status != "failed" || result.Verification.SubscriptionState != "MISSING_METADATA" {
		t.Fatalf("expected truthful Apple state failure, got %+v", result)
	}
}

func TestSubscriptionsSetupVerifiesAllExistingAvailabilityPriceCoverage(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"READY_TO_SUBMIT"}}],"links":{"next":""}}`), nil
		case 2:
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}}}`), nil
		case 3:
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"READY_TO_SUBMIT"}}}`), nil
		case 4:
			if req.URL.Path != "/v1/subscriptions/sub-1/subscriptionAvailability" {
				t.Fatalf("unexpected availability request: %s", req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"availability-1","attributes":{"availableInNewTerritories":true}}}`), nil
		case 5:
			if req.URL.Path != "/v1/subscriptionAvailabilities/availability-1/availableTerritories" {
				t.Fatalf("unexpected availability territories request: %s", req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"CAN"}],"links":{"next":""}}`), nil
		case 6:
			if req.URL.Path != "/v1/subscriptions/sub-1/prices" || req.URL.Query().Get("filter[planType]") != "UPFRONT" {
				t.Fatalf("unexpected price coverage request: %s", req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-usa","attributes":{"planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-usa"}}}}],"links":{"next":""}}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	var result subscriptionsSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "setup",
			"--group-id", "group-1",
			"--reference-name", "Pro Monthly",
			"--product-id", "com.example.pro.monthly",
			"--subscription-period", "ONE_MONTH",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		err := root.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "CAN") {
			t.Fatalf("expected missing CAN price coverage failure, got %v", err)
		}
	})
	if want := "Error: subscriptions setup: verify_state: missing price coverage for enabled availability territories: CAN\n"; stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Verification.PriceCoverageVerified == nil || *result.Verification.PriceCoverageVerified || len(result.Verification.MissingPriceTerritories) != 1 || result.Verification.MissingPriceTerritories[0] != "CAN" {
		t.Fatalf("expected missing CAN coverage in verification, got %+v", result.Verification)
	}
}

func TestSubscriptionsSetupExistingGroupNoVerifySuccess(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionGroups/group-1/subscriptions" {
				t.Fatalf("unexpected subscription lookup request: %s %s", req.Method, req.URL.String())
			}
			if got := req.URL.Query().Get("filter[productId]"); got != "com.example.pro.monthly" {
				t.Fatalf("expected product ID lookup, got %q", got)
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{"next":""}}`), nil
		case 2:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptions" {
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.SubscriptionCreateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode subscription payload: %v", err)
			}
			if payload.Data.Relationships.Group.Data.ID != "group-1" {
				t.Fatalf("expected group-1 relationship, got %q", payload.Data.Relationships.Group.Data.ID)
			}
			body := `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"MISSING_METADATA"}}}`
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result subscriptionsSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "setup",
			"--group-id", "group-1",
			"--reference-name", "Pro Monthly",
			"--product-id", "com.example.pro.monthly",
			"--subscription-period", "ONE_MONTH",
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
	if requestCount != 2 {
		t.Fatalf("expected only subscription create request with --no-verify, got %d", requestCount)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" || result.GroupID != "group-1" || result.SubscriptionID != "sub-1" {
		t.Fatalf("unexpected existing-group no-verify result: %+v", result)
	}
	if result.Verification.Status != "skipped" {
		t.Fatalf("expected skipped verification with --no-verify, got %+v", result.Verification)
	}
}

func TestSubscriptionsSetupReusesExistingGroupSubscriptionAndLocalization(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		if req.Method == http.MethodPost {
			t.Fatalf("setup should not create existing resources, got POST %s", req.URL.Path)
		}
		switch requestCount {
		case 1:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/app-1/subscriptionGroups" {
				t.Fatalf("unexpected group lookup request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}}],"links":{"next":""}}`), nil
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionGroups/group-1/subscriptions" {
				t.Fatalf("unexpected subscription lookup request: %s %s", req.Method, req.URL.String())
			}
			if got := req.URL.Query().Get("filter[productId]"); got != "com.example.pro.monthly" {
				t.Fatalf("expected product ID lookup, got %q", got)
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"MISSING_METADATA"}}],"links":{"next":""}}`), nil
		case 3:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/subscriptionLocalizations" {
				t.Fatalf("unexpected localization lookup request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionLocalizations","id":"loc-1","attributes":{"name":"Pro Monthly","locale":"en-US","description":"All premium features."}}],"links":{"next":""}}`), nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result subscriptionsSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "setup",
			"--app", "app-1",
			"--group-reference-name", "Pro",
			"--reference-name", "Pro Monthly",
			"--product-id", "com.example.pro.monthly",
			"--subscription-period", "ONE_MONTH",
			"--locale", "en-US",
			"--display-name", "Pro Monthly",
			"--description", "All premium features.",
			"--no-verify",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != subscriptionsSetupLegacyLocalizationWarning {
		t.Fatalf("stderr = %q, want exact deprecation warning %q", stderr, subscriptionsSetupLegacyLocalizationWarning)
	}
	if requestCount != 3 {
		t.Fatalf("expected only lookup requests, got %d", requestCount)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" || result.GroupID != "group-1" || result.SubscriptionID != "sub-1" || result.LocalizationID != "loc-1" {
		t.Fatalf("unexpected reused setup result: %+v", result)
	}
	wantMessages := map[string]string{
		"ensure_group":        "used existing group",
		"create_subscription": "used existing subscription",
		"create_localization": "used existing localization",
	}
	seenMessages := map[string]bool{}
	for _, step := range result.Steps {
		if want, ok := wantMessages[step.Name]; ok && step.Message != want {
			t.Fatalf("expected %s message %q, got %q", step.Name, want, step.Message)
		}
		if _, ok := wantMessages[step.Name]; ok {
			seenMessages[step.Name] = true
		}
	}
	for name := range wantMessages {
		if !seenMessages[name] {
			t.Fatalf("expected reuse step %q in %+v", name, result.Steps)
		}
	}
}

func TestSubscriptionsSetupRejectsMismatchedExistingSubscription(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/app-1/subscriptionGroups" {
				t.Fatalf("unexpected group lookup request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}}],"links":{"next":""}}`), nil
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionGroups/group-1/subscriptions" {
				t.Fatalf("unexpected subscription lookup request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Old Name","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH"}}],"links":{"next":""}}`), nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "setup",
			"--app", "app-1",
			"--group-reference-name", "Pro",
			"--reference-name", "Pro Monthly",
			"--product-id", "com.example.pro.monthly",
			"--subscription-period", "ONE_MONTH",
			"--no-verify",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})
	if runErr == nil || !strings.Contains(runErr.Error(), "different reference name") {
		t.Fatalf("expected different reference name error, got %v", runErr)
	}
	if got := rootcmd.ExitCodeFromError(runErr); got != rootcmd.ExitConflict {
		t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.ExitConflict, runErr)
	}

	var result subscriptionsSetupOutput
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "error" || result.FailedStep != "create_subscription" {
		t.Fatalf("unexpected setup result: %+v", result)
	}
	if want := "Error: subscriptions setup: create_subscription: existing subscription \"sub-1\" has a different reference name; update it or choose a different product ID\n"; stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if requestCount != 2 {
		t.Fatalf("expected lookup requests only, got %d", requestCount)
	}
}

func TestSubscriptionsSetupRejectsMismatchedExistingSubscriptionFamilySharing(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionGroups/group-1/subscriptions" {
			t.Fatalf("unexpected subscription lookup request: %s %s", req.Method, req.URL.String())
		}
		return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","familySharable":true}}],"links":{"next":""}}`), nil
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "setup",
			"--group-id", "group-1",
			"--reference-name", "Pro Monthly",
			"--product-id", "com.example.pro.monthly",
			"--subscription-period", "ONE_MONTH",
			"--family-sharable=false",
			"--no-verify",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})
	if runErr == nil || !strings.Contains(runErr.Error(), "different family sharing setting") {
		t.Fatalf("expected different family sharing error, got %v", runErr)
	}

	var result subscriptionsSetupOutput
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "error" || result.FailedStep != "create_subscription" {
		t.Fatalf("unexpected setup result: %+v", result)
	}
	if want := "Error: subscriptions setup: create_subscription: existing subscription \"sub-1\" has a different family sharing setting: it is on, which cannot be undone; leave out --family-sharable=false or choose a different product ID\n"; stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if requestCount != 1 {
		t.Fatalf("expected only subscription lookup request, got %d", requestCount)
	}
}

func TestSubscriptionsSetupRejectsAmbiguousExistingGroupReference(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/app-1/subscriptionGroups" {
			t.Fatalf("unexpected group lookup request: %s %s", req.Method, req.URL.String())
		}
		return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}},{"type":"subscriptionGroups","id":"group-2","attributes":{"referenceName":"Pro"}}],"links":{"next":""}}`), nil
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "setup",
			"--app", "app-1",
			"--group-reference-name", "Pro",
			"--reference-name", "Pro Monthly",
			"--product-id", "com.example.pro.monthly",
			"--subscription-period", "ONE_MONTH",
			"--no-verify",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})
	if runErr == nil || !strings.Contains(runErr.Error(), "multiple subscription groups match reference name") {
		t.Fatalf("expected ambiguous group reference error, got %v", runErr)
	}

	var result subscriptionsSetupOutput
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "error" || result.FailedStep != "ensure_group" {
		t.Fatalf("unexpected setup result: %+v", result)
	}
	if want := "Error: subscriptions setup: ensure_group: multiple subscription groups match reference name \"Pro\"; pass --group-id to choose one\n"; stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if requestCount != 1 {
		t.Fatalf("expected only group lookup request, got %d", requestCount)
	}
}

func TestSubscriptionsSetupRejectsMismatchedExistingLocalization(t *testing.T) {
	tests := []struct {
		mismatch             string
		existingLocalization string
	}{
		{mismatch: "display name", existingLocalization: `{"data":[{"type":"subscriptionLocalizations","id":"loc-1","attributes":{"name":"Old Name","locale":"en-US","description":"All premium features."}}],"links":{"next":""}}`},
		{mismatch: "description", existingLocalization: `{"data":[{"type":"subscriptionLocalizations","id":"loc-1","attributes":{"name":"Pro Monthly","locale":"en-US","description":"Old description."}}],"links":{"next":""}}`},
	}

	for _, tt := range tests {
		t.Run(tt.mismatch, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			originalTransport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = originalTransport })

			requestCount := 0
			http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requestCount++
				switch requestCount {
				case 1:
					if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/app-1/subscriptionGroups" {
						t.Fatalf("unexpected group lookup request: %s %s", req.Method, req.URL.String())
					}
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}}],"links":{"next":""}}`), nil
				case 2:
					if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionGroups/group-1/subscriptions" {
						t.Fatalf("unexpected subscription lookup request: %s %s", req.Method, req.URL.String())
					}
					if got := req.URL.Query().Get("filter[productId]"); got != "com.example.pro.monthly" {
						t.Fatalf("expected product ID lookup, got %q", got)
					}
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH"}}],"links":{"next":""}}`), nil
				case 3:
					if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/subscriptionLocalizations" {
						t.Fatalf("unexpected localization lookup request: %s %s", req.Method, req.URL.String())
					}
					return jsonHTTPResponse(http.StatusOK, tt.existingLocalization), nil
				default:
					t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			})

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			var runErr error
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse([]string{
					"subscriptions", "setup",
					"--app", "app-1",
					"--group-reference-name", "Pro",
					"--reference-name", "Pro Monthly",
					"--product-id", "com.example.pro.monthly",
					"--subscription-period", "ONE_MONTH",
					"--locale", "en-US",
					"--display-name", "Pro Monthly",
					"--description", "All premium features.",
					"--no-verify",
					"--output", "json",
				}); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				runErr = root.Run(context.Background())
			})
			if runErr == nil || !strings.Contains(runErr.Error(), "different "+tt.mismatch) {
				t.Fatalf("expected different %s error, got %v", tt.mismatch, runErr)
			}

			var result subscriptionsSetupOutput
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
			}
			if result.Status != "error" || result.FailedStep != "create_localization" {
				t.Fatalf("unexpected setup result: %+v", result)
			}
			if want := subscriptionsSetupLegacyLocalizationWarning + "Error: subscriptions setup: create_localization: existing subscription localization \"loc-1\" has a different " + tt.mismatch + "; update it or choose a different locale\n"; stderr != want {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
			if requestCount != 3 {
				t.Fatalf("expected lookup requests only, got %d", requestCount)
			}
		})
	}
}

func TestSubscriptionsSetupReusesExistingPriceAndAvailability(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		if req.Method == http.MethodPost || req.Method == http.MethodPatch {
			t.Fatalf("setup rerun should not mutate matching existing state, got %s %s", req.Method, req.URL.Path)
		}
		switch requestCount {
		case 1:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionGroups/group-1/subscriptions" {
				t.Fatalf("unexpected subscription lookup request: %s %s", req.Method, req.URL.String())
			}
			if got := req.URL.Query().Get("filter[productId]"); got != "com.example.pro.monthly" {
				t.Fatalf("expected product ID lookup, got %q", got)
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH"}}],"links":{"next":""}}`), nil
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/prices" {
				t.Fatalf("unexpected price lookup request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-1","attributes":{"planType":"UPFRONT"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"price-point-1"}},"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{"next":""}}`), nil
		case 3:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/subscriptionAvailability" {
				t.Fatalf("unexpected availability lookup request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"availability-1","attributes":{"availableInNewTerritories":true}}}`), nil
		case 4:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionAvailabilities/availability-1/availableTerritories" {
				t.Fatalf("unexpected availability territories request: %s %s", req.Method, req.URL.String())
			}
			if got := req.URL.Query().Get("cursor"); got != "" {
				t.Fatalf("expected first availability territories page, got cursor %q", got)
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"territories","id":"CAN"}],"links":{"next":"/v1/subscriptionAvailabilities/availability-1/availableTerritories?cursor=page-2"}}`), nil
		case 5:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionAvailabilities/availability-1/availableTerritories" {
				t.Fatalf("unexpected availability territories page request: %s %s", req.Method, req.URL.String())
			}
			if got := req.URL.Query().Get("cursor"); got != "page-2" {
				t.Fatalf("expected second availability territories page, got cursor %q", got)
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA"}],"links":{"next":""}}`), nil
		case 6:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionPricePoints/price-point-1/equalizations" {
				t.Fatalf("unexpected equalizations request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case 7:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/prices" {
				t.Fatalf("unexpected price matrix read: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-1","attributes":{"planType":"UPFRONT"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"price-point-1"}},"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{"next":""}}`), nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result subscriptionsSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "setup",
			"--group-id", "group-1",
			"--reference-name", "Pro Monthly",
			"--product-id", "com.example.pro.monthly",
			"--subscription-period", "ONE_MONTH",
			"--price-point-id", "price-point-1",
			"--price-territory", "USA",
			"--available-in-new-territories",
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
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" || result.SubscriptionID != "sub-1" || result.AvailabilityID != "availability-1" {
		t.Fatalf("unexpected setup result: %+v", result)
	}
	wantMessages := map[string]string{
		"set_price":        "verified complete price matrix across 1 territories",
		"set_availability": "used existing availability",
	}
	for name, want := range wantMessages {
		found := false
		for _, step := range result.Steps {
			if step.Name == name {
				found = true
				if step.Message != want {
					t.Fatalf("expected %s message %q, got %q", name, want, step.Message)
				}
			}
		}
		if !found {
			t.Fatalf("expected step %q in %+v", name, result.Steps)
		}
	}
	if requestCount != 7 {
		t.Fatalf("expected lookup requests only, got %d", requestCount)
	}
}

// Setup compares only what the caller gave, before it writes and when it
// verifies the result.
func TestSubscriptionsSetupRerunKeepsOptionsThatWereNotGiven(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	const subscription = `{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro","productId":"com.example.pro","subscriptionPeriod":"ONE_MONTH","state":"READY_TO_SUBMIT","familySharable":true}}`
	client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/subscriptionGroups/group-1":
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}}}`), nil
		case "GET /v1/subscriptionGroups/group-1/subscriptions":
			return jsonHTTPResponse(http.StatusOK, `{"data":[`+subscription+`],"links":{"next":""}}`), nil
		case "GET /v1/subscriptions/sub-1":
			return jsonHTTPResponse(http.StatusOK, `{"data":`+subscription+`}`), nil
		case "GET /v1/subscriptions/sub-1/subscriptionLocalizations":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionLocalizations","id":"loc-1","attributes":{"locale":"en-US","name":"Pro","description":"All features"}}],"links":{"next":""}}`), nil
		case "GET /v1/subscriptions/sub-1/subscriptionAvailability":
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"availability-1","attributes":{"availableInNewTerritories":true}}}`), nil
		case "GET /v1/subscriptionAvailabilities/availability-1/availableTerritories":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA"}],"links":{"next":""}}`), nil
		case "GET /v1/subscriptions/sub-1/prices":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-1","attributes":{"planType":"UPFRONT"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"point-1"}},"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{"next":""}}`), nil
		default:
			return nil, fmt.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
		}
	}))
	args := []string{
		"subscriptions", "setup", "--group-id", "group-1", "--reference-name", "Pro", "--product-id", "com.example.pro",
		"--subscription-period", "ONE_MONTH", "--locale", "en-US", "--display-name", "Pro", "--territories", "US", "--output", "json",
	}
	stdout, stderr, code := runWithDeps(t, client, args...)
	if code != rootcmd.ExitSuccess || !strings.Contains(stdout, `"localizationId":"loc-1"`) || !strings.Contains(stdout, `"availabilityId":"availability-1"`) {
		t.Fatalf("exit=%d stdout=%s stderr=%q", code, stdout, stderr)
	}
}

// Apple lists prices per subscription, so setup learns that a price does not
// exist only after it created one. Its answer has to say how to go on.
func TestSubscriptionsSetupNamesTheNearestPricesAndTheMissingDescription(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("HOME", t.TempDir())
	client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/subscriptionGroups/group-1/subscriptions":
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{"next":""}}`), nil
		case "POST /v1/subscriptions":
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro","productId":"com.example.pro"}}}`), nil
		case "POST /v1/subscriptionLocalizations":
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptionLocalizations","id":"loc-1","attributes":{"name":"Pro","locale":"en-US"}}}`), nil
		case "GET /v1/subscriptions/sub-1/pricePoints":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"point-1","attributes":{"customerPrice":"4.99"}},{"type":"subscriptionPricePoints","id":"point-2","attributes":{"customerPrice":"5.99"}}],"links":{"next":""}}`), nil
		default:
			return nil, fmt.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
		}
	}))
	_, stderr, code := runWithDeps(t, client,
		"subscriptions", "setup", "--group-id", "group-1", "--reference-name", "Pro", "--product-id", "com.example.pro",
		"--subscription-period", "ONE_MONTH", "--locale", "en-US", "--display-name", "Pro", "--price", "5.50", "--price-territory", "USA", "--no-verify",
	)
	if code == rootcmd.ExitSuccess {
		t.Fatalf("a price that does not exist must fail; stderr=%q", stderr)
	}
	for _, want := range []string{"closest prices: 4.99, 5.99", "run the same setup again with an available price", "the en-US localization has no description"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	}
}

func TestSubscriptionsSetupMapsPricePointFromAnotherSubscription(t *testing.T) {
	subscriptionPricePointID := func(subscriptionID, tier string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(`{"s":"` + subscriptionID + `","t":"USA","p":"` + tier + `"}`))
	}
	ownPricePointID := subscriptionPricePointID("sub-1", "10001")
	tests := []struct {
		name    string
		tier    string
		wantErr string
	}{
		{name: "same tier", tier: "10001"},
		{name: "tier this subscription lacks", tier: "10999", wantErr: "--price-point-id belongs to subscription sub-2 and matches no USA price point of subscription sub-1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("HOME", t.TempDir())

			existingPrice := `{"data":[{"type":"subscriptionPrices","id":"price-1","attributes":{"planType":"UPFRONT"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"` + ownPricePointID + `"}},"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{"next":""}}`
			pricingRequests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				respond := func(body string) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, body)
				}
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionGroups/group-1/subscriptions":
					respond(`{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH"}}],"links":{"next":""}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/sub-1/pricePoints":
					respond(`{"data":[{"type":"subscriptionPricePoints","id":"` + ownPricePointID + `","attributes":{"customerPrice":"4.99","proceeds":"3.49"}}],"links":{"next":""}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/sub-1/prices":
					pricingRequests++
					respond(existingPrice)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/sub-1/subscriptionAvailability":
					respond(`{"data":{"type":"subscriptionAvailabilities","id":"availability-1","attributes":{"availableInNewTerritories":true}}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionAvailabilities/availability-1/availableTerritories":
					respond(`{"data":[{"type":"territories","id":"USA"}],"links":{"next":""}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPricePoints/"+ownPricePointID+"/equalizations":
					respond(`{"data":[],"links":{}}`)
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
				}
			}))
			t.Cleanup(server.Close)

			stdout, stderr, runErr := runRootWithDeps(t, stubServerClient(t, server),
				"subscriptions", "setup",
				"--group-id", "group-1",
				"--reference-name", "Pro Monthly",
				"--product-id", "com.example.pro.monthly",
				"--subscription-period", "ONE_MONTH",
				"--price-point-id", subscriptionPricePointID("sub-2", test.tier),
				"--price-territory", "USA",
				"--available-in-new-territories",
				"--no-verify",
				"--output", "json",
			)
			var result subscriptionsSetupOutput
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
			}
			if test.wantErr != "" {
				if runErr == nil || result.FailedStep != "resolve_price_point" || result.Error != test.wantErr || pricingRequests != 0 {
					t.Fatalf("expected resolve_price_point failure %q before pricing reads, err=%v result=%+v pricing reads=%d", test.wantErr, runErr, result, pricingRequests)
				}
				if diagnostic, ok := shared.DiagnosticFromError(runErr); !ok || diagnostic.Code != shared.DiagnosticInvalidInput || diagnostic.Parameter != "--price-point-id" {
					t.Fatalf("diagnostic = %+v, %v; want invalid_input on --price-point-id", diagnostic, ok)
				}
				return
			}
			if runErr != nil || stderr != "" || result.Status != "ok" || result.ResolvedPricePointID != ownPricePointID {
				t.Fatalf("expected setup to reuse this subscription's price point, err=%v stderr=%q result=%+v", runErr, stderr, result)
			}
		})
	}
}

func TestSubscriptionsSetupRepairReplacesMismatchedPrice(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[],"links":{}}`)
			return
		}
		requestCount++
		respond := func(status int, body string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
		switch requestCount {
		case 1:
			respond(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH"}}],"links":{"next":""}}`)
		case 2:
			respond(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-1","attributes":{"planType":"UPFRONT"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"old-price-point"}},"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{"next":""}}`)
		case 3:
			respond(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"availability-1","attributes":{"availableInNewTerritories":false}}}`)
		case 4:
			respond(http.StatusOK, `{"data":[{"type":"territories","id":"USA"}],"links":{"next":""}}`)
		case 5:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionPricePoints/price-point-1/equalizations" {
				t.Fatalf("expected repair equalizations GET, got %s %s", req.Method, req.URL.String())
			}
			respond(http.StatusOK, `{"data":[],"links":{}}`)
		case 6:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/prices" {
				t.Fatalf("expected repair state GET, got %s %s", req.Method, req.URL.String())
			}
			respond(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-1","attributes":{"planType":"UPFRONT"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"old-price-point"}},"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{"next":""}}`)
		case 7:
			if req.Method != http.MethodPatch || req.URL.Path != "/v1/subscriptions/sub-1" {
				t.Fatalf("expected repair matrix PATCH, got %s %s", req.Method, req.URL.String())
			}
			var payload asc.SubscriptionUpdateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode repair matrix payload: %v", err)
			}
			if len(payload.Included) != 1 || payload.Included[0].Attributes == nil || payload.Included[0].Attributes.PlanType != asc.SubscriptionPlanTypeUpfront {
				t.Fatalf("expected one UPFRONT repair matrix row, got %+v", payload.Included)
			}
			if payload.Included[0].Relationships.SubscriptionPricePoint.Data.ID != "price-point-1" {
				t.Fatalf("expected repair price point price-point-1, got %+v", payload.Included[0].Relationships.SubscriptionPricePoint.Data)
			}
			if payload.Included[0].Relationships.Territory == nil || payload.Included[0].Relationships.Territory.Data.ID != "USA" {
				t.Fatalf("expected repair territory USA, got %+v", payload.Included[0].Relationships.Territory)
			}
			respond(http.StatusOK, `{"data":{"type":"subscriptions","id":"sub-1"}}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	}))
	t.Cleanup(server.Close)

	var result subscriptionsSetupOutput
	stdout, _, err := runRootWithDeps(t, stubServerClient(t, server),
		"subscriptions", "setup",
		"--group-id", "group-1",
		"--reference-name", "Pro Monthly",
		"--product-id", "com.example.pro.monthly",
		"--subscription-period", "ONE_MONTH",
		"--price-point-id", "price-point-1",
		"--price-territory", "USA",
		"--repair",
		"--no-verify",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v", err)
	}
	foundRepair := false
	for _, step := range result.Steps {
		if step.Name == "set_price" && step.Message == "materialized complete price matrix across 1 territories" {
			foundRepair = true
		}
	}
	if !foundRepair {
		t.Fatalf("expected repair step, got %+v", result.Steps)
	}
}

func TestSubscriptionsSetupRejectsInitialPricePatchWhenExistingPricesMismatch(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		if req.Method == http.MethodPost || req.Method == http.MethodPatch {
			t.Fatalf("setup rerun should not mutate priced subscription with nonmatching price, got %s %s", req.Method, req.URL.Path)
		}
		switch requestCount {
		case 1:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionGroups/group-1/subscriptions" {
				t.Fatalf("unexpected subscription lookup request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH"}}],"links":{"next":""}}`), nil
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/prices" || req.URL.Query().Get("filter[planType]") != "MONTHLY,UPFRONT" {
				t.Fatalf("unexpected price lookup request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-1","attributes":{"planType":"MONTHLY"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"price-point-other"}},"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{"next":""}}`), nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	_, _ = captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "setup",
			"--group-id", "group-1",
			"--reference-name", "Pro Monthly",
			"--product-id", "com.example.pro.monthly",
			"--subscription-period", "ONE_MONTH",
			"--locale", "en-US",
			"--display-name", "Pro Monthly",
			"--description", "All premium features.",
			"--price-point-id", "price-point-1",
			"--price-territory", "USA",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		err := root.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "already has prices but none match") || !strings.Contains(err.Error(), "use asc subscriptions pricing prices set to") {
			t.Fatalf("expected existing prices mismatch error naming the prices set command, got %v", err)
		}
		if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitConflict {
			t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.ExitConflict, err)
		}
	})

	if requestCount != 2 {
		t.Fatalf("expected subscription and price lookup only, got %d requests", requestCount)
	}
}

// The app can come from ASC_APP_ID and not own the group. The result must not
// name it, and setup must still work with the group alone.
func TestSubscriptionsSetupNamesOnlyTheAppThatOwnsTheGroup(t *testing.T) {
	for _, tc := range []struct{ name, ownGroup, wantApp, wantStderr string }{
		{name: "owner", ownGroup: "22222222", wantApp: "1111111111"},
		{name: "another app", ownGroup: "33333333", wantStderr: `subscription group "22222222" does not belong to app "1111111111"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/apps/1111111111/subscriptionGroups":
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionGroups","id":"`+tc.ownGroup+`"}],"links":{}}`), nil
				case "GET /v1/subscriptionGroups/22222222/subscriptions":
					return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
				case "POST /v1/subscriptions":
					return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptions","id":"8000000001","attributes":{"name":"Pro","productId":"com.example.pro"}}}`), nil
				}
				return nil, fmt.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
			}))
			t.Setenv("ASC_APP_ID", "1111111111")
			stdout, stderr, code := runWithDeps(t, client,
				"subscriptions", "setup", "--group-id", "22222222", "--reference-name", "Pro", "--product-id", "com.example.pro",
				"--subscription-period", "ONE_MONTH", "--no-verify", "--output", "json",
			)
			var result struct {
				AppID          string `json:"appId"`
				SubscriptionID string `json:"subscriptionId"`
			}
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("exit=%d stdout=%s stderr=%q: %v", code, stdout, stderr, err)
			}
			if code != rootcmd.ExitSuccess || result.AppID != tc.wantApp || result.SubscriptionID != "8000000001" || !strings.Contains(stderr, tc.wantStderr) || (tc.wantStderr == "") != (stderr == "") {
				t.Fatalf("exit=%d stdout=%s stderr=%q", code, stdout, stderr)
			}
		})
	}
}

func TestSubscriptionsSetupStopsBeforeWritingWrongTarget(t *testing.T) {
	const existing = `{"data":[{"type":"subscriptions","id":"8000000001","attributes":{"name":"Pro","productId":"com.example.pro","subscriptionPeriod":"ONE_MONTH"}}],"links":{}}`
	price := func(id, attrs, point string) string {
		return fmt.Sprintf(`{"type":"subscriptionPrices","id":%q,"attributes":{%s"planType":"UPFRONT"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":%q}},"territory":{"data":{"type":"territories","id":"USA"}}}}`, id, attrs, point)
	}
	for _, tc := range []struct {
		name  string
		args  []string
		pages map[string]string
		want  string
	}{
		{
			name: "group of another app",
			args: []string{"--app", "1111111111"},
			pages: map[string]string{
				"/v1/apps/1111111111/subscriptionGroups": `{"data":[{"type":"subscriptionGroups","id":"33333333"}],"links":{}}`,
			},
			want: `subscription group "22222222" does not belong to app "1111111111"`,
		},
		{
			name: "requested price is only the preserved one",
			args: []string{"--price-point-id", "PP_OLD", "--price-territory", "USA"},
			pages: map[string]string{
				"/v1/subscriptionGroups/22222222/subscriptions": existing,
				"/v1/subscriptions/8000000001/prices":           `{"data":[` + price("1", `"preserved":true,`, "PP_OLD") + `,` + price("2", ``, "PP_NEW") + `],"links":{}}`,
			},
			want: "the matching price is no longer in effect",
		},
		{
			name: "requested price competes with another current one",
			args: []string{"--price-point-id", "PP_ONE", "--price-territory", "USA"},
			pages: map[string]string{
				"/v1/subscriptionGroups/22222222/subscriptions": existing,
				"/v1/subscriptions/8000000001/prices":           `{"data":[` + price("1", ``, "PP_ONE") + `,` + price("2", ``, "PP_TWO") + `],"links":{}}`,
			},
			want: "competes with another current price",
		},
		{
			name: "a price without its territory",
			args: []string{"--price-point-id", "PP_ONE", "--price-territory", "USA"},
			pages: map[string]string{
				"/v1/subscriptionGroups/22222222/subscriptions": existing,
				"/v1/subscriptions/8000000001/prices":           `{"data":[` + price("1", ``, "PP_ONE") + `,{"type":"subscriptionPrices","id":"unreadable-2","attributes":{"planType":"UPFRONT"}}],"links":{}}`,
			},
			want: "unreadable-2",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				body, ok := tc.pages[req.URL.Path]
				if req.Method != http.MethodGet || !ok {
					return nil, fmt.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				}
				return jsonHTTPResponse(http.StatusOK, body), nil
			}))
			args := append([]string{
				"subscriptions", "setup", "--group-id", "22222222", "--reference-name", "Pro",
				"--product-id", "com.example.pro", "--subscription-period", "ONE_MONTH", "--no-verify",
			}, tc.args...)
			_, stderr, code := runWithDeps(t, client, args...)
			if code == rootcmd.ExitSuccess || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit=%d stderr=%q, want %q", code, stderr, tc.want)
			}
		})
	}
}

func TestSubscriptionsSetupRejectsStaleExistingAvailabilityBeforeLocalization(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		if req.Method == http.MethodPost || req.Method == http.MethodPatch {
			t.Fatalf("setup rerun should not mutate before stale availability failure, got %s %s", req.Method, req.URL.Path)
		}
		switch requestCount {
		case 1:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionGroups/group-1/subscriptions" {
				t.Fatalf("unexpected subscription lookup request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","familySharable":false}}],"links":{"next":""}}`), nil
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/subscriptionAvailability" {
				t.Fatalf("unexpected availability lookup request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"availability-1","attributes":{"availableInNewTerritories":false}}}`), nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	_, _ = captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "setup",
			"--group-id", "group-1",
			"--reference-name", "Pro Monthly",
			"--product-id", "com.example.pro.monthly",
			"--subscription-period", "ONE_MONTH",
			"--locale", "en-US",
			"--display-name", "Pro Monthly",
			"--description", "All premium features.",
			"--available-in-new-territories",
			"--territories", "USA",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		err := root.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "already has availability") {
			t.Fatalf("expected stale availability error, got %v", err)
		}
		if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitConflict {
			t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.ExitConflict, err)
		}
	})

	if requestCount != 2 {
		t.Fatalf("expected subscription and availability lookup only, got %d requests", requestCount)
	}
}

func TestSubscriptionsSetupPricingAutoEnablesPriceTerritoryAvailability(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("HOME", t.TempDir())

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPricePoints/pp-nok-19/equalizations" {
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		}
		if req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/sub-1/prices" {
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		}
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/app-1/subscriptionGroups" {
				t.Fatalf("unexpected group lookup request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{"next":""}}`), nil
		case 2:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptionGroups" {
				t.Fatalf("unexpected group create request: %s %s", req.Method, req.URL.Path)
			}
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}}}`), nil
		case 3:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptions" {
				t.Fatalf("unexpected subscription create request: %s %s", req.Method, req.URL.Path)
			}
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"MISSING_METADATA"}}}`), nil
		case 4:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/pricePoints" {
				t.Fatalf("unexpected price-point lookup request: %s %s", req.Method, req.URL.String())
			}
			if got := req.URL.Query().Get("filter[territory]"); got != "NOR" {
				t.Fatalf("expected filter[territory]=NOR, got %q", got)
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"pp-nok-19","attributes":{"customerPrice":"19.00","proceeds":"14.00","proceedsYear2":"14.00"}}],"links":{"next":""}}`), nil
		case 5:
			if req.Method != http.MethodPatch || req.URL.Path != "/v1/subscriptions/sub-1" {
				t.Fatalf("unexpected initial price request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.SubscriptionUpdateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode initial price payload: %v", err)
			}
			if len(payload.Included) != 1 {
				t.Fatalf("expected one included price resource, got %d", len(payload.Included))
			}
			if payload.Included[0].Attributes == nil || payload.Included[0].Attributes.PlanType != asc.SubscriptionPlanTypeUpfront {
				t.Fatalf("expected UPFRONT initial price, got %+v", payload.Included[0].Attributes)
			}
			if payload.Included[0].Relationships.Territory == nil || payload.Included[0].Relationships.Territory.Data.ID != "NOR" {
				t.Fatalf("expected pricing territory NOR, got %+v", payload.Included[0].Relationships.Territory)
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"MISSING_METADATA"}}}`), nil
		case 6:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptionAvailabilities" {
				t.Fatalf("unexpected availability request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.SubscriptionAvailabilityCreateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode availability payload: %v", err)
			}
			if payload.Data.Relationships.Subscription.Data.ID != "sub-1" {
				t.Fatalf("expected availability to target sub-1, got %q", payload.Data.Relationships.Subscription.Data.ID)
			}
			if !payload.Data.Attributes.AvailableInNewTerritories {
				t.Fatalf("expected availableInNewTerritories true")
			}
			if len(payload.Data.Relationships.AvailableTerritories.Data) != 1 {
				t.Fatalf("expected one auto-enabled territory, got %+v", payload.Data.Relationships.AvailableTerritories.Data)
			}
			if got := payload.Data.Relationships.AvailableTerritories.Data[0].ID; got != "NOR" {
				t.Fatalf("expected auto-enabled territory NOR, got %q", got)
			}
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`), nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result subscriptionsSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "setup",
			"--app", "app-1",
			"--group-reference-name", "Pro",
			"--reference-name", "Pro Monthly",
			"--product-id", "com.example.pro.monthly",
			"--subscription-period", "ONE_MONTH",
			"--price", "19",
			"--price-territory", "Norway",
			"--available-in-new-territories",
			"--no-verify",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if !strings.Contains(stderr, "available only in NOR") || !strings.Contains(stderr, "asc subscriptions pricing availability edit --app app-1 --subscription-id sub-1 --all-territories\n") || strings.Count(stderr, "\n") != 1 {
		t.Fatalf("stderr = %q, want one note about the only territory", stderr)
	}
	if requestCount != 6 {
		t.Fatalf("expected create, price, and auto-availability requests, got %d", requestCount)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" || result.AvailabilityID != "avail-1" || result.ResolvedPricePointID != "pp-nok-19" {
		t.Fatalf("unexpected pricing auto-availability result: %+v", result)
	}
	foundAutoAvailabilityMessage := false
	for _, step := range result.Steps {
		if step.Name != "set_availability" {
			continue
		}
		if !strings.Contains(step.Message, `auto-enabled pricing territory "NOR"`) {
			t.Fatalf("expected auto-availability step message, got %q", step.Message)
		}
		foundAutoAvailabilityMessage = true
	}
	if !foundAutoAvailabilityMessage {
		t.Fatalf("expected set_availability step with auto-enabled pricing territory message, got %+v", result.Steps)
	}
	if result.Verification.Status != "skipped" {
		t.Fatalf("expected skipped verification with --no-verify, got %+v", result.Verification)
	}
}

func TestSubscriptionsSetupCreateLocalizationPricingAndAvailabilitySuccess(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("HOME", t.TempDir())

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	coveragePriceReads := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers" {
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		}
		if req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPricePoints/pp-399/equalizations" {
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"pp-can-399","attributes":{"customerPrice":"5.49"},"relationships":{"territory":{"data":{"type":"territories","id":"CAN"}}}}],"links":{"next":""}}`), nil
		}
		if req.Method == http.MethodPatch && req.URL.Path == "/v1/subscriptions/sub-1" && coveragePriceReads > 0 {
			var payload asc.SubscriptionUpdateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode CAN starting price payload: %v", err)
			}
			if len(payload.Included) != 2 {
				t.Fatalf("expected complete USA/CAN matrix, got %+v", payload.Included)
			}
			for _, included := range payload.Included {
				if included.Attributes == nil || included.Attributes.PlanType != asc.SubscriptionPlanTypeUpfront {
					t.Fatalf("expected each matrix row to include UPFRONT planType, got %+v", included.Attributes)
				}
			}
			requestCount++ // replace the historical single-price PATCH slot
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"state":"MISSING_METADATA"}}}`), nil
		}
		if req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/sub-1/prices" && req.URL.Query().Get("filter[planType]") == "UPFRONT" && req.URL.Query().Get("filter[territory]") == "" {
			coveragePriceReads++
			canada := ""
			if coveragePriceReads > 1 {
				canada = `,{"type":"subscriptionPrices","id":"price-can","attributes":{"startDate":"2026-03-01","planType":"UPFRONT"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-can-399"}},"territory":{"data":{"type":"territories","id":"CAN"}}}}`
			}
			body := `{"data":[{"type":"subscriptionPrices","id":"price-usa","attributes":{"startDate":"2026-03-01","planType":"UPFRONT"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-399"}},"territory":{"data":{"type":"territories","id":"USA"}}}}` + canada + `],"links":{"next":""}}`
			return jsonHTTPResponse(http.StatusOK, body), nil
		}
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/app-1/subscriptionGroups" {
				t.Fatalf("unexpected group lookup request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{"next":""}}`), nil
		case 2:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptionGroups" {
				t.Fatalf("unexpected group create request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}}}`
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 3:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptions" {
				t.Fatalf("unexpected subscription create request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.SubscriptionCreateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode subscription payload: %v", err)
			}
			if payload.Data.Relationships.Group.Data.ID != "group-1" {
				t.Fatalf("expected group-1 relationship, got %q", payload.Data.Relationships.Group.Data.ID)
			}
			if payload.Data.Attributes.Name != "Pro Monthly" || payload.Data.Attributes.ProductID != "com.example.pro.monthly" {
				t.Fatalf("unexpected subscription attrs: %+v", payload.Data.Attributes)
			}
			if payload.Data.Attributes.SubscriptionPeriod != "ONE_MONTH" {
				t.Fatalf("expected subscription period ONE_MONTH, got %q", payload.Data.Attributes.SubscriptionPeriod)
			}
			if payload.Data.Attributes.FamilySharable == nil || !*payload.Data.Attributes.FamilySharable {
				t.Fatalf("expected family-sharable true")
			}
			body := `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"MISSING_METADATA","familySharable":true}}}`
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 4:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptionLocalizations" {
				t.Fatalf("unexpected localization request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.SubscriptionLocalizationCreateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode localization payload: %v", err)
			}
			if payload.Data.Relationships.Subscription.Data.ID != "sub-1" {
				t.Fatalf("expected localization to target sub-1, got %q", payload.Data.Relationships.Subscription.Data.ID)
			}
			if payload.Data.Attributes.Name != "Pro Monthly" || payload.Data.Attributes.Locale != "en-US" || payload.Data.Attributes.Description != "All premium features." {
				t.Fatalf("unexpected localization attrs: %+v", payload.Data.Attributes)
			}
			body := `{"data":{"type":"subscriptionLocalizations","id":"loc-1","attributes":{"name":"Pro Monthly","locale":"en-US","description":"All premium features."}}}`
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 5:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/pricePoints" {
				t.Fatalf("unexpected price-point lookup request: %s %s", req.Method, req.URL.String())
			}
			if req.URL.Query().Get("filter[territory]") != "USA" {
				t.Fatalf("expected USA territory filter, got %q", req.URL.Query().Get("filter[territory]"))
			}
			body := `{"data":[
				{"type":"subscriptionPricePoints","id":"pp-199","attributes":{"customerPrice":"1.99","proceeds":"1.39","proceedsYear2":"1.39"}},
				{"type":"subscriptionPricePoints","id":"pp-399","attributes":{"customerPrice":"3.99","proceeds":"3.39","proceedsYear2":"3.39"}}
			],"links":{"next":""}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 6:
			if req.Method != http.MethodPatch || req.URL.Path != "/v1/subscriptions/sub-1" {
				t.Fatalf("unexpected initial price request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.SubscriptionUpdateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode initial price payload: %v", err)
			}
			if len(payload.Included) != 1 || payload.Included[0].Relationships.SubscriptionPricePoint.Data.ID != "pp-399" {
				t.Fatalf("expected resolved price point pp-399, got %+v", payload.Included)
			}
			if payload.Included[0].Attributes == nil || payload.Included[0].Attributes.PlanType != asc.SubscriptionPlanTypeUpfront {
				t.Fatalf("expected UPFRONT initial price, got %+v", payload.Included[0].Attributes)
			}
			body := `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"MISSING_METADATA","familySharable":true}}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 7:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptionAvailabilities" {
				t.Fatalf("unexpected availability request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.SubscriptionAvailabilityCreateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode availability payload: %v", err)
			}
			if payload.Data.Relationships.Subscription.Data.ID != "sub-1" {
				t.Fatalf("expected availability to target sub-1, got %q", payload.Data.Relationships.Subscription.Data.ID)
			}
			if payload.Data.Attributes.AvailableInNewTerritories {
				t.Fatalf("expected availableInNewTerritories false")
			}
			if len(payload.Data.Relationships.AvailableTerritories.Data) != 2 {
				t.Fatalf("expected two availability territories, got %+v", payload.Data.Relationships.AvailableTerritories.Data)
			}
			body := `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":false}}}`
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 8:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionGroups/group-1" {
				t.Fatalf("unexpected verify group request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 9:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1" {
				t.Fatalf("unexpected verify subscription request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"READY_TO_SUBMIT","familySharable":true}}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 10:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/subscriptionLocalizations" {
				t.Fatalf("unexpected verify localizations request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":[{"type":"subscriptionLocalizations","id":"loc-1","attributes":{"name":"Pro Monthly","locale":"en-US","description":"All premium features."}}],"links":{"next":""}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 11:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/prices" {
				t.Fatalf("unexpected verify pricing request: %s %s", req.Method, req.URL.String())
			}
			body := `{
				"data":[{"type":"subscriptionPrices","id":"price-1","attributes":{"startDate":"2026-03-01"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-399"}},"territory":{"data":{"type":"territories","id":"USA"}}}}],
				"included":[
					{"type":"subscriptionPricePoints","id":"pp-399","attributes":{"customerPrice":"3.99","proceeds":"3.39","proceedsYear2":"3.39"}},
					{"type":"territories","id":"USA","attributes":{"currency":"USD"}}
				],
				"links":{"next":""}
			}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 12:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/subscriptionAvailability" {
				t.Fatalf("unexpected verify availability request: %s %s", req.Method, req.URL.Path)
			}
			body := `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":false}}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		case 13:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionAvailabilities/avail-1/availableTerritories" {
				t.Fatalf("unexpected verify availability territories request: %s %s", req.Method, req.URL.String())
			}
			body := `{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"CAN"}],"links":{"next":""}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var result subscriptionsSetupOutput
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "setup",
			"--app", "app-1",
			"--group-reference-name", "Pro",
			"--reference-name", "Pro Monthly",
			"--product-id", "com.example.pro.monthly",
			"--subscription-period", "ONE_MONTH",
			"--family-sharable",
			"--available-in-new-territories", "false",
			"--locale", "en-US",
			"--display-name", "Pro Monthly",
			"--description", "All premium features.",
			"--price", "3.99",
			"--price-territory", "USA",
			"--start-date", "2026-03-01",
			"--territories", "USA,CAN",
			"--refresh",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != subscriptionsSetupLegacyLocalizationWarning {
		t.Fatalf("stderr = %q, want exact deprecation warning %q", stderr, subscriptionsSetupLegacyLocalizationWarning)
	}
	if requestCount != 13 {
		t.Fatalf("expected full create and verify flow, got %d requests", requestCount)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	if result.Status != "ok" || result.GroupID != "group-1" || result.SubscriptionID != "sub-1" || result.LocalizationID != "loc-1" || result.AvailabilityID != "avail-1" || result.ResolvedPricePointID != "pp-399" {
		t.Fatalf("unexpected full setup result: %+v", result)
	}
	if result.Verification.Status != "verified" || result.Verification.GroupExists == nil || !*result.Verification.GroupExists || !result.Verification.SubscriptionExists {
		t.Fatalf("expected verified group/subscription state, got %+v", result.Verification)
	}
	if result.Verification.LocalizationExists == nil || !*result.Verification.LocalizationExists {
		t.Fatalf("expected localization verification, got %+v", result.Verification)
	}
	if result.Verification.PriceVerified == nil || !*result.Verification.PriceVerified {
		t.Fatalf("expected price verification, got %+v", result.Verification)
	}
	if result.Verification.AvailabilityVerified == nil || !*result.Verification.AvailabilityVerified {
		t.Fatalf("expected availability verification, got %+v", result.Verification)
	}
	if result.Verification.SubscriptionState != "READY_TO_SUBMIT" {
		t.Fatalf("expected Apple state READY_TO_SUBMIT, got %+v", result.Verification)
	}
	if result.Verification.PriceCoverageVerified == nil || !*result.Verification.PriceCoverageVerified || len(result.Verification.MissingPriceTerritories) != 0 {
		t.Fatalf("expected complete price coverage, got %+v", result.Verification)
	}
	if result.Verification.CurrentPrice == nil || result.Verification.CurrentPrice.Amount != "3.99" || result.Verification.CurrentPrice.Currency != "USD" {
		t.Fatalf("expected verified current price 3.99 USD, got %+v", result.Verification.CurrentPrice)
	}
}

func TestSubscriptionsSetupNormalizesTerritories(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("HOME", t.TempDir())

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPricePoints/pp-399/equalizations" {
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"pp-fra-399","attributes":{"customerPrice":"3.99"},"relationships":{"territory":{"data":{"type":"territories","id":"FRA"}}}}],"links":{}}`), nil
		}
		if req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/sub-1/prices" {
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		}
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/app-1/subscriptionGroups" {
				t.Fatalf("unexpected group lookup request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{"next":""}}`), nil
		case 2:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptionGroups" {
				t.Fatalf("unexpected group create request: %s %s", req.Method, req.URL.Path)
			}
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}}}`), nil
		case 3:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptions" {
				t.Fatalf("unexpected subscription create request: %s %s", req.Method, req.URL.Path)
			}
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"MISSING_METADATA"}}}`), nil
		case 4:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/pricePoints" {
				t.Fatalf("unexpected price-point lookup request: %s %s", req.Method, req.URL.String())
			}
			if got := req.URL.Query().Get("filter[territory]"); got != "USA" {
				t.Fatalf("expected normalized filter[territory]=USA, got %q", got)
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"pp-399","attributes":{"customerPrice":"3.99","proceeds":"3.39","proceedsYear2":"3.39"}}],"links":{"next":""}}`), nil
		case 5:
			if req.Method != http.MethodPatch || req.URL.Path != "/v1/subscriptions/sub-1" {
				t.Fatalf("unexpected initial price request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.SubscriptionUpdateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode full price matrix: %v", err)
			}
			if len(payload.Included) != 2 {
				t.Fatalf("expected USA/FRA price matrix, got %+v", payload.Included)
			}
			requestCount = 8
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"MISSING_METADATA"}}}`), nil
		case 6:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionPricePoints/pp-399/equalizations" {
				t.Fatalf("unexpected equalizations request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"pp-fra-399","attributes":{"customerPrice":"3.99"},"relationships":{"territory":{"data":{"type":"territories","id":"FRA"}}}}],"links":{"next":""}}`), nil
		case 7:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/prices" {
				t.Fatalf("unexpected price coverage request: %s %s", req.Method, req.URL.String())
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-usa","attributes":{"planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-399"}}}}],"links":{"next":""}}`), nil
		case 8:
			if req.Method != http.MethodPatch || req.URL.Path != "/v1/subscriptions/sub-1" {
				t.Fatalf("unexpected FRA starting price request: %s %s", req.Method, req.URL.String())
			}
			var payload asc.SubscriptionUpdateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode FRA starting price payload: %v", err)
			}
			if len(payload.Included) != 1 || payload.Included[0].Relationships.Territory == nil || payload.Included[0].Relationships.Territory.Data.ID != "FRA" || payload.Included[0].Relationships.SubscriptionPricePoint.Data.ID != "pp-fra-399" {
				t.Fatalf("unexpected FRA starting price payload: %+v", payload.Included)
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"state":"MISSING_METADATA"}}}`), nil
		case 9:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptionAvailabilities" {
				t.Fatalf("unexpected availability request: %s %s", req.Method, req.URL.Path)
			}
			var payload asc.SubscriptionAvailabilityCreateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode availability payload: %v", err)
			}
			if len(payload.Data.Relationships.AvailableTerritories.Data) != 2 {
				t.Fatalf("expected two availability territories, got %+v", payload.Data.Relationships.AvailableTerritories.Data)
			}
			if got := payload.Data.Relationships.AvailableTerritories.Data[0].ID; got != "USA" {
				t.Fatalf("expected first territory USA, got %q", got)
			}
			if got := payload.Data.Relationships.AvailableTerritories.Data[1].ID; got != "FRA" {
				t.Fatalf("expected second territory FRA, got %q", got)
			}
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":false}}}`), nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	if err := root.Parse([]string{
		"subscriptions", "setup",
		"--app", "app-1",
		"--group-reference-name", "Pro",
		"--reference-name", "Pro Monthly",
		"--product-id", "com.example.pro.monthly",
		"--subscription-period", "ONE_MONTH",
		"--price", "3.99",
		"--price-territory", "United States",
		"--territories", "US,France",
		"--no-verify",
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if err := root.Run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
	if requestCount != 9 {
		t.Fatalf("expected 9 setup requests, got %d", requestCount)
	}
}

func TestSubscriptionsSetupRecoversFromAmbiguousPricePatchFailures(t *testing.T) {
	for _, mode := range []subscriptionsSetupPriceFailureMode{
		subscriptionsSetupPriceFailureAppliedEOF,
		subscriptionsSetupPriceFailureAppliedDelayedEOF,
		subscriptionsSetupPriceFailureApplied5xx,
		subscriptionsSetupPriceFailureUnappliedEOF,
		subscriptionsSetupPriceFailureDeterministic,
		subscriptionsSetupPriceFailureVerification,
		subscriptionsSetupPriceFailureForcedRepairUnchanged,
	} {
		t.Run(string(mode), func(t *testing.T) {
			runSubscriptionsSetupPriceFailureCase(t, mode)
		})
	}
}

type subscriptionsSetupPriceFailureMode string

const (
	subscriptionsSetupPriceFailureAppliedEOF            subscriptionsSetupPriceFailureMode = "applied-eof"
	subscriptionsSetupPriceFailureAppliedDelayedEOF     subscriptionsSetupPriceFailureMode = "applied-delayed-eof"
	subscriptionsSetupPriceFailureApplied5xx            subscriptionsSetupPriceFailureMode = "applied-5xx"
	subscriptionsSetupPriceFailureUnappliedEOF          subscriptionsSetupPriceFailureMode = "unapplied-eof"
	subscriptionsSetupPriceFailureDeterministic         subscriptionsSetupPriceFailureMode = "deterministic"
	subscriptionsSetupPriceFailureVerification          subscriptionsSetupPriceFailureMode = "verification"
	subscriptionsSetupPriceFailureForcedRepairUnchanged subscriptionsSetupPriceFailureMode = "forced-repair-unchanged"
)

func runSubscriptionsSetupPriceFailureCase(t *testing.T, mode subscriptionsSetupPriceFailureMode) {
	t.Helper()
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")

	patchAttempts := 0
	matrixReads := 0
	applied := false
	verify := mode == subscriptionsSetupPriceFailureVerification
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		respond := func(status int, body string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers":
			respond(http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionGroups/group-1/subscriptions":
			respond(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"READY_TO_SUBMIT"}}],"links":{"next":""}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/sub-1/prices" && req.URL.Query().Get("filter[planType]") == "MONTHLY,UPFRONT":
			respond(http.StatusOK, `{"data":[],"links":{"next":""}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPricePoints/pp-usa/equalizations":
			respond(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"pp-can","attributes":{"customerPrice":"4.99"},"relationships":{"territory":{"data":{"type":"territories","id":"CAN"}}}}],"links":{"next":""}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/sub-1/subscriptionAvailability":
			respond(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"availability-1","attributes":{"availableInNewTerritories":false}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionAvailabilities/availability-1/availableTerritories":
			respond(http.StatusOK, `{"data":[{"type":"territories","id":"USA"}],"links":{"next":""}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/sub-1/prices" && req.URL.Query().Get("filter[planType]") == "UPFRONT":
			matrixReads++
			if mode == subscriptionsSetupPriceFailureForcedRepairUnchanged {
				respond(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-can","attributes":{"startDate":"2026-08-01","planType":"UPFRONT"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-can"}},"territory":{"data":{"type":"territories","id":"CAN"}}}},{"type":"subscriptionPrices","id":"price-usa","attributes":{"startDate":"2026-08-01","planType":"UPFRONT"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-usa"}},"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{"next":""}}`)
				return
			}
			if applied && (mode != subscriptionsSetupPriceFailureAppliedDelayedEOF || matrixReads != 2) {
				respond(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-can","attributes":{"startDate":"2026-08-01","planType":"UPFRONT"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-can"}},"territory":{"data":{"type":"territories","id":"CAN"}}}},{"type":"subscriptionPrices","id":"price-usa","attributes":{"startDate":"2026-08-01","planType":"UPFRONT"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-usa"}},"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{"next":""}}`)
				return
			}
			respond(http.StatusOK, `{"data":[],"links":{"next":""}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/subscriptions/sub-1":
			patchAttempts++
			var payload asc.SubscriptionUpdateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode matrix PATCH payload: %v", err)
			}
			if len(payload.Included) != 2 {
				t.Fatalf("expected complete USA/CAN matrix, got %+v", payload.Included)
			}
			territories := make(map[string]bool, len(payload.Included))
			for _, included := range payload.Included {
				if included.Attributes == nil || included.Attributes.PlanType != asc.SubscriptionPlanTypeUpfront || included.Relationships.Territory == nil {
					t.Fatalf("expected each matrix row to include UPFRONT plan and territory, got %+v", included)
				}
				territories[included.Relationships.Territory.Data.ID] = true
			}
			if !territories["USA"] || !territories["CAN"] {
				t.Fatalf("expected USA and CAN matrix territories, got %v", territories)
			}
			if mode == subscriptionsSetupPriceFailureAppliedEOF || mode == subscriptionsSetupPriceFailureAppliedDelayedEOF || mode == subscriptionsSetupPriceFailureApplied5xx || mode == subscriptionsSetupPriceFailureVerification {
				applied = true
			}
			switch mode {
			case subscriptionsSetupPriceFailureAppliedEOF, subscriptionsSetupPriceFailureAppliedDelayedEOF, subscriptionsSetupPriceFailureUnappliedEOF, subscriptionsSetupPriceFailureVerification, subscriptionsSetupPriceFailureForcedRepairUnchanged:
				panic(http.ErrAbortHandler)
			case subscriptionsSetupPriceFailureApplied5xx:
				respond(http.StatusBadGateway, `{"errors":[{"status":"502","code":"SERVER_ERROR","title":"Bad Gateway","detail":"upstream unavailable"}]}`)
			case subscriptionsSetupPriceFailureDeterministic:
				respond(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"INVALID_PRICE","title":"Invalid price","detail":"price matrix rejected"}]}`)
			default:
				t.Fatalf("unhandled price failure mode %q", mode)
			}
		case verify && req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionGroups/group-1":
			respond(http.StatusOK, `{"data":{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Pro"}}}`)
		case verify && req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/sub-1":
			respond(http.StatusOK, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Unexpected Name","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"READY_TO_SUBMIT"}}}`)
		default:
			t.Fatalf("unexpected request in %s case: %s %s?%s", mode, req.Method, req.URL.Path, req.URL.RawQuery)
		}
	}))
	t.Cleanup(server.Close)

	args := []string{
		"subscriptions", "setup",
		"--group-id", "group-1",
		"--reference-name", "Pro Monthly",
		"--product-id", "com.example.pro.monthly",
		"--subscription-period", "ONE_MONTH",
		"--price-point-id", "pp-usa",
		"--price-territory", "USA",
		"--start-date", "2026-08-01",
		"--output", "json",
	}
	if !verify {
		args = append(args, "--no-verify")
	}
	if mode == subscriptionsSetupPriceFailureForcedRepairUnchanged {
		args = append(args, "--repair")
	}

	var result subscriptionsSetupOutput
	stdout, stderr, runErr := runRootWithDeps(t, stubServerClient(t, server), args...)
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse setup result: %v\nstdout=%q", err, stdout)
	}
	wantStderr := ""
	if runErr != nil {
		wantStderr = "Error: subscriptions setup: " + result.FailedStep + ": " + result.Error + "\n"
		// Catches the failure report dropping the next step the root error
		// renderer gives every other command for a transport failure.
		if mode == subscriptionsSetupPriceFailureUnappliedEOF || mode == subscriptionsSetupPriceFailureForcedRepairUnchanged {
			wantStderr += "Hint: App Store Connect did not answer this change, so it may already be applied. Check the current state before retrying.\n"
		}
	}
	if stderr != wantStderr {
		t.Fatalf("stderr = %q, want %q", stderr, wantStderr)
	}

	switch mode {
	case subscriptionsSetupPriceFailureAppliedEOF, subscriptionsSetupPriceFailureAppliedDelayedEOF, subscriptionsSetupPriceFailureApplied5xx:
		if runErr != nil || result.Status != "ok" {
			t.Fatalf("expected reconciled setup success, err=%v result=%+v", runErr, result)
		}
		foundPriceStep := false
		for _, step := range result.Steps {
			if step.Name == "set_price" {
				foundPriceStep = true
				if step.Status != "completed" || step.Message != "materialized complete price matrix across 2 territories" {
					t.Fatalf("unexpected reconciled set_price step: %+v", step)
				}
			}
		}
		if !foundPriceStep {
			t.Fatalf("expected completed set_price step, got %+v", result.Steps)
		}
		if result.Verification.Status != "skipped" {
			t.Fatalf("expected skipped verification, got %+v", result.Verification)
		}
	case subscriptionsSetupPriceFailureUnappliedEOF, subscriptionsSetupPriceFailureForcedRepairUnchanged:
		if runErr == nil || result.Status != "error" || result.FailedStep != "set_price" {
			t.Fatalf("expected unreconciled set_price failure, err=%v result=%+v", runErr, result)
		}
	case subscriptionsSetupPriceFailureDeterministic:
		if runErr == nil || result.Status != "error" || result.FailedStep != "set_price" {
			t.Fatalf("expected deterministic set_price failure, err=%v result=%+v", runErr, result)
		}
		if got := rootcmd.ExitCodeFromError(runErr); got != rootcmd.HTTPStatusToExitCode(http.StatusUnprocessableEntity) {
			t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.HTTPStatusToExitCode(http.StatusUnprocessableEntity), runErr)
		}
	case subscriptionsSetupPriceFailureVerification:
		if runErr == nil || result.Status != "error" || result.FailedStep != "verify_state" || result.Verification.Status != "failed" {
			t.Fatalf("expected final verification failure, err=%v result=%+v", runErr, result)
		}
	}

	if patchAttempts != 1 {
		t.Fatalf("expected exactly one matrix PATCH in %s case, got %d", mode, patchAttempts)
	}
	wantMatrixReads := 1
	switch mode {
	case subscriptionsSetupPriceFailureAppliedDelayedEOF, subscriptionsSetupPriceFailureUnappliedEOF, subscriptionsSetupPriceFailureForcedRepairUnchanged:
		wantMatrixReads = 3
	case subscriptionsSetupPriceFailureAppliedEOF, subscriptionsSetupPriceFailureApplied5xx, subscriptionsSetupPriceFailureVerification:
		wantMatrixReads = 2
	}
	if matrixReads != wantMatrixReads {
		t.Fatalf("expected %d filtered matrix reads in %s case, got %d", wantMatrixReads, mode, matrixReads)
	}
}

func TestSubscriptionsSetupVerifiesRequestedPriceDate(t *testing.T) {
	for _, tt := range []struct {
		name, startDate, readbackPrice, wantError string
		missing                                   bool
		// opaque is a price returned without its territory and price point, in
		// the check of the price territory only when opaqueTarget is set.
		opaque, opaqueTarget bool
		failedStep           string
	}{
		{name: "current price", startDate: "2026-01-01", readbackPrice: "4.99"},
		{name: "future price retry", startDate: "2026-02-01", readbackPrice: "4.99"},
		{name: "future price before Pacific midnight", startDate: "2026-01-15", readbackPrice: "4.99"},
		{name: "future price mismatch", startDate: "2026-02-01", readbackPrice: "8.99", wantError: `scheduled price mismatch: got "8.99" want "4.99"`},
		{name: "future price missing", startDate: "2026-02-01", readbackPrice: "4.99", missing: true, wantError: "scheduled price missing after setup"},
		{name: "future price unreadable", startDate: "2026-02-01", readbackPrice: "4.99", missing: true, opaqueTarget: true, wantError: `the scheduled price is saved, but it could not be confirmed: could not read price "opaque"`},
		{name: "another price unreadable", startDate: "2026-01-01", readbackPrice: "4.99", opaque: true, failedStep: "set_price", wantError: `could not read price "opaque"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sub := `{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"monthly","subscriptionPeriod":"ONE_MONTH","state":"READY_TO_SUBMIT"}}`
			price := func(id, point, date string) string {
				return fmt.Sprintf(`{"type":"subscriptionPrices","id":%q,"attributes":{"startDate":%q,"planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":%q}}}}`, id, date, point)
			}
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet {
					t.Fatalf("matching setup retry must not mutate: %s %s", req.Method, req.URL)
				}
				var body string
				switch req.URL.Path {
				case "/v1/subscriptionGroups/group-1/subscriptions":
					body = `{"data":[` + sub + `],"links":{}}`
				case "/v1/subscriptionGroups/group-1":
					body = `{"data":{"type":"subscriptionGroups","id":"group-1"}}`
				case "/v1/subscriptions/sub-1":
					body = `{"data":` + sub + `}`
				case "/v1/subscriptions/sub-1/prices":
					data := price("old", "pp-old", "2025-01-01")
					if !tt.missing || req.URL.Query().Get("filter[territory]") == "" {
						data += "," + price("target", "pp-target", tt.startDate)
					}
					if tt.opaque || tt.opaqueTarget && req.URL.Query().Get("filter[territory]") != "" {
						data += fmt.Sprintf(`,{"type":"subscriptionPrices","id":"opaque","attributes":{"startDate":%q,"planType":"UPFRONT"}}`, tt.startDate)
					}
					currentPrice := "3.99"
					if tt.missing {
						currentPrice = "4.99"
					}
					body = fmt.Sprintf(`{"data":[%s],"included":[{"type":"subscriptionPricePoints","id":"pp-old","attributes":{"customerPrice":%q}},{"type":"subscriptionPricePoints","id":"pp-target","attributes":{"customerPrice":%q}},{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],"links":{}}`, data, currentPrice, tt.readbackPrice)
				case "/v1/subscriptionPricePoints/pp-target/equalizations":
					body = `{"data":[],"links":{}}`
				case "/v1/subscriptions/sub-1/pricePoints":
					body = `{"data":[{"type":"subscriptionPricePoints","id":"pp-target","attributes":{"customerPrice":"4.99"}}],"links":{}}`
				case "/v1/subscriptions/sub-1/subscriptionAvailability":
					body = `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":false}}}`
				case "/v1/subscriptionAvailabilities/avail-1/availableTerritories":
					body = `{"data":[{"type":"territories","id":"USA"}],"links":{}}`
				default:
					t.Fatalf("unexpected request: %s", req.URL)
				}
				return jsonHTTPResponse(http.StatusOK, body), nil
			}))
			d, stdout, stderr := newTestDeps(t, client)
			d.Now = func() time.Time { return time.Date(2026, 1, 15, 1, 0, 0, 0, time.UTC) }
			code := rootcmd.RunWithDeps([]string{"subscriptions", "setup", "--group-id", "group-1", "--reference-name", "Pro Monthly", "--product-id", "monthly", "--subscription-period", "ONE_MONTH", "--price-point-id", "pp-target", "--price-territory", "USA", "--start-date", tt.startDate, "--output", "json"}, "1.2.3", d)
			var result subscriptionsSetupOutput
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatalf("decode receipt: %v; stdout=%s stderr=%s", err, stdout, stderr)
			}
			if tt.failedStep != "" {
				if code != rootcmd.ExitError || result.FailedStep != tt.failedStep || result.Error != tt.wantError {
					t.Fatalf("code=%d result=%+v stderr=%q, want %s to fail with %q", code, result, stderr, tt.failedStep, tt.wantError)
				}
				return
			}
			if tt.wantError != "" {
				if code != rootcmd.ExitError || result.Status != "error" || result.Verification.Status != "failed" || result.FailedStep != "verify_state" || result.Error != tt.wantError || !strings.Contains(stderr.String(), tt.wantError) {
					t.Fatalf("missing verification failure: code=%d result=%+v stderr=%q", code, result, stderr)
				}
				return
			}
			if code != 0 || stderr.Len() != 0 || result.Status != "ok" || result.Verification.Status != "verified" || result.Verification.PriceVerified == nil || !*result.Verification.PriceVerified || result.Verification.PriceCoverageVerified == nil || !*result.Verification.PriceCoverageVerified {
				t.Fatalf("expected verified existing price matrix: code=%d result=%+v stderr=%q", code, result, stderr)
			}
			if tt.startDate == "2026-01-01" {
				if result.Verification.CurrentPrice == nil || result.Verification.CurrentPrice.Amount != "4.99" || result.Verification.ScheduledPrice != nil {
					t.Fatalf("incorrect current price: %+v", result.Verification)
				}
			} else if result.Verification.CurrentPrice != nil || result.Verification.ScheduledPrice == nil || result.Verification.ScheduledPrice.Amount != "4.99" || result.Verification.ScheduledPrice.Currency != "USD" || result.Verification.ScheduledStartDate != tt.startDate {
				t.Fatalf("incorrect scheduled price: %+v", result.Verification)
			}
		})
	}
}
