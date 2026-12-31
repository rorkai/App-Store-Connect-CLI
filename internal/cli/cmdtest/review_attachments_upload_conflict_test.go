package cmdtest

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// attachments-upload deletes the attachment it reserved when the upload fails
// before the commit, exactly once, and never after a commit attempt. POST,
// PATCH, and DELETE on /v1/appStoreReviewAttachments document 409 responses.
func TestReviewAttachmentsUploadDiscardsItsReservationBeforeCommit(t *testing.T) {
	const (
		conflictBody = `{"errors":[{"status":"409","code":"STATE_ERROR","title":"conflict","detail":"conflict"}]}`
		withOps      = `{"data":{"type":"appStoreReviewAttachments","id":"att-1","attributes":{"fileName":"review.pdf","fileSize":17,"uploadOperations":[{"method":"PUT","url":"https://upload.example/att-1","length":17,"offset":0}]}}}`
		failed       = `{"data":{"type":"appStoreReviewAttachments","id":"att-1","attributes":{"fileName":"review.pdf","fileSize":17,"assetDeliveryState":{"state":"FAILED","errors":[{"code":"FILE_CORRUPT","description":"The file is damaged."}]}}}}`
		withoutOps   = `{"data":{"type":"appStoreReviewAttachments","id":"att-1","attributes":{"fileName":"review.pdf","fileSize":17}}}`
	)
	tests := []struct {
		name                                                     string
		createStatus                                             int
		createBody                                               string
		transferFails, commitConflicts, deleteFails, commitFails bool
		wantExit                                                 int
		wantType                                                 string
		wantDeletes, wantCommits                                 int
		wantStderr, wantJSONHint                                 string
	}{
		{
			name: "create conflict", createStatus: http.StatusConflict, createBody: conflictBody, wantExit: cmd.ExitConflict, wantType: "resource_conflict",
			wantStderr:   "Hint: App Store Connect refused the attachment for the current state of this review detail. Check the attachments it already has with `asc review attachments-list --review-detail REVIEW_DETAIL_ID` before retrying.\n",
			wantJSONHint: "asc review attachments-list --review-detail REVIEW_DETAIL_ID",
		},
		{
			name: "reservation without upload operations", createStatus: http.StatusCreated, createBody: withoutOps, wantExit: cmd.ExitError, wantType: "request_failed", wantDeletes: 1,
			wantStderr: "Deleted reserved attachment att-1\n",
		},
		{
			name: "transfer failure", createStatus: http.StatusCreated, createBody: withOps, transferFails: true, wantDeletes: 1,
			wantStderr: "Deleted reserved attachment att-1\n",
		},
		{
			name: "commit conflict keeps the reservation", createStatus: http.StatusCreated, createBody: withOps, commitConflicts: true, wantExit: cmd.ExitConflict, wantType: "resource_conflict", wantCommits: 1,
			wantStderr: "Hint: App Store Connect refused to finish this attachment. Check its state with `asc review attachments-get --id ATTACHMENT_ID`.", wantJSONHint: "asc review attachments-delete --id ATTACHMENT_ID --confirm",
		},
		{
			name: "commit answered with a FAILED state", createStatus: http.StatusCreated, createBody: withOps, commitFails: true, wantExit: cmd.ExitError, wantType: "request_failed", wantCommits: 1,
			wantStderr: "App Store Connect marked attachment att-1 as FAILED: FILE_CORRUPT (The file is damaged.)", wantJSONHint: "asc review attachments-get --id ATTACHMENT_ID",
		},
		{
			name: "failed delete keeps the upload failure's exit code", createStatus: http.StatusCreated, createBody: withoutOps, deleteFails: true, wantExit: cmd.ExitError, wantType: "request_failed", wantDeletes: 1,
			wantStderr: "Delete it with `asc review attachments-delete --id att-1 --confirm` before retrying the upload.", wantJSONHint: "asc review attachments-delete --id ATTACHMENT_ID --confirm",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			file := filepath.Join(t.TempDir(), "review.pdf")
			if err := os.WriteFile(file, []byte("review attachment"), 0o600); err != nil {
				t.Fatal(err)
			}
			args := []string{"review", "attachments-upload", "--review-detail", "detail-1", "--file", file}
			asctest.SwapDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodPut || req.URL.Host != "upload.example" {
					t.Fatalf("unexpected upload request: %s %s", req.Method, req.URL)
				}
				if test.transferFails {
					return screenshotsUploadJSONResponse(http.StatusForbidden, `{}`)
				}
				return screenshotsUploadJSONResponse(http.StatusOK, `{}`)
			}))
			deletes, commits := 0, 0
			api := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appStoreReviewAttachments":
					return screenshotsUploadJSONResponse(test.createStatus, test.createBody)
				case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreReviewAttachments/att-1":
					commits++
					if test.commitConflicts {
						return screenshotsUploadJSONResponse(http.StatusConflict, conflictBody)
					}
					if test.commitFails {
						return screenshotsUploadJSONResponse(http.StatusOK, failed)
					}
					return screenshotsUploadJSONResponse(http.StatusOK, withOps)
				case req.Method == http.MethodDelete && req.URL.Path == "/v1/appStoreReviewAttachments/att-1":
					deletes++
					if commits > 0 {
						t.Error("deleted the attachment after a commit attempt")
					}
					if test.deleteFails {
						return screenshotsUploadJSONResponse(http.StatusConflict, conflictBody)
					}
					return screenshotsUploadJSONResponse(http.StatusNoContent, "")
				}
				t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				return screenshotsUploadJSONResponse(http.StatusNotFound, `{}`)
			})

			stdout, stderr, code := runWithDeps(t, stubClient(t, api), args...)
			if code == 0 || (test.wantExit != 0 && code != test.wantExit) || stdout != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
			if !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if deletes != test.wantDeletes || commits != test.wantCommits {
				t.Fatalf("deletes = %d, commits = %d, want %d and %d", deletes, commits, test.wantDeletes, test.wantCommits)
			}
			if test.wantJSONHint == "" && test.wantType == "" {
				return
			}

			deletes, commits = 0, 0
			stdout, stderr, code = runWithDeps(t, stubClient(t, api), append([]string{"--error-format", "json"}, args...)...)
			if code == 0 || (test.wantExit != 0 && code != test.wantExit) || stdout != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
			var envelope struct {
				Error struct {
					Type     string `json:"type"`
					Hint     string `json:"hint"`
					ExitCode int    `json:"exit_code"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr[strings.LastIndex(stderr, `{"schema_version"`):]), &envelope); err != nil {
				t.Fatalf("decode JSON error: %v, got %q", err, stderr)
			}
			if (test.wantType != "" && (envelope.Error.Type != test.wantType || envelope.Error.ExitCode != test.wantExit)) || !strings.Contains(envelope.Error.Hint, test.wantJSONHint) {
				t.Fatalf("JSON error = %+v", envelope.Error)
			}
			for _, private := range []string{"detail-1", "att-1"} {
				if strings.Contains(envelope.Error.Hint, private) {
					t.Fatalf("JSON hint exposed %q: %q", private, envelope.Error.Hint)
				}
			}
		})
	}
}

// Catches a file name that ends in a space uploading the file without the space.
func TestReviewAttachmentsUploadKeepsSpacesInFileName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows trims trailing spaces from path components")
	}
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	other := filepath.Join(t.TempDir(), "review.pdf")
	for path, content := range map[string]string{other: "the other file", other + " ": "named"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.POST("/v1/appStoreReviewAttachments").JSONBody(`{"data":{"type":"appStoreReviewAttachments","attributes":{"fileName":"review.pdf","fileSize":5},"relationships":{"appStoreReviewDetail":{"data":{"type":"appStoreReviewDetails","id":"detail-1"}}}}}`),
		asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`))
	_, _, _ = runWithDeps(t, stubClient(t, reg), "review", "attachments-upload", "--review-detail", "detail-1", "--file", other+" ")
}
