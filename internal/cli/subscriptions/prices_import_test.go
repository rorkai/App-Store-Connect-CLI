package subscriptions

import (
	"bytes"
	"context"
	"encoding/json"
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
	"testing/iotest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestReadSubscriptionPricesImportCSV_SupportsHeaderAliases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prices.csv")
	body := "" +
		"Countries or Regions,Currency Code,Price,start_date,preserved,ignored\n" +
		"USA,USD,19.99,2026-03-01,false,foo\n" +
		"Afghanistan,AFN,299.00,2026-03-01,true,bar\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	rows, err := readSubscriptionPricesImportCSV(shared.DefaultDeps(), path)
	if err != nil {
		t.Fatalf("readSubscriptionPricesImportCSV() error: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
	if rows[0].territory != "USA" || rows[0].currencyCode != "USD" || rows[0].price != "19.99" {
		t.Fatalf("unexpected row[0]: %+v", rows[0])
	}
	if !rows[1].preserveSet || !rows[1].preserveCurrentPrice {
		t.Fatalf("expected row[1] preserved=true, got %+v", rows[1])
	}
}

func TestReadSubscriptionPricesImportCSV_DuplicateKnownColumnReturnsUsageError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prices.csv")
	body := "" +
		"territory,Countries or Regions,price\n" +
		"USA,USA,19.99\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	_, err := readSubscriptionPricesImportCSV(shared.DefaultDeps(), path)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp, got %v", err)
	}
}

func TestReadSubscriptionPricesImportCSV_InvalidDateReturnsUsageError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prices.csv")
	body := "" +
		"territory,price,start_date\n" +
		"USA,19.99,2026-13-01\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	_, err := readSubscriptionPricesImportCSV(shared.DefaultDeps(), path)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp, got %v", err)
	}
}

func TestReadSubscriptionPricesImportCSV_InvalidBooleanReturnsUsageError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prices.csv")
	body := "" +
		"territory,price,preserve_current_price\n" +
		"USA,19.99,yes\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	_, err := readSubscriptionPricesImportCSV(shared.DefaultDeps(), path)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp, got %v", err)
	}
}

func TestResolveSubscriptionPriceImportTerritoryID_MapsCommonNames(t *testing.T) {
	got, err := resolveSubscriptionPriceImportTerritoryID("Afghanistan")
	if err != nil {
		t.Fatalf("resolveSubscriptionPriceImportTerritoryID() error: %v", err)
	}
	if got != "AFG" {
		t.Fatalf("expected AFG, got %q", got)
	}
}

func TestResolveSubscriptionPriceImportTerritoryID_RejectsUnknownThreeLetterCode(t *testing.T) {
	_, err := resolveSubscriptionPriceImportTerritoryID("ZZZ")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestResolveSubscriptionPriceImportTerritoryID_AcceptsSupportedThreeLetterCodeWithoutDisplayName(t *testing.T) {
	got, err := resolveSubscriptionPriceImportTerritoryID("ANT")
	if err != nil {
		t.Fatalf("resolveSubscriptionPriceImportTerritoryID() error: %v", err)
	}
	if got != "ANT" {
		t.Fatalf("expected ANT, got %q", got)
	}
}

func TestResolveSubscriptionPriceImportTerritoryID_RejectsTerritoriesOutsideASCSet(t *testing.T) {
	tests := []string{"ATA", "AQ", "Antarctica"}

	for _, input := range tests {
		t.Run(input, func(t *testing.T) {
			_, err := resolveSubscriptionPriceImportTerritoryID(input)
			if err == nil {
				t.Fatalf("expected error for %q, got nil", input)
			}
		})
	}
}

func TestWriteSubscriptionPriceImportFailureArtifact_ReturnsWriteError(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".asc", []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	_, err := writeSubscriptionPriceImportFailureArtifact(shared.DefaultDeps(), &subscriptionPriceImportSummary{
		Failed:  1,
		Results: []subscriptionPriceImportResultItem{{Status: "failed"}},
	})
	if err == nil {
		t.Fatal("expected write error, got nil")
	}
}

func TestSubscriptionPriceImportStateMatchesIgnoresUnspecifiedPreservedValue(t *testing.T) {
	index := &subscriptionPriceImportStateIndex{
		states: []subscriptionPriceImportState{{
			territoryID:          "USA",
			pricePointID:         "pp-usa",
			startDate:            "2026-07-01",
			preserveCurrentPrice: true,
			planType:             asc.SubscriptionPlanTypeUpfront,
		}},
	}
	target := subscriptionPriceImportResolvedRow{
		territoryID:  "USA",
		pricePointID: "pp-usa",
		startDate:    "2026-07-01",
		preserveSet:  false,
		planType:     asc.SubscriptionPlanTypeUpfront,
	}

	if !index.matches(target) {
		t.Fatal("expected omitted preserved value to match either remote state")
	}
}

func TestSubscriptionPriceImportStateMatchesCanonicalSameDayPrice(t *testing.T) {
	index := &subscriptionPriceImportStateIndex{
		now: time.Date(2026, time.July, 2, 12, 0, 0, 0, time.UTC),
		states: []subscriptionPriceImportState{
			{territoryID: "USA", pricePointID: "target", startDate: "2026-07-01", preserveCurrentPrice: true, planType: asc.SubscriptionPlanTypeUpfront},
			{territoryID: "USA", pricePointID: "canonical", startDate: "2026-07-01", preserveCurrentPrice: false, planType: asc.SubscriptionPlanTypeUpfront},
		},
	}
	target := subscriptionPriceImportResolvedRow{
		territoryID:  "USA",
		pricePointID: "target",
		planType:     asc.SubscriptionPlanTypeUpfront,
	}
	if index.matches(target) {
		t.Fatal("expected the same-day non-preserved canonical price to win")
	}

	target.pricePointID = "canonical"
	if !index.matches(target) {
		t.Fatal("expected the canonical non-preserved price to match")
	}
}

func TestSubscriptionPriceImportStateSelectsCanonicalWhenPreserveIsExplicit(t *testing.T) {
	index := &subscriptionPriceImportStateIndex{
		now: time.Date(2026, time.July, 2, 12, 0, 0, 0, time.UTC),
		states: []subscriptionPriceImportState{
			{territoryID: "USA", pricePointID: "target", startDate: "2026-07-01", preserveCurrentPrice: true, planType: asc.SubscriptionPlanTypeUpfront},
			{territoryID: "USA", pricePointID: "canonical", startDate: "2026-07-01", preserveCurrentPrice: false, planType: asc.SubscriptionPlanTypeUpfront},
		},
	}
	target := subscriptionPriceImportResolvedRow{
		territoryID:          "USA",
		pricePointID:         "target",
		preserveSet:          true,
		preserveCurrentPrice: true,
		planType:             asc.SubscriptionPlanTypeUpfront,
	}
	if index.matches(target) {
		t.Fatal("expected explicit preserved matching to compare against the canonical row")
	}

	target.pricePointID = "canonical"
	if !index.matches(target) {
		t.Fatal("expected preserveCurrentPrice not to be compared with the canonical row's historical preserved state")
	}
}

func TestSubscriptionPriceImportStateExplicitDateMatchesEitherPreservedValue(t *testing.T) {
	index := &subscriptionPriceImportStateIndex{
		states: []subscriptionPriceImportState{
			{territoryID: "USA", pricePointID: "target", startDate: "2026-07-01", preserveCurrentPrice: true, planType: asc.SubscriptionPlanTypeUpfront},
			{territoryID: "USA", pricePointID: "other", startDate: "2026-07-01", preserveCurrentPrice: false, planType: asc.SubscriptionPlanTypeUpfront},
		},
	}
	target := subscriptionPriceImportResolvedRow{
		territoryID: "USA", pricePointID: "target", startDate: "2026-07-01", planType: asc.SubscriptionPlanTypeUpfront,
	}
	if !index.matches(target) {
		t.Fatal("expected an explicit-date target with omitted preserve to match either preserved value")
	}
}

func TestSubscriptionPriceImportStateExplicitDateIgnoresCreatePreserveOption(t *testing.T) {
	index := &subscriptionPriceImportStateIndex{
		states: []subscriptionPriceImportState{
			{territoryID: "USA", pricePointID: "target", startDate: "2026-08-15", preserveCurrentPrice: false, planType: asc.SubscriptionPlanTypeUpfront},
		},
	}
	target := subscriptionPriceImportResolvedRow{
		territoryID:          "USA",
		pricePointID:         "target",
		startDate:            "2026-08-15",
		preserveSet:          true,
		preserveCurrentPrice: true,
		planType:             asc.SubscriptionPlanTypeUpfront,
	}
	if !index.matches(target) {
		t.Fatal("expected preserveCurrentPrice create option not to be compared with response preserved state")
	}
}

func TestSubscriptionPriceImportStateRejectsMonthlyPrice(t *testing.T) {
	index := &subscriptionPriceImportStateIndex{
		now: time.Date(2026, time.July, 2, 12, 0, 0, 0, time.UTC),
		states: []subscriptionPriceImportState{{
			territoryID: "USA", pricePointID: "pp-usa", startDate: "2026-07-01", planType: asc.SubscriptionPlanTypeMonthly,
		}},
	}
	target := subscriptionPriceImportResolvedRow{
		territoryID: "USA", pricePointID: "pp-usa", planType: asc.SubscriptionPlanTypeUpfront,
	}
	if index.matches(target) {
		t.Fatal("expected a MONTHLY price not to satisfy an UPFRONT import")
	}
}

func TestSubscriptionPriceImportStateUsesUSPacificDay(t *testing.T) {
	// The 2026-10-01 price ends the 2026-01-01 price on its start date.
	states := []subscriptionPriceImportState{
		{territoryID: "USA", pricePointID: "pp-old", startDate: "2026-01-01", planType: asc.SubscriptionPlanTypeUpfront},
		{territoryID: "USA", pricePointID: "pp-new", startDate: "2026-10-01", planType: asc.SubscriptionPlanTypeUpfront},
	}
	tests := []struct {
		name    string
		now     time.Time
		current string
	}{
		// 17:30 PDT on 2026-09-30: the 2026-10-01 price is still scheduled.
		{name: "00:30 UTC is the previous Pacific day", now: time.Date(2026, time.October, 1, 0, 30, 0, 0, time.UTC), current: "pp-old"},
		{name: "Pacific midnight starts the next price", now: time.Date(2026, time.October, 1, 7, 0, 0, 0, time.UTC), current: "pp-new"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			index := &subscriptionPriceImportStateIndex{now: test.now, states: states}
			for _, pricePointID := range []string{"pp-old", "pp-new"} {
				target := subscriptionPriceImportResolvedRow{
					territoryID:  "USA",
					pricePointID: pricePointID,
					planType:     asc.SubscriptionPlanTypeUpfront,
				}
				if got, want := index.matches(target), pricePointID == test.current; got != want {
					t.Fatalf("matches(%s) = %t, want %t", pricePointID, got, want)
				}
			}
		})
	}
}

func TestSubscriptionPriceImportStateAddRecordsUSPacificDate(t *testing.T) {
	index := &subscriptionPriceImportStateIndex{now: time.Date(2026, time.October, 1, 0, 30, 0, 0, time.UTC)}
	index.add(subscriptionPriceImportResolvedRow{
		territoryID:  "USA",
		pricePointID: "pp-new",
		planType:     asc.SubscriptionPlanTypeUpfront,
	})
	if len(index.states) != 1 || index.states[0].startDate != "2026-09-30" {
		t.Fatalf("expected the immediate price recorded on the Pacific date 2026-09-30, got %+v", index.states)
	}
}

func newPricesImportTestDeps(t *testing.T, rt http.RoundTripper, now time.Time) (*shared.Deps, *bytes.Buffer) {
	t.Helper()
	t.Setenv("ASC_MAX_RETRIES", "0")
	asc.ResetConfigCacheForTest()
	t.Cleanup(asc.ResetConfigCacheForTest)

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
	if !now.IsZero() {
		d.Now = func() time.Time { return now }
	}
	return d, &stdout
}

// allowPricesImportRetry turns one retry on, without a wait before it.
func allowPricesImportRetry(t *testing.T, d *shared.Deps) {
	t.Helper()
	t.Setenv("ASC_MAX_RETRIES", "1")
	asc.ResetConfigCacheForTest()
	d.After = func(time.Duration) <-chan time.Time {
		done := make(chan time.Time)
		close(done)
		return done
	}
}

// withPricesImportPricePoints answers price point reads with the points the
// test CSV files name and passes every other request to rt.
func withPricesImportPricePoints(rt http.RoundTripper) http.RoundTripper {
	points := map[string]map[string]string{
		"USA": {"pp-usa": "9.99", "pp-usa-explicit": "9.99", "pp-usa-auto": "10.99"},
		"CAN": {"pp-can": "12.99", "pp-can-auto": "12.99"},
		"GBR": {"pp-gbr": "8.99"},
	}
	return introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || !strings.HasSuffix(req.URL.Path, "/pricePoints") {
			return rt.RoundTrip(req)
		}
		var data []string
		for id, price := range points[req.URL.Query().Get("filter[territory]")] {
			data = append(data, `{"type":"subscriptionPricePoints","id":"`+id+`","attributes":{"customerPrice":"`+price+`"}}`)
		}
		return pricesImportJSONResponse(http.StatusOK, `{"data":[`+strings.Join(data, ",")+`],"links":{}}`), nil
	})
}

func pricesImportJSONResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}
}

func TestSubscriptionsPricesImport_WorkersFlagValidation(t *testing.T) {
	csvPath := filepath.Join(t.TempDir(), "prices.csv")
	if err := os.WriteFile(csvPath, []byte("territory,price,price_point_id\nUSA,9.99,pp-usa\n"), 0o600); err != nil {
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
			cmd := newSubscriptionsPricesImportCommand(d)
			err := cmd.ParseAndRun(context.Background(), append([]string{
				"--subscription-id", "8000000001",
				"--input", csvPath,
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
		cmd := newSubscriptionsPricesImportCommand(d)
		err := cmd.ParseAndRun(context.Background(), []string{
			"--subscription-id", "8000000001",
			"--input", csvPath,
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

func TestSubscriptionsPricesImport_ConcurrentWorkersPreservesCSVOrder(t *testing.T) {
	t.Chdir(t.TempDir())

	var inFlight atomic.Int32
	barrier := make(chan struct{})
	var closeOnce sync.Once

	var postInFlight atomic.Int32
	postBarrier := make(chan struct{})
	var closePostOnce sync.Once

	rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
			return pricesImportJSONResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/pricePoints":
			territory := req.URL.Query().Get("filter[territory]")
			if inFlight.Add(1) >= 2 {
				closeOnce.Do(func() { close(barrier) })
			}
			defer inFlight.Add(-1)
			select {
			case <-barrier:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
			if territory == "GBR" {
				return pricesImportJSONResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
			}
			body := `{"data":[{"type":"subscriptionPricePoints","id":"pp-` + strings.ToLower(territory) + `","attributes":{"customerPrice":"9.99"}}],"links":{}}`
			return pricesImportJSONResponse(http.StatusOK, body), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
			if postInFlight.Add(1) >= 2 {
				closePostOnce.Do(func() { close(postBarrier) })
			}
			defer postInFlight.Add(-1)
			select {
			case <-postBarrier:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
			return pricesImportJSONResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-created"}}`), nil
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return pricesImportJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","detail":"unexpected"}]}`), nil
		}
	})

	csvPath := filepath.Join(t.TempDir(), "prices.csv")
	csvBody := "territory,price\nUSA,9.99\nCAN,9.99\nGBR,9.99\nDEU,9.99\n"
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	d, stdout := newPricesImportTestDeps(t, rt, time.Date(2026, time.September, 30, 12, 0, 0, 0, time.UTC))
	cmd := newSubscriptionsPricesImportCommand(d)
	runErr := cmd.ParseAndRun(context.Background(), []string{
		"--subscription-id", "8000000001",
		"--input", csvPath,
		"--workers", "4",
		"--output", "json",
		"--confirm",
	})
	if runErr == nil {
		t.Fatal("expected reported error for missing GBR price point")
	}

	var summary subscriptionPriceImportSummary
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

func TestSubscriptionsPricesImport_FailFastStopsDeterministically(t *testing.T) {
	t.Chdir(t.TempDir())

	var posts atomic.Int32
	rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
			return pricesImportJSONResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
			posts.Add(1)
			return pricesImportJSONResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-created"}}`), nil
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return pricesImportJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","detail":"unexpected"}]}`), nil
		}
	})

	csvPath := filepath.Join(t.TempDir(), "prices.csv")
	csvBody := "territory,price,price_point_id\nUSA,9.99,pp-usa\nAtlantis,9.99,pp-bad\nCAN,9.99,pp-can\n"
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	d, stdout := newPricesImportTestDeps(t, withPricesImportPricePoints(rt), time.Date(2026, time.September, 30, 12, 0, 0, 0, time.UTC))
	cmd := newSubscriptionsPricesImportCommand(d)
	runErr := cmd.ParseAndRun(context.Background(), []string{
		"--subscription-id", "8000000001",
		"--input", csvPath,
		"--continue-on-error=false",
		"--output", "json",
		"--confirm",
	})
	if runErr == nil {
		t.Fatal("expected error on row 2")
	}
	if posts.Load() != 1 {
		t.Fatalf("posts = %d, want 1 (must stop before row 3)", posts.Load())
	}
	var summary subscriptionPriceImportSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if summary.Created != 1 || summary.Failed != 1 || len(summary.Results) != 2 {
		t.Fatalf("unexpected fail-fast summary: %+v", summary)
	}
}

func TestSubscriptionsPricesImport_AutoStartDateAndEarliestAdoption(t *testing.T) {
	t.Chdir(t.TempDir())
	now := time.Date(2026, time.September, 30, 18, 0, 0, 0, time.UTC)

	t.Run("auto-schedules approved subscription and adopts Apple earliest date", func(t *testing.T) {
		var mu sync.Mutex
		postedDates := make(map[string][]string)
		var subStateReads atomic.Int32
		var pricesReads atomic.Int32

		rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
				pricesReads.Add(1)
				return pricesImportJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-old","attributes":{"startDate":"2026-01-01","planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-old"}}}}],"links":{}}`), nil
			case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001":
				subStateReads.Add(1)
				return pricesImportJSONResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"8000000001","attributes":{"state":"APPROVED"}}}`), nil
			case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers":
				return pricesImportJSONResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
			case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
				body, _ := io.ReadAll(req.Body)
				var payload struct {
					Data struct {
						Attributes struct {
							StartDate string `json:"startDate"`
						} `json:"attributes"`
						Relationships struct {
							Territory struct {
								Data struct {
									ID string `json:"id"`
								} `json:"data"`
							} `json:"territory"`
						} `json:"relationships"`
					} `json:"data"`
				}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Errorf("unmarshal post payload: %v", err)
					return pricesImportJSONResponse(http.StatusBadRequest, `{}`), nil
				}
				territory := payload.Data.Relationships.Territory.Data.ID
				startDate := payload.Data.Attributes.StartDate
				mu.Lock()
				postedDates[territory] = append(postedDates[territory], startDate)
				mu.Unlock()
				if startDate == "2026-10-01" {
					return pricesImportJSONResponse(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","detail":"Invalid startDate=2026-10-01, must be on or after 2026-10-03"}]}`), nil
				}
				return pricesImportJSONResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-new"}}`), nil
			default:
				t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
				return pricesImportJSONResponse(http.StatusNotFound, `{}`), nil
			}
		})

		csvPath := filepath.Join(t.TempDir(), "prices.csv")
		csvBody := "territory,price,price_point_id\nUSA,9.99,pp-usa\nCAN,12.99,pp-can\nGBR,8.99,pp-gbr\n"
		if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
			t.Fatalf("WriteFile() error: %v", err)
		}

		d, stdout := newPricesImportTestDeps(t, withPricesImportPricePoints(rt), now)
		cmd := newSubscriptionsPricesImportCommand(d)
		if err := cmd.ParseAndRun(context.Background(), []string{
			"--subscription-id", "8000000001",
			"--input", csvPath,
			"--workers", "4",
			"--output", "json",
			"--confirm",
		}); err != nil {
			t.Fatalf("ParseAndRun() error: %v", err)
		}

		if subStateReads.Load() != 1 {
			t.Fatalf("subscription state reads = %d, want 1", subStateReads.Load())
		}
		if pricesReads.Load() != 1 {
			t.Fatalf("subscription prices reads = %d, want 1 (422 probe must not trigger readback)", pricesReads.Load())
		}
		mu.Lock()
		defer mu.Unlock()
		if len(postedDates["USA"]) != 2 || postedDates["USA"][0] != "2026-10-01" || postedDates["USA"][1] != "2026-10-03" {
			t.Fatalf("USA posted dates = %v, want [2026-10-01 2026-10-03]", postedDates["USA"])
		}
		for _, territory := range []string{"CAN", "GBR"} {
			if len(postedDates[territory]) != 1 || postedDates[territory][0] != "2026-10-03" {
				t.Fatalf("%s posted dates = %v, want [2026-10-03]", territory, postedDates[territory])
			}
		}

		var summary subscriptionPriceImportSummary
		if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
			t.Fatalf("unmarshal summary: %v", err)
		}
		if summary.Created != 3 || summary.Failed != 0 || len(summary.Results) != 3 {
			t.Fatalf("unexpected summary: %+v", summary)
		}
		for i, res := range summary.Results {
			if res.StartDate != "2026-10-03" {
				t.Fatalf("result[%d].StartDate = %q, want 2026-10-03", i, res.StartDate)
			}
		}
	})

	t.Run("auto-start-date=false skips state lookup and posts immediate price", func(t *testing.T) {
		var postedStartDate string
		rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
				return pricesImportJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-old","attributes":{"startDate":"2026-01-01","planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-old"}}}}],"links":{}}`), nil
			case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers":
				return pricesImportJSONResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
			case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
				body, _ := io.ReadAll(req.Body)
				var payload struct {
					Data struct {
						Attributes struct {
							StartDate string `json:"startDate"`
						} `json:"attributes"`
					} `json:"data"`
				}
				_ = json.Unmarshal(body, &payload)
				postedStartDate = payload.Data.Attributes.StartDate
				return pricesImportJSONResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-new"}}`), nil
			default:
				t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
				return pricesImportJSONResponse(http.StatusNotFound, `{}`), nil
			}
		})

		csvPath := filepath.Join(t.TempDir(), "prices.csv")
		if err := os.WriteFile(csvPath, []byte("territory,price,price_point_id\nUSA,9.99,pp-usa\n"), 0o600); err != nil {
			t.Fatalf("WriteFile() error: %v", err)
		}

		d, _ := newPricesImportTestDeps(t, withPricesImportPricePoints(rt), now)
		cmd := newSubscriptionsPricesImportCommand(d)
		if err := cmd.ParseAndRun(context.Background(), []string{
			"--subscription-id", "8000000001",
			"--input", csvPath,
			"--auto-start-date=false",
			"--output", "json",
			"--confirm",
		}); err != nil {
			t.Fatalf("ParseAndRun() error: %v", err)
		}
		if postedStartDate != "" {
			t.Fatalf("posted startDate = %q, want empty", postedStartDate)
		}
	})
}

func TestSubscriptionsPricesImport_DuplicateTerritoryRowsSerializeAndSkipSecondPost(t *testing.T) {
	t.Chdir(t.TempDir())

	var mu sync.Mutex
	postsByTerritory := make(map[string]int)

	rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
			return pricesImportJSONResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
			body, _ := io.ReadAll(req.Body)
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
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Errorf("unmarshal post payload: %v", err)
				return pricesImportJSONResponse(http.StatusBadRequest, `{}`), nil
			}
			mu.Lock()
			postsByTerritory[payload.Data.Relationships.Territory.Data.ID]++
			mu.Unlock()
			return pricesImportJSONResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-created"}}`), nil
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return pricesImportJSONResponse(http.StatusNotFound, `{}`), nil
		}
	})

	csvPath := filepath.Join(t.TempDir(), "prices.csv")
	csvBody := "territory,price,start_date,price_point_id\nUSA,9.99,2026-07-01,pp-usa\nUSA,9.99,2026-07-01,pp-usa\nCAN,12.99,2026-07-01,pp-can\n"
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	d, stdout := newPricesImportTestDeps(t, withPricesImportPricePoints(rt), time.Date(2026, time.September, 30, 12, 0, 0, 0, time.UTC))
	cmd := newSubscriptionsPricesImportCommand(d)
	if err := cmd.ParseAndRun(context.Background(), []string{
		"--subscription-id", "8000000001",
		"--input", csvPath,
		"--workers", "4",
		"--output", "json",
		"--confirm",
	}); err != nil {
		t.Fatalf("ParseAndRun() error: %v", err)
	}

	mu.Lock()
	usaPosts := postsByTerritory["USA"]
	canPosts := postsByTerritory["CAN"]
	mu.Unlock()
	if usaPosts != 1 || canPosts != 1 {
		t.Fatalf("postsByTerritory = USA:%d CAN:%d, want USA:1 CAN:1", usaPosts, canPosts)
	}

	var summary subscriptionPriceImportSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if summary.Created != 2 || summary.Skipped != 1 || summary.Failed != 0 || len(summary.Results) != 3 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	wantStatuses := []string{"created", "skipped", "created"}
	for i, want := range wantStatuses {
		if summary.Results[i].Status != want {
			t.Fatalf("result[%d].Status = %q, want %q", i, summary.Results[i].Status, want)
		}
	}
}

func TestSubscriptionsPricesImport_MergePreservesConcurrentAdd(t *testing.T) {
	index := &subscriptionPriceImportStateIndex{
		now: time.Date(2026, time.September, 30, 12, 0, 0, 0, time.UTC),
	}
	usa := subscriptionPriceImportResolvedRow{
		territoryID:  "USA",
		pricePointID: "pp-usa",
		startDate:    "2026-07-01",
		planType:     asc.SubscriptionPlanTypeUpfront,
	}
	can := subscriptionPriceImportResolvedRow{
		territoryID:  "CAN",
		pricePointID: "pp-can",
		startDate:    "2026-07-01",
		planType:     asc.SubscriptionPlanTypeUpfront,
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		index.add(usa)
	}()
	go func() {
		defer wg.Done()
		stale := &subscriptionPriceImportStateIndex{
			now: time.Date(2026, time.September, 30, 12, 0, 1, 0, time.UTC),
			states: []subscriptionPriceImportState{{
				territoryID:  "CAN",
				pricePointID: "pp-can",
				startDate:    "2026-07-01",
				planType:     asc.SubscriptionPlanTypeUpfront,
			}},
		}
		index.merge(stale)
	}()
	wg.Wait()

	if !index.matches(usa) {
		t.Fatal("expected merge of stale readback to preserve concurrently added USA state")
	}
	if !index.matches(can) {
		t.Fatal("expected merge of stale readback to add CAN state")
	}
}

func TestSubscriptionsPricesImport_AutoStartDateFailureEmitsSummaryAndRunsExplicitRows(t *testing.T) {
	t.Chdir(t.TempDir())
	now := time.Date(2026, time.September, 30, 18, 0, 0, 0, time.UTC)

	rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
			return pricesImportJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-old","attributes":{"startDate":"2026-01-01","planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-old"}}}}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001":
			return pricesImportJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","detail":"boom"}]}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers":
			return pricesImportJSONResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
			return pricesImportJSONResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-new"}}`), nil
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return pricesImportJSONResponse(http.StatusNotFound, `{}`), nil
		}
	})

	csvPath := filepath.Join(t.TempDir(), "prices.csv")
	csvBody := "territory,price,start_date,price_point_id\nUSA,9.99,,pp-usa\nCAN,12.99,2026-10-15,pp-can\n"
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	d, stdout := newPricesImportTestDeps(t, withPricesImportPricePoints(rt), now)
	cmd := newSubscriptionsPricesImportCommand(d)
	runErr := cmd.ParseAndRun(context.Background(), []string{
		"--subscription-id", "8000000001",
		"--input", csvPath,
		"--workers", "4",
		"--output", "json",
		"--confirm",
	})
	if runErr == nil {
		t.Fatal("expected error when auto-start-date state lookup returns 500")
	}

	var summary subscriptionPriceImportSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal summary: %v\nstdout=%s", err, stdout.String())
	}
	if summary.Total != 2 || summary.Created != 1 || summary.Failed != 1 {
		t.Fatalf("unexpected counts: %+v", summary)
	}
	if summary.FailureArtifact == "" {
		t.Fatalf("expected failure artifact path to be recorded, got empty")
	}
	if len(summary.Results) != 2 || summary.Results[0].Status != "failed" || summary.Results[1].Status != "created" {
		t.Fatalf("unexpected results: %+v", summary.Results)
	}
}

func TestSubscriptionsPricesImport_ProbeReconcilesOn500(t *testing.T) {
	t.Chdir(t.TempDir())
	now := time.Date(2026, time.September, 30, 18, 0, 0, 0, time.UTC)

	t.Run("retries after empty readback and completes remaining rows", func(t *testing.T) {
		var mu sync.Mutex
		postedDates := make(map[string][]string)
		var pricesReads atomic.Int32
		var usaPosts atomic.Int32

		rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
				pricesReads.Add(1)
				return pricesImportJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-old","attributes":{"startDate":"2026-01-01","planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-old"}}}}],"links":{}}`), nil
			case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001":
				return pricesImportJSONResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"8000000001","attributes":{"state":"APPROVED"}}}`), nil
			case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers":
				return pricesImportJSONResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
			case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
				body, _ := io.ReadAll(req.Body)
				var payload struct {
					Data struct {
						Attributes struct {
							StartDate string `json:"startDate"`
						} `json:"attributes"`
						Relationships struct {
							Territory struct {
								Data struct {
									ID string `json:"id"`
								} `json:"data"`
							} `json:"territory"`
						} `json:"relationships"`
					} `json:"data"`
				}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Errorf("unmarshal post payload: %v", err)
					return pricesImportJSONResponse(http.StatusBadRequest, `{}`), nil
				}
				territory := payload.Data.Relationships.Territory.Data.ID
				startDate := payload.Data.Attributes.StartDate
				mu.Lock()
				postedDates[territory] = append(postedDates[territory], startDate)
				mu.Unlock()
				if territory == "USA" && usaPosts.Add(1) == 1 {
					return pricesImportJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","detail":"transient"}]}`), nil
				}
				return pricesImportJSONResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-new"}}`), nil
			default:
				t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
				return pricesImportJSONResponse(http.StatusNotFound, `{}`), nil
			}
		})

		csvPath := filepath.Join(t.TempDir(), "prices.csv")
		csvBody := "territory,price,price_point_id\nUSA,9.99,pp-usa\nCAN,12.99,pp-can\n"
		if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
			t.Fatalf("WriteFile() error: %v", err)
		}

		d, stdout := newPricesImportTestDeps(t, withPricesImportPricePoints(rt), now)
		allowPricesImportRetry(t, d)
		cmd := newSubscriptionsPricesImportCommand(d)
		if err := cmd.ParseAndRun(context.Background(), []string{
			"--subscription-id", "8000000001",
			"--input", csvPath,
			"--workers", "4",
			"--output", "json",
			"--confirm",
		}); err != nil {
			t.Fatalf("ParseAndRun() error: %v", err)
		}

		if pricesReads.Load() < 2 {
			t.Fatalf("subscription prices reads = %d, want >= 2 (initial + readback after 500)", pricesReads.Load())
		}
		mu.Lock()
		defer mu.Unlock()
		if len(postedDates["USA"]) != 2 || postedDates["USA"][0] != "2026-10-01" || postedDates["USA"][1] != "2026-10-01" {
			t.Fatalf("USA posted dates = %v, want [2026-10-01 2026-10-01]", postedDates["USA"])
		}
		if len(postedDates["CAN"]) != 1 || postedDates["CAN"][0] != "2026-10-01" {
			t.Fatalf("CAN posted dates = %v, want [2026-10-01]", postedDates["CAN"])
		}

		var summary subscriptionPriceImportSummary
		if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
			t.Fatalf("unmarshal summary: %v", err)
		}
		if summary.Created != 2 || summary.Failed != 0 {
			t.Fatalf("unexpected summary: %+v", summary)
		}
	})

	t.Run("reconciles via readback without duplicate post when 500 applied", func(t *testing.T) {
		var usaPosts atomic.Int32
		var canPosts atomic.Int32
		var pricesReads atomic.Int32

		rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
				if pricesReads.Add(1) == 1 {
					return pricesImportJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-old","attributes":{"startDate":"2026-01-01","planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-old"}}}}],"links":{}}`), nil
				}
				return pricesImportJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-old","attributes":{"startDate":"2026-01-01","planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-old"}}}},{"type":"subscriptionPrices","id":"price-usa","attributes":{"startDate":"2026-10-01","planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-usa"}}}}],"links":{}}`), nil
			case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001":
				return pricesImportJSONResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"8000000001","attributes":{"state":"APPROVED"}}}`), nil
			case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers":
				return pricesImportJSONResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
			case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
				body, _ := io.ReadAll(req.Body)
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
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Errorf("unmarshal post payload: %v", err)
					return pricesImportJSONResponse(http.StatusBadRequest, `{}`), nil
				}
				if payload.Data.Relationships.Territory.Data.ID == "USA" {
					usaPosts.Add(1)
					return pricesImportJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","detail":"transient"}]}`), nil
				}
				canPosts.Add(1)
				return pricesImportJSONResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-can"}}`), nil
			default:
				t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
				return pricesImportJSONResponse(http.StatusNotFound, `{}`), nil
			}
		})

		csvPath := filepath.Join(t.TempDir(), "prices.csv")
		csvBody := "territory,price,price_point_id\nUSA,9.99,pp-usa\nCAN,12.99,pp-can\n"
		if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
			t.Fatalf("WriteFile() error: %v", err)
		}

		d, stdout := newPricesImportTestDeps(t, withPricesImportPricePoints(rt), now)
		cmd := newSubscriptionsPricesImportCommand(d)
		if err := cmd.ParseAndRun(context.Background(), []string{
			"--subscription-id", "8000000001",
			"--input", csvPath,
			"--workers", "4",
			"--output", "json",
			"--confirm",
		}); err != nil {
			t.Fatalf("ParseAndRun() error: %v", err)
		}

		if usaPosts.Load() != 1 {
			t.Fatalf("USA posts = %d, want 1", usaPosts.Load())
		}
		if canPosts.Load() != 1 {
			t.Fatalf("CAN posts = %d, want 1", canPosts.Load())
		}
		var summary subscriptionPriceImportSummary
		if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
			t.Fatalf("unmarshal summary: %v", err)
		}
		if summary.Reconciled != 1 || summary.Created != 1 || summary.Failed != 0 {
			t.Fatalf("unexpected summary: %+v", summary)
		}
	})
}

// App Store Connect may have accepted the first write, but its answer was
// unusable or a server error and the readback did not show the price, so
// nothing may send that price again.
func TestSubscriptionsPricesImport_NeverResendsPossiblyAcceptedPrice(t *testing.T) {
	now := time.Date(2026, time.September, 30, 18, 0, 0, 0, time.UTC)
	const row = "USA,9.99,pp-usa,"
	const otherRow = "USA,10.99,pp-usa-auto,"
	for _, tc := range []struct {
		name, rows    string
		answer        string
		readbackFails bool
		args          []string
		wantPosts     int
	}{
		{"equal row after a wait longer than the cap", row + "2026-10-05\n" + row + "2026-10-05\n", "wait", false, nil, 1},
		{"cut off answer", row + "2026-10-05\n", "", false, nil, 1},
		{"cut off answer to the first automatic date", row + "\n", "", false, nil, 1},
		{"equal row after a failed readback", row + "2026-10-05\n" + row + "2026-10-05\n", `{"data":`, true, nil, 1},
		{"equal automatic row after a failed readback", row + "\n" + row + "\n", `{"data":`, true, nil, 1},
		{"equal immediate row after another price", otherRow + "\n" + row + "\n" + row + "\n", `{"data":`, false, []string{"--auto-start-date=false"}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			posts := 0
			rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/subscriptions/8000000001/prices":
					if tc.readbackFails && req.URL.Query().Get("filter[territory]") != "" {
						return pricesImportJSONResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR"}]}`), nil
					}
					return pricesImportJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-old","attributes":{"startDate":"2026-01-01","planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-old"}}}}],"links":{}}`), nil
				case "GET /v1/subscriptions/8000000001":
					return pricesImportJSONResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"8000000001","attributes":{"state":"APPROVED"}}}`), nil
				case "GET /v1/subscriptionPriceTiers":
					return pricesImportJSONResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
				case "POST /v1/subscriptionPrices":
					posts++
					resp := pricesImportJSONResponse(http.StatusCreated, tc.answer)
					if tc.answer == "" {
						resp.Body = io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))
					}
					if tc.answer == "wait" {
						resp = pricesImportJSONResponse(http.StatusServiceUnavailable, `{"errors":[{"status":"503","code":"SERVICE_UNAVAILABLE"}]}`)
						resp.Header.Set("Retry-After", "60")
					}
					return resp, nil
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
					return pricesImportJSONResponse(http.StatusNotFound, `{}`), nil
				}
			})
			csvPath := filepath.Join(t.TempDir(), "prices.csv")
			if err := os.WriteFile(csvPath, []byte("territory,price,price_point_id,start_date\n"+tc.rows), 0o600); err != nil {
				t.Fatal(err)
			}
			d, stdout := newPricesImportTestDeps(t, withPricesImportPricePoints(rt), now)
			t.Setenv("ASC_MAX_DELAY", "2s")
			allowPricesImportRetry(t, d)
			err := newSubscriptionsPricesImportCommand(d).ParseAndRun(context.Background(), append([]string{"--subscription-id", "8000000001", "--input", csvPath, "--output", "json", "--confirm"}, tc.args...))
			if _, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](err); !unknown {
				t.Errorf("error = %v, want an unknown outcome", err)
			}
			if posts != tc.wantPosts {
				t.Errorf("sent %d prices, want %d", posts, tc.wantPosts)
			}
			var summary subscriptionPriceImportSummary
			if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
				t.Fatalf("unmarshal summary: %v", err)
			}
			if want := strings.Count(tc.rows, "\n"); summary.Failed != want {
				t.Errorf("failed rows = %d, want %d", summary.Failed, want)
			}
			for _, failure := range summary.Failures {
				if !strings.Contains(failure.Error, "check asc subscriptions pricing prices list --subscription-id 8000000001 --territory USA --plan-type UPFRONT --price-point-id pp-usa") {
					t.Errorf("row %d does not name the check: %s", failure.Row, failure.Error)
				}
			}
		})
	}
}

func TestSubscriptionsPricesImport_AutoStartDateProbePreservesCSVOrderForTerritory(t *testing.T) {
	t.Chdir(t.TempDir())
	now := time.Date(2026, time.September, 30, 18, 0, 0, 0, time.UTC)

	type recordedPost struct {
		territory    string
		pricePointID string
		startDate    string
	}
	var mu sync.Mutex
	var usaPosts []recordedPost
	var canPosts []recordedPost

	rt := introImportRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
			return pricesImportJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-old","attributes":{"startDate":"2026-01-01","planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-old"}}}}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001":
			return pricesImportJSONResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"8000000001","attributes":{"state":"APPROVED"}}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers":
			return pricesImportJSONResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
			body, _ := io.ReadAll(req.Body)
			var payload struct {
				Data struct {
					Attributes struct {
						StartDate string `json:"startDate"`
					} `json:"attributes"`
					Relationships struct {
						Territory struct {
							Data struct {
								ID string `json:"id"`
							} `json:"data"`
						} `json:"territory"`
						SubscriptionPricePoint struct {
							Data struct {
								ID string `json:"id"`
							} `json:"data"`
						} `json:"subscriptionPricePoint"`
					} `json:"relationships"`
				} `json:"data"`
			}
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Errorf("unmarshal post payload: %v", err)
				return pricesImportJSONResponse(http.StatusBadRequest, `{}`), nil
			}
			rec := recordedPost{
				territory:    payload.Data.Relationships.Territory.Data.ID,
				pricePointID: payload.Data.Relationships.SubscriptionPricePoint.Data.ID,
				startDate:    payload.Data.Attributes.StartDate,
			}
			mu.Lock()
			switch rec.territory {
			case "USA":
				usaPosts = append(usaPosts, rec)
			case "CAN":
				canPosts = append(canPosts, rec)
			}
			mu.Unlock()
			return pricesImportJSONResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-new"}}`), nil
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return pricesImportJSONResponse(http.StatusNotFound, `{}`), nil
		}
	})

	csvPath := filepath.Join(t.TempDir(), "prices.csv")
	csvBody := "territory,price,start_date,price_point_id\nUSA,9.99,2026-10-15,pp-usa-explicit\nUSA,10.99,,pp-usa-auto\nCAN,12.99,,pp-can-auto\n"
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	d, stdout := newPricesImportTestDeps(t, withPricesImportPricePoints(rt), now)
	cmd := newSubscriptionsPricesImportCommand(d)
	if err := cmd.ParseAndRun(context.Background(), []string{
		"--subscription-id", "8000000001",
		"--input", csvPath,
		"--continue-on-error=true",
		"--workers", "4",
		"--output", "json",
		"--confirm",
	}); err != nil {
		t.Fatalf("ParseAndRun() error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(usaPosts) != 2 {
		t.Fatalf("USA posts = %+v, want 2 posts", usaPosts)
	}
	if usaPosts[0].pricePointID != "pp-usa-explicit" || usaPosts[0].startDate != "2026-10-15" {
		t.Fatalf("USA first post = %+v, want pp-usa-explicit 2026-10-15", usaPosts[0])
	}
	if usaPosts[1].pricePointID != "pp-usa-auto" || usaPosts[1].startDate != "2026-10-01" {
		t.Fatalf("USA second post = %+v, want pp-usa-auto 2026-10-01", usaPosts[1])
	}
	if len(canPosts) != 1 || canPosts[0].pricePointID != "pp-can-auto" || canPosts[0].startDate != "2026-10-01" {
		t.Fatalf("CAN posts = %+v, want [pp-can-auto 2026-10-01]", canPosts)
	}

	var summary subscriptionPriceImportSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if summary.Created != 3 || summary.Failed != 0 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
}

func TestSubscriptionPriceImportFailurePreservesStateNotReadyDiagnostic(t *testing.T) {
	cause := shared.WithDiagnostic(shared.NewValidationError(errors.New("volume tier requires prerequisite")), shared.DiagnosticStateNotReady, "")
	err := subscriptionPriceImportFailure(&subscriptionPriceImportSummary{
		Failed:        1,
		failureCauses: []error{cause},
	})
	if !shared.IsValidationError(err) {
		t.Fatalf("expected validation error, got %v", err)
	}
	diag, ok := shared.DiagnosticFromError(err)
	if !ok || diag.Code != shared.DiagnosticStateNotReady {
		t.Fatalf("DiagnosticFromError() = %#v, %v; want %q", diag, ok, shared.DiagnosticStateNotReady)
	}

	apiCause := errors.New("403 forbidden")
	mixed := subscriptionPriceImportFailure(&subscriptionPriceImportSummary{
		Failed:        2,
		failureCauses: []error{cause, apiCause},
	})
	if !errors.Is(mixed, apiCause) || shared.IsValidationError(mixed) {
		t.Fatalf("mixed error = %v, want non-validation API cause preserved over earlier state_not_ready", mixed)
	}

	unconfirmed := subscriptionPriceImportFailure(&subscriptionPriceImportSummary{
		Failed:        2,
		failureCauses: []error{apiCause, &shared.MutationOutcomeUnknownError{Err: errors.New("lost answer")}},
	})
	if _, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](unconfirmed); !unknown || !errors.Is(unconfirmed, apiCause) {
		t.Fatalf("error = %v, want the first API cause marked as an unknown outcome", unconfirmed)
	}

	artifactErr := subscriptionPriceImportFailure(&subscriptionPriceImportSummary{
		Failed:               1,
		FailureArtifactError: "disk full",
		failureCauses:        []error{cause},
	})
	if shared.IsValidationError(artifactErr) || !strings.Contains(artifactErr.Error(), "disk full") {
		t.Fatalf("artifact error = %v, want non-validation error preserving artifact failure", artifactErr)
	}
}
