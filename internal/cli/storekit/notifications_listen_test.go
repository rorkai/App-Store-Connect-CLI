package storekit

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	storekitapi "github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
)

func unsignedNotificationBody(payload string) string {
	token := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"ES256"}`)) + "." +
		base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".c2ln"
	return `{"signedPayload":"` + token + `"}`
}

func TestNotificationReceiver(t *testing.T) {
	body := unsignedNotificationBody(`{"notificationType":"REFUND","notificationUUID":"uuid-1","data":{"bundleId":"com.example.app"}}`)
	execOut := filepath.Join(t.TempDir(), "exec.json")
	tests := []struct {
		name        string
		verify      bool
		execCommand string
		wantStatus  int
		wantStdout  bool
		wantStderr  string
	}{
		{name: "unverified notification runs exec", execCommand: "cat > '" + execOut + "'", wantStatus: http.StatusOK, wantStdout: true},
		{name: "failing exec asks Apple to retry", execCommand: "echo boom 1>&2; exit 3", wantStatus: http.StatusInternalServerError, wantStdout: true, wantStderr: "boom"},
		{name: "unsigned notification is rejected", verify: true, wantStatus: http.StatusBadRequest, wantStderr: "x5c"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			receiver := &notificationReceiver{
				out: &stdout, errOut: &stderr, now: time.Now,
				execCommand: test.execCommand, execTimeout: time.Minute,
			}
			if test.verify {
				receiver.roots = storekitapi.AppleRootCertPool()
			}
			recorder := httptest.NewRecorder()
			receiver.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))

			if recorder.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d (stderr %q)", recorder.Code, test.wantStatus, stderr.String())
			}
			wantLine := `{"verified":false,"notificationType":"REFUND","notificationUUID":"uuid-1","bundleId":"com.example.app","payload":{"notificationType":"REFUND","notificationUUID":"uuid-1","data":{"bundleId":"com.example.app"}}}` + "\n"
			if got := stdout.String(); (got == wantLine) != test.wantStdout || (!test.wantStdout && got != "") {
				t.Fatalf("stdout = %q", got)
			}
			if !strings.Contains(stderr.String(), test.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), test.wantStderr)
			}
			if test.wantStatus == http.StatusOK && test.execCommand != "" {
				written, err := os.ReadFile(execOut)
				if err != nil || string(written)+"\n" != wantLine {
					t.Fatalf("exec stdin = %q, %v", written, err)
				}
			}
		})
	}
}
