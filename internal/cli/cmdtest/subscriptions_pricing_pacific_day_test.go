package cmdtest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// Subscription prices carry only a startDate: each price ends on the date the
// next one starts, the end-equals-next-start shape App Store Connect uses for
// app and in-app purchase schedules.
const subscriptionPacificDayPricesBody = `{
	"data":[
		{"type":"subscriptionPrices","id":"price-old-usa","attributes":{"startDate":"2026-01-01","preserved":false,"planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-old-usa"}}}},
		{"type":"subscriptionPrices","id":"price-new-usa","attributes":{"startDate":"2026-10-01","preserved":false,"planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-new-usa"}}}}
	],
	"included":[
		{"type":"subscriptionPricePoints","id":"pp-old-usa","attributes":{"customerPrice":"0.99","proceeds":"0.84","proceedsYear2":"0.84"}},
		{"type":"subscriptionPricePoints","id":"pp-new-usa","attributes":{"customerPrice":"1.99","proceeds":"1.69","proceedsYear2":"1.69"}},
		{"type":"territories","id":"USA","attributes":{"currency":"USD"}}
	],
	"links":{"next":""}
}`

func TestSubscriptionsPricingPricesListResolvedUsesUSPacificDay(t *testing.T) {
	tests := []struct {
		name string
		now  time.Time
		want string
		// wantStderr names the scheduled price that --resolved leaves out.
		wantStderr string
	}{
		// 17:30 PDT on 2026-09-30: the 2026-10-01 price has not started.
		{name: "00:30 UTC is the previous Pacific day", now: time.Date(2026, time.October, 1, 0, 30, 0, 0, time.UTC), want: "0.99", wantStderr: "Note: --resolved shows today's prices; 1 scheduled price(s), the first from 2026-10-01, are left out."},
		// Pacific midnight: the old price ends as the new one starts.
		{name: "Pacific midnight starts the next price", now: time.Date(2026, time.October, 1, 7, 0, 0, 0, time.UTC), want: "1.99"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Cleanup(setRootNow(func() time.Time { return test.now }))
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/8000000001/prices" {
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
				}
				return jsonHTTPResponse(http.StatusOK, subscriptionPacificDayPricesBody), nil
			}))

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse([]string{
					"subscriptions", "pricing", "prices", "list",
					"--subscription-id", "8000000001",
					"--resolved",
					"--output", "json",
				}); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				if err := root.Run(context.Background()); err != nil {
					t.Fatalf("run error: %v", err)
				}
			})
			if !strings.HasPrefix(stderr, test.wantStderr) || (test.wantStderr == "" && stderr != "") {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}

			var result shared.ResolvedPricesResult
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("json.Unmarshal() error = %v, stdout = %q", err, stdout)
			}
			if len(result.Prices) != 1 || result.Prices[0].CustomerPrice != test.want {
				t.Fatalf("expected the USA price %s, got %+v", test.want, result.Prices)
			}
		})
	}
}

func TestSubscriptionsPricingEqualize_ReconcilesAutoScheduledPriceOnItsStartDate(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_MAX_RETRIES", "0")
	// 17:30 PDT on 2026-09-30: the auto-scheduled start date is 2026-10-01.
	t.Cleanup(setRootNow(func() time.Time {
		return time.Date(2026, time.October, 1, 0, 30, 0, 0, time.UTC)
	}))

	basePricePointID := testSubscriptionPricePointID("USA")
	canPricePointID := testSubscriptionPricePointID("CAN")
	canAttempts := 0
	verifyReads := 0

	installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers":
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/territories":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"CAN"}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/pricePoints":
			body := `{"data":[{"type":"subscriptionPricePoints","id":"` + basePricePointID + `","attributes":{"customerPrice":"0.99"}}],"links":{}}`
			return jsonHTTPResponse(http.StatusOK, body), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPricePoints/"+basePricePointID+"/equalizations":
			body := `{"data":[{"type":"subscriptionPricePoints","id":"` + canPricePointID + `","attributes":{"customerPrice":"1.29"},"relationships":{"territory":{"data":{"type":"territories","id":"CAN"}}}}],"links":{}}`
			return jsonHTTPResponse(http.StatusOK, body), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/subscriptionAvailability":
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionAvailabilities/avail-1/availableTerritories":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"CAN"}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/relationships/prices":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-existing"}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001":
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"8000000001","attributes":{"state":"APPROVED"}}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
			verifyReads++
			// The scheduled CAN price landed despite the 429: it starts on
			// 2026-10-01 and ends the old CAN price on that date.
			body := `{
				"data":[
					{"type":"subscriptionPrices","id":"price-can-old","attributes":{"startDate":"2025-01-01","preserved":false},"relationships":{"territory":{"data":{"type":"territories","id":"CAN"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-can-old"}}}},
					{"type":"subscriptionPrices","id":"price-can-new","attributes":{"startDate":"2026-10-01","preserved":false},"relationships":{"territory":{"data":{"type":"territories","id":"CAN"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"` + canPricePointID + `"}}}},
					{"type":"subscriptionPrices","id":"price-usa-new","attributes":{"startDate":"2026-10-01","preserved":false},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"` + basePricePointID + `"}}}}
				],
				"included":[
					{"type":"subscriptionPricePoints","id":"pp-can-old","attributes":{"customerPrice":"0.99","proceeds":"0.70","proceedsYear2":"0.84"}},
					{"type":"subscriptionPricePoints","id":"` + canPricePointID + `","attributes":{"customerPrice":"1.29","proceeds":"0.90","proceedsYear2":"1.05"}},
					{"type":"subscriptionPricePoints","id":"` + basePricePointID + `","attributes":{"customerPrice":"0.99","proceeds":"0.84","proceedsYear2":"0.84"}},
					{"type":"territories","id":"CAN","attributes":{"currency":"CAD"}},
					{"type":"territories","id":"USA","attributes":{"currency":"USD"}}
				],
				"links":{"next":""}
			}`
			return jsonHTTPResponse(http.StatusOK, body), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("ReadAll() error: %v", err)
			}
			if !strings.Contains(string(body), `"startDate":"2026-10-01"`) {
				t.Fatalf("expected the Pacific next day 2026-10-01 as startDate, got %s", string(body))
			}
			switch {
			case strings.Contains(string(body), `"id":"USA"`):
				return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-usa"}}`), nil
			case strings.Contains(string(body), `"id":"CAN"`):
				canAttempts++
				if canAttempts > 1 {
					t.Fatalf("unsafe replay: the scheduled CAN price was already visible during reconciliation")
				}
				return jsonHTTPResponse(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"Too Many Requests","detail":"retry later"}]}`), nil
			default:
				t.Fatalf("unexpected subscription price body: %s", string(body))
				return nil, nil
			}
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	}))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "pricing", "equalize",
			"--subscription-id", "8000000001",
			"--base-price", "0.99",
			"--confirm",
			"--workers", "1",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if canAttempts != 1 || verifyReads != 2 {
		t.Fatalf("expected one CAN attempt, one reconciliation read and one final verification read, got attempts=%d reads=%d", canAttempts, verifyReads)
	}
	var result struct {
		StartDate     string `json:"startDate"`
		AutoScheduled bool   `json:"autoScheduled"`
		Succeeded     int    `json:"succeeded"`
		Failed        int    `json:"failed"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse JSON result: %v", err)
	}
	if result.StartDate != "2026-10-01" || !result.AutoScheduled || result.Succeeded != 2 || result.Failed != 0 {
		t.Fatalf("expected the scheduled CAN price to reconcile, got %+v", result)
	}
}

func TestSubscriptionsPricingEqualize_AutoScheduleMovesToTheEarliestStartDateAppleAccepts(t *testing.T) {
	runEqualizeOnEarliestStartDateAppleAccepts(t, 0, "", 0)
}

// When the base territory already has its price, the too-soon rejection must
// still move the start date instead of being reconciled away, also when it
// answers a retry and the old price could pass for the first attempt's result.
func TestSubscriptionsPricingEqualize_AutoScheduleMovesStartDateWhenBaseAlreadyHasItsPrice(t *testing.T) {
	for _, firstStatus := range []int{http.StatusTooManyRequests, http.StatusInternalServerError} {
		t.Run(http.StatusText(firstStatus), func(t *testing.T) {
			runEqualizeOnEarliestStartDateAppleAccepts(t, firstStatus, "", 1)
		})
	}
	t.Run("already scheduled on the rejected date", func(t *testing.T) {
		runEqualizeOnEarliestStartDateAppleAccepts(t, http.StatusConflict, "2026-11-13", 0)
	})
	t.Run("old price after repeated server errors", func(t *testing.T) {
		runEqualizeOnEarliestStartDateAppleAccepts(t, http.StatusInternalServerError, "", 2)
	})
}

// With a firstStatus, the base territory already has its price and the first
// write is answered with that status.
func runEqualizeOnEarliestStartDateAppleAccepts(t *testing.T, firstStatus int, baseStartDate string, failedPosts int) {
	t.Helper()
	baseAlreadyPriced := firstStatus != 0
	setupAuth(t)
	setPriceReplayRetryOptions(t)
	// 11:01 PST on 2026-11-12: the Pacific next day is 2026-11-13, but App
	// Store Connect only accepts 2026-11-14 (observed 2026-11-12).
	t.Cleanup(setRootNow(func() time.Time {
		return time.Date(2026, time.November, 12, 19, 1, 0, 0, time.UTC)
	}))

	basePricePointID := testSubscriptionPricePointID("USA")
	canPricePointID := testSubscriptionPricePointID("CAN")
	ledger := newSubscriptionPriceLedger()
	if baseAlreadyPriced {
		ledger.set("USA", basePricePointID, baseStartDate)
	}
	var posts []string

	installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers":
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/territories":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"CAN"}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/pricePoints":
			body := `{"data":[{"type":"subscriptionPricePoints","id":"` + basePricePointID + `","attributes":{"customerPrice":"0.99"}}],"links":{}}`
			return jsonHTTPResponse(http.StatusOK, body), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPricePoints/"+basePricePointID+"/equalizations":
			body := `{"data":[{"type":"subscriptionPricePoints","id":"` + canPricePointID + `","attributes":{"customerPrice":"1.29"},"relationships":{"territory":{"data":{"type":"territories","id":"CAN"}}}}],"links":{}}`
			return jsonHTTPResponse(http.StatusOK, body), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/subscriptionAvailability":
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionAvailabilities/avail-1/availableTerritories":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"CAN"}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/relationships/prices":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-existing"}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001":
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"8000000001","attributes":{"state":"READY_FOR_SALE"}}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
			return ledger.response(), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("ReadAll() error: %v", err)
			}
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
				t.Fatalf("parse body: %v", err)
			}
			posts = append(posts, payload.Data.Relationships.Territory.Data.ID+"@"+payload.Data.Attributes.StartDate)
			if len(posts) <= failedPosts {
				return jsonHTTPResponse(firstStatus, fmt.Sprintf(`{"errors":[{"status":"%d","code":"TEST_ERROR","title":%q,"detail":"Try again later."}]}`, firstStatus, http.StatusText(firstStatus))), nil
			}
			if payload.Data.Attributes.StartDate < "2026-11-14" {
				return jsonHTTPResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"Invalid startDate=`+payload.Data.Attributes.StartDate+`, must be on or after 2026-11-14","source":{"pointer":"/data/attributes/startDate"}}]}`), nil
			}
			ledger.record(t, body)
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-created"}}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	}))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "pricing", "equalize",
			"--subscription-id", "8000000001",
			"--base-price", "0.99",
			"--confirm",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); (err != nil) != (failedPosts > 1) {
			t.Fatalf("run error: %v", err)
		}
	})
	if failedPosts > 1 {
		if got := strings.Join(posts, ","); got != "USA@2026-11-13,USA@2026-11-13" {
			t.Fatalf("expected the run to stop after the failed base POSTs, got %s", got)
		}
		return
	}

	wantPosts := "USA@2026-11-13,USA@2026-11-14,CAN@2026-11-14"
	if failedPosts == 1 {
		wantPosts = "USA@2026-11-13," + wantPosts
	}
	if got := strings.Join(posts, ","); got != wantPosts {
		t.Fatalf("expected one rejected base POST, then every territory on Apple's earliest date, got %s", got)
	}
	if !strings.Contains(stderr, "scheduling price changes for 2026-11-14") {
		t.Fatalf("expected stderr to name the adopted start date, got %q", stderr)
	}
	var result struct {
		StartDate     string `json:"startDate"`
		AutoScheduled bool   `json:"autoScheduled"`
		Succeeded     int    `json:"succeeded"`
		Failed        int    `json:"failed"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse JSON result: %v", err)
	}
	if result.StartDate != "2026-11-14" || !result.AutoScheduled || result.Succeeded != 2 || result.Failed != 0 {
		t.Fatalf("expected both territories scheduled for 2026-11-14, got %+v", result)
	}
}

// ppp and derive share one apply path. An auto-scheduled run must adopt the
// start date App Store Connect names, as equalize does, and read the prices
// back on that date.
func TestSubscriptionsPricingPPPAndDerive_AutoScheduleMovesToTheEarliestStartDateAppleAccepts(t *testing.T) {
	const subID = "8000000001"
	const sourceID = "8000000002"
	tests := []struct {
		name      string
		args      []string
		territory string
		current   []deriveHTTPPrice
		successor deriveHTTPPrice
		next      func(t *testing.T) roundTripFunc
	}{
		{
			name:      "ppp",
			args:      []string{"subscriptions", "pricing", "ppp", "--subscription-id", subID, "--base-price", "9.99"},
			territory: "IND",
			current: []deriveHTTPPrice{
				{priceID: "p-ind", pricePointID: "ind-999", territory: "IND", currency: "INR", customerPrice: "999"},
				{priceID: "p-twn", pricePointID: "twn-390", territory: "TWN", currency: "TWD", customerPrice: "390"},
				{priceID: "p-usa", pricePointID: "usa-999", territory: "USA", currency: "USD", customerPrice: "9.99"},
				{priceID: "p-vgb", pricePointID: "vgb-999", territory: "VGB", currency: "USD", customerPrice: "9.99"},
			},
			successor: deriveHTTPPrice{priceID: "p-ind-new", pricePointID: "ind-199", territory: "IND", currency: "INR", customerPrice: "199"},
			next: func(t *testing.T) roundTripFunc {
				return pppTestTransport(t, new(int), nil)
			},
		},
		{
			name:      "derive",
			args:      []string{"subscriptions", "pricing", "derive", "--source-subscription-id", sourceID, "--target-subscription-id", subID, "--multiplier", "10", "--territory", "Sweden"},
			territory: "SWE",
			current: []deriveHTTPPrice{
				{priceID: "target-current-swe", pricePointID: "target-pp-swe-129", territory: "SWE", currency: "SEK", customerPrice: "129"},
			},
			successor: deriveHTTPPrice{priceID: "target-derived-swe", pricePointID: "target-pp-swe-89", territory: "SWE", currency: "SEK", customerPrice: "89"},
			next: func(t *testing.T) roundTripFunc {
				return func(req *http.Request) (*http.Response, error) {
					switch {
					case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers":
						return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
					case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/"+sourceID+"/prices":
						return jsonResponse(http.StatusOK, subscriptionPriceDerivePricesFixture([]deriveHTTPPrice{
							{priceID: "source-price-swe", pricePointID: "source-pp-swe", territory: "SWE", currency: "SEK", customerPrice: "9"},
						}))
					case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/"+subID+"/pricePoints":
						return jsonResponse(http.StatusOK, subscriptionPriceDerivePricePointsFixture([]deriveHTTPPricePoint{
							{id: "target-pp-swe-89", territory: "SWE", customerPrice: "89"},
							{id: "target-pp-swe-99", territory: "SWE", customerPrice: "99"},
						}))
					default:
						t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
						return nil, nil
					}
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			setPriceReplayRetryOptions(t)
			// 11:01 PST on 2026-11-12: the Pacific next day is 2026-11-13, but
			// App Store Connect only accepts 2026-11-14.
			t.Cleanup(setRootNow(func() time.Time {
				return time.Date(2026, time.November, 12, 19, 1, 0, 0, time.UTC)
			}))

			next := test.next(t)
			acceptedStart := ""
			var posts []string
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/"+subID:
					return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"`+subID+`","attributes":{"state":"READY_FOR_SALE"}}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/"+subID+"/prices":
					if acceptedStart == "" {
						return jsonResponse(http.StatusOK, subscriptionPriceDerivePricesFixture(test.current))
					}
					// The current price stays in effect until the accepted one starts.
					body := subscriptionPriceDerivePricesFixture(append(slices.Clone(test.current), test.successor))
					successor := `"id":"` + test.successor.priceID + `","attributes":{`
					return jsonResponse(http.StatusOK, strings.Replace(body, successor, successor+`"startDate":"`+acceptedStart+`",`, 1))
				case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
					body, err := io.ReadAll(req.Body)
					if err != nil {
						t.Fatalf("ReadAll() error: %v", err)
					}
					var payload struct {
						Data struct {
							Attributes struct {
								StartDate string `json:"startDate"`
							} `json:"attributes"`
							Relationships map[string]struct {
								Data struct {
									ID string `json:"id"`
								} `json:"data"`
							} `json:"relationships"`
						} `json:"data"`
					}
					if err := json.Unmarshal(body, &payload); err != nil {
						t.Fatalf("parse body: %v", err)
					}
					startDate := payload.Data.Attributes.StartDate
					posts = append(posts, payload.Data.Relationships["territory"].Data.ID+"@"+startDate)
					if startDate < "2026-11-14" {
						return jsonHTTPResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"Invalid startDate=`+startDate+`, must be on or after 2026-11-14","source":{"pointer":"/data/attributes/startDate"}}]}`), nil
					}
					acceptedStart = startDate
					return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"`+test.successor.priceID+`"}}`), nil
				default:
					return next(req)
				}
			}))

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse(append(slices.Clone(test.args), "--workers", "1", "--confirm", "--output", "json")); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				if err := root.Run(context.Background()); err != nil {
					t.Fatalf("run error: %v", err)
				}
			})

			wantPosts := test.territory + "@2026-11-13," + test.territory + "@2026-11-14"
			if got := strings.Join(posts, ","); got != wantPosts {
				t.Fatalf("expected one rejected POST, then the price on Apple's earliest date, got %s", got)
			}
			if !strings.Contains(stderr, "scheduling price changes for 2026-11-14") {
				t.Fatalf("expected stderr to name the adopted start date, got %q", stderr)
			}
			var result struct {
				StartDate     string `json:"startDate"`
				AutoScheduled bool   `json:"autoScheduled"`
				Summary       struct {
					Applied  int `json:"applied"`
					Verified int `json:"verified"`
					Failed   int `json:"failed"`
				} `json:"summary"`
				Verification struct {
					Status string `json:"status"`
				} `json:"verification"`
			}
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("parse JSON result: %v", err)
			}
			if result.StartDate != "2026-11-14" || !result.AutoScheduled || result.Summary.Applied != 1 || result.Summary.Verified != 1 || result.Summary.Failed != 0 || result.Verification.Status != "completed" {
				t.Fatalf("expected the price scheduled and verified on 2026-11-14, got %+v", result)
			}
		})
	}
}

// A 500 does not prove the auto-scheduled base write failed: the price must be
// read back before the base territory is written again.
func TestSubscriptionsPricingEqualize_AutoScheduleReadsBackAnAmbiguousBaseWrite(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		response string
	}{
		{"server error", http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"An unexpected error occurred.","detail":"An unexpected error occurred on the server side."}]}`},
		{"rate limited", http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"Too Many Requests","detail":"retry later"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runEqualizeReadsBackAmbiguousBaseWrite(t, tc.status, tc.response)
		})
	}
}

func runEqualizeReadsBackAmbiguousBaseWrite(t *testing.T, status int, response string) {
	t.Helper()
	setupAuth(t)
	setPriceReplayRetryOptions(t)
	t.Cleanup(setRootNow(func() time.Time {
		return time.Date(2026, time.November, 12, 19, 1, 0, 0, time.UTC)
	}))

	basePricePointID := testSubscriptionPricePointID("USA")
	canPricePointID := testSubscriptionPricePointID("CAN")
	ledger := newSubscriptionPriceLedger()
	var posts []string

	installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers":
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/territories":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"CAN"}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/pricePoints":
			body := `{"data":[{"type":"subscriptionPricePoints","id":"` + basePricePointID + `","attributes":{"customerPrice":"0.99"}}],"links":{}}`
			return jsonHTTPResponse(http.StatusOK, body), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPricePoints/"+basePricePointID+"/equalizations":
			body := `{"data":[{"type":"subscriptionPricePoints","id":"` + canPricePointID + `","attributes":{"customerPrice":"1.29"},"relationships":{"territory":{"data":{"type":"territories","id":"CAN"}}}}],"links":{}}`
			return jsonHTTPResponse(http.StatusOK, body), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/subscriptionAvailability":
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionAvailabilities/avail-1/availableTerritories":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"CAN"}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/relationships/prices":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"price-existing"}],"links":{}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001":
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"8000000001","attributes":{"state":"READY_FOR_SALE"}}}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/prices":
			return ledger.response(), nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("ReadAll() error: %v", err)
			}
			ledger.record(t, body)
			territory := "CAN"
			if strings.Contains(string(body), `"id":"USA"`) {
				territory = "USA"
			}
			posts = append(posts, territory)
			if len(posts) == 1 {
				return jsonHTTPResponse(status, response), nil
			}
			return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"price-created"}}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	}))

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "pricing", "equalize",
			"--subscription-id", "8000000001",
			"--base-price", "0.99",
			"--confirm",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if got := strings.Join(posts, ","); got != "USA,CAN" {
		t.Fatalf("expected the applied base price to be read back, not posted again, got %s", got)
	}
	var result struct {
		Succeeded int `json:"succeeded"`
		Failed    int `json:"failed"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("parse JSON result: %v", err)
	}
	if result.Succeeded != 2 || result.Failed != 0 {
		t.Fatalf("expected both territories to succeed, got %+v", result)
	}
}

// A territory already at its target on the auto-scheduled date can have a
// different price scheduled for the later date App Store Connect accepts; it
// must be planned against that date instead of reported as unchanged.
func TestSubscriptionsPricingPPPAndDerive_AutoScheduleReplansTerritoriesOnTheAcceptedStartDate(t *testing.T) {
	const subID = "8000000001"
	const sourceID = "8000000002"
	setupAuth(t)
	setPriceReplayRetryOptions(t)
	t.Cleanup(setRootNow(func() time.Time {
		return time.Date(2026, time.November, 12, 19, 1, 0, 0, time.UTC)
	}))

	type scheduledPrice struct {
		price     deriveHTTPPrice
		startDate string
	}
	pricePoints := []deriveHTTPPricePoint{
		{id: "target-pp-nor-100", territory: "NOR", customerPrice: "100"},
		{id: "target-pp-nor-150", territory: "NOR", customerPrice: "150"},
		{id: "target-pp-swe-89", territory: "SWE", customerPrice: "89"},
		{id: "target-pp-swe-129", territory: "SWE", customerPrice: "129"},
		{id: "target-pp-usa-999", territory: "USA", customerPrice: "9.99"},
	}
	norAt100 := deriveHTTPPrice{priceID: "target-nor", pricePointID: "target-pp-nor-100", territory: "NOR", currency: "NOK", customerPrice: "100"}
	norAt150 := deriveHTTPPrice{priceID: "target-nor", pricePointID: "target-pp-nor-150", territory: "NOR", currency: "NOK", customerPrice: "150"}
	sweAt129 := deriveHTTPPrice{priceID: "target-swe", pricePointID: "target-pp-swe-129", territory: "SWE", currency: "SEK", customerPrice: "129"}
	deriveArgs := []string{"subscriptions", "pricing", "derive", "--source-subscription-id", sourceID, "--target-subscription-id", subID, "--multiplier", "10"}
	tests := []struct {
		name          string
		args          []string
		target        []scheduledPrice
		tierTerritory string
		failRecheck   bool
		wantPosts     string
		wantStatus    map[string]string
		wantError     string
	}{
		{
			name: "unchanged territory with another price on the accepted date",
			target: []scheduledPrice{
				{price: norAt100},
				{price: deriveHTTPPrice{priceID: "target-nor-next", pricePointID: "target-pp-nor-150", territory: "NOR", currency: "NOK", customerPrice: "150"}, startDate: "2026-11-14"},
				{price: sweAt129},
			},
			wantPosts:  "SWE@2026-11-13,NOR@2026-11-14,SWE@2026-11-14",
			wantStatus: map[string]string{"NOR": "verified", "SWE": "verified"},
		},
		{
			name: "replanned territory with volume tiers",
			target: []scheduledPrice{
				{price: norAt100},
				{price: deriveHTTPPrice{priceID: "target-nor-next", pricePointID: "target-pp-nor-150", territory: "NOR", currency: "NOK", customerPrice: "150"}, startDate: "2026-11-14"},
				{price: sweAt129},
			},
			tierTerritory: "NOR",
			wantPosts:     "SWE@2026-11-13",
			wantStatus:    map[string]string{"NOR": "failed", "SWE": "failed"},
			wantError:     "volume price tiers",
		},
		{
			name: "planned territory with its target already on the accepted date",
			target: []scheduledPrice{
				{price: norAt150},
				{price: sweAt129},
				{price: deriveHTTPPrice{priceID: "target-swe-next", pricePointID: "target-pp-swe-89", territory: "SWE", currency: "SEK", customerPrice: "89"}, startDate: "2026-11-14"},
			},
			wantPosts:  "NOR@2026-11-13,NOR@2026-11-14",
			wantStatus: map[string]string{"NOR": "verified", "SWE": "noop"},
		},
		{
			name: "probed territory with its target already on the accepted date",
			target: []scheduledPrice{
				{price: norAt150},
				{price: deriveHTTPPrice{priceID: "target-nor-next", pricePointID: "target-pp-nor-100", territory: "NOR", currency: "NOK", customerPrice: "100"}, startDate: "2026-11-14"},
				{price: sweAt129},
			},
			wantPosts:  "NOR@2026-11-13,SWE@2026-11-14",
			wantStatus: map[string]string{"NOR": "noop", "SWE": "verified"},
		},
		{
			name: "failed price lookup on the accepted date",
			target: []scheduledPrice{
				{price: norAt100},
				{price: sweAt129},
			},
			failRecheck: true,
			wantPosts:   "SWE@2026-11-13",
			wantError:   "fetch target prices",
		},
		{
			name: "ppp territory first priced on the accepted date",
			args: []string{"subscriptions", "pricing", "ppp", "--subscription-id", subID, "--base-price", "9.99"},
			target: []scheduledPrice{
				{price: norAt100},
				{price: sweAt129, startDate: "2026-11-14"},
			},
			wantPosts:  "NOR@2026-11-13,NOR@2026-11-14,SWE@2026-11-14",
			wantStatus: map[string]string{"NOR": "verified", "SWE": "verified"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			target := slices.Clone(test.target)
			var posts []string
			rejected := false

			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers":
					if slices.Contains(strings.Split(req.URL.Query().Get("filter[territory]"), ","), test.tierTerritory) {
						return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPriceTiers","id":"tier-1","attributes":{"minQuantity":10}}],"links":{}}`), nil
					}
					return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/"+subID:
					return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptions","id":"`+subID+`","attributes":{"state":"READY_FOR_SALE"}}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/"+sourceID+"/prices":
					return jsonResponse(http.StatusOK, subscriptionPriceDerivePricesFixture([]deriveHTTPPrice{
						{priceID: "source-nor", pricePointID: "source-pp-nor", territory: "NOR", currency: "NOK", customerPrice: "10"},
						{priceID: "source-swe", pricePointID: "source-pp-swe", territory: "SWE", currency: "SEK", customerPrice: "9"},
					}))
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/"+subID+"/pricePoints":
					territories := strings.Split(req.URL.Query().Get("filter[territory]"), ",")
					return jsonResponse(http.StatusOK, subscriptionPriceDerivePricePointsFixture(slices.DeleteFunc(slices.Clone(pricePoints), func(pricePoint deriveHTTPPricePoint) bool {
						return !slices.Contains(territories, pricePoint.territory)
					})))
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPricePoints/target-pp-usa-999/equalizations":
					return jsonResponse(http.StatusOK, subscriptionPriceDerivePricePointsFixture([]deriveHTTPPricePoint{
						{id: "target-pp-nor-160", territory: "NOR", customerPrice: "160"},
						{id: "target-pp-swe-100", territory: "SWE", customerPrice: "100"},
					}))
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/"+subID+"/prices" && test.failRecheck && rejected:
					return jsonHTTPResponse(http.StatusBadRequest, `{"errors":[{"status":"400","code":"PARAMETER_ERROR.INVALID","title":"A parameter has an invalid value","detail":"filter is invalid"}]}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/"+subID+"/prices":
					prices := make([]deriveHTTPPrice, 0, len(target))
					for _, scheduled := range target {
						prices = append(prices, scheduled.price)
					}
					body := subscriptionPriceDerivePricesFixture(prices)
					for _, scheduled := range target {
						if scheduled.startDate != "" {
							marker := `"id":"` + scheduled.price.priceID + `","attributes":{`
							body = strings.Replace(body, marker, marker+`"startDate":"`+scheduled.startDate+`",`, 1)
						}
					}
					return jsonResponse(http.StatusOK, body)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
					body, err := io.ReadAll(req.Body)
					if err != nil {
						t.Fatalf("ReadAll() error: %v", err)
					}
					var payload struct {
						Data struct {
							Attributes struct {
								StartDate string `json:"startDate"`
							} `json:"attributes"`
							Relationships map[string]struct {
								Data struct {
									ID string `json:"id"`
								} `json:"data"`
							} `json:"relationships"`
						} `json:"data"`
					}
					if err := json.Unmarshal(body, &payload); err != nil {
						t.Fatalf("parse body: %v", err)
					}
					startDate := payload.Data.Attributes.StartDate
					territory := payload.Data.Relationships["territory"].Data.ID
					pricePointID := payload.Data.Relationships["subscriptionPricePoint"].Data.ID
					posts = append(posts, territory+"@"+startDate)
					if startDate < "2026-11-14" {
						rejected = true
						return jsonHTTPResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"Invalid startDate=`+startDate+`, must be on or after 2026-11-14","source":{"pointer":"/data/attributes/startDate"}}]}`), nil
					}
					kept := target[:0]
					var written scheduledPrice
					for _, scheduled := range target {
						if scheduled.price.territory == territory {
							written.price = scheduled.price
							if scheduled.startDate == startDate {
								continue
							}
						}
						kept = append(kept, scheduled)
					}
					written.price.priceID = "posted-" + territory
					written.price.pricePointID = pricePointID
					for _, pricePoint := range pricePoints {
						if pricePoint.id == pricePointID {
							written.price.customerPrice = pricePoint.customerPrice
						}
					}
					written.startDate = startDate
					target = append(kept, written)
					return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"posted-`+territory+`"}}`), nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			}))

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)
			args := test.args
			if args == nil {
				args = deriveArgs
			}
			var runErr error
			stdout, _ := captureOutput(t, func() {
				if err := root.Parse(append(slices.Clone(args), "--workers", "1", "--confirm", "--output", "json")); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				runErr = root.Run(context.Background())
			})
			if test.wantError == "" && runErr != nil {
				t.Fatalf("run error: %v", runErr)
			}
			if test.wantError != "" && runErr == nil {
				t.Fatal("expected run error")
			}

			if got := strings.Join(posts, ","); got != test.wantPosts {
				t.Fatalf("posts = %s, want %s", got, test.wantPosts)
			}
			if test.wantStatus == nil {
				if stdout != "" || !strings.Contains(runErr.Error(), test.wantError) {
					t.Fatalf("expected only error %q after a failed replan, got %v and output %s", test.wantError, runErr, stdout)
				}
				return
			}
			var result struct {
				Rows []struct {
					Territory string `json:"territory"`
					Status    string `json:"status"`
					Error     string `json:"error"`
				} `json:"rows"`
			}
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("parse JSON result: %v", err)
			}
			status := make(map[string]string, len(result.Rows))
			for _, row := range result.Rows {
				status[row.Territory] = row.Status
				if row.Status == "failed" && !strings.Contains(row.Error, test.wantError) {
					t.Fatalf("%s error = %q, want %q", row.Territory, row.Error, test.wantError)
				}
			}
			if !maps.Equal(status, test.wantStatus) {
				t.Fatalf("row statuses = %v, want %v", status, test.wantStatus)
			}
		})
	}
}
