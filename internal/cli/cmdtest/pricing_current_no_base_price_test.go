package cmdtest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

const pricingCurrentScheduleBody = `{"data":{"type":"appPriceSchedules","id":"schedule-1","attributes":{}}}`

// newPricingCurrentScheduleServer serves an existing price schedule whose base
// territory is USA and whose manual prices are manualPricesBody.
func newPricingCurrentScheduleServer(t *testing.T, manualPricesBody string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/appPriceSchedule":
			_, _ = w.Write([]byte(pricingCurrentScheduleBody))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appPriceSchedules/schedule-1/baseTerritory":
			_, _ = w.Write([]byte(`{"data":{"type":"territories","id":"USA","attributes":{"currency":"USD"}}}`))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appPriceSchedules/schedule-1/manualPrices":
			_, _ = w.Write([]byte(manualPricesBody))
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			http.Error(w, "unexpected request", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func appPricesBody(prices ...string) string {
	return `{"data":[` + strings.Join(prices, ",") + `],"included":[` +
		`{"type":"appPricePoints","id":"pp-free","attributes":{"customerPrice":"0.00","proceeds":"0.00"}},` +
		`{"type":"appPricePoints","id":"pp-no-amount","attributes":{"proceeds":"1.69"}},` +
		`{"type":"appPricePoints","id":"pp-paid","attributes":{"customerPrice":"1.99","proceeds":"1.69"}},` +
		`{"type":"territories","id":"USA","attributes":{"currency":"USD"}}` +
		`],"links":{"next":""}}`
}

func appPriceResource(id, pricePointID, startDate, endDate string) string {
	attributes := `"manual":true`
	if startDate != "" {
		attributes += `,"startDate":"` + startDate + `"`
	}
	if endDate != "" {
		attributes += `,"endDate":"` + endDate + `"`
	}
	return `{"type":"appPrices","id":"` + id + `","attributes":{` + attributes + `},"relationships":{` +
		`"territory":{"data":{"type":"territories","id":"USA"}},` +
		`"appPricePoint":{"data":{"type":"appPricePoints","id":"` + pricePointID + `"}}}}`
}

func TestPricingCurrentNoBaseTerritoryPriceIsExpectedNegative(t *testing.T) {
	tests := []struct {
		name       string
		prices     []string
		output     string
		wantStdout string
		wantTable  []string
		wantStderr string
	}{
		{
			name:       "no manual prices",
			wantStdout: `{"appId":"app-1","configured":false,"baseTerritory":"USA","reason":"no_current_base_price"}`,
			wantStderr: `App app-1 has no current price for base territory USA; set one with: asc pricing schedule create --app app-1 --free --base-territory "USA" (for a paid app, use --price PRICE instead of --free)`,
		},
		{
			name:       "base price ended today",
			prices:     []string{appPriceResource("price-1", "pp-paid", "2026-01-01", "2026-03-01")},
			wantStdout: `{"appId":"app-1","configured":false,"baseTerritory":"USA","reason":"no_current_base_price"}`,
			wantStderr: `App app-1 has no current price for base territory USA; set one with: asc pricing schedule create --app app-1 --free --base-territory "USA" (for a paid app, use --price PRICE instead of --free)`,
		},
		{
			name:       "only a future base price",
			prices:     []string{appPriceResource("price-1", "pp-paid", "2026-03-05", "")},
			wantStdout: `{"appId":"app-1","configured":false,"baseTerritory":"USA","reason":"no_current_base_price","nextStartDate":"2026-03-05"}`,
			wantStderr: `App app-1 has no current price for base territory USA (the next base price starts 2026-03-05); set one with: asc pricing schedule create --app app-1 --free --base-territory "USA" (for a paid app, use --price PRICE instead of --free)`,
		},
		{
			name:       "only a future base price table",
			prices:     []string{appPriceResource("price-1", "pp-paid", "2026-03-05", "")},
			output:     "table",
			wantTable:  []string{"Base Territory", "Reason", "Next Start Date", "USA", "no_current_base_price", "2026-03-05", "false"},
			wantStderr: `App app-1 has no current price for base territory USA (the next base price starts 2026-03-05); set one with: asc pricing schedule create --app app-1 --free --base-territory "USA" (for a paid app, use --price PRICE instead of --free)`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			server := newPricingCurrentScheduleServer(t, appPricesBody(test.prices...))

			output := test.output
			if output == "" {
				output = "json"
			}
			stdout, stderr, runErr := runPricingCurrentAt(t, server, mustParseRFC3339(t, "2026-03-01T20:00:00Z"), "pricing", "current", "--app", "app-1", "--output", output)

			assertNotConfiguredExpectedNegative(t, runErr, "This app has no current price in its base territory. Set one with asc pricing schedule create --app APP_ID --base-territory BASE_TERRITORY and either --free or --price PRICE, using baseTerritory from stdout.")
			for _, want := range test.wantTable {
				if !strings.Contains(stdout, want) {
					t.Fatalf("expected table to contain %q, got %q", want, stdout)
				}
			}
			if want := test.wantStdout + "\n"; test.wantTable == nil && stdout != want {
				t.Fatalf("stdout = %q, want %q", stdout, want)
			}
			if want := test.wantStderr + "\n"; stderr != want {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
			if !strings.Contains(runErr.Error(), `pricing current: app "app-1" has no current price for base territory USA`) {
				t.Fatalf("unexpected error: %v", runErr)
			}
		})
	}
}

// App Store Connect's day is the US Pacific date, so at 00:30 UTC on
// 2026-03-01 (16:30 PST on 2026-02-28) a price starting 2026-03-01 has not
// started yet and the price ending 2026-03-01 still applies.
func TestPricingCurrentUsesUSPacificDayAtUTCMidnight(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	server := newPricingCurrentScheduleServer(t, appPricesBody(
		appPriceResource("price-1", "pp-free", "", "2026-03-01"),
		appPriceResource("price-2", "pp-paid", "2026-03-01", ""),
	))

	tests := []struct {
		now  string
		want string
	}{
		{now: "2026-03-01T00:30:00Z", want: `{"appId":"app-1","baseTerritory":"USA","customerPrice":"0.00","proceeds":"0.00","currency":"USD","isFree":true}`},
		{now: "2026-03-01T08:00:00Z", want: `{"appId":"app-1","baseTerritory":"USA","customerPrice":"1.99","proceeds":"1.69","currency":"USD","isFree":false}`},
	}
	for _, test := range tests {
		t.Run(test.now, func(t *testing.T) {
			stdout, stderr, runErr := runPricingCurrentAt(t, server, mustParseRFC3339(t, test.now), "pricing", "current", "--app", "app-1", "--output", "json")
			if runErr != nil {
				t.Fatalf("run error: %v (stderr %q)", runErr, stderr)
			}
			if want := test.want + "\n"; stdout != want {
				t.Fatalf("stdout = %q, want %q", stdout, want)
			}
		})
	}
}

func TestPricingCurrentReportsUnreadablePrices(t *testing.T) {
	const (
		opaque  = `{"type":"appPrices","id":"opaque","attributes":{"manual":true,"startDate":"2026-02-01"}}`
		noPoint = `{"type":"appPrices","id":"no-point","attributes":{"manual":true,"startDate":"2026-02-01"},"relationships":{"territory":{"data":{"type":"territories","id":"%s"}}}}`
	)
	readable := appPriceResource("price-1", "pp-paid", "2026-01-01", "")
	for _, test := range []struct {
		name       string
		prices     []string
		args       []string
		wantStdout string
		wantErr    string
		wantStderr string
	}{
		{name: "newest base price", prices: []string{readable, fmt.Sprintf(noPoint, "USA")}, wantErr: `current price in USA: could not read price "no-point"`},
		{name: "only price has no territory", prices: []string{opaque}, wantErr: `current price in USA: could not read price "opaque"`},
		{
			name:    "price point without an amount",
			prices:  []string{appPriceResource("price-1", "pp-no-amount", "2026-01-01", "")},
			wantErr: `current price point "pp-no-amount" for territory USA has no customer price`,
		},
		{name: "requested territory", prices: []string{readable, fmt.Sprintf(noPoint, "FRA")}, args: []string{"--territory", "USA,FRA"}, wantErr: `current price in FRA: could not read price "no-point"`},
		{
			name: "another price has no territory", prices: []string{readable, opaque},
			wantStdout: `{"appId":"app-1","baseTerritory":"USA","customerPrice":"1.99","proceeds":"1.69","currency":"USD","isFree":false}`,
			wantStderr: `Warning: could not read price "opaque"; the prices shown may be incomplete`,
		},
		{
			name: "one of the listed territories", prices: []string{readable, fmt.Sprintf(noPoint, "FRA")}, args: []string{"--all-territories"},
			wantStdout: `{"appId":"app-1","baseTerritory":"USA","isFree":false,"territories":[{"territory":"USA","customerPrice":"1.99","proceeds":"1.69","currency":"USD"}]}`,
			wantStderr: `Warning: current price in FRA: could not read price "no-point"`,
		},
		{
			name: "replaced price", prices: []string{appPriceResource("price-2", "pp-paid", "2026-03-01", ""), fmt.Sprintf(noPoint, "USA")},
			wantStdout: `{"appId":"app-1","baseTerritory":"USA","customerPrice":"1.99","proceeds":"1.69","currency":"USD","isFree":false}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			schedule := newPricingCurrentScheduleServer(t, appPricesBody(test.prices...))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if strings.HasSuffix(req.URL.Path, "/automaticPrices") {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"data":[],"links":{}}`))
					return
				}
				schedule.Config.Handler.ServeHTTP(w, req)
			}))
			t.Cleanup(server.Close)

			args := append([]string{"pricing", "current", "--app", "app-1", "--output", "json"}, test.args...)
			stdout, stderr, err := runPricingCurrentAt(t, server, mustParseRFC3339(t, "2026-03-01T20:00:00Z"), args...)
			if (err != nil) != (test.wantErr != "") || err != nil && !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error = %v, want %q (stdout %q)", err, test.wantErr, stdout)
			}
			if strings.TrimSpace(stdout) != test.wantStdout || strings.TrimSpace(stderr) != test.wantStderr {
				t.Fatalf("stdout = %q stderr = %q, want %q and %q", stdout, stderr, test.wantStdout, test.wantStderr)
			}
		})
	}
}

// runPricingCurrentAt runs args on test deps whose client sends every request
// to server and whose clock reads now.
func runPricingCurrentAt(t *testing.T, server *httptest.Server, now time.Time, args ...string) (string, string, error) {
	t.Helper()
	d, stdout, stderr := newTestDeps(t, stubServerClient(t, server))
	d.Now = func() time.Time { return now }
	root := rootcmd.RootCommandWithDeps("1.2.3", d)
	if err := root.Parse(args); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	err := root.Run(context.Background())
	return stdout.String(), stderr.String(), err
}

func TestPricingCurrentUsesCurrencyOfBaseTerritory(t *testing.T) {
	body := strings.Replace(appPricesBody(appPriceResource("price-1", "pp-paid", "2026-01-01", "")), `"attributes":{"currency":"USD"}`, `"attributes":{}`, 1)
	server := newPricingCurrentScheduleServer(t, body)
	stdout, _, err := runPricingCurrentAt(t, server, mustParseRFC3339(t, "2026-03-01T20:00:00Z"), "pricing", "current", "--app", "app-1", "--output", "json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, `"currency":"USD"`) {
		t.Fatalf("stdout = %q, want the currency from the base territory answer", stdout)
	}
}
