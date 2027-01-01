package cmdtest

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestIAPPricesValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "missing app and iap-id",
			args:    []string{"iap", "pricing", "summary"},
			wantErr: "Error: --app or --iap-id is required",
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

func TestIAPPricesByIDSuccess(t *testing.T) {
	setupAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"inAppPurchases","id":"9000000001","attributes":{"name":"Lifetime Unlock","productId":"com.example.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/iapPriceSchedule", "fields[inAppPurchasePriceSchedules]=baseTerritory,manualPrices,automaticPrices", "fields[inAppPurchasePrices]=startDate,endDate,manual,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=baseTerritory,manualPrices,automaticPrices", "limit[automaticPrices]=50", "limit[manualPrices]=50"),
		asctest.JSON(http.StatusOK, `{
			"data":{
				"type":"inAppPurchasePriceSchedules",
				"id":"schedule-1",
				"relationships":{
					"baseTerritory":{"data":{"type":"territories","id":"USA"}}
				}
			},
			"included":[
				{
					"type":"inAppPurchasePrices",
					"id":"iap-price-1",
					"attributes":{"startDate":"2024-01-01","manual":true},
					"relationships":{
						"territory":{"data":{"type":"territories","id":"USA"}},
						"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-1"}}
					}
				},
				{
					"type":"inAppPurchasePrices",
					"id":"iap-price-2",
					"attributes":{"startDate":"2030-01-01","manual":true},
					"relationships":{
						"territory":{"data":{"type":"territories","id":"USA"}},
						"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-2"}}
					}
				},
				{
					"type":"territories",
					"id":"USA",
					"attributes":{"currency":"USD"}
				}
			]
		}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/pricePoints", "fields[inAppPurchasePricePoints]=customerPrice,proceeds,territory", "fields[territories]=currency", "filter[territory]=USA", "include=territory", "limit=8000"),
		asctest.JSON(http.StatusOK, `{
			"data":[
				{"type":"inAppPurchasePricePoints","id":"pp-1","attributes":{"customerPrice":"9.99","proceeds":"8.49"}},
				{"type":"inAppPurchasePricePoints","id":"pp-2","attributes":{"customerPrice":"12.99","proceeds":"11.04"}}
			],
			"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],
			"links":{"next":""}
		}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"iap", "pricing", "summary", "--iap-id", "9000000001"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"9000000001"`) {
		t.Fatalf("expected iap id in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"currentPrice":{"amount":"9.99","currency":"USD"}`) {
		t.Fatalf("expected current price in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"scheduledChanges":[{"territory":"USA","fromPricePoint":"pp-1","toPricePoint":"pp-2","effectiveDate":"2030-01-01","fromPrice":{"amount":"9.99","currency":"USD"},"toPrice":{"amount":"12.99","currency":"USD"}}]`) {
		t.Fatalf("expected scheduled change in output, got %q", stdout)
	}
}

func TestIAPPricesByIDNormalizesTerritory(t *testing.T) {
	setupAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"inAppPurchases","id":"9000000001","attributes":{"name":"Lifetime Unlock","productId":"com.example.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/iapPriceSchedule", "fields[inAppPurchasePriceSchedules]=baseTerritory,manualPrices,automaticPrices", "fields[inAppPurchasePrices]=startDate,endDate,manual,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=baseTerritory,manualPrices,automaticPrices", "limit[automaticPrices]=50", "limit[manualPrices]=50"),
		asctest.JSON(http.StatusOK, `{
			"data":{"type":"inAppPurchasePriceSchedules","id":"schedule-1","relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}},
			"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}]
		}`))
	reg.Register(asctest.GET("/v1/inAppPurchasePriceSchedules/schedule-1/manualPrices", "fields[inAppPurchasePricePoints]=customerPrice,proceeds,territory", "fields[inAppPurchasePrices]=manual,startDate,endDate,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=inAppPurchasePricePoint,territory", "limit=200"),
		asctest.JSON(http.StatusOK, `{
			"data":[
				{
					"type":"inAppPurchasePrices",
					"id":"iap-price-1",
					"attributes":{"startDate":"2024-01-01","manual":true},
					"relationships":{
						"territory":{"data":{"type":"territories","id":"USA"}},
						"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-1"}}
					}
				}
			],
			"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],
			"links":{"next":""}
		}`))
	reg.Register(asctest.GET("/v1/inAppPurchasePriceSchedules/schedule-1/automaticPrices", "fields[inAppPurchasePricePoints]=customerPrice,proceeds,territory", "fields[inAppPurchasePrices]=manual,startDate,endDate,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=inAppPurchasePricePoint,territory", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":""}}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/pricePoints", "fields[inAppPurchasePricePoints]=customerPrice,proceeds,territory", "fields[territories]=currency", "filter[territory]=USA", "include=territory", "limit=8000"),
		asctest.JSON(http.StatusOK, `{
			"data":[{"type":"inAppPurchasePricePoints","id":"pp-1","attributes":{"customerPrice":"9.99","proceeds":"8.49"}}],
			"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],
			"links":{"next":""}
		}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	if err := root.Parse([]string{"iap", "pricing", "summary", "--iap-id", "9000000001", "--territory", "US"}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if err := root.Run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
}

func TestIAPPricesTableOutput(t *testing.T) {
	setupAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"inAppPurchases","id":"9000000001","attributes":{"name":"Lifetime Unlock","productId":"com.example.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/iapPriceSchedule", "fields[inAppPurchasePriceSchedules]=baseTerritory,manualPrices,automaticPrices", "fields[inAppPurchasePrices]=startDate,endDate,manual,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=baseTerritory,manualPrices,automaticPrices", "limit[automaticPrices]=50", "limit[manualPrices]=50"),
		asctest.JSON(http.StatusOK, `{
			"data":{
				"type":"inAppPurchasePriceSchedules",
				"id":"schedule-1",
				"relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}
			},
			"included":[
				{
					"type":"inAppPurchasePrices",
					"id":"iap-price-1",
					"attributes":{"startDate":"2024-01-01","manual":true},
					"relationships":{
						"territory":{"data":{"type":"territories","id":"USA"}},
						"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-1"}}
					}
				},
				{
					"type":"territories",
					"id":"USA",
					"attributes":{"currency":"USD"}
				}
			]
		}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/pricePoints", "fields[inAppPurchasePricePoints]=customerPrice,proceeds,territory", "fields[territories]=currency", "filter[territory]=USA", "include=territory", "limit=8000"),
		asctest.JSON(http.StatusOK, `{
			"data":[{"type":"inAppPurchasePricePoints","id":"pp-1","attributes":{"customerPrice":"9.99","proceeds":"8.49"}}],
			"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],
			"links":{"next":""}
		}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"iap", "pricing", "summary", "--iap-id", "9000000001", "--output", "table"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, "Current Price") {
		t.Fatalf("expected table headers in output, got %q", stdout)
	}
	if !strings.Contains(stdout, "9.99 USD") {
		t.Fatalf("expected formatted current price in output, got %q", stdout)
	}
}

func TestIAPPricesAppSummaryReportsIAPWithoutPriceSchedule(t *testing.T) {
	setupAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/app-1/inAppPurchasesV2", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[
			{"type":"inAppPurchases","id":"9000000001","attributes":{"name":"Lifetime Unlock","productId":"com.example.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}},
			{"type":"inAppPurchases","id":"9000000002","attributes":{"name":"Draft Pack","productId":"com.example.draft","inAppPurchaseType":"CONSUMABLE"}}
		],"links":{"self":"https://api.appstoreconnect.apple.com/v1/apps/app-1/inAppPurchasesV2"}}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/iapPriceSchedule", "fields[inAppPurchasePriceSchedules]=baseTerritory,manualPrices,automaticPrices", "fields[inAppPurchasePrices]=startDate,endDate,manual,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=baseTerritory,manualPrices,automaticPrices", "limit[automaticPrices]=50", "limit[manualPrices]=50"),
		asctest.JSON(http.StatusOK, `{
			"data":{
				"type":"inAppPurchasePriceSchedules",
				"id":"schedule-1",
				"relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}
			},
			"included":[
				{
					"type":"inAppPurchasePrices",
					"id":"iap-price-1",
					"attributes":{"startDate":"2024-01-01","manual":true},
					"relationships":{
						"territory":{"data":{"type":"territories","id":"USA"}},
						"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-1"}}
					}
				},
				{"type":"territories","id":"USA","attributes":{"currency":"USD"}}
			]
		}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/pricePoints", "fields[inAppPurchasePricePoints]=customerPrice,proceeds,territory", "fields[territories]=currency", "filter[territory]=USA", "include=territory", "limit=8000"),
		asctest.JSON(http.StatusOK, `{
			"data":[{"type":"inAppPurchasePricePoints","id":"pp-1","attributes":{"customerPrice":"9.99","proceeds":"8.49"}}],
			"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],
			"links":{"next":""}
		}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000002/iapPriceSchedule", "fields[inAppPurchasePriceSchedules]=baseTerritory,manualPrices,automaticPrices", "fields[inAppPurchasePrices]=startDate,endDate,manual,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=baseTerritory,manualPrices,automaticPrices", "limit[automaticPrices]=50", "limit[manualPrices]=50"),
		asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'inAppPurchasePriceSchedules' with id '9000000002'"}]}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"iap", "pricing", "summary", "--app", "app-1"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"currentPrice":{"amount":"9.99","currency":"USD"}`) {
		t.Fatalf("expected the priced IAP's current price in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `{"id":"9000000002","name":"Draft Pack","productId":"com.example.draft","type":"CONSUMABLE"}`) {
		t.Fatalf("expected the unpriced IAP without a price in output, got %q", stdout)
	}
}

func TestIAPPricesFetchesAllScheduleEntriesWhenIncludedHitsLimit(t *testing.T) {
	setupAuth(t)

	scheduleBody := buildIAPPriceScheduleWithAutomaticIncludedCount(50)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"inAppPurchases","id":"9000000001","attributes":{"name":"Lifetime Unlock","productId":"com.example.lifetime","inAppPurchaseType":"NON_CONSUMABLE"}}}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/iapPriceSchedule", "fields[inAppPurchasePriceSchedules]=baseTerritory,manualPrices,automaticPrices", "fields[inAppPurchasePrices]=startDate,endDate,manual,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=baseTerritory,manualPrices,automaticPrices", "limit[automaticPrices]=50", "limit[manualPrices]=50"),
		asctest.JSON(http.StatusOK, scheduleBody))

	// Encoded IDs name the territory and the price tier, and the same tier
	// exists in every territory.
	pointID := func(territory, tier string) string {
		return base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, `{"s":"9000000001","t":%q,"p":%q}`, territory, tier))
	}
	price := func(territory, tier, attributes string) string {
		id := base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, `{"s":"9000000001","t":%q,"p":%q,"sd":0,"ed":0}`, territory, tier))
		return fmt.Sprintf(`{"type":"inAppPurchasePrices","id":%q,"attributes":%s,"relationships":{"territory":{"data":{"type":"territories","id":%q}},"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":%q}}}}`, id, attributes, territory, pointID(territory, tier))
	}
	point := func(territory, tier, customerPrice, proceeds string) string {
		return fmt.Sprintf(`{"type":"inAppPurchasePricePoints","id":%q,"attributes":{"customerPrice":%q,"proceeds":%q},"relationships":{"territory":{"data":{"type":"territories","id":%q}}}}`, pointID(territory, tier), customerPrice, proceeds, territory)
	}
	const usa = `{"type":"territories","id":"USA","attributes":{"currency":"USD"}}`
	reg.Register(asctest.GET("/v1/inAppPurchasePriceSchedules/schedule-1/manualPrices", "fields[inAppPurchasePricePoints]=customerPrice,proceeds,territory", "fields[inAppPurchasePrices]=manual,startDate,endDate,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=inAppPurchasePricePoint,territory", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[`+price("USA", "10010", `{"startDate":"2023-01-01","endDate":"2024-01-01","manual":true}`)+`],"included":[`+point("USA", "10010", "0.99", "0.84")+`,`+usa+`],"links":{"next":"https://api.appstoreconnect.apple.com/v1/inAppPurchasePriceSchedules/schedule-1/manualPrices?cursor=page-2"}}`))
	// The next link holds only the cursor; the request must ask for the price points again.
	reg.Register(asctest.GET("/v1/inAppPurchasePriceSchedules/schedule-1/manualPrices", "cursor=page-2", "fields[inAppPurchasePricePoints]=customerPrice,proceeds,territory", "fields[inAppPurchasePrices]=manual,startDate,endDate,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=inAppPurchasePricePoint,territory", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[`+price("USA", "10054", `{"startDate":"2024-01-01","manual":true}`)+`],"included":[`+point("USA", "10054", "9.99", "8.49")+`,`+usa+`],"links":{}}`))
	reg.Register(asctest.GET("/v1/inAppPurchasePriceSchedules/schedule-1/automaticPrices", "fields[inAppPurchasePricePoints]=customerPrice,proceeds,territory", "fields[inAppPurchasePrices]=manual,startDate,endDate,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=inAppPurchasePricePoint,territory", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[`+price("MUS", "10054", `{"startDate":"2024-01-01","endDate":"2099-01-01"}`)+`,`+price("MUS", "10060", `{"startDate":"2099-01-01"}`)+`],"included":[`+point("MUS", "10054", "10.99", "8.21")+`,`+point("MUS", "10060", "11.99", "8.96")+`,{"type":"territories","id":"MUS","attributes":{"currency":"USD"}}],"links":{}}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"iap", "pricing", "summary", "--iap-id", "9000000001"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	manualSubresourceCalls, automaticSubresourceCalls := 0, 0
	for _, req := range reg.Requests() {
		switch req.URL.Path {
		case "/v1/inAppPurchasePriceSchedules/schedule-1/manualPrices":
			manualSubresourceCalls++
		case "/v1/inAppPurchasePriceSchedules/schedule-1/automaticPrices":
			automaticSubresourceCalls++
		}
	}
	if manualSubresourceCalls == 0 {
		t.Fatalf("expected manualPrices subresource to be requested when included hits limit")
	}
	if automaticSubresourceCalls == 0 {
		t.Fatalf("expected automaticPrices subresource to be requested when included hits limit")
	}
	if !strings.Contains(stdout, `"currentPrice":{"amount":"9.99","currency":"USD"},"estimatedProceeds":{"amount":"8.49","currency":"USD"}`) {
		t.Fatalf("expected the current price from the schedule reads, got %q", stdout)
	}
	if !strings.Contains(stdout, `"scheduledChanges":[{"territory":"MUS","fromPricePoint":"10054","toPricePoint":"10060","effectiveDate":"2099-01-01"}]`) {
		t.Fatalf("expected MUS scheduled change in output, got %q", stdout)
	}
}

func TestIAPPricesCompletesPartialPricePointFromCatalog(t *testing.T) {
	const usd = `,{"type":"territories","id":"USA","attributes":{"currency":"USD"}}`
	const catalogPoint = `{"type":"inAppPurchasePricePoints","id":"pp-1","attributes":{"customerPrice":"9.99","proceeds":"8.49"}}`
	const complete = `"currentPrice":{"amount":"9.99","currency":"USD"},"estimatedProceeds":{"amount":"8.49","currency":"USD"}`
	for _, test := range []struct{ name, attributes, currency, catalog, want, wantStderr string }{
		{"customer price only", `{"customerPrice":"9.99"}`, "", catalogPoint, complete, ""},
		{"proceeds only", `{"proceeds":"8.49"}`, "", catalogPoint, complete, ""},
		{"no currency", `{"customerPrice":"9.99","proceeds":"8.49"}`, "", catalogPoint, complete, ""},
		{"customer price nowhere", `{"proceeds":"8.49"}`, usd, "", `"baseTerritory":"USA"}`, "Warning: in-app purchase 9000000001: current price in USA could not be read: price point pp-1 has no customer price\n"},
		{"proceeds nowhere", `{"customerPrice":"9.99"}`, usd, "", `"currentPrice":{"amount":"9.99","currency":"USD"}}`, "Warning: in-app purchase 9000000001: estimated proceeds in USA could not be read: price point pp-1 has no proceeds\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			asctest.SwapDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/v2/inAppPurchases/9000000001":
					return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"inAppPurchases","id":"9000000001","attributes":{"name":"Tip","productId":"com.example.tip","inAppPurchaseType":"CONSUMABLE"}}}`), nil
				case "/v2/inAppPurchases/9000000001/iapPriceSchedule":
					return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"inAppPurchasePriceSchedules","id":"schedule-1","relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}}}`), nil
				case "/v1/inAppPurchasePriceSchedules/schedule-1/manualPrices":
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"inAppPurchasePrices","id":"price-1","attributes":{"manual":true},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-1"}}}}],"included":[{"type":"inAppPurchasePricePoints","id":"pp-1","attributes":`+test.attributes+`,"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}`+test.currency+`],"links":{}}`), nil
				case "/v1/inAppPurchasePriceSchedules/schedule-1/automaticPrices":
					return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
				case "/v2/inAppPurchases/9000000001/pricePoints":
					return jsonHTTPResponse(http.StatusOK, `{"data":[`+test.catalog+`],"included":[`+strings.TrimPrefix(usd, ",")+`],"links":{}}`), nil
				}
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
				return nil, nil
			}))

			stdout, stderr, err := runRootCommand(t, []string{"iap", "pricing", "summary", "--iap-id", "9000000001", "--output", "json"})
			if err != nil || stderr != test.wantStderr {
				t.Fatalf("error = %v, stderr = %q, want %q", err, stderr, test.wantStderr)
			}
			if !strings.Contains(stdout, test.want) {
				t.Fatalf("stdout = %q, want %s", stdout, test.want)
			}
		})
	}
}

func TestIAPPricesResolvesLegacyManualPricePointValues(t *testing.T) {
	setupAuth(t)

	const legacyPriceResourceID = "eyJzIjoiMTU1OTI5NDEzOSIsInQiOiJVU0EiLCJwIjoiMyIsInNkIjowLjAsImVkIjowLjB9"
	const legacyPricePointResourceID = "eyJzIjoiMTU1OTI5NDEzOSIsInQiOiJVU0EiLCJwIjoiMyJ9"
	const canonicalUSAResourceID = "eyJzIjoiMTU1OTI5NDEzOSIsInQiOiJVU0EiLCJwIjoiMTAwMzYifQ"

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000002"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"inAppPurchases","id":"9000000002","attributes":{"name":"Legacy Tip","productId":"com.example.legacy.tip","inAppPurchaseType":"CONSUMABLE"}}}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000002/iapPriceSchedule", "fields[inAppPurchasePriceSchedules]=baseTerritory,manualPrices,automaticPrices", "fields[inAppPurchasePrices]=startDate,endDate,manual,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=baseTerritory,manualPrices,automaticPrices", "limit[automaticPrices]=50", "limit[manualPrices]=50"),
		asctest.JSON(http.StatusOK, `{
			"data":{
				"type":"inAppPurchasePriceSchedules",
				"id":"schedule-legacy",
				"relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}
			},
			"included":[
				{
					"type":"inAppPurchasePrices",
					"id":"`+legacyPriceResourceID+`",
					"attributes":{"manual":true}
				},
				{
					"type":"territories",
					"id":"USA",
					"attributes":{"currency":"USD"}
				}
			]
		}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000002/pricePoints", "fields[inAppPurchasePricePoints]=customerPrice,proceeds,territory", "fields[territories]=currency", "filter[territory]=USA", "include=territory", "limit=8000"),
		asctest.JSON(http.StatusOK, `{
			"data":[
				{
					"type":"inAppPurchasePricePoints",
					"id":"`+canonicalUSAResourceID+`",
					"attributes":{"customerPrice":"2.99","proceeds":"2.54"}
				}
			],
			"included":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],
			"links":{"next":""}
		}`))
	reg.Register(asctest.GET("/v1/inAppPurchasePriceSchedules/schedule-legacy/manualPrices", "fields[inAppPurchasePricePoints]=customerPrice,proceeds,territory", "fields[inAppPurchasePrices]=manual,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=inAppPurchasePricePoint,territory", "limit=200"),
		asctest.JSON(http.StatusOK, `{
			"data":[
				{
					"type":"inAppPurchasePrices",
					"id":"`+legacyPriceResourceID+`",
					"attributes":{"manual":true},
					"relationships":{
						"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"`+legacyPricePointResourceID+`"}},
						"territory":{"data":{"type":"territories","id":"USA"}}
					}
				}
			],
			"included":[
				{
					"type":"inAppPurchasePricePoints",
					"id":"`+legacyPricePointResourceID+`",
					"attributes":{"customerPrice":"2.99","proceeds":"2.54"}
				},
				{
					"type":"territories",
					"id":"USA",
					"attributes":{"currency":"USD"}
				}
			],
			"links":{"next":""}
		}`))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{"iap", "pricing", "summary", "--iap-id", "9000000002"}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	manualFallbackCalls := 0
	for _, req := range reg.Requests() {
		if req.URL.Path == "/v1/inAppPurchasePriceSchedules/schedule-legacy/manualPrices" {
			manualFallbackCalls++
		}
	}
	if manualFallbackCalls == 0 {
		t.Fatalf("expected manual schedule fallback endpoint to be called")
	}
	if !strings.Contains(stdout, `"currentPrice":{"amount":"2.99","currency":"USD"}`) {
		t.Fatalf("expected current price from manual fallback, got %q", stdout)
	}
	if !strings.Contains(stdout, `"estimatedProceeds":{"amount":"2.54","currency":"USD"}`) {
		t.Fatalf("expected proceeds from manual fallback, got %q", stdout)
	}
}

// An in-app purchase whose current price cannot be read must not look like one
// without a price.
func TestIAPPricesWarnsWhenCurrentPriceCannotBeRead(t *testing.T) {
	setupAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"inAppPurchases","id":"9000000001","attributes":{"name":"Tip","productId":"com.example.tip","inAppPurchaseType":"CONSUMABLE"}}}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/iapPriceSchedule", "fields[inAppPurchasePriceSchedules]=baseTerritory,manualPrices,automaticPrices", "fields[inAppPurchasePrices]=startDate,endDate,manual,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=baseTerritory,manualPrices,automaticPrices", "limit[automaticPrices]=50", "limit[manualPrices]=50"),
		asctest.JSON(http.StatusOK, `{
			"data":{"type":"inAppPurchasePriceSchedules","id":"schedule-1","relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}},
			"included":[
				{"type":"inAppPurchasePrices","id":"iap-price-1","attributes":{"startDate":"2024-01-01","manual":true},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-legacy"}}}},
				{"type":"territories","id":"USA","attributes":{"currency":"USD"}}
			]
		}`))
	reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/pricePoints", "fields[inAppPurchasePricePoints]=customerPrice,proceeds,territory", "fields[territories]=currency", "filter[territory]=USA", "include=territory", "limit=8000"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"inAppPurchasePricePoints","id":"pp-1","attributes":{"customerPrice":"9.99","proceeds":"8.49"}}],"links":{}}`))
	reg.Register(asctest.GET("/v1/inAppPurchasePriceSchedules/schedule-1/manualPrices", "fields[inAppPurchasePricePoints]=customerPrice,proceeds,territory", "fields[inAppPurchasePrices]=manual,inAppPurchasePricePoint,territory", "fields[territories]=currency", "include=inAppPurchasePricePoint,territory", "limit=200"),
		asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden","detail":"schedule read refused"}]}`))

	stdout, stderr, err := runRootCommand(t, []string{"iap", "pricing", "summary", "--iap-id", "9000000001", "--output", "json"})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if !strings.Contains(stdout, `"id":"9000000001"`) || strings.Contains(stdout, "currentPrice") {
		t.Fatalf("stdout = %q, want the in-app purchase without a price", stdout)
	}
	for _, want := range []string{"Warning:", "9000000001", "USA", "schedule read refused"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, missing %q", stderr, want)
		}
	}
}

func TestIAPPricesWarnsAboutUnreadableSchedulePrices(t *testing.T) {
	price := func(id, startDate, relationships string) string {
		return fmt.Sprintf(`{"type":"inAppPurchasePrices","id":%q,"attributes":{"startDate":%q,"manual":true},"relationships":{%s}}`, id, startDate, relationships)
	}
	const usa = `"territory":{"data":{"type":"territories","id":"USA"}}`
	point := func(id string) string {
		return usa + `,"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"` + id + `"}}`
	}
	readable := price("iap-price-1", "2024-01-01", point("pp-1"))
	for _, test := range []struct {
		name        string
		prices      []string
		args        []string
		want        string
		wantWarning bool
	}{
		{
			name:        "price without a territory",
			prices:      []string{readable, price("opaque-price", "2025-01-01", "")},
			want:        `"currentPrice":{"amount":"9.99","currency":"USA"},"estimatedProceeds":{"amount":"8.49","currency":"USA"}`,
			wantWarning: true,
		},
		{
			name:        "price that replaced the readable one",
			prices:      []string{readable, price("opaque-price", "2025-01-01", usa), price("iap-price-2", "2099-01-01", point("pp-2"))},
			want:        `"scheduledChanges":[{"territory":"USA","toPricePoint":"pp-2","effectiveDate":"2099-01-01"}]`,
			wantWarning: true,
		},
		{
			name:        "scheduled price",
			prices:      []string{readable, price("opaque-price", "2099-01-01", usa)},
			want:        `"currentPrice":{"amount":"9.99","currency":"USA"},"estimatedProceeds":{"amount":"8.49","currency":"USA"}`,
			wantWarning: true,
		},
		{
			name:        "scheduled price without a territory",
			prices:      []string{readable, price("opaque-price", "2099-01-01", `"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-9"}}`)},
			want:        `"currentPrice":{"amount":"9.99","currency":"USA"},"estimatedProceeds":{"amount":"8.49","currency":"USA"}`,
			wantWarning: true,
		},
		{
			name:   "price of a territory that was not requested",
			prices: []string{readable, price("opaque-price", "2025-01-01", `"territory":{"data":{"type":"territories","id":"FRA"}}`)},
			args:   []string{"--territory", "USA"},
			want:   `"currentPrice":{"amount":"9.99","currency":"USA"},"estimatedProceeds":{"amount":"8.49","currency":"USA"}`,
		},
		{
			name:        "price without a territory when one was requested",
			prices:      []string{readable, price("opaque-price", "2025-01-01", "")},
			args:        []string{"--territory", "USA"},
			want:        `"currentPrice":{"amount":"9.99","currency":"USA"},"estimatedProceeds":{"amount":"8.49","currency":"USA"}`,
			wantWarning: true,
		},
		{
			name:   "price that the readable one replaced",
			prices: []string{readable, price("opaque-price", "2023-01-01", usa)},
			want:   `"currentPrice":{"amount":"9.99","currency":"USA"},"estimatedProceeds":{"amount":"8.49","currency":"USA"}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			prices := strings.Join(test.prices, ",")
			asctest.SwapDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/v2/inAppPurchases/9000000001":
					return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"inAppPurchases","id":"9000000001","attributes":{"name":"Tip","productId":"com.example.tip","inAppPurchaseType":"CONSUMABLE"}}}`), nil
				case "/v2/inAppPurchases/9000000001/iapPriceSchedule":
					return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"inAppPurchasePriceSchedules","id":"schedule-1","relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}},"included":[`+prices+`]}`), nil
				case "/v1/inAppPurchasePriceSchedules/schedule-1/manualPrices":
					return jsonHTTPResponse(http.StatusOK, `{"data":[`+prices+`],"links":{}}`), nil
				case "/v1/inAppPurchasePriceSchedules/schedule-1/automaticPrices":
					return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
				case "/v2/inAppPurchases/9000000001/pricePoints":
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"inAppPurchasePricePoints","id":"pp-1","attributes":{"customerPrice":"9.99","proceeds":"8.49"}}],"links":{}}`), nil
				}
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
				return nil, nil
			}))

			stdout, stderr, err := runRootCommand(t, append([]string{"iap", "pricing", "summary", "--iap-id", "9000000001", "--output", "json"}, test.args...))
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			want := `{"iaps":[{"id":"9000000001","name":"Tip","productId":"com.example.tip","type":"CONSUMABLE","baseTerritory":"USA",` + test.want + `}]}`
			if strings.TrimSpace(stdout) != want {
				t.Fatalf("stdout = %q, want %q", stdout, want)
			}
			wantStderr := ""
			if test.wantWarning {
				wantStderr = `Warning: in-app purchase 9000000001: could not read price "opaque-price"; its current price and scheduled changes may be incomplete`
			}
			if strings.TrimSpace(stderr) != wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, wantStderr)
			}
		})
	}
}

func buildIAPPriceScheduleWithAutomaticIncludedCount(automaticCount int) string {
	included := make([]string, 0, automaticCount+2)
	for i := range automaticCount {
		included = append(included, fmt.Sprintf(`{
			"type":"inAppPurchasePrices",
			"id":"auto-%d",
			"attributes":{"startDate":"2024-01-01"},
			"relationships":{
				"territory":{"data":{"type":"territories","id":"USA"}},
				"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-auto-%d"}}
			}
		}`, i, i))
	}

	included = append(included, `{
		"type":"inAppPurchasePrices",
		"id":"manual-current",
		"attributes":{"startDate":"2024-01-01","manual":true},
		"relationships":{
			"territory":{"data":{"type":"territories","id":"USA"}},
			"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"pp-current"}}
		}
	}`)
	included = append(included, `{
		"type":"territories",
		"id":"USA",
		"attributes":{"currency":"USD"}
	}`)

	return fmt.Sprintf(`{
		"data":{
			"type":"inAppPurchasePriceSchedules",
			"id":"schedule-1",
			"relationships":{"baseTerritory":{"data":{"type":"territories","id":"USA"}}}
		},
		"included":[%s]
	}`, strings.Join(included, ","))
}
