package asc

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// An upload part sent on an HTTP/2 connection that stopped answering is sent
// again on a new connection long before the upload timeout runs out.
func TestExecuteUploadOperations_ResendsPartOnDeadConnection(t *testing.T) {
	t.Setenv("ASC_UPLOAD_TIMEOUT", "120s")
	filePath := filepath.Join(t.TempDir(), "app.ipa")
	if err := os.WriteFile(filePath, []byte("abcdef"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	synctest.Test(t, func(t *testing.T) {
		server := asctest.StartDeadPeerServer("")
		roundTripper, transport := newUploadTransport()
		transport.Proxy = nil
		transport.Protocols = asctest.UnencryptedHTTP2Only()
		transport.DialContext = server.Dial

		start := time.Now()
		err := ExecuteUploadOperations(context.Background(), filePath, []UploadOperation{
			{Method: http.MethodPut, URL: "http://upload.test/part-1", Length: 6, Offset: 0},
		}, WithUploadConcurrency(1), WithUploadHTTPClient(&http.Client{Transport: roundTripper}), withUploadRetryOptions(1))
		elapsed := time.Since(start)
		transport.CloseIdleConnections()
		server.Close()

		if err != nil || server.Requests() != 2 || elapsed >= time.Minute {
			t.Fatalf("ExecuteUploadOperations() err=%v requests=%d after %s, want the part sent again well before the 120s upload timeout", err, server.Requests(), elapsed)
		}
	})
}
