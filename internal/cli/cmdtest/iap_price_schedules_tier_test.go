package cmdtest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestIAPPriceSchedulesCreateValidationErrors(t *testing.T) {
	setupUsageExitCodeEnv(t)

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "tier with prices",
			args:    []string{"iap", "pricing", "schedules", "create", "--iap-id", "9000000003", "--base-territory", "USA", "--tier", "5", "--prices", "PP:2026-03-01"},
			wantErr: "--prices and --tier/--price are mutually exclusive",
		},
		{
			name:    "tier with price",
			args:    []string{"iap", "pricing", "schedules", "create", "--iap-id", "9000000003", "--base-territory", "USA", "--tier", "5", "--price", "4.99"},
			wantErr: "--tier and --price are mutually exclusive",
		},
		{
			name:    "non-numeric price",
			args:    []string{"iap", "pricing", "schedules", "create", "--iap-id", "9000000003", "--base-territory", "USA", "--price", "abc"},
			wantErr: "--price must be a number",
		},
		{
			name:    "start date with prices",
			args:    []string{"iap", "pricing", "schedules", "create", "--iap-id", "9000000003", "--base-territory", "USA", "--prices", "PP", "--start-date", "2027-02-01"},
			wantErr: "--start-date applies only to --tier or --price; with --prices, put the date in each entry: PRICE_POINT_ID:YYYY-MM-DD",
		},
		{
			name:    "invalid tier start date",
			args:    []string{"iap", "pricing", "schedules", "create", "--iap-id", "9000000003", "--base-territory", "USA", "--tier", "1", "--start-date", "invalid"},
			wantErr: "--start-date must be in YYYY-MM-DD format",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertUsageExitCode(t, test.args, test.wantErr)
		})
	}
}

func TestIAPPriceSchedulesCreate_TierUsesIAPPricePoints(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000003/pricePoints", "filter[territory]=USA", "limit=8000"),
		asctest.JSON(http.StatusOK, `{
			"data":[
				{"type":"inAppPurchasePricePoints","id":"iap-pp-1","attributes":{"customerPrice":"0.99","proceeds":"0.70"}},
				{"type":"inAppPurchasePricePoints","id":"iap-pp-2","attributes":{"customerPrice":"1.99","proceeds":"1.40"}},
				{"type":"inAppPurchasePricePoints","id":"iap-pp-3","attributes":{"customerPrice":"2.99","proceeds":"2.10"}}
			],
			"links":{"next":""}
		}`))
	registerIAPPriceSchedule(reg, http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
	reg.Register(asctest.POST("/v1/inAppPurchasePriceSchedules").JSONBody(`{"data":{"type":"inAppPurchasePriceSchedules","relationships":{"inAppPurchase":{"data":{"type":"inAppPurchases","id":"9000000003"}},"baseTerritory":{"data":{"type":"territories","id":"USA"}},"manualPrices":{"data":[{"type":"inAppPurchasePrices","id":"${local-manual-price-1}"}]}}},"included":[{"type":"inAppPurchasePrices","id":"${local-manual-price-1}","attributes":{"startDate":"2026-03-01"},"relationships":{"inAppPurchaseV2":{"data":{"type":"inAppPurchases","id":"9000000003"}},"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"iap-pp-2"}}}}]}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1","attributes":{}}}`))

	t.Setenv("HOME", t.TempDir())
	stdout, stderr, err := runCommand(t, []string{
		"iap", "pricing", "schedules", "create",
		"--iap-id", "9000000003",
		"--base-territory", "USA",
		"--tier", "2",
		"--start-date", "2026-03-01",
		"--refresh",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"sched-1"`) {
		t.Fatalf("expected schedule output, got %q", stdout)
	}
}

func TestIAPPriceSchedulesCreateUsesCanonicalErrorPrefix(t *testing.T) {
	setupAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Install()
	registerIAPPriceSchedule(reg, http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
	reg.Register(asctest.POST("/v1/inAppPurchasePriceSchedules").JSONBody(`{"data":{"type":"inAppPurchasePriceSchedules","relationships":{"inAppPurchase":{"data":{"type":"inAppPurchases","id":"9000000003"}},"baseTerritory":{"data":{"type":"territories","id":"USA"}},"manualPrices":{"data":[{"type":"inAppPurchasePrices","id":"${local-manual-price-1}"}]}}},"included":[{"type":"inAppPurchasePrices","id":"${local-manual-price-1}","attributes":{},"relationships":{"inAppPurchaseV2":{"data":{"type":"inAppPurchases","id":"9000000003"}},"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"PP1"}}}}]}`),
		asctest.JSON(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_ERROR","title":"boom"}]}`))

	_, _, err := runCommand(t, []string{
		"iap", "pricing", "schedules", "create",
		"--iap-id", "9000000003",
		"--base-territory", "USA",
		"--prices", "PP1",
	})
	if err == nil {
		t.Fatal("expected create error")
	}
	if !strings.Contains(err.Error(), "iap pricing schedules create: failed to create:") {
		t.Fatalf("expected canonical error prefix, got %q", err.Error())
	}
	if strings.Contains(err.Error(), "iap price-schedules create:") {
		t.Fatalf("expected legacy error prefix to be removed, got %q", err.Error())
	}
}

// A lost reply to the one write must not read as a refusal: the schedule may
// already hold the new prices.
func TestPriceScheduleCreateReportsALostReplyAsUnknown(t *testing.T) {
	for _, args := range [][]string{
		{"iap", "pricing", "schedules", "create", "--iap-id", "9000000003", "--base-territory", "USA", "--prices", "PP1"},
		{"pricing", "schedule", "create", "--app", "app-1", "--base-territory", "USA", "--price-point", "PP1"},
	} {
		t.Run(args[0], func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_MAX_RETRIES", "0")
			writes := 0
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet && (req.URL.Path == "/v1/apps/app-1/appPriceSchedule" || req.URL.Path == "/v2/inAppPurchases/9000000003/iapPriceSchedule") {
					return nil, context.DeadlineExceeded
				}
				if req.Method != http.MethodPost || !strings.HasSuffix(req.URL.Path, "riceSchedules") {
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
				}
				writes++
				return nil, context.DeadlineExceeded
			}))

			_, _, err := runCommand(t, args)
			if _, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](err); !unknown || writes != 1 {
				t.Fatalf("error = %v after %d writes, want an unknown outcome after one", err, writes)
			}
			if strings.Contains(err.Error(), "failed to create") || !strings.Contains(err.Error(), "read the current prices before retrying") {
				t.Fatalf("error = %q, want advice to read the current prices and no claim of failure", err)
			}
		})
	}
}

func TestIAPPriceSchedulesCreateKeepsPricesConflictUnexplained(t *testing.T) {
	setupAuth(t)

	body := readPricingScheduleConflictFixture(t, "start_date_past.json")
	reg := asctest.NewRegistry(t)
	reg.Install()
	registerIAPPriceSchedule(reg, http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
	reg.Register(asctest.POST("/v1/inAppPurchasePriceSchedules"), asctest.JSON(http.StatusConflict, body))

	_, _, err := runCommand(t, []string{
		"iap", "pricing", "schedules", "create",
		"--iap-id", "9000000003",
		"--base-territory", "USA",
		"--prices", "PP1:2026-09-25",
	})
	if err == nil {
		t.Fatal("expected conflict error")
	}
	want := "iap pricing schedules create: failed to create: " + asc.ParseErrorWithStatus([]byte(body), http.StatusConflict).Error()
	if err.Error() != want {
		t.Fatalf("error = %q, want unchanged %q", err.Error(), want)
	}
	if diagnostic, ok := shared.DiagnosticFromError(err); ok {
		t.Fatalf("expected no --start-date diagnostic for --prices, got %+v", diagnostic)
	}
}

func TestIAPPriceSchedulesCreateRefreshesContextAfterTierResolution(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_TIMEOUT", "80ms")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	var createDeadlineRemaining time.Duration
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/inAppPurchases/9000000003/pricePoints"):
			time.Sleep(60 * time.Millisecond)
			body := `{
				"data":[
					{"type":"inAppPurchasePricePoints","id":"iap-pp-1","attributes":{"customerPrice":"0.99","proceeds":"0.70"}},
					{"type":"inAppPurchasePricePoints","id":"iap-pp-2","attributes":{"customerPrice":"1.99","proceeds":"1.40"}}
				],
				"links":{"next":""}
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/iapPriceSchedule"):
			return asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)(req)
		case req.Method == http.MethodPost && strings.Contains(req.URL.Path, "/inAppPurchasePriceSchedules"):
			deadline, ok := req.Context().Deadline()
			if !ok {
				t.Fatal("expected create request to carry a timeout deadline")
			}
			createDeadlineRemaining = time.Until(deadline)
			if createDeadlineRemaining != 80*time.Millisecond {
				t.Fatalf("expected fresh create context after tier resolution, got %v remaining, want 80ms", createDeadlineRemaining)
			}

			resp := `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1","attributes":{}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(resp)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
			return nil, nil
		}
	})

	t.Setenv("HOME", t.TempDir())
	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"iap", "pricing", "schedules", "create",
			"--iap-id", "9000000003",
			"--base-territory", "USA",
			"--tier", "2",
			"--start-date", "2026-03-01",
			"--refresh",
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
	if createDeadlineRemaining == 0 {
		t.Fatal("expected create request to run")
	}
	if !strings.Contains(stdout, `"id":"sched-1"`) {
		t.Fatalf("expected schedule output, got %q", stdout)
	}
}

func registerIAPPriceSchedule(reg *asctest.Registry, status int, body string) {
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000003/iapPriceSchedule", "fields[inAppPurchasePrices]=startDate,endDate,territory", "include=manualPrices", "limit[manualPrices]=50"),
		asctest.JSON(status, body))
}

func TestIAPPriceSchedulesCreateNamesThePricesItLeavesOut(t *testing.T) {
	price := func(territory, startDate, endDate string) string {
		return fmt.Sprintf(`{"type":"inAppPurchasePrices","id":"price-%s%s","attributes":{"startDate":%s,"endDate":%s,"manual":true},"relationships":{"territory":{"data":{"type":"territories","id":"%s"}}}}`, territory, strings.Trim(startDate, `"`), startDate, endDate, territory)
	}
	const later = `"2099-03-01"`
	for _, test := range []struct {
		name, included, want string
	}{
		{"scheduled and manual", price("USA", "null", later) + "," + price("USA", later, "null") + "," + price("DEU", "null", "null") + "," + price("FRA", "null", `"2020-01-01"`), "leaves out 1 scheduled price (USA from 2099-03-01) and 1 manual price (DEU) that the old one had"},
		{"only the replaced base price", price("USA", "null", "null"), ""},
		{"more prices than were read", price("USA", "null", "null"), "may leave out some of the 60 manual prices (only 1 compared)"},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			reg := asctest.NewRegistry(t)
			reg.Install()
			relationships := ""
			if strings.HasPrefix(test.name, "more") {
				relationships = `,"relationships":{"manualPrices":{"meta":{"paging":{"total":60,"limit":50}}}}`
			}
			registerIAPPriceSchedule(reg, http.StatusOK, `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1"`+relationships+`},"included":[`+test.included+`],"links":{}}`)
			reg.Register(asctest.POST("/v1/inAppPurchasePriceSchedules"), asctest.JSON(http.StatusCreated, `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1"}}`))

			_, stderr, err := runCommand(t, []string{"iap", "pricing", "schedules", "create", "--iap-id", "9000000003", "--base-territory", "USA", "--prices", "PP1"})
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if (test.want == "" && stderr != "") || !strings.Contains(stderr, test.want) {
				t.Fatalf("stderr = %q, want %q", stderr, test.want)
			}
		})
	}
}
