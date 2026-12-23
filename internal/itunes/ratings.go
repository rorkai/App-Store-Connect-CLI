package itunes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

// AppRatings contains rating statistics for an app in a single country.
type AppRatings struct {
	AppID                int64         `json:"appId"`
	AppName              string        `json:"appName"`
	Country              string        `json:"country"`
	CountryName          string        `json:"countryName,omitempty"`
	AverageRating        float64       `json:"averageRating"`
	RatingCount          int64         `json:"ratingCount"`
	CurrentVersionRating float64       `json:"currentVersionRating,omitempty"`
	CurrentVersionCount  int64         `json:"currentVersionCount,omitempty"`
	Histogram            map[int]int64 `json:"histogram,omitempty"`

	histogramFailed bool
}

// GlobalRatings contains aggregated rating statistics across all countries.
type GlobalRatings struct {
	AppID         int64         `json:"appId"`
	AppName       string        `json:"appName"`
	AverageRating float64       `json:"averageRating"`
	TotalCount    int64         `json:"totalCount"`
	CountryCount  int           `json:"countryCount"`
	Histogram     map[int]int64 `json:"histogram,omitempty"`
	ByCountry     []AppRatings  `json:"byCountry"`
	// FailedCountries lists countries whose lookup failed, so the totals leave
	// them out. Countries where the app is not available are not failures.
	FailedCountries []string `json:"failedCountries,omitempty"`
	// HistogramFailedCountries lists countries counted in the totals whose
	// star histogram request failed, so Histogram leaves them out.
	HistogramFailedCountries []string `json:"histogramFailedCountries,omitempty"`
}

type allRatingsLookupError struct {
	appID string
	cause error
}

func (e *allRatingsLookupError) Error() string {
	message := fmt.Sprintf("could not determine storefront availability for app %s", e.appID)
	var status *httpStatusError
	if errors.As(e.cause, &status) {
		return message + ": " + status.Error()
	}
	return message
}

func (e *allRatingsLookupError) Unwrap() error {
	return e.cause
}

// GetRatings fetches rating statistics for an app in a specific country.
func (c *Client) GetRatings(ctx context.Context, appID, country string) (*AppRatings, error) {
	return c.getRatings(ctx, appID, country, false)
}

// getRatings looks up an app's ratings in one country. With skipUnratedHistogram,
// it does not request the histogram when the lookup reports no ratings, since
// GetAllRatings drops those countries from its result.
func (c *Client) getRatings(ctx context.Context, appID, country string, skipUnratedHistogram bool) (*AppRatings, error) {
	normalizedCountry := strings.ToLower(strings.TrimSpace(country))
	if normalizedCountry == "" {
		normalizedCountry = "us"
	}

	app, err := c.LookupApp(ctx, appID, LookupOptions{
		Country:               normalizedCountry,
		IncludeSoftwareEntity: true,
	})
	if err != nil {
		return nil, err
	}

	ratings := &AppRatings{
		AppID:                app.AppID,
		AppName:              app.Name,
		Country:              app.Country,
		CountryName:          app.CountryName,
		AverageRating:        app.AverageRating,
		RatingCount:          app.RatingCount,
		CurrentVersionRating: app.CurrentVersionRating,
		CurrentVersionCount:  app.CurrentVersionCount,
		Histogram:            make(map[int]int64),
	}

	if skipUnratedHistogram && ratings.RatingCount == 0 {
		return ratings, nil
	}

	// Histogram scraping is best-effort and must remain non-fatal.
	if err := c.fetchHistogram(ctx, appID, normalizedCountry, ratings); err != nil {
		// A best-effort auxiliary request may fail for storefront reasons, but
		// it must not turn an explicit caller cancellation into a successful
		// ratings response.
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		ratings.histogramFailed = true
	}
	return ratings, nil
}

const histogramOperation = "histogram"

var histogramTotalPattern = &lazyregexp.Regexp{Expr: `<span class="total">([0-9,]+)</span>`}

func (c *Client) fetchHistogram(ctx context.Context, appID, country string, ratings *AppRatings) error {
	storefront, ok := Storefronts[country]
	if !ok {
		return fmt.Errorf("unknown country code: %s", country)
	}

	req, err := c.newRequest(ctx, fmt.Sprintf("/%s/customer-reviews/id%s", country, appID), nil)
	if err != nil {
		return fmt.Errorf("failed to create histogram request: %w", err)
	}
	q := req.URL.Query()
	q.Set("displayable-kind", "11")
	req.URL.RawQuery = q.Encode()
	req.Header.Set("X-Apple-Store-Front", storefront+",12")
	req.Header.Set("Accept", "text/html")

	return c.do(ctx, histogramOperation, req, func(resp *http.Response) error {
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return fmt.Errorf("failed to read histogram response: %w", err)
		}

		matches := histogramTotalPattern.FindAllStringSubmatch(string(body), 5)
		stars := []int{5, 4, 3, 2, 1}
		for i, match := range matches {
			if i >= len(stars) || len(match) < 2 {
				continue
			}
			raw := strings.ReplaceAll(match[1], ",", "")
			count, _ := strconv.ParseInt(raw, 10, 64)
			ratings.Histogram[stars[i]] = count
		}

		return nil
	})
}

// GetAllRatings fetches rating statistics for an app across all public App Store countries.
func (c *Client) GetAllRatings(
	ctx context.Context,
	appID string,
	workers int,
	newCountryContext func(context.Context) (context.Context, context.CancelFunc),
) (*GlobalRatings, error) {
	if workers < 1 {
		workers = 10
	}
	if newCountryContext == nil {
		return nil, fmt.Errorf("country context factory is required")
	}

	workCtx, cancelWork := context.WithCancel(ctx)
	defer cancelWork()

	countries := AllPublicCountries()

	var (
		mu                 sync.Mutex
		wg                 sync.WaitGroup
		deadlineOnce       sync.Once
		countryDeadlineErr error
		retryableStop      bool
		retryDelayStopErr  error
		httpFailureCount   int
		httpFailures       = make(map[int]error)
		lookupFailure      error
		failedCountry      string
		failedCountries    []string
		histogramFailures  []string
		results            []*AppRatings
		appName            string
		appIDInt           int64
		total              int64
		weighted           float64
		found              bool
		histogram          = make(map[int]int64)
	)

	sem := make(chan struct{}, workers)

	for _, country := range countries {
		wg.Add(1)
		go func(country string) {
			defer wg.Done()

			select {
			case <-workCtx.Done():
				return
			case sem <- struct{}{}:
				defer func() { <-sem }()
			}
			if workCtx.Err() != nil {
				return
			}

			countryCtx, countryCancel := newCountryContext(workCtx)
			ratings, err := c.getRatings(countryCtx, appID, country, true)
			countryErr := countryCtx.Err()
			countryCancel()
			if err != nil {
				// A preserved retryable storefront status may arrive after the child
				// deadline; keep it instead of misclassifying it as a deadline failure.
				var statusError interface{ HTTPStatusCode() int }
				if errors.As(err, &statusError) && isRetryablePublicStatus(statusError.HTTPStatusCode()) {
					isRetryDelayStop := asc.IsRetryDelayExceeded(err)
					stopQueuedWork := isRetryDelayStop || errors.Is(err, context.DeadlineExceeded) || errors.Is(countryErr, context.DeadlineExceeded)
					mu.Lock()
					httpFailureCount++
					status := statusError.HTTPStatusCode()
					if _, exists := httpFailures[status]; !exists {
						httpFailures[status] = err
					}
					failedCountries = append(failedCountries, strings.ToUpper(country))
					if stopQueuedWork {
						retryableStop = true
					}
					if isRetryDelayStop && retryDelayStopErr == nil {
						retryDelayStopErr = err
					}
					mu.Unlock()
					if stopQueuedWork {
						cancelWork()
					}
					return
				}
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(countryErr, context.DeadlineExceeded) {
					deadlineOnce.Do(func() {
						countryDeadlineErr = context.DeadlineExceeded
						cancelWork()
					})
					return
				}
				mu.Lock()
				if !errors.Is(err, asc.ErrNotFound) {
					failedCountries = append(failedCountries, strings.ToUpper(country))
				}
				if errors.As(err, &statusError) {
					httpFailureCount++
					status := statusError.HTTPStatusCode()
					if _, exists := httpFailures[status]; !exists {
						httpFailures[status] = err
					}
				} else if !errors.Is(err, asc.ErrNotFound) && (lookupFailure == nil || country < failedCountry) {
					lookupFailure, failedCountry = err, country
				}
				mu.Unlock()
				return
			}

			mu.Lock()
			if !found {
				found = true
				appName = ratings.AppName
				appIDInt = ratings.AppID
			}
			if ratings.RatingCount == 0 {
				mu.Unlock()
				return
			}

			results = append(results, ratings)
			if ratings.histogramFailed {
				histogramFailures = append(histogramFailures, strings.ToUpper(country))
			}
			total += ratings.RatingCount
			weighted += ratings.AverageRating * float64(ratings.RatingCount)
			for star, count := range ratings.Histogram {
				histogram[star] += count
			}
			mu.Unlock()
		}(country)
	}

	wg.Wait()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if retryableStop {
		return nil, &allRatingsLookupError{appID: appID, cause: ratingsRetryableStopCause(httpFailures, retryDelayStopErr)}
	}
	if countryDeadlineErr != nil {
		return nil, countryDeadlineErr
	}
	if !found {
		if httpFailureCount == len(countries) {
			return nil, &allRatingsLookupError{appID: appID, cause: preferredRatingsHTTPError(httpFailures)}
		}
		if err := preferredRatingsHTTPError(httpFailures); err != nil {
			lookupFailure = err
		}
		if lookupFailure != nil {
			return nil, fmt.Errorf("could not determine storefront availability for app %s: %w", appID, lookupFailure)
		}
		return nil, &notFoundError{message: "app not found in any country: " + appID}
	}
	sort.Strings(failedCountries)
	sort.Strings(histogramFailures)

	sort.Slice(results, func(i, j int) bool {
		return results[i].RatingCount > results[j].RatingCount
	})

	globalAvg := float64(0)
	if total > 0 {
		globalAvg = weighted / float64(total)
	}

	byCountry := make([]AppRatings, len(results))
	for i, r := range results {
		byCountry[i] = *r
	}

	return &GlobalRatings{
		AppID:         appIDInt,
		AppName:       appName,
		AverageRating: globalAvg,
		TotalCount:    total,
		CountryCount:  len(results),
		Histogram:     histogram,
		ByCountry:     byCountry,

		FailedCountries:          failedCountries,
		HistogramFailedCountries: histogramFailures,
	}, nil
}

func ratingsRetryableStopCause(failures map[int]error, retryDelayStopErr error) error {
	preferred := preferredRatingsHTTPError(failures)
	if retryDelayStopErr == nil {
		return preferred
	}
	if preferred == nil {
		return retryDelayStopErr
	}
	return errors.Join(preferred, retryDelayStopErr)
}

func preferredRatingsHTTPError(failures map[int]error) error {
	selectedStatus := 0
	var selected error
	for status, err := range failures {
		// Server failures take precedence over client failures because they best
		// represent a full-storefront outage. Within a class, use the lowest
		// status so the result is stable regardless of goroutine completion order.
		if selected == nil || (status >= 500 && selectedStatus < 500) ||
			(status/100 == selectedStatus/100 && status < selectedStatus) {
			selectedStatus = status
			selected = err
		}
	}
	return selected
}
