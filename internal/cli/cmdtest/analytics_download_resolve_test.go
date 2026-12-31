package cmdtest

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const (
	analyticsResolveOngoingID  = "22222222-2222-2222-2222-222222222222"
	analyticsResolveSnapshotID = "33333333-3333-3333-3333-333333333333"
	analyticsResolveStoppedID  = "44444444-4444-4444-4444-444444444444"
)

func runAnalyticsResolve(t *testing.T, server *httptest.Server, args ...string) (string, string, int) {
	t.Helper()
	d, stdout, stderr := newTestDeps(t, stubServerClient(t, server))
	d.Now = func() time.Time { return time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC) }
	code := rootcmd.RunWithDeps(args, "1.2.3", d)
	return stdout.String(), stderr.String(), code
}

func TestAnalyticsDownloadResolvesReport(t *testing.T) {
	setupAnalyticsResourceIDAuth(t)
	const report = "Date\tImpressions\n2026-11-20\t42\n"
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write([]byte(report)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	reportsPath := "/v1/analyticsReportRequests/" + analyticsResolveOngoingID + "/reports"
	var requestsMu sync.Mutex
	var requests []string
	var lateSizeMismatch atomic.Bool
	var onInstances, onLateSegments atomic.Pointer[func()]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requestsMu.Lock()
		requests = append(requests, req.URL.Path+"?"+req.URL.RawQuery)
		requestsMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch req.URL.Path + "?" + req.URL.RawQuery {
		case "/v1/apps/123456789/analyticsReportRequests?limit=200":
			fmt.Fprintf(w, `{"data":[
				{"type":"analyticsReportRequests","id":%q,"attributes":{"accessType":"ONE_TIME_SNAPSHOT"}},
				{"type":"analyticsReportRequests","id":%q,"attributes":{"accessType":"ONGOING","stoppedDueToInactivity":true}},
				{"type":"analyticsReportRequests","id":%q,"attributes":{"accessType":"ONGOING","stoppedDueToInactivity":false}}
			],"links":{}}`, analyticsResolveSnapshotID, analyticsResolveStoppedID, analyticsResolveOngoingID)
		case reportsPath + "?limit=200":
			fmt.Fprintf(w, `{"data":[{"type":"analyticsReports","id":"r-sessions","attributes":{"name":"App Sessions","category":"APP_USAGE"}}],"links":{"next":%q}}`, "https://api.appstoreconnect.apple.com"+reportsPath+"?cursor=2")
		case reportsPath + "?cursor=2":
			fmt.Fprint(w, `{"data":[
				{"type":"analyticsReports","id":"r-detailed","attributes":{"name":"App Store Discovery and Engagement Detailed","category":"APP_STORE_ENGAGEMENT"}},
				{"type":"analyticsReports","id":"r-discovery","attributes":{"name":"App Store Discovery and Engagement","category":"APP_STORE_ENGAGEMENT"}}
			],"links":{}}`)
		case "/v1/analyticsReports/r-discovery/instances?filter%5Bgranularity%5D=WEEKLY&limit=200":
			if hook := onInstances.Swap(nil); hook != nil {
				(*hook)()
			}
			fmt.Fprint(w, `{"data":[
				{"type":"analyticsReportInstances","id":"i-late","attributes":{"processingDate":"2026-11-30","granularity":"WEEKLY"}},
				{"type":"analyticsReportInstances","id":"i-old","attributes":{"processingDate":"2026-11-15","granularity":"WEEKLY"}},
				{"type":"analyticsReportInstances","id":"i-early","attributes":{"processingDate":"2026-11-16","granularity":"WEEKLY"}}
			],"links":{}}`)
		case "/v1/analyticsReportInstances/i-early/segments?limit=200", "/v1/analyticsReportInstances/i-late/segments?limit=200":
			id := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/v1/analyticsReportInstances/"), "/segments")
			size := 0
			if id == "i-late" && lateSizeMismatch.Load() {
				size = 1
				if hook := onLateSegments.Swap(nil); hook != nil {
					(*hook)()
				}
			}
			fmt.Fprintf(w, `{"data":[{"type":"analyticsReportSegments","id":"seg-%s","attributes":{"url":"https://mzstatic.com/%s.gz","sizeInBytes":%d}}],"links":{}}`, id, id, size)
		case "/i-early.gz?", "/i-late.gz?":
			if req.Header.Get("Authorization") != "" {
				t.Errorf("report download sent Authorization")
			}
			_, _ = w.Write(compressed.Bytes())
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			http.NotFound(w, req)
		}
	}))
	defer server.Close()

	destination := filepath.Join(t.TempDir(), "discovery")
	args := []string{
		"analytics", "download",
		"--app", "123456789", "--report", "app store discovery and engagement", "--category", "app_store_engagement",
		"--granularity", "weekly", "--since", "15d", "--output-dir", destination, "--decompress",
	}

	lateSizeMismatch.Store(true)
	stdout, stderr, code := runAnalyticsResolve(t, server, args...)
	if code != rootcmd.ExitError || stdout != "" || !strings.Contains(stderr, `instance "i-late"`) || !strings.Contains(stderr, "size mismatch") {
		t.Fatalf("failed download: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed download left output directory: %v", err)
	}
	// A file that someone else puts into the new directory must survive the cleanup.
	notes := filepath.Join(destination, "notes.txt")
	addNotes := func() {
		if err := os.WriteFile(notes, []byte("mine"), 0o600); err != nil {
			t.Error(err)
		}
	}
	onLateSegments.Store(&addNotes)
	if _, stderr, code = runAnalyticsResolve(t, server, args...); code != rootcmd.ExitError || !strings.Contains(stderr, "size mismatch") || !strings.Contains(stderr, "notes.txt") {
		t.Fatalf("failed download beside another file: code=%d stderr=%q", code, stderr)
	}
	if entries, err := os.ReadDir(destination); err != nil || len(entries) != 1 || entries[0].Name() != "notes.txt" {
		t.Fatalf("failed download left %v (%v), want only notes.txt", entries, err)
	}
	if err := os.Remove(notes); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code = runAnalyticsResolve(t, server, args...); code != rootcmd.ExitError || !strings.Contains(stderr, "size mismatch") {
		t.Fatalf("failed download into an empty directory: code=%d stderr=%q", code, stderr)
	}
	if entries, err := os.ReadDir(destination); err != nil || len(entries) != 0 {
		t.Fatalf("failed download left %v in the empty directory (%v)", entries, err)
	}

	lateSizeMismatch.Store(false)
	if runtime.GOOS != "windows" { // Windows cannot rename an open directory.
		other, moved := t.TempDir(), destination+"-moved"
		swap := func() {
			if err := errors.Join(os.Rename(destination, moved), os.Symlink(other, destination)); err != nil {
				t.Error(err)
			}
		}
		onInstances.Store(&swap)
		if stdout, stderr, code = runAnalyticsResolve(t, server, args...); code != rootcmd.ExitError || stdout != "" {
			t.Fatalf("download into a replaced directory: code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		for _, directory := range []string{other, moved} {
			if entries, err := os.ReadDir(directory); err != nil || len(entries) != 0 {
				t.Fatalf("download into a replaced directory left %v in %s (%v)", entries, directory, err)
			}
		}
		if err := errors.Join(os.Remove(destination), os.Rename(moved, destination)); err != nil {
			t.Fatal(err)
		}
	}
	requestsMu.Lock()
	requests = nil
	requestsMu.Unlock()
	stdout, stderr, code = runAnalyticsResolve(t, server, args...)
	if code != 0 || stderr != "" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	requestsMu.Lock()
	gotRequests := slices.Clone(requests)
	requestsMu.Unlock()
	if len(gotRequests) != 8 {
		t.Fatalf("made %d requests, want 8: %v", len(gotRequests), gotRequests)
	}

	var receipt asc.AnalyticsReportResolvedDownloadResult
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("decode receipt %q: %v", stdout, err)
	}
	if receipt.AppID != "123456789" || receipt.RequestID != analyticsResolveOngoingID || receipt.AccessType != "ONGOING" ||
		receipt.ReportID != "r-discovery" || receipt.ReportName != "App Store Discovery and Engagement" || receipt.Category != "APP_STORE_ENGAGEMENT" ||
		receipt.Granularity != "WEEKLY" || receipt.Since != "2026-11-16" || receipt.OutputDir != destination {
		t.Fatalf("unexpected receipt: %s", stdout)
	}
	if got := []string{receipt.Instances[0].InstanceID, receipt.Instances[1].InstanceID}; len(receipt.Instances) != 2 || !slices.Equal(got, []string{"i-early", "i-late"}) {
		t.Fatalf("instances = %+v, want i-early then i-late", receipt.Instances)
	}
	for _, instance := range receipt.Instances {
		if filepath.Dir(instance.OutputDir) != destination || len(instance.Segments) != 1 {
			t.Fatalf("unexpected instance receipt: %+v", instance)
		}
		segment := instance.Segments[0]
		for path, want := range map[string]string{segment.FilePath: compressed.String(), segment.DecompressedPath: report} {
			if filepath.Dir(path) != instance.OutputDir {
				t.Fatalf("file %q escaped %q", path, instance.OutputDir)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != want {
				t.Fatalf("file %q = %q, %v", path, got, err)
			}
		}
	}
}

func TestAnalyticsDownloadResolveWithoutRequest(t *testing.T) {
	setupAnalyticsResourceIDAuth(t)
	requestsPath := "/v1/apps/123456789/analyticsReportRequests"
	for _, test := range []struct {
		name         string
		args         []string
		wantCode     int
		wantErr      string
		wantHint     string
		wantJSONHint string
	}{
		{
			name:         "no active request",
			wantCode:     rootcmd.ExitNotFound,
			wantErr:      `Error: analytics download: no active analytics report request for app "123456789"` + "\n",
			wantHint:     `Create one with asc analytics request --app "123456789" --access-type ONGOING --reuse-existing, or add --create-request. Apple then needs up to 48 hours to produce the first reports.`,
			wantJSONHint: "Create one with asc analytics request --app APP_ID --access-type ONGOING --reuse-existing, or add --create-request. Apple then needs up to 48 hours to produce the first reports.",
		},
		{
			name:         "create request",
			args:         []string{"--create-request"},
			wantCode:     rootcmd.ExitError,
			wantErr:      fmt.Sprintf("Error: analytics download: created analytics report request %q; Apple has not produced its reports yet\n", analyticsResolveOngoingID),
			wantHint:     "Apple needs up to 48 hours to produce the first reports; rerun the same command later without --create-request.",
			wantJSONHint: "Apple needs up to 48 hours to produce the first reports; rerun the same command later without --create-request.",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == http.MethodGet && req.URL.Path == requestsPath:
					fmt.Fprintf(w, `{"data":[{"type":"analyticsReportRequests","id":%q,"attributes":{"accessType":"ONGOING","stoppedDueToInactivity":true}}],"links":{}}`, analyticsResolveStoppedID)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/analyticsReportRequests":
					posts.Add(1)
					body, _ := io.ReadAll(req.Body)
					if !strings.Contains(string(body), `"accessType":"ONGOING"`) || !strings.Contains(string(body), `"id":"123456789"`) {
						t.Errorf("create body = %s", body)
					}
					w.WriteHeader(http.StatusCreated)
					fmt.Fprintf(w, `{"data":{"type":"analyticsReportRequests","id":%q,"attributes":{"accessType":"ONGOING"}}}`, analyticsResolveOngoingID)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/analyticsReportRequests/"+analyticsResolveOngoingID+"/reports":
					fmt.Fprint(w, `{"data":[],"links":{}}`)
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
					http.NotFound(w, req)
				}
			}))
			defer server.Close()

			missingParent := filepath.Join(t.TempDir(), "new")
			destination := filepath.Join(missingParent, "deep", "report")
			args := append([]string{"analytics", "download", "--app", "123456789", "--report", "App Sessions", "--since", "2026-11-01", "--output-dir", destination}, test.args...)
			stdout, stderr, code := runAnalyticsResolve(t, server, args...)
			if code != test.wantCode || stdout != "" || stderr != test.wantErr+"Hint: "+test.wantHint+"\n" {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
			if wantPosts := int32(len(test.args)); posts.Load() != wantPosts {
				t.Fatalf("POST count = %d, want %d", posts.Load(), wantPosts)
			}
			if _, err := os.Lstat(missingParent); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("output directory parent stat = %v, want not created", err)
			}

			_, stderr, _ = runAnalyticsResolve(t, server, append([]string{"--error-format", "json"}, args...)...)
			var envelope struct {
				Error struct {
					Hint string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil || envelope.Error.Hint != test.wantJSONHint {
				t.Fatalf("JSON hint = %q (decode error %v), want %q", envelope.Error.Hint, err, test.wantJSONHint)
			}
		})
	}
}

func TestAnalyticsDownloadResolveFlags(t *testing.T) {
	setupAnalyticsResourceIDAuth(t)
	base := []string{"analytics", "download", "--app", "123456789", "--report", "App Sessions", "--since", "30d", "--output-dir", "report"}
	noClient := func() (*asc.Client, error) {
		t.Fatal("invalid flags requested an authenticated client")
		return nil, nil
	}
	without := func(name string) []string {
		i := slices.Index(base, name)
		return slices.Delete(slices.Clone(base), i, i+2)
	}
	for _, test := range []struct {
		args []string
		want string
	}{
		{append(slices.Clone(base), "--request-id", analyticsViewRequestID), "--report cannot be combined with --request-id"},
		{append(slices.Clone(base), "--instance-id", "instance-1"), "--report cannot be combined with --instance-id"},
		{append(slices.Clone(base), "--all-segments"), "--report cannot be combined with --all-segments"},
		{[]string{"analytics", "download", "--since", "30d", "--request-id", analyticsViewRequestID, "--instance-id", "instance-1"}, "--since cannot be combined with --request-id"},
		{without("--report"), "--report is required"},
		{without("--since"), "--since is required"},
		{without("--output-dir"), "--output-dir is required"},
		{append(slices.Clone(base), "--since", "last month"), "--since must be a number of days such as 30d, or a YYYY-MM-DD date"},
		{append(slices.Clone(base), "--granularity", "DAILY,WEEKLY"), "--granularity must be one of: DAILY, WEEKLY, MONTHLY"},
		{append(slices.Clone(base), "--category", "SALES"), "--category must be one of: APP_USAGE, APP_STORE_ENGAGEMENT, COMMERCE, FRAMEWORK_USAGE, PERFORMANCE"},
	} {
		assertUsageExitWithDeps(t, noClient, test.args, test.want)
	}
}
