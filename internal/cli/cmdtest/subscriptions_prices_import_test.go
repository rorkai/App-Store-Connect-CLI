package cmdtest

import (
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
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestSubscriptionsPricesImport_InvalidBooleanReturnsUsageError(t *testing.T) {
	setupAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Install()

	csvPath := filepath.Join(t.TempDir(), "input.csv")
	csvBody := "" +
		"territory,price,preserved\n" +
		"USA,19.99,not-a-bool\n"
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csvPath, "--dry-run"}); err != nil {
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
	if !strings.Contains(stderr, "must be true or false") {
		t.Fatalf("expected boolean validation error, got %q", stderr)
	}
}

func TestSubscriptionsPricesImport_DryRunResolvesASCExportAliasWithoutMutations(t *testing.T) {
	setupAuth(t)

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	var mu sync.Mutex
	seenTerritories := map[string]int{}
	currencyReads := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected only GET in dry-run, got %s %s", req.Method, req.URL.Path)
		}
		if req.URL.Path == "/v1/territories" {
			mu.Lock()
			currencyReads++
			mu.Unlock()
			if req.URL.Query().Get("cursor") == "" {
				if req.URL.Query().Get("fields[territories]") != "currency" {
					t.Fatalf("expected currency field, got %s", req.URL.RawQuery)
				}
				return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],"links":{"next":"/v1/territories?cursor=page-2"}}`), nil
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"territories","id":"AFG","attributes":{"currency":"USD"}}],"links":{}}`), nil
		}
		if req.URL.Path != "/v1/subscriptions/8000000001/pricePoints" {
			t.Fatalf("unexpected path: %s", req.URL.Path)
		}
		territory := req.URL.Query().Get("filter[territory]")
		assertSubscriptionPricePointImportQuery(t, req, territory)
		mu.Lock()
		seenTerritories[territory]++
		mu.Unlock()

		switch territory {
		case "USA":
			if req.URL.Query().Get("cursor") == "" {
				return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{"next":"/v1/subscriptions/8000000001/pricePoints?cursor=usa-2"}}`), nil
			}
			body := `{"data":[{"type":"subscriptionPricePoints","id":"pp-usa","attributes":{"customerPrice":"19.99"}}],"links":{}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case "AFG":
			body := `{"data":[{"type":"subscriptionPricePoints","id":"pp-afg","attributes":{"customerPrice":"299.00"}}],"links":{}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		default:
			t.Fatalf("unexpected filter[territory]=%q", territory)
			return nil, nil
		}
	})

	csvPath := filepath.Join(t.TempDir(), "input.csv")
	csvBody := "" +
		"Countries or Regions,Currency Code,Price,start_date,preserved\n" +
		"USA,USD,19.99,2026-03-01,false\n" +
		"Afghanistan,USD,299.00,2026-03-01,true\n"
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	type importSummary struct {
		DryRun  bool `json:"dryRun"`
		Total   int  `json:"total"`
		Created int  `json:"created"`
		Failed  int  `json:"failed"`
	}

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csvPath, "--dry-run"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var summary importSummary
	if err := json.Unmarshal([]byte(stdout), &summary); err != nil {
		t.Fatalf("parse JSON summary: %v", err)
	}
	if !summary.DryRun {
		t.Fatalf("expected dryRun=true in summary")
	}
	if summary.Total != 2 || summary.Created != 2 || summary.Failed != 0 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if seenTerritories["USA"] == 0 || seenTerritories["AFG"] == 0 {
		t.Fatalf("expected lookups for USA and AFG, got %+v", seenTerritories)
	}
	if currencyReads != 2 {
		t.Fatalf("expected one paginated currency lookup, got %d requests", currencyReads)
	}
}

func TestSubscriptionsPricesImport_RejectsCurrencyMismatchBeforeResolvingOrCreating(t *testing.T) {
	for _, mode := range []string{"--dry-run", "--confirm"} {
		t.Run(mode, func(t *testing.T) {
			setupAuth(t)
			t.Chdir(t.TempDir())
			original := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = original })
			currencyReads := 0
			http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/territories":
					currencyReads++
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],"links":{}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
					return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
				default:
					t.Fatalf("currency mismatch must stop before price-point resolution or mutation: %s %s", req.Method, req.URL.Path)
					return nil, nil
				}
			})
			csv := "territory,price,currency_code,price_point_id\nUSA,19.99,EUR,pp-usa\nUSA,19.99,EUR,\n"
			if err := os.WriteFile("input.csv", []byte(csv), 0o600); err != nil {
				t.Fatal(err)
			}
			root := RootCommand("1.2.3")
			var runErr error
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", "input.csv", mode}); err != nil {
					t.Fatal(err)
				}
				runErr = root.Run(context.Background())
			})
			if runErr == nil || stderr != "" {
				t.Fatalf("expected reported row failures, got err=%v stderr=%q", runErr, stderr)
			}
			var summary struct {
				Created int                              `json:"created"`
				Failed  int                              `json:"failed"`
				Results []struct{ Status, Error string } `json:"results"`
			}
			if err := json.Unmarshal([]byte(stdout), &summary); err != nil {
				t.Fatal(err)
			}
			if summary.Created != 0 || summary.Failed != 2 || len(summary.Results) != 2 || currencyReads != 1 {
				t.Fatalf("unexpected summary or currency reads: %+v reads=%d", summary, currencyReads)
			}
			for _, result := range summary.Results {
				if result.Status != "failed" || result.Error != `currency_code "EUR" does not match territory "USA" currency "USD"` {
					t.Fatalf("unexpected currency failure: %+v", result)
				}
			}
			_, statErr := os.Stat(".asc")
			if wrote := statErr == nil; wrote != (mode == "--confirm") {
				t.Fatalf("%s wrote failure artifact = %v, want %v", mode, wrote, mode == "--confirm")
			}
		})
	}
}

func TestSubscriptionsPricesImport_PartialFailureReturnsReportedErrorAndSummary(t *testing.T) {
	setupAuth(t)
	t.Chdir(t.TempDir())

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	createCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/pricePoints":
			if req.URL.Query().Get("filter[territory]") != "USA" {
				t.Fatalf("expected filter[territory]=USA, got %q", req.URL.Query().Get("filter[territory]"))
			}
			body := `{"data":[{"type":"subscriptionPricePoints","id":"pp-usa","attributes":{"customerPrice":"19.99"}}],"links":{}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
			createCount++
			payload, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("ReadAll() error: %v", err)
			}
			if !strings.Contains(string(payload), `"id":"pp-usa"`) {
				t.Fatalf("expected resolved price point id in payload, got %s", string(payload))
			}
			if !strings.Contains(string(payload), `"planType":"UPFRONT"`) {
				t.Fatalf("expected explicit UPFRONT plan type in payload, got %s", string(payload))
			}
			body := `{"data":{"type":"subscriptionPrices","id":"price-1"}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
			return nil, nil
		}
	})

	csvPath := filepath.Join(t.TempDir(), "input.csv")
	csvBody := "" +
		"territory,price\n" +
		"USA,19.99\n" +
		"Atlantis,9.99\n"
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	type importFailure struct {
		Row int `json:"row"`
	}
	type importSummary struct {
		Total    int             `json:"total"`
		Created  int             `json:"created"`
		Failed   int             `json:"failed"`
		Failures []importFailure `json:"failures"`
	}

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csvPath, "--output", "json", "--confirm"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil {
		t.Fatalf("expected error")
	}
	if _, ok := errors.AsType[ReportedError](runErr); !ok {
		t.Fatalf("expected ReportedError, got %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var summary importSummary
	if err := json.Unmarshal([]byte(stdout), &summary); err != nil {
		t.Fatalf("parse JSON summary: %v", err)
	}
	if summary.Total != 2 || summary.Created != 1 || summary.Failed != 1 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if len(summary.Failures) != 1 || summary.Failures[0].Row != 2 {
		t.Fatalf("expected one failure at row 2, got %+v", summary.Failures)
	}
	if createCount != 1 {
		t.Fatalf("expected one successful create, got %d", createCount)
	}
}

// withImportPricePoints answers price point reads with one point per territory,
// pp-<territory> at price, and passes every other request to next.
func withImportPricePoints(price string, next http.RoundTripper) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/8000000001/pricePoints" {
			return next.RoundTrip(req)
		}
		id := "pp-" + strings.ToLower(req.URL.Query().Get("filter[territory]"))
		return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"`+id+`","attributes":{"customerPrice":"`+price+`"}}],"links":{}}`), nil
	})
}

func TestSubscriptionsPricesImport_RejectsPricePointThatIsNotTheRowPrice(t *testing.T) {
	csvPath := filepath.Join(t.TempDir(), "input.csv")
	if err := os.WriteFile(csvPath, []byte("territory,price,price_point_id\nUSA,1.99,pp-usa\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"--dry-run", "--confirm"} {
		t.Run(mode, func(t *testing.T) {
			setupAuth(t)
			t.Chdir(t.TempDir())
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
					return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/pricePoints":
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"pp-199","attributes":{"customerPrice":"1.99"}},{"type":"subscriptionPricePoints","id":"pp-usa","attributes":{"customerPrice":"19.99"}}],"links":{}}`), nil
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
					return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"created"}}`), nil
				}
			}))
			var code int
			stdout, _ := captureOutput(t, func() {
				code = cmd.Run([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csvPath, "--output", "json", mode}, "1.2.3")
			})
			if code != cmd.ExitError || !strings.Contains(stdout, `"failed":1`) || !strings.Contains(stdout, "pp-199") {
				t.Fatalf("exit=%d stdout=%s, want a failed row that names the price point of 1.99", code, stdout)
			}
		})
	}
}

func TestSubscriptionsPricesImport_RejectsUnquotedDecimalComma(t *testing.T) {
	csvPath := filepath.Join(t.TempDir(), "input.csv")
	if err := os.WriteFile(csvPath, []byte("territory,price\nFRA,4,99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csvPath, "--confirm")
	if code != cmd.ExitUsage || !strings.Contains(stderr, "row 1 has more values than the header has columns") {
		t.Fatalf("exit=%d stderr=%q, want a usage error before any request", code, stderr)
	}
}

func TestSubscriptionsPricesImport_FailureWithoutFirstPriceNamesNextStep(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Chdir(t.TempDir())
	if err := os.WriteFile("input.csv", []byte("territory,price\nUSA,4.99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Only a refused price write means that the first price is missing.
	for path, wantHint := range map[string]bool{"/v1/subscriptionPrices": true, "/v1/subscriptions/8000000001/pricePoints": false} {
		t.Run(path, func(t *testing.T) {
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				resp := jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`)
				switch {
				case req.URL.Path == path:
					resp = jsonHTTPResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"An unexpected error occurred."}]}`)
				case strings.HasSuffix(req.URL.Path, "/pricePoints"):
					resp = jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"PP_499","attributes":{"customerPrice":"4.99"}}],"links":{}}`)
				}
				resp.Request = req
				return resp, nil
			}))
			_, stderr := captureOutput(t, func() {
				synctest.Test(t, func(*testing.T) {
					if code := cmd.Run([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", "input.csv", "--confirm"}, "1.2.3"); code == cmd.ExitSuccess {
						t.Error("import succeeded")
					}
				})
			})
			if got := strings.Contains(stderr, "This subscription has no price yet") && strings.Contains(stderr, "pricing prices set"); got != wantHint {
				t.Fatalf("stderr = %q, want first price hint: %t", stderr, wantHint)
			}
		})
	}
}

func TestSubscriptionsPricesImport_ScheduledPriceConflictNamesNextStep(t *testing.T) {
	setupAuth(t)
	t.Chdir(t.TempDir())

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
			return jsonHTTPResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"You cannot create more than one future prices for territory = USA."}]}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	http.DefaultTransport = withImportPricePoints("19.99", http.DefaultTransport)

	csvPath := filepath.Join(t.TempDir(), "input.csv")
	if err := os.WriteFile(csvPath, []byte("territory,price,start_date,price_point_id\nUSA,19.99,2026-08-01,pp-usa\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	var runErr error
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csvPath, "--output", "json", "--confirm"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})
	if runErr == nil {
		t.Fatal("expected the conflicting row to fail")
	}

	var summary struct {
		Failures []struct {
			Error string `json:"error"`
		} `json:"failures"`
		Results []struct {
			Error string `json:"error"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(stdout), &summary); err != nil {
		t.Fatalf("parse JSON summary: %v", err)
	}
	if len(summary.Failures) != 1 || len(summary.Results) != 1 {
		t.Fatalf("expected one failed row, got %+v", summary)
	}
	for _, got := range []string{summary.Failures[0].Error, summary.Results[0].Error} {
		for _, want := range []string{
			"`asc subscriptions pricing prices list --subscription-id SUB_ID --territory TERRITORY --plan-type PLAN_TYPE`",
			"`asc subscriptions pricing prices delete --price-id PRICE_ID --confirm`",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("row error %q missing %q", got, want)
			}
		}
		// A territory-wide bulk delete would also remove the other plan's schedule.
		if strings.Contains(got, "prices delete --subscription-id") {
			t.Fatalf("row error %q suggests a territory-wide delete", got)
		}
	}
}

func TestSubscriptionsPricesImport_SkipsExactExistingPrice(t *testing.T) {
	setupAuth(t)

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	postCount := 0
	readCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
			assertSubscriptionPriceImportStateQuery(t, req)
			readCount++
			if req.URL.Query().Get("cursor") == "" {
				return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{"next":"/v1/subscriptions/8000000001/prices?cursor=page-2&limit=1&include=territory"}}`), nil
			}
			body := `{"data":[{"type":"subscriptionPrices","id":"price-existing","attributes":{"startDate":"2026-08-01","preserved":true,"planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-usa"}}}}],"links":{}}`
			return jsonHTTPResponse(http.StatusOK, body), nil
		case req.Method == http.MethodPost:
			postCount++
			t.Fatalf("exact existing price must not be posted again")
			return nil, nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	http.DefaultTransport = withImportPricePoints("19.99", http.DefaultTransport)

	csvPath := filepath.Join(t.TempDir(), "input.csv")
	csvBody := "territory,price,start_date,preserved,price_point_id\nUSA,19.99,2026-08-01,true,pp-usa\n"
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csvPath, "--output", "json", "--confirm"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	var summary struct {
		Created int `json:"created"`
		Skipped int `json:"skipped"`
		Failed  int `json:"failed"`
		Results []struct {
			Status string `json:"status"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(stdout), &summary); err != nil {
		t.Fatalf("parse JSON summary: %v", err)
	}
	if summary.Created != 0 || summary.Skipped != 1 || summary.Failed != 0 || postCount != 0 || readCount != 2 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if len(summary.Results) != 1 || summary.Results[0].Status != "skipped" {
		t.Fatalf("expected skipped row result, got %+v", summary.Results)
	}
}

func TestSubscriptionsPricesImport_ReconcilesAmbiguousCreateWithoutReplay(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_MAX_RETRIES", "2")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	readCount := 0
	postCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
			assertSubscriptionPriceImportStateQuery(t, req)
			readCount++
			if readCount == 1 {
				return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
			}
			if req.URL.Query().Get("filter[territory]") != "USA" {
				// Unscoped pages shift when other territories gain prices mid-read.
				other := `{"type":"subscriptionPrices","id":"price-other","attributes":{"startDate":"2026-08-01","preserved":false,"planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"GBR"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-gbr"}}}}`
				next := `"/v1/subscriptions/8000000001/prices?cursor=page-2"`
				if req.URL.Query().Get("cursor") != "" {
					next = `""`
				}
				return jsonHTTPResponse(http.StatusOK, `{"data":[`+other+`],"links":{"next":`+next+`}}`), nil
			}
			body := `{"data":[{"type":"subscriptionPrices","id":"price-created","attributes":{"startDate":"2026-08-01","preserved":false,"planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-usa"}}}}],"links":{}}`
			return jsonHTTPResponse(http.StatusOK, body), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
			postCount++
			return jsonHTTPResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","detail":"ambiguous"}]}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	http.DefaultTransport = withImportPricePoints("19.99", http.DefaultTransport)

	csvPath := filepath.Join(t.TempDir(), "input.csv")
	csvBody := "territory,price,start_date,price_point_id\nUSA,19.99,2026-08-01,pp-usa\n"
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csvPath, "--output", "json", "--confirm"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	var summary struct {
		Reconciled int `json:"reconciled"`
		Failed     int `json:"failed"`
		Results    []struct {
			Status string `json:"status"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(stdout), &summary); err != nil {
		t.Fatalf("parse JSON summary: %v", err)
	}
	if summary.Reconciled != 1 || summary.Failed != 0 || postCount != 1 || readCount != 2 {
		t.Fatalf("unexpected recovery result: summary=%+v posts=%d reads=%d", summary, postCount, readCount)
	}
	if len(summary.Results) != 1 || summary.Results[0].Status != "reconciled" {
		t.Fatalf("expected reconciled row result, got %+v", summary.Results)
	}
}

func TestSubscriptionsPricesImport_SkipsImmediatePriceWithConcreteEffectiveDate(t *testing.T) {
	setupAuth(t)
	// 17:30 PDT on 2026-09-30: an immediate price carries the Pacific date.
	t.Cleanup(setRootNow(func() time.Time {
		return time.Date(2026, time.October, 1, 0, 30, 0, 0, time.UTC)
	}))

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	readCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
			assertSubscriptionPriceImportStateQuery(t, req)
			readCount++
			body := `{"data":[{"type":"subscriptionPrices","id":"price-existing","attributes":{"startDate":"2026-09-30","preserved":false,"planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-usa"}}}}],"links":{}}`
			return jsonHTTPResponse(http.StatusOK, body), nil
		case req.Method == http.MethodPost:
			t.Fatalf("current immediate price must not be posted again")
			return nil, nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	http.DefaultTransport = withImportPricePoints("19.99", http.DefaultTransport)

	csvPath := filepath.Join(t.TempDir(), "input.csv")
	if err := os.WriteFile(csvPath, []byte("territory,price,price_point_id\nUSA,19.99,pp-usa\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csvPath, "--output", "json", "--confirm"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})
	var summary struct {
		Skipped int `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(stdout), &summary); err != nil {
		t.Fatalf("parse summary: %v", err)
	}
	if summary.Skipped != 1 || readCount != 1 {
		t.Fatalf("expected one indexed skip, summary=%+v reads=%d", summary, readCount)
	}
}

func TestSubscriptionsPricesImport_RetriesTimedOutInitialStateRead(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	t.Setenv("ASC_TIMEOUT", "50ms")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	readCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/8000000001/prices" {
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, errors.New("test transport assertion failed")
		}
		assertSubscriptionPriceImportStateQuery(t, req)
		readCount++
		if readCount == 1 {
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
		if err := req.Context().Err(); err != nil {
			t.Errorf("expected fresh state-read context, got %v", err)
			return nil, errors.New("test transport assertion failed")
		}
		body := `{"data":[{"type":"subscriptionPrices","id":"price-existing","attributes":{"startDate":"2026-08-01","preserved":false,"planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-usa"}}}}],"links":{}}`
		return jsonHTTPResponse(http.StatusOK, body), nil
	})
	http.DefaultTransport = withImportPricePoints("19.99", http.DefaultTransport)

	csvPath := filepath.Join(t.TempDir(), "input.csv")
	if err := os.WriteFile(csvPath, []byte("territory,price,start_date,price_point_id\nUSA,19.99,2026-08-01,pp-usa\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csvPath, "--output", "json", "--confirm"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		var runErr error
		synctest.Test(t, func(*testing.T) { runErr = root.Run(context.Background()) })
		if err := runErr; err != nil {
			t.Fatalf("run error: %v", err)
		}
	})
	if !strings.Contains(stdout, `"skipped":1`) || readCount != 2 {
		t.Fatalf("expected fresh-context retry and skip, reads=%d output=%s", readCount, stdout)
	}
}

func TestSubscriptionsPricesImport_RetriesTimedOutPricePointRead(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	t.Setenv("ASC_TIMEOUT", "50ms")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	readCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/8000000001/pricePoints" {
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, errors.New("test transport assertion failed")
		}
		assertSubscriptionPricePointImportQuery(t, req, "USA")
		readCount++
		if readCount == 1 {
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
		if err := req.Context().Err(); err != nil {
			t.Errorf("expected fresh price-point context, got %v", err)
			return nil, errors.New("test transport assertion failed")
		}
		return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"pp-usa","attributes":{"customerPrice":"19.99"}}],"links":{}}`), nil
	})

	csvPath := filepath.Join(t.TempDir(), "input.csv")
	if err := os.WriteFile(csvPath, []byte("territory,price\nUSA,19.99\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csvPath, "--dry-run", "--output", "json"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		var runErr error
		synctest.Test(t, func(*testing.T) { runErr = root.Run(context.Background()) })
		if err := runErr; err != nil {
			t.Fatalf("run error: %v", err)
		}
	})
	if !strings.Contains(stdout, `"created":1`) || readCount != 2 {
		t.Fatalf("expected fresh-context price-point retry, reads=%d output=%s", readCount, stdout)
	}
}

func TestSubscriptionsPricesImport_RetriesTimedOutSelectorResolution(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	t.Setenv("ASC_TIMEOUT", "50ms")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	groupReads := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/1/subscriptionGroups":
			groupReads++
			if groupReads == 1 {
				<-req.Context().Done()
				return nil, req.Context().Err()
			}
			if err := req.Context().Err(); err != nil {
				t.Errorf("expected fresh selector context, got %v", err)
				return nil, errors.New("test transport assertion failed")
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionGroups","id":"group-1"}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionGroups/group-1/subscriptions":
			if got := req.URL.Query().Get("filter[productId]"); got != "com.example.monthly" {
				t.Errorf("unexpected product ID filter: %q", got)
				return nil, errors.New("test transport assertion failed")
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptions","id":"8000000001","attributes":{"name":"Monthly","productId":"com.example.monthly"}}],"links":{}}`), nil
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, errors.New("unexpected test transport request")
		}
	})
	http.DefaultTransport = withImportPricePoints("19.99", http.DefaultTransport)

	csvPath := filepath.Join(t.TempDir(), "input.csv")
	if err := os.WriteFile(csvPath, []byte("territory,price,price_point_id\nUSA,19.99,pp-usa\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "pricing", "prices", "import",
			"--subscription-id", "com.example.monthly", "--app", "1", "--input", csvPath, "--dry-run", "--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		var runErr error
		synctest.Test(t, func(*testing.T) { runErr = root.Run(context.Background()) })
		if err := runErr; err != nil {
			t.Fatalf("run error: %v", err)
		}
	})
	if !strings.Contains(stdout, `"subscriptionId":"8000000001"`) || groupReads != 2 {
		t.Fatalf("expected selector retry and resolved ID, reads=%d output=%s", groupReads, stdout)
	}
}

func TestSubscriptionsPricesImport_PrintsFailuresWhenArtifactWriteFails(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".asc", []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/prices", "fields[subscriptionPrices]=startDate,preserved,planType,territory,subscriptionPricePoint", "filter[planType]=UPFRONT", "include=territory,subscriptionPricePoint", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/pricePoints", "fields[subscriptionPricePoints]=customerPrice", "filter[territory]=USA", "limit=8000"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"pp-usa","attributes":{"customerPrice":"19.99"}}],"links":{}}`))
	reg.Register(asctest.POST("/v1/subscriptionPrices").JSONBody(`{"data":{"type":"subscriptionPrices","attributes":{"planType":"UPFRONT"},"relationships":{"subscription":{"data":{"type":"subscriptions","id":"8000000001"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-usa"}},"territory":{"data":{"type":"territories","id":"USA"}}}}}`),
		asctest.JSON(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","detail":"invalid price"}]}`))
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/prices", "fields[subscriptionPrices]=startDate,preserved,planType,territory,subscriptionPricePoint", "filter[planType]=UPFRONT", "filter[territory]=USA", "include=territory,subscriptionPricePoint", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))

	csvPath := filepath.Join(t.TempDir(), "input.csv")
	if err := os.WriteFile(csvPath, []byte("territory,price,price_point_id\nUSA,19.99,pp-usa\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	var runErr error
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csvPath, "--output", "json", "--confirm"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})
	if _, ok := errors.AsType[ReportedError](runErr); !ok {
		t.Fatalf("expected ReportedError, got %v", runErr)
	}
	var summary struct {
		Failed               int    `json:"failed"`
		FailureArtifactError string `json:"failureArtifactError"`
		Results              []struct {
			Status   string `json:"status"`
			Error    string `json:"error"`
			PlanType string `json:"planType"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(stdout), &summary); err != nil {
		t.Fatalf("parse summary: %v\n%s", err, stdout)
	}
	if summary.Failed != 1 || summary.FailureArtifactError == "" || len(summary.Results) != 1 || summary.Results[0].Status != "failed" || summary.Results[0].Error == "" || summary.Results[0].PlanType != "UPFRONT" {
		t.Fatalf("unexpected failure summary: %+v", summary)
	}
}

func assertSubscriptionPriceImportStateQuery(t *testing.T, req *http.Request) {
	t.Helper()
	if got := req.URL.Query().Get("fields[subscriptionPrices]"); got != "startDate,preserved,planType,territory,subscriptionPricePoint" {
		t.Fatalf("unexpected subscription price fields: %q", got)
	}
	if got := req.URL.Query().Get("include"); got != "territory,subscriptionPricePoint" {
		t.Fatalf("unexpected subscription price include: %q", got)
	}
	if got := req.URL.Query().Get("filter[planType]"); got != "UPFRONT" {
		t.Fatalf("unexpected subscription price plan filter: %q", got)
	}
	if got := req.URL.Query().Get("limit"); got != "200" {
		t.Fatalf("unexpected subscription price limit: %q", got)
	}
}

func assertSubscriptionPricePointImportQuery(t *testing.T, req *http.Request, territory string) {
	t.Helper()
	if got := req.URL.Query().Get("fields[subscriptionPricePoints]"); got != "customerPrice" {
		t.Fatalf("unexpected price point fields: %q", got)
	}
	if got := req.URL.Query().Get("filter[territory]"); got != territory {
		t.Fatalf("unexpected price point territory: %q", got)
	}
	if got := req.URL.Query().Get("limit"); got != "8000" {
		t.Fatalf("unexpected price point limit: %q", got)
	}
}

func TestSubscriptionsPricesImport_WritesVersionedFailureArtifact(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Chdir(t.TempDir())

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/prices", "fields[subscriptionPrices]=startDate,preserved,planType,territory,subscriptionPricePoint", "filter[planType]=UPFRONT", "include=territory,subscriptionPricePoint", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/pricePoints", "fields[subscriptionPricePoints]=customerPrice", "filter[territory]=USA", "limit=8000"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"pp-usa","attributes":{"customerPrice":"19.99"}}],"links":{}}`))
	reg.Register(asctest.POST("/v1/subscriptionPrices").JSONBody(`{"data":{"type":"subscriptionPrices","attributes":{"planType":"UPFRONT"},"relationships":{"subscription":{"data":{"type":"subscriptions","id":"8000000001"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-usa"}},"territory":{"data":{"type":"territories","id":"USA"}}}}}`),
		asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","detail":"still unavailable"}]}`))
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/prices", "fields[subscriptionPrices]=startDate,preserved,planType,territory,subscriptionPricePoint", "filter[planType]=UPFRONT", "filter[territory]=USA", "include=territory,subscriptionPricePoint", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))

	csvPath := filepath.Join(t.TempDir(), "input.csv")
	csvBody := "territory,price,price_point_id\nUSA,19.99,pp-usa\n"
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	var runErr error
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csvPath, "--output", "json", "--confirm"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})
	if _, ok := errors.AsType[ReportedError](runErr); !ok {
		t.Fatalf("expected ReportedError, got %v", runErr)
	}

	var summary struct {
		Failed              int    `json:"failed"`
		FailureArtifactPath string `json:"failureArtifactPath"`
	}
	if err := json.Unmarshal([]byte(stdout), &summary); err != nil {
		t.Fatalf("parse JSON summary: %v", err)
	}
	if summary.Failed != 1 || summary.FailureArtifactPath == "" {
		t.Fatalf("expected failure artifact, got %+v", summary)
	}
	data, err := os.ReadFile(summary.FailureArtifactPath)
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}
	var artifact struct {
		SchemaVersion int `json:"schemaVersion"`
		Failed        int `json:"failed"`
		Results       []struct {
			Status               string `json:"status"`
			Territory            string `json:"territory"`
			Price                string `json:"price"`
			PricePointID         string `json:"pricePointId"`
			StartDate            string `json:"startDate"`
			PreserveCurrentPrice bool   `json:"preserveCurrentPrice"`
			PlanType             string `json:"planType"`
		} `json:"results"`
	}
	if err := json.Unmarshal(data, &artifact); err != nil {
		t.Fatalf("parse artifact: %v", err)
	}
	if artifact.SchemaVersion != 1 || artifact.Failed != 1 || len(artifact.Results) != 1 || artifact.Results[0].Status != "failed" {
		t.Fatalf("unexpected artifact: %+v", artifact)
	}
	result := artifact.Results[0]
	if result.Territory != "USA" || result.Price != "19.99" || result.PricePointID != "pp-usa" || result.StartDate != "" || result.PreserveCurrentPrice || result.PlanType != "UPFRONT" {
		t.Fatalf("artifact is missing desired price state: %+v", result)
	}
}
