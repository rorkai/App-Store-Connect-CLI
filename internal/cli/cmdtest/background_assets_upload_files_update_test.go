package cmdtest

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestBackgroundAssetsUploadFilesUpdatePreservesValidRequests(t *testing.T) {
	for _, test := range []struct {
		name         string
		withChecksum bool
	}{
		{name: "uploaded only"},
		{name: "paired file and checksum", withChecksum: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			args := []string{
				"background-assets", "upload-files", "update",
				"--upload-file-id", "UPLOAD_ID",
				"--uploaded", "true",
				"--output", "json",
			}
			fileContents := []byte("background asset")
			checksum := md5.Sum(fileContents)
			expectedHash := hex.EncodeToString(checksum[:])
			if test.withChecksum {
				filePath := filepath.Join(t.TempDir(), "asset.zip")
				if err := os.WriteFile(filePath, fileContents, 0o600); err != nil {
					t.Fatalf("write fixture: %v", err)
				}
				args = append(args, "--file", filePath, "--checksum")
			}

			type expectedRequest struct {
				method string
				path   string
			}
			expectedRequests := []expectedRequest{}
			if test.withChecksum {
				expectedRequests = append(expectedRequests, expectedRequest{method: http.MethodGet, path: "/v1/backgroundAssetUploadFiles/UPLOAD_ID"})
			}
			expectedRequests = append(expectedRequests, expectedRequest{method: http.MethodPatch, path: "/v1/backgroundAssetUploadFiles/UPLOAD_ID"})

			requestCount := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if requestCount >= len(expectedRequests) {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
					http.Error(w, "unexpected request", http.StatusBadRequest)
					return
				}
				expected := expectedRequests[requestCount]
				requestCount++
				if req.Method != expected.method || req.URL.Path != expected.path {
					t.Errorf("request %d = %s %s, want %s %s", requestCount, req.Method, req.URL.Path, expected.method, expected.path)
					http.Error(w, "unexpected request", http.StatusBadRequest)
					return
				}
				if authorization := req.Header.Get("Authorization"); !strings.HasPrefix(authorization, "Bearer ") {
					t.Errorf("request %d Authorization = %q, want Bearer token", requestCount, authorization)
					http.Error(w, "missing authorization", http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "application/json")

				if req.Method == http.MethodGet {
					_, _ = fmt.Fprintf(w, `{"data":{"type":"backgroundAssetUploadFiles","id":"UPLOAD_ID","attributes":{"sourceFileChecksums":{"file":{"hash":%q,"algorithm":"MD5"}}}}}`, expectedHash)
					return
				}

				var payload asc.BackgroundAssetUploadFileUpdateRequest
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Errorf("decode request: %v", err)
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}
				assertBackgroundAssetUploadFileUpdatePayload(t, payload, test.withChecksum, expectedHash)
				_, _ = io.WriteString(w, `{"data":{"type":"backgroundAssetUploadFiles","id":"UPLOAD_ID","attributes":{"uploaded":true}}}`)
			}))
			t.Cleanup(server.Close)
			client := newReviewTestServerClient(t, server)
			stdout, stderr, err := runRootWithDeps(t, func() (*asc.Client, error) { return client, nil }, args...)
			if err != nil {
				t.Fatalf("run error: %v", err)
			}

			if stderr != "" {
				t.Fatalf("stderr = %q, want empty", stderr)
			}
			if requestCount != len(expectedRequests) {
				t.Fatalf("request count = %d, want %d", requestCount, len(expectedRequests))
			}
			assertBackgroundAssetUploadFileID(t, stdout, "UPLOAD_ID")
		})
	}
}

func assertBackgroundAssetUploadFileUpdatePayload(t *testing.T, payload asc.BackgroundAssetUploadFileUpdateRequest, wantChecksum bool, expectedHash string) {
	t.Helper()

	attrs := payload.Data.Attributes
	if attrs == nil || attrs.Uploaded == nil || !*attrs.Uploaded {
		t.Errorf("uploaded attribute = %#v, want true", attrs)
		return
	}
	if !wantChecksum {
		if attrs.SourceFileChecksums != nil {
			t.Errorf("source file checksums = %#v, want omitted", attrs.SourceFileChecksums)
		}
		return
	}
	if attrs.SourceFileChecksums == nil || attrs.SourceFileChecksums.File == nil {
		t.Errorf("source file checksums = %#v, want MD5 file checksum", attrs.SourceFileChecksums)
		return
	}
	if got := attrs.SourceFileChecksums.File; got.Hash != expectedHash || got.Algorithm != asc.ChecksumAlgorithmMD5 {
		t.Errorf("file checksum = %#v, want hash %q and MD5", got, expectedHash)
	}
}

func assertBackgroundAssetUploadFileID(t *testing.T, output, want string) {
	t.Helper()

	var response struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(output), &response); err != nil {
		t.Fatalf("decode output: %v\noutput: %s", err, output)
	}
	if response.Data.ID != want {
		t.Fatalf("output ID = %q, want %q", response.Data.ID, want)
	}
}

// Catches a failed upload that does not say which upload file it left behind,
// so an already transferred file cannot be committed.
func TestBackgroundAssetsUploadFilesCreateNamesUnfinishedUploadFile(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "asset $1.zip")
	if err := os.WriteFile(filePath, []byte("background"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	for _, test := range []struct {
		name     string
		transfer int
		want     string
		jsonWant string
	}{
		{"transfer refused", http.StatusForbidden, `upload file "UPLOAD_ID" failed`, "asc background-assets upload-files list --version-id VERSION_ID"},
		{"commit refused", http.StatusOK, "asc background-assets upload-files update --upload-file-id UPLOAD_ID --uploaded true --file '" + filePath + "' --checksum", "--upload-file-id UPLOAD_FILE_ID --uploaded true --file FILE_PATH --checksum"},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodPost && req.URL.Path == "/v1/backgroundAssetUploadFiles":
					return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"backgroundAssetUploadFiles","id":"UPLOAD_ID","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/file","length":10,"offset":0}]}}}`), nil
				case req.Method == http.MethodPut && req.URL.Host == "upload.example":
					return &http.Response{StatusCode: test.transfer, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
				case req.Method == http.MethodPatch && req.URL.Path == "/v1/backgroundAssetUploadFiles/UPLOAD_ID":
					return jsonHTTPResponse(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE","title":"Unprocessable","detail":"The upload file cannot be committed."}]}`), nil
				}
				t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				return nil, fmt.Errorf("unexpected request")
			})
			installDefaultTransport(t, transport)
			args := []string{"background-assets", "upload-files", "create", "--version-id", "VERSION_ID", "--file", filePath, "--asset-type", "ASSET"}
			_, stderr, exitCode := runWithDeps(t, stubClient(t, transport), args...)
			if exitCode == 0 || !strings.Contains(stderr, test.want) {
				t.Fatalf("exit code = %d, stderr = %q, want it to contain %q", exitCode, stderr, test.want)
			}
			_, stderr, _ = runWithDeps(t, stubClient(t, transport), append([]string{"--error-format", "json"}, args...)...)
			if !strings.Contains(stderr, test.jsonWant) {
				t.Fatalf("JSON stderr = %q, want it to contain %q", stderr, test.jsonWant)
			}
		})
	}
}
