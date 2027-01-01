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
			wantStderr:   "check for one with `asc review attachments-list --review-detail detail-1`. To put this file in its place, delete it with `asc review attachments-delete --id ATTACHMENT_ID --confirm`",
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

func TestReviewAttachmentsUploadReplacesAndWaits(t *testing.T) {
	const (
		oldAttachment = `{"data":[{"type":"appStoreReviewAttachments","id":"att-old","attributes":{"fileName":"old.pdf"}}]}`
		conflict      = `{"errors":[{"status":"409","code":"STATE_ERROR","title":"conflict","detail":"conflict"}]}`
	)
	attachment := func(state string) string {
		return `{"data":{"type":"appStoreReviewAttachments","id":"att-1","attributes":{"fileName":"review.pdf","assetDeliveryState":{"state":"` + state + `"},"uploadOperations":[{"method":"PUT","url":"https://upload.example/att-1","length":5,"offset":0}]}}}`
	}
	for _, tc := range []struct {
		name          string
		deleteStatus  int
		createStatus  int
		createBody    string
		states        []string
		wantExit      int
		want, notWant string
		flags         []string
	}{
		{"complete", 204, 201, attachment("AWAITING_UPLOAD"), []string{"UPLOAD_COMPLETE", "COMPLETE"}, 0, `"replacedAttachmentIds":["att-old"]`, "Hint:", nil},
		{"processing fails", 204, 201, attachment("AWAITING_UPLOAD"), []string{"FAILED"}, cmd.ExitError, "App Store Connect marked attachment att-1 as FAILED", "attachments-list", nil},
		{"processing failure names the deletion in JSON", 204, 201, attachment("AWAITING_UPLOAD"), []string{"FAILED"}, cmd.ExitError, "--replace had already deleted the previous attachment.", "attachments-list", []string{"--error-format", "json"}},
		{"wait runs out", 204, 201, attachment("AWAITING_UPLOAD"), []string{"UPLOAD_COMPLETE"}, cmd.ExitError, "did not finish processing it within --timeout 500ms in state UPLOAD_COMPLETE; do not upload it again", "ASC_TIMEOUT", []string{"--timeout", "500ms"}},
		{"delete refused", 409, 0, "", nil, cmd.ExitConflict, "nothing was uploaded: failed to delete attachment att-old", "Deleted attachment", nil},
		{"upload refused after the delete", 204, 409, conflict, nil, cmd.ExitConflict, "--replace had already deleted att-old (old.pdf). See what the review detail holds with `asc review attachments-list --review-detail detail-1`", "with --replace --confirm", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			file := filepath.Join(t.TempDir(), "review.pdf")
			if err := os.WriteFile(file, []byte("named"), 0o600); err != nil {
				t.Fatal(err)
			}
			asctest.SwapDefaultTransport(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
				return screenshotsUploadJSONResponse(http.StatusOK, `{}`)
			}))
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreReviewDetail"), asctest.JSON(200, `{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{}}}`))
			reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1/appStoreReviewAttachments", "limit=200"), asctest.JSON(200, oldAttachment))
			deleteBody := ""
			if tc.deleteStatus != 204 {
				deleteBody = conflict
			}
			reg.Register(asctest.DELETE("/v1/appStoreReviewAttachments/att-old"), func(req *http.Request) (*http.Response, error) {
				// The file moves away once the old attachment is gone. Windows keeps an open file in place.
				if runtime.GOOS != "windows" {
					if err := os.Rename(file, file+".moved"); err != nil {
						t.Error(err)
					}
				}
				return asctest.JSON(tc.deleteStatus, deleteBody)(req)
			})
			if tc.createStatus != 0 {
				reg.Register(asctest.POST("/v1/appStoreReviewAttachments"), asctest.JSON(tc.createStatus, tc.createBody))
			}
			if len(tc.states) > 0 {
				reg.Register(asctest.PATCH("/v1/appStoreReviewAttachments/att-1"), asctest.JSON(200, attachment("UPLOAD_COMPLETE")))
			}
			for _, state := range tc.states {
				reg.Register(asctest.GET("/v1/appStoreReviewAttachments/att-1"), asctest.JSON(200, attachment(state)))
			}
			args := []string{"review", "attachments-upload", "--version-id", "version-1", "--file", file, "--replace", "--confirm", "--wait", "--poll-interval", "1s", "--output", "json"}
			if len(tc.flags) > 0 && tc.flags[0] == "--error-format" {
				args = append(tc.flags, args...)
			} else {
				args = append(args, tc.flags...)
			}
			d, stdout, stderr := newTestDeps(t, stubClient(t, reg))
			code := runWithDepsOnFakeClock(t, d, "1.2.3", args...)
			if code != tc.wantExit || !strings.Contains(stdout.String()+stderr.String(), tc.want) || strings.Contains(stderr.String(), tc.notWant) {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
		})
	}
}

// Catches --replace deleting an attachment although the target is not certain
// or the file cannot be uploaded: every case must stop before a DELETE.
func TestReviewAttachmentsReplaceStopsBeforeDeleting(t *testing.T) {
	redirect := func(location string) asctest.Responder {
		return func(req *http.Request) (*http.Response, error) {
			resp, err := asctest.JSON(http.StatusTemporaryRedirect, `{}`)(req)
			resp.Header.Set("Location", location)
			return resp, err
		}
	}
	versionDetail := asctest.GET("/v1/appStoreVersions/version-1/appStoreReviewDetail")
	for _, tc := range []struct {
		name     string
		fileName string
		target   []string
		stubs    func(*asctest.Registry)
		want     string
	}{
		{"blank selector", "review.pdf", []string{"--review-detail", "detail-1", "--version-id", ""}, nil, "--version-id must not be empty"},
		{"blank file name", " ", []string{"--review-detail", "detail-1"}, nil, "App Store Connect requires a file name"},
		{"redirected detail", "review.pdf", []string{"--version-id", "version-1"}, func(reg *asctest.Registry) {
			reg.Register(versionDetail, redirect("/v1/appStoreVersions/version-2/appStoreReviewDetail"))
		}, "failed to read the review detail"},
		{"redirected list", "review.pdf", []string{"--version-id", "version-1"}, func(reg *asctest.Registry) {
			reg.Register(versionDetail, asctest.JSON(200, `{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{}}}`))
			reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1/appStoreReviewAttachments", "limit=200"), redirect("/v1/appStoreReviewDetails/detail-2/appStoreReviewAttachments"))
		}, "failed to list the attachments to replace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.fileName == " " && runtime.GOOS == "windows" {
				t.Skip("Windows trims trailing spaces from path components")
			}
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			file := filepath.Join(t.TempDir(), tc.fileName)
			if err := os.WriteFile(file, []byte("named"), 0o600); err != nil {
				t.Fatal(err)
			}
			reg := asctest.NewRegistry(t)
			if tc.stubs != nil {
				tc.stubs(reg)
			}
			args := append([]string{"review", "attachments-upload", "--file", file, "--replace", "--confirm"}, tc.target...)
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
			if code == 0 || stdout != "" || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
		})
	}
}

func TestReviewAttachmentsListTakesVersionSelectors(t *testing.T) {
	const (
		detail      = `{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{}}}`
		attachments = `{"data":[{"type":"appStoreReviewAttachments","id":"att-1","attributes":{"fileName":"review.pdf"}}]}`
	)
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	// The app is configured only for the first lookup: a later change must not
	// move the command to another app.
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/100000001/appStoreVersions", "filter[versionString]=1.2", "filter[platform]=IOS", "limit=10"),
		asctest.JSON(200, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2","platform":"IOS"}}]}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreReviewDetail"), asctest.JSON(200, detail))
	reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1/appStoreReviewAttachments"), asctest.JSON(200, attachments))
	d, out, errOut := newTestDeps(t, stubClient(t, reg))
	lookupEnv, lookups := d.LookupEnv, 0
	d.LookupEnv = func(name string) (string, bool) {
		if name != "ASC_APP_ID" {
			return lookupEnv(name)
		}
		if lookups++; lookups == 1 {
			return "100000001", true
		}
		return "200000002", true
	}
	if code := cmd.RunWithDeps([]string{"review", "attachments-list", "--version", "1.2", "--output", "json"}, "1.2.3", d); code != 0 || !strings.Contains(out.String(), `"id":"att-1"`) {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	reg = asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1", "fields[appStoreReviewDetails]=appStoreVersion", "include=appStoreVersion"),
		asctest.JSON(200, `{"data":{"type":"appStoreReviewDetails","id":"detail-1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}}`))
	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "review", "attachments-list", "--review-detail", "detail-1", "--version-id", "version-9")
	if code == 0 || stdout != "" || !strings.Contains(stderr, `review detail "detail-1" belongs to version "version-1", not "version-9"`) {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}

	// --version is looked up in the configured app also next to --review-detail.
	t.Setenv("ASC_APP_ID", "100000001")
	reg = asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/100000001/appStoreVersions", "filter[versionString]=1.2", "filter[platform]=IOS", "limit=10"),
		asctest.JSON(200, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2","platform":"IOS"}}]}`))
	reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1", "fields[appStoreReviewDetails]=appStoreVersion", "include=appStoreVersion"),
		asctest.JSON(200, `{"data":{"type":"appStoreReviewDetails","id":"detail-1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}}`))
	reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1/appStoreReviewAttachments"), asctest.JSON(200, attachments))
	stdout, stderr, code = runWithDeps(t, stubClient(t, reg), "review", "attachments-list", "--review-detail", "detail-1", "--version", "1.2")
	if code != 0 || !strings.Contains(stdout, `"id":"att-1"`) {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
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
