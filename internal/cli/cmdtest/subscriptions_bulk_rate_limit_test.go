package cmdtest

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Each route in limited answers 429 for 20 seconds of the test's fake clock
// after its first request, which is longer than the client's own retries. The
// command has to wait and then send every write once.
func TestSubscriptionBulkCommandsWaitOutRateLimit(t *testing.T) {
	const (
		offers      = "GET /v1/subscriptions/8000000001/introductoryOffers"
		createOffer = "POST /v1/subscriptionIntroductoryOffers"
		oneOffer    = `{"data":[{"type":"subscriptionIntroductoryOffers","id":"offer-usa","attributes":{"startDate":"1999-01-01"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{}}`
		noData      = `{"data":[],"links":{}}`
		created     = `{"data":{"type":"subscriptionIntroductoryOffers","id":"offer-usa"}}`
	)
	bulk := func(args ...string) []string {
		return append([]string{"subscriptions"}, append(args, "--subscription-id", "8000000001", "--output", "json")...)
	}
	price := subscriptionPriceDerivePricesFixture([]deriveHTTPPrice{{priceID: "source", pricePointID: "source-swe", territory: "SWE", currency: "SEK", customerPrice: "9"}})
	for _, tc := range []struct {
		name    string
		args    []string
		answers map[string]string
		limited []string
		write   string
		want    string
	}{
		{
			name: "introductory create",
			args: bulk("offers", "introductory", "create", "--all-territories", "--offer-duration", "ONE_WEEK", "--offer-mode", "FREE_TRIAL", "--number-of-periods", "1"),
			answers: map[string]string{
				"GET /v1/subscriptions/8000000001/subscriptionAvailability":     `{"data":{"type":"subscriptionAvailabilities","id":"avail"}}`,
				"GET /v1/subscriptionAvailabilities/avail/availableTerritories": `{"data":[{"type":"territories","id":"USA"}],"links":{}}`,
				offers: noData, createOffer: created,
			},
			limited: []string{"GET /v1/subscriptions/8000000001/subscriptionAvailability", "GET /v1/subscriptionAvailabilities/avail/availableTerritories", offers, createOffer},
			write:   createOffer,
			want:    `"created":1`,
		},
		{
			name:    "introductory update",
			args:    bulk("offers", "introductory", "update", "--all-territories", "--end-date", "2030-01-01", "--confirm"),
			answers: map[string]string{offers: oneOffer, "PATCH /v1/subscriptionIntroductoryOffers/offer-usa": created},
			limited: []string{offers, "PATCH /v1/subscriptionIntroductoryOffers/offer-usa"},
			write:   "PATCH /v1/subscriptionIntroductoryOffers/offer-usa",
			want:    `"updated":1`,
		},
		{
			name:    "introductory delete",
			args:    bulk("offers", "introductory", "delete", "--all-territories", "--confirm"),
			answers: map[string]string{offers: oneOffer, "DELETE /v1/subscriptionIntroductoryOffers/offer-usa": ""},
			limited: []string{offers, "DELETE /v1/subscriptionIntroductoryOffers/offer-usa"},
			write:   "DELETE /v1/subscriptionIntroductoryOffers/offer-usa",
			want:    `"deleted":1`,
		},
		{
			name:    "introductory import",
			args:    bulk("offers", "introductory", "import", "--input", writeTempIntroOffersCSV(t, "territory\nUSA\n"), "--offer-duration", "ONE_WEEK", "--offer-mode", "FREE_TRIAL", "--number-of-periods", "1", "--confirm"),
			answers: map[string]string{offers: noData, createOffer: created},
			limited: []string{offers, createOffer},
			write:   createOffer,
			want:    `"created":1`,
		},
		{
			name: "prices delete",
			args: bulk("pricing", "prices", "delete", "--all-territories", "--confirm"),
			answers: map[string]string{
				"GET /v1/subscriptions/8000000001/prices": `{"data":[{"type":"subscriptionPrices","id":"price-usa","attributes":{"startDate":"2030-01-01","planType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{}}`,
				"DELETE /v1/subscriptionPrices/price-usa": "",
			},
			limited: []string{"GET /v1/subscriptions/8000000001/prices", "DELETE /v1/subscriptionPrices/price-usa"},
			write:   "DELETE /v1/subscriptionPrices/price-usa",
			want:    `"deleted":1`,
		},
		{
			name: "pricing derive",
			args: []string{"subscriptions", "pricing", "derive", "--source-subscription-id", "8000000001", "--target-subscription-id", "8000000002", "--multiplier", "10", "--start-date", "2030-01-01", "--output", "json", "--confirm"},
			answers: map[string]string{
				"GET /v1/subscriptionPriceTiers":               noData,
				"GET /v1/subscriptions/8000000001/prices":      price,
				"GET /v1/subscriptions/8000000002/prices":      subscriptionPriceDerivePricesFixture([]deriveHTTPPrice{{priceID: "old", pricePointID: "target-swe-129", territory: "SWE", currency: "SEK", customerPrice: "129"}}),
				"GET /v1/subscriptions/8000000002/pricePoints": subscriptionPriceDerivePricePointsFixture([]deriveHTTPPricePoint{{id: "target-swe-89", territory: "SWE", customerPrice: "89"}}),
				"POST /v1/subscriptionPrices":                  `{"data":{"type":"subscriptionPrices","id":"new"}}`,
			},
			limited: []string{"GET /v1/subscriptions/8000000001/prices", "GET /v1/subscriptions/8000000002/pricePoints", "POST /v1/subscriptionPrices"},
			write:   "POST /v1/subscriptionPrices",
			want:    `"applied":1`,
		},
		{
			name: "pricing ppp",
			args: []string{"subscriptions", "pricing", "ppp", "--subscription-id", "8000000002", "--base-territory", "SWE", "--base-price", "89", "--start-date", "2030-01-01", "--output", "json", "--confirm"},
			answers: map[string]string{
				"GET /v1/subscriptionPriceTiers":                              noData,
				"GET /v1/subscriptions/8000000002/prices":                     subscriptionPriceDerivePricesFixture([]deriveHTTPPrice{{priceID: "old", pricePointID: "target-swe-129", territory: "SWE", currency: "SEK", customerPrice: "129"}}),
				"GET /v1/subscriptions/8000000002/pricePoints":                subscriptionPriceDerivePricePointsFixture([]deriveHTTPPricePoint{{id: "target-swe-89", territory: "SWE", customerPrice: "89"}}),
				"GET /v1/subscriptionPricePoints/target-swe-89/equalizations": noData,
				"POST /v1/subscriptionPrices":                                 `{"data":{"type":"subscriptionPrices","id":"new"}}`,
			},
			limited: []string{"GET /v1/subscriptionPricePoints/target-swe-89/equalizations"},
			write:   "POST /v1/subscriptionPrices",
			want:    `"applied":1`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_MAX_RETRIES", "3")
			var mu sync.Mutex
			first := map[string]time.Time{}
			writes := 0
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				mu.Lock()
				defer mu.Unlock()
				route := req.Method + " " + req.URL.Path
				answer, ok := tc.answers[route]
				if !ok {
					t.Errorf("unexpected request: %s", route)
					return jsonHTTPResponse(http.StatusNotFound, `{}`), nil
				}
				if _, seen := first[route]; !seen {
					first[route] = time.Now()
				}
				if slices.Contains(tc.limited, route) && time.Since(first[route]) < 20*time.Second {
					return jsonHTTPResponse(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"The request rate limit has been reached."}]}`), nil
				}
				if route == tc.write {
					writes++
				}
				if writes > 0 && route == "GET /v1/subscriptions/8000000002/prices" {
					answer = subscriptionPriceDerivePricesFixture([]deriveHTTPPrice{{priceID: "new", pricePointID: "target-swe-89", territory: "SWE", currency: "SEK", customerPrice: "89"}})
				}
				status := map[string]int{http.MethodPost: http.StatusCreated, http.MethodDelete: http.StatusNoContent}[req.Method]
				return jsonHTTPResponse(max(status, http.StatusOK), answer), nil
			}))

			stdout, stderr, err := runCommandOnFakeClock(t, tc.args)
			if err != nil || !strings.Contains(stdout, tc.want) || writes != 1 {
				t.Fatalf("run error %v, %d accepted writes, want 1 and %s in %s\nstderr: %s", err, writes, tc.want, stdout, stderr)
			}
			if got := strings.Count(stderr, "is rate limiting requests; waiting"); got != len(tc.limited) {
				t.Errorf("waited %d times, want %d\nstderr: %s", got, len(tc.limited), stderr)
			}
		})
	}
}

// The pause ends after midnight in Pacific time. A scheduled price is in effect
// then and must be kept, and an offer that has ended must be skipped.
func TestSubscriptionBulkCommandsCheckDatesAgainAfterRateLimit(t *testing.T) {
	item := `{"type":%q,"id":%q,"attributes":{%q:%q},"relationships":{"territory":{"data":{"type":"territories","id":%q}}}}`
	for _, tc := range []struct {
		name    string
		args    []string
		data    string
		want    string
		wantErr bool
	}{
		{
			name:    "scheduled price",
			args:    []string{"pricing", "prices", "delete", "--territory", "CAN,USA", "--continue-on-error=false"},
			data:    fmt.Sprintf(item+","+item, "subscriptionPrices", "price-can", "startDate", "2000-01-01", "CAN", "subscriptionPrices", "price-usa", "startDate", "2000-01-01", "USA"),
			want:    "it took effect on 2000-01-01",
			wantErr: true,
		},
		{
			name: "introductory offer",
			args: []string{"offers", "introductory", "update", "--all-territories", "--end-date", "2030-01-01"},
			data: fmt.Sprintf(item, "subscriptionIntroductoryOffers", "offer-usa", "endDate", "1999-12-31", "USA"),
			want: `"skipped":1`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_MAX_RETRIES", "3")
			// The fake clock starts on 2000-01-01 at 00:00 UTC, eight hours before.
			t.Cleanup(setRootNow(func() time.Time { return time.Now().Add(8*time.Hour - 15*time.Second) }))
			var limitedUntil time.Time
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet {
					return jsonHTTPResponse(http.StatusOK, `{"data":[`+tc.data+`],"links":{}}`), nil
				}
				if limitedUntil.IsZero() {
					limitedUntil = time.Now().Add(20 * time.Second)
				}
				if time.Now().Before(limitedUntil) {
					return jsonHTTPResponse(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"The request rate limit has been reached."}]}`), nil
				}
				t.Errorf("sent %s %s after midnight", req.Method, req.URL.Path)
				return jsonHTTPResponse(http.StatusNotFound, `{}`), nil
			}))

			stdout, stderr, err := runCommandOnFakeClock(t, append(append([]string{"subscriptions"}, tc.args...), "--subscription-id", "8000000001", "--confirm", "--output", "json"))
			if (err != nil) != tc.wantErr || !strings.Contains(stdout, tc.want) || strings.Contains(stdout, "remainingTerritories") {
				t.Fatalf("error %v, stdout %s, stderr %s; want %s and nothing left to repeat", err, stdout, stderr, tc.want)
			}
		})
	}
}

// A rate limit must not hide the offer of a create that got no clear answer.
func TestIntroductoryOfferImportReadbackWaitsOutRateLimit(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_MAX_RETRIES", "3")
	creates := 0
	var limitedUntil time.Time
	installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost:
			creates++
			limitedUntil = time.Now().Add(20 * time.Second)
			return jsonHTTPResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"An unexpected error occurred."}]}`), nil
		case creates == 0:
			return jsonHTTPResponse(http.StatusOK, `{"data":[],"links":{}}`), nil
		case time.Now().Before(limitedUntil):
			return jsonHTTPResponse(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"The request rate limit has been reached."}]}`), nil
		}
		return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionIntroductoryOffers","id":"offer-usa","attributes":{"startDate":"1999-12-31","duration":"ONE_WEEK","offerMode":"FREE_TRIAL","numberOfPeriods":1,"targetSubscriptionPlanType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{}}`), nil
	}))

	stdout, stderr, err := runCommandOnFakeClock(t, []string{"subscriptions", "offers", "introductory", "import", "--subscription-id", "8000000001", "--input", writeTempIntroOffersCSV(t, "territory\nUSA\n"), "--offer-duration", "ONE_WEEK", "--offer-mode", "FREE_TRIAL", "--number-of-periods", "1", "--confirm", "--output", "json"})
	if err != nil || creates != 1 || !strings.Contains(stdout, `"reconciled":1`) {
		t.Fatalf("error %v, %d creates, stdout %s, stderr %s; want one create found again", err, creates, stdout, stderr)
	}
}
