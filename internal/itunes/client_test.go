package itunes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestGetRatings_Success(t *testing.T) {
	// Mock iTunes Lookup API response
	lookupResponse := `{
		"resultCount": 1,
		"results": [{
			"trackId": 1479784361,
			"trackName": "Gradient Match Game: Descent",
			"averageUserRating": 4.75,
			"userRatingCount": 71,
			"averageUserRatingForCurrentVersion": 4.75,
			"userRatingCountForCurrentVersion": 71
		}]
	}`

	// Mock histogram HTML response
	histogramHTML := `
		<div class="ratings-histogram">
			<div class="vote"><span class="total">61</span></div>
			<div class="vote"><span class="total">6</span></div>
			<div class="vote"><span class="total">1</span></div>
			<div class="vote"><span class="total">2</span></div>
			<div class="vote"><span class="total">1</span></div>
		</div>
	`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/lookup" {
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, lookupResponse)
			return
		}
		if r.URL.Path == "/us/customer-reviews/id1479784361" {
			w.Header().Set("Content-Type", "text/html")
			writeBody(t, w, histogramHTML)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	// Create client that uses our test server
	client := &Client{
		HTTPClient: &http.Client{
			Transport: &testTransport{
				baseURL: server.URL,
			},
		},
	}

	ratings, err := client.GetRatings(context.Background(), "1479784361", "us")
	if err != nil {
		t.Fatalf("GetRatings() error: %v", err)
	}

	if ratings.AppID != 1479784361 {
		t.Errorf("AppID = %d, want 1479784361", ratings.AppID)
	}
	if ratings.AppName != "Gradient Match Game: Descent" {
		t.Errorf("AppName = %q, want %q", ratings.AppName, "Gradient Match Game: Descent")
	}
	if ratings.AverageRating != 4.75 {
		t.Errorf("AverageRating = %f, want 4.75", ratings.AverageRating)
	}
	if ratings.RatingCount != 71 {
		t.Errorf("RatingCount = %d, want 71", ratings.RatingCount)
	}
	if ratings.Country != "US" {
		t.Errorf("Country = %q, want %q", ratings.Country, "US")
	}

	// Check histogram
	if ratings.Histogram[5] != 61 {
		t.Errorf("Histogram[5] = %d, want 61", ratings.Histogram[5])
	}
	if ratings.Histogram[4] != 6 {
		t.Errorf("Histogram[4] = %d, want 6", ratings.Histogram[4])
	}
	if ratings.Histogram[1] != 1 {
		t.Errorf("Histogram[1] = %d, want 1", ratings.Histogram[1])
	}
}

func TestGetRatings_HistogramWithCommas(t *testing.T) {
	lookupResponse := `{
		"resultCount": 1,
		"results": [{
			"trackId": 123,
			"trackName": "Comma App",
			"averageUserRating": 4.0,
			"userRatingCount": 100
		}]
	}`

	histogramHTML := `
		<div class="ratings-histogram">
			<div class="vote"><span class="total">1,234</span></div>
			<div class="vote"><span class="total">567</span></div>
			<div class="vote"><span class="total">89</span></div>
			<div class="vote"><span class="total">12</span></div>
			<div class="vote"><span class="total">3</span></div>
		</div>
	`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/lookup" {
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, lookupResponse)
			return
		}
		if r.URL.Path == "/us/customer-reviews/id123" {
			w.Header().Set("Content-Type", "text/html")
			writeBody(t, w, histogramHTML)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	client := &Client{
		HTTPClient: &http.Client{
			Transport: &testTransport{baseURL: server.URL},
		},
	}

	ratings, err := client.GetRatings(context.Background(), "123", "us")
	if err != nil {
		t.Fatalf("GetRatings() error: %v", err)
	}

	if ratings.Histogram[5] != 1234 {
		t.Errorf("Histogram[5] = %d, want 1234", ratings.Histogram[5])
	}
	if ratings.Histogram[1] != 3 {
		t.Errorf("Histogram[1] = %d, want 3", ratings.Histogram[1])
	}
}

func TestGetRatings_NotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeBody(t, w, `{"resultCount": 0, "results": []}`)
	}))
	defer server.Close()

	client := &Client{
		HTTPClient: &http.Client{
			Transport: &testTransport{baseURL: server.URL},
		},
	}

	_, err := client.GetRatings(context.Background(), "999999999", "us")
	if err == nil {
		t.Fatal("expected error for not found app, got nil")
	}
}

func TestGetRatings_HistogramFailureIsNonFatal(t *testing.T) {
	lookupResponse := `{
		"resultCount": 1,
		"results": [{
			"trackId": 123,
			"trackName": "Histogram Down",
			"averageUserRating": 4.0,
			"userRatingCount": 10
		}]
	}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/lookup" {
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, lookupResponse)
			return
		}
		if r.URL.Path == "/us/customer-reviews/id123" {
			http.Error(w, "unavailable", http.StatusInternalServerError)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	client := &Client{
		HTTPClient: &http.Client{
			Transport: &testTransport{baseURL: server.URL},
		},
	}

	ratings, err := client.GetRatings(context.Background(), "123", "us")
	if err != nil {
		t.Fatalf("GetRatings() error: %v", err)
	}
	if len(ratings.Histogram) != 0 {
		t.Fatalf("expected empty histogram on failure, got %v", ratings.Histogram)
	}
}

func TestGetRatings_PropagatesHistogramCancellation(t *testing.T) {
	lookupBody := `{"resultCount":1,"results":[{"trackId":123,"trackName":"Canceled Histogram","averageUserRating":4.0,"userRatingCount":10}]}`
	histogramStarted := make(chan struct{})
	client := &Client{
		BaseURL: "https://example.test",
		HTTPClient: &http.Client{Transport: ratingsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/lookup":
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(lookupBody)), Request: req}, nil
			case "/us/customer-reviews/id123":
				close(histogramStarted)
				<-req.Context().Done()
				return nil, req.Context().Err()
			default:
				return nil, fmt.Errorf("unexpected request path %s", req.URL.Path)
			}
		})},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resultCh := make(chan error, 1)
	go func() {
		_, err := client.GetRatings(ctx, "123", "us")
		resultCh <- err
	}()

	select {
	case <-histogramStarted:
		cancel()
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for histogram request")
	}

	select {
	case err := <-resultCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("GetRatings() error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for GetRatings()")
	}
}

func TestGetRatings_DefaultCountry(t *testing.T) {
	lookupResponse := `{
		"resultCount": 1,
		"results": [{
			"trackId": 123,
			"trackName": "Test App",
			"averageUserRating": 4.0,
			"userRatingCount": 10
		}]
	}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeBody(t, w, lookupResponse)
	}))
	defer server.Close()

	client := &Client{
		HTTPClient: &http.Client{
			Transport: &testTransport{baseURL: server.URL},
		},
	}

	// Pass empty country - should default to "us"
	ratings, err := client.GetRatings(context.Background(), "123", "")
	if err != nil {
		t.Fatalf("GetRatings() error: %v", err)
	}

	// The returned Country field should be "US" (uppercased default)
	if ratings.Country != "US" {
		t.Errorf("Country = %q, want %q (default)", ratings.Country, "US")
	}
}

func TestGetAllRatings_Aggregation(t *testing.T) {
	// Mock responses for different countries
	responses := map[string]string{
		"us": `{"resultCount":1,"results":[{"trackId":123,"trackName":"Test App","averageUserRating":4.0,"userRatingCount":100}]}`,
		"gb": `{"resultCount":1,"results":[{"trackId":123,"trackName":"Test App","averageUserRating":5.0,"userRatingCount":50}]}`,
		"de": `{"resultCount":0,"results":[]}`, // Not available in Germany
		// Listed in Japan without ratings: no histogram request should follow.
		"jp": `{"resultCount":1,"results":[{"trackId":123,"trackName":"Test App","averageUserRating":0,"userRatingCount":0}]}`,
		// Morocco is outside the original 115 histogram countries; its rating must still count.
		"ma": `{"resultCount":1,"results":[{"trackId":123,"trackName":"Test App","averageUserRating":3.0,"userRatingCount":3}]}`,
	}

	var (
		requestsMu     sync.Mutex
		lookupCount    int
		histogramPaths []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestsMu.Lock()
		if r.URL.Path == "/lookup" {
			lookupCount++
		} else {
			histogramPaths = append(histogramPaths, r.URL.Path)
		}
		requestsMu.Unlock()
		if r.URL.Path == "/lookup" {
			country := r.URL.Query().Get("country")
			if country == "fr" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if resp, ok := responses[country]; ok {
				w.Header().Set("Content-Type", "application/json")
				writeBody(t, w, resp)
				return
			}
			// Return empty for unknown countries
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, `{"resultCount":0,"results":[]}`)
			return
		}
		// Return empty histogram
		w.Header().Set("Content-Type", "text/html")
		writeBody(t, w, `<html></html>`)
	}))
	defer server.Close()

	client := &Client{
		HTTPClient: &http.Client{
			Transport: &testTransport{baseURL: server.URL},
		},
	}

	global, err := client.GetAllRatings(context.Background(), "123", 5, context.WithCancel)
	if err != nil {
		t.Fatalf("GetAllRatings() error: %v", err)
	}

	// Should have found 3 countries (US, GB and MA)
	if global.CountryCount != 3 {
		t.Errorf("CountryCount = %d, want 3", global.CountryCount)
	}

	// Total should be 153 (100 + 50 + 3)
	if global.TotalCount != 153 {
		t.Errorf("TotalCount = %d, want 153", global.TotalCount)
	}

	expectedAvg := (4.0*100 + 5.0*50 + 3.0*3) / 153.0
	if global.AverageRating != expectedAvg {
		t.Errorf("AverageRating = %f, want %f", global.AverageRating, expectedAvg)
	}

	// Results should be sorted by count descending
	if len(global.ByCountry) != 3 {
		t.Fatalf("ByCountry length = %d, want 3", len(global.ByCountry))
	}
	if global.ByCountry[0].Country != "US" {
		t.Errorf("First country = %q, want US (highest count)", global.ByCountry[0].Country)
	}
	if global.ByCountry[1].Country != "GB" {
		t.Errorf("Second country = %q, want GB", global.ByCountry[1].Country)
	}
	if global.ByCountry[2].Country != "MA" {
		t.Errorf("Third country = %q, want MA", global.ByCountry[2].Country)
	}

	// Every storefront is looked up, but only storefronts whose lookup reports
	// ratings get a histogram request.
	if lookupCount != len(AllPublicCountries()) {
		t.Errorf("lookup requests = %d, want %d", lookupCount, len(AllPublicCountries()))
	}
	slices.Sort(histogramPaths)
	wantHistogramPaths := []string{"/gb/customer-reviews/id123", "/ma/customer-reviews/id123", "/us/customer-reviews/id123"}
	if !slices.Equal(histogramPaths, wantHistogramPaths) {
		t.Errorf("histogram requests = %v, want %v", histogramPaths, wantHistogramPaths)
	}
}

func TestGetAllRatings_InvalidWorkers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeBody(t, w, `{"resultCount":1,"results":[{"trackId":123,"trackName":"Test","averageUserRating":4.0,"userRatingCount":10}]}`)
	}))
	defer server.Close()

	client := &Client{
		HTTPClient: &http.Client{
			Transport: &testTransport{baseURL: server.URL},
		},
	}

	// Should not panic with workers < 1
	_, err := client.GetAllRatings(context.Background(), "123", 0, context.WithCancel)
	if err != nil {
		t.Logf("GetAllRatings with workers=0 returned: %v", err)
	}

	_, err = client.GetAllRatings(context.Background(), "123", -5, context.WithCancel)
	if err != nil {
		t.Logf("GetAllRatings with workers=-5 returned: %v", err)
	}
}

func TestGetAllRatings_NoRatings(t *testing.T) {
	// App exists but has no ratings in any country.
	responses := map[string]string{
		"us": `{"resultCount":1,"results":[{"trackId":123,"trackName":"Zero App","averageUserRating":0,"userRatingCount":0}]}`,
		"gb": `{"resultCount":1,"results":[{"trackId":123,"trackName":"Zero App","averageUserRating":0,"userRatingCount":0}]}`,
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/lookup" {
			country := r.URL.Query().Get("country")
			if resp, ok := responses[country]; ok {
				w.Header().Set("Content-Type", "application/json")
				writeBody(t, w, resp)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, `{"resultCount":0,"results":[]}`)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		writeBody(t, w, `<html></html>`)
	}))
	defer server.Close()

	client := &Client{
		HTTPClient: &http.Client{
			Transport: &testTransport{baseURL: server.URL},
		},
	}

	global, err := client.GetAllRatings(context.Background(), "123", 5, context.WithCancel)
	if err != nil {
		t.Fatalf("GetAllRatings() error: %v", err)
	}
	if global.AppName != "Zero App" {
		t.Fatalf("AppName = %q, want Zero App", global.AppName)
	}
	if global.TotalCount != 0 {
		t.Fatalf("TotalCount = %d, want 0", global.TotalCount)
	}
	if global.CountryCount != 0 {
		t.Fatalf("CountryCount = %d, want 0", global.CountryCount)
	}
}

func TestGetAllRatings_AllStorefrontHTTPFailuresRetainStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	client := &Client{
		HTTPClient: &http.Client{
			Transport: &testTransport{baseURL: server.URL},
		},
	}

	_, err := client.GetAllRatings(context.Background(), "123", 5, context.WithCancel)
	if err == nil {
		t.Fatal("expected all-storefront failure")
	}
	const wantError = "could not determine storefront availability for app 123: lookup request returned status 503"
	if err.Error() != wantError {
		t.Fatalf("error = %q, want %q", err, wantError)
	}
	var statusError interface{ HTTPStatusCode() int }
	if !errors.As(err, &statusError) {
		t.Fatalf("error %T does not retain HTTP status", err)
	}
	if got := statusError.HTTPStatusCode(); got != http.StatusServiceUnavailable {
		t.Fatalf("HTTPStatusCode() = %d, want %d", got, http.StatusServiceUnavailable)
	}
}

func TestGetAllRatings_PartialStorefrontFailureWithoutMatchRetainsTransportError(t *testing.T) {
	offline := errors.New("storefront offline")
	client := &Client{HTTPClient: &http.Client{Transport: ratingsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("country") == "us" {
			return nil, offline
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"resultCount":0,"results":[]}`)), Request: req}, nil
	})}}

	_, err := client.GetAllRatings(context.Background(), "123", 5, context.WithCancel)
	if !errors.Is(err, offline) || errors.Is(err, asc.ErrNotFound) {
		t.Fatalf("lookup error = %v, want the transport error instead of not found", err)
	}
}

func TestGetAllRatings_PartialStorefrontFailureWithoutMatchRetainsStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Get("country") == "us" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		writeBody(t, w, `{"resultCount":0,"results":[]}`)
	}))
	defer server.Close()

	client := &Client{HTTPClient: &http.Client{Transport: &testTransport{baseURL: server.URL}}}
	_, err := client.GetAllRatings(context.Background(), "123", 5, context.WithCancel)
	var statusError interface{ HTTPStatusCode() int }
	if !errors.As(err, &statusError) || statusError.HTTPStatusCode() != http.StatusTooManyRequests {
		t.Fatalf("lookup error = %v, want HTTP 429", err)
	}
	if !strings.Contains(err.Error(), "could not determine storefront availability for app 123") {
		t.Fatalf("lookup error = %v, want an incomplete availability diagnostic", err)
	}
}

func TestGetAllRatings_PreservesStorefrontFailureWhenFallbackOutlastsCountryDeadline(t *testing.T) {
	client := &Client{
		BaseURL: "https://example.test",
		HTTPClient: &http.Client{
			Transport: ratingsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Body:       http.NoBody,
					Request:    req,
				}, nil
			}),
		},
	}
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1s")
	t.Setenv("ASC_MAX_DELAY", "1s")

	newCountryContext := func(parent context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(parent, 50*time.Millisecond)
	}
	_, err := client.GetAllRatings(context.Background(), "123", len(AllPublicCountries()), newCountryContext)
	if err == nil {
		t.Fatal("expected all-storefront failure")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the storefront failure rather than a country deadline", err)
	}
	var statusError interface{ HTTPStatusCode() int }
	if !errors.As(err, &statusError) {
		t.Fatalf("error %T does not retain HTTP status", err)
	}
	if got := statusError.HTTPStatusCode(); got != http.StatusTooManyRequests {
		t.Fatalf("HTTPStatusCode() = %d, want %d", got, http.StatusTooManyRequests)
	}
}

func TestGetAllRatings_PreservedStorefrontFailureWinsCountryDeadline(t *testing.T) {
	client := &Client{
		BaseURL: "https://example.test",
		HTTPClient: &http.Client{
			Transport: ratingsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Body:       http.NoBody,
					Request:    req,
				}, nil
			}),
		},
	}
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1s")
	t.Setenv("ASC_MAX_DELAY", "1s")

	var countries atomic.Int32
	newCountryContext := func(parent context.Context) (context.Context, context.CancelFunc) {
		countries.Add(1)
		return context.WithDeadline(parent, time.Now().Add(-time.Second))
	}
	_, err := client.GetAllRatings(context.Background(), "123", 1, newCountryContext)
	if err == nil {
		t.Fatal("expected all-storefront failure")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the storefront failure rather than a country deadline", err)
	}
	var statusError interface{ HTTPStatusCode() int }
	if !errors.As(err, &statusError) {
		t.Fatalf("error %T does not retain HTTP status", err)
	}
	if got := statusError.HTTPStatusCode(); got != http.StatusTooManyRequests {
		t.Fatalf("HTTPStatusCode() = %d, want %d", got, http.StatusTooManyRequests)
	}
	if got := countries.Load(); got != 1 {
		t.Fatalf("country context factory called %d times, want 1 after retryable deadline cancellation", got)
	}
}

func TestGetAllRatings_NonRetryableStorefrontFailureDoesNotOverrideCountryDeadline(t *testing.T) {
	client := &Client{
		BaseURL: "https://example.test",
		HTTPClient: &http.Client{
			Transport: ratingsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       http.NoBody,
					Request:    req,
				}, nil
			}),
		},
	}

	newCountryContext := func(parent context.Context) (context.Context, context.CancelFunc) {
		return context.WithDeadline(parent, time.Now().Add(-time.Second))
	}
	_, err := client.GetAllRatings(context.Background(), "123", len(AllPublicCountries()), newCountryContext)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("GetAllRatings() error = %v, want context.DeadlineExceeded", err)
	}
}

func TestGetAllRatings_CancelsQueuedCountriesWhenRetryDelayCannotFitCountryDeadline(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1s")

	var requests atomic.Int32
	var countryContexts atomic.Int32
	client := &Client{
		BaseURL: "https://example.test",
		HTTPClient: &http.Client{
			Transport: ratingsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests.Add(1)
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Retry-After": {"1"}},
					Body:       http.NoBody,
					Request:    req,
				}, nil
			}),
		},
	}

	newCountryContext := func(parent context.Context) (context.Context, context.CancelFunc) {
		countryContexts.Add(1)
		return context.WithTimeout(parent, 50*time.Millisecond)
	}

	_, err := client.GetAllRatings(context.Background(), "123", 1, newCountryContext)
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("GetAllRatings() error = %v, want terminal retry marker without expired-context classification", err)
	}
	var statusError interface{ HTTPStatusCode() int }
	if !errors.As(err, &statusError) {
		t.Fatalf("GetAllRatings() error %T does not retain HTTP status: %v", err, err)
	}
	if got := statusError.HTTPStatusCode(); got != http.StatusTooManyRequests {
		t.Fatalf("HTTPStatusCode() = %d, want %d", got, http.StatusTooManyRequests)
	}
	if !asc.IsRetryDelayExceeded(err) {
		t.Fatalf("GetAllRatings() error = %v, want retry-delay-exceeded marker", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("requests = %d, want 1 after the first country cancels queued work", got)
	}
	if got := countryContexts.Load(); got != 1 {
		t.Fatalf("country context factory called %d times, want 1 after cancellation", got)
	}
}

func TestRatingsRetryableStopCausePreservesPreferredStatusAndRetryDelayMarker(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, retryErr := asc.WithRetry(ctx, func() (struct{}, error) {
		return struct{}{}, &asc.RetryableError{
			Err:                     &httpStatusError{operation: "lookup", statusCode: http.StatusTooManyRequests},
			RetryAfter:              time.Second,
			PreserveErrorOnDeadline: true,
		}
	}, asc.RetryOptions{MaxRetries: 3, BaseDelay: time.Millisecond, MaxDelay: time.Second})
	marker := unwrapRetryableError(retryErr)
	if !asc.IsRetryDelayExceeded(marker) {
		t.Fatalf("marker = %v, want retry-delay-exceeded error", marker)
	}

	cause := ratingsRetryableStopCause(map[int]error{
		http.StatusServiceUnavailable: &httpStatusError{operation: "lookup", statusCode: http.StatusServiceUnavailable},
	}, marker)
	if !asc.IsRetryDelayExceeded(cause) {
		t.Fatalf("cause = %v, want retry-delay-exceeded marker", cause)
	}
	var statusError interface{ HTTPStatusCode() int }
	if !errors.As(cause, &statusError) {
		t.Fatalf("cause %T does not retain HTTP status: %v", cause, cause)
	}
	if got := statusError.HTTPStatusCode(); got != http.StatusServiceUnavailable {
		t.Fatalf("HTTPStatusCode() = %d, want preferred %d", got, http.StatusServiceUnavailable)
	}
}

func TestGetAllRatings_MixedHTTPFailuresSelectServerStatusDeterministically(t *testing.T) {
	tests := []struct {
		name            string
		completionOrder []int
	}{
		{name: "client finishes first", completionOrder: []int{1, 2}},
		{name: "server finishes first", completionOrder: []int{2, 1}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var requestCount atomic.Int32
			ready := make(chan int, 2)
			finished := make(chan int, 2)
			releases := []chan struct{}{make(chan struct{}), make(chan struct{})}
			releaseRemaining := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				request := int(requestCount.Add(1))
				status := http.StatusTooManyRequests
				if request <= 2 {
					ready <- request
					<-releases[request-1]
					if request == 2 {
						status = http.StatusServiceUnavailable
					}
				} else {
					<-releaseRemaining
				}
				w.WriteHeader(status)
				if request <= 2 {
					finished <- request
				}
			}))
			defer server.Close()

			client := &Client{
				HTTPClient: &http.Client{
					Transport: &testTransport{baseURL: server.URL},
				},
			}

			errCh := make(chan error, 1)
			go func() {
				_, err := client.GetAllRatings(context.Background(), "123", 2, context.WithCancel)
				errCh <- err
			}()

			for range 2 {
				<-ready
			}
			for _, request := range test.completionOrder {
				close(releases[request-1])
				if got := <-finished; got != request {
					t.Fatalf("request %d completed, want %d", got, request)
				}
			}
			close(releaseRemaining)

			err := <-errCh
			if err == nil {
				t.Fatal("expected all-storefront failure")
			}
			var statusError interface{ HTTPStatusCode() int }
			if !errors.As(err, &statusError) {
				t.Fatalf("error %T does not retain HTTP status", err)
			}
			if got := statusError.HTTPStatusCode(); got != http.StatusServiceUnavailable {
				t.Fatalf("HTTPStatusCode() = %d, want deterministic server status %d", got, http.StatusServiceUnavailable)
			}
		})
	}
}

func TestGetAllRatings_ContextCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeBody(t, w, `{"resultCount":1,"results":[{"trackId":123,"trackName":"Test","averageUserRating":4.0,"userRatingCount":10}]}`)
	}))
	defer server.Close()

	client := &Client{
		HTTPClient: &http.Client{
			Transport: &testTransport{baseURL: server.URL},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	_, err := client.GetAllRatings(ctx, "123", 5, context.WithCancel)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("GetAllRatings() error = %v, want context.Canceled", err)
	}
}

func TestGetAllRatings_CountryDeadlineExceeded(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeBody(t, w, `{"resultCount":1,"results":[{"trackId":123,"trackName":"Test","averageUserRating":4.0,"userRatingCount":10}]}`)
	}))
	defer server.Close()

	client := &Client{
		HTTPClient: &http.Client{
			Transport: &testTransport{baseURL: server.URL},
		},
	}

	var countries atomic.Int32
	newCountryContext := func(parent context.Context) (context.Context, context.CancelFunc) {
		if countries.Add(1) == 1 {
			return context.WithDeadline(parent, time.Now().Add(-time.Second))
		}
		return context.WithCancel(parent)
	}

	_, err := client.GetAllRatings(context.Background(), "123", 1, newCountryContext)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("GetAllRatings() error = %v, want context.DeadlineExceeded", err)
	}
	if got := countries.Load(); got != 1 {
		t.Fatalf("country context factory called %d times, want 1 after deadline cancellation", got)
	}
}

func TestGetAllRatings_HistogramDeadlineIsNonFatal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/lookup":
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, `{"resultCount":1,"results":[{"trackId":123,"trackName":"Test","averageUserRating":4.0,"userRatingCount":10}]}`)
		case strings.Contains(r.URL.Path, "/customer-reviews/id123"):
			w.Header().Set("Content-Type", "text/html")
			writeBody(t, w, `<span class="total">10</span>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	baseTransport := &testTransport{baseURL: server.URL}
	var histogramTimedOut atomic.Bool
	client := &Client{
		HTTPClient: &http.Client{
			Transport: ratingsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if strings.Contains(req.URL.Path, "/customer-reviews/") && req.Context().Value(histogramDeadlineContextKey{}) != nil {
					<-req.Context().Done()
					histogramTimedOut.Store(true)
					return nil, req.Context().Err()
				}
				return baseTransport.RoundTrip(req)
			}),
		},
	}

	// Countries without a storefront ID send no histogram request, so keep the
	// short deadline until one histogram request has actually reached it.
	newCountryContext := func(parent context.Context) (context.Context, context.CancelFunc) {
		if !histogramTimedOut.Load() {
			marked := context.WithValue(parent, histogramDeadlineContextKey{}, true)
			return context.WithTimeout(marked, 500*time.Millisecond)
		}
		return context.WithCancel(parent)
	}

	global, err := client.GetAllRatings(context.Background(), "123", 1, newCountryContext)
	if err != nil {
		t.Fatalf("GetAllRatings() error: %v", err)
	}
	if !histogramTimedOut.Load() {
		t.Fatal("expected one best-effort histogram request to reach its child deadline")
	}
	if global.CountryCount != len(AllPublicCountries()) {
		t.Fatalf("CountryCount = %d, want %d", global.CountryCount, len(AllPublicCountries()))
	}
}

// testTransport rewrites requests to use the test server URL.
type testTransport struct {
	baseURL string
}

func (t *testTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Rewrite the request URL to use our test server
	req.URL.Scheme = "http"
	req.URL.Host = t.baseURL[7:] // strip "http://"
	return http.DefaultTransport.RoundTrip(req)
}

type histogramDeadlineContextKey struct{}

type ratingsRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn ratingsRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func writeBody(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	if _, err := w.Write([]byte(body)); err != nil {
		t.Errorf("write response: %v", err)
	}
}
