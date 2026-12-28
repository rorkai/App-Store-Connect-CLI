package assets

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestAssetsPreviewsUploadCommandRejectsSkipExistingWithReplace(t *testing.T) {
	d, stdout, stderr := newAssetsTestDeps(nil)
	cmd := NewAssetsPreviewsUploadCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--version-localization", "LOC_ID",
		"--path", "./previews",
		"--device-type", "IPHONE_65",
		"--skip-existing",
		"--replace",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	runErr := cmd.Exec(context.Background(), cmd.FlagSet.Args())

	if stdout.String() != "" {
		t.Fatalf("expected empty stdout, got %q", stdout.String())
	}
	if !errors.Is(runErr, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp, got %v", runErr)
	}
	if !strings.Contains(stderr.String(), "--skip-existing and --replace are mutually exclusive") {
		t.Fatalf("expected mutually exclusive error in stderr, got %q", stderr.String())
	}
}

func TestAssetsPreviewsUploadCommandRejectsUnsupportedFileBeforeAuth(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a-preview.mov", "b-poster.png"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("not-empty"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	clientCalled := false
	d, stdout, _ := newAssetsTestDeps(func() (*asc.Client, error) {
		clientCalled = true
		return &asc.Client{}, nil
	})
	cmd := assetsPreviewsUploadCommandWithDependencies(d, previewUploadDependencies{})
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--version-localization", "LOC_ID",
		"--path", dir,
		"--device-type", "IPHONE_65",
		"--replace",
		"--confirm",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	runErr := cmd.Exec(context.Background(), cmd.FlagSet.Args())

	if stdout.String() != "" {
		t.Fatalf("expected empty stdout, got %q", stdout.String())
	}
	if runErr == nil {
		t.Fatal("expected unsupported preview file error")
	}
	if !strings.Contains(runErr.Error(), `unsupported preview file extension ".png"`) {
		t.Fatalf("expected local file-type error before auth, got %v", runErr)
	}
	if clientCalled {
		t.Fatal("expected preview file validation before auth/client creation")
	}
}

func TestAssetsPreviewsUploadCommandRejectsMoreThanThreeFilesBeforeAuth(t *testing.T) {
	dir := t.TempDir()
	for i := 1; i <= 4; i++ {
		name := fmt.Sprintf("preview-%d.mov", i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	clientCalled := false
	d, stdout, _ := newAssetsTestDeps(func() (*asc.Client, error) {
		clientCalled = true
		return &asc.Client{}, nil
	})
	cmd := assetsPreviewsUploadCommandWithDependencies(d, previewUploadDependencies{})
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--version-localization", "LOC_ID",
		"--path", dir,
		"--device-type", "IPHONE_65",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	runErr := cmd.Exec(context.Background(), cmd.FlagSet.Args())

	if stdout.String() != "" {
		t.Fatalf("expected empty stdout, got %q", stdout.String())
	}
	if runErr == nil {
		t.Fatal("expected preview capacity error")
	}
	if !strings.Contains(runErr.Error(), "at most 3 files") {
		t.Fatalf("expected preview capacity error before auth, got %v", runErr)
	}
	if clientCalled {
		t.Fatal("expected preview capacity validation before auth/client creation")
	}
}

func TestDetectPreviewMimeType(t *testing.T) {
	tests := []struct {
		path    string
		want    string
		wantErr string
	}{
		{path: "preview.mov", want: "video/quicktime"},
		{path: "preview.m4v", want: "video/x-m4v"},
		{path: "preview.MP4", want: "video/mp4"},
		{path: "poster.png", wantErr: `unsupported preview file extension ".png"`},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			got, err := detectPreviewMimeType(tt.path)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("detectPreviewMimeType(%q) error = %v, want %q", tt.path, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("detectPreviewMimeType(%q) error: %v", tt.path, err)
			}
			if got != tt.want {
				t.Fatalf("detectPreviewMimeType(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

func TestUploadPreviewsRejectsUnsupportedFileBeforeRequests(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		content string
		replace bool
		dryRun  bool
		wantErr string
	}{
		{name: "replace", file: "poster.png", content: "not-empty", replace: true, wantErr: `unsupported preview file extension ".png"`},
		{name: "dry run", file: "poster.png", content: "not-empty", dryRun: true, wantErr: `unsupported preview file extension ".png"`},
		{name: "downloaded streaming playlist", file: "preview.mp4", content: "#EXTM3U\n#EXT-X-VERSION:7\n", replace: true, wantErr: "streaming playlist, not a video"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), tt.file)
			if err := os.WriteFile(filePath, []byte(tt.content), 0o600); err != nil {
				t.Fatalf("write invalid preview: %v", err)
			}

			requests := 0
			deleteRequests := 0
			client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.Method == http.MethodDelete {
					deleteRequests++
				}
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}))

			_, err := uploadPreviews(
				context.Background(),
				newAssetsUploadTestDeps(),
				client,
				"LOC_ID",
				"IPHONE_65",
				[]string{filePath},
				false,
				tt.replace,
				tt.dryRun,
				"",
			)
			if err == nil {
				t.Fatal("expected unsupported preview file error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("unexpected error: %v", err)
			}
			if requests != 0 {
				t.Fatalf("requests = %d, want 0", requests)
			}
			if deleteRequests != 0 {
				t.Fatalf("DELETE requests = %d, want 0", deleteRequests)
			}
		})
	}
}

func TestUploadPreviewsSkipExistingSyncsSortedOrder(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "01-first.mov")
	second := filepath.Join(dir, "02-second.mov")
	if err := os.WriteFile(first, []byte("first-preview"), 0o600); err != nil {
		t.Fatalf("write first preview: %v", err)
	}
	if err := os.WriteFile(second, []byte("second-preview"), 0o600); err != nil {
		t.Fatalf("write second preview: %v", err)
	}
	firstChecksum, err := computeFileChecksum(first)
	if err != nil {
		t.Fatalf("checksum first preview: %v", err)
	}
	secondChecksum, err := computeFileChecksum(second)
	if err != nil {
		t.Fatalf("checksum second preview: %v", err)
	}

	patched := make([][]string, 0, 1)
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}],"links":{}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(
				`{"data":[{"type":"appPreviews","id":"preview-second","attributes":{"fileName":"02-second.mov","sourceFileChecksum":"%s"}},{"type":"appPreviews","id":"preview-first","attributes":{"fileName":"01-first.mov","sourceFileChecksum":"%s"}}],"links":{}}`,
				secondChecksum, firstChecksum,
			))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/appPreviewSets/set-1/relationships/appPreviews":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviews","id":"preview-second"},{"type":"appPreviews","id":"preview-first"}],"links":{}}`)
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/appPreviewSets/set-1/relationships/appPreviews":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("read relationship body: %v", err)
			}
			var payload asc.RelationshipRequest
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("decode relationship body: %v", err)
			}
			ids := make([]string, 0, len(payload.Data))
			for _, item := range payload.Data {
				ids = append(ids, item.ID)
			}
			patched = append(patched, ids)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
		}
	}))

	result, err := uploadPreviews(
		context.Background(),
		newAssetsUploadTestDeps(),
		client,
		"LOC_ID",
		"IPHONE_65",
		[]string{first, second},
		true,
		false,
		false,
		"",
	)
	if err != nil {
		t.Fatalf("uploadPreviews() error: %v", err)
	}
	if len(patched) != 1 {
		t.Fatalf("expected exactly one preview order PATCH, got %d (%v)", len(patched), patched)
	}
	want := []string{"preview-first", "preview-second"}
	if !reflect.DeepEqual(patched[0], want) {
		t.Fatalf("preview order PATCH = %v, want %v", patched[0], want)
	}
	if len(result.Results) != 2 {
		t.Fatalf("expected 2 skipped results, got %#v", result.Results)
	}
	for _, item := range result.Results {
		if !item.Skipped || strings.TrimSpace(item.AssetID) == "" {
			t.Fatalf("expected skipped results to carry the existing preview ID, got %#v", item)
		}
	}
}

func TestUploadPreviewsRejectsAppendThatWouldExceedSetCapacityBeforeMutation(t *testing.T) {
	dir := t.TempDir()
	files := make([]string, 0, 2)
	for _, name := range []string{"new-1.mov", "new-2.mov"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		files = append(files, path)
	}

	requests := make([]string, 0, 2)
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}]}`)
		case "/v1/appPreviewSets/set-1/appPreviews":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviews","id":"existing-1","attributes":{"fileName":"old-1.mov"}},{"type":"appPreviews","id":"existing-2","attributes":{"fileName":"old-2.mov"}}]}`)
		default:
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected mutation"}]}`)
		}
	}))

	_, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", files, false, false, false, "")
	if err == nil {
		t.Fatal("expected preview capacity error")
	}
	if !strings.Contains(err.Error(), "would exceed the preview set limit of 3") {
		t.Fatalf("unexpected error: %v", err)
	}
	wantRequests := []string{
		"GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets",
		"GET /v1/appPreviewSets/set-1/appPreviews",
	}
	if fmt.Sprint(requests) != fmt.Sprint(wantRequests) {
		t.Fatalf("requests = %v, want %v", requests, wantRequests)
	}
}

func TestUploadPreviewsCountsExistingPreviewsAcrossAllPages(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "new.mov")
	if err := os.WriteFile(filePath, []byte("new-preview"), 0o600); err != nil {
		t.Fatalf("write preview: %v", err)
	}

	requests := make([]string, 0, 3)
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		switch {
		case r.URL.Path == "/v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}]}`)
		case r.URL.Path == "/v1/appPreviewSets/set-1/appPreviews" && r.URL.Query().Get("cursor") == "next":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviews","id":"existing-3","attributes":{"fileName":"old-3.mov"}}]}`)
		case r.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviews","id":"existing-1","attributes":{"fileName":"old-1.mov"}},{"type":"appPreviews","id":"existing-2","attributes":{"fileName":"old-2.mov"}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/appPreviewSets/set-1/appPreviews?cursor=next"}}`)
		default:
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected mutation"}]}`)
		}
	}))

	_, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", []string{filePath}, false, false, true, "")
	if err == nil {
		t.Fatal("expected preview capacity error")
	}
	if !strings.Contains(err.Error(), "already contains 3 preview(s)") {
		t.Fatalf("unexpected error: %v", err)
	}
	wantRequests := []string{
		"GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets",
		"GET /v1/appPreviewSets/set-1/appPreviews",
		"GET /v1/appPreviewSets/set-1/appPreviews?cursor=next",
	}
	if fmt.Sprint(requests) != fmt.Sprint(wantRequests) {
		t.Fatalf("requests = %v, want %v", requests, wantRequests)
	}
}

func TestUploadPreviewsSkipsChecksumMatchFromLaterPage(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "matching.mov")
	if err := os.WriteFile(filePath, []byte("matching-preview"), 0o600); err != nil {
		t.Fatalf("write preview: %v", err)
	}
	checksum, err := computeFileChecksum(filePath)
	if err != nil {
		t.Fatalf("checksum preview: %v", err)
	}

	previewPageRequests := 0
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}]}`)
		case r.URL.Path == "/v1/appPreviewSets/set-1/appPreviews" && r.URL.Query().Get("cursor") == "next":
			previewPageRequests++
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appPreviews","id":"existing-match","attributes":{"fileName":"matching.mov","sourceFileChecksum":%q}}]}`, checksum))
		case r.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
			previewPageRequests++
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviews","id":"existing-1","attributes":{"fileName":"old.mov","sourceFileChecksum":"other"}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/appPreviewSets/set-1/appPreviews?cursor=next"}}`)
		default:
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
		}
	}))

	result, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", []string{filePath}, true, false, true, "")
	if err != nil {
		t.Fatalf("uploadPreviews() error: %v", err)
	}
	if previewPageRequests != 2 {
		t.Fatalf("preview page requests = %d, want 2", previewPageRequests)
	}
	if len(result.Results) != 1 || !result.Results[0].Skipped || result.Results[0].State != "skipped" {
		t.Fatalf("results = %+v, want one skipped checksum match", result.Results)
	}
}

func TestUploadPreviewsRejectsLargeSkipExistingBatchBeforeCreatingMissingSet(t *testing.T) {
	dir := t.TempDir()
	files := make([]string, 0, 4)
	for i := 1; i <= 4; i++ {
		name := fmt.Sprintf("preview-%d.mov", i)
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		files = append(files, path)
	}

	requests := make([]string, 0, 1)
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets" {
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected mutation"}]}`)
			return
		}
		writeAssetsTestJSON(w, http.StatusOK, `{"data":[]}`)
	}))

	_, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", files, true, false, false, "")
	if err == nil {
		t.Fatal("expected preview capacity error")
	}
	if !strings.Contains(err.Error(), "after checksum filtering") {
		t.Fatalf("unexpected error: %v", err)
	}
	wantRequests := []string{"GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets"}
	if fmt.Sprint(requests) != fmt.Sprint(wantRequests) {
		t.Fatalf("requests = %v, want %v", requests, wantRequests)
	}
}

func TestUploadPreviewsAppliesSkipExistingBeforeCapacityCheck(t *testing.T) {
	dir := t.TempDir()
	matchingPath := filepath.Join(dir, "matching.mov")
	matchingContents := []byte("matching-preview")
	if err := os.WriteFile(matchingPath, matchingContents, 0o600); err != nil {
		t.Fatalf("write matching preview: %v", err)
	}
	newPath := filepath.Join(dir, "new.mov")
	if err := os.WriteFile(newPath, []byte("new-preview"), 0o600); err != nil {
		t.Fatalf("write new preview: %v", err)
	}
	matchingChecksum, err := computeFileChecksum(matchingPath)
	if err != nil {
		t.Fatalf("checksum matching preview: %v", err)
	}

	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}]}`)
		case "/v1/appPreviewSets/set-1/appPreviews":
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appPreviews","id":"existing-1","attributes":{"fileName":"matching.mov","sourceFileChecksum":%q}},{"type":"appPreviews","id":"existing-2","attributes":{"fileName":"old.mov","sourceFileChecksum":"old-checksum"}}]}`, matchingChecksum))
		default:
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
		}
	}))

	result, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", []string{matchingPath, newPath}, true, false, true, "")
	if err != nil {
		t.Fatalf("uploadPreviews() error: %v", err)
	}
	if len(result.Results) != 2 {
		t.Fatalf("results = %d, want 2", len(result.Results))
	}
	states := map[string]string{}
	for _, item := range result.Results {
		states[item.FileName] = item.State
	}
	if states["matching.mov"] != "skipped" || states["new.mov"] != "would-upload" {
		t.Fatalf("unexpected result states: %v", states)
	}
}

func TestUploadPreviewsAllowsLargeCandidateSetWhenChecksumSkipsFitCapacity(t *testing.T) {
	dir := t.TempDir()
	files := make([]string, 0, 4)
	for _, file := range []struct {
		name    string
		content string
	}{
		{name: "matching-a-1.mov", content: "matching-a"},
		{name: "matching-a-2.mov", content: "matching-a"},
		{name: "matching-b.mov", content: "matching-b"},
		{name: "new.mov", content: "new"},
	} {
		path := filepath.Join(dir, file.name)
		if err := os.WriteFile(path, []byte(file.content), 0o600); err != nil {
			t.Fatalf("write %s: %v", file.name, err)
		}
		files = append(files, path)
	}
	checksumA, err := computeFileChecksum(files[0])
	if err != nil {
		t.Fatalf("checksum matching-a: %v", err)
	}
	checksumB, err := computeFileChecksum(files[2])
	if err != nil {
		t.Fatalf("checksum matching-b: %v", err)
	}

	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}]}`)
		case "/v1/appPreviewSets/set-1/appPreviews":
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appPreviews","id":"existing-a","attributes":{"sourceFileChecksum":%q}},{"type":"appPreviews","id":"existing-b","attributes":{"sourceFileChecksum":%q}}]}`, checksumA, checksumB))
		default:
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
		}
	}))

	result, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", files, true, false, true, "")
	if err != nil {
		t.Fatalf("uploadPreviews() error: %v", err)
	}
	if len(result.Results) != 4 {
		t.Fatalf("results = %d, want 4", len(result.Results))
	}
	skipped := 0
	wouldUpload := 0
	for _, item := range result.Results {
		if item.Skipped {
			skipped++
		}
		if item.State == "would-upload" {
			wouldUpload++
		}
	}
	if skipped != 3 || wouldUpload != 1 {
		t.Fatalf("skipped = %d, would upload = %d; want 3 and 1", skipped, wouldUpload)
	}
}

func TestUploadPreviewsRejectsReplaceBatchAboveCapacityAfterFiltering(t *testing.T) {
	dir := t.TempDir()
	files := make([]string, 0, 4)
	for i := 1; i <= 4; i++ {
		name := fmt.Sprintf("preview-%d.mov", i)
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		files = append(files, path)
	}

	requests := make([]string, 0, 2)
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets" {
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}]}`)
			return
		}
		if r.URL.Path == "/v1/appPreviewSets/set-1/appPreviews" {
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviews","id":"existing-1","attributes":{"fileName":"old.mov"}}]}`)
			return
		}
		writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected mutation"}]}`)
	}))

	_, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", files, true, true, false, "")
	if err == nil {
		t.Fatal("expected replace capacity error")
	}
	if !strings.Contains(err.Error(), "after checksum filtering") {
		t.Fatalf("unexpected error: %v", err)
	}
	wantRequests := []string{
		"GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets",
		"GET /v1/appPreviewSets/set-1/appPreviews",
	}
	if fmt.Sprint(requests) != fmt.Sprint(wantRequests) {
		t.Fatalf("requests = %v, want %v", requests, wantRequests)
	}
}

func TestUploadPreviewFilesRollsBackAllCreatedItemsOnPostCreateConflict(t *testing.T) {
	requests := make([]string, 0, 2)
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodDelete || (r.URL.Path != "/v1/appPreviews/created-1" && r.URL.Path != "/v1/appPreviews/created-2") {
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	uploadCalls := 0
	capacityErr := &asc.APIError{
		Code:       "ENTITY_ERROR.RELATIONSHIP.INVALID",
		Detail:     "The preview set is full.",
		StatusCode: http.StatusConflict,
	}
	results, err := uploadPreviewFilesWithSetCleanup(
		context.Background(),
		context.Background(),
		shared.ContextWithTimeout,
		client,
		"set-1",
		false,
		false,
		[]string{"first.mov", "second.mov"},
		func(_ context.Context, _ *asc.Client, _, filePath string) (asc.AssetUploadResultItem, error) {
			uploadCalls++
			if filePath == "first.mov" {
				return asc.AssetUploadResultItem{AssetID: "created-1"}, nil
			}
			return asc.AssetUploadResultItem{AssetID: "created-2"}, capacityErr
		},
	)
	if !errors.Is(err, asc.ErrConflict) {
		t.Fatalf("uploadPreviewFiles() error = %v, want conflict", err)
	}
	if !strings.Contains(err.Error(), "The preview set is full") {
		t.Fatalf("uploadPreviewFiles() error = %v, want original API detail", err)
	}
	if uploadCalls != 2 {
		t.Fatalf("upload calls = %d, want 2", uploadCalls)
	}
	if len(results) != 2 {
		t.Fatalf("uploadPreviewFiles() results = %d items, want 2", len(results))
	}
	if results[0].AssetID != "created-1" || results[1].AssetID != "created-2" {
		t.Fatalf("uploadPreviewFiles() results = %#v, want created asset IDs", results)
	}
	if results[0].State != "rolled-back" || results[1].State != "rolled-back" {
		t.Fatalf("uploadPreviewFiles() states = %#v, want rolled-back results", results)
	}
	wantRequests := []string{
		"DELETE /v1/appPreviews/created-2",
		"DELETE /v1/appPreviews/created-1",
	}
	if fmt.Sprint(requests) != fmt.Sprint(wantRequests) {
		t.Fatalf("requests = %v, want %v", requests, wantRequests)
	}
}

func TestUploadPreviewFilesPreservesResultsWhenRollbackFails(t *testing.T) {
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			return
		}
		writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"rollback failed"}]}`)
	}))

	uploadErr := errors.New("preview upload failed")
	results, err := uploadPreviewFilesWithSetCleanup(
		context.Background(),
		context.Background(),
		shared.ContextWithTimeout,
		client,
		"set-1",
		false,
		false,
		[]string{"first.mov", "second.mov"},
		func(_ context.Context, _ *asc.Client, _, filePath string) (asc.AssetUploadResultItem, error) {
			if filePath == "first.mov" {
				return asc.AssetUploadResultItem{AssetID: "created-1"}, nil
			}
			return asc.AssetUploadResultItem{AssetID: "created-2"}, uploadErr
		},
	)
	if !errors.Is(err, uploadErr) {
		t.Fatalf("uploadPreviewFiles() error = %v, want original upload error", err)
	}
	if !strings.Contains(err.Error(), "roll back previews created by this upload") {
		t.Fatalf("uploadPreviewFiles() error = %v, want rollback failure context", err)
	}
	if !strings.Contains(err.Error(), "rollback failed") {
		t.Fatalf("uploadPreviewFiles() error = %v, want rollback failure detail", err)
	}
	if len(results) != 2 {
		t.Fatalf("uploadPreviewFiles() results = %d items, want 2", len(results))
	}
	if results[0].AssetID != "created-1" || results[1].AssetID != "created-2" {
		t.Fatalf("uploadPreviewFiles() results = %#v, want created asset IDs", results)
	}
	if results[0].State != "rollback-failed" || results[1].State != "rollback-failed" {
		t.Fatalf("uploadPreviewFiles() states = %#v, want rollback-failed results", results)
	}
}

func TestUploadPreviewFilesRollsBackPostCreateFailureWithFreshContext(t *testing.T) {
	requests := make([]string, 0, 1)
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/appPreviews/created-1" {
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	uploadCtx, cancelUpload := context.WithCancel(context.Background())
	cancelUpload()
	uploadErr := errors.New("upload failed after reservation")
	_, err := uploadPreviewFilesWithSetCleanup(
		uploadCtx,
		context.Background(),
		shared.ContextWithTimeout,
		client,
		"set-1",
		false,
		false,
		[]string{"preview.mov"},
		func(ctx context.Context, _ *asc.Client, _, _ string) (asc.AssetUploadResultItem, error) {
			if ctx.Err() == nil {
				t.Fatal("expected upload context to be expired")
			}
			return asc.AssetUploadResultItem{AssetID: "created-1"}, uploadErr
		},
	)
	if !errors.Is(err, uploadErr) {
		t.Fatalf("uploadPreviewFiles() error = %v, want original upload error", err)
	}
	wantRequests := []string{"DELETE /v1/appPreviews/created-1"}
	if fmt.Sprint(requests) != fmt.Sprint(wantRequests) {
		t.Fatalf("requests = %v, want %v", requests, wantRequests)
	}
}

func TestUploadPreviewFilesStartsRollbackTimeoutAfterSlowUpload(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "20ms")
	requests := make([]string, 0, 1)
	client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/appPreviews/created-1" {
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	uploadErr := errors.New("slow upload failed after reservation")
	var err error
	synctest.Test(t, func(*testing.T) {
		_, err = uploadPreviewFilesWithSetCleanup(
			context.Background(),
			context.Background(),
			shared.ContextWithTimeout,
			client,
			"set-1",
			false,
			false,
			[]string{"preview.mov"},
			func(context.Context, *asc.Client, string, string) (asc.AssetUploadResultItem, error) {
				time.Sleep(50 * time.Millisecond)
				return asc.AssetUploadResultItem{AssetID: "created-1"}, uploadErr
			},
		)
	})
	if !errors.Is(err, uploadErr) {
		t.Fatalf("uploadPreviewFiles() error = %v, want original upload error", err)
	}
	wantRequests := []string{"DELETE /v1/appPreviews/created-1"}
	if fmt.Sprint(requests) != fmt.Sprint(wantRequests) {
		t.Fatalf("requests = %v, want %v", requests, wantRequests)
	}
}

func TestUploadPreviewFilesDetachesRollbackFromCallerCancellation(t *testing.T) {
	requests := make([]string, 0, 1)
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/appPreviews/created-1" {
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	rollbackBase, cancelRollback := context.WithCancel(context.Background())
	cancelRollback()
	uploadErr := errors.New("upload interrupted after reservation")
	_, err := uploadPreviewFilesWithSetCleanup(
		context.Background(),
		rollbackBase,
		shared.ContextWithTimeout,
		client,
		"set-1",
		false,
		false,
		[]string{"preview.mov"},
		func(context.Context, *asc.Client, string, string) (asc.AssetUploadResultItem, error) {
			return asc.AssetUploadResultItem{AssetID: "created-1"}, uploadErr
		},
	)
	if !errors.Is(err, uploadErr) {
		t.Fatalf("uploadPreviewFiles() error = %v, want original upload error", err)
	}
	wantRequests := []string{"DELETE /v1/appPreviews/created-1"}
	if fmt.Sprint(requests) != fmt.Sprint(wantRequests) {
		t.Fatalf("requests = %v, want %v", requests, wantRequests)
	}
}

func TestNormalizePreviewType(t *testing.T) {
	tests := []struct {
		input   string
		want    string
		wantErr string
	}{
		{input: "IPHONE_69", want: "IPHONE_67"},
		{input: "APP_IPHONE_69", want: "IPHONE_67"},
		{input: " app_iphone_69 ", want: "IPHONE_67"},
		{input: "IPHONE_70", wantErr: `unsupported preview type "IPHONE_70"`},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := normalizePreviewType(tt.input)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("normalizePreviewType(%q) error = %v, want %q", tt.input, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizePreviewType(%q) error: %v", tt.input, err)
			}
			if got != tt.want {
				t.Fatalf("normalizePreviewType(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestIsValidPreviewFrameTimeCode(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "frame format", value: "00:00:05:00", want: true},
		{name: "millisecond format", value: "00:00:05.000", want: true},
		{name: "frame upper bound", value: "99:59:59:29", want: true},
		{name: "non numeric", value: "abc", want: false},
		{name: "missing component", value: "00:00:05", want: false},
		{name: "invalid minute", value: "00:60:05:00", want: false},
		{name: "invalid second", value: "00:00:60.000", want: false},
		{name: "invalid frame", value: "00:00:05:30", want: false},
		{name: "invalid millisecond width", value: "00:00:05.00", want: false},
		{name: "invalid separator", value: "00-00-05-00", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isValidPreviewFrameTimeCode(tt.value); got != tt.want {
				t.Fatalf("isValidPreviewFrameTimeCode(%q) = %t, want %t", tt.value, got, tt.want)
			}
		})
	}
}

func TestUploadPreviewFilesCleansNewSetWithBoundedDetachedContext(t *testing.T) {
	for _, reserved := range []bool{false, true} {
		t.Run(fmt.Sprint(reserved), func(t *testing.T) {
			t.Setenv("ASC_TIMEOUT", "1s")
			originalTransport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = originalTransport })
			var requests []string
			http.DefaultTransport = assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Context().Err() != nil {
					t.Fatalf("cleanup inherited cancellation: %v", req.Context().Err())
				}
				deadline, ok := req.Context().Deadline()
				if !ok || time.Until(deadline) > time.Second {
					t.Fatalf("cleanup lacks bounded timeout: %v", deadline)
				}
				requests = append(requests, req.Method+" "+req.URL.Path)
				if req.Method == http.MethodGet && req.URL.Path == "/v1/appPreviewSets/new-set/appPreviews" {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[]}`)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
				}
				return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
			})
			base, cancel := context.WithCancel(context.Background())
			cancel()
			results, err := uploadPreviewFilesWithSetCleanup(base, base, shared.ContextWithTimeout, newAssetsUploadTestClient(t), "new-set", true, false, []string{"preview.mov"}, func(ctx context.Context, _ *asc.Client, _, _ string) (asc.AssetUploadResultItem, error) {
				if ctx.Err() != context.Canceled {
					t.Fatal("expected canceled upload")
				}
				if reserved {
					return asc.AssetUploadResultItem{AssetID: "reserved-1"}, context.Canceled
				}
				return asc.AssetUploadResultItem{}, context.Canceled
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("original cancellation cause lost: %v", err)
			}
			want := []string{"GET /v1/appPreviewSets/new-set/appPreviews", "DELETE /v1/appPreviewSets/new-set"}
			if reserved {
				want = append([]string{"DELETE /v1/appPreviews/reserved-1"}, want...)
				if len(results) != 1 || results[0].AssetID != "reserved-1" || results[0].State != "rolled-back" {
					t.Fatalf("receipt=%#v", results)
				}
			}
			if !reflect.DeepEqual(requests, want) {
				t.Fatalf("requests=%v want=%v", requests, want)
			}
		})
	}
}

func TestAssetsPreviewsDownloadSanitizesRemotePathsAndAnchorsOutputDir(t *testing.T) {
	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "video/quicktime")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "attacker-video")
	}))
	t.Cleanup(mediaServer.Close)

	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/appStoreVersionLocalizations/loc-1/appPreviewSets":
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"../../escape"},"relationships":{"appPreviews":{"data":[{"type":"appPreviews","id":"../evil"}]}}}],"included":[{"type":"appPreviews","id":"../evil","attributes":{"fileName":"preview.mov","videoUrl":%q}}],"links":{}}`, mediaServer.URL+"/video.mov"))
		case "/v1/appPreviewSets/set-1/appPreviews":
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appPreviews","id":"../evil","attributes":{"fileName":"preview.mov","videoUrl":%q}}],"links":{}}`, mediaServer.URL+"/video.mov"))
		case "/v1/appPreviewSets/set-1/relationships/appPreviews":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviews","id":"../evil"}],"links":{}}`)
		default:
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))

	rootDir := t.TempDir()
	outsideFile := filepath.Join(rootDir, "01_.._evil_preview.mov")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write sentinel file: %v", err)
	}
	outputDir := filepath.Join(rootDir, "sub", "previews")
	d, _, _ := newAssetsTestDeps(func() (*asc.Client, error) {
		return client, nil
	})
	cmd := NewAssetsPreviewsDownloadCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--version-localization", "loc-1",
		"--output-dir", outputDir,
		"--overwrite",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	_ = cmd.Exec(context.Background(), cmd.FlagSet.Args())

	if got, err := os.ReadFile(outsideFile); err != nil || string(got) != "keep" {
		t.Fatalf("outside file modified or missing: content=%q err=%v", string(got), err)
	}
	entries, err := os.ReadDir(filepath.Join(rootDir, "sub"))
	if err != nil {
		t.Fatalf("read parent dir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != "previews" {
			t.Fatalf("unexpected entry created outside output-dir: %q", entry.Name())
		}
	}
	dirEntries, err := os.ReadDir(outputDir)
	if err != nil || len(dirEntries) != 1 || !dirEntries[0].IsDir() {
		t.Fatalf("expected one sanitized subdir inside output-dir, got entries=%v err=%v", dirEntries, err)
	}
	insideEntries, err := os.ReadDir(filepath.Join(outputDir, dirEntries[0].Name()))
	if err != nil || len(insideEntries) != 1 || insideEntries[0].IsDir() {
		t.Fatalf("expected one sanitized file inside output-dir, got entries=%v err=%v", insideEntries, err)
	}
}

func TestFilterExistingPreviewFilesRejectsFailedAndNormalizesChecksumCase(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "preview.mov")
	if err := os.WriteFile(filePath, []byte("preview-video-bytes"), 0o600); err != nil {
		t.Fatalf("write preview: %v", err)
	}
	checksum, err := computeFileChecksum(filePath)
	if err != nil {
		t.Fatalf("computeFileChecksum() error: %v", err)
	}

	failedState := "FAILED"
	completeState := "COMPLETE"

	t.Run("videoDeliveryState FAILED with assetDeliveryState COMPLETE", func(t *testing.T) {
		previews := []asc.Resource[asc.AppPreviewAttributes]{
			{
				ID: "preview-failed",
				Attributes: asc.AppPreviewAttributes{
					FileName:           "preview.mov",
					SourceFileChecksum: checksum,
					AssetDeliveryState: &asc.AssetDeliveryState{State: completeState},
					VideoDeliveryState: &asc.AppMediaVideoState{State: &failedState},
				},
			},
		}

		_, _, err := filterExistingPreviewFiles([]string{filePath}, previews)
		if !shared.IsValidationError(err) {
			t.Fatalf("expected validation error, got %v", err)
		}
		if !strings.Contains(err.Error(), `asc video-previews delete --id "preview-failed" --confirm`) {
			t.Fatalf("expected delete guidance, got %v", err)
		}
	})

	t.Run("assetDeliveryState FAILED with nil videoDeliveryState", func(t *testing.T) {
		previews := []asc.Resource[asc.AppPreviewAttributes]{
			{
				ID: "preview-failed",
				Attributes: asc.AppPreviewAttributes{
					FileName:           "preview.mov",
					SourceFileChecksum: checksum,
					AssetDeliveryState: &asc.AssetDeliveryState{State: failedState},
				},
			},
		}

		_, _, err := filterExistingPreviewFiles([]string{filePath}, previews)
		if !shared.IsValidationError(err) {
			t.Fatalf("expected validation error, got %v", err)
		}
		if !strings.Contains(err.Error(), `asc video-previews delete --id "preview-failed" --confirm`) {
			t.Fatalf("expected delete guidance, got %v", err)
		}
	})

	t.Run("failed preview without checksum matching filename", func(t *testing.T) {
		previews := []asc.Resource[asc.AppPreviewAttributes]{
			{
				ID: "preview-failed",
				Attributes: asc.AppPreviewAttributes{
					FileName:           "PREVIEW.MOV",
					VideoDeliveryState: &asc.AppMediaVideoState{State: &failedState},
				},
			},
		}

		_, _, err := filterExistingPreviewFiles([]string{filePath}, previews)
		if !shared.IsValidationError(err) {
			t.Fatalf("expected validation error, got %v", err)
		}
		if !strings.Contains(err.Error(), `asc video-previews delete --id "preview-failed" --confirm`) {
			t.Fatalf("expected delete guidance, got %v", err)
		}
	})

	t.Run("uppercase remote checksum on COMPLETE preview skips cleanly", func(t *testing.T) {
		previews := []asc.Resource[asc.AppPreviewAttributes]{
			{
				ID: "preview-upper",
				Attributes: asc.AppPreviewAttributes{
					FileName:           "preview.mov",
					SourceFileChecksum: strings.ToUpper(checksum),
					AssetDeliveryState: &asc.AssetDeliveryState{State: completeState},
					VideoDeliveryState: &asc.AppMediaVideoState{State: &completeState},
				},
			},
		}

		filtered, skipped, err := filterExistingPreviewFiles([]string{filePath}, previews)
		if err != nil {
			t.Fatalf("filterExistingPreviewFiles() error: %v", err)
		}
		if len(filtered) != 0 {
			t.Fatalf("filtered = %v, want empty", filtered)
		}
		if len(skipped) != 1 || skipped[0].AssetID != "preview-upper" {
			t.Fatalf("skipped = %#v, want single item with AssetID preview-upper", skipped)
		}
	})

	completeAndOlderFailed := map[string][]asc.Resource[asc.AppPreviewAttributes]{
		"complete preview with older FAILED checksum duplicate skips": {
			{ID: "preview-failed-old", Attributes: asc.AppPreviewAttributes{FileName: "preview.mov", SourceFileChecksum: checksum, AssetDeliveryState: &asc.AssetDeliveryState{State: failedState}}},
			{ID: "preview-complete", Attributes: asc.AppPreviewAttributes{FileName: "preview.mov", SourceFileChecksum: checksum, AssetDeliveryState: &asc.AssetDeliveryState{State: completeState}}},
		},
		"checksum match wins over FAILED same-name preview without checksum": {
			{ID: "preview-failed-old", Attributes: asc.AppPreviewAttributes{FileName: "preview.mov", VideoDeliveryState: &asc.AppMediaVideoState{State: &failedState}}},
			{ID: "preview-complete", Attributes: asc.AppPreviewAttributes{FileName: "renamed.mov", SourceFileChecksum: checksum, AssetDeliveryState: &asc.AssetDeliveryState{State: completeState}}},
		},
	}
	for name, previews := range completeAndOlderFailed {
		t.Run(name, func(t *testing.T) {
			filtered, skipped, err := filterExistingPreviewFiles([]string{filePath}, previews)
			if err != nil {
				t.Fatalf("filterExistingPreviewFiles() error: %v", err)
			}
			if len(filtered) != 0 {
				t.Fatalf("filtered = %v, want empty", filtered)
			}
			if len(skipped) != 1 || skipped[0].AssetID != "preview-complete" {
				t.Fatalf("skipped = %#v, want single item with AssetID preview-complete", skipped)
			}
		})
	}
}

func TestUploadPreviewsCleansNewSetAndIgnoresNotFoundOnRollback(t *testing.T) {
	for _, deleteStatus := range []int{http.StatusNoContent, http.StatusNotFound} {
		t.Run(fmt.Sprintf("delete_%d", deleteStatus), func(t *testing.T) {
			dir := t.TempDir()
			filePath := filepath.Join(dir, "preview.mov")
			if err := os.WriteFile(filePath, []byte("preview-bytes"), 0o600); err != nil {
				t.Fatalf("write preview: %v", err)
			}

			var requests []string
			client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests = append(requests, r.Method+" "+r.URL.Path)
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[]}`)
				case "POST /v1/appPreviewSets":
					writeAssetsTestJSON(w, http.StatusCreated, `{"data":{"type":"appPreviewSets","id":"new-set","attributes":{"previewType":"IPHONE_65"}}}`)
				case "POST /v1/appPreviews":
					writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","detail":"reserve failed"}]}`)
				case "GET /v1/appPreviewSets/new-set/appPreviews":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[]}`)
				case "DELETE /v1/appPreviewSets/new-set":
					if deleteStatus == http.StatusNotFound {
						writeAssetsTestJSON(w, http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","detail":"gone"}]}`)
						return
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
				}
			}))

			_, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", []string{filePath}, false, false, false, "")
			if err == nil {
				t.Fatal("expected upload error")
			}
			if strings.Contains(err.Error(), "roll back previews created by this upload") {
				t.Fatalf("unexpected rollback error for delete status %d: %v", deleteStatus, err)
			}
			want := []string{
				"GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets",
				"POST /v1/appPreviewSets",
				"POST /v1/appPreviews",
				"GET /v1/appPreviewSets/new-set/appPreviews",
				"DELETE /v1/appPreviewSets/new-set",
			}
			if !reflect.DeepEqual(requests, want) {
				t.Fatalf("requests = %v, want %v", requests, want)
			}
		})
	}

	t.Run("retains newly created set when another preview exists during rollback", func(t *testing.T) {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "preview.mov")
		if err := os.WriteFile(filePath, []byte("preview-bytes"), 0o600); err != nil {
			t.Fatalf("write preview: %v", err)
		}

		var requests []string
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.Method+" "+r.URL.Path)
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
				writeAssetsTestJSON(w, http.StatusOK, `{"data":[]}`)
			case "POST /v1/appPreviewSets":
				writeAssetsTestJSON(w, http.StatusCreated, `{"data":{"type":"appPreviewSets","id":"new-set","attributes":{"previewType":"IPHONE_65"}}}`)
			case "POST /v1/appPreviews":
				writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","detail":"reserve failed"}]}`)
			case "GET /v1/appPreviewSets/new-set/appPreviews":
				writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviews","id":"other-preview"}]}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		if _, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", []string{filePath}, false, false, false, ""); err == nil {
			t.Fatal("expected upload error")
		}
		want := []string{
			"GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets",
			"POST /v1/appPreviewSets",
			"POST /v1/appPreviews",
			"GET /v1/appPreviewSets/new-set/appPreviews",
		}
		if !reflect.DeepEqual(requests, want) {
			t.Fatalf("requests = %v, want %v", requests, want)
		}
	})

	t.Run("reports verify error and retains set when rollback list fails with non-404", func(t *testing.T) {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "preview.mov")
		if err := os.WriteFile(filePath, []byte("preview-bytes"), 0o600); err != nil {
			t.Fatalf("write preview: %v", err)
		}

		var requests []string
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.Method+" "+r.URL.Path)
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
				writeAssetsTestJSON(w, http.StatusOK, `{"data":[]}`)
			case "POST /v1/appPreviewSets":
				writeAssetsTestJSON(w, http.StatusCreated, `{"data":{"type":"appPreviewSets","id":"new-set","attributes":{"previewType":"IPHONE_65"}}}`)
			case "POST /v1/appPreviews":
				writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","detail":"reserve failed"}]}`)
			case "GET /v1/appPreviewSets/new-set/appPreviews":
				writeAssetsTestJSON(w, http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","detail":"list forbidden"}]}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		_, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", []string{filePath}, false, false, false, "")
		if err == nil {
			t.Fatal("expected upload error")
		}
		if !strings.Contains(err.Error(), `verify preview set "new-set" before delete`) {
			t.Fatalf("expected verify error in %v", err)
		}
		want := []string{
			"GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets",
			"POST /v1/appPreviewSets",
			"POST /v1/appPreviews",
			"GET /v1/appPreviewSets/new-set/appPreviews",
		}
		if !reflect.DeepEqual(requests, want) {
			t.Fatalf("requests = %v, want %v", requests, want)
		}
	})

	t.Run("treats 404 on rollback list as already deleted", func(t *testing.T) {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "preview.mov")
		if err := os.WriteFile(filePath, []byte("preview-bytes"), 0o600); err != nil {
			t.Fatalf("write preview: %v", err)
		}

		var requests []string
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.Method+" "+r.URL.Path)
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
				writeAssetsTestJSON(w, http.StatusOK, `{"data":[]}`)
			case "POST /v1/appPreviewSets":
				writeAssetsTestJSON(w, http.StatusCreated, `{"data":{"type":"appPreviewSets","id":"new-set","attributes":{"previewType":"IPHONE_65"}}}`)
			case "POST /v1/appPreviews":
				writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","detail":"reserve failed"}]}`)
			case "GET /v1/appPreviewSets/new-set/appPreviews":
				writeAssetsTestJSON(w, http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","detail":"gone"}]}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		_, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", []string{filePath}, false, false, false, "")
		if err == nil {
			t.Fatal("expected upload error")
		}
		if strings.Contains(err.Error(), "roll back previews created by this upload") {
			t.Fatalf("unexpected rollback error for 404 list: %v", err)
		}
		want := []string{
			"GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets",
			"POST /v1/appPreviewSets",
			"POST /v1/appPreviews",
			"GET /v1/appPreviewSets/new-set/appPreviews",
		}
		if !reflect.DeepEqual(requests, want) {
			t.Fatalf("requests = %v, want %v", requests, want)
		}
	})

	t.Run("retains set and reports verify error when rollback list omits data array", func(t *testing.T) {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "preview.mov")
		if err := os.WriteFile(filePath, []byte("preview-bytes"), 0o600); err != nil {
			t.Fatalf("write preview: %v", err)
		}

		var requests []string
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.Method+" "+r.URL.Path)
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
				writeAssetsTestJSON(w, http.StatusOK, `{"data":[]}`)
			case "POST /v1/appPreviewSets":
				writeAssetsTestJSON(w, http.StatusCreated, `{"data":{"type":"appPreviewSets","id":"new-set","attributes":{"previewType":"IPHONE_65"}}}`)
			case "POST /v1/appPreviews":
				writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","detail":"reserve failed"}]}`)
			case "GET /v1/appPreviewSets/new-set/appPreviews":
				writeAssetsTestJSON(w, http.StatusOK, `{}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		_, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", []string{filePath}, false, false, false, "")
		if err == nil || !strings.Contains(err.Error(), "incomplete preview list response") {
			t.Fatalf("expected incomplete preview list verify error, got %v", err)
		}
		want := []string{
			"GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets",
			"POST /v1/appPreviewSets",
			"POST /v1/appPreviews",
			"GET /v1/appPreviewSets/new-set/appPreviews",
		}
		if !reflect.DeepEqual(requests, want) {
			t.Fatalf("requests = %v, want %v", requests, want)
		}
	})

	t.Run("retains set when rollback list has empty page with paging metadata", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
		}{
			{
				name: "links.next",
				body: `{"data":[],"links":{"next":"https://api.appstoreconnect.apple.com/v1/appPreviewSets/new-set/appPreviews?cursor=abc"}}`,
			},
			{
				name: "meta.paging.total",
				body: `{"data":[],"meta":{"paging":{"total":1,"limit":50}}}`,
			},
			{
				name: "meta.paging.nextCursor",
				body: `{"data":[],"meta":{"paging":{"nextCursor":"cursor-1"}}}`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				filePath := filepath.Join(dir, "preview.mov")
				if err := os.WriteFile(filePath, []byte("preview-bytes"), 0o600); err != nil {
					t.Fatalf("write preview: %v", err)
				}

				var requests []string
				client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests = append(requests, r.Method+" "+r.URL.Path)
					switch r.Method + " " + r.URL.Path {
					case "GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
						writeAssetsTestJSON(w, http.StatusOK, `{"data":[]}`)
					case "POST /v1/appPreviewSets":
						writeAssetsTestJSON(w, http.StatusCreated, `{"data":{"type":"appPreviewSets","id":"new-set","attributes":{"previewType":"IPHONE_65"}}}`)
					case "POST /v1/appPreviews":
						writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","detail":"reserve failed"}]}`)
					case "GET /v1/appPreviewSets/new-set/appPreviews":
						writeAssetsTestJSON(w, http.StatusOK, tc.body)
					default:
						writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
					}
				}))

				_, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", []string{filePath}, false, false, false, "")
				if err == nil {
					t.Fatal("expected upload error")
				}
				if strings.Contains(err.Error(), "roll back previews created by this upload") {
					t.Fatalf("unexpected rollback error when %s retains set: %v", tc.name, err)
				}
				want := []string{
					"GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets",
					"POST /v1/appPreviewSets",
					"POST /v1/appPreviews",
					"GET /v1/appPreviewSets/new-set/appPreviews",
				}
				if !reflect.DeepEqual(requests, want) {
					t.Fatalf("requests = %v, want %v", requests, want)
				}
			})
		}
	})

	t.Run("rechecks preview set membership after rate-limited DELETE before retrying", func(t *testing.T) {
		t.Setenv("ASC_MAX_RETRIES", "2")
		dir := t.TempDir()
		filePath := filepath.Join(dir, "preview.mov")
		if err := os.WriteFile(filePath, []byte("preview-bytes"), 0o600); err != nil {
			t.Fatalf("write preview: %v", err)
		}

		var requests []string
		listCalls := 0
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.Method+" "+r.URL.Path)
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
				writeAssetsTestJSON(w, http.StatusOK, `{"data":[]}`)
			case "POST /v1/appPreviewSets":
				writeAssetsTestJSON(w, http.StatusCreated, `{"data":{"type":"appPreviewSets","id":"new-set","attributes":{"previewType":"IPHONE_65"}}}`)
			case "POST /v1/appPreviews":
				writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","detail":"reserve failed"}]}`)
			case "GET /v1/appPreviewSets/new-set/appPreviews":
				listCalls++
				if listCalls == 1 {
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[]}`)
					return
				}
				writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviews","id":"concurrent-1"}]}`)
			case "DELETE /v1/appPreviewSets/new-set":
				w.Header().Set("Retry-After", "0")
				writeAssetsTestJSON(w, http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","detail":"slow down"}]}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		_, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", []string{filePath}, false, false, false, "")
		if err == nil {
			t.Fatal("expected upload error")
		}
		if strings.Contains(err.Error(), "roll back previews created by this upload") {
			t.Fatalf("unexpected rollback error after guarded 429 recheck: %v", err)
		}
		want := []string{
			"GET /v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets",
			"POST /v1/appPreviewSets",
			"POST /v1/appPreviews",
			"GET /v1/appPreviewSets/new-set/appPreviews",
			"DELETE /v1/appPreviewSets/new-set",
			"GET /v1/appPreviewSets/new-set/appPreviews",
		}
		if !reflect.DeepEqual(requests, want) {
			t.Fatalf("requests = %v, want %v", requests, want)
		}
	})
}

func TestUploadPreviewsCapacityErrorIsResourceConflict(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "preview.mov")
	if err := os.WriteFile(filePath, []byte("preview-bytes"), 0o600); err != nil {
		t.Fatalf("write preview: %v", err)
	}

	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}]}`)
		case "/v1/appPreviewSets/set-1/appPreviews":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviews","id":"p1"},{"type":"appPreviews","id":"p2"},{"type":"appPreviews","id":"p3"}]}`)
		default:
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
		}
	}))

	_, err := uploadPreviews(context.Background(), newAssetsUploadTestDeps(), client, "LOC_ID", "IPHONE_65", []string{filePath}, false, false, false, "")
	if !shared.IsValidationError(err) {
		t.Fatalf("expected validation error, got %v", err)
	}
	if diag, ok := shared.DiagnosticFromError(err); !ok || diag.Code != shared.DiagnosticResourceConflict {
		t.Fatalf("diagnostic = %+v (ok=%v), want %q", diag, ok, shared.DiagnosticResourceConflict)
	}
}

func TestSetPreviewFrameLegacyAndVideoDeliveryStateHandling(t *testing.T) {
	t.Run("falls back after bounded polls when only legacy assetDeliveryState COMPLETE is present", func(t *testing.T) {
		polls := 0
		patched := false
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appPreviews/prev-legacy":
				polls++
				if polls > previewLegacyCompleteFallbackPolls {
					writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"exceeded legacy fallback poll budget"}]}`)
					return
				}
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-legacy","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
			case "PATCH /v1/appPreviews/prev-legacy":
				patched = true
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-legacy","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"previewFrameTimeCode":"00:00:01.000"}}}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		ctx := asc.WithMediaPollInterval(context.Background(), time.Millisecond)
		if err := SetPreviewFrame(ctx, client, "prev-legacy", "00:00:01.000"); err != nil {
			t.Fatalf("SetPreviewFrame() error: %v", err)
		}
		if polls != previewLegacyCompleteFallbackPolls {
			t.Fatalf("polls = %d, want %d", polls, previewLegacyCompleteFallbackPolls)
		}
		if !patched {
			t.Fatal("expected PATCH /v1/appPreviews/prev-legacy")
		}
	})

	t.Run("waits when videoDeliveryState transitions from absent to PROCESSING to COMPLETE", func(t *testing.T) {
		polls := 0
		patchedOnPoll := 0
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appPreviews/prev-proc":
				polls++
				switch polls {
				case 1:
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-proc","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
				case 2, 3:
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-proc","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"PROCESSING"}}}}`)
				default:
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-proc","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"COMPLETE"}}}}`)
				}
			case "PATCH /v1/appPreviews/prev-proc":
				patchedOnPoll = polls
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-proc","attributes":{"videoDeliveryState":{"state":"COMPLETE"},"previewFrameTimeCode":"00:00:02.000"}}}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		ctx := asc.WithMediaPollInterval(context.Background(), time.Millisecond)
		if err := SetPreviewFrame(ctx, client, "prev-proc", "00:00:02.000"); err != nil {
			t.Fatalf("SetPreviewFrame() error: %v", err)
		}
		if polls != 4 || patchedOnPoll != 4 {
			t.Fatalf("polls=%d patchedOnPoll=%d, want 4/4", polls, patchedOnPoll)
		}
	})

	t.Run("keeps waiting when videoDeliveryState PROCESSING is followed by omitted video states", func(t *testing.T) {
		polls := 0
		patchedOnPoll := 0
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appPreviews/prev-sparse":
				polls++
				switch {
				case polls == 1:
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-sparse","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"PROCESSING"}}}}`)
				case polls <= 1+previewLegacyCompleteFallbackPolls:
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-sparse","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
				default:
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-sparse","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"COMPLETE"}}}}`)
				}
			case "PATCH /v1/appPreviews/prev-sparse":
				patchedOnPoll = polls
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-sparse","attributes":{"videoDeliveryState":{"state":"COMPLETE"},"previewFrameTimeCode":"00:00:03.000"}}}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		ctx := asc.WithMediaPollInterval(context.Background(), time.Millisecond)
		if err := SetPreviewFrame(ctx, client, "prev-sparse", "00:00:03.000"); err != nil {
			t.Fatalf("SetPreviewFrame() error: %v", err)
		}
		wantPolls := 2 + previewLegacyCompleteFallbackPolls
		if polls != wantPolls || patchedOnPoll != wantPolls {
			t.Fatalf("polls=%d patchedOnPoll=%d, want %d/%d", polls, patchedOnPoll, wantPolls, wantPolls)
		}
	})

	t.Run("applies the poster frame when an earlier COMPLETE video state is followed by legacy-only polls", func(t *testing.T) {
		polls := 0
		patchedOnPoll := 0
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appPreviews/prev-done":
				polls++
				if polls > 1 {
					writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"exceeded poll budget"}]}`)
					return
				}
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-done","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
			case "PATCH /v1/appPreviews/prev-done":
				patchedOnPoll = polls
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-done","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"previewFrameTimeCode":"00:00:06.000"}}}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		ctx := WithPreviewVideoStateTracking(asc.WithMediaPollInterval(context.Background(), time.Millisecond))
		complete := "COMPLETE"
		ObservePreviewVideoState(ctx, "prev-done", asc.AppPreviewAttributes{VideoDeliveryState: &asc.AppMediaVideoState{State: &complete}})
		if err := SetPreviewFrame(ctx, client, "prev-done", "00:00:06.000"); err != nil {
			t.Fatalf("SetPreviewFrame() error: %v", err)
		}
		if polls != 1 || patchedOnPoll != 1 {
			t.Fatalf("polls=%d patchedOnPoll=%d, want 1/1", polls, patchedOnPoll)
		}
	})

	t.Run("applies the poster frame when an earlier COMPLETE video state is followed by reads without delivery states", func(t *testing.T) {
		polls := 0
		patchedOnPoll := 0
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appPreviews/prev-bare":
				polls++
				if polls > 1 {
					writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"exceeded poll budget"}]}`)
					return
				}
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-bare","attributes":{"previewFrameTimeCode":"00:00:05:01"}}}`)
			case "PATCH /v1/appPreviews/prev-bare":
				patchedOnPoll = polls
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-bare","attributes":{"previewFrameTimeCode":"00:00:07.000"}}}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		ctx := WithPreviewVideoStateTracking(asc.WithMediaPollInterval(context.Background(), time.Millisecond))
		complete := "COMPLETE"
		ObservePreviewVideoState(ctx, "prev-bare", asc.AppPreviewAttributes{VideoDeliveryState: &asc.AppMediaVideoState{State: &complete}})
		if err := SetPreviewFrame(ctx, client, "prev-bare", "00:00:07.000"); err != nil {
			t.Fatalf("SetPreviewFrame() error: %v", err)
		}
		if polls != 1 || patchedOnPoll != 1 {
			t.Fatalf("polls=%d patchedOnPoll=%d, want 1/1", polls, patchedOnPoll)
		}
	})

	t.Run("fails fast on legacy assetDeliveryState FAILED when videoDeliveryState is absent", func(t *testing.T) {
		polls := 0
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/v1/appPreviews/prev-fail" {
				polls++
				if polls > 1 {
					writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"exceeded fail-fast poll budget"}]}`)
					return
				}
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-fail","attributes":{"assetDeliveryState":{"state":"FAILED","errors":[{"code":"MEDIA_INVALID","description":"bad video"}]}}}}`)
				return
			}
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
		}))

		ctx := asc.WithMediaPollInterval(context.Background(), time.Millisecond)
		err := SetPreviewFrame(ctx, client, "prev-fail", "00:00:01.000")
		if err == nil || !shared.IsValidationError(err) {
			t.Fatalf("err = %v, want validation error", err)
		}
		if polls != 1 {
			t.Fatalf("polls = %d, want 1", polls)
		}
	})

	t.Run("carries observed videoDeliveryState from UploadPreviewAsset to SetPreviewFrame via WithPreviewVideoStateTracking", func(t *testing.T) {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "preview.mov")
		if err := os.WriteFile(filePath, []byte("preview-bytes"), 0o600); err != nil {
			t.Fatalf("write preview: %v", err)
		}

		uploadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut && r.URL.Path == "/upload" {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(uploadSrv.Close)

		framePolls := 0
		patchedOnPoll := 0
		inFramePhase := false
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "POST /v1/appPreviews":
				writeAssetsTestJSON(w, http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appPreviews","id":"prev-track","attributes":{"uploadOperations":[{"method":"PUT","url":"%s/upload","length":13,"offset":0}]}}}`, uploadSrv.URL))
			case "PATCH /v1/appPreviews/prev-track":
				if !inFramePhase {
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-track","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"},"videoDeliveryState":{"state":"PROCESSING"}}}}`)
					return
				}
				patchedOnPoll = framePolls
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-track","attributes":{"videoDeliveryState":{"state":"COMPLETE"},"previewFrameTimeCode":"00:00:04.000"}}}`)
			case "GET /v1/appPreviews/prev-track":
				if !inFramePhase {
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-track","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"PROCESSING"}}}}`)
					return
				}
				framePolls++
				if framePolls <= previewLegacyCompleteFallbackPolls+1 {
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-track","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
					return
				}
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-track","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"COMPLETE"}}}}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		ctx := WithPreviewVideoStateTracking(asc.WithMediaPollInterval(context.Background(), time.Millisecond))
		item, err := UploadPreviewAsset(ctx, client, "set-1", filePath)
		if err != nil {
			t.Fatalf("UploadPreviewAsset() error: %v", err)
		}
		if item.AssetID != "prev-track" {
			t.Fatalf("item.AssetID = %q, want prev-track", item.AssetID)
		}

		inFramePhase = true
		if err := SetPreviewFrame(ctx, client, item.AssetID, "00:00:04.000"); err != nil {
			t.Fatalf("SetPreviewFrame() error: %v", err)
		}
		wantPolls := previewLegacyCompleteFallbackPolls + 2
		if framePolls != wantPolls || patchedOnPoll != wantPolls {
			t.Fatalf("framePolls=%d patchedOnPoll=%d, want %d/%d", framePolls, patchedOnPoll, wantPolls, wantPolls)
		}
	})

	t.Run("resumes polling when legacy fallback PATCH gets Asset Not in Complete state 409", func(t *testing.T) {
		polls := 0
		patches := 0
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appPreviews/prev-resume":
				polls++
				if polls <= previewLegacyCompleteFallbackPolls+2 {
					writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-resume","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
					return
				}
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-resume","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"COMPLETE"}}}}`)
			case "PATCH /v1/appPreviews/prev-resume":
				patches++
				if patches == 1 {
					writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","detail":"Asset Not in Complete state! can't update Image!"}]}`)
					return
				}
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-resume","attributes":{"videoDeliveryState":{"state":"COMPLETE"},"previewFrameTimeCode":"00:00:05.000"}}}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		ctx := asc.WithMediaPollInterval(context.Background(), time.Millisecond)
		if err := SetPreviewFrame(ctx, client, "prev-resume", "00:00:05.000"); err != nil {
			t.Fatalf("SetPreviewFrame() error: %v", err)
		}
		if patches != 2 {
			t.Fatalf("patches = %d, want 2", patches)
		}
		wantPolls := previewLegacyCompleteFallbackPolls + 3
		if polls != wantPolls {
			t.Fatalf("polls = %d, want %d", polls, wantPolls)
		}
	})

	t.Run("does not retry when legacy fallback PATCH gets invalid poster frame 409", func(t *testing.T) {
		polls := 0
		patches := 0
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appPreviews/prev-bad-tc":
				polls++
				if polls > previewLegacyCompleteFallbackPolls {
					writeAssetsTestJSON(w, http.StatusBadRequest, `{"errors":[{"status":"400","detail":"exceeded bad-tc poll budget"}]}`)
					return
				}
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-bad-tc","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
			case "PATCH /v1/appPreviews/prev-bad-tc":
				patches++
				writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","detail":"invalid time code","source":{"pointer":"/data/attributes/previewFrameTimeCode"}}]}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		ctx := asc.WithMediaPollInterval(context.Background(), time.Millisecond)
		err := SetPreviewFrame(ctx, client, "prev-bad-tc", "00:99:00.000")
		if err == nil {
			t.Fatal("expected error for invalid poster frame")
		}
		if !strings.Contains(err.Error(), "invalid time code") {
			t.Fatalf("expected invalid time code error, got %v", err)
		}
		if polls != previewLegacyCompleteFallbackPolls {
			t.Fatalf("polls = %d, want %d", polls, previewLegacyCompleteFallbackPolls)
		}
		if patches != 1 {
			t.Fatalf("patches = %d, want 1", patches)
		}
	})

	t.Run("retries legacy fallback PATCH when videoDeliveryState stays omitted after 409", func(t *testing.T) {
		polls := 0
		patches := 0
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appPreviews/prev-legacy-retry":
				polls++
				if polls > previewLegacyCompleteFallbackPolls*2 {
					writeAssetsTestJSON(w, http.StatusBadRequest, `{"errors":[{"status":"400","detail":"exceeded legacy retry poll budget"}]}`)
					return
				}
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-legacy-retry","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
			case "PATCH /v1/appPreviews/prev-legacy-retry":
				patches++
				if patches == 1 {
					writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","detail":"Asset Not in Complete state! can't update Image!"}]}`)
					return
				}
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-legacy-retry","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"previewFrameTimeCode":"00:00:06.000"}}}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		ctx := asc.WithMediaPollInterval(context.Background(), time.Millisecond)
		if err := SetPreviewFrame(ctx, client, "prev-legacy-retry", "00:00:06.000"); err != nil {
			t.Fatalf("SetPreviewFrame() error: %v", err)
		}
		if patches != 2 {
			t.Fatalf("patches = %d, want 2", patches)
		}
		wantPolls := previewLegacyCompleteFallbackPolls * 2
		if polls != wantPolls {
			t.Fatalf("polls = %d, want %d", polls, wantPolls)
		}
	})

	t.Run("fails fast when videoDeliveryState reports errors without state", func(t *testing.T) {
		polls := 0
		client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/v1/appPreviews/prev-video-err" {
				polls++
				if polls > 1 {
					writeAssetsTestJSON(w, http.StatusBadRequest, `{"errors":[{"status":"400","detail":"exceeded fail-fast poll budget"}]}`)
					return
				}
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-video-err","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"errors":[{"code":"VIDEO_INVALID","description":"unsupported codec"}]}}}}`)
				return
			}
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
		}))

		ctx := asc.WithMediaPollInterval(context.Background(), time.Millisecond)
		err := SetPreviewFrame(ctx, client, "prev-video-err", "00:00:01.000")
		if err == nil || !shared.IsValidationError(err) || !strings.Contains(err.Error(), "unsupported codec") {
			t.Fatalf("err = %v, want validation error preserving video delivery error diagnostic", err)
		}
		if polls != 1 {
			t.Fatalf("polls = %d, want 1", polls)
		}
	})

	t.Run("checks the video state returned by the legacy fallback PATCH and its read-back", func(t *testing.T) {
		const (
			legacy     = `{"data":{"type":"appPreviews","id":"prev-late","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`
			staleFrame = `{"data":{"type":"appPreviews","id":"prev-late","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"previewFrameTimeCode":"00:00:05:01"}}}`
			failed     = `{"data":{"type":"appPreviews","id":"prev-late","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"FAILED","errors":[{"code":"VIDEO_INVALID","description":"unsupported codec"}]},"previewFrameTimeCode":"00:00:06.000"}}}`
			processing = `{"data":{"type":"appPreviews","id":"prev-late","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"PROCESSING"},"previewFrameTimeCode":"00:00:06.000"}}}`
			complete   = `{"data":{"type":"appPreviews","id":"prev-late","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"COMPLETE"},"previewFrameTimeCode":"00:00:06.000"}}}`
			assetFail  = `{"data":{"type":"appPreviews","id":"prev-late","attributes":{"assetDeliveryState":{"state":"FAILED","errors":[{"code":"MEDIA_INVALID","description":"bad video"}]},"previewFrameTimeCode":"00:00:06.000"}}}`
		)
		for _, tc := range []struct {
			name      string
			patch     string
			afterward []string
			wantErr   string
		}{
			{name: "PATCH reports FAILED", patch: failed, wantErr: "unsupported codec"},
			{name: "PATCH reports PROCESSING", patch: processing, afterward: []string{processing, complete}},
			{name: "read-back reports FAILED", patch: staleFrame, afterward: []string{failed}, wantErr: "unsupported codec"},
			{name: "read-back reports PROCESSING", patch: staleFrame, afterward: []string{processing, complete}},
			{name: "PATCH reports PROCESSING then legacy delivery FAILED", patch: processing, afterward: []string{assetFail}, wantErr: "bad video"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				polls, patches := 0, 0
				client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.Method + " " + r.URL.Path {
					case "GET /v1/appPreviews/prev-late":
						polls++
						if patches == 0 && polls <= previewLegacyCompleteFallbackPolls {
							writeAssetsTestJSON(w, http.StatusOK, legacy)
							return
						}
						if next := polls - previewLegacyCompleteFallbackPolls - 1; patches == 1 && next < len(tc.afterward) {
							writeAssetsTestJSON(w, http.StatusOK, tc.afterward[next])
							return
						}
						writeAssetsTestJSON(w, http.StatusBadRequest, `{"errors":[{"status":"400","detail":"exceeded poll budget"}]}`)
					case "PATCH /v1/appPreviews/prev-late":
						patches++
						if patches > 1 {
							writeAssetsTestJSON(w, http.StatusBadRequest, `{"errors":[{"status":"400","detail":"PATCH re-sent"}]}`)
							return
						}
						writeAssetsTestJSON(w, http.StatusOK, tc.patch)
					default:
						writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
					}
				}))

				var err error
				synctest.Test(t, func(*testing.T) {
					ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
					defer cancel()
					err = SetPreviewFrame(ctx, client, "prev-late", "00:00:06.000")
				})
				if tc.wantErr == "" && err != nil {
					t.Fatalf("SetPreviewFrame() error: %v", err)
				}
				if tc.wantErr != "" && (err == nil || !shared.IsValidationError(err) || !strings.Contains(err.Error(), tc.wantErr)) {
					t.Fatalf("err = %v, want validation error containing %q", err, tc.wantErr)
				}
				if wantPolls := previewLegacyCompleteFallbackPolls + len(tc.afterward); polls != wantPolls || patches != 1 {
					t.Fatalf("polls=%d patches=%d, want %d/1", polls, patches, wantPolls)
				}
			})
		}
	})

	t.Run("reports state_not_ready when the accepted PATCH stays PROCESSING past the deadline", func(t *testing.T) {
		patched := false
		client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appPreviews/prev-slow":
				state := "COMPLETE"
				if patched {
					state = "PROCESSING"
				}
				writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":{"type":"appPreviews","id":"prev-slow","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":%q}}}}`, state))
			case "PATCH /v1/appPreviews/prev-slow":
				patched = true
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-slow","attributes":{"videoDeliveryState":{"state":"PROCESSING"},"previewFrameTimeCode":"00:00:06.000"}}}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))
		var err error
		synctest.Test(t, func(*testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
			defer cancel()
			err = SetPreviewFrame(ctx, client, "prev-slow", "00:00:06.000")
		})
		if diag, ok := shared.DiagnosticFromError(err); !patched || !ok || diag.Code != shared.DiagnosticStateNotReady {
			t.Fatalf("err = %v (diagnostic %+v, ok=%v, patched=%v), want %s after the PATCH", err, diag, ok, patched, shared.DiagnosticStateNotReady)
		}
	})

	t.Run("reports state_not_ready when reads after a PROCESSING video state omit delivery states past the deadline", func(t *testing.T) {
		const (
			processing = `{"data":{"type":"appPreviews","id":"prev-sparse","attributes":{"videoDeliveryState":{"state":"PROCESSING"}}}}`
			sparse     = `{"data":{"type":"appPreviews","id":"prev-sparse","attributes":{"previewFrameTimeCode":"00:00:05:01"}}}`
			assetOnly  = `{"data":{"type":"appPreviews","id":"prev-sparse","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`
		)
		for _, tc := range []struct {
			name           string
			rememberedOnly bool
			read           string
		}{
			{name: "PROCESSING remembered from the upload", rememberedOnly: true, read: sparse},
			{name: "PROCESSING remembered from the upload before asset-only reads", rememberedOnly: true, read: assetOnly},
			{name: "PROCESSING read on the first poll", read: sparse},
		} {
			t.Run(tc.name, func(t *testing.T) {
				polls := 0
				client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodGet || r.URL.Path != "/v1/appPreviews/prev-sparse" {
						writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
						return
					}
					polls++
					if polls == 1 && !tc.rememberedOnly {
						writeAssetsTestJSON(w, http.StatusOK, processing)
						return
					}
					writeAssetsTestJSON(w, http.StatusOK, tc.read)
				}))
				var err error
				synctest.Test(t, func(*testing.T) {
					ctx, cancel := context.WithTimeout(WithPreviewVideoStateTracking(context.Background()), time.Hour)
					defer cancel()
					if tc.rememberedOnly {
						state := "PROCESSING"
						ObservePreviewVideoState(ctx, "prev-sparse", asc.AppPreviewAttributes{VideoDeliveryState: &asc.AppMediaVideoState{State: &state}})
					}
					err = SetPreviewFrame(ctx, client, "prev-sparse", "00:00:06.000")
				})
				if diag, ok := shared.DiagnosticFromError(err); !ok || diag.Code != shared.DiagnosticStateNotReady || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("err = %v (diagnostic %+v, ok=%v), want %s timeout", err, diag, ok, shared.DiagnosticStateNotReady)
				}
				if polls < 2 {
					t.Fatalf("polls = %d, want sparse polls until the deadline", polls)
				}
			})
		}
	})

	t.Run("fails on a FAILED video state seen while waiting for delivery when poster-frame polls omit it", func(t *testing.T) {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "preview.mov")
		if err := os.WriteFile(filePath, []byte("preview-bytes"), 0o600); err != nil {
			t.Fatalf("write preview: %v", err)
		}
		uploadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut && r.URL.Path == "/upload" {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(uploadSrv.Close)
		uploadClient := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "POST /v1/appPreviews":
				writeAssetsTestJSON(w, http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appPreviews","id":"prev-failed","attributes":{"uploadOperations":[{"method":"PUT","url":"%s/upload","length":13,"offset":0}]}}}`, uploadSrv.URL))
			case "PATCH /v1/appPreviews/prev-failed":
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-failed","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`)
			case "GET /v1/appPreviews/prev-failed":
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-failed","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"videoDeliveryState":{"state":"FAILED","errors":[{"code":"VIDEO_INVALID","description":"unsupported codec"}]}}}}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))

		ctx := WithPreviewVideoStateTracking(context.WithValue(context.Background(), previewUploadModeKey{}, previewUploadMode{posterFrame: true}))
		item, err := UploadPreviewAsset(ctx, uploadClient, "set-1", filePath)
		if err != nil {
			t.Fatalf("UploadPreviewAsset() error: %v", err)
		}

		framePolls, patches := 0, 0
		frameClient := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/appPreviews/prev-failed":
				framePolls++
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-failed","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
			case "PATCH /v1/appPreviews/prev-failed":
				patches++
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appPreviews","id":"prev-failed","attributes":{"previewFrameTimeCode":"00:00:04.000"}}}`)
			default:
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
			}
		}))
		synctest.Test(t, func(*testing.T) {
			frameCtx, cancel := context.WithTimeout(ctx, time.Hour)
			defer cancel()
			err = SetPreviewFrame(frameCtx, frameClient, item.AssetID, "00:00:04.000")
		})
		if err == nil || !shared.IsValidationError(err) || !strings.Contains(err.Error(), "unsupported codec") {
			t.Fatalf("err = %v, want validation error with the observed video failure", err)
		}
		if framePolls != 1 || patches != 0 {
			t.Fatalf("framePolls=%d patches=%d, want 1/0", framePolls, patches)
		}
	})
}

// Catches --replace stopping with a half-deleted set because one old preview
// was already gone.
func TestDeleteExistingPreviewsContinuesPastMissingPreview(t *testing.T) {
	var deleted []string
	client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deleted = append(deleted, r.Method+" "+r.URL.Path)
		if len(deleted) == 1 {
			writeAssetsTestJSON(w, http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	_, err := deleteExistingPreviews(context.Background(), client, []asc.Resource[asc.AppPreviewAttributes]{{ID: "one"}, {ID: "two"}})
	if want := []string{"DELETE /v1/appPreviews/one", "DELETE /v1/appPreviews/two"}; err != nil || !reflect.DeepEqual(deleted, want) {
		t.Fatalf("err = %v, requests = %v, want %v", err, deleted, want)
	}
}
