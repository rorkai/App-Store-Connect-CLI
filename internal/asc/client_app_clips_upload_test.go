package asc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
)

func newUploadTestClient(t *testing.T, handler func(*http.Request) (*http.Response, error)) *Client {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return handler(req)
	})

	return &Client{
		httpClient: &http.Client{Transport: transport},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: key,
	}
}

func assertAppClipImageCommit(t *testing.T, req *http.Request, content []byte) {
	t.Helper()

	var payload struct {
		Data struct {
			Attributes struct {
				SourceFileChecksum string `json:"sourceFileChecksum"`
				Uploaded           bool   `json:"uploaded"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		t.Fatalf("decode commit body: %v", err)
	}
	sum := md5.Sum(content)
	if got, want := payload.Data.Attributes.SourceFileChecksum, hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("sourceFileChecksum = %q, want %q", got, want)
	}
	if !payload.Data.Attributes.Uploaded {
		t.Fatal("uploaded = false, want true")
	}
}

func TestUploadAppClipHeaderImage(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "header.png")
	if err := os.WriteFile(filePath, []byte("header-image"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	var transfers atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		transfers.Add(1)
		if r.Method != http.MethodPut {
			t.Fatalf("expected PUT upload, got %s", r.Method)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	fileInfo, err := os.Stat(filePath)
	if err != nil {
		t.Fatalf("stat file: %v", err)
	}
	sum := md5.Sum([]byte("header-image"))

	for _, commitStatus := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(commitStatus), func(t *testing.T) {
			transfers.Store(0)
			commits := 0
			client := newUploadTestClient(t, func(req *http.Request) (*http.Response, error) {
				switch req.Method + " " + req.URL.Path {
				case "POST /v1/appClipHeaderImages":
					body := fmt.Sprintf(`{"data":{"type":"appClipHeaderImages","id":"img-1","attributes":{"uploadOperations":[{"method":"PUT","url":"%s","length":%d,"offset":0}]}}}`, server.URL, fileInfo.Size())
					return jsonResponse(http.StatusCreated, body), nil
				case "PATCH /v1/appClipHeaderImages/img-1":
					commits++
					assertAppClipImageCommit(t, req, []byte("header-image"))
					if commitStatus != http.StatusOK {
						return jsonResponse(commitStatus, `{"errors":[{"status":"503","code":"UNAVAILABLE","title":"Service unavailable"}]}`), nil
					}
					body := `{"data":{"type":"appClipHeaderImages","id":"img-1","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`
					return jsonResponse(http.StatusOK, body), nil
				case "GET /v1/appClipHeaderImages/img-1":
					body := fmt.Sprintf(`{"data":{"type":"appClipHeaderImages","id":"img-1","attributes":{"sourceFileChecksum":%q,"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`, hex.EncodeToString(sum[:]))
					return jsonResponse(http.StatusOK, body), nil
				default:
					return jsonResponse(http.StatusNotFound, `{"errors":[{"title":"not found"}]}`), nil
				}
			})

			result, err := client.UploadAppClipHeaderImage(context.Background(), "loc-1", filePath)
			if err != nil {
				t.Fatalf("UploadAppClipHeaderImage() error: %v", err)
			}
			if got := transfers.Load(); got != 1 || commits != 1 {
				t.Fatalf("transfers = %d, commits = %d, want one transfer and one commit", got, commits)
			}
			wantState := "COMPLETE"
			if commitStatus != http.StatusOK {
				wantState = "UPLOAD_COMPLETE"
			}
			if result.ID != "img-1" || result.LocalizationID != "loc-1" || result.AssetDeliveryState != wantState {
				t.Fatalf("result = %+v, want img-1 in loc-1 with state %s", result, wantState)
			}
		})
	}
}

func TestUploadAppClipAdvancedExperienceImage(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "advanced.png")
	if err := os.WriteFile(filePath, []byte("advanced-image"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	uploadCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uploadCalled = true
		if r.Method != http.MethodPut {
			t.Fatalf("expected PUT upload, got %s", r.Method)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	fileInfo, err := os.Stat(filePath)
	if err != nil {
		t.Fatalf("stat file: %v", err)
	}

	client := newUploadTestClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v1/appClipAdvancedExperienceImages":
			body := fmt.Sprintf(`{"data":{"type":"appClipAdvancedExperienceImages","id":"img-2","attributes":{"uploadOperations":[{"method":"PUT","url":"%s","length":%d,"offset":0}]}}}`, server.URL, fileInfo.Size())
			return jsonResponse(http.StatusCreated, body), nil
		case "/v1/appClipAdvancedExperienceImages/img-2":
			assertAppClipImageCommit(t, req, []byte("advanced-image"))
			body := `{"data":{"type":"appClipAdvancedExperienceImages","id":"img-2","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`
			return jsonResponse(http.StatusOK, body), nil
		default:
			return jsonResponse(http.StatusNotFound, `{"errors":[{"title":"not found"}]}`), nil
		}
	})

	result, err := client.UploadAppClipAdvancedExperienceImage(context.Background(), filePath)
	if err != nil {
		t.Fatalf("UploadAppClipAdvancedExperienceImage() error: %v", err)
	}
	if !uploadCalled {
		t.Fatalf("expected upload operation to be called")
	}
	if result.ID != "img-2" {
		t.Fatalf("expected result id img-2, got %s", result.ID)
	}
	if result.AssetDeliveryState != "COMPLETE" {
		t.Fatalf("expected state COMPLETE, got %s", result.AssetDeliveryState)
	}
}

// Catches a failed transfer leaving an empty header image on the localization.
func TestUploadAppClipHeaderImageFailedTransferDeletesReservation(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "header.png")
	if err := os.WriteFile(filePath, []byte("header-image"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	deleted := false
	client := newUploadTestClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "POST /v1/appClipHeaderImages":
			return jsonResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appClipHeaderImages","id":"img-1","attributes":{"uploadOperations":[{"method":"PUT","url":%q,"length":12,"offset":0}]}}}`, server.URL)), nil
		case "DELETE /v1/appClipHeaderImages/img-1":
			deleted = true
			return jsonResponse(http.StatusNoContent, ""), nil
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
	})
	if _, err := client.UploadAppClipHeaderImage(context.Background(), "loc-1", filePath); err == nil || !deleted {
		t.Fatalf("err = %v, deleted = %v, want the upload failure and the reservation deleted", err, deleted)
	}
}

// Catches a header image that App Store Connect may have accepted being deleted
// after the reply to its commit was lost or cut off.
func TestUploadAppClipHeaderImageFailedCommitDeletesOnlyRefusedImage(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "header.png")
	if err := os.WriteFile(filePath, []byte("header-image"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	reply := func(status int, body io.Reader) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(body)}, nil
	}
	for _, tc := range []struct {
		name    string
		commit  func() (*http.Response, error)
		refused bool
	}{
		{name: "reply lost", commit: func() (*http.Response, error) {
			return nil, errors.New("stream error: stream ID 3; PROTOCOL_ERROR; received from peer")
		}},
		{name: "conflict cut off", commit: func() (*http.Response, error) {
			return reply(http.StatusConflict, io.MultiReader(strings.NewReader(`{"errors":[{"status":"409","code":"STATE_`), iotest.ErrReader(io.ErrUnexpectedEOF)))
		}},
		{name: "refused", refused: true, commit: func() (*http.Response, error) {
			return reply(http.StatusUnprocessableEntity, strings.NewReader(`{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE","title":"Unprocessable"}]}`))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deleted := false
			client := newUploadTestClient(t, func(req *http.Request) (*http.Response, error) {
				switch req.Method + " " + req.URL.Path {
				case "POST /v1/appClipHeaderImages":
					return jsonResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appClipHeaderImages","id":"img-1","attributes":{"uploadOperations":[{"method":"PUT","url":%q,"length":12,"offset":0}]}}}`, server.URL)), nil
				case "PATCH /v1/appClipHeaderImages/img-1":
					return tc.commit()
				case "DELETE /v1/appClipHeaderImages/img-1":
					deleted = true
					return jsonResponse(http.StatusNoContent, ""), nil
				}
				return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
			})
			_, err := client.UploadAppClipHeaderImage(context.Background(), "loc-1", filePath)
			if err == nil || deleted != tc.refused || strings.Contains(err.Error(), "may still have been accepted") == tc.refused {
				t.Fatalf("err = %v, deleted = %t, want the image deleted only when the commit was refused", err, deleted)
			}
		})
	}
}
