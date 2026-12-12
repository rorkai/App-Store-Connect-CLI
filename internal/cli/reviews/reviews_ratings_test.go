package reviews

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/itunes"
)

func TestRatingsAllRenewsCountryOperationDeadlines(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", time.Hour.String())

	type observedRequest struct {
		kind     string
		country  string
		deadline time.Time
	}

	var (
		mu                 sync.Mutex
		observed           []observedRequest
		countryLookupCount int
	)
	record := func(req *http.Request, kind, country string) int {
		t.Helper()
		deadline, ok := req.Context().Deadline()
		if !ok {
			t.Errorf("%s request for %q has no deadline", kind, country)
		}

		mu.Lock()
		defer mu.Unlock()
		observed = append(observed, observedRequest{kind: kind, country: country, deadline: deadline})
		if kind == "country lookup" {
			countryLookupCount++
			return countryLookupCount
		}
		return 0
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.URL.Path == "/lookup" && req.URL.Query().Get("bundleId") != "":
			time.Sleep(5 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"resultCount":1,"results":[{"trackId":123,"trackName":"Deadline App","bundleId":"com.example.deadlines"}]}`)
		case req.URL.Path == "/lookup":
			mu.Lock()
			lookupNumber := countryLookupCount
			mu.Unlock()
			if lookupNumber == 1 {
				time.Sleep(5 * time.Millisecond)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"resultCount":1,"results":[{"trackId":123,"trackName":"Deadline App","averageUserRating":4.5,"userRatingCount":10}]}`)
		case strings.Contains(req.URL.Path, "/customer-reviews/id123"):
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<span class="total">10</span>`)
		default:
			http.NotFound(w, req)
		}
	})

	httpClient := &http.Client{Transport: reviewRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == "/lookup" && req.URL.Query().Get("bundleId") != "":
			record(req, "app resolution", req.URL.Query().Get("country"))
		case req.URL.Path == "/lookup":
			record(req, "country lookup", req.URL.Query().Get("country"))
		case strings.Contains(req.URL.Path, "/customer-reviews/id123"):
			parts := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
			country := ""
			if len(parts) > 0 {
				country = parts[0]
			}
			record(req, "histogram", country)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response.Result(), nil
	})}
	client := &itunes.Client{BaseURL: "https://itunes.apple.com", HTTPClient: httpClient}
	d, _, _ := newReviewTestDeps(nil)

	var runErr error
	synctest.Test(t, func(*testing.T) {
		runErr = executeRatingsWithClient(context.Background(), d, client, "com.example.deadlines", "us", true, 1, "json", false)
	})
	if runErr != nil {
		t.Fatalf("executeRatingsWithClient() error: %v", runErr)
	}

	mu.Lock()
	requests := append([]observedRequest(nil), observed...)
	mu.Unlock()

	var resolution observedRequest
	var countryLookups []observedRequest
	// Countries without a storefront ID send no histogram request, so compare
	// the first histogram with its own country's lookup, whichever country that is.
	var firstHistogram observedRequest
	lookupDeadlines := make(map[string]time.Time)
	for _, request := range requests {
		switch request.kind {
		case "app resolution":
			resolution = request
		case "country lookup":
			countryLookups = append(countryLookups, request)
			lookupDeadlines[request.country] = request.deadline
		case "histogram":
			if firstHistogram.deadline.IsZero() {
				firstHistogram = request
			}
		}
	}
	if resolution.deadline.IsZero() || len(countryLookups) < 2 || firstHistogram.deadline.IsZero() {
		t.Fatalf("missing deadline observations: resolution=%v lookups=%d histogram=%v", resolution, len(countryLookups), firstHistogram)
	}
	if gap := countryLookups[0].deadline.Sub(resolution.deadline); gap != 5*time.Millisecond {
		t.Fatalf("first country deadline = %s, want 5ms later than app resolution deadline %s", countryLookups[0].deadline, resolution.deadline)
	}
	if gap := countryLookups[1].deadline.Sub(countryLookups[0].deadline); gap != 5*time.Millisecond {
		t.Fatalf("second country deadline = %s, want 5ms later than first country deadline %s", countryLookups[1].deadline, countryLookups[0].deadline)
	}
	if want := lookupDeadlines[firstHistogram.country]; !firstHistogram.deadline.Equal(want) {
		t.Fatalf("%s histogram deadline = %s, want country operation deadline %s", firstHistogram.country, firstHistogram.deadline, want)
	}
}

func TestRatingsAllDeadlineDoesNotPrintSuccessOutput(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "1ns")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"resultCount":1,"results":[{"trackId":123,"trackName":"Deadline App","averageUserRating":4.5,"userRatingCount":10}]}`)
	}))
	defer server.Close()

	client := &itunes.Client{BaseURL: server.URL, HTTPClient: server.Client()}
	d, stdout, _ := newReviewTestDeps(nil)
	commandErr := executeRatingsWithClient(context.Background(), d, client, "123", "us", true, 1, "json", false)
	output := stdout.String()

	if !errors.Is(commandErr, context.DeadlineExceeded) {
		t.Fatalf("executeRatingsWithClient() error = %v, want context.DeadlineExceeded", commandErr)
	}
	if len(output) != 0 {
		t.Fatalf("stdout = %q, want no success output", output)
	}
}

func TestNormalizeRatingsOutput(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		pretty     bool
		wantFormat string
		wantErr    string
	}{
		{name: "default json", input: "", pretty: false, wantFormat: "json"},
		{name: "markdown alias md", input: "md", pretty: false, wantFormat: "markdown"},
		{name: "trim and lowercase", input: "  TABLE  ", pretty: false, wantFormat: "table"},
		{name: "pretty table rejected", input: "table", pretty: true, wantErr: "--pretty is only valid with JSON output"},
		{name: "unsupported format rejected", input: "yaml", pretty: false, wantErr: `(got "yaml")`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeRatingsOutput(tc.input, tc.pretty)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.wantFormat {
				t.Fatalf("expected format %q, got %q", tc.wantFormat, got)
			}
		})
	}
}

func TestUniqueExactRatingsAppMatch(t *testing.T) {
	results := []itunes.SearchResult{
		{AppID: 123, Name: "Alpha", BundleID: "com.example.alpha"},
		{AppID: 456, Name: "Alpha", BundleID: "com.example.alpha.pro"},
	}

	if got, ok := uniqueExactRatingsAppMatch(results, "com.example.alpha", func(result itunes.SearchResult) string {
		return result.BundleID
	}); !ok || got != "123" {
		t.Fatalf("bundle match = %q, %v; want 123, true", got, ok)
	}

	if got, ok := uniqueExactRatingsAppMatch(results, "Alpha", func(result itunes.SearchResult) string {
		return result.Name
	}); ok || got != "" {
		t.Fatalf("ambiguous name match = %q, %v; want empty, false", got, ok)
	}
}

func TestRatingsAppLookupCountryUsesDefaultForAllStorefronts(t *testing.T) {
	if got := ratingsAppLookupCountry("kz", true); got != "us" {
		t.Fatalf("ratingsAppLookupCountry(all) = %q, want us", got)
	}
	if got := ratingsAppLookupCountry("kz", false); got != "kz" {
		t.Fatalf("ratingsAppLookupCountry(single) = %q, want kz", got)
	}
}

func TestResolveRatingsAppIDLooksUpTrimmedBundleWithHttptest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/lookup" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("bundleId"); got != "com.example.alpha" {
			t.Fatalf("expected trimmed lookup bundleId com.example.alpha, got %q", got)
		}
		if got := r.URL.Query().Get("country"); got != "us" {
			t.Fatalf("expected lookup country=us, got %q", got)
		}
		if got := r.URL.Query().Get("entity"); got != "software" {
			t.Fatalf("expected entity=software, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"resultCount":1,"results":[{"trackId":123,"trackName":"Alpha","bundleId":"com.example.alpha"}]}`)
	}))
	defer server.Close()

	client := &itunes.Client{BaseURL: server.URL, HTTPClient: server.Client()}
	got, err := resolveRatingsAppID(context.Background(), client, "  com.example.alpha  ", "us")
	if err != nil {
		t.Fatalf("resolveRatingsAppID() error: %v", err)
	}
	if got != "123" {
		t.Fatalf("resolveRatingsAppID() = %q, want 123", got)
	}
}

func TestResolveRatingsAppIDHidesBundleLookupFailureDetails(t *testing.T) {
	// The public client retries 5xx replies; this test asserts the terminal
	// failure, so keep it on the single-attempt path.
	t.Setenv("ASC_MAX_RETRIES", "0")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/lookup" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		http.Error(w, "backend leaked com.example.secret", http.StatusInternalServerError)
	}))
	defer server.Close()

	client := &itunes.Client{BaseURL: server.URL, HTTPClient: server.Client()}
	_, err := resolveRatingsAppID(context.Background(), client, "com.example.secret", "us")
	if err == nil {
		t.Fatal("expected lookup failure")
	}
	const wantError = "could not resolve --app by bundle ID; pass a numeric App Store ID or try again later"
	if err.Error() != wantError {
		t.Fatalf("error = %q, want %q", err, wantError)
	}
	if strings.Contains(err.Error(), "com.example.secret") || strings.Contains(err.Error(), "backend leaked") {
		t.Fatalf("expected generic lookup error, got %q", err.Error())
	}
	var statusError interface{ HTTPStatusCode() int }
	if !errors.As(err, &statusError) {
		t.Fatalf("error %T does not retain HTTP status", err)
	}
	if got := statusError.HTTPStatusCode(); got != http.StatusInternalServerError {
		t.Fatalf("HTTPStatusCode() = %d, want %d", got, http.StatusInternalServerError)
	}
}

func TestExecuteRatingsRetainsPublicHTTPStatus(t *testing.T) {
	// The public client retries 503 replies; this test asserts the terminal
	// failure, so keep it on the single-attempt path.
	t.Setenv("ASC_MAX_RETRIES", "0")

	tests := []struct {
		name      string
		app       string
		all       bool
		wantError string
	}{
		{
			name:      "bundle ID resolution",
			app:       "com.example.secret",
			wantError: "reviews ratings: could not resolve --app by bundle ID; pass a numeric App Store ID or try again later",
		},
		{
			name:      "all storefronts",
			app:       "123",
			all:       true,
			wantError: "reviews ratings: could not determine storefront availability for app 123: lookup request returned status 503",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer server.Close()

			client := &itunes.Client{BaseURL: server.URL, HTTPClient: server.Client()}
			d, _, _ := newReviewTestDeps(nil)
			err := executeRatingsWithClient(
				context.Background(),
				d,
				client,
				test.app,
				"us",
				test.all,
				5,
				"json",
				false,
			)
			if err == nil {
				t.Fatal("expected request failure")
			}
			if err.Error() != test.wantError {
				t.Fatalf("error = %q, want %q", err, test.wantError)
			}
			var statusError interface{ HTTPStatusCode() int }
			if !errors.As(err, &statusError) {
				t.Fatalf("error %T does not retain HTTP status", err)
			}
			if got := statusError.HTTPStatusCode(); got != http.StatusServiceUnavailable {
				t.Fatalf("HTTPStatusCode() = %d, want %d", got, http.StatusServiceUnavailable)
			}
		})
	}
}

func TestResolveRatingsAppIDSearchesBeyondFirstTenForExactName(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("term"); got != "Alpha" {
			t.Fatalf("expected search term Alpha, got %q", got)
		}
		if got := r.URL.Query().Get("limit"); got != strconv.Itoa(ratingsAppSearchLimit) {
			t.Fatalf("expected search limit=%d, got %q", ratingsAppSearchLimit, got)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"resultCount":11,"results":[
			{"trackId":1,"trackName":"Alpha Notes 1","bundleId":"com.example.alpha1"},
			{"trackId":2,"trackName":"Alpha Notes 2","bundleId":"com.example.alpha2"},
			{"trackId":3,"trackName":"Alpha Notes 3","bundleId":"com.example.alpha3"},
			{"trackId":4,"trackName":"Alpha Notes 4","bundleId":"com.example.alpha4"},
			{"trackId":5,"trackName":"Alpha Notes 5","bundleId":"com.example.alpha5"},
			{"trackId":6,"trackName":"Alpha Notes 6","bundleId":"com.example.alpha6"},
			{"trackId":7,"trackName":"Alpha Notes 7","bundleId":"com.example.alpha7"},
			{"trackId":8,"trackName":"Alpha Notes 8","bundleId":"com.example.alpha8"},
			{"trackId":9,"trackName":"Alpha Notes 9","bundleId":"com.example.alpha9"},
			{"trackId":10,"trackName":"Alpha Notes 10","bundleId":"com.example.alpha10"},
			{"trackId":123,"trackName":"Alpha","bundleId":"com.example.alpha"}
		]}`)
	}))
	defer server.Close()

	client := &itunes.Client{BaseURL: server.URL, HTTPClient: server.Client()}
	got, err := resolveRatingsAppID(context.Background(), client, "Alpha", "us")
	if err != nil {
		t.Fatalf("resolveRatingsAppID() error: %v", err)
	}
	if got != "123" {
		t.Fatalf("resolveRatingsAppID() = %q, want 123", got)
	}
}

func TestPrintRatingsSanitizesUntrustedFields(t *testing.T) {
	var out bytes.Buffer
	d := &shared.Deps{IO: &shared.IO{Out: &out, ErrOut: io.Discard}}
	r := &itunes.AppRatings{
		AppID:         123,
		AppName:       "Evil\x1b]0;pwn\x07\U000E0001App",
		Country:       "US\u202e",
		AverageRating: 4.5,
		RatingCount:   10,
	}
	if err := printRatingsTable(d, r); err != nil {
		t.Fatalf("printRatingsTable() error: %v", err)
	}
	if err := printRatingsMarkdown(d, r); err != nil {
		t.Fatalf("printRatingsMarkdown() error: %v", err)
	}
	rendered := out.String()
	for _, forbidden := range []string{"\x1b", "\x07", "\U000E0001", "\u202e"} {
		if strings.Contains(rendered, forbidden) {
			t.Fatalf("ratings output left %q in %q", forbidden, rendered)
		}
	}
}
