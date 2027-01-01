package subscriptions

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

func newIntroBulkTestDeps(t *testing.T, rt http.RoundTripper) (*shared.Deps, *bytes.Buffer) {
	t.Helper()
	isolateSubscriptionsAuthEnv(t)

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	http.DefaultTransport = rt

	client, err := asc.NewClientFromPEM("KEY123", "issuer", introImportTestPrivateKeyPEM(t))
	if err != nil {
		t.Fatalf("NewClientFromPEM() error: %v", err)
	}

	var stdout, stderr bytes.Buffer
	d := shared.DefaultDeps()
	d.IO = &shared.IO{Out: &stdout, ErrOut: &stderr}
	d.Client = func() (*asc.Client, error) { return client, nil }
	return d, &stdout
}

func introJSONResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}
}

func encodeIntroOfferID(territory string) string {
	raw, _ := json.Marshal(map[string]string{"i": territory})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func assertUsageError(t *testing.T, err error, stderr string, wantSubstr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected usage error containing %q, got nil (stderr=%q)", wantSubstr, stderr)
	}
	if !errors.Is(err, flag.ErrHelp) && !shared.IsReportedUsageError(err) {
		t.Fatalf("expected usage error, got %T: %v", err, err)
	}
	if !strings.Contains(stderr, wantSubstr) {
		t.Fatalf("stderr = %q, want substring %q", stderr, wantSubstr)
	}
}

func TestIntroductoryCreateAllTerritoriesConcurrentWorkersDeterministicOrder(t *testing.T) {
	territories := []string{"USA", "CAN", "GBR", "DEU", "JPN", "FRA"}
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	twoInFlight := make(chan struct{})
	var closeOnce sync.Once

	rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/subscriptionAvailability":
			return introJSONResp(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1"}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionAvailabilities/avail-1/availableTerritories":
			return introJSONResp(http.StatusOK, `{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"CAN"},{"type":"territories","id":"GBR"},{"type":"territories","id":"DEU"},{"type":"territories","id":"JPN"},{"type":"territories","id":"FRA"}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/introductoryOffers":
			return introJSONResp(http.StatusOK, `{"data":[{"type":"subscriptionIntroductoryOffers","id":"offer-usa","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{}}`), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionIntroductoryOffers":
			var payload struct {
				Data struct {
					Relationships struct {
						Territory struct {
							Data struct {
								ID string `json:"id"`
							} `json:"data"`
						} `json:"territory"`
					} `json:"relationships"`
				} `json:"data"`
			}
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Errorf("decode create payload: %v", err)
				return introJSONResp(http.StatusBadRequest, `{}`), nil
			}
			terr := payload.Data.Relationships.Territory.Data.ID

			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			if cur >= 2 {
				closeOnce.Do(func() { close(twoInFlight) })
			}
			select {
			case <-twoInFlight:
			case <-req.Context().Done():
				inFlight.Add(-1)
				return nil, req.Context().Err()
			}
			inFlight.Add(-1)

			if terr == "CAN" || terr == "DEU" {
				return introJSONResp(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","detail":"failed `+terr+`"}]}`), nil
			}
			return introJSONResp(http.StatusCreated, `{"data":{"type":"subscriptionIntroductoryOffers","id":"created-`+terr+`"}}`), nil
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
			return introJSONResp(http.StatusNotFound, `{}`), nil
		}
	})

	d, stdout := newIntroBulkTestDeps(t, rt)
	cmd := newSubscriptionsIntroductoryOffersCreateCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--subscription-id", "8000000001",
		"--offer-duration", "ONE_MONTH",
		"--offer-mode", "FREE_TRIAL",
		"--number-of-periods", "1",
		"--all-territories",
		"--workers", "4",
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	err := cmd.Exec(context.Background(), nil)
	if err == nil {
		t.Fatal("expected partial failure error, got nil")
	}
	if maxInFlight.Load() < 2 {
		t.Fatalf("expected concurrent execution (>=2 in flight), maxInFlight=%d", maxInFlight.Load())
	}

	var summary asc.SubscriptionIntroductoryOfferCreateSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal summary: %v (stdout=%q)", err, stdout.String())
	}
	if summary.Total != len(territories) || summary.Created != 3 || summary.Skipped != 1 || summary.Failed != 2 {
		t.Fatalf("unexpected counts: %+v", summary)
	}
	if len(summary.Skips) != 1 || summary.Skips[0].Territory != "USA" {
		t.Fatalf("unexpected skips: %+v", summary.Skips)
	}
	if len(summary.Failures) != 2 || summary.Failures[0].Territory != "CAN" || summary.Failures[1].Territory != "DEU" {
		t.Fatalf("expected deterministic failure order [CAN, DEU], got %+v", summary.Failures)
	}
}

func TestIntroductoryCreateContinueOnErrorFalseForcesSequential(t *testing.T) {
	var createCalls atomic.Int32
	rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/subscriptionAvailability":
			return introJSONResp(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1"}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionAvailabilities/avail-1/availableTerritories":
			return introJSONResp(http.StatusOK, `{"data":[{"type":"territories","id":"CAN"},{"type":"territories","id":"GBR"},{"type":"territories","id":"JPN"}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/introductoryOffers":
			return introJSONResp(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionIntroductoryOffers":
			createCalls.Add(1)
			return introJSONResp(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","detail":"boom"}]}`), nil
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
			return introJSONResp(http.StatusNotFound, `{}`), nil
		}
	})

	d, stdout := newIntroBulkTestDeps(t, rt)
	cmd := newSubscriptionsIntroductoryOffersCreateCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--subscription-id", "8000000001",
		"--offer-duration", "ONE_MONTH",
		"--offer-mode", "FREE_TRIAL",
		"--number-of-periods", "1",
		"--all-territories",
		"--continue-on-error=false",
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	if err := cmd.Exec(context.Background(), nil); err == nil {
		t.Fatal("expected failure error")
	}
	if got := createCalls.Load(); got != 1 {
		t.Fatalf("expected 1 create call when --continue-on-error=false, got %d", got)
	}
	var summary asc.SubscriptionIntroductoryOfferCreateSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if summary.Failed != 1 || len(summary.Failures) != 1 || summary.Failures[0].Territory != "CAN" {
		t.Fatalf("unexpected summary: %+v", summary)
	}
}

func TestIntroductoryUpdateBulkAllTerritoriesAndFilterAndDryRun(t *testing.T) {
	gbrEncodedID := encodeIntroOfferID("GBR")
	var mu sync.Mutex
	patched := make(map[string]string)

	rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/introductoryOffers":
			if req.URL.Query().Get("cursor") == "page2" {
				return introJSONResp(http.StatusOK, `{"data":[{"type":"subscriptionIntroductoryOffers","id":"offer-can","relationships":{"territory":{"data":{"type":"territories","id":"CAN"}}}}],"links":{}}`), nil
			}
			return introJSONResp(http.StatusOK, `{"data":[{"type":"subscriptionIntroductoryOffers","id":"offer-usa","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}},{"type":"subscriptionIntroductoryOffers","id":"`+gbrEncodedID+`"}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/subscriptions/8000000001/introductoryOffers?cursor=page2"}}`), nil
		case req.Method == http.MethodPatch && strings.HasPrefix(req.URL.Path, "/v1/subscriptionIntroductoryOffers/"):
			offerID := strings.TrimPrefix(req.URL.Path, "/v1/subscriptionIntroductoryOffers/")
			var body struct {
				Data struct {
					Attributes struct {
						EndDate string `json:"endDate"`
					} `json:"attributes"`
				} `json:"data"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Errorf("decode patch body: %v", err)
			}
			mu.Lock()
			patched[offerID] = body.Data.Attributes.EndDate
			mu.Unlock()
			return introJSONResp(http.StatusOK, `{"data":{"type":"subscriptionIntroductoryOffers","id":"`+offerID+`"}}`), nil
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
			return introJSONResp(http.StatusNotFound, `{}`), nil
		}
	})

	t.Run("all-territories confirm", func(t *testing.T) {
		patched = make(map[string]string)
		d, stdout := newIntroBulkTestDeps(t, rt)
		cmd := newSubscriptionsIntroductoryOffersUpdateCommand(d)
		if err := cmd.FlagSet.Parse([]string{
			"--subscription-id", "8000000001",
			"--all-territories",
			"--end-date", "2099-06-01",
			"--confirm",
			"--workers", "4",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
		var summary asc.SubscriptionIntroductoryOfferUpdateSummary
		if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
			t.Fatalf("unmarshal summary: %v", err)
		}
		if summary.SubscriptionID != "8000000001" || !summary.AllTerritories || summary.DryRun || summary.EndDate != "2099-06-01" {
			t.Fatalf("unexpected summary metadata: %+v", summary)
		}
		if summary.Total != 3 || summary.Updated != 3 || summary.Failed != 0 {
			t.Fatalf("unexpected counts: %+v", summary)
		}
		if len(patched) != 3 || patched["offer-usa"] != "2099-06-01" || patched[gbrEncodedID] != "2099-06-01" || patched["offer-can"] != "2099-06-01" {
			t.Fatalf("unexpected patched map: %+v", patched)
		}
	})

	t.Run("territory filter USA,GBR", func(t *testing.T) {
		patched = make(map[string]string)
		d, stdout := newIntroBulkTestDeps(t, rt)
		cmd := newSubscriptionsIntroductoryOffersUpdateCommand(d)
		if err := cmd.FlagSet.Parse([]string{
			"--subscription-id", "8000000001",
			"--territory", "USA,GBR",
			"--end-date", "2099-06-01",
			"--confirm",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
		var summary asc.SubscriptionIntroductoryOfferUpdateSummary
		if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
			t.Fatalf("unmarshal summary: %v", err)
		}
		if summary.Total != 2 || summary.Updated != 2 || summary.Failed != 0 || summary.AllTerritories {
			t.Fatalf("unexpected filtered summary: %+v", summary)
		}
		if len(patched) != 2 || patched["offer-can"] != "" {
			t.Fatalf("expected only USA and GBR patched, got %+v", patched)
		}
	})

	t.Run("dry-run makes no PATCH requests", func(t *testing.T) {
		patched = make(map[string]string)
		d, stdout := newIntroBulkTestDeps(t, rt)
		cmd := newSubscriptionsIntroductoryOffersUpdateCommand(d)
		if err := cmd.FlagSet.Parse([]string{
			"--subscription-id", "8000000001",
			"--all-territories",
			"--end-date", "2099-06-01",
			"--dry-run",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
		var summary asc.SubscriptionIntroductoryOfferUpdateSummary
		if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
			t.Fatalf("unmarshal summary: %v", err)
		}
		if !summary.DryRun || summary.Total != 3 || summary.Updated != 3 || len(patched) != 0 {
			t.Fatalf("unexpected dry-run summary=%+v patched=%+v", summary, patched)
		}
	})
}

// An offer that has ended is not brought back by a bulk end-date change. One
// that ends today is still running.
func TestIntroductoryUpdateBulkSkipsEndedOffers(t *testing.T) {
	var mu sync.Mutex
	var patched []string
	rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPatch {
			mu.Lock()
			patched = append(patched, strings.TrimPrefix(req.URL.Path, "/v1/subscriptionIntroductoryOffers/"))
			mu.Unlock()
			return introJSONResp(http.StatusOK, `{"data":{"type":"subscriptionIntroductoryOffers","id":"updated"}}`), nil
		}
		return introJSONResp(http.StatusOK, `{"data":[
			{"type":"subscriptionIntroductoryOffers","id":"ended","attributes":{"endDate":"2026-03-09"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}},
			{"type":"subscriptionIntroductoryOffers","id":"last-day","attributes":{"endDate":"2026-03-10"},"relationships":{"territory":{"data":{"type":"territories","id":"CAN"}}}},
			{"type":"subscriptionIntroductoryOffers","id":"open","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}
		],"links":{}}`), nil
	})

	d, stdout := newIntroBulkTestDeps(t, rt)
	d.Now = func() time.Time { return time.Date(2026, 3, 10, 20, 0, 0, 0, time.UTC) }
	cmd := newSubscriptionsIntroductoryOffersUpdateCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--subscription-id", "8000000001",
		"--all-territories",
		"--end-date", "2099-06-01",
		"--confirm",
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if err := cmd.Exec(context.Background(), nil); err != nil {
		t.Fatalf("exec error: %v", err)
	}

	slices.Sort(patched)
	if !slices.Equal(patched, []string{"last-day", "open"}) {
		t.Fatalf("updated offers = %v, want last-day and open", patched)
	}
	var summary struct {
		Total, Updated, Skipped int
		Skips                   []struct{ OfferID, Territory, Reason string }
	}
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if summary.Total != 3 || summary.Updated != 2 || summary.Skipped != 1 || len(summary.Skips) != 1 ||
		summary.Skips[0].OfferID != "ended" || summary.Skips[0].Territory != "USA" || !strings.Contains(summary.Skips[0].Reason, "2026-03-09") {
		t.Fatalf("unexpected summary: %s", stdout.String())
	}
}

func TestIntroductoryUpdateValidationErrors(t *testing.T) {
	tests := []struct {
		name           string
		args           []string
		wantSubstr     string
		wantDiagnostic shared.DiagnosticCode
	}{
		{
			name:           "id and subscription-id conflict",
			args:           []string{"--id", "offer-1", "--subscription-id", "8000000001", "--end-date", "2099-06-01", "--all-territories", "--confirm"},
			wantSubstr:     "--id and --subscription-id are mutually exclusive",
			wantDiagnostic: shared.DiagnosticConflictingInput,
		},
		{
			name:           "bulk explicit workers with continue-on-error false",
			args:           []string{"--subscription-id", "8000000001", "--all-territories", "--end-date", "2099-06-01", "--confirm", "--workers", "4", "--continue-on-error=false"},
			wantSubstr:     "--workers cannot exceed 1 with --continue-on-error=false",
			wantDiagnostic: shared.DiagnosticConflictingInput,
		},
		{
			name:           "neither id nor subscription-id",
			args:           []string{"--end-date", "2099-06-01"},
			wantSubstr:     "--id or --subscription-id is required",
			wantDiagnostic: shared.DiagnosticRequiredInputMissing,
		},
		{
			name:       "id rejects workers before end-date",
			args:       []string{"--id", "offer-1", "--workers", "4"},
			wantSubstr: "--workers requires --subscription-id",
		},
		{
			name:       "id rejects app before end-date",
			args:       []string{"--id", "offer-1", "--app", "123"},
			wantSubstr: "--app requires --subscription-id",
		},
		{
			name:       "id rejects continue-on-error before end-date",
			args:       []string{"--id", "offer-1", "--continue-on-error=false"},
			wantSubstr: "--continue-on-error requires --subscription-id",
		},
		{
			name:       "id rejects confirm before end-date",
			args:       []string{"--id", "offer-1", "--confirm"},
			wantSubstr: "--confirm requires --subscription-id",
		},
		{
			name:       "bulk missing confirm without dry-run",
			args:       []string{"--subscription-id", "8000000001", "--all-territories", "--end-date", "2099-06-01"},
			wantSubstr: "--confirm is required unless --dry-run is set",
		},
		{
			name:       "bulk missing territory selector",
			args:       []string{"--subscription-id", "8000000001", "--end-date", "2099-06-01", "--confirm"},
			wantSubstr: "exactly one of --territory or --all-territories is required",
		},
		{
			name:       "bulk both territory selectors",
			args:       []string{"--subscription-id", "8000000001", "--all-territories", "--territory", "USA", "--end-date", "2099-06-01", "--confirm"},
			wantSubstr: "exactly one of --territory or --all-territories is required",
		},
		{
			name:       "workers out of range",
			args:       []string{"--subscription-id", "8000000001", "--all-territories", "--end-date", "2099-06-01", "--confirm", "--workers", "17"},
			wantSubstr: "--workers must be between 1 and 16",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, stderr := newSubscriptionsTestDeps()
			cmd := newSubscriptionsIntroductoryOffersUpdateCommand(d)
			if err := cmd.FlagSet.Parse(tc.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			err := cmd.Exec(context.Background(), nil)
			assertUsageError(t, err, stderr.String(), tc.wantSubstr)
			if tc.wantDiagnostic != "" {
				diag, ok := shared.DiagnosticFromError(err)
				if !ok || diag.Code != tc.wantDiagnostic {
					t.Fatalf("diagnostic = %+v (ok=%t), want %q", diag, ok, tc.wantDiagnostic)
				}
			}
		})
	}
}

func TestIntroductoryDeleteBulkAllTerritoriesFilterDryRunAndSingleAlias(t *testing.T) {
	gbrEncodedID := encodeIntroOfferID("GBR")
	var mu sync.Mutex
	deleted := make(map[string]bool)

	rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/introductoryOffers":
			return introJSONResp(http.StatusOK, `{"data":[{"type":"subscriptionIntroductoryOffers","id":"offer-usa","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}},{"type":"subscriptionIntroductoryOffers","id":"`+gbrEncodedID+`"},{"type":"subscriptionIntroductoryOffers","id":"offer-can","relationships":{"territory":{"data":{"type":"territories","id":"CAN"}}}}],"links":{}}`), nil
		case req.Method == http.MethodDelete && strings.HasPrefix(req.URL.Path, "/v1/subscriptionIntroductoryOffers/"):
			offerID := strings.TrimPrefix(req.URL.Path, "/v1/subscriptionIntroductoryOffers/")
			mu.Lock()
			deleted[offerID] = true
			mu.Unlock()
			return introJSONResp(http.StatusNoContent, ``), nil
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
			return introJSONResp(http.StatusNotFound, `{}`), nil
		}
	})

	t.Run("all-territories confirm", func(t *testing.T) {
		deleted = make(map[string]bool)
		d, stdout := newIntroBulkTestDeps(t, rt)
		cmd := newSubscriptionsIntroductoryOffersDeleteCommand(d)
		if err := cmd.FlagSet.Parse([]string{
			"--subscription-id", "8000000001",
			"--all-territories",
			"--confirm",
			"--workers", "4",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
		var summary asc.SubscriptionIntroductoryOfferDeleteSummary
		if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
			t.Fatalf("unmarshal summary: %v", err)
		}
		if summary.SubscriptionID != "8000000001" || !summary.AllTerritories || summary.DryRun || summary.Total != 3 || summary.Deleted != 3 || summary.Failed != 0 {
			t.Fatalf("unexpected delete summary: %+v", summary)
		}
		if len(deleted) != 3 {
			t.Fatalf("expected 3 deleted offers, got %+v", deleted)
		}
	})

	t.Run("territory filter USA,GBR", func(t *testing.T) {
		deleted = make(map[string]bool)
		d, stdout := newIntroBulkTestDeps(t, rt)
		cmd := newSubscriptionsIntroductoryOffersDeleteCommand(d)
		if err := cmd.FlagSet.Parse([]string{
			"--subscription-id", "8000000001",
			"--territory", "USA,GBR",
			"--confirm",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
		var summary asc.SubscriptionIntroductoryOfferDeleteSummary
		if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
			t.Fatalf("unmarshal summary: %v", err)
		}
		if summary.Total != 2 || summary.Deleted != 2 || len(deleted) != 2 || deleted["offer-can"] {
			t.Fatalf("unexpected filtered delete summary=%+v deleted=%+v", summary, deleted)
		}
	})

	t.Run("dry-run makes no DELETE requests", func(t *testing.T) {
		deleted = make(map[string]bool)
		d, stdout := newIntroBulkTestDeps(t, rt)
		cmd := newSubscriptionsIntroductoryOffersDeleteCommand(d)
		if err := cmd.FlagSet.Parse([]string{
			"--subscription-id", "8000000001",
			"--all-territories",
			"--dry-run",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
		var summary asc.SubscriptionIntroductoryOfferDeleteSummary
		if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
			t.Fatalf("unmarshal summary: %v", err)
		}
		if !summary.DryRun || summary.Total != 3 || summary.Deleted != 3 || len(deleted) != 0 {
			t.Fatalf("unexpected dry-run summary=%+v deleted=%+v", summary, deleted)
		}
	})

	t.Run("single delete with offer-id alias unchanged", func(t *testing.T) {
		deleted = make(map[string]bool)
		d, stdout := newIntroBulkTestDeps(t, rt)
		cmd := newSubscriptionsIntroductoryOffersDeleteCommand(d)
		if err := cmd.FlagSet.Parse([]string{
			"--offer-id", "offer-usa",
			"--confirm",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
		var result asc.AssetDeleteResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("unmarshal delete result: %v", err)
		}
		if result.ID != "offer-usa" || !result.Deleted || !deleted["offer-usa"] {
			t.Fatalf("unexpected single delete result=%+v deleted=%+v", result, deleted)
		}
	})
}

func TestIntroductoryDeleteValidationErrors(t *testing.T) {
	tests := []struct {
		name           string
		args           []string
		wantSubstr     string
		wantDiagnostic shared.DiagnosticCode
	}{
		{
			name:           "id and subscription-id conflict",
			args:           []string{"--id", "offer-1", "--subscription-id", "8000000001", "--all-territories", "--confirm"},
			wantSubstr:     "--id and --subscription-id are mutually exclusive",
			wantDiagnostic: shared.DiagnosticConflictingInput,
		},
		{
			name:           "bulk explicit workers with continue-on-error false",
			args:           []string{"--subscription-id", "8000000001", "--all-territories", "--confirm", "--workers", "4", "--continue-on-error=false"},
			wantSubstr:     "--workers cannot exceed 1 with --continue-on-error=false",
			wantDiagnostic: shared.DiagnosticConflictingInput,
		},
		{
			name:       "offer-id alias and subscription-id conflict",
			args:       []string{"--offer-id", "offer-1", "--subscription-id", "8000000001", "--all-territories", "--confirm"},
			wantSubstr: "--id and --subscription-id are mutually exclusive",
		},
		{
			name:           "neither id nor subscription-id",
			args:           []string{},
			wantSubstr:     "--id or --subscription-id is required",
			wantDiagnostic: shared.DiagnosticRequiredInputMissing,
		},
		{
			name:       "id rejects workers",
			args:       []string{"--id", "offer-1", "--confirm", "--workers", "4"},
			wantSubstr: "--workers requires --subscription-id",
		},
		{
			name:       "id rejects app",
			args:       []string{"--id", "offer-1", "--confirm", "--app", "123"},
			wantSubstr: "--app requires --subscription-id",
		},
		{
			name:       "id rejects continue-on-error",
			args:       []string{"--id", "offer-1", "--confirm", "--continue-on-error=false"},
			wantSubstr: "--continue-on-error requires --subscription-id",
		},
		{
			name:       "bulk missing confirm without dry-run",
			args:       []string{"--subscription-id", "8000000001", "--all-territories"},
			wantSubstr: "--confirm is required unless --dry-run is set",
		},
		{
			name:       "bulk missing territory selector",
			args:       []string{"--subscription-id", "8000000001", "--confirm"},
			wantSubstr: "exactly one of --territory or --all-territories is required",
		},
		{
			name:       "single delete missing confirm",
			args:       []string{"--id", "offer-1"},
			wantSubstr: "--confirm is required",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, stderr := newSubscriptionsTestDeps()
			cmd := newSubscriptionsIntroductoryOffersDeleteCommand(d)
			if err := cmd.FlagSet.Parse(tc.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			err := cmd.Exec(context.Background(), nil)
			assertUsageError(t, err, stderr.String(), tc.wantSubstr)
			if tc.wantDiagnostic != "" {
				diag, ok := shared.DiagnosticFromError(err)
				if !ok || diag.Code != tc.wantDiagnostic {
					t.Fatalf("diagnostic = %+v (ok=%t), want %q", diag, ok, tc.wantDiagnostic)
				}
			}
		})
	}
}

func TestIntroductoryBulkUpdateAndDeleteConcurrentPartialFailureDeterministicOrder(t *testing.T) {
	const offersBody = `{"data":[` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-usa","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}},` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-can","relationships":{"territory":{"data":{"type":"territories","id":"CAN"}}}},` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-gbr","relationships":{"territory":{"data":{"type":"territories","id":"GBR"}}}},` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-deu","relationships":{"territory":{"data":{"type":"territories","id":"DEU"}}}}` +
		`],"links":{}}`

	tests := []struct {
		name          string
		method        string
		okStatus      int
		okBody        string
		args          []string
		isUpdate      bool
		wantErrSubstr string
	}{
		{
			name:          "update",
			method:        http.MethodPatch,
			okStatus:      http.StatusOK,
			okBody:        `{"data":{"type":"subscriptionIntroductoryOffers","id":"ok"}}`,
			args:          []string{"--subscription-id", "8000000001", "--all-territories", "--end-date", "2099-06-01", "--confirm", "--workers", "4", "--output", "json"},
			isUpdate:      true,
			wantErrSubstr: "subscriptions introductory-offers update: 2 offers failed",
		},
		{
			name:          "delete",
			method:        http.MethodDelete,
			okStatus:      http.StatusNoContent,
			okBody:        ``,
			args:          []string{"--subscription-id", "8000000001", "--all-territories", "--confirm", "--workers", "4", "--output", "json"},
			wantErrSubstr: "subscriptions introductory-offers delete: 2 offers failed",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var inFlight, maxInFlight atomic.Int32
			twoInFlight := make(chan struct{})
			var closeOnce sync.Once

			rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/introductoryOffers":
					return introJSONResp(http.StatusOK, offersBody), nil
				case req.Method == tc.method && strings.HasPrefix(req.URL.Path, "/v1/subscriptionIntroductoryOffers/"):
					offerID := strings.TrimPrefix(req.URL.Path, "/v1/subscriptionIntroductoryOffers/")
					cur := inFlight.Add(1)
					for {
						prev := maxInFlight.Load()
						if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
							break
						}
					}
					if cur >= 2 {
						closeOnce.Do(func() { close(twoInFlight) })
					}
					select {
					case <-twoInFlight:
					case <-req.Context().Done():
						inFlight.Add(-1)
						return nil, req.Context().Err()
					}
					inFlight.Add(-1)

					if offerID == "offer-can" || offerID == "offer-deu" {
						return introJSONResp(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","detail":"failed `+offerID+`"}]}`), nil
					}
					return introJSONResp(tc.okStatus, tc.okBody), nil
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
					return introJSONResp(http.StatusNotFound, `{}`), nil
				}
			})

			d, stdout := newIntroBulkTestDeps(t, rt)
			cmd := newSubscriptionsIntroductoryOffersDeleteCommand(d)
			if tc.isUpdate {
				cmd = newSubscriptionsIntroductoryOffersUpdateCommand(d)
			}
			if err := cmd.FlagSet.Parse(tc.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}

			err := cmd.Exec(context.Background(), nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErrSubstr) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantErrSubstr)
			}
			if maxInFlight.Load() < 2 {
				t.Fatalf("expected concurrent execution (>=2 in flight), maxInFlight=%d", maxInFlight.Load())
			}

			var summary struct {
				Total    int                                            `json:"total"`
				Updated  int                                            `json:"updated"`
				Deleted  int                                            `json:"deleted"`
				Failed   int                                            `json:"failed"`
				Failures []asc.SubscriptionIntroductoryOfferBulkFailure `json:"failures"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
				t.Fatalf("unmarshal summary: %v (stdout=%q)", err, stdout.String())
			}
			succeeded := summary.Deleted
			if tc.isUpdate {
				succeeded = summary.Updated
			}
			if summary.Total != 4 || succeeded != 2 || summary.Failed != 2 {
				t.Fatalf("unexpected counts: %+v", summary)
			}
			if len(summary.Failures) != 2 || summary.Failures[0].OfferID != "offer-can" || summary.Failures[1].OfferID != "offer-deu" {
				t.Fatalf("expected deterministic failure order [offer-can, offer-deu], got %+v", summary.Failures)
			}
		})
	}
}

func TestIntroductoryBulkUpdateAndDeleteContinueOnErrorFalseStopsAfterFirst(t *testing.T) {
	const offersBody = `{"data":[` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-can","relationships":{"territory":{"data":{"type":"territories","id":"CAN"}}}},` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-gbr","relationships":{"territory":{"data":{"type":"territories","id":"GBR"}}}},` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-jpn","relationships":{"territory":{"data":{"type":"territories","id":"JPN"}}}}` +
		`],"links":{}}`

	tests := []struct {
		name     string
		method   string
		isUpdate bool
		args     []string
	}{
		{
			name:     "update",
			method:   http.MethodPatch,
			isUpdate: true,
			args:     []string{"--subscription-id", "8000000001", "--all-territories", "--end-date", "2099-06-01", "--confirm", "--continue-on-error=false", "--output", "json"},
		},
		{
			name:   "delete",
			method: http.MethodDelete,
			args:   []string{"--subscription-id", "8000000001", "--all-territories", "--confirm", "--continue-on-error=false", "--output", "json"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/introductoryOffers":
					return introJSONResp(http.StatusOK, offersBody), nil
				case req.Method == tc.method && strings.HasPrefix(req.URL.Path, "/v1/subscriptionIntroductoryOffers/"):
					calls.Add(1)
					return introJSONResp(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","detail":"boom"}]}`), nil
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
					return introJSONResp(http.StatusNotFound, `{}`), nil
				}
			})

			d, stdout := newIntroBulkTestDeps(t, rt)
			cmd := newSubscriptionsIntroductoryOffersDeleteCommand(d)
			if tc.isUpdate {
				cmd = newSubscriptionsIntroductoryOffersUpdateCommand(d)
			}
			if err := cmd.FlagSet.Parse(tc.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			if err := cmd.Exec(context.Background(), nil); err == nil {
				t.Fatal("expected failure error")
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("expected 1 %s call when --continue-on-error=false, got %d", tc.method, got)
			}
			var summary struct {
				Failed   int                                            `json:"failed"`
				Failures []asc.SubscriptionIntroductoryOfferBulkFailure `json:"failures"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
				t.Fatalf("unmarshal summary: %v", err)
			}
			if summary.Failed != 1 || len(summary.Failures) != 1 || summary.Failures[0].OfferID != "offer-can" {
				t.Fatalf("unexpected summary: %+v", summary)
			}
		})
	}
}

func TestIntroductoryBulkUpdateAndDeleteReadOnlyAndRateLimitHints(t *testing.T) {
	const offersBody = `{"data":[` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-usa","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}},` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-can","relationships":{"territory":{"data":{"type":"territories","id":"CAN"}}}}` +
		`],"links":{}}`

	commands := []struct {
		name     string
		method   string
		isUpdate bool
		args     []string
	}{
		{
			name:     "update",
			method:   http.MethodPatch,
			isUpdate: true,
			args:     []string{"--subscription-id", "8000000001", "--all-territories", "--end-date", "2099-06-01", "--confirm", "--workers", "1", "--output", "json"},
		},
		{
			name:   "delete",
			method: http.MethodDelete,
			args:   []string{"--subscription-id", "8000000001", "--all-territories", "--confirm", "--workers", "1", "--output", "json"},
		},
	}

	for _, tc := range commands {
		t.Run(tc.name+" read-only refusal", func(t *testing.T) {
			t.Setenv(readonly.EnvVar, "1")
			var mutatingCalls atomic.Int32
			rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/introductoryOffers" {
					return introJSONResp(http.StatusOK, offersBody), nil
				}
				mutatingCalls.Add(1)
				return introJSONResp(http.StatusOK, `{}`), nil
			})

			d, _ := newIntroBulkTestDeps(t, rt)
			cmd := newSubscriptionsIntroductoryOffersDeleteCommand(d)
			if tc.isUpdate {
				cmd = newSubscriptionsIntroductoryOffersUpdateCommand(d)
			}
			if err := cmd.FlagSet.Parse(tc.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			err := cmd.Exec(context.Background(), nil)
			if !errors.Is(err, readonly.ErrRefused) {
				t.Fatalf("err = %v, want errors.Is(readonly.ErrRefused)", err)
			}
			if got := mutatingCalls.Load(); got != 0 {
				t.Fatalf("expected 0 mutating HTTP calls in read-only mode, got %d", got)
			}
		})

		t.Run(tc.name+" 429 rate-limit hint and json recovery hint", func(t *testing.T) {
			t.Setenv("ASC_MAX_RETRIES", "0")
			rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/introductoryOffers":
					return introJSONResp(http.StatusOK, offersBody), nil
				case req.Method == tc.method && strings.HasPrefix(req.URL.Path, "/v1/subscriptionIntroductoryOffers/"):
					return introJSONResp(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"Too Many Requests","detail":"slow down"}]}`), nil
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
					return introJSONResp(http.StatusNotFound, `{}`), nil
				}
			})

			d, _ := newIntroBulkTestDeps(t, rt)
			cmd := newSubscriptionsIntroductoryOffersDeleteCommand(d)
			if tc.isUpdate {
				cmd = newSubscriptionsIntroductoryOffersUpdateCommand(d)
			}
			if err := cmd.FlagSet.Parse(tc.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			err := cmd.Exec(context.Background(), nil)
			if err == nil {
				t.Fatal("expected rate-limit error, got nil")
			}
			var hinted *shared.HintedError
			if !errors.As(err, &hinted) || !strings.Contains(hinted.Hint, "rate-limited 2 offers") {
				t.Fatalf("expected rate-limit HintedError, got err=%v", err)
			}
			if got := shared.JSONRecoveryHint(err); !strings.Contains(got, "rate limiting clears") {
				t.Fatalf("JSONRecoveryHint(err) = %q, want rate-limit recovery guidance", got)
			}
		})
	}

	t.Run("read-only refusal keeps precedence over cancellation", func(t *testing.T) {
		t.Setenv(readonly.EnvVar, "1")
		var fetched atomic.Bool
		var mutatingCalls atomic.Int32
		rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/introductoryOffers" {
				fetched.Store(true)
				return introJSONResp(http.StatusOK, offersBody), nil
			}
			mutatingCalls.Add(1)
			return introJSONResp(http.StatusOK, `{}`), nil
		})

		execCtx, execCancel := context.WithCancel(context.Background())
		defer execCancel()

		d, _ := newIntroBulkTestDeps(t, rt)
		baseTimeout := d.Timeout
		d.Timeout = func(ctx context.Context) (context.Context, context.CancelFunc) {
			reqCtx, reqCancel := baseTimeout(ctx)
			if fetched.Load() {
				return reqCtx, func() {
					reqCancel()
					execCancel()
				}
			}
			return reqCtx, reqCancel
		}

		cmd := newSubscriptionsIntroductoryOffersUpdateCommand(d)
		if err := cmd.FlagSet.Parse([]string{
			"--subscription-id", "8000000001",
			"--all-territories",
			"--end-date", "2099-06-01",
			"--confirm",
			"--workers", "1",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		err := cmd.Exec(execCtx, nil)
		if !errors.Is(err, readonly.ErrRefused) {
			t.Fatalf("err = %v, want errors.Is(readonly.ErrRefused)", err)
		}
		if !strings.Contains(err.Error(), "operation stopped") {
			t.Fatalf("err = %v, want cancellation context preserved", err)
		}
		if got := mutatingCalls.Load(); got != 0 {
			t.Fatalf("expected 0 mutating HTTP calls in read-only mode, got %d", got)
		}
	})
}

func TestIntroductoryCreateRejectsConflictingWorkers(t *testing.T) {
	base := []string{
		"--subscription-id", "8000000001",
		"--offer-duration", "ONE_MONTH",
		"--offer-mode", "FREE_TRIAL",
		"--number-of-periods", "1",
	}
	tests := []struct {
		name       string
		args       []string
		wantSubstr string
		wantParam  string
	}{
		{
			name:       "workers without all-territories",
			args:       []string{"--territory", "USA", "--workers", "4"},
			wantSubstr: "--workers requires --all-territories",
			wantParam:  "--workers",
		},
		{
			name:       "explicit workers with continue-on-error false",
			args:       []string{"--all-territories", "--workers", "4", "--continue-on-error=false"},
			wantSubstr: "--workers cannot exceed 1 with --continue-on-error=false",
			wantParam:  "--continue-on-error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, stderr := newSubscriptionsTestDeps()
			cmd := newSubscriptionsIntroductoryOffersCreateCommand(d)
			if err := cmd.FlagSet.Parse(append(append([]string{}, base...), tc.args...)); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			err := cmd.Exec(context.Background(), nil)
			assertUsageError(t, err, stderr.String(), tc.wantSubstr)
			diag, ok := shared.DiagnosticFromError(err)
			if !ok || diag.Code != shared.DiagnosticConflictingInput || diag.Parameter != tc.wantParam {
				t.Fatalf("diagnostic = %+v (ok=%t), want %q on %s", diag, ok, shared.DiagnosticConflictingInput, tc.wantParam)
			}
		})
	}
}

func TestIntroductoryBulkUpdateAndDeleteRejectUnmatchedTerritories(t *testing.T) {
	const offersBody = `{"data":[` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-usa","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}` +
		`],"links":{}}`

	tests := []struct {
		name          string
		isUpdate      bool
		args          []string
		wantErrSubstr string
	}{
		{
			name:          "update",
			isUpdate:      true,
			args:          []string{"--subscription-id", "8000000001", "--territory", "USA,FRA", "--end-date", "2099-06-01", "--confirm", "--output", "json"},
			wantErrSubstr: "introductory offer not found for territories: FRA",
		},
		{
			name:          "delete",
			args:          []string{"--subscription-id", "8000000001", "--territory", "USA,FRA", "--confirm", "--output", "json"},
			wantErrSubstr: "introductory offer not found for territories: FRA",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var mutatingCalls atomic.Int32
			rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/introductoryOffers" {
					return introJSONResp(http.StatusOK, offersBody), nil
				}
				mutatingCalls.Add(1)
				return introJSONResp(http.StatusOK, `{}`), nil
			})

			d, _ := newIntroBulkTestDeps(t, rt)
			cmd := newSubscriptionsIntroductoryOffersDeleteCommand(d)
			if tc.isUpdate {
				cmd = newSubscriptionsIntroductoryOffersUpdateCommand(d)
			}
			if err := cmd.FlagSet.Parse(tc.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			err := cmd.Exec(context.Background(), nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErrSubstr) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantErrSubstr)
			}
			if got := mutatingCalls.Load(); got != 0 {
				t.Fatalf("expected 0 mutating HTTP calls when territory is unmatched, got %d", got)
			}
		})
	}
}

func TestIntroductoryCreateAllTerritoriesSkipsOnlyOverlappingOffers(t *testing.T) {
	type territoryCase struct {
		id          string
		offerAttrs  string
		wantCreated bool
	}
	scenarios := []struct {
		name        string
		now         time.Time
		startDate   string
		territories []territoryCase
	}{
		{
			name:      "overlapping dates",
			now:       time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
			startDate: "2027-01-02",
			territories: []territoryCase{
				{id: "USA", offerAttrs: `{"startDate":"2026-12-01","endDate":"2027-01-01"}`, wantCreated: true},
				{id: "CAN", offerAttrs: `{"startDate":"2026-12-01","endDate":"2027-01-15"}`, wantCreated: false},
				{id: "GBR", offerAttrs: `{"startDate":"2026-12-01"}`, wantCreated: false},
				{id: "DEU", offerAttrs: `{"endDate":"2027-01-02"}`, wantCreated: true},
				{id: "ESP", offerAttrs: `{"endDate":"2027-01-03"}`, wantCreated: false},
				{id: "JPN", wantCreated: true},
			},
		},
		{
			name:      "existing future offer holds the future slot",
			now:       time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
			startDate: "2027-01-10",
			territories: []territoryCase{
				{id: "FRA", offerAttrs: `{"startDate":"2027-01-01","endDate":"2027-01-07"}`, wantCreated: false},
				{id: "ITA", offerAttrs: `{"startDate":"2026-12-01","endDate":"2027-01-05"}`, wantCreated: true},
			},
		},
		{
			name: "default start is the Pacific pricing date",
			now:  time.Date(2026, 12, 22, 3, 0, 0, 0, time.UTC),
			territories: []territoryCase{
				{id: "ESP", offerAttrs: `{"startDate":"2026-12-01","endDate":"2026-12-22"}`, wantCreated: false},
				{id: "NLD", offerAttrs: `{"startDate":"2026-12-01","endDate":"2026-12-21"}`, wantCreated: true},
			},
		},
	}

	for _, sc := range scenarios {
		territories := sc.territories
		var available, offers []string
		var wantPosts, wantSkips []string
		for _, tt := range territories {
			available = append(available, `{"type":"territories","id":"`+tt.id+`"}`)
			if tt.offerAttrs != "" {
				offers = append(offers, `{"type":"subscriptionIntroductoryOffers","id":"offer-`+tt.id+`","attributes":`+tt.offerAttrs+`,"relationships":{"territory":{"data":{"type":"territories","id":"`+tt.id+`"}}}}`)
			}
			if tt.wantCreated {
				wantPosts = append(wantPosts, tt.id)
			} else {
				wantSkips = append(wantSkips, tt.id)
			}
		}

		for _, dryRun := range []bool{false, true} {
			var mu sync.Mutex
			var posts []string
			rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/subscriptionAvailability":
					return introJSONResp(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1"}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionAvailabilities/avail-1/availableTerritories":
					return introJSONResp(http.StatusOK, `{"data":[`+strings.Join(available, ",")+`],"links":{}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/introductoryOffers":
					return introJSONResp(http.StatusOK, `{"data":[`+strings.Join(offers, ",")+`],"links":{}}`), nil
				case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionIntroductoryOffers":
					var payload struct {
						Data struct {
							Relationships struct {
								Territory struct {
									Data struct {
										ID string `json:"id"`
									} `json:"data"`
								} `json:"territory"`
							} `json:"relationships"`
						} `json:"data"`
					}
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
						t.Errorf("decode create payload: %v", err)
						return introJSONResp(http.StatusBadRequest, `{}`), nil
					}
					terr := payload.Data.Relationships.Territory.Data.ID
					mu.Lock()
					posts = append(posts, terr)
					mu.Unlock()
					return introJSONResp(http.StatusCreated, `{"data":{"type":"subscriptionIntroductoryOffers","id":"created-`+terr+`"}}`), nil
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
					return introJSONResp(http.StatusNotFound, `{}`), nil
				}
			})

			d, stdout := newIntroBulkTestDeps(t, rt)
			d.Now = func() time.Time { return sc.now }
			cmd := newSubscriptionsIntroductoryOffersCreateCommand(d)
			args := []string{
				"--subscription-id", "8000000001",
				"--offer-duration", "ONE_MONTH",
				"--offer-mode", "FREE_TRIAL",
				"--number-of-periods", "1",
				"--all-territories",
				"--workers", "1",
				"--output", "json",
			}
			if sc.startDate != "" {
				args = append(args, "--start-date", sc.startDate)
			}
			if dryRun {
				args = append(args, "--dry-run")
			}
			if err := cmd.FlagSet.Parse(args); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			if err := cmd.Exec(context.Background(), nil); err != nil {
				t.Fatalf("%s dryRun=%v: unexpected error: %v", sc.name, dryRun, err)
			}

			wantPostsForRun := wantPosts
			if dryRun {
				wantPostsForRun = nil
			}
			if strings.Join(posts, ",") != strings.Join(wantPostsForRun, ",") {
				t.Fatalf("%s dryRun=%v: POSTs = %v, want %v", sc.name, dryRun, posts, wantPostsForRun)
			}

			var summary asc.SubscriptionIntroductoryOfferCreateSummary
			if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
				t.Fatalf("unmarshal summary: %v (stdout=%q)", err, stdout.String())
			}
			var gotSkips []string
			for _, skip := range summary.Skips {
				gotSkips = append(gotSkips, skip.Territory)
			}
			if summary.Total != len(territories) || summary.Created != len(wantPosts) || summary.Skipped != len(wantSkips) || summary.Failed != 0 {
				t.Fatalf("%s dryRun=%v: unexpected counts: %+v", sc.name, dryRun, summary)
			}
			if strings.Join(gotSkips, ",") != strings.Join(wantSkips, ",") {
				t.Fatalf("%s dryRun=%v: skips = %v, want %v", sc.name, dryRun, gotSkips, wantSkips)
			}
		}
	}
}

// Both bulk deletes refuse a listed territory without a match, so repeating
// the original list after a partial success would fail.
func TestBulkDeletePartialFailureNamesUnfinishedTerritories(t *testing.T) {
	row := func(resourceType, territory string) string {
		return `{"type":"` + resourceType + `","id":"` + territory + `","attributes":{"startDate":"2099-01-15"},"relationships":{"territory":{"data":{"type":"territories","id":"` + territory + `"}}}}`
	}
	for _, tc := range []struct {
		name, resourceType, list string
		status                   int
		lostAnswer               bool
		wantHint, wantRemaining  string
		command                  func(*shared.Deps) *ffcli.Command
	}{
		{"prices rate limited", "subscriptionPrices", "prices", 429, false, `--territory "GBR"`, `["GBR"]`, newSubscriptionsPricesDeleteCommand},
		{"prices server error", "subscriptionPrices", "prices", 500, false, "prices delete --subscription-id SUB_ID --all-territories --dry-run", `["GBR"]`, newSubscriptionsPricesDeleteCommand},
		{"prices lost answer and rate limited", "subscriptionPrices", "prices", 429, true, "prices delete --subscription-id SUB_ID --all-territories --dry-run", `["USA","GBR"]`, newSubscriptionsPricesDeleteCommand},
		{"introductory offers rate limited", "subscriptionIntroductoryOffers", "introductoryOffers", 429, false, `--territory "GBR"`, `["GBR"]`, newSubscriptionsIntroductoryOffersDeleteCommand},
		{"introductory offers server error", "subscriptionIntroductoryOffers", "introductoryOffers", 500, false, "introductory list --subscription-id SUB_ID --include territory --paginate", `["GBR"]`, newSubscriptionsIntroductoryOffersDeleteCommand},
		{"introductory offers lost answer and rate limited", "subscriptionIntroductoryOffers", "introductoryOffers", 429, true, "introductory list --subscription-id SUB_ID --include territory --paginate", `["USA","GBR"]`, newSubscriptionsIntroductoryOffersDeleteCommand},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_MAX_RETRIES", "0")
			rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/"+tc.list:
					return introJSONResp(http.StatusOK, `{"data":[`+row(tc.resourceType, "USA")+`,`+row(tc.resourceType, "FRA")+`,`+row(tc.resourceType, "GBR")+`],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptions/8000000001/`+tc.list+`"}}`), nil
				case req.Method == http.MethodDelete && req.URL.Path == "/v1/"+tc.resourceType+"/USA":
					if tc.lostAnswer {
						return nil, io.ErrUnexpectedEOF
					}
					return introJSONResp(http.StatusNoContent, ""), nil
				case req.Method == http.MethodDelete && req.URL.Path == "/v1/"+tc.resourceType+"/FRA":
					return introJSONResp(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource with id 'FRA'"}]}`), nil
				case req.Method == http.MethodDelete && req.URL.Path == "/v1/"+tc.resourceType+"/GBR":
					return introJSONResp(tc.status, `{"errors":[{"status":"`+strconv.Itoa(tc.status)+`","code":"UNEXPECTED_ERROR","title":"An unexpected error occurred.","detail":"Apple error detail."}]}`), nil
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
					return introJSONResp(http.StatusInternalServerError, `{}`), nil
				}
			})
			d, stdout := newIntroBulkTestDeps(t, rt)
			err := tc.command(d).ParseAndRun(context.Background(), []string{"--subscription-id", "8000000001", "--territory", "USA,FRA,GBR", "--workers", "1", "--confirm", "--output", "json"})
			var hinted *shared.HintedError
			if !errors.As(err, &hinted) || !strings.Contains(hinted.Hint, tc.wantHint) {
				t.Fatalf("err = %v, hint = %+v, want %q", err, hinted, tc.wantHint)
			}
			if jsonHint := shared.JSONRecoveryHint(err); strings.Contains(jsonHint, "list what is left first") != strings.Contains(tc.wantHint, "SUB_ID") {
				t.Fatalf("JSON hint = %q, must match the text hint", jsonHint)
			}
			if !strings.Contains(stdout.String(), `"remainingTerritories":`+tc.wantRemaining) {
				t.Fatalf("stdout = %s, want remaining territories %s", stdout.String(), tc.wantRemaining)
			}
		})
	}
}
