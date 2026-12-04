package subscriptions

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

type pricesDeleteRoundTripFunc func(*http.Request) (*http.Response, error)

func (f pricesDeleteRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newPricesDeleteTestClient(t *testing.T, rt pricesDeleteRoundTripFunc) *asc.Client {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey() error = %v", err)
	}
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	client, err := asc.NewClientWithHTTPClient("KEY123", "ISSUER123", keyPath, &http.Client{Transport: rt})
	if err != nil {
		t.Fatalf("NewClientWithHTTPClient() error = %v", err)
	}
	return client
}

func newPricesDeleteTestDeps(t *testing.T, client *asc.Client, now time.Time) (*shared.Deps, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	d := &shared.Deps{
		IO:        &shared.IO{Out: &stdout, ErrOut: &stderr},
		LookupEnv: os.LookupEnv,
		Client:    func() (*asc.Client, error) { return client, nil },
		Timeout:   shared.ContextWithTimeout,
		Now:       func() time.Time { return now },
	}
	return d, &stdout, &stderr
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func emptyResponse() *http.Response {
	return &http.Response{
		StatusCode: http.StatusNoContent,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader("")),
	}
}

func subscriptionPricesPageJSON(items ...map[string]any) string {
	payload, _ := json.Marshal(map[string]any{"data": items})
	return string(payload)
}

func subscriptionPriceItem(id, territory, startDate, planType string) map[string]any {
	attrs := map[string]any{}
	if startDate != "" {
		attrs["startDate"] = startDate
	}
	if planType != "" {
		attrs["planType"] = planType
	}
	return map[string]any{
		"type":       "subscriptionPrices",
		"id":         id,
		"attributes": attrs,
		"relationships": map[string]any{
			"territory": map[string]any{
				"data": map[string]any{"type": "territories", "id": territory},
			},
		},
	}
}

func runPricesDeleteCmd(ctx context.Context, d *shared.Deps, args ...string) error {
	cmd := newSubscriptionsPricesDeleteCommand(d)
	if err := cmd.FlagSet.Parse(args); err != nil {
		return err
	}
	return cmd.Exec(ctx, nil)
}

func TestPricesDeleteSingleID_UnchangedWithEnvAppID(t *testing.T) {
	t.Setenv("ASC_APP_ID", "app-from-env")

	var deletedPaths []string
	client := newPricesDeleteTestClient(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodDelete {
			t.Errorf("unexpected method %s %s", r.Method, r.URL.Path)
		}
		deletedPaths = append(deletedPaths, r.URL.Path)
		return emptyResponse(), nil
	})
	d, stdout, _ := newPricesDeleteTestDeps(t, client, time.Date(2026, time.June, 10, 12, 0, 0, 0, time.UTC))

	err := runPricesDeleteCmd(context.Background(), d, "--price-id", "price-123", "--confirm", "--output", "json")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(deletedPaths, []string{"/v1/subscriptionPrices/price-123"}) {
		t.Fatalf("deleted paths = %v, want [/v1/subscriptionPrices/price-123]", deletedPaths)
	}

	var got asc.DeleteResult
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout: %v (%q)", err, stdout.String())
	}
	if got.ID != "price-123" || !got.Deleted {
		t.Fatalf("result = %+v, want ID=price-123 Deleted=true", got)
	}
}

func TestPricesDeleteSingleID_RejectsBulkOnlyFlags(t *testing.T) {
	tests := []struct {
		name      string
		extraArgs []string
		wantParam string
	}{
		{"subscription-id", []string{"--subscription-id", "sub-1"}, "--subscription-id"},
		{"app", []string{"--app", "app-1"}, "--app"},
		{"territory", []string{"--territory", "USA"}, "--territory"},
		{"all-territories", []string{"--all-territories"}, "--all-territories"},
		{"start-date", []string{"--start-date", "2027-01-15"}, "--start-date"},
		{"plan-type", []string{"--plan-type", "UPFRONT"}, "--plan-type"},
		{"dry-run", []string{"--dry-run"}, "--dry-run"},
		{"workers", []string{"--workers", "4"}, "--workers"},
		{"continue-on-error", []string{"--continue-on-error=false"}, "--continue-on-error"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, _, stderr := newPricesDeleteTestDeps(t, nil, time.Date(2026, time.June, 10, 12, 0, 0, 0, time.UTC))
			args := append([]string{"--price-id", "price-1", "--confirm"}, tc.extraArgs...)
			err := runPricesDeleteCmd(context.Background(), d, args...)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("err = %v, want flag.ErrHelp", err)
			}
			diag, ok := shared.DiagnosticFromError(err)
			if !ok || diag.Code != shared.DiagnosticConflictingInput || diag.Parameter != tc.wantParam {
				t.Fatalf("diagnostic = (%+v, %v), want code=%q param=%q", diag, ok, shared.DiagnosticConflictingInput, tc.wantParam)
			}
			if !strings.Contains(stderr.String(), tc.wantParam+" cannot be combined with --price-id") {
				t.Fatalf("stderr = %q, want conflict message for %s", stderr.String(), tc.wantParam)
			}
		})
	}
}

func TestPricesDeleteValidationErrors(t *testing.T) {
	now := time.Date(2026, time.June, 10, 12, 0, 0, 0, time.UTC)

	t.Run("missing selector", func(t *testing.T) {
		d, _, stderr := newPricesDeleteTestDeps(t, nil, now)
		err := runPricesDeleteCmd(context.Background(), d, "--confirm")
		if !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("err = %v, want flag.ErrHelp", err)
		}
		diag, ok := shared.DiagnosticFromError(err)
		if !ok || diag.Code != shared.DiagnosticRequiredInputMissing {
			t.Fatalf("diagnostic = (%+v, %v), want code=%q", diag, ok, shared.DiagnosticRequiredInputMissing)
		}
		if !strings.Contains(stderr.String(), "--price-id or --subscription-id is required") {
			t.Fatalf("stderr = %q", stderr.String())
		}
	})

	for _, tc := range []struct {
		name      string
		args      []string
		wantErr   string
		wantCode  shared.DiagnosticCode
		wantParam string
	}{
		{
			name:      "workers zero before confirm",
			args:      []string{"--subscription-id", "sub-1", "--all-territories", "--workers", "0"},
			wantErr:   "--workers must be between 1 and 16",
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--workers",
		},
		{
			name:      "workers 17 before confirm",
			args:      []string{"--subscription-id", "sub-1", "--all-territories", "--workers", "17"},
			wantErr:   "--workers must be between 1 and 16",
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--workers",
		},
		{
			name:     "missing territory and all-territories",
			args:     []string{"--subscription-id", "sub-1"},
			wantErr:  "--territory or --all-territories is required with --subscription-id",
			wantCode: shared.DiagnosticRequiredInputMissing,
		},
		{
			name:      "conflicting territory and all-territories",
			args:      []string{"--subscription-id", "sub-1", "--territory", "USA", "--all-territories"},
			wantErr:   "--territory and --all-territories are mutually exclusive",
			wantCode:  shared.DiagnosticConflictingInput,
			wantParam: "--territory",
		},
		{
			name:      "empty territory with all-territories",
			args:      []string{"--subscription-id", "sub-1", "--territory", "", "--all-territories", "--confirm"},
			wantErr:   "--territory and --all-territories are mutually exclusive",
			wantCode:  shared.DiagnosticConflictingInput,
			wantParam: "--territory",
		},
		{
			name:      "empty territory alone",
			args:      []string{"--subscription-id", "sub-1", "--territory", "", "--confirm"},
			wantErr:   "--territory must specify at least one territory",
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--territory",
		},
		{
			name:      "empty price-id with subscription-id",
			args:      []string{"--subscription-id", "sub-1", "--price-id", "", "--all-territories", "--confirm"},
			wantErr:   "--price-id cannot be combined with --subscription-id",
			wantCode:  shared.DiagnosticConflictingInput,
			wantParam: "--price-id",
		},
		{
			name:      "empty subscription-id with price-id",
			args:      []string{"--price-id", "price-1", "--subscription-id", "", "--confirm"},
			wantErr:   "--subscription-id cannot be combined with --price-id",
			wantCode:  shared.DiagnosticConflictingInput,
			wantParam: "--subscription-id",
		},
		{
			name:      "invalid start-date before confirm",
			args:      []string{"--subscription-id", "sub-1", "--all-territories", "--start-date", "2026/06/20"},
			wantErr:   "--start-date must be in YYYY-MM-DD format",
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--start-date",
		},
		{
			name:      "empty start-date before client",
			args:      []string{"--subscription-id", "sub-1", "--all-territories", "--start-date", "", "--confirm"},
			wantErr:   "--start-date is required",
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--start-date",
		},
		{
			name:      "start-date equal to today rejected",
			args:      []string{"--subscription-id", "sub-1", "--all-territories", "--start-date", "2026-06-10", "--confirm"},
			wantErr:   "--start-date must be a future date",
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--start-date",
		},
		{
			name:      "start-date in the past rejected",
			args:      []string{"--subscription-id", "sub-1", "--all-territories", "--start-date", "2026-06-09", "--confirm"},
			wantErr:   "--start-date must be a future date",
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--start-date",
		},
		{
			name:      "empty plan-type rejected before client",
			args:      []string{"--subscription-id", "sub-1", "--all-territories", "--plan-type", "", "--confirm"},
			wantErr:   "--plan-type must be one of",
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--plan-type",
		},
		{
			name:    "missing confirm without dry-run",
			args:    []string{"--subscription-id", "sub-1", "--all-territories"},
			wantErr: "--confirm is required unless --dry-run is set",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, _, stderr := newPricesDeleteTestDeps(t, nil, now)
			d.Client = func() (*asc.Client, error) {
				t.Fatal("Client() should not be called on validation error")
				return nil, nil
			}
			err := runPricesDeleteCmd(context.Background(), d, tc.args...)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("err = %v, want flag.ErrHelp", err)
			}
			if !strings.Contains(stderr.String(), tc.wantErr) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.wantErr)
			}
			if tc.wantCode != "" {
				diag, ok := shared.DiagnosticFromError(err)
				if !ok || diag.Code != tc.wantCode || diag.Parameter != tc.wantParam {
					t.Fatalf("diagnostic = (%+v, %v), want code=%q param=%q", diag, ok, tc.wantCode, tc.wantParam)
				}
			}
		})
	}
}

func TestPricesDeleteBulkAllTerritories_SkipsActiveDeletesFutureConcurrentlyWithDeterministicFailures(t *testing.T) {
	now := time.Date(2026, time.June, 10, 12, 0, 0, 0, time.UTC)

	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	bothInFlight := make(chan struct{})
	var releaseOnce sync.Once
	var mu sync.Mutex
	var deletedIDs []string

	client := newPricesDeleteTestClient(t, func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/subscriptions/1234567890/prices":
			return jsonResponse(http.StatusOK, subscriptionPricesPageJSON(
				subscriptionPriceItem("price-empty-start", "USA", "", "UPFRONT"),
				subscriptionPriceItem("price-bad-start", "USA", "not-a-date", "UPFRONT"),
				subscriptionPriceItem("price-past", "USA", "2026-06-09", "UPFRONT"),
				subscriptionPriceItem("price-today", "CAN", "2026-06-10", "UPFRONT"),
				subscriptionPriceItem("price-future-1", "USA", "2026-06-11", "UPFRONT"),
				subscriptionPriceItem("price-future-2", "GBR", "2026-07-01", "UPFRONT"),
				subscriptionPriceItem("price-future-3", "DEU", "2026-08-01", "UPFRONT"),
			)), nil
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/subscriptionPrices/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/subscriptionPrices/")
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			if cur >= 2 {
				releaseOnce.Do(func() { close(bothInFlight) })
			}
			if id == "price-future-1" || id == "price-future-2" {
				<-bothInFlight
			}
			inFlight.Add(-1)

			mu.Lock()
			deletedIDs = append(deletedIDs, id)
			mu.Unlock()

			if id == "price-future-1" || id == "price-future-3" {
				return jsonResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","detail":"cannot delete `+id+`"}]}`), nil
			}
			return emptyResponse(), nil
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			return nil, nil
		}
	})
	d, stdout, _ := newPricesDeleteTestDeps(t, client, now)

	err := runPricesDeleteCmd(
		context.Background(),
		d,
		"--subscription-id", "1234567890",
		"--all-territories",
		"--workers", "3",
		"--confirm",
		"--output", "json",
	)
	if err == nil {
		t.Fatal("expected error for partial failures")
	}
	if _, ok := errors.AsType[shared.ReportedError](err); !ok {
		t.Fatalf("expected ReportedError, got %T: %v", err, err)
	}
	if maxInFlight.Load() < 2 {
		t.Fatalf("maxInFlight = %d, want >= 2", maxInFlight.Load())
	}

	slices.Sort(deletedIDs)
	wantDeleted := []string{"price-future-1", "price-future-2", "price-future-3"}
	if !slices.Equal(deletedIDs, wantDeleted) {
		t.Fatalf("deletedIDs = %v, want %v", deletedIDs, wantDeleted)
	}

	var summary asc.SubscriptionPriceBulkDeleteSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal stdout: %v (%q)", err, stdout.String())
	}
	if summary.Total != 3 || summary.Deleted != 1 || summary.Failed != 2 || !summary.AllTerritories {
		t.Fatalf("summary = %+v", summary)
	}
	if len(summary.Failures) != 2 || summary.Failures[0].PriceID != "price-future-1" || summary.Failures[1].PriceID != "price-future-3" {
		t.Fatalf("failures = %+v, want deterministic [price-future-1, price-future-3]", summary.Failures)
	}
}

func TestPricesDeleteBulk_StartDateAndPlanTypeFiltering(t *testing.T) {
	now := time.Date(2026, time.June, 10, 12, 0, 0, 0, time.UTC)

	var seenPlanFilter string
	var deletedIDs []string
	client := newPricesDeleteTestClient(t, func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/subscriptions/1234567890/prices":
			seenPlanFilter = r.URL.Query().Get("filter[planType]")
			return jsonResponse(http.StatusOK, subscriptionPricesPageJSON(
				subscriptionPriceItem("price-match", "USA", "2026-07-01", "MONTHLY"),
				subscriptionPriceItem("price-other-date", "USA", "2026-08-01", "MONTHLY"),
				subscriptionPriceItem("price-other-plan", "GBR", "2026-07-01", "UPFRONT"),
				subscriptionPriceItem("price-omitted-plan", "DEU", "2026-07-01", ""),
			)), nil
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/subscriptionPrices/"):
			deletedIDs = append(deletedIDs, strings.TrimPrefix(r.URL.Path, "/v1/subscriptionPrices/"))
			return emptyResponse(), nil
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			return nil, nil
		}
	})
	d, stdout, _ := newPricesDeleteTestDeps(t, client, now)

	err := runPricesDeleteCmd(
		context.Background(),
		d,
		"--subscription-id", "1234567890",
		"--all-territories",
		"--start-date", "2026-07-01",
		"--plan-type", "monthly",
		"--confirm",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if seenPlanFilter != "MONTHLY" {
		t.Fatalf("filter[planType] = %q, want MONTHLY", seenPlanFilter)
	}
	if !slices.Equal(deletedIDs, []string{"price-match"}) {
		t.Fatalf("deletedIDs = %v, want [price-match]", deletedIDs)
	}

	var summary asc.SubscriptionPriceBulkDeleteSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal stdout: %v", err)
	}
	if summary.StartDate != "2026-07-01" || summary.PlanType != "MONTHLY" || summary.Total != 1 || summary.Deleted != 1 {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestPricesDeleteBulk_UnmatchedTerritoryFailsBeforeAnyDelete(t *testing.T) {
	now := time.Date(2026, time.June, 10, 12, 0, 0, 0, time.UTC)

	var deleteCalls atomic.Int32
	client := newPricesDeleteTestClient(t, func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/subscriptions/1234567890/prices":
			return jsonResponse(http.StatusOK, subscriptionPricesPageJSON(
				subscriptionPriceItem("price-usa", "USA", "2026-07-01", "UPFRONT"),
			)), nil
		case r.Method == http.MethodDelete:
			deleteCalls.Add(1)
			return emptyResponse(), nil
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			return nil, nil
		}
	})
	d, _, _ := newPricesDeleteTestDeps(t, client, now)

	err := runPricesDeleteCmd(
		context.Background(),
		d,
		"--subscription-id", "1234567890",
		"--territory", "DEU,USA,JPN",
		"--confirm",
	)
	if err == nil {
		t.Fatal("expected error for unmatched territories")
	}
	if !strings.Contains(err.Error(), "DEU, JPN") {
		t.Fatalf("err = %q, want deterministic unmatched territories 'DEU, JPN'", err.Error())
	}
	if deleteCalls.Load() != 0 {
		t.Fatalf("deleteCalls = %d, want 0", deleteCalls.Load())
	}
}

func TestPricesDeleteBulk_DryRunIssuesZeroDeletes(t *testing.T) {
	now := time.Date(2026, time.June, 10, 12, 0, 0, 0, time.UTC)

	var deleteCalls atomic.Int32
	client := newPricesDeleteTestClient(t, func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/subscriptions/1234567890/prices":
			return jsonResponse(http.StatusOK, subscriptionPricesPageJSON(
				subscriptionPriceItem("price-1", "USA", "2026-07-01", "UPFRONT"),
				subscriptionPriceItem("price-2", "GBR", "2026-07-01", "UPFRONT"),
			)), nil
		case r.Method == http.MethodDelete:
			deleteCalls.Add(1)
			return emptyResponse(), nil
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			return nil, nil
		}
	})
	d, stdout, _ := newPricesDeleteTestDeps(t, client, now)

	err := runPricesDeleteCmd(
		context.Background(),
		d,
		"--subscription-id", "1234567890",
		"--territory", "US,GB,USA",
		"--dry-run",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if deleteCalls.Load() != 0 {
		t.Fatalf("deleteCalls = %d, want 0", deleteCalls.Load())
	}

	var summary asc.SubscriptionPriceBulkDeleteSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal stdout: %v", err)
	}
	if !summary.DryRun || summary.Total != 2 || summary.Deleted != 0 || !slices.Equal(summary.Territories, []string{"USA", "GBR"}) {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestPricesDeleteBulk_ContinueOnErrorFalseStopsAfterFirstFailure(t *testing.T) {
	now := time.Date(2026, time.June, 10, 12, 0, 0, 0, time.UTC)

	var deletedIDs []string
	client := newPricesDeleteTestClient(t, func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/subscriptions/1234567890/prices":
			return jsonResponse(http.StatusOK, subscriptionPricesPageJSON(
				subscriptionPriceItem("price-1", "USA", "2026-07-01", "UPFRONT"),
				subscriptionPriceItem("price-2", "GBR", "2026-07-01", "UPFRONT"),
				subscriptionPriceItem("price-3", "DEU", "2026-07-01", "UPFRONT"),
			)), nil
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/subscriptionPrices/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/subscriptionPrices/")
			deletedIDs = append(deletedIDs, id)
			if id == "price-1" {
				return jsonResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","detail":"locked"}]}`), nil
			}
			return emptyResponse(), nil
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			return nil, nil
		}
	})
	d, stdout, _ := newPricesDeleteTestDeps(t, client, now)

	err := runPricesDeleteCmd(
		context.Background(),
		d,
		"--subscription-id", "1234567890",
		"--all-territories",
		"--continue-on-error=false",
		"--workers", "4",
		"--confirm",
		"--output", "json",
	)
	if err == nil {
		t.Fatal("expected error after first failure")
	}
	if !slices.Equal(deletedIDs, []string{"price-1"}) {
		t.Fatalf("deletedIDs = %v, want [price-1] (0 extra deletes)", deletedIDs)
	}

	var summary asc.SubscriptionPriceBulkDeleteSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal stdout: %v", err)
	}
	if summary.Total != 3 || summary.Deleted != 0 || summary.Failed != 1 || summary.ContinueOnError {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestPricesDeleteBulk_ReadOnlyRefusalPrecedenceOverCancellation(t *testing.T) {
	t.Setenv(readonly.EnvVar, "1")
	now := time.Date(2026, time.June, 10, 12, 0, 0, 0, time.UTC)

	var fetched atomic.Bool
	client := newPricesDeleteTestClient(t, func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/subscriptions/1234567890/prices" {
			fetched.Store(true)
			return jsonResponse(http.StatusOK, subscriptionPricesPageJSON(
				subscriptionPriceItem("price-1", "USA", "2026-07-01", "UPFRONT"),
				subscriptionPriceItem("price-2", "GBR", "2026-07-01", "UPFRONT"),
			)), nil
		}
		t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
		return nil, nil
	})
	d, _, _ := newPricesDeleteTestDeps(t, client, now)

	parentCtx, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()

	var deleteTimeoutCalls atomic.Int32
	d.Timeout = func(ctx context.Context) (context.Context, context.CancelFunc) {
		if fetched.Load() && deleteTimeoutCalls.Add(1) == 2 {
			parentCancel()
		}
		return shared.ContextWithTimeout(ctx)
	}

	err := runPricesDeleteCmd(
		parentCtx,
		d,
		"--subscription-id", "1234567890",
		"--all-territories",
		"--workers", "1",
		"--confirm",
		"--output", "json",
	)
	if err == nil {
		t.Fatal("expected error under read-only + cancellation")
	}
	if !errors.Is(err, readonly.ErrRefused) {
		t.Fatalf("err = %v, want readonly.ErrRefused precedence", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled preserved", err)
	}
}

func TestPricesDeleteBulk_RateLimitAttachesJSONRecoveryHint(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	now := time.Date(2026, time.June, 10, 12, 0, 0, 0, time.UTC)

	client := newPricesDeleteTestClient(t, func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/subscriptions/1234567890/prices":
			return jsonResponse(http.StatusOK, subscriptionPricesPageJSON(
				subscriptionPriceItem("price-1", "USA", "2026-07-01", "UPFRONT"),
			)), nil
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/subscriptionPrices/price-1":
			return jsonResponse(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","detail":"too many requests"}]}`), nil
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			return nil, nil
		}
	})
	d, _, _ := newPricesDeleteTestDeps(t, client, now)

	err := runPricesDeleteCmd(
		context.Background(),
		d,
		"--subscription-id", "1234567890",
		"--all-territories",
		"--confirm",
		"--output", "json",
	)
	if err == nil {
		t.Fatal("expected error for 429 rate limit")
	}
	if hint := shared.JSONRecoveryHint(err); hint == "" {
		t.Fatalf("expected non-empty JSONRecoveryHint for 429, got empty (err=%v)", err)
	}
}

func TestPricesDeleteBulk_CommaContainingTerritoryNameNormalizesToMDA(t *testing.T) {
	now := time.Date(2026, time.June, 10, 12, 0, 0, 0, time.UTC)

	var deletedIDs []string
	client := newPricesDeleteTestClient(t, func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/subscriptions/1234567890/prices":
			return jsonResponse(http.StatusOK, subscriptionPricesPageJSON(
				subscriptionPriceItem("price-mda", "MDA", "2026-07-01", "UPFRONT"),
				subscriptionPriceItem("price-usa", "USA", "2026-07-01", "UPFRONT"),
			)), nil
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/subscriptionPrices/"):
			deletedIDs = append(deletedIDs, strings.TrimPrefix(r.URL.Path, "/v1/subscriptionPrices/"))
			return emptyResponse(), nil
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			return nil, nil
		}
	})
	d, stdout, _ := newPricesDeleteTestDeps(t, client, now)

	err := runPricesDeleteCmd(
		context.Background(),
		d,
		"--subscription-id", "1234567890",
		"--territory", "Moldova, Republic of",
		"--confirm",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(deletedIDs, []string{"price-mda"}) {
		t.Fatalf("deletedIDs = %v, want [price-mda]", deletedIDs)
	}

	var summary asc.SubscriptionPriceBulkDeleteSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal stdout: %v", err)
	}
	if !slices.Equal(summary.Territories, []string{"MDA"}) || summary.Total != 1 || summary.Deleted != 1 {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestPricesDeleteBulk_Mixed409And429Preserves429Cause(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	now := time.Date(2026, time.June, 10, 12, 0, 0, 0, time.UTC)

	client := newPricesDeleteTestClient(t, func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/subscriptions/1234567890/prices":
			return jsonResponse(http.StatusOK, subscriptionPricesPageJSON(
				subscriptionPriceItem("price-1", "USA", "2026-07-01", "UPFRONT"),
				subscriptionPriceItem("price-2", "GBR", "2026-07-01", "UPFRONT"),
			)), nil
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/subscriptionPrices/price-1":
			return jsonResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","detail":"locked"}]}`), nil
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/subscriptionPrices/price-2":
			return jsonResponse(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","detail":"too many requests"}]}`), nil
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			return nil, nil
		}
	})
	d, _, _ := newPricesDeleteTestDeps(t, client, now)

	err := runPricesDeleteCmd(
		context.Background(),
		d,
		"--subscription-id", "1234567890",
		"--all-territories",
		"--workers", "1",
		"--confirm",
		"--output", "json",
	)
	if err == nil {
		t.Fatal("expected error for mixed 409 + 429 failures")
	}
	var statusErr interface{ HTTPStatusCode() int }
	if !errors.As(err, &statusErr) || statusErr.HTTPStatusCode() != http.StatusTooManyRequests {
		t.Fatalf("HTTPStatusCode() = %v (ok=%v), want 429 (err=%v)", statusErr, errors.As(err, &statusErr), err)
	}
	if hint := shared.JSONRecoveryHint(err); hint == "" {
		t.Fatalf("expected non-empty JSONRecoveryHint for 429, got empty (err=%v)", err)
	}
}
