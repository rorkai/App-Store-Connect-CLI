package cmdtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/itunes"
)

func TestReviewsRatingsSuccessOutputs(t *testing.T) {
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/lookup":
			if got := req.URL.Query().Get("country"); got != "us" {
				t.Fatalf("expected lookup country=us, got %q", got)
			}
			if got := req.URL.Query().Get("entity"); got != "software" {
				t.Fatalf("expected lookup entity=software, got %q", got)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(`{
					"resultCount": 1,
					"results": [{
						"trackId": 123,
						"trackName": "Alpha",
						"averageUserRating": 4.5,
						"userRatingCount": 12,
						"averageUserRatingForCurrentVersion": 4.4,
						"userRatingCountForCurrentVersion": 11
					}]
				}`)),
				Header: http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case "/us/customer-reviews/id123":
			if got := req.Header.Get("X-Apple-Store-Front"); got != itunes.Storefronts["us"]+",12" {
				t.Fatalf("expected storefront header %q, got %q", itunes.Storefronts["us"]+",12", got)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`<span class="total">10</span><span class="total">1</span><span class="total">0</span><span class="total">0</span><span class="total">0</span>`)),
				Header:     http.Header{"Content-Type": []string{"text/html"}},
			}, nil
		default:
			t.Fatalf("unexpected path %s", req.URL.Path)
			return nil, nil
		}
	})

	tests := []struct {
		name        string
		args        []string
		wantStrings []string
		unmarshal   func(t *testing.T, stdout string)
	}{
		{
			name: "json",
			args: []string{"reviews", "ratings", "--app", "123", "--output", "json"},
			unmarshal: func(t *testing.T, stdout string) {
				t.Helper()
				var payload itunes.AppRatings
				if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
					t.Fatalf("unmarshal ratings: %v", err)
				}
				if payload.AppID != 123 || payload.Country != "US" || payload.RatingCount != 12 {
					t.Fatalf("unexpected ratings payload: %+v", payload)
				}
			},
		},
		{
			name:        "table",
			args:        []string{"reviews", "ratings", "--app", "123", "--output", "table"},
			wantStrings: []string{"Alpha", "App ID: 123 | Country: US", "Histogram", "5★"},
		},
		{
			name:        "markdown",
			args:        []string{"reviews", "ratings", "--app", "123", "--output", "markdown"},
			wantStrings: []string{"## Alpha", "**App ID:** 123 | **Country:** US", "### Histogram"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, err := runRootWithHTTPTransport(t, nil, transport, test.args...)
			if err != nil {
				t.Fatalf("run error: %v", err)
			}

			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}
			if test.unmarshal != nil {
				test.unmarshal(t, stdout)
			}
			for _, want := range test.wantStrings {
				if !strings.Contains(stdout, want) {
					t.Fatalf("expected stdout to contain %q, got %q", want, stdout)
				}
			}
		})
	}
}

func TestReviewsRatingsAllSuccess(t *testing.T) {
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/lookup":
			country := req.URL.Query().Get("country")
			if country == "" {
				t.Fatal("expected country query parameter")
			}
			if country == "us" || country == "gb" {
				rating := "4.0"
				count := "100"
				if country == "gb" {
					rating = "5.0"
					count = "50"
				}
				body := `{"resultCount":1,"results":[{"trackId":123,"trackName":"Alpha","averageUserRating":` + rating + `,"userRatingCount":` + count + `}]}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(body)),
					Header:     http.Header{"Content-Type": []string{"application/json"}},
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"resultCount":0,"results":[]}`)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case "/us/customer-reviews/id123", "/gb/customer-reviews/id123":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`<html></html>`)),
				Header:     http.Header{"Content-Type": []string{"text/html"}},
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"resultCount":0,"results":[]}`)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		}
	})

	stdout, stderr, err := runRootWithHTTPTransport(t, nil, transport, "reviews", "ratings", "--app", "123", "--all", "--workers", "4", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var payload itunes.GlobalRatings
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal global ratings: %v", err)
	}
	if payload.TotalCount != 150 || payload.CountryCount < 2 {
		t.Fatalf("unexpected global ratings payload: %+v", payload)
	}
	if len(payload.ByCountry) < 2 {
		t.Fatalf("expected at least 2 countries, got %+v", payload.ByCountry)
	}
	if payload.ByCountry[0].Country != "US" || payload.ByCountry[1].Country != "GB" {
		t.Fatalf("expected US then GB ordering, got %+v", payload.ByCountry[:2])
	}
}

func TestReviewsRatingsAllNamesCountriesThatFailed(t *testing.T) {
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		status, body := http.StatusOK, `{"resultCount":0,"results":[]}`
		switch country := req.URL.Query().Get("country"); {
		case req.URL.Path != "/lookup":
			body = `<html></html>`
		case country == "us":
			body = `{"resultCount":1,"results":[{"trackId":123,"trackName":"Alpha","averageUserRating":4.0,"userRatingCount":100}]}`
		case country == "gb" || country == "de":
			status, body = http.StatusForbidden, ""
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})

	stdout, stderr, err := runRootWithHTTPTransport(t, nil, transport, "reviews", "ratings", "--app", "123", "--all", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if !strings.Contains(stderr, "Warning:") || !strings.Contains(stderr, "DE, GB") {
		t.Errorf("stderr = %q, want a warning that names DE and GB", stderr)
	}
	var payload struct {
		TotalCount      int64    `json:"totalCount"`
		FailedCountries []string `json:"failedCountries"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal global ratings: %v", err)
	}
	if payload.TotalCount != 100 || strings.Join(payload.FailedCountries, ",") != "DE,GB" {
		t.Fatalf("payload = %+v, want 100 ratings and failed countries DE and GB", payload)
	}
}

func TestReviewsRatingsAllIncompleteAndEmptyResults(t *testing.T) {
	run := func(t *testing.T, country string, count, histogramStatus int, output string) (string, string) {
		t.Helper()
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			status, body := http.StatusOK, `{"resultCount":0,"results":[]}`
			switch {
			case req.URL.Path != "/lookup":
				status, body = histogramStatus, ""
			case req.URL.Query().Get("country") == country:
				body = fmt.Sprintf(`{"resultCount":1,"results":[{"trackId":123,"trackName":"Alpha","averageUserRating":4.0,"userRatingCount":%d}]}`, count)
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
		})
		stdout, stderr, err := runRootWithHTTPTransport(t, nil, transport, "reviews", "ratings", "--app", "123", "--all", "--output", output)
		if err != nil {
			t.Fatalf("run error: %v", err)
		}
		return stdout, stderr
	}

	t.Run("names countries whose histogram failed", func(t *testing.T) {
		stdout, stderr := run(t, "de", 100, http.StatusNotFound, "json")
		if !strings.Contains(stderr, "Warning:") || !strings.Contains(stderr, "histogram") || !strings.Contains(stderr, "DE") {
			t.Errorf("stderr = %q, want a histogram warning that names DE", stderr)
		}
		if !strings.Contains(stdout, `"histogramFailedCountries":["DE"]`) || strings.Contains(stdout, `"failedCountries"`) {
			t.Errorf("stdout = %s, want only the histogram of DE marked as failed", stdout)
		}
	})
	t.Run("prints an empty country list", func(t *testing.T) {
		stdout, _ := run(t, "us", 0, http.StatusOK, "json")
		if !strings.Contains(stdout, `"byCountry":[]`) {
			t.Errorf("stdout = %s, want byCountry to be []", stdout)
		}
	})
	t.Run("shortens country names by character", func(t *testing.T) {
		stdout, _ := run(t, "st", 100, http.StatusOK, "table")
		if !strings.Contains(stdout, "São Tomé & Príncip..") {
			t.Errorf("stdout = %q, want the first 18 characters of the name", stdout)
		}
	})
}
