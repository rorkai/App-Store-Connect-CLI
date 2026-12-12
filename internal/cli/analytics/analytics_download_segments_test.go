package analytics

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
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
				_, err := downloadAnalyticsReportToFile(t.Context(), shared.DefaultDeps(), client, "https://mzstatic.com/segment.gz", path)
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
