package cmdtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
)

// The fake allows a fixed number of requests per minute of the test's fake
// clock, so a 175-territory import has to need few requests and wait for the
// limit to clear.
func TestSubscriptionsPricesImport_FullTerritoryImportUnderRateLimit(t *testing.T) {
	const requestsPerMinute = 300
	for _, tc := range []struct {
		name   string
		clears bool
	}{
		{"limit clears", true},
		{"limit never clears", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_MAX_RETRIES", "3")
			t.Chdir(t.TempDir())
			territories := importTestTerritories(t, 175)

			var mu sync.Mutex
			var windowStart time.Time
			accepted, rejected, pricePointReads := 0, 0, 0
			created := map[string]int{}
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				mu.Lock()
				defer mu.Unlock()
				if now := time.Now(); windowStart.IsZero() || (tc.clears && now.Sub(windowStart) >= time.Minute) {
					windowStart, accepted = now, 0
				}
				if accepted >= requestsPerMinute {
					rejected++
					return jsonHTTPResponse(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"The request rate limit has been reached."}]}`), nil
				}
				accepted++

				requested := strings.Split(req.URL.Query().Get("filter[territory]"), ",")
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/subscriptions/8000000001/prices":
					if requested[0] == "" {
						requested = territories
					}
					var prices []string
					for _, territory := range requested {
						prices = append(prices, importTestPrice("old", territory, ""))
						if created[territory] > 0 {
							prices = append(prices, importTestPrice("new", territory, "2030-01-01"))
						}
					}
					return jsonHTTPResponse(http.StatusOK, `{"data":[`+strings.Join(prices, ",")+`],"links":{}}`), nil
				case "GET /v1/subscriptions/8000000001/pricePoints":
					pricePointReads++
					var points []string
					for _, territory := range requested {
						points = append(points, importTestPricePoint(territory))
					}
					return jsonHTTPResponse(http.StatusOK, `{"data":[`+strings.Join(points, ",")+`],"links":{}}`), nil
				case "GET /v1/subscriptionPriceTiers":
					return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
				case "POST /v1/subscriptionPrices":
					body, err := io.ReadAll(req.Body)
					if err != nil {
						return nil, err
					}
					var payload struct {
						Data struct {
							Relationships struct {
								Territory, SubscriptionPricePoint struct {
									Data struct{ ID string }
								}
							}
						}
					}
					if err := json.Unmarshal(body, &payload); err != nil {
						return nil, err
					}
					territory := payload.Data.Relationships.Territory.Data.ID
					if point := payload.Data.Relationships.SubscriptionPricePoint.Data.ID; point != "new-"+territory {
						t.Errorf("territory %s got price point %s", territory, point)
					}
					created[territory]++
					return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"new-`+territory+`"}}`), nil
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
					return jsonHTTPResponse(http.StatusNotFound, `{}`), nil
				}
			}))

			csv := filepath.Join(t.TempDir(), "prices.csv")
			if err := os.WriteFile(csv, []byte("territory,price\n"+strings.Join(territories, ",9.99\n")+",9.99\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			stdout, stderr, err := runCommandOnFakeClock(t, []string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csv, "--start-date", "2030-01-01", "--output", "json", "--confirm"})

			var summary struct {
				Created, Failed int
				Results         []struct{ Territory, Status string }
			}
			if jsonErr := json.Unmarshal([]byte(stdout), &summary); jsonErr != nil {
				t.Fatalf("parse summary: %v; run error %v", jsonErr, err)
			}
			if (err == nil) != tc.clears || (summary.Failed == 0) != tc.clears {
				t.Errorf("run error = %v with %d failed rows, want success %t", err, summary.Failed, tc.clears)
			}
			if len(summary.Results) != len(territories) || summary.Created != len(created) {
				t.Errorf("reported %d rows and %d created, want %d rows and %d created", len(summary.Results), summary.Created, len(territories), len(created))
			}
			for _, result := range summary.Results {
				if want := map[string]int{"created": 1}[result.Status]; created[result.Territory] != want {
					t.Errorf("%s reported %s after %d writes", result.Territory, result.Status, created[result.Territory])
				}
			}
			if pricePointReads > 22 || rejected > 300 {
				t.Errorf("sent %d price point reads and %d rate-limited requests, want at most 22 and 300", pricePointReads, rejected)
			}
			if !strings.Contains(stderr, "rate limiting requests; waiting 30s") {
				t.Errorf("stderr does not report the wait: %q", stderr)
			}
		})
	}
}

// The fake rejects every price point read with Retry-After until that long after
// the first one. One worker reads the ten territories in two groups.
func TestSubscriptionsPricesImport_PricePointReadsUnderRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		name       string
		firstPrice string
		retryAfter time.Duration
		maxDelay   string
		args       []string
		wantReads  int
		wantFailed int
		wantError  string
	}{
		{name: "too long to wait for", firstPrice: "9.99", retryAfter: 2 * time.Minute, wantReads: 2, wantFailed: 10, wantError: "asked to wait 2m0s"},
		{name: "longer than ASC_MAX_DELAY", firstPrice: "9.99", retryAfter: 20 * time.Second, maxDelay: "10s", wantReads: 2, wantFailed: 10, wantError: "exceeding the 10s retry cap"},
		{name: "longer than the default cap", firstPrice: "9.99", retryAfter: 45 * time.Second, wantReads: 3},
		{name: "first row invalid and stop on error", firstPrice: "free", args: []string{"--continue-on-error=false"}, wantFailed: 1, wantError: `price "free" is not a valid numeric value`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_MAX_RETRIES", "3")
			t.Setenv("ASC_MAX_DELAY", tc.maxDelay)
			t.Chdir(t.TempDir())
			territories := importTestTerritories(t, 10)

			var mu sync.Mutex
			var firstRead time.Time
			reads := 0
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				mu.Lock()
				defer mu.Unlock()
				if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/8000000001/pricePoints" {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
					return jsonHTTPResponse(http.StatusNotFound, `{}`), nil
				}
				reads++
				if firstRead.IsZero() {
					firstRead = time.Now()
				}
				if time.Since(firstRead) < tc.retryAfter {
					resp := jsonHTTPResponse(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"The request rate limit has been reached."}]}`)
					resp.Header.Set("Retry-After", fmt.Sprint(int(tc.retryAfter.Seconds())))
					return resp, nil
				}
				var points []string
				for _, territory := range strings.Split(req.URL.Query().Get("filter[territory]"), ",") {
					points = append(points, importTestPricePoint(territory))
				}
				return jsonHTTPResponse(http.StatusOK, `{"data":[`+strings.Join(points, ",")+`],"links":{}}`), nil
			}))

			csv := filepath.Join(t.TempDir(), "prices.csv")
			rows := "territory,price\n" + territories[0] + "," + tc.firstPrice + "\n" + strings.Join(territories[1:], ",9.99\n") + ",9.99\n"
			if err := os.WriteFile(csv, []byte(rows), 0o600); err != nil {
				t.Fatal(err)
			}
			args := append([]string{"subscriptions", "pricing", "prices", "import", "--subscription-id", "8000000001", "--input", csv, "--output", "json", "--workers", "1", "--dry-run"}, tc.args...)
			stdout, _, runErr := runCommandOnFakeClock(t, args)

			var summary struct {
				Failed   int
				Failures []struct{ Error string }
			}
			if err := json.Unmarshal([]byte(stdout), &summary); err != nil {
				t.Fatalf("parse summary: %v; run error %v", err, runErr)
			}
			if reads != tc.wantReads || summary.Failed != tc.wantFailed || (runErr != nil) != (tc.wantFailed > 0) {
				t.Errorf("sent %d price point reads with %d failed rows and error %v, want %d reads and %d failed rows", reads, summary.Failed, runErr, tc.wantReads, tc.wantFailed)
			}
			for _, failure := range summary.Failures {
				if !strings.Contains(failure.Error, tc.wantError) {
					t.Errorf("row error = %q, want it to contain %q", failure.Error, tc.wantError)
				}
			}
		})
	}
}

func importTestPricePoint(territory string) string {
	return fmt.Sprintf(`{"type":"subscriptionPricePoints","id":"new-%[1]s","attributes":{"customerPrice":"9.99"},"relationships":{"territory":{"data":{"type":"territories","id":"%[1]s"}}}}`, territory)
}

func importTestPrice(prefix, territory, startDate string) string {
	return fmt.Sprintf(`{"type":"subscriptionPrices","id":"%[1]s-%[2]s","attributes":{"planType":"UPFRONT","startDate":"%[3]s"},"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"%[1]s-%[2]s"}},"territory":{"data":{"type":"territories","id":"%[2]s"}}}}`, prefix, territory, startDate)
}

func importTestTerritories(t *testing.T, count int) []string {
	t.Helper()
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	var territories []string
	for i := range len(letters) * len(letters) * len(letters) {
		code := string([]byte{letters[i/676], letters[i/26%26], letters[i%26]})
		if id, err := ascterritory.Normalize(code); err == nil && id == code {
			territories = append(territories, code)
		}
	}
	if len(territories) < count {
		t.Fatalf("found %d territories, want at least %d", len(territories), count)
	}
	return slices.Clip(territories[:count])
}
