package cmdtest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const landedBuildUploadsListBody = `{"data":[{"type":"buildUploads","id":"upload-old","attributes":{"cfBundleShortVersionString":"1.0","cfBundleVersion":"42","platform":"IOS","state":{"state":"COMPLETE"}}}],"links":{}}`

func TestBuildsUploadDetectsAlreadyLandedUpload(t *testing.T) {
	tests := []struct {
		name string
		args []string
		// landedAfterLookups is how many buildUploads list reads return no
		// landed upload before upload-old becomes visible; -1 never shows it.
		landedAfterLookups int
		lookupStatus       int
		createStatus       int
		wantCreates        int
		wantPuts           int
		wantErr            []string
		wantAlready        bool
	}{
		{
			name:               "rerun with skip finds landed upload and sends nothing",
			args:               []string{"--if-exists", "skip"},
			landedAfterLookups: 0,
			wantAlready:        true,
		},
		{
			name:               "skip with nothing landed uploads normally",
			args:               []string{"--if-exists", "skip"},
			landedAfterLookups: -1,
			createStatus:       http.StatusCreated,
			wantCreates:        1,
			wantPuts:           1,
		},
		{
			name:         "skip uploads when the landed lookup fails",
			args:         []string{"--if-exists", "skip"},
			lookupStatus: http.StatusForbidden,
			createStatus: http.StatusCreated,
			wantCreates:  1,
			wantPuts:     1,
		},
		{
			name:               "duplicate rejection with skip reports the landed upload",
			args:               []string{"--if-exists", "skip"},
			landedAfterLookups: 1,
			createStatus:       http.StatusConflict,
			wantCreates:        1,
			wantAlready:        true,
		},
		{
			name:               "duplicate rejection without skip names the landed upload",
			landedAfterLookups: 0,
			createStatus:       http.StatusConflict,
			wantCreates:        1,
			wantErr:            []string{`version 1.0.0 build 42 for IOS is already uploaded as build upload "upload-old" (state COMPLETE, build "build-old")`, "--if-exists skip"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			originalTransport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = originalTransport })

			lookups, creates, puts := 0, 0, 0
			http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789":
					return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789","attributes":{"name":"Demo","bundleId":"com.example.demo"}}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789/buildUploads":
					query := req.URL.Query()
					if query.Get("filter[cfBundleVersion]") != "42" || query.Get("filter[platform]") != "IOS" || query.Get("filter[state]") != "PROCESSING,COMPLETE" {
						t.Errorf("unexpected landed lookup query: %s", req.URL.RawQuery)
					}
					lookups++
					if test.lookupStatus != 0 {
						return jsonResponse(test.lookupStatus, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`)
					}
					if test.landedAfterLookups < 0 || lookups <= test.landedAfterLookups {
						return jsonResponse(http.StatusOK, `{"data":[],"links":{}}`)
					}
					return jsonResponse(http.StatusOK, landedBuildUploadsListBody)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/buildUploads/upload-old":
					return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-old","attributes":{"state":{"state":"COMPLETE"}},"relationships":{"build":{"data":{"type":"builds","id":"build-old"}}}}}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploads":
					creates++
					if test.createStatus == http.StatusConflict {
						return jsonResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"The provided entity includes an attribute with a value that has already been used","detail":"The bundle version must be higher than the previously uploaded version."}]}`)
					}
					return jsonResponse(test.createStatus, `{"data":{"type":"buildUploads","id":"upload-new","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS"}}}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploadFiles":
					return jsonResponse(http.StatusCreated, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"fileName":"app.ipa","fileSize":4,"uti":"com.apple.itunes.ipa","assetType":"ASSET","uploadOperations":[{"method":"PUT","url":"https://upload.example.com/part-1","length":4,"offset":0}]}}}`)
				case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
					puts++
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
				case req.Method == http.MethodPatch && req.URL.Path == "/v1/buildUploadFiles/file-1":
					return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploaded":true}}}`)
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
					return jsonResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not found"}]}`)
				}
			})

			ipaPath := writeBuildUploadIPA(t, "com.example.demo")
			args := append([]string{
				"builds", "upload",
				"--app", "123456789",
				"--ipa", ipaPath,
				"--version", "1.0.0",
				"--build-number", "42",
				"--poll-interval", "1ms",
				"--output", "json",
			}, test.args...)

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)
			var runErr error
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse(args); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				runErr = root.Run(context.Background())
			})

			if creates != test.wantCreates || puts != test.wantPuts {
				t.Fatalf("expected %d creates and %d file uploads, got %d and %d", test.wantCreates, test.wantPuts, creates, puts)
			}
			if len(test.wantErr) > 0 {
				if runErr == nil {
					t.Fatalf("expected error, got stdout=%q", stdout)
				}
				for _, want := range test.wantErr {
					if !strings.Contains(runErr.Error(), want) {
						t.Fatalf("expected error to contain %q, got %v", want, runErr)
					}
				}
				return
			}
			if runErr != nil {
				t.Fatalf("builds upload error: %v (stderr=%q)", runErr, stderr)
			}
			var output asc.BuildUploadResult
			if err := json.Unmarshal([]byte(stdout), &output); err != nil {
				t.Fatalf("decode output: %v\nstdout=%s", err, stdout)
			}
			if output.AlreadyUploaded != test.wantAlready {
				t.Fatalf("expected alreadyUploaded=%t, got %#v", test.wantAlready, output)
			}
			if test.wantAlready {
				if output.UploadID != "upload-old" || output.BuildID != "build-old" || output.Uploaded == nil || !*output.Uploaded {
					t.Fatalf("expected receipt for the landed upload, got %#v", output)
				}
				if !strings.Contains(stderr, `already uploaded as build upload "upload-old"`) {
					t.Fatalf("expected skip notice on stderr, got %q", stderr)
				}
			} else if output.UploadID != "upload-new" {
				t.Fatalf("expected the new upload receipt, got %#v", output)
			}
			if test.lookupStatus != 0 && !strings.Contains(stderr, "could not check for an existing upload") {
				t.Fatalf("expected lookup failure warning on stderr, got %q", stderr)
			}
		})
	}
}
