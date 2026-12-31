package analytics

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// The short-term limit is active at the start, returns at the second instance
// and each time outlasts the retries
// of one request, which must not throw away the first instance.
func TestAnalyticsResolvedDownloadWaitsOutRateLimit(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "1s")
	t.Setenv("ASC_MAX_DELAY", "30s")
	const requestID = "22222222-2222-2222-2222-222222222222"
	segment := compareGzipFixture(t, "Date\tCount\n2026-11-23\t12\n")
	destination := filepath.Join(t.TempDir(), "sessions")

	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var limitedUntil time.Time
		client := newCompareTransportClient(t, compareRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			w.Header().Set("Content-Type", "application/json")
			switch req.URL.Path {
			case "/v1/apps/123456789/analyticsReportRequests":
				if time.Since(start) < 20*time.Second {
					w.WriteHeader(http.StatusTooManyRequests)
					break
				}
				fmt.Fprintf(w, `{"data":[{"type":"analyticsReportRequests","id":%q,"attributes":{"accessType":"ONGOING"}}],"links":{}}`, requestID)
			case "/v1/analyticsReportRequests/" + requestID + "/reports":
				fmt.Fprint(w, `{"data":[{"type":"analyticsReports","id":"r-1","attributes":{"name":"App Sessions"}}],"links":{}}`)
			case "/v1/analyticsReports/r-1/instances":
				fmt.Fprint(w, `{"data":[
					{"type":"analyticsReportInstances","id":"i-1","attributes":{"processingDate":"2026-11-21"}},
					{"type":"analyticsReportInstances","id":"i-2","attributes":{"processingDate":"2026-11-22"}}
				],"links":{}}`)
			case "/v1/analyticsReportInstances/i-2/segments":
				if limitedUntil.IsZero() {
					limitedUntil = time.Now().Add(40 * time.Second)
				}
				if time.Now().Before(limitedUntil) {
					w.WriteHeader(http.StatusTooManyRequests)
					fmt.Fprint(w, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"The request rate limit has been reached."}]}`)
					break
				}
				fallthrough
			case "/v1/analyticsReportInstances/i-1/segments":
				fmt.Fprint(w, `{"data":[{"type":"analyticsReportSegments","id":"seg-1","attributes":{"url":"https://mzstatic.com/one.gz"}}],"links":{}}`)
			case "/one.gz":
				_, _ = w.Write(segment)
			default:
				t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
			return w.Result(), nil
		}))

		var errOut bytes.Buffer
		d := shared.DefaultDeps()
		d.Now, d.After = time.Now, time.After
		d.IO = &shared.IO{Out: &bytes.Buffer{}, ErrOut: &errOut}
		d.Client = func() (*asc.Client, error) { return client, nil }
		err := runAnalyticsResolvedDownload(t.Context(), d, analyticsResolvedDownload{
			app: "123456789", report: "App Sessions", granularity: "DAILY", since: "1999-01-01", outputDir: destination, outputFormat: "json",
		})
		if err != nil {
			t.Fatalf("runAnalyticsResolvedDownload() error = %v", err)
		}
		if saved, err := os.ReadDir(destination); err != nil || len(saved) != 2 {
			t.Fatalf("saved instances = %v (%v), want 2", saved, err)
		}
		if !strings.Contains(errOut.String(), "rate limiting requests; waiting 30s") {
			t.Fatalf("stderr = %q, want a note about the pause", errOut.String())
		}
	})
}
