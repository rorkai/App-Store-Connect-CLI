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
	body := unsignedNotificationBody(`{"notificationType":"REFUND","notificationUUID":"uuid-1","data":{"bundleId":"com.example.app","environment":"Sandbox"}}`)
	execOut := filepath.Join(t.TempDir(), "exec.json")
	tests := []struct {
		name        string
		verify      bool
		execCommand string
		bundleID    string
		environment storekitapi.Environment
		wantStatus  int
		wantStdout  bool
		wantStderr  string
	}{
		{name: "unverified notification runs exec", execCommand: "cat > '" + execOut + "'", wantStatus: http.StatusOK, wantStdout: true},
		{name: "failing exec asks Apple to retry", execCommand: "echo boom 1>&2; exit 3", wantStatus: http.StatusInternalServerError, wantStdout: true, wantStderr: "boom"},
		{name: "unsigned notification is rejected", verify: true, wantStatus: http.StatusBadRequest, wantStderr: "x5c"},
		{name: "matching app and environment runs exec", bundleID: "com.example.app", environment: storekitapi.Sandbox, execCommand: "cat > '" + execOut + "'", wantStatus: http.StatusOK, wantStdout: true},
		{name: "other app is rejected without exec", bundleID: "com.other.app", execCommand: "cat > '" + execOut + "'", wantStatus: http.StatusBadRequest, wantStderr: `bundleId "com.example.app" is not "com.other.app"`},
		{name: "other environment is rejected without exec", environment: storekitapi.Production, execCommand: "cat > '" + execOut + "'", wantStatus: http.StatusBadRequest, wantStderr: `environment "Sandbox" is not "production"`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_ = os.Remove(execOut)
			var stdout, stderr bytes.Buffer
			receiver := &notificationReceiver{
				out: &stdout, errOut: &stderr, now: time.Now,
				execCommand: test.execCommand, execTimeout: time.Minute,
				bundleID: test.bundleID, environment: test.environment,
			}
			if test.verify {
				receiver.roots = storekitapi.AppleRootCertPool()
			}
			recorder := httptest.NewRecorder()
			receiver.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))

			if recorder.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d (stderr %q)", recorder.Code, test.wantStatus, stderr.String())
			}
			wantLine := `{"verified":false,"notificationType":"REFUND","notificationUUID":"uuid-1","environment":"Sandbox","bundleId":"com.example.app","payload":{"notificationType":"REFUND","notificationUUID":"uuid-1","data":{"bundleId":"com.example.app","environment":"Sandbox"}}}` + "\n"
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
			} else if _, err := os.Stat(execOut); !os.IsNotExist(err) {
				t.Fatalf("exec ran for a rejected notification: %v", err)
			}
		})
	}
}

func TestNotificationReceiverFiltersExternalPurchaseTokenEnvironment(t *testing.T) {
	tests := []struct {
		externalPurchaseID string
		environment        storekitapi.Environment
		want               string
	}{
		{externalPurchaseID: "SANDBOX_1a2b3c", environment: storekitapi.Sandbox, want: `"environment":"Sandbox"`},
		{externalPurchaseID: "1a2b3c", environment: storekitapi.Production, want: `"environment":"Production"`},
	}
	for _, test := range tests {
		t.Run(string(test.environment), func(t *testing.T) {
			body := unsignedNotificationBody(`{"notificationType":"EXTERNAL_PURCHASE_TOKEN","subtype":"UNREPORTED","notificationUUID":"uuid-1","externalPurchaseToken":{"externalPurchaseId":"` + test.externalPurchaseID + `","tokenCreationDate":1698148900000,"appAppleId":1234567890,"bundleId":"com.example.app"}}`)
			var stdout, stderr bytes.Buffer
			receiver := &notificationReceiver{out: &stdout, errOut: &stderr, now: time.Now, environment: test.environment}
			recorder := httptest.NewRecorder()
			receiver.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))

			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d (stderr %q)", recorder.Code, http.StatusOK, stderr.String())
			}
			if !strings.Contains(stdout.String(), test.want) {
				t.Fatalf("stdout = %q, want %s", stdout.String(), test.want)
			}
		})
	}
}
