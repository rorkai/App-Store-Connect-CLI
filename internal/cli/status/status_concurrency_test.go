package status

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

type statusRoundTripFunc func(*http.Request) (*http.Response, error)

func (f statusRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newStatusBenchmarkClient(tb testing.TB, rt http.RoundTripper) *asc.Client {
	tb.Helper()
	tb.Setenv("ASC_MAX_RETRIES", "0")

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		tb.Fatalf("generate ECDSA key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		tb.Fatalf("marshal private key: %v", err)
	}
	pemBlock := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	keyPath := filepath.Join(tb.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(keyPath, pemBlock, 0o600); err != nil {
		tb.Fatalf("write key file: %v", err)
	}
	client, err := asc.NewClientWithHTTPClient("TEST_KEY", "TEST_ISSUER", keyPath, &http.Client{Transport: rt})
	if err != nil {
		tb.Fatalf("NewClientWithHTTPClient: %v", err)
	}
	return client
}

func statusOKJSON(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func runStatusDashboardBenchmark(b *testing.B, handler func(*http.Request) (*http.Response, error)) {
	b.Helper()
	const simulatedRTT = 20 * time.Millisecond
	var reqCount atomic.Int64

	client := newStatusBenchmarkClient(b, statusRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		reqCount.Add(1)
		timer := time.NewTimer(simulatedRTT)
		select {
		case <-timer.C:
		case <-req.Context().Done():
			timer.Stop()
			return nil, req.Context().Err()
		}
		return handler(req)
	}))

	includes, err := parseInclude("")
	if err != nil {
		b.Fatalf("parseInclude: %v", err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := collectDashboard(context.Background(), client, "app-1", "IOS", includes, false); err != nil {
			b.Fatalf("collectDashboard: %v", err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(reqCount.Load())/float64(b.N), "req/op")
}

func commonStatusHandler(req *http.Request) (*http.Response, bool) {
	switch req.URL.Path {
	case "/v1/apps/app-1":
		return statusOKJSON(`{"data":{"type":"apps","id":"app-1","attributes":{"name":"My App","bundleId":"com.example.app","sku":"APP1"}}}`), true
	case "/v1/apps/app-1/appStoreVersions":
		return statusOKJSON(`{"data":[{"type":"appStoreVersions","id":"ver-1","attributes":{"platform":"IOS","versionString":"1.2.3","appVersionState":"READY_FOR_SALE","createdDate":"2026-02-20T02:00:00Z"}}],"links":{"next":""}}`), true
	case "/v1/appStoreVersions/ver-1/appStoreVersionPhasedRelease":
		return statusOKJSON(`{"data":{"type":"appStoreVersionPhasedReleases","id":"phase-1","attributes":{"phasedReleaseState":"ACTIVE","startDate":"2026-02-20","totalPauseDuration":0,"currentDayNumber":3}}}`), true
	case "/v1/apps/app-1/reviewSubmissions":
		return statusOKJSON(`{"data":[{"type":"reviewSubmissions","id":"review-sub-1","attributes":{"state":"COMPLETE","platform":"IOS","submittedDate":"2026-02-19T03:00:00Z"}}],"links":{"next":""}}`), true
	default:
		return nil, false
	}
}

func BenchmarkCollectDashboardStandardLatency(b *testing.B) {
	runStatusDashboardBenchmark(b, func(req *http.Request) (*http.Response, error) {
		if resp, ok := commonStatusHandler(req); ok {
			return resp, nil
		}
		switch req.URL.Path {
		case "/v1/builds":
			if req.URL.Query().Get("filter[betaAppReviewSubmission.betaReviewState]") != "" {
				return statusOKJSON(`{"data":[{"type":"builds","id":"build-2","attributes":{"version":"45","uploadedDate":"2026-02-20T00:00:00Z","processingState":"VALID"},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"prv-2"}}}}],"included":[{"type":"preReleaseVersions","id":"prv-2","attributes":{"version":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`), nil
			}
			return statusOKJSON(`{"data":[{"type":"builds","id":"build-2","attributes":{"version":"45","uploadedDate":"2026-02-20T00:00:00Z","processingState":"VALID"},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"prv-2"}},"buildBetaDetail":{"data":{"type":"buildBetaDetails","id":"bbd-2"}}}}],"included":[{"type":"preReleaseVersions","id":"prv-2","attributes":{"version":"1.2.3","platform":"IOS"}},{"type":"buildBetaDetails","id":"bbd-2","attributes":{"internalBuildState":"IN_BETA_TESTING","externalBuildState":"IN_BETA_TESTING"}}],"links":{"next":""}}`), nil
		case "/v1/betaAppReviewSubmissions":
			return statusOKJSON(`{"data":[{"type":"betaAppReviewSubmissions","id":"beta-sub-2","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-20T01:00:00Z"},"relationships":{"build":{"data":{"type":"builds","id":"build-2"}}}}],"links":{"next":""}}`), nil
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	})
}

func BenchmarkCollectDashboardOlderActiveReviewLatency(b *testing.B) {
	runStatusDashboardBenchmark(b, func(req *http.Request) (*http.Response, error) {
		if resp, ok := commonStatusHandler(req); ok {
			return resp, nil
		}
		switch req.URL.Path {
		case "/v1/builds":
			if req.URL.Query().Get("filter[betaAppReviewSubmission.betaReviewState]") != "" {
				return statusOKJSON(`{"data":[{"type":"builds","id":"build-1","attributes":{"version":"44","uploadedDate":"2026-02-19T00:00:00Z","processingState":"VALID"},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"prv-1"}}}}],"included":[{"type":"preReleaseVersions","id":"prv-1","attributes":{"version":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`), nil
			}
			return statusOKJSON(`{"data":[{"type":"builds","id":"build-2","attributes":{"version":"45","uploadedDate":"2026-02-20T00:00:00Z","processingState":"VALID"},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"prv-2"}},"buildBetaDetail":{"data":{"type":"buildBetaDetails","id":"bbd-2"}}}}],"included":[{"type":"preReleaseVersions","id":"prv-2","attributes":{"version":"1.2.3","platform":"IOS"}},{"type":"buildBetaDetails","id":"bbd-2","attributes":{"internalBuildState":"IN_BETA_TESTING","externalBuildState":"IN_BETA_TESTING"}}],"links":{"next":""}}`), nil
		case "/v1/betaAppReviewSubmissions":
			if req.URL.Query().Get("filter[build]") == "build-1" {
				return statusOKJSON(`{"data":[{"type":"betaAppReviewSubmissions","id":"beta-sub-1","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-19T01:00:00Z"},"relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}],"links":{"next":""}}`), nil
			}
			return statusOKJSON(`{"data":[],"links":{"next":""}}`), nil
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	})
}

func BenchmarkCollectDashboardMissingBuildFallbacksLatency(b *testing.B) {
	runStatusDashboardBenchmark(b, func(req *http.Request) (*http.Response, error) {
		if resp, ok := commonStatusHandler(req); ok {
			return resp, nil
		}
		switch {
		case req.URL.Path == "/v1/builds":
			if req.URL.Query().Get("filter[betaAppReviewSubmission.betaReviewState]") != "" {
				return statusOKJSON(`{"data":[{"type":"builds","id":"build-2","attributes":{"version":"45","uploadedDate":"2026-02-20T00:00:00Z","processingState":"VALID"},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"prv-2"}}}}],"included":[{"type":"preReleaseVersions","id":"prv-2","attributes":{"version":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`), nil
			}
			return statusOKJSON(`{"data":[{"type":"builds","id":"build-2","attributes":{"version":"45","uploadedDate":"2026-02-20T00:00:00Z","processingState":"VALID"},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"prv-2"}},"buildBetaDetail":{"data":{"type":"buildBetaDetails","id":"bbd-2"}}}}],"included":[{"type":"preReleaseVersions","id":"prv-2","attributes":{"version":"1.2.3","platform":"IOS"}},{"type":"buildBetaDetails","id":"bbd-2","attributes":{"internalBuildState":"IN_BETA_TESTING","externalBuildState":"IN_BETA_TESTING"}}],"links":{"next":""}}`), nil
		case req.URL.Path == "/v1/betaAppReviewSubmissions":
			return statusOKJSON(`{"data":[
				{"type":"betaAppReviewSubmissions","id":"waiting-1","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-20T06:00:00Z"}},
				{"type":"betaAppReviewSubmissions","id":"waiting-2","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-20T05:00:00Z"}},
				{"type":"betaAppReviewSubmissions","id":"waiting-3","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-20T04:00:00Z"}},
				{"type":"betaAppReviewSubmissions","id":"waiting-4","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-20T03:00:00Z"}},
				{"type":"betaAppReviewSubmissions","id":"waiting-5","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-20T02:00:00Z"}},
				{"type":"betaAppReviewSubmissions","id":"waiting-6","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-20T01:00:00Z"}}
			],"links":{"next":""}}`), nil
		case strings.HasPrefix(req.URL.Path, "/v1/betaAppReviewSubmissions/") && strings.HasSuffix(req.URL.Path, "/build"):
			id := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/v1/betaAppReviewSubmissions/"), "/build")
			return statusOKJSON(fmt.Sprintf(`{"data":{"type":"builds","id":"review-build-%s","attributes":{"version":"40","uploadedDate":"2026-02-19T00:00:00Z","processingState":"VALID"}}}`, id)), nil
		case strings.HasPrefix(req.URL.Path, "/v1/builds/review-build-") && strings.HasSuffix(req.URL.Path, "/preReleaseVersion"):
			version := "2.0.0"
			if strings.Contains(req.URL.Path, "waiting-6") {
				version = "1.2.3"
			}
			return statusOKJSON(fmt.Sprintf(`{"data":{"type":"preReleaseVersions","id":"prv-%s","attributes":{"version":"%s","platform":"IOS"}}}`, version, version)), nil
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	})
}

func TestCollectDashboardOverlapsLatestAndActiveBuildWaves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var latestOnce, activeOnce, preOnce, subsOnce sync.Once
		latestStarted := make(chan struct{})
		activeStarted := make(chan struct{})
		preStarted := make(chan struct{})
		subsStarted := make(chan struct{})

		client := newStatusBenchmarkClient(t, statusRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if resp, ok := commonStatusHandler(req); ok {
				return resp, nil
			}
			switch req.URL.Path {
			case "/v1/builds":
				if req.URL.Query().Get("filter[betaAppReviewSubmission.betaReviewState]") != "" {
					activeOnce.Do(func() { close(activeStarted) })
					select {
					case <-latestStarted:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
					return statusOKJSON(`{"data":[{"type":"builds","id":"build-1","attributes":{"version":"44","uploadedDate":"2026-02-19T00:00:00Z","processingState":"VALID"},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"prv-1"}}}}],"included":[{"type":"preReleaseVersions","id":"prv-1","attributes":{"version":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`), nil
				}
				latestOnce.Do(func() { close(latestStarted) })
				select {
				case <-activeStarted:
				case <-req.Context().Done():
					return nil, req.Context().Err()
				}
				return statusOKJSON(`{"data":[{"type":"builds","id":"build-2","attributes":{"version":"45","uploadedDate":"2026-02-20T00:00:00Z","processingState":"VALID"},"relationships":{"buildBetaDetail":{"data":{"type":"buildBetaDetails","id":"bbd-2"}}}}],"included":[{"type":"buildBetaDetails","id":"bbd-2","attributes":{"internalBuildState":"IN_BETA_TESTING","externalBuildState":"IN_BETA_TESTING"}}],"links":{"next":""}}`), nil
			case "/v1/builds/build-2/preReleaseVersion":
				preOnce.Do(func() { close(preStarted) })
				select {
				case <-subsStarted:
				case <-req.Context().Done():
					return nil, req.Context().Err()
				}
				return statusOKJSON(`{"data":{"type":"preReleaseVersions","id":"prv-2","attributes":{"version":"1.2.3","platform":"IOS"}}}`), nil
			case "/v1/betaAppReviewSubmissions":
				subsOnce.Do(func() { close(subsStarted) })
				select {
				case <-preStarted:
				case <-req.Context().Done():
					return nil, req.Context().Err()
				}
				if req.URL.Query().Get("filter[build]") == "build-1" {
					return statusOKJSON(`{"data":[{"type":"betaAppReviewSubmissions","id":"waiting-1","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-19T01:00:00Z"},"relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}],"links":{"next":""}}`), nil
				}
				return statusOKJSON(`{"data":[],"links":{"next":""}}`), nil
			default:
				return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			}
		}))

		includes, err := parseInclude("")
		if err != nil {
			t.Fatalf("parseInclude: %v", err)
		}
		resp, err := collectDashboard(context.Background(), client, "app-1", "IOS", includes, false)
		if err != nil {
			t.Fatalf("collectDashboard: %v", err)
		}
		if resp.Builds == nil || resp.Builds.Latest == nil || resp.Builds.Latest.Version != "1.2.3" {
			t.Fatalf("expected latest build version from preReleaseVersion, got %+v", resp.Builds)
		}
		if resp.TestFlight == nil || resp.TestFlight.BetaReviewSubmission == nil {
			t.Fatalf("expected testflight betaReviewSubmission, got %+v", resp.TestFlight)
		}
		if got := resp.TestFlight.BetaReviewSubmission; got.ID != "waiting-1" || got.RelationToLatestBuild != "sameVersionTrain" {
			t.Fatalf("expected waiting-1 on sameVersionTrain, got %+v", got)
		}
	})
}

func TestCollectDashboardConcurrentMissingBuildPrefetches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var inFlight atomic.Int32
		release := make(chan struct{})

		client := newStatusBenchmarkClient(t, statusRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if resp, ok := commonStatusHandler(req); ok {
				return resp, nil
			}
			switch {
			case req.URL.Path == "/v1/builds":
				if req.URL.Query().Get("filter[betaAppReviewSubmission.betaReviewState]") != "" {
					return statusOKJSON(`{"data":[{"type":"builds","id":"build-2","attributes":{"version":"45","uploadedDate":"2026-02-20T00:00:00Z","processingState":"VALID"},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"prv-2"}}}}],"included":[{"type":"preReleaseVersions","id":"prv-2","attributes":{"version":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`), nil
				}
				return statusOKJSON(`{"data":[{"type":"builds","id":"build-2","attributes":{"version":"45","uploadedDate":"2026-02-20T00:00:00Z","processingState":"VALID"},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"prv-2"}},"buildBetaDetail":{"data":{"type":"buildBetaDetails","id":"bbd-2"}}}}],"included":[{"type":"preReleaseVersions","id":"prv-2","attributes":{"version":"1.2.3","platform":"IOS"}},{"type":"buildBetaDetails","id":"bbd-2","attributes":{"internalBuildState":"IN_BETA_TESTING","externalBuildState":"IN_BETA_TESTING"}}],"links":{"next":""}}`), nil
			case req.URL.Path == "/v1/betaAppReviewSubmissions":
				return statusOKJSON(`{"data":[
					{"type":"betaAppReviewSubmissions","id":"waiting-1","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-20T06:00:00Z"}},
					{"type":"betaAppReviewSubmissions","id":"waiting-2","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-20T05:00:00Z"}},
					{"type":"betaAppReviewSubmissions","id":"waiting-3","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-20T04:00:00Z"}},
					{"type":"betaAppReviewSubmissions","id":"waiting-4","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-20T03:00:00Z"}},
					{"type":"betaAppReviewSubmissions","id":"waiting-5","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-20T02:00:00Z"}},
					{"type":"betaAppReviewSubmissions","id":"waiting-6","attributes":{"betaReviewState":"WAITING_FOR_REVIEW","submittedDate":"2026-02-20T01:00:00Z"}}
				],"links":{"next":""}}`), nil
			case strings.HasPrefix(req.URL.Path, "/v1/betaAppReviewSubmissions/") && strings.HasSuffix(req.URL.Path, "/build"):
				id := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/v1/betaAppReviewSubmissions/"), "/build")
				if id != "waiting-6" {
					inFlight.Add(1)
					select {
					case <-release:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
				}
				return statusOKJSON(fmt.Sprintf(`{"data":{"type":"builds","id":"review-build-%s","attributes":{"version":"40","uploadedDate":"2026-02-19T00:00:00Z","processingState":"VALID"}}}`, id)), nil
			case strings.HasPrefix(req.URL.Path, "/v1/builds/review-build-") && strings.HasSuffix(req.URL.Path, "/preReleaseVersion"):
				version := "2.0.0"
				if strings.Contains(req.URL.Path, "waiting-6") {
					version = "1.2.3"
				}
				return statusOKJSON(fmt.Sprintf(`{"data":{"type":"preReleaseVersions","id":"prv-%s","attributes":{"version":"%s","platform":"IOS"}}}`, version, version)), nil
			default:
				return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			}
		}))

		includes, err := parseInclude("")
		if err != nil {
			t.Fatalf("parseInclude: %v", err)
		}

		type result struct {
			resp *dashboardResponse
			err  error
		}
		done := make(chan result, 1)
		go func() {
			resp, err := collectDashboard(context.Background(), client, "app-1", "IOS", includes, false)
			done <- result{resp: resp, err: err}
		}()

		synctest.Wait()
		if got := inFlight.Load(); got != maxBetaReviewBuildPrefetches {
			close(release)
			<-done
			t.Fatalf("prefetch requests in flight = %d, want %d", got, maxBetaReviewBuildPrefetches)
		}
		close(release)

		res := <-done
		if res.err != nil {
			t.Fatalf("collectDashboard: %v", res.err)
		}
		if res.resp.TestFlight == nil || res.resp.TestFlight.BetaReviewSubmission == nil {
			t.Fatalf("expected betaReviewSubmission, got %+v", res.resp.TestFlight)
		}
		if got := res.resp.TestFlight.BetaReviewSubmission; got.ID != "waiting-6" || got.RelationToLatestBuild != "sameVersionTrain" {
			t.Fatalf("expected waiting-6 fallback to match sameVersionTrain, got %+v", got)
		}
	})
}
