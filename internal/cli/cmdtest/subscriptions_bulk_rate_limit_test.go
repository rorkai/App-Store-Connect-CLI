package cmdtest

import (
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
