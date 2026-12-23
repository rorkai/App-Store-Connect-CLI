package cmdtest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const analyticsTimeoutRequestDelay = 10 * time.Millisecond

func TestAnalyticsViewRefreshesTimeoutForEachRequest(t *testing.T) {
	setupAnalyticsTimeoutTest(t)

	const (
		reportsNextURL   = "https://api.appstoreconnect.apple.com/v1/analyticsReportRequests/" + analyticsViewRequestID + "/reports?cursor=reports-next"
		instancesNextURL = "https://api.appstoreconnect.apple.com/v1/analyticsReports/report-1/instances?cursor=instances-next"
		segmentsNextURL  = "https://api.appstoreconnect.apple.com/v1/analyticsReportInstances/instance-1/segments?cursor=segments-next"
	)
	var (
		requestContexts []<-chan struct{}
		requestCount    int
		requestMu       sync.Mutex
	)
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestMu.Lock()
		requestCount++
		requestMu.Unlock()
		requireAnalyticsRequestDeadline(t, req)
		requestMu.Lock()
		requestContexts = append(requestContexts, req.Context().Done())
		requestMu.Unlock()
		if req.Header.Get("Authorization") == "" {
			t.Fatal("expected App Store Connect request authorization")
		}
		time.Sleep(analyticsTimeoutRequestDelay)

		switch {
		case strings.HasPrefix(req.URL.Path, "/v1/analyticsReportRequests/") && strings.HasSuffix(req.URL.Path, "/reports") && req.URL.Query().Get("cursor") == "" && req.URL.Query().Get("limit") == "200":
			assertAnalyticsTimeoutRequest(t, req, "/v1/analyticsReportRequests/"+analyticsViewRequestID+"/reports", "limit=200")
			return analyticsViewJSONResponse(`{
				"data":[{"type":"analyticsReports","id":"report-1","attributes":{"name":"App Sessions"}}],
				"links":{"next":"` + reportsNextURL + `"}
			}`), nil
		case req.URL.String() == reportsNextURL:
			assertAnalyticsTimeoutRequest(t, req, "/v1/analyticsReportRequests/"+analyticsViewRequestID+"/reports", "cursor=reports-next")
			return analyticsViewJSONResponse(`{
				"data":[{"type":"analyticsReports","id":"report-2","attributes":{"name":"Store Discovery"}}],
				"links":{}
			}`), nil
		case req.URL.Path == "/v1/analyticsReports/report-1/instances" && req.URL.Query().Get("cursor") == "":
			assertAnalyticsTimeoutRequest(t, req, "/v1/analyticsReports/report-1/instances", "limit=200")
			return analyticsViewJSONResponse(`{
				"data":[{"type":"analyticsReportInstances","id":"instance-1","attributes":{"processingDate":"2024-01-20"}}],
				"links":{"next":"` + instancesNextURL + `"}
			}`), nil
		case req.URL.String() == instancesNextURL:
			assertAnalyticsTimeoutRequest(t, req, "/v1/analyticsReports/report-1/instances", "cursor=instances-next")
			return analyticsViewJSONResponse(`{
				"data":[{"type":"analyticsReportInstances","id":"instance-2","attributes":{"processingDate":"2024-01-21"}}],
				"links":{}
			}`), nil
		case req.URL.Path == "/v1/analyticsReportInstances/instance-1/segments" && req.URL.Query().Get("cursor") == "":
			assertAnalyticsTimeoutRequest(t, req, "/v1/analyticsReportInstances/instance-1/segments", "limit=200")
			return analyticsViewJSONResponse(`{
				"data":[{"type":"analyticsReportSegments","id":"segment-1"}],
				"links":{"next":"` + segmentsNextURL + `"}
			}`), nil
		case req.URL.String() == segmentsNextURL:
			assertAnalyticsTimeoutRequest(t, req, "/v1/analyticsReportInstances/instance-1/segments", "cursor=segments-next")
			return analyticsViewJSONResponse(`{"data":[{"type":"analyticsReportSegments","id":"segment-2"}],"links":{}}`), nil
		case req.URL.Path == "/v1/analyticsReportInstances/instance-2/segments":
			assertAnalyticsTimeoutRequest(t, req, "/v1/analyticsReportInstances/instance-2/segments", "limit=200")
			return analyticsViewJSONResponse(`{"data":[],"links":{}}`), nil
		case req.URL.Path == "/v1/analyticsReports/report-2/instances":
			assertAnalyticsTimeoutRequest(t, req, "/v1/analyticsReports/report-2/instances", "limit=200")
			return analyticsViewJSONResponse(`{"data":[],"links":{}}`), nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	client := stubClient(t, transport)

	stdout, stderr, runErr := runAnalyticsOnFakeClock(t, client,
		"analytics", "view",
		"--request-id", analyticsViewRequestID,
		"--include-segments",
		"--paginate",
		"--output", "json",
	)
	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"instance-1"`) || !strings.Contains(stdout, `"id":"report-2"`) {
		t.Fatalf("analytics view output lost selected resources: %s", stdout)
	}
	requestMu.Lock()
	gotRequests := requestCount
	requestMu.Unlock()
	if gotRequests != 8 {
		t.Fatalf("request count = %d, want 8", gotRequests)
	}
	assertAnalyticsRequestContextsArePerRequest(t, requestContexts)
}

func TestAnalyticsViewWarnsWhenReportsHaveAnotherPage(t *testing.T) {
	setupAnalyticsTimeoutTest(t)

	const reportsNextURL = "https://api.appstoreconnect.apple.com/v1/analyticsReportRequests/" + analyticsViewRequestID + "/reports?cursor=reports-next"
	requestCount := 0
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		switch requestCount {
		case 1:
			assertAnalyticsTimeoutRequest(t, req, "/v1/analyticsReportRequests/"+analyticsViewRequestID+"/reports", "limit=200")
			return analyticsViewJSONResponse(`{
				"data":[{"type":"analyticsReports","id":"report-1","attributes":{"name":"App Sessions"}}],
				"links":{"next":"` + reportsNextURL + `"}
			}`), nil
		case 2:
			assertAnalyticsTimeoutRequest(t, req, "/v1/analyticsReports/report-1/instances", "limit=200")
			return analyticsViewJSONResponse(`{"data":[],"links":{}}`), nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	client := stubClient(t, transport)

	stdout, stderr, runErr := runRootWithDeps(t, client,
		"analytics", "view",
		"--request-id", analyticsViewRequestID,
		"--output", "json",
	)
	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if requestCount != 2 {
		t.Fatalf("request count = %d, want 2", requestCount)
	}
	if !strings.Contains(stdout, `"id":"report-1"`) || !strings.Contains(stdout, `"next":"`+reportsNextURL+`"`) {
		t.Fatalf("analytics view output lost the first page response: %s", stdout)
	}
	wantWarning := "Warning: showing 1 results; more pages exist (use --paginate or --next where supported)\n"
	if stderr != wantWarning {
		t.Fatalf("stderr = %q, want %q", stderr, wantWarning)
	}
}

func TestAnalyticsDownloadRefreshesTimeoutThroughBodyTransfer(t *testing.T) {
	setupAnalyticsTimeoutTest(t)

	const reportData = "analytics-timeout-report"
	var deadlines []time.Time
	var reportBody *analyticsDeadlineBody
	requestCount := 0
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		deadline := requireAnalyticsRequestDeadline(t, req)
		deadlines = append(deadlines, deadline)
		time.Sleep(analyticsTimeoutRequestDelay)

		switch requestCount {
		case 1:
			assertAnalyticsTimeoutRequest(t, req, "/v1/analyticsReportInstances/instance-1/segments", "limit=200")
			requireAnalyticsRequestAuth(t, req, true)
			return analyticsViewJSONResponse(`{
				"data":[{"type":"analyticsReportSegments","id":"segment-1","attributes":{"url":"https://mzstatic.com/report.csv.gz"}}],
				"links":{}
			}`), nil
		case 2:
			assertAnalyticsTimeoutRequest(t, req, "/report.csv.gz", "")
			requireAnalyticsRequestAuth(t, req, false)
			reportBody = &analyticsDeadlineBody{
				ctx:    req.Context(),
				reader: strings.NewReader(reportData),
			}
			return &http.Response{
				StatusCode:    http.StatusOK,
				Body:          reportBody,
				ContentLength: int64(len(reportData)),
				Header:        http.Header{"Content-Type": []string{"application/a-gzip"}},
			}, nil
		default:
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	client := stubClient(t, transport)

	outputPath := filepath.Join(t.TempDir(), "analytics-report.csv.gz")
	stdout, stderr, runErr := runAnalyticsOnFakeClock(t, client,
		"analytics", "download",
		"--request-id", analyticsViewRequestID,
		"--instance-id", "instance-1",
		"--segment-id", "segment-1",
		"--output", outputPath,
		"--output-format", "json",
	)
	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"segmentId":"segment-1"`) {
		t.Fatalf("analytics download output lost selected segment: %s", stdout)
	}
	data, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("read downloaded report: %v", err)
	}
	if string(data) != reportData {
		t.Fatalf("downloaded report = %q, want %q", data, reportData)
	}
	if reportBody == nil || reportBody.reads == 0 {
		t.Fatal("report body was not read")
	}
	if reportBody.contextErr != nil {
		t.Fatalf("report body context ended before transfer completed: %v", reportBody.contextErr)
	}
	if requestCount != 2 {
		t.Fatalf("request count = %d, want 2", requestCount)
	}
	assertAnalyticsDeadlinesRefresh(t, deadlines)
}

func TestAnalyticsDownloadStopsSegmentPagingAfterExactMatch(t *testing.T) {
	setupAnalyticsTimeoutTest(t)
	const reportData = "selected analytics segment"
	const targetURL = "https://mzstatic.com/selected.csv.gz"
	segmentPages, downloads := 0, 0
	client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v1/analyticsReportInstances/instance-1/segments":
			segmentPages++
			if req.URL.Query().Get("cursor") != "" {
				return nil, io.ErrUnexpectedEOF
			}
			return analyticsViewJSONResponse(`{
				"data":[
					{"type":"analyticsReportSegments","id":"other-segment","attributes":{"url":"https://mzstatic.com/other.csv.gz"}},
					{"type":"analyticsReportSegments","id":"segment-1","attributes":{"url":"` + targetURL + `"}}
				],
				"links":{"next":"https://api.appstoreconnect.apple.com/v1/analyticsReportInstances/instance-1/segments?cursor=next"}
			}`), nil
		case "/selected.csv.gz":
			downloads++
			requireAnalyticsRequestAuth(t, req, false)
			return &http.Response{
				StatusCode:    http.StatusOK,
				Body:          io.NopCloser(strings.NewReader(reportData)),
				ContentLength: int64(len(reportData)),
			}, nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	}))

	outputPath := filepath.Join(t.TempDir(), "analytics-report.csv.gz")
	stdout, _, runErr := runRootWithDeps(t, client,
		"analytics", "download", "--request-id", analyticsViewRequestID,
		"--instance-id", "instance-1", "--segment-id", "segment-1",
		"--output", outputPath, "--output-format", "json",
	)
	if runErr != nil {
		t.Fatalf("download failed after %d segment pages: %v", segmentPages, runErr)
	}
	if segmentPages != 1 || downloads != 1 || !strings.Contains(stdout, `"segmentId":"segment-1"`) {
		t.Fatalf("segment pages=%d downloads=%d stdout=%s, want one segment page and one download of segment-1", segmentPages, downloads, stdout)
	}
	data, err := os.ReadFile(outputPath)
	if err != nil || string(data) != reportData {
		t.Fatalf("downloaded data=%q err=%v, want %q", data, err, reportData)
	}
}

func TestAnalyticsViewFreshTimeoutsPreserveParentCancellation(t *testing.T) {
	setupAnalyticsTimeoutTest(t)

	parentCtx, cancelParent := context.WithCancel(context.Background())
	requestCount := 0
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount++
		if requestCount == 1 {
			requireAnalyticsRequestDeadline(t, req)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body: &analyticsCancelOnEOFBody{
					reader: strings.NewReader(`{"data":[{"type":"analyticsReports","id":"report-1"}],"links":{}}`),
					cancel: cancelParent,
				},
				Header: http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		}
		if !errors.Is(req.Context().Err(), context.Canceled) {
			t.Fatalf("later request context error = %v, want parent cancellation", req.Context().Err())
		}
		return nil, req.Context().Err()
	})
	client := stubClient(t, transport)

	d, stdoutBuf, stderrBuf := newTestDeps(t, client)
	root := rootcmd.RootCommandWithDeps("1.2.3", d)
	if err := root.Parse([]string{
		"analytics", "view",
		"--request-id", analyticsViewRequestID,
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	runErr := root.Run(parentCtx)
	stdout, stderr := stdoutBuf.String(), stderrBuf.String()
	if !errors.Is(runErr, context.Canceled) {
		t.Fatalf("run error = %v, want parent cancellation", runErr)
	}
	if stdout != "" || stderr != "" {
		t.Fatalf("expected no output after cancellation, got stdout=%q stderr=%q", stdout, stderr)
	}
	if requestCount > 2 {
		t.Fatalf("request count = %d, want cancellation before further work", requestCount)
	}
}

func TestAnalyticsCompareGivesEachReportItsOwnDeadline(t *testing.T) {
	setupAnalyticsTimeoutTest(t)
	report := insightsGzipResponse(insightsSalesCurrencyHeader + "\nfoo\tcom.example.app.plus\tiap-1\texample-sku-1\tRenewal\t2\t3.50\tUSD\tUSD\t5.00\n")
	client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/v1/salesReports" {
			assertAnalyticsTimeoutRequest(t, req, "/v1/apps/app-1", "")
			return analyticsViewJSONResponse(`{"data":{"type":"apps","id":"app-1","attributes":{"sku":"example-sku-1"}}}`), nil
		}
		// Four downloads run at once, so 12 reports take three times this
		// delay, which is longer than one ASC_TIMEOUT.
		select {
		case <-time.After(1500 * time.Millisecond):
			return report(req)
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}))

	stdout, stderr, err := runAnalyticsOnFakeClock(t, client,
		"analytics", "compare", "--app", "app-1", "--source", "sales", "--vendor", "12345678", "--frequency", "DAILY",
		"--from", "2026-02-01", "--from-end", "2026-02-06", "--to", "2026-02-11", "--to-end", "2026-02-16", "--output", "json",
	)
	if err != nil {
		t.Fatalf("run error: %v, stderr=%q", err, stderr)
	}
	if !strings.Contains(stdout, `"reportsFound":6`) {
		t.Fatalf("expected both periods to be complete, got %s", stdout)
	}
}

func setupAnalyticsTimeoutTest(t *testing.T) {
	t.Helper()
	setupAnalyticsResourceIDAuth(t)
	t.Setenv("ASC_TIMEOUT", "2s")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")
}

// runAnalyticsOnFakeClock is runRootWithDeps with the command run inside a
// synctest bubble, so request delays and deadlines use the fake clock.
func runAnalyticsOnFakeClock(t *testing.T, client func() (*asc.Client, error), args ...string) (string, string, error) {
	t.Helper()

	d, stdout, stderr := newTestDeps(t, client)
	root := rootcmd.RootCommandWithDeps("1.2.3", d)
	if err := root.Parse(args); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	var runErr error
	synctest.Test(t, func(*testing.T) { runErr = root.Run(context.Background()) })
	return stdout.String(), stderr.String(), runErr
}

func requireAnalyticsRequestDeadline(t *testing.T, req *http.Request) time.Time {
	t.Helper()
	deadline, ok := req.Context().Deadline()
	if !ok {
		t.Fatalf("request has no timeout deadline: %s %s", req.Method, req.URL.String())
	}
	return deadline
}

func assertAnalyticsTimeoutRequest(t *testing.T, req *http.Request, wantPath, wantQuery string) {
	t.Helper()
	if req.Method != http.MethodGet || req.URL.Path != wantPath {
		t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
	}
	if req.URL.RawQuery != wantQuery {
		t.Fatalf("query = %q, want %q", req.URL.RawQuery, wantQuery)
	}
}

func requireAnalyticsRequestAuth(t *testing.T, req *http.Request, want bool) {
	t.Helper()
	got := req.Header.Get("Authorization")
	if want && got == "" {
		t.Fatal("expected App Store Connect request authorization")
	}
	if !want && got != "" {
		t.Fatalf("unexpected authorization on report transfer: %q", got)
	}
}

func assertAnalyticsRequestContextsArePerRequest(t *testing.T, requestContexts []<-chan struct{}) {
	t.Helper()
	if len(requestContexts) < 2 {
		t.Fatalf("request context count = %d, want at least 2", len(requestContexts))
	}
	seen := make(map[<-chan struct{}]int, len(requestContexts))
	for index, done := range requestContexts {
		if previous, ok := seen[done]; ok {
			t.Fatalf("request %d reused timeout context from request %d", index+1, previous)
		}
		seen[done] = index + 1
	}
}

func assertAnalyticsDeadlinesRefresh(t *testing.T, deadlines []time.Time) {
	t.Helper()
	if len(deadlines) < 2 {
		t.Fatalf("deadline count = %d, want at least 2", len(deadlines))
	}
	for i := 1; i < len(deadlines); i++ {
		if !deadlines[i].After(deadlines[i-1]) {
			t.Fatalf("request %d deadline = %s, want later than request %d deadline %s", i+1, deadlines[i].Format(time.RFC3339Nano), i, deadlines[i-1].Format(time.RFC3339Nano))
		}
	}
}

type analyticsDeadlineBody struct {
	ctx        context.Context
	reader     *strings.Reader
	reads      int
	contextErr error
}

func (b *analyticsDeadlineBody) Read(p []byte) (int, error) {
	b.reads++
	if err := b.ctx.Err(); err != nil {
		b.contextErr = err
		return 0, err
	}
	return b.reader.Read(p)
}

func (b *analyticsDeadlineBody) Close() error {
	return nil
}

var _ io.ReadCloser = (*analyticsDeadlineBody)(nil)

type analyticsCancelOnEOFBody struct {
	reader *strings.Reader
	cancel context.CancelFunc
}

func (b *analyticsCancelOnEOFBody) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	if errors.Is(err, io.EOF) {
		b.cancel()
	}
	return n, err
}

func (b *analyticsCancelOnEOFBody) Close() error {
	return nil
}
