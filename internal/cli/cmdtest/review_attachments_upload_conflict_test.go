package cmdtest

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// POST /v1/appStoreReviewAttachments and PATCH /v1/appStoreReviewAttachments/{id}
// document 409 responses. A reservation without upload operations leaves an
// attachment that the upload cannot finish.
func TestReviewAttachmentsUploadNamesListAndDeleteCommands(t *testing.T) {
	const (
		conflictBody = `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"attachment conflict detail"}]}`
		reserved     = `{"data":{"type":"appStoreReviewAttachments","id":"att-1","attributes":{"fileName":"review.pdf","fileSize":17,"uploadOperations":[{"method":"PUT","url":"https://upload.example/att-1","length":17,"offset":0}]}}}`
	)
	tests := []struct {
		name     string
		register func(reg *asctest.Registry)
		wantExit int
		wantType string
		wantText string
	}{
		{
			name: "create conflict",
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.POST("/v1/appStoreReviewAttachments"), asctest.JSON(http.StatusConflict, conflictBody))
			},
			wantExit: cmd.ExitConflict,
			wantType: "resource_conflict",
			wantText: "attachment conflict detail",
		},
		{
			name: "commit conflict",
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.POST("/v1/appStoreReviewAttachments"), asctest.JSON(http.StatusCreated, reserved))
				reg.Register(asctest.PATCH("/v1/appStoreReviewAttachments/att-1"), asctest.JSON(http.StatusConflict, conflictBody))
			},
			wantExit: cmd.ExitConflict,
			wantType: "resource_conflict",
			wantText: "failed to commit upload",
		},
		{
			name: "reservation without upload operations",
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.POST("/v1/appStoreReviewAttachments"), asctest.JSON(http.StatusCreated,
					`{"data":{"type":"appStoreReviewAttachments","id":"att-1","attributes":{"fileName":"review.pdf","fileSize":17}}}`))
			},
			wantExit: cmd.ExitError,
			wantType: "request_failed",
			wantText: "no upload operations returned",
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
				return screenshotsUploadJSONResponse(http.StatusOK, `{}`)
			}))
			reg := asctest.NewRegistry(t)
			for range 2 {
				test.register(reg)
			}

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
			if code != test.wantExit || stdout != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
			const wantHint = "Hint: List the review detail's attachments with `asc review attachments-list --review-detail REVIEW_DETAIL_ID`. Delete an attachment you no longer need, or one this upload left unfinished, with `asc review attachments-delete --id ATTACHMENT_ID --confirm`, then retry the upload.\n"
			if !strings.Contains(stderr, test.wantText) || !strings.Contains(stderr, wantHint) {
				t.Fatalf("stderr = %q, want %q and %q", stderr, test.wantText, wantHint)
			}

			stdout, stderr, code = runWithDeps(t, stubClient(t, reg), append([]string{"--error-format", "json"}, args...)...)
			if code != test.wantExit || stdout != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
			var envelope struct {
				Error struct {
					Type     string `json:"type"`
					Hint     string `json:"hint"`
					ExitCode int    `json:"exit_code"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("decode JSON error: %v, got %q", err, stderr)
			}
			if envelope.Error.Type != test.wantType || envelope.Error.ExitCode != test.wantExit || !strings.Contains(envelope.Error.Hint, "asc review attachments-delete --id ATTACHMENT_ID --confirm") {
				t.Fatalf("JSON error = %+v", envelope.Error)
			}
			for _, private := range []string{"detail-1", "att-1", "attachment conflict detail"} {
				if strings.Contains(envelope.Error.Hint, private) {
					t.Fatalf("JSON hint exposed %q: %q", private, envelope.Error.Hint)
				}
			}
		})
	}
}
