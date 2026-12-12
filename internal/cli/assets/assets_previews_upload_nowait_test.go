package assets

import (
	"cmp"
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

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestAssetsPreviewsUploadCommandNoWaitFlagConflicts(t *testing.T) {
	tests := []struct {
		name           string
		extraFlags     []string
		wantSubstrings []string
	}{
		{
			name:           "no-wait with time-code",
			extraFlags:     []string{"--no-wait", "--time-code", "00:00:05:00"},
			wantSubstrings: []string{"--no-wait", "--time-code"},
		},
		{
			name:           "no-wait with asset-library",
			extraFlags:     []string{"--no-wait", "--asset-library"},
			wantSubstrings: []string{"--no-wait", "--asset-library", "asc asset-library videos upload --no-wait"},
		},
		{
			name:           "no-wait with poll-interval",
			extraFlags:     []string{"--no-wait", "--poll-interval", "5s"},
			wantSubstrings: []string{"--no-wait", "--poll-interval"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, stdout, stderr := newAssetsTestDeps(nil)
			cmd := assetsPreviewsUploadCommandWithDependencies(d, previewUploadDependencies{})
			cmd.FlagSet.SetOutput(io.Discard)
			args := append([]string{
				"--version-localization", "LOC_ID",
				"--path", "./previews",
				"--device-type", "IPHONE_65",
			}, tt.extraFlags...)
			if err := cmd.FlagSet.Parse(args); err != nil {
				t.Fatalf("parse error: %v", err)
			}

			runErr := cmd.Exec(context.Background(), cmd.FlagSet.Args())
			if stdout.String() != "" {
				t.Fatalf("expected empty stdout, got %q", stdout.String())
			}
			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected flag.ErrHelp, got %v", runErr)
			}
			for _, want := range tt.wantSubstrings {
				if !strings.Contains(stderr.String(), want) {
					t.Fatalf("stderr = %q, want substring %q", stderr.String(), want)
				}
			}
		})
	}
}

func TestAssetsPreviewsUploadCommandStateResolution(t *testing.T) {
	const processing = `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"sourceFileChecksum":"eaf168573c1b42c40001436e7cd2f1d5","videoDeliveryState":{"state":"PROCESSING"}}}}`
	const failed = `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"videoDeliveryState":{"state":"FAILED","errors":[{"code":"VIDEO_INVALID","description":"bad codec"}]},"assetDeliveryState":{"state":"COMPLETE"}}}}`

	tests := []struct {
		name         string
		wait         bool
		patchStatus  int
		patchBody    string
		getBody      string
		pollBody     string
		wantFailure  string
		wantGetCalls int
		wantState    string
	}{
		{
			name:        "commit reports failed video despite completed asset",
			wait:        true,
			patchBody:   failed,
			wantState:   "rolled-back",
			wantFailure: "VIDEO_INVALID: bad codec",
		},
		{
			name:         "video fails after successful commit and asset delivery",
			wait:         true,
			patchBody:    processing,
			getBody:      failed,
			wantGetCalls: 1,
			wantState:    "rolled-back",
			wantFailure:  "VIDEO_INVALID: bad codec",
		},
		{
			name:         "recovered preview finishes with video delivery state alone",
			wait:         true,
			patchBody:    `{"data":`,
			getBody:      processing,
			pollBody:     `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"videoDeliveryState":{"state":"COMPLETE"}}}}`,
			wantGetCalls: 2,
			wantState:    "COMPLETE",
		},
		{
			name:         "recovered video fails after asset delivery",
			wait:         true,
			patchBody:    `{"data":`,
			getBody:      processing,
			pollBody:     failed,
			wantGetCalls: 2,
			wantState:    "rolled-back",
			wantFailure:  "VIDEO_INVALID: bad codec",
		},
		{
			name:         "conflict after matching preview was committed",
			patchStatus:  http.StatusConflict,
			patchBody:    `{"errors":[{"status":"409","code":"STATE_ERROR","title":"Invalid state","detail":"Already uploaded"}]}`,
			getBody:      processing,
			wantGetCalls: 1,
			wantState:    "PROCESSING",
		},
		{
			name:         "commit response cut short after upload",
			patchStatus:  http.StatusOK,
			patchBody:    `{"data":`,
			getBody:      `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"sourceFileChecksum":"eaf168573c1b42c40001436e7cd2f1d5","videoDeliveryState":{"state":"COMPLETE"}}}}`,
			wantGetCalls: 1,
			wantState:    "COMPLETE",
		},
		{
			name:         "prefers videoDeliveryState over assetDeliveryState",
			patchBody:    `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"fileName":"preview.mov","videoDeliveryState":{"state":"PROCESSING"},"assetDeliveryState":{"state":"AWAITING_UPLOAD"}}}}`,
			wantGetCalls: 0,
			wantState:    "PROCESSING",
		},
		{
			name:         "falls back to assetDeliveryState when videoDeliveryState omitted",
			patchBody:    `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"fileName":"preview.mov","assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`,
			wantGetCalls: 0,
			wantState:    "UPLOAD_COMPLETE",
		},
		{
			name:         "fetches preview once when patch omits both states",
			patchBody:    `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"fileName":"preview.mov"}}}`,
			getBody:      `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"fileName":"preview.mov","videoDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`,
			wantGetCalls: 1,
			wantState:    "UPLOAD_COMPLETE",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			filePath := filepath.Join(dir, "preview.mov")
			content := []byte("preview-bytes")
			if err := os.WriteFile(filePath, content, 0o600); err != nil {
				t.Fatalf("write preview: %v", err)
			}

			var transferred []byte
			uploadServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var err error
				transferred, err = io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read upload body: %v", err)
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer uploadServer.Close()

			getCalls, patchCalls := 0, 0
			client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}],"links":{}}`)
				case r.Method == http.MethodGet && r.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
				case r.Method == http.MethodPost && r.URL.Path == "/v1/appPreviews":
					writeAssetsTestJSON(w, http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appPreviews","id":"preview-1","attributes":{"fileName":"preview.mov","assetDeliveryState":{"state":"AWAITING_UPLOAD"},"uploadOperations":[{"method":"PUT","url":%q,"offset":0,"length":%d}]}}}`, uploadServer.URL+"/part", len(content)))
				case r.Method == http.MethodPatch && r.URL.Path == "/v1/appPreviews/preview-1":
					patchCalls++
					writeAssetsTestJSON(w, cmp.Or(tc.patchStatus, http.StatusOK), tc.patchBody)
				case r.Method == http.MethodGet && r.URL.Path == "/v1/appPreviews/preview-1":
					getCalls++
					if getCalls > tc.wantGetCalls {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if getCalls == 2 {
						writeAssetsTestJSON(w, http.StatusOK, tc.pollBody)
						return
					}
					writeAssetsTestJSON(w, http.StatusOK, tc.getBody)
				case r.Method == http.MethodDelete && r.URL.Path == "/v1/appPreviews/preview-1" && tc.wantFailure != "":
					w.WriteHeader(http.StatusNoContent)
				case r.Method == http.MethodGet && r.URL.Path == "/v1/appPreviewSets/set-1/relationships/appPreviews":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviews","id":"preview-1"}],"links":{}}`)
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
				}
			}))

			d, stdout, stderr := newAssetsTestDeps(func() (*asc.Client, error) { return client, nil })
			cmd := assetsPreviewsUploadCommandWithDependencies(d, previewUploadDependencies{})
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse([]string{
				"--version-localization", "LOC_ID",
				"--path", filePath,
				"--device-type", "IPHONE_65",
				fmt.Sprintf("--no-wait=%t", !tc.wait),
				"--output", "json",
			}); err != nil {
				t.Fatalf("parse error: %v", err)
			}

			err := cmd.Exec(context.Background(), cmd.FlagSet.Args())
			if tc.wantFailure != "" {
				if asc.UploadPhaseOf(err) != asc.UploadPhaseProcessing || !strings.Contains(err.Error(), tc.wantFailure) {
					t.Fatalf("expected video processing failure %q, got %v", tc.wantFailure, err)
				}
			} else if err != nil {
				t.Fatalf("Exec() error = %v, stderr = %q", err, stderr.String())
			}
			if patchCalls != 1 {
				t.Fatalf("commit calls = %d, want 1", patchCalls)
			}
			if getCalls != tc.wantGetCalls {
				t.Fatalf("GET /v1/appPreviews/preview-1 calls = %d, want %d", getCalls, tc.wantGetCalls)
			}
			if string(transferred) != string(content) {
				t.Fatalf("transferred = %q, want %q", transferred, content)
			}
			var got asc.AppPreviewUploadResult
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("unmarshal stdout %q: %v", stdout.String(), err)
			}
			if len(got.Results) != 1 || got.Results[0].AssetID != "preview-1" || got.Results[0].State != tc.wantState {
				t.Fatalf("results = %+v, want preview-1 %s", got.Results, tc.wantState)
			}
		})
	}
}

func TestAssetsPreviewsUploadCommandNoWaitCommitFailuresRollback(t *testing.T) {
	tests := []struct {
		name        string
		patchStatus int
		patchBody   string
		getBody     string
		wantErr     string
		wantPhase   asc.UploadPhase
	}{
		{
			name:        "state conflict with different checksum",
			patchStatus: http.StatusConflict,
			patchBody:   `{"errors":[{"status":"409","code":"STATE_ERROR","title":"Invalid state","detail":"Cannot commit preview"}]}`,
			getBody:     `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"sourceFileChecksum":"d41d8cd98f00b204e9800998ecf8427e","videoDeliveryState":{"state":"COMPLETE"}}}}`,
			wantErr:     "Cannot commit preview",
			wantPhase:   asc.UploadPhaseCommit,
		},
		{
			name:      "videoDeliveryState FAILED",
			patchBody: `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"fileName":"preview.mov","videoDeliveryState":{"state":"FAILED","errors":[{"code":"VIDEO_INVALID","description":"bad codec"}]},"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`,
			wantErr:   "VIDEO_INVALID: bad codec",
			wantPhase: asc.UploadPhaseProcessing,
		},
		{
			name:      "assetDeliveryState FAILED",
			patchBody: `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"fileName":"preview.mov","assetDeliveryState":{"state":"FAILED","errors":[{"code":"UPLOAD_FAILED","description":"corrupt"}]}}}}`,
			wantErr:   "UPLOAD_FAILED: corrupt",
			wantPhase: asc.UploadPhaseProcessing,
		},
		{
			name:      "state remains AWAITING_UPLOAD",
			patchBody: `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"fileName":"preview.mov","assetDeliveryState":{"state":"AWAITING_UPLOAD"}}}}`,
			wantErr:   `delivery state "AWAITING_UPLOAD"`,
			wantPhase: asc.UploadPhaseCommit,
		},
		{
			name:      "state omitted on both patch and fallback get",
			patchBody: `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"fileName":"preview.mov"}}}`,
			getBody:   `{"data":{"type":"appPreviews","id":"preview-1","attributes":{"fileName":"preview.mov"}}}`,
			wantErr:   "missing delivery state",
			wantPhase: asc.UploadPhaseCommit,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			filePath := filepath.Join(dir, "preview.mov")
			content := []byte("preview-bytes")
			if err := os.WriteFile(filePath, content, 0o600); err != nil {
				t.Fatalf("write preview: %v", err)
			}

			uploadServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				w.WriteHeader(http.StatusOK)
			}))
			defer uploadServer.Close()

			deleted := false
			client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}],"links":{}}`)
				case r.Method == http.MethodGet && r.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
				case r.Method == http.MethodPost && r.URL.Path == "/v1/appPreviews":
					writeAssetsTestJSON(w, http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appPreviews","id":"preview-1","attributes":{"fileName":"preview.mov","assetDeliveryState":{"state":"AWAITING_UPLOAD"},"uploadOperations":[{"method":"PUT","url":%q,"offset":0,"length":%d}]}}}`, uploadServer.URL+"/part", len(content)))
				case r.Method == http.MethodPatch && r.URL.Path == "/v1/appPreviews/preview-1":
					writeAssetsTestJSON(w, cmp.Or(tc.patchStatus, http.StatusOK), tc.patchBody)
				case r.Method == http.MethodGet && r.URL.Path == "/v1/appPreviews/preview-1":
					writeAssetsTestJSON(w, http.StatusOK, tc.getBody)
				case r.Method == http.MethodDelete && r.URL.Path == "/v1/appPreviews/preview-1":
					deleted = true
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
				}
			}))

			d, stdout, _ := newAssetsTestDeps(func() (*asc.Client, error) { return client, nil })
			cmd := assetsPreviewsUploadCommandWithDependencies(d, previewUploadDependencies{})
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse([]string{
				"--version-localization", "LOC_ID",
				"--path", filePath,
				"--device-type", "IPHONE_65",
				"--no-wait",
				"--output", "json",
			}); err != nil {
				t.Fatalf("parse error: %v", err)
			}

			runErr := cmd.Exec(context.Background(), cmd.FlagSet.Args())
			if runErr == nil || !strings.Contains(runErr.Error(), tc.wantErr) {
				t.Fatalf("Exec() err = %v, want substring %q", runErr, tc.wantErr)
			}
			if !deleted {
				t.Fatal("expected rollback DELETE /v1/appPreviews/preview-1")
			}

			var got asc.AppPreviewUploadResult
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("unmarshal stdout %q: %v", stdout.String(), err)
			}
			if len(got.Failures) != 1 || got.Failures[0].FailedPhase != string(tc.wantPhase) {
				t.Fatalf("failures = %+v, want 1 failure with failedPhase=%s", got.Failures, tc.wantPhase)
			}
		})
	}
}

func TestAssetsPreviewsUploadCommandNoWaitSyncsMultiFileOrder(t *testing.T) {
	dir := t.TempDir()
	firstPath := filepath.Join(dir, "01-first.mov")
	secondPath := filepath.Join(dir, "02-second.mov")
	content := []byte("preview-bytes")
	if err := os.WriteFile(firstPath, content, 0o600); err != nil {
		t.Fatalf("write first preview: %v", err)
	}
	if err := os.WriteFile(secondPath, content, 0o600); err != nil {
		t.Fatalf("write second preview: %v", err)
	}

	uploadServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer uploadServer.Close()

	createCount := 0
	pollGets := 0
	var patchedOrder []string
	client := newAssetsUploadTestServerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/appStoreVersionLocalizations/LOC_ID/appPreviewSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"set-1","attributes":{"previewType":"IPHONE_65"}}],"links":{}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/appPreviewSets/set-1/appPreviews":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/appPreviews":
			createCount++
			id := fmt.Sprintf("preview-%d", createCount)
			fileName := fmt.Sprintf("0%d.mov", createCount)
			writeAssetsTestJSON(w, http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appPreviews","id":%q,"attributes":{"fileName":%q,"assetDeliveryState":{"state":"AWAITING_UPLOAD"},"uploadOperations":[{"method":"PUT","url":%q,"offset":0,"length":%d}]}}}`, id, fileName, uploadServer.URL+"/"+id, len(content)))
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/v1/appPreviews/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/appPreviews/")
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":{"type":"appPreviews","id":%q,"attributes":{"videoDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`, id))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/appPreviews/"):
			pollGets++
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected poll"}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/appPreviewSets/set-1/relationships/appPreviews":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appPreviews","id":"preview-2"},{"type":"appPreviews","id":"preview-1"}],"links":{}}`)
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/appPreviewSets/set-1/relationships/appPreviews":
			var payload asc.RelationshipRequest
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode order payload: %v", err)
			}
			for _, item := range payload.Data {
				patchedOrder = append(patchedOrder, item.ID)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"unexpected request"}]}`)
		}
	}))

	d, stdout, stderr := newAssetsTestDeps(func() (*asc.Client, error) { return client, nil })
	cmd := assetsPreviewsUploadCommandWithDependencies(d, previewUploadDependencies{})
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{
		"--version-localization", "LOC_ID",
		"--path", dir,
		"--device-type", "IPHONE_65",
		"--no-wait",
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	if err := cmd.Exec(context.Background(), cmd.FlagSet.Args()); err != nil {
		t.Fatalf("Exec() error = %v, stderr = %q", err, stderr.String())
	}
	if pollGets != 0 {
		t.Fatalf("polling GET requests = %d, want 0", pollGets)
	}
	wantOrder := []string{"preview-1", "preview-2"}
	if !reflect.DeepEqual(patchedOrder, wantOrder) {
		t.Fatalf("patched preview order = %v, want %v", patchedOrder, wantOrder)
	}
	var got asc.AppPreviewUploadResult
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal stdout %q: %v", stdout.String(), err)
	}
	if len(got.Results) != 2 || got.Results[0].AssetID != "preview-1" || got.Results[1].AssetID != "preview-2" {
		t.Fatalf("results = %+v, want preview-1 then preview-2", got.Results)
	}
}
