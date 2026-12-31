package cmdtest

import (
	"context"
	"encoding/json"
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
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/handlertest"
)

func subscriptionPriceListFixture(pricePointID, territoryID, attrs string) string {
	if strings.TrimSpace(attrs) == "" {
		attrs = "{}"
	}

	territoryRelationship := ""
	if territoryID != "" {
		territoryRelationship = fmt.Sprintf(
			`,"territory":{"data":{"type":"territories","id":%q}}`,
			territoryID,
		)
	}

	return fmt.Sprintf(
		`{"data":[{"type":"subscriptionPrices","id":%q,"attributes":%s,"relationships":{"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":%q}}%s,"additionalPriceTiers":{"data":[]}}}],"links":{"next":""}}`,
		"existing-price-1",
		attrs,
		pricePointID,
		territoryRelationship,
	)
}

func TestSubscriptionsPricesAddUsageErrors(t *testing.T) {
	runUsageExitCases(t, []usageExitCase{
		{
			name:    "TierAndPricePointMutualExclusion",
			args:    []string{"subscriptions", "pricing", "prices", "set", "--subscription-id", "8000000003", "--price-point", "PP", "--tier", "5", "--territory", "USA"},
			wantErr: "mutually exclusive",
		},
		{
			name:    "TierRequiresTerritory",
			args:    []string{"subscriptions", "pricing", "prices", "set", "--subscription-id", "8000000003", "--tier", "5"},
			wantErr: "--territory is required",
		},
		{
			name:    "InvalidPriceValue",
			args:    []string{"subscriptions", "pricing", "prices", "set", "--subscription-id", "8000000003", "--price", "abc", "--territory", "USA"},
			wantErr: "--price must be a number",
		},
		{
			name:    "NegativeTier",
			args:    []string{"subscriptions", "pricing", "prices", "set", "--subscription-id", "8000000003", "--tier", "-1", "--territory", "USA"},
			wantErr: "--tier must be a positive integer",
		},
	})
}

func TestSubscriptionsPricesAdd_TierUsesSubscriptionPricePoints(t *testing.T) {
	setupAuth(t)
	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	var resolvedPricePointID string
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/relationships/prices"):
			body := `{"data":[{"type":"subscriptionPrices","id":"existing-price-1"}],"links":{}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/subscriptions/8000000003/pricePoints"):
			body := `{
				"data":[
					{"type":"subscriptionPricePoints","id":"sub-pp-1","attributes":{"customerPrice":"0.99","proceeds":"0.70"}},
					{"type":"subscriptionPricePoints","id":"sub-pp-2","attributes":{"customerPrice":"1.99","proceeds":"1.40"}},
					{"type":"subscriptionPricePoints","id":"sub-pp-3","attributes":{"customerPrice":"2.99","proceeds":"2.10"}}
				],
				"links":{"next":""}
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/apps/"):
			t.Fatalf("unexpected app price points request: %s", req.URL.Path)
			return nil, nil
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/prices"):
			body := subscriptionPriceListFixture("sub-pp-1", "USA", "")
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodPost && strings.Contains(req.URL.Path, "/subscriptionPrices"):
			bodyBytes, _ := io.ReadAll(req.Body)
			bodyStr := string(bodyBytes)
			if strings.Contains(bodyStr, "sub-pp-2") {
				resolvedPricePointID = "sub-pp-2"
			}
			resp := `{"data":{"type":"subscriptionPrices","id":"sub-price-1","attributes":{}}}`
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
			"subscriptions", "pricing", "prices", "set",
			"--subscription-id", "8000000003",
			"--tier", "2",
			"--territory", "USA",
			"--refresh",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if resolvedPricePointID != "sub-pp-2" {
		t.Fatalf("expected tier 2 to resolve sub-pp-2, got %q", resolvedPricePointID)
	}
	if !strings.Contains(stdout, `"id":"sub-price-1"`) {
		t.Fatalf("expected create output, got %q", stdout)
	}
}

func TestSubscriptionsPricesAdd_NormalizesTerritory(t *testing.T) {
	setupAuth(t)
	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/relationships/prices"):
			body := `{"data":[{"type":"subscriptionPrices","id":"existing-price-1"}],"links":{}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/subscriptions/8000000003/pricePoints"):
			if got := req.URL.Query().Get("filter[territory]"); got != "FRA" {
				t.Fatalf("expected normalized filter[territory]=FRA, got %q", got)
			}
			if got := req.URL.Query().Get("limit"); got != "8000" {
				t.Fatalf("expected limit=8000, got %q", got)
			}
			body := `{
				"data":[
					{"type":"subscriptionPricePoints","id":"sub-pp-2","attributes":{"customerPrice":"1.99","proceeds":"1.40"}}
				],
				"links":{"next":""}
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/prices"):
			body := subscriptionPriceListFixture("different-pp", "FRA", "")
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodPost && strings.Contains(req.URL.Path, "/subscriptionPrices"):
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(`{"data":{"type":"subscriptionPrices","id":"sub-price-1","attributes":{}}}`)),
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

	if err := root.Parse([]string{
		"subscriptions", "pricing", "prices", "set",
		"--subscription-id", "8000000003",
		"--tier", "1",
		"--territory", "France",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if err := root.Run(context.Background()); err != nil {
		t.Fatalf("run error: %v", err)
	}
}

func TestSubscriptionsPricesAdd_ProbeErrorReturnsWithoutWrite(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/subscriptions/8000000003/relationships/prices"),
		asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"An unexpected error occurred.","detail":"An unexpected error occurred on the server side."}]}`))

	t.Setenv("HOME", t.TempDir())
	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	_, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "pricing", "prices", "set",
			"--subscription-id", "8000000003",
			"--price-point", "PP_ID",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}

		err := root.Run(context.Background())
		if err == nil {
			t.Fatal("expected command to fail when prices probe fails")
		}
		if !strings.Contains(err.Error(), "failed to check existing prices") {
			t.Fatalf("expected probe error message, got %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
}

func TestSubscriptionsPricesAdd_InitialPriceForwardsAttributes(t *testing.T) {
	setupAuth(t)
	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/relationships/prices"):
			body := `{"data":[],"links":{}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodPatch && strings.Contains(req.URL.Path, "/v1/subscriptions/8000000003"):
			var payload map[string]any
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("failed to decode patch payload: %v", err)
			}

			includedAny, ok := payload["included"].([]any)
			if !ok || len(includedAny) != 1 {
				t.Fatalf("expected one included resource, got %#v", payload["included"])
			}
			included, ok := includedAny[0].(map[string]any)
			if !ok {
				t.Fatalf("expected included resource object, got %#v", includedAny[0])
			}

			attrs, ok := included["attributes"].(map[string]any)
			if !ok {
				t.Fatalf("expected included attributes object, got %#v", included["attributes"])
			}
			if attrs["startDate"] != "2026-05-01" {
				t.Fatalf("expected startDate 2026-05-01, got %#v", attrs["startDate"])
			}
			if attrs["preserveCurrentPrice"] != true {
				t.Fatalf("expected preserveCurrentPrice true, got %#v", attrs["preserveCurrentPrice"])
			}

			relationships, ok := included["relationships"].(map[string]any)
			if !ok {
				t.Fatalf("expected included relationships object, got %#v", included["relationships"])
			}
			territory, ok := relationships["territory"].(map[string]any)
			if !ok {
				t.Fatalf("expected territory relationship object, got %#v", relationships["territory"])
			}
			territoryData, ok := territory["data"].(map[string]any)
			if !ok {
				t.Fatalf("expected territory.data object, got %#v", territory["data"])
			}
			if territoryData["id"] != "USA" {
				t.Fatalf("expected territory id USA, got %#v", territoryData["id"])
			}

			resp := `{"data":{"type":"subscriptions","id":"8000000003","attributes":{"name":"Monthly","productId":"com.example.sub.monthly"}}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(resp)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodPost && strings.Contains(req.URL.Path, "/subscriptionPrices"):
			t.Fatalf("unexpected POST request; initial pricing should use PATCH flow")
			return nil, nil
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
			"subscriptions", "pricing", "prices", "set",
			"--subscription-id", "8000000003",
			"--price-point", "PP_ID",
			"--territory", "USA",
			"--start-date", "2026-05-01",
			"--preserved",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"8000000003"`) {
		t.Fatalf("expected subscription response in stdout, got %q", stdout)
	}
}

func TestSubscriptionsPricesAdd_ExistingPriceForwardsTerritoryOverridePayload(t *testing.T) {
	setupAuth(t)
	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/relationships/prices"):
			body := `{"data":[{"type":"subscriptionPrices","id":"existing-price-1"}],"links":{}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/prices"):
			body := subscriptionPriceListFixture("different-pp", "NOR", `{"startDate":"2026-05-01","preserved":true}`)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
			var payload map[string]any
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("failed to decode post payload: %v", err)
			}

			data, ok := payload["data"].(map[string]any)
			if !ok {
				t.Fatalf("expected data object, got %#v", payload["data"])
			}
			if got := data["type"]; got != "subscriptionPrices" {
				t.Fatalf("expected type subscriptionPrices, got %#v", got)
			}

			attrs, ok := data["attributes"].(map[string]any)
			if !ok {
				t.Fatalf("expected attributes object, got %#v", data["attributes"])
			}
			if attrs["startDate"] != "2026-05-01" {
				t.Fatalf("expected startDate 2026-05-01, got %#v", attrs["startDate"])
			}
			if attrs["preserveCurrentPrice"] != true {
				t.Fatalf("expected preserveCurrentPrice true, got %#v", attrs["preserveCurrentPrice"])
			}

			relationships, ok := data["relationships"].(map[string]any)
			if !ok {
				t.Fatalf("expected relationships object, got %#v", data["relationships"])
			}
			subscriptionRelationship, ok := relationships["subscription"].(map[string]any)
			if !ok {
				t.Fatalf("expected subscription relationship object, got %#v", relationships["subscription"])
			}
			subscription, ok := subscriptionRelationship["data"].(map[string]any)
			if !ok {
				t.Fatalf("expected subscription relationship data object, got %#v", subscriptionRelationship["data"])
			}
			if subscription["id"] != "8000000003" {
				t.Fatalf("expected subscription id 8000000003, got %#v", subscription["id"])
			}
			pricePointRelationship, ok := relationships["subscriptionPricePoint"].(map[string]any)
			if !ok {
				t.Fatalf("expected subscriptionPricePoint relationship object, got %#v", relationships["subscriptionPricePoint"])
			}
			pricePoint, ok := pricePointRelationship["data"].(map[string]any)
			if !ok {
				t.Fatalf("expected subscriptionPricePoint relationship data object, got %#v", pricePointRelationship["data"])
			}
			if pricePoint["id"] != "PP_ID" {
				t.Fatalf("expected price point PP_ID, got %#v", pricePoint["id"])
			}
			territoryRelationship, ok := relationships["territory"].(map[string]any)
			if !ok {
				t.Fatalf("expected territory relationship object, got %#v", relationships["territory"])
			}
			territory, ok := territoryRelationship["data"].(map[string]any)
			if !ok {
				t.Fatalf("expected territory relationship data object, got %#v", territoryRelationship["data"])
			}
			if territory["id"] != "NOR" {
				t.Fatalf("expected territory NOR, got %#v", territory["id"])
			}

			return &http.Response{
				StatusCode: http.StatusCreated,
				Body: io.NopCloser(strings.NewReader(
					`{"data":{"type":"subscriptionPrices","id":"sub-price-1","attributes":{"startDate":"2026-05-01","preserved":true}}}`,
				)),
				Header: http.Header{"Content-Type": []string{"application/json"}},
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
			"subscriptions", "pricing", "prices", "set",
			"--subscription-id", "8000000003",
			"--price-point", "PP_ID",
			"--territory", "Norway",
			"--start-date", "2026-05-01",
			"--preserved",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"sub-price-1"`) {
		t.Fatalf("expected subscription price response in stdout, got %q", stdout)
	}
}

func TestSubscriptionsPricesAdd_ExistingPriceMatchesEffectiveDate(t *testing.T) {
	type pricePage struct{ point, attrs string }
	for _, tc := range []struct {
		name              string
		pages             []pricePage
		missingTerritory  bool
		omitTerritory     bool
		resolvePricePoint bool
		args              []string
		wantID            string
		wantPosts         int
		wantError         string
	}{
		{name: "explicit date", pages: []pricePage{{"PP_ID", `{"startDate":"2026-05-01","preserved":true}`}}, args: []string{"--start-date", "2026-05-01", "--preserved"}, wantID: "existing-price-1"},
		{name: "active dated price", pages: []pricePage{{"PP_ID", `{"startDate":"2026-09-30"}`}}, wantID: "existing-price-1"},
		{name: "superseded undated price on later page is inconclusive", pages: []pricePage{{"PP_ID", ""}, {"PP_OTHER", `{"startDate":"2026-09-30"}`}}, wantError: "ambiguous current prices"},
		{name: "superseded dated price on later page", pages: []pricePage{{"PP_ID", `{"startDate":"2026-09-01"}`}, {"PP_OTHER", `{"startDate":"2026-09-30"}`}}, wantID: "created-price", wantPosts: 1},
		{name: "future price on Pacific date", pages: []pricePage{{"PP_ID", `{"startDate":"2026-10-01"}`}}, wantID: "created-price", wantPosts: 1},
		{name: "active match on later page without territory flag", pages: []pricePage{{"PP_ID", `{"startDate":"2026-10-01"}`}, {"PP_ID", `{"startDate":"2026-09-30"}`}}, omitTerritory: true, wantID: "existing-price-2"},
		{name: "other plan with missing territory", pages: []pricePage{{"PP_ID", ""}, {"PP_OTHER", `{"startDate":"2026-09-30","planType":"MONTHLY"}`}}, missingTerritory: true, wantID: "existing-price-1"},
		{name: "future price with missing territory", pages: []pricePage{{"PP_ID", ""}, {"PP_OTHER", `{"startDate":"2026-10-01"}`}}, missingTerritory: true, wantID: "existing-price-1"},
		{name: "unpreserved current price wins date tie", pages: []pricePage{{"PP_ID", `{"startDate":"2026-09-30"}`}, {"PP_OTHER", `{"startDate":"2026-09-30","preserved":true}`}}, wantID: "existing-price-1"},
		{name: "same current price preservation cohort", pages: []pricePage{{"PP_ID", `{"preserved":true}`}, {"PP_ID", `{"preserved":false}`}}, args: []string{"--preserved"}, wantID: "existing-price-1"},
		{name: "preserved cohort is not the current point", pages: []pricePage{{"PP_ID", `{"preserved":true}`}, {"PP_OTHER", `{"preserved":false}`}}, args: []string{"--preserved"}, wantID: "created-price", wantPosts: 1},
		{name: "preserved cohort with dated current stays conclusive", pages: []pricePage{{"PP_OTHER", `{"preserved":true}`}, {"PP_ID", `{"startDate":"2026-09-30"}`}}, wantID: "existing-price-2"},
		{name: "older preservation cohort is superseded", pages: []pricePage{{"PP_ID", `{"preserved":true}`}, {"PP_ID", `{"startDate":"2026-09-30","preserved":false}`}}, args: []string{"--preserved"}, wantID: "created-price", wantPosts: 1},
		{name: "undated price after dated price is inconclusive", pages: []pricePage{{"PP_OLD", ``}, {"PP_ID", `{"startDate":"2026-09-30"}`}, {"PP_NEW", ``}}, wantError: "ambiguous current prices"},
		{name: "undated price ambiguity is independent of page order", pages: []pricePage{{"PP_NEW", ``}, {"PP_ID", `{"startDate":"2026-09-30"}`}, {"PP_OLD", ``}}, wantError: "ambiguous current prices"},
		{name: "undated price ambiguity survives dated page last", pages: []pricePage{{"PP_NEW", ``}, {"PP_OLD", ``}, {"PP_ID", `{"startDate":"2026-09-30"}`}}, wantError: "ambiguous current prices"},
		{name: "coordinator_dated_A_then_B_then_undated_A", pages: []pricePage{{"PP_ID", `{"startDate":"2026-09-01"}`}, {"PP_OTHER", `{"startDate":"2026-09-30"}`}, {"PP_ID", ``}}, wantError: "ambiguous current prices"},
		{name: "coordinator_same_rows_undated_first", pages: []pricePage{{"PP_ID", ``}, {"PP_ID", `{"startDate":"2026-09-01"}`}, {"PP_OTHER", `{"startDate":"2026-09-30"}`}}, wantError: "ambiguous current prices"},
		{name: "single undated target with dated history is inconclusive", pages: []pricePage{{"PP_OTHER", `{"startDate":"2026-09-30"}`}, {"PP_ID", ``}}, wantError: "ambiguous current prices"},
		{name: "undated ambiguity resolves an omitted target territory", pages: []pricePage{{"PP_OTHER", ``}, {"PP_DATED", `{"startDate":"2026-09-30"}`}}, omitTerritory: true, resolvePricePoint: true, wantError: "ambiguous current prices"},
		{name: "conflicting current prices", pages: []pricePage{{"PP_ID", `{"startDate":"2026-09-30"}`}, {"PP_OTHER", `{"startDate":"2026-09-30"}`}}, wantError: "ambiguous current prices"},
		{name: "historical conflict is superseded", pages: []pricePage{{"PP_ID", `{"startDate":"2026-09-01"}`}, {"PP_OTHER", `{"startDate":"2026-09-01"}`}, {"PP_ID", `{"startDate":"2026-09-30"}`}}, wantID: "existing-price-3"},
		{name: "active price missing territory", pages: []pricePage{{"PP_ID", ""}, {"PP_OTHER", `{"startDate":"2026-09-30"}`}}, missingTerritory: true, wantError: "unverified territory"},
		{name: "invalid start date", pages: []pricePage{{"PP_ID", `{"startDate":"not-a-date"}`}}, wantError: "invalid start date"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			// The pricing date is still September 30 in US Pacific time.
			t.Cleanup(setRootNow(func() time.Time { return time.Date(2026, 10, 1, 0, 30, 0, 0, time.UTC) }))
			originalTransport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = originalTransport })
			fixture := handlertest.New(t)
			posts, priceReads := 0, 0
			http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/relationships/prices"):
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"existing-price-1"}],"links":{}}`), nil
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPricePoints/PP_ID":
					if !tc.resolvePricePoint {
						return nil, fixture.Errorf("unexpected price point lookup")
					}
					return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"subscriptionPricePoints","id":"PP_ID","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}},"links":{}}`), nil
				case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/prices"):
					pageIndex := priceReads
					priceReads++
					query := req.URL.Query()
					wantTerritory := "USA"
					if tc.omitTerritory {
						wantTerritory = ""
					}
					if query.Get("filter[territory]") != wantTerritory || query.Get("include") != "subscriptionPricePoint,territory,additionalPriceTiers" || pageIndex >= len(tc.pages) {
						return nil, fixture.Errorf("unexpected price request %d: %s", priceReads, req.URL.RawQuery)
					}
					page := tc.pages[pageIndex]
					territory := "USA"
					if tc.missingTerritory && pageIndex == len(tc.pages)-1 {
						territory = ""
					}
					body := strings.Replace(subscriptionPriceListFixture(page.point, territory, page.attrs), "existing-price-1", fmt.Sprintf("existing-price-%d", priceReads), 1)
					if pageIndex < len(tc.pages)-1 {
						body = strings.Replace(body, `"next":""`, fmt.Sprintf(`"next":"/v1/subscriptions/8000000003/prices?cursor=%d"`, priceReads), 1)
					}
					return jsonHTTPResponse(http.StatusOK, body), nil
				case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionPrices":
					posts++
					var payload asc.SubscriptionPriceCreateRequest
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
						return nil, fixture.Errorf("decode price write: %w", err)
					}
					if payload.Data.Relationships.SubscriptionPricePoint.Data.ID != "PP_ID" || payload.Data.Relationships.Territory.Data.ID != "USA" || (payload.Data.Attributes != nil && payload.Data.Attributes.StartDate != "") {
						return nil, fixture.Errorf("unexpected immediate price payload: %+v", payload)
					}
					return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"created-price","attributes":{}}}`), nil
				default:
					return nil, fixture.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
				}
			})

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)
			args := []string{"subscriptions", "pricing", "prices", "set", "--subscription-id", "8000000003", "--price-point", "PP_ID"}
			if !tc.omitTerritory {
				args = append(args, "--territory", "USA")
			}
			args = append(args, tc.args...)
			var runErr error
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse(args); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				runErr = root.Run(context.Background())
			})
			if tc.wantError != "" {
				if runErr == nil || !strings.Contains(runErr.Error(), tc.wantError) || stdout != "" || posts != 0 || priceReads != len(tc.pages) {
					t.Fatalf("expected %q without writes: err=%v stdout=%q posts=%d reads=%d", tc.wantError, runErr, stdout, posts, priceReads)
				}
				if tc.wantError == "ambiguous current prices" {
					hint := shared.JSONRecoveryHint(runErr)
					if !strings.Contains(hint, "asc subscriptions pricing prices list --subscription-id SUBSCRIPTION_ID --territory TERRITORY --paginate") ||
						!strings.Contains(hint, "before changing prices") || strings.Contains(hint, "8000000003") || strings.Contains(hint, "PP_ID") {
						t.Fatalf("missing safe price schedule recovery %q", hint)
					}
					if diagnostic, _ := shared.DiagnosticFromError(runErr); diagnostic.Code != shared.DiagnosticStateNotReady {
						t.Fatalf("diagnostic = %+v, want %s", diagnostic, shared.DiagnosticStateNotReady)
					}
				}
				return
			}
			if runErr != nil {
				t.Fatalf("run error: %v", runErr)
			}
			var result asc.SubscriptionPriceResponse
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("decode price response: %v", err)
			}
			if posts != tc.wantPosts || priceReads != len(tc.pages) || result.Data.ID != tc.wantID || stderr != "" {
				t.Fatalf("posts=%d reads=%d result=%+v stderr=%q; want posts=%d reads=%d id=%s", posts, priceReads, result.Data, stderr, tc.wantPosts, len(tc.pages), tc.wantID)
			}
		})
	}
}

func TestSubscriptionsPricesAdd_ForceResavesCompletePriceMatrix(t *testing.T) {
	setupAuth(t)
	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	var patched bool
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/relationships/prices"):
			body := `{"data":[{"type":"subscriptionPrices","id":"existing-price-1"}],"links":{}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/prices"):
			body := subscriptionPriceListFixture("PP_ID", "USA", `{"planType":"UPFRONT"}`)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPriceTiers":
			if req.URL.Query().Get("filter[subscription]") != "8000000003" || req.URL.Query().Get("limit") != "1" {
				t.Fatalf("volume tiers query = %s", req.URL.RawQuery)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"data":[],"links":{}}`)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionPricePoints/PP_ID/equalizations":
			body := `{"data":[{"type":"subscriptionPricePoints","id":"PP_CAN","attributes":{"customerPrice":"1.49"},"relationships":{"territory":{"data":{"type":"territories","id":"CAN"}}}}],"links":{}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/subscriptions/8000000003":
			patched = true
			var payload asc.SubscriptionUpdateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode price matrix payload: %v", err)
			}
			if len(payload.Included) != 2 {
				t.Fatalf("expected complete two-territory matrix, got %+v", payload.Included)
			}
			body := `{"data":{"type":"subscriptions","id":"8000000003","attributes":{"state":"READY_TO_SUBMIT"}}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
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
			"subscriptions", "pricing", "prices", "set",
			"--subscription-id", "8000000003",
			"--price-point", "PP_ID",
			"--territory", "USA",
			"--force",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !patched {
		t.Fatal("expected forced atomic price matrix PATCH")
	}
	if !strings.Contains(stdout, `"id":"8000000003"`) {
		t.Fatalf("expected updated subscription response in stdout, got %q", stdout)
	}
}

// --force rebuilds the prices of every territory only when the selected price
// already exists. Any other run writes one territory and has to say so.
func TestSubscriptionsPricesAdd_ForceNamesTheOneTerritoryItWrote(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/subscriptions/8000000003/relationships/prices"), asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionPrices","id":"existing-price-1"}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptions/8000000003/relationships/prices"}}`))
	reg.Register(asctest.GET("/v1/subscriptions/8000000003/prices", "filter[territory]=FRA", "include=subscriptionPricePoint,territory,additionalPriceTiers", "limit=200"), asctest.JSON(http.StatusOK, subscriptionPriceListFixture("PP_OLD", "FRA", "")))
	reg.Register(asctest.POST("/v1/subscriptionPrices"), asctest.JSON(http.StatusCreated, `{"data":{"type":"subscriptionPrices","id":"new-price","attributes":{}},"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptionPrices/new-price"}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "subscriptions", "pricing", "prices", "set", "--subscription-id", "8000000003", "--price-point", "PP_NEW", "--territory", "France", "--force")
	if err != nil || !strings.Contains(stdout, `"id":"new-price"`) {
		t.Fatalf("stdout = %q, stderr = %q, err = %v", stdout, stderr, err)
	}
	if !strings.Contains(stderr, "Note: only the price in FRA is set. --force re-saves the prices of every territory only when") {
		t.Fatalf("stderr = %q, want a note that only FRA was written", stderr)
	}
}

func TestSubscriptionsPricesAdd_ForceRejectsInvalidBoolean(t *testing.T) {
	assertUsageExit(t, []string{
		"subscriptions", "pricing", "prices", "set",
		"--subscription-id", "8000000003",
		"--price-point", "PP_ID",
		"--force=maybe",
	}, `invalid boolean value "maybe" for --force`)
}

func TestSubscriptionsPricesAddRefreshesContextAfterTierResolution(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_TIMEOUT", "80ms")
	setPriceReplayRetryOptions(t)
	t.Setenv("ASC_TIMEOUT_SECONDS", "")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	writes := 0
	var relationshipDeadlineRemaining time.Duration
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if writes > 0 || req.Method == http.MethodPost {
			if err := delayPriceRetryRequest(req); err != nil {
				return nil, err
			}
		}
		switch {
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/subscriptions/8000000003/pricePoints"):
			time.Sleep(60 * time.Millisecond)
			body := `{
				"data":[
					{"type":"subscriptionPricePoints","id":"sub-pp-1","attributes":{"customerPrice":"0.99","proceeds":"0.70"}},
					{"type":"subscriptionPricePoints","id":"sub-pp-2","attributes":{"customerPrice":"1.99","proceeds":"1.40"}}
				],
				"links":{"next":""}
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/relationships/prices"):
			deadline, ok := req.Context().Deadline()
			if !ok {
				t.Error("expected prices relationship request to carry a timeout deadline")
				return nil, errors.New("test transport assertion failed")
			}
			relationshipDeadlineRemaining = time.Until(deadline)
			if relationshipDeadlineRemaining < 35*time.Millisecond {
				t.Errorf("expected fresh prices context after tier resolution, got only %v remaining", relationshipDeadlineRemaining)
				return nil, errors.New("test transport assertion failed")
			}

			body := `{"data":[{"type":"subscriptionPrices","id":"existing-price-1"}],"links":{}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/prices"):
			resp := subscriptionPriceListFixture("sub-pp-1", "USA", "")
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(resp)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodPost && strings.Contains(req.URL.Path, "/subscriptionPrices"):
			writes++
			if writes == 1 {
				return jsonHTTPResponse(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED"}]}`), nil
			}
			resp := `{"data":{"type":"subscriptionPrices","id":"sub-price-1","attributes":{}}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(resp)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
			return nil, errors.New("unexpected test transport request")
		}
	})

	t.Setenv("HOME", t.TempDir())
	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"subscriptions", "pricing", "prices", "set",
			"--subscription-id", "8000000003",
			"--tier", "2",
			"--territory", "USA",
			"--refresh",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		var runErr error
		synctest.Test(t, func(*testing.T) { runErr = root.Run(context.Background()) })
		if err := runErr; err != nil {
			t.Fatalf("run error: %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if relationshipDeadlineRemaining == 0 {
		t.Fatal("expected relationship request to run")
	}
	if writes != 2 || !strings.Contains(stdout, `"id":"sub-price-1"`) {
		t.Fatalf("expected create output, got %q", stdout)
	}
}
