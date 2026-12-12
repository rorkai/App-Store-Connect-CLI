package pricing

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHasCurrentOrScheduledPrice(t *testing.T) {
	now := time.Date(2026, time.September, 30, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		entries []appPriceEntry
		now     time.Time
		want    bool
	}{
		{name: "no prices", want: false},
		{name: "current free price", entries: []appPriceEntry{newAppPriceEntry("USA", "free", "2026-01-01", "", true)}, want: true},
		{name: "price starting later", entries: []appPriceEntry{newAppPriceEntry("USA", "paid", "2026-10-15", "", true)}, want: true},
		{name: "price ending today", entries: []appPriceEntry{newAppPriceEntry("USA", "paid", "2026-01-01", "2026-09-30", true)}, want: false},
		{name: "price ending tomorrow", entries: []appPriceEntry{newAppPriceEntry("USA", "paid", "2026-01-01", "2026-10-01", true)}, want: true},
		{name: "ended price", entries: []appPriceEntry{newAppPriceEntry("USA", "paid", "2026-01-01", "2026-09-29", true)}, want: false},
		{name: "price ending on the UTC date but not the Pacific date", entries: []appPriceEntry{newAppPriceEntry("USA", "paid", "2026-01-01", "2026-10-01", true)}, now: time.Date(2026, time.October, 1, 0, 30, 0, 0, time.UTC), want: true},
		{name: "price ending today at Pacific midnight", entries: []appPriceEntry{newAppPriceEntry("USA", "paid", "2026-01-01", "2026-10-01", true)}, now: time.Date(2026, time.October, 1, 7, 0, 0, 0, time.UTC), want: false},
		{name: "other territory only", entries: []appPriceEntry{newAppPriceEntry("CAN", "paid", "2026-01-01", "", true)}, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			at := now
			if !test.now.IsZero() {
				at = test.now
			}
			if got := hasCurrentOrScheduledPrice(test.entries, "usa", at); got != test.want {
				t.Fatalf("hasCurrentOrScheduledPrice() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestFetchAppBasePriceStatus_ResolvesCurrentPaidPriceFromManualPrices(t *testing.T) {
	client := currentPriceClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v1/appPriceSchedules/sched-1/baseTerritory":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":{"type":"territories","id":"USA"}}`)),
			}, nil
		case "/v1/appPriceSchedules/sched-1/manualPrices":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{
					"data":[{"type":"appPrices","id":"p-1","attributes":{"manual":true,"startDate":"2026-01-01"},"relationships":{"appPricePoint":{"data":{"type":"appPricePoints","id":"pp-paid"}},"territory":{"data":{"type":"territories","id":"USA"}}}}],
					"included":[{"type":"appPricePoints","id":"pp-paid","attributes":{"customerPrice":"4.99","proceeds":"3.49"}}]
				}`)),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"errors":[{"status":"404"}]}`)),
			}, nil
		}
	})

	status, err := FetchAppBasePriceStatus(context.Background(), client, "sched-1", nil, func() time.Time {
		return time.Date(2026, time.September, 30, 12, 0, 0, 0, time.UTC)
	})
	if err != nil {
		t.Fatalf("FetchAppBasePriceStatus() error = %v", err)
	}
	if !status.Configured || status.BaseTerritory != "USA" || !status.HasPrice || !status.CurrentPriceKnown || !status.HasPaidCurrentPrice {
		t.Fatalf("unexpected base price status: %+v", status)
	}
}
