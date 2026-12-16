package subscriptions

import (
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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestParseSubscriptionIntroductoryOffersImportCSVHeader_StripsUTF8BOM(t *testing.T) {
	got, err := parseSubscriptionIntroductoryOffersImportCSVHeader(shared.DefaultDeps(), []string{"\ufeffterritory", "offer_mode"})
	if err != nil {
		t.Fatalf("parseSubscriptionIntroductoryOffersImportCSVHeader() error: %v", err)
	}
	if got["territory"] != 0 {
		t.Fatalf("expected territory column at index 0, got %d", got["territory"])
	}
	if got["offer_mode"] != 1 {
		t.Fatalf("expected offer_mode column at index 1, got %d", got["offer_mode"])
	}
}

func TestWriteSubscriptionIntroductoryOfferImportFailureArtifact_ReturnsWriteError(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".asc", []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	_, err := writeSubscriptionIntroductoryOfferImportFailureArtifact(shared.DefaultDeps(), &subscriptionIntroductoryOfferImportSummary{
		Failed:  1,
		Results: []subscriptionIntroductoryOfferImportResultItem{{Status: "failed"}},
	})
	if err == nil {
		t.Fatal("expected write error, got nil")
	}
}

func TestSubscriptionIntroductoryOfferImportStateMatchesImmediateUpfrontOffer(t *testing.T) {
	index := &subscriptionIntroductoryOfferImportStateIndex{
		now: time.Date(2026, time.June, 24, 12, 0, 0, 0, time.UTC),
		offers: []subscriptionIntroductoryOfferImportResolvedRow{{
			territory:       "USA",
			offerMode:       "FREE_TRIAL",
			offerDuration:   "ONE_WEEK",
			numberOfPeriods: 1,
			startDate:       "2026-06-23",
			planType:        asc.SubscriptionPlanTypeUpfront,
		}},
	}
	target := subscriptionIntroductoryOfferImportResolvedRow{
		territory:       "USA",
		offerMode:       "FREE_TRIAL",
		offerDuration:   "ONE_WEEK",
		numberOfPeriods: 1,
		planType:        asc.SubscriptionPlanTypeUpfront,
	}
	if !index.matches(target) {
		t.Fatal("expected an already-active UPFRONT offer to match an immediate target")
	}

	index.offers[0].startDate = "2026-06-25"
	if index.matches(target) {
		t.Fatal("expected a future offer not to match an immediate target")
	}

	index.offers[0].startDate = "2026-06-23"
	index.offers[0].planType = asc.SubscriptionPlanTypeMonthly
	if index.matches(target) {
		t.Fatal("expected a MONTHLY offer not to match an UPFRONT target")
	}
}

func TestSubscriptionIntroductoryOfferImportStateUsesUSPacificDay(t *testing.T) {
	target := subscriptionIntroductoryOfferImportResolvedRow{
		territory:       "USA",
		offerMode:       "FREE_TRIAL",
		offerDuration:   "ONE_WEEK",
		numberOfPeriods: 1,
		planType:        asc.SubscriptionPlanTypeUpfront,
	}
	scheduled := target
	scheduled.startDate = "2026-06-25"

	// 17:30 PDT on 2026-06-24: an offer starting 2026-06-25 is still
	// scheduled, so it does not satisfy an immediate target.
	beforePacificMidnight := time.Date(2026, time.June, 25, 0, 30, 0, 0, time.UTC)
	index := &subscriptionIntroductoryOfferImportStateIndex{
		now:    beforePacificMidnight,
		offers: []subscriptionIntroductoryOfferImportResolvedRow{scheduled},
	}
	if index.matches(target) {
		t.Fatal("expected an offer starting on the next Pacific day not to match an immediate target")
	}

	index.now = time.Date(2026, time.June, 25, 7, 0, 0, 0, time.UTC)
	if !index.matches(target) {
		t.Fatal("expected the offer to match an immediate target from Pacific midnight")
	}

	recorded := &subscriptionIntroductoryOfferImportStateIndex{now: beforePacificMidnight}
	recorded.add(target)
	if len(recorded.offers) != 1 || recorded.offers[0].startDate != "2026-06-24" {
		t.Fatalf("expected the immediate offer recorded on the Pacific date 2026-06-24, got %+v", recorded.offers)
	}
}

func TestSubscriptionIntroductoryOfferImportReconcilesAcrossPacificMidnight(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	// 23:59 PDT on 2026-06-24.
	current := time.Date(2026, time.June, 25, 6, 59, 0, 0, time.UTC)
	d := shared.DefaultDeps()
	d.Now = func() time.Time {
		return current
	}

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	http.DefaultTransport = introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/sub-1/introductoryOffers" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
		// The read finishes after Pacific midnight, when Apple reports the
		// immediate offer on the new Pacific date.
		current = time.Date(2026, time.June, 25, 7, 1, 0, 0, time.UTC)
		body := `{"data":[{"type":"subscriptionIntroductoryOffers","id":"offer-1","attributes":{"startDate":"2026-06-25","duration":"ONE_WEEK","offerMode":"FREE_TRIAL","numberOfPeriods":1,"targetSubscriptionPlanType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{}}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
	})
	client, err := asc.NewClientFromPEM("KEY123", "issuer", introImportTestPrivateKeyPEM(t))
	if err != nil {
		t.Fatalf("NewClientFromPEM() error: %v", err)
	}

	target := subscriptionIntroductoryOfferImportResolvedRow{
		territory: "USA", offerMode: "FREE_TRIAL", offerDuration: "ONE_WEEK", numberOfPeriods: 1, planType: asc.SubscriptionPlanTypeUpfront,
	}
	mutations := 0
	status, err := runReconciledMutation(
		context.Background(),
		shared.DefaultDeps(),
		func(readbackCtx context.Context) (bool, error) {
			index, err := fetchSubscriptionIntroductoryOfferImportState(readbackCtx, d, client, "sub-1")
			if err != nil {
				return false, err
			}
			return index.matches(target), nil
		},
		func(context.Context) error {
			mutations++
			return &asc.RetryableError{Err: errors.New("ambiguous timeout")}
		},
	)
	if err != nil {
		t.Fatalf("runReconciledMutation() error: %v", err)
	}
	if status != reconciledMutationReconciled || mutations != 1 {
		t.Fatalf("unexpected midnight recovery: status=%q mutations=%d", status, mutations)
	}
}

type introImportRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn introImportRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func introImportTestPrivateKeyPEM(t testing.TB) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey() error: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func TestSubscriptionsIntroductoryOffersImport_WorkersValidation(t *testing.T) {
	csvPath := filepath.Join(t.TempDir(), "offers.csv")
	if err := os.WriteFile(csvPath, []byte("territory\nUSA\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	for _, tc := range []struct {
		args    []string
		wantErr string
	}{
		{[]string{"--workers", "0"}, "--workers must be between 1 and 16"},
		{[]string{"--workers", "17"}, "--workers must be between 1 and 16"},
		{[]string{"--workers", "4", "--continue-on-error=false"}, "--workers cannot exceed 1 with --continue-on-error=false"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			d, stderr := newSubscriptionsTestDeps()
			cmd := newSubscriptionsIntroductoryOffersImportCommand(d)
			err := cmd.ParseAndRun(context.Background(), append([]string{
				"--subscription-id", "8000000003",
				"--input", csvPath,
				"--offer-duration", "ONE_WEEK",
				"--offer-mode", "FREE_TRIAL",
				"--number-of-periods", "1",
				"--dry-run",
			}, tc.args...))
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected flag.ErrHelp, got %v", err)
			}
			if !strings.Contains(stderr.String(), tc.wantErr) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.wantErr)
			}
		})
	}

	t.Run("workers=0 rejected before confirm", func(t *testing.T) {
		d, stderr := newSubscriptionsTestDeps()
		cmd := newSubscriptionsIntroductoryOffersImportCommand(d)
		err := cmd.ParseAndRun(context.Background(), []string{
			"--subscription-id", "8000000003",
			"--input", csvPath,
			"--offer-duration", "ONE_WEEK",
			"--offer-mode", "FREE_TRIAL",
			"--number-of-periods", "1",
			"--workers", "0",
		})
		if !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("expected flag.ErrHelp, got %v", err)
		}
		if !strings.Contains(stderr.String(), "--workers must be between 1 and 16") {
			t.Fatalf("stderr = %q, want --workers range error before --confirm", stderr.String())
		}
	})
}

func TestSubscriptionsIntroductoryOffersImport_ConcurrentWorkersPreservesCSVOrder(t *testing.T) {
	t.Chdir(t.TempDir())

	var postInFlight atomic.Int32
	postBarrier := make(chan struct{})
	var closePostOnce sync.Once

	rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000003/introductoryOffers":
			return pricesImportJSONResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionIntroductoryOffers":
			var payload map[string]any
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Errorf("decode payload: %v", err)
				return nil, err
			}
			data := payload["data"].(map[string]any)
			relationships := data["relationships"].(map[string]any)
			territory, _ := relationships["territory"].(map[string]any)["data"].(map[string]any)["id"].(string)

			if postInFlight.Add(1) >= 2 {
				closePostOnce.Do(func() { close(postBarrier) })
			}
			defer postInFlight.Add(-1)
			select {
			case <-postBarrier:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
			if territory == "GBR" {
				return pricesImportJSONResponse(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","title":"Unprocessable Entity","detail":"invalid intro offer"}]}`), nil
			}
			return pricesImportJSONResponse(http.StatusCreated, `{"data":{"type":"subscriptionIntroductoryOffers","id":"offer-created"}}`), nil
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return pricesImportJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","detail":"unexpected"}]}`), nil
		}
	})

	csvPath := filepath.Join(t.TempDir(), "offers.csv")
	if err := os.WriteFile(csvPath, []byte("territory\nUSA\nCAN\nGBR\nDEU\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	d, stdout := newPricesImportTestDeps(t, rt, time.Date(2026, time.September, 30, 12, 0, 0, 0, time.UTC))
	cmd := newSubscriptionsIntroductoryOffersImportCommand(d)
	runErr := cmd.ParseAndRun(context.Background(), []string{
		"--subscription-id", "8000000003",
		"--input", csvPath,
		"--offer-duration", "ONE_WEEK",
		"--offer-mode", "FREE_TRIAL",
		"--number-of-periods", "1",
		"--workers", "4",
		"--output", "json",
		"--confirm",
	})
	if runErr == nil {
		t.Fatal("expected reported error for failed GBR offer")
	}

	var summary subscriptionIntroductoryOfferImportSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal summary: %v\nstdout=%s", err, stdout.String())
	}
	if summary.Total != 4 || summary.Created != 3 || summary.Failed != 1 {
		t.Fatalf("unexpected counts: %+v", summary)
	}
	wantTerritories := []string{"USA", "CAN", "GBR", "DEU"}
	wantStatuses := []string{"created", "created", "failed", "created"}
	if len(summary.Results) != len(wantTerritories) {
		t.Fatalf("results len = %d, want %d", len(summary.Results), len(wantTerritories))
	}
	for i, wantTerritory := range wantTerritories {
		got := summary.Results[i]
		if got.Row != i+1 || got.Territory != wantTerritory || got.Status != wantStatuses[i] {
			t.Fatalf("result[%d] = %+v, want row=%d territory=%s status=%s", i, got, i+1, wantTerritory, wantStatuses[i])
		}
	}
	if len(summary.Failures) != 1 || summary.Failures[0].Row != 3 || summary.Failures[0].Territory != "GBR" {
		t.Fatalf("unexpected failures: %+v", summary.Failures)
	}
}

func TestSubscriptionsIntroductoryOffersImport_DuplicateTerritoryRowsSerializeAndSkipSecondPost(t *testing.T) {
	t.Chdir(t.TempDir())

	var mu sync.Mutex
	postCounts := make(map[string]int)
	var postInFlight atomic.Int32
	postBarrier := make(chan struct{})
	var closePostOnce sync.Once

	rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000003/introductoryOffers":
			return pricesImportJSONResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionIntroductoryOffers":
			var payload map[string]any
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Errorf("decode payload: %v", err)
				return nil, err
			}
			data := payload["data"].(map[string]any)
			relationships := data["relationships"].(map[string]any)
			territory, _ := relationships["territory"].(map[string]any)["data"].(map[string]any)["id"].(string)

			mu.Lock()
			postCounts[territory]++
			mu.Unlock()

			if postInFlight.Add(1) >= 2 {
				closePostOnce.Do(func() { close(postBarrier) })
			}
			defer postInFlight.Add(-1)
			select {
			case <-postBarrier:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
			return pricesImportJSONResponse(http.StatusCreated, `{"data":{"type":"subscriptionIntroductoryOffers","id":"offer-created"}}`), nil
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return pricesImportJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","detail":"unexpected"}]}`), nil
		}
	})

	csvPath := filepath.Join(t.TempDir(), "offers.csv")
	if err := os.WriteFile(csvPath, []byte("territory\nUSA\nUSA\nCAN\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	d, stdout := newPricesImportTestDeps(t, rt, time.Date(2026, time.September, 30, 12, 0, 0, 0, time.UTC))
	cmd := newSubscriptionsIntroductoryOffersImportCommand(d)
	if err := cmd.ParseAndRun(context.Background(), []string{
		"--subscription-id", "8000000003",
		"--input", csvPath,
		"--offer-duration", "ONE_WEEK",
		"--offer-mode", "FREE_TRIAL",
		"--number-of-periods", "1",
		"--workers", "4",
		"--output", "json",
		"--confirm",
	}); err != nil {
		t.Fatalf("ParseAndRun() error: %v", err)
	}

	var summary subscriptionIntroductoryOfferImportSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal summary: %v\nstdout=%s", err, stdout.String())
	}
	if summary.Total != 3 || summary.Created != 2 || summary.Skipped != 1 || summary.Failed != 0 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if postCounts["USA"] != 1 || postCounts["CAN"] != 1 {
		t.Fatalf("expected 1 POST for USA and 1 POST for CAN, got %v", postCounts)
	}
	wantTerritories := []string{"USA", "USA", "CAN"}
	wantStatuses := []string{"created", "skipped", "created"}
	if len(summary.Results) != len(wantTerritories) {
		t.Fatalf("results len = %d, want %d", len(summary.Results), len(wantTerritories))
	}
	for i, wantTerritory := range wantTerritories {
		got := summary.Results[i]
		if got.Row != i+1 || got.Territory != wantTerritory || got.Status != wantStatuses[i] {
			t.Fatalf("result[%d] = %+v, want row=%d territory=%s status=%s", i, got, i+1, wantTerritory, wantStatuses[i])
		}
	}
}
