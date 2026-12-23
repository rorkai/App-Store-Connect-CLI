package analytics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
)

func TestAnalyticsDownloadSegmentHeaderDeadline(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_TIMEOUT_SECONDS", "")
	t.Setenv("ASC_UPLOAD_TIMEOUT", "1m")
	segment := compareGzipFixture(t, "Date\tCount\n2026-01-01\t1\n")
	for _, timeout := range []string{"", "30s"} {
		t.Run("ASC_TIMEOUT="+timeout, func(t *testing.T) {
			t.Setenv("ASC_TIMEOUT", timeout)
			client := newCompareTransportClient(t, compareRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(31 * time.Second):
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(segment))}, nil
				}
			}))
			path := filepath.Join(t.TempDir(), "segment.gz")
			synctest.Test(t, func(t *testing.T) {
				_, err := downloadAnalyticsReportToFile(t.Context(), shared.DefaultDeps(), client, asc.AnalyticsReportSegmentAttributes{URL: "https://mzstatic.com/segment.gz"}, path)
				if timeout != "" {
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("expected explicit header timeout, got %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, segment) {
					t.Fatalf("downloaded %d bytes, want %d matching bytes, err %v", len(got), len(segment), err)
				}
			})
		})
	}
}

func TestDownloadAnalyticsInstanceWithoutNoReplaceRename(t *testing.T) {
	previous := renameNoReplaceInRoot
	t.Cleanup(func() { renameNoReplaceInRoot = previous })
	renameNoReplaceInRoot = func(*os.Root, string, string) error {
		return secureopen.ErrRenameNoReplaceUnsupported
	}
	segment := compareGzipFixture(t, "Date\tCount\n2026-11-23\t12\n")
	client := newCompareHTTPClient(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/analyticsReportInstances/instance-1/segments":
			fmt.Fprint(w, `{"data":[{"type":"analyticsReportSegments","id":"seg-1","attributes":{"url":"https://mzstatic.com/one.gz"}}],"links":{}}`)
		case "/one.gz":
			_, _ = w.Write(segment)
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
			http.NotFound(w, req)
		}
	})
	d := shared.DefaultDeps()
	d.Client = func() (*asc.Client, error) { return client, nil }
	d.IO = &shared.IO{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}}
	parent := t.TempDir()
	destination := filepath.Join(parent, "report")

	_, err := downloadAnalyticsInstance(context.Background(), d, "11111111-2222-3333-4444-555555555555", "instance-1", destination, false)

	want := fmt.Sprintf("publish output directory %q: this filesystem has no atomic no-replace rename, which --all-segments needs; nothing was saved", destination)
	if err == nil || err.Error() != want || !errors.Is(err, secureopen.ErrRenameNoReplaceUnsupported) {
		t.Fatalf("error = %v, want %q wrapping the unsupported rename", err, want)
	}
	hinted, ok := errors.AsType[*shared.HintedError](err)
	if wantHint := "Choose an --output-dir on a local filesystem, or download one segment at a time with --segment-id SEGMENT_ID."; !ok || hinted.Hint != wantHint {
		t.Fatalf("hint = %+v, want %q", hinted, wantHint)
	}
	if recovery := shared.JSONRecoveryHint(err); recovery != hinted.Hint {
		t.Fatalf("JSON recovery = %q, want the same safe local-filesystem hint", recovery)
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
		t.Fatalf("output parent holds %v (%v), want neither the destination nor the staging directory", entries, err)
	}
}

func TestRunAnalyticsResolvedDownloadReusesClientAndBoundsConcurrency(t *testing.T) {
	const requestID = "22222222-2222-2222-2222-222222222222"
	segment := compareGzipFixture(t, "Date\tCount\n2026-11-23\t12\n")
	destination := filepath.Join(t.TempDir(), "sessions")

	synctest.Test(t, func(t *testing.T) {
		var inFlight, maxInFlight atomic.Int32
		reachedLimit := make(chan struct{})
		var closeReachedOnce sync.Once
		jsonResponse := func(body string) *http.Response {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}
		}
		client := newCompareTransportClient(t, compareRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.Path == "/v1/apps/123456789/analyticsReportRequests":
				return jsonResponse(fmt.Sprintf(`{"data":[{"type":"analyticsReportRequests","id":%q,"attributes":{"accessType":"ONGOING","stoppedDueToInactivity":false}}],"links":{}}`, requestID)), nil
			case req.URL.Path == "/v1/analyticsReportRequests/"+requestID+"/reports":
				return jsonResponse(`{"data":[{"type":"analyticsReports","id":"r-sessions","attributes":{"name":"App Sessions","category":"APP_USAGE"}}],"links":{}}`), nil
			case req.URL.Path == "/v1/analyticsReports/r-sessions/instances":
				return jsonResponse(`{"data":[
					{"type":"analyticsReportInstances","id":"i-6","attributes":{"processingDate":"2026-11-26","granularity":"DAILY"}},
					{"type":"analyticsReportInstances","id":"i-1","attributes":{"processingDate":"2026-11-21","granularity":"DAILY"}},
					{"type":"analyticsReportInstances","id":"i-4","attributes":{"processingDate":"2026-11-24","granularity":"DAILY"}},
					{"type":"analyticsReportInstances","id":"i-2","attributes":{"processingDate":"2026-11-22","granularity":"DAILY"}},
					{"type":"analyticsReportInstances","id":"i-5","attributes":{"processingDate":"2026-11-25","granularity":"DAILY"}},
					{"type":"analyticsReportInstances","id":"i-3","attributes":{"processingDate":"2026-11-23","granularity":"DAILY"}}
				],"links":{}}`), nil
			case strings.HasPrefix(req.URL.Path, "/v1/analyticsReportInstances/") && strings.HasSuffix(req.URL.Path, "/segments"):
				id := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/v1/analyticsReportInstances/"), "/segments")
				return jsonResponse(fmt.Sprintf(`{"data":[
					{"type":"analyticsReportSegments","id":"seg-%s-1","attributes":{"url":"https://mzstatic.com/%s-1.gz"}},
					{"type":"analyticsReportSegments","id":"seg-%s-2","attributes":{"url":"https://mzstatic.com/%s-2.gz"}}
				],"links":{}}`, id, id, id, id)), nil
			case strings.HasSuffix(req.URL.Path, ".gz"):
				current := inFlight.Add(1)
				defer inFlight.Add(-1)
				for {
					seen := maxInFlight.Load()
					if current <= seen || maxInFlight.CompareAndSwap(seen, current) {
						break
					}
				}
				if current == analyticsDownloadConcurrency {
					closeReachedOnce.Do(func() { close(reachedLimit) })
				}
				select {
				case <-reachedLimit:
				case <-req.Context().Done():
					return nil, req.Context().Err()
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(segment))}, nil
			default:
				t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
		}))

		var clientCalls atomic.Int32
		var out, errOut bytes.Buffer
		d := shared.DefaultDeps()
		d.Client = func() (*asc.Client, error) {
			clientCalls.Add(1)
			return client, nil
		}
		d.Now = func() time.Time { return time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC) }
		d.IO = &shared.IO{Out: &out, ErrOut: &errOut}

		err := runAnalyticsResolvedDownload(t.Context(), d, analyticsResolvedDownload{
			app:          "123456789",
			report:       "App Sessions",
			granularity:  "DAILY",
			since:        "30d",
			outputDir:    destination,
			outputFormat: "json",
		})
		if err != nil {
			t.Fatalf("runAnalyticsResolvedDownload() error = %v", err)
		}
		if calls := clientCalls.Load(); calls != 1 {
			t.Fatalf("d.Client() called %d times, want 1", calls)
		}
		if peak := maxInFlight.Load(); peak != analyticsDownloadConcurrency {
			t.Fatalf("peak concurrent segment downloads = %d, want %d", peak, analyticsDownloadConcurrency)
		}

		var receipt asc.AnalyticsReportResolvedDownloadResult
		if err := json.Unmarshal(out.Bytes(), &receipt); err != nil {
			t.Fatalf("decode receipt %q: %v", out.String(), err)
		}
		wantIDs := []string{"i-1", "i-2", "i-3", "i-4", "i-5", "i-6"}
		gotIDs := make([]string, len(receipt.Instances))
		for i, instance := range receipt.Instances {
			gotIDs[i] = instance.InstanceID
			wantSegs := []string{fmt.Sprintf("seg-%s-1", instance.InstanceID), fmt.Sprintf("seg-%s-2", instance.InstanceID)}
			gotSegs := make([]string, len(instance.Segments))
			for j, seg := range instance.Segments {
				gotSegs[j] = seg.SegmentID
				if got, err := os.ReadFile(seg.FilePath); err != nil || !bytes.Equal(got, segment) {
					t.Fatalf("segment %s file %q: len=%d err=%v", seg.SegmentID, seg.FilePath, len(got), err)
				}
			}
			if !slices.Equal(gotSegs, wantSegs) {
				t.Fatalf("instance %s segments = %v, want %v", instance.InstanceID, gotSegs, wantSegs)
			}
		}
		if !slices.Equal(gotIDs, wantIDs) {
			t.Fatalf("instance order = %v, want %v", gotIDs, wantIDs)
		}
	})
}

// seg-2 fails first and cancels seg-3; seg-1 keeps running and fails later.
// The reported error must be seg-1's, as in a sequential download.
func TestDownloadAnalyticsInstanceReportsFirstSegmentErrorAndCleansStaging(t *testing.T) {
	segment := compareGzipFixture(t, "Date\tCount\n2026-11-23\t12\n")
	parent := t.TempDir()
	destination := filepath.Join(parent, "report")

	synctest.Test(t, func(t *testing.T) {
		threeStarted := make(chan struct{})
		threeCanceled := make(chan struct{})
		var oneCanceled atomic.Bool
		client := newCompareTransportClient(t, compareRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/v1/analyticsReportInstances/instance-1/segments":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body: io.NopCloser(strings.NewReader(`{"data":[
						{"type":"analyticsReportSegments","id":"seg-1","attributes":{"url":"https://mzstatic.com/one.gz","sizeInBytes":1}},
						{"type":"analyticsReportSegments","id":"seg-2","attributes":{"url":"https://mzstatic.com/two.gz","sizeInBytes":1}},
						{"type":"analyticsReportSegments","id":"seg-3","attributes":{"url":"https://mzstatic.com/three.gz"}}
					],"links":{}}`)),
				}, nil
			case "/one.gz":
				select {
				case <-threeCanceled:
				case <-req.Context().Done():
					oneCanceled.Store(true)
					return nil, req.Context().Err()
				}
			case "/two.gz":
				<-threeStarted
			case "/three.gz":
				close(threeStarted)
				<-req.Context().Done()
				close(threeCanceled)
				return nil, req.Context().Err()
			default:
				t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(segment))}, nil
		}))

		d := shared.DefaultDeps()
		d.Client = func() (*asc.Client, error) { return client, nil }
		d.IO = &shared.IO{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}}

		_, err := downloadAnalyticsInstance(t.Context(), d, "11111111-2222-3333-4444-555555555555", "instance-1", destination, false)
		if err == nil || !strings.HasPrefix(err.Error(), `segment "seg-1": size mismatch`) {
			t.Fatalf("downloadAnalyticsInstance() error = %v, want seg-1 size mismatch", err)
		}
		if oneCanceled.Load() {
			t.Fatal("seg-2's failure canceled the earlier seg-1 download")
		}
	})
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
		t.Fatalf("output parent holds %v (%v), want neither destination nor staging directory", entries, err)
	}
}
