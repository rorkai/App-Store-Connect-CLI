package cmdtest

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestEncryptionDocumentsUploadReportsFailedDelivery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "export.pdf")
	writeFile(t, path, "data")
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "POST /v1/appEncryptionDeclarationDocuments":
			return jsonResponse(http.StatusCreated, `{"data":{"type":"appEncryptionDeclarationDocuments","id":"doc-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example.com/doc-1","length":4,"offset":0}]}}}`)
		case "PUT /doc-1":
			return jsonResponse(http.StatusOK, "")
		case "PATCH /v1/appEncryptionDeclarationDocuments/doc-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"appEncryptionDeclarationDocuments","id":"doc-1","attributes":{"assetDeliveryState":{"state":"FAILED","errors":[{"code":"BAD_FILE","description":"The file is damaged."}]}}}}`)
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
	})
	asctest.SwapDefaultTransport(t, transport)

	stdout, stderr, code := runWithDeps(t, stubClient(t, transport), "encryption", "documents", "upload", "--declaration", "decl-1", "--file", path, "--output", "json")
	if code == cmd.ExitSuccess || stdout != "" || !strings.Contains(stderr, `document "doc-1" with state FAILED: BAD_FILE (The file is damaged.)`) {
		t.Fatalf("code=%d stdout=%q stderr=%q, want the failed delivery with its document ID", code, stdout, stderr)
	}
}

func TestEncryptionDocumentsUploadOpensFileBeforeCreatingDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private.pdf")
	writeFile(t, path, "data")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if file, err := os.Open(path); err == nil {
		_ = file.Close()
		t.Skip("file permissions do not stop this user")
	}
	reg := asctest.NewRegistry(t)
	_, stderr, code := runWithDeps(t, stubClient(t, reg), "encryption", "documents", "upload", "--declaration", "decl-1", "--file", path)
	if code == cmd.ExitSuccess || !strings.Contains(stderr, "permission denied") || len(reg.Requests()) != 0 {
		t.Fatalf("code=%d stderr=%q requests=%d, want a refusal before any request", code, stderr, len(reg.Requests()))
	}
}
