package storekit

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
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

func TestNotificationReceiverRefusesBrowserRequests(t *testing.T) {
	body := unsignedNotificationBody(`{"notificationType":"REFUND","notificationUUID":"uuid-1","data":{"bundleId":"com.example.app","environment":"Sandbox"}}`)
	execOut := filepath.Join(t.TempDir(), "exec.json")
	tests := []struct {
		name       string
		host       string
		header     string
		value      string
		wantStatus int
	}{
		{name: "server delivery", host: "127.0.0.1:8787", wantStatus: http.StatusOK},
		{name: "cross-origin form post", host: "127.0.0.1:8787", header: "Origin", value: "https://attacker.example", wantStatus: http.StatusForbidden},
		{name: "cross-site fetch", host: "127.0.0.1:8787", header: "Sec-Fetch-Site", value: "cross-site", wantStatus: http.StatusForbidden},
		{name: "tunneled delivery", host: "receiver.example", wantStatus: http.StatusOK},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_ = os.Remove(execOut)
			var stdout, stderr bytes.Buffer
			receiver := &notificationReceiver{
				out: &stdout, errOut: &stderr, now: time.Now,
				execCommand: "cat > '" + execOut + "'", execTimeout: time.Minute,
			}
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			req.Host = test.host
			if test.header != "" {
				req.Header.Set(test.header, test.value)
			}
			recorder := httptest.NewRecorder()
			receiver.ServeHTTP(recorder, req)

			if recorder.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d (stderr %q)", recorder.Code, test.wantStatus, stderr.String())
			}
			_, statErr := os.Stat(execOut)
			if ran := statErr == nil; ran != (test.wantStatus == http.StatusOK) {
				t.Fatalf("exec ran = %v for status %d", ran, recorder.Code)
			}
			if test.wantStatus == http.StatusForbidden && !strings.Contains(stderr.String(), "storekit notifications listen: rejected request from a web browser") {
				t.Fatalf("stderr = %q, want a rejection line", stderr.String())
			}
		})
	}
}

func TestNotificationReceiverAcceptsNotificationsWithoutDataObject(t *testing.T) {
	externalPurchase := func(id string) string {
		return `{"notificationType":"EXTERNAL_PURCHASE_TOKEN","subtype":"UNREPORTED","notificationUUID":"uuid-1","externalPurchaseToken":{"externalPurchaseId":"` + id + `","tokenCreationDate":1698148900000,"appAppleId":1234567890,"bundleId":"com.example.app"}}`
	}
	tests := []struct {
		name        string
		payload     string
		environment storekitapi.Environment
		want        string
	}{
		{name: "sandbox external purchase token", payload: externalPurchase("SANDBOX_1a2b3c"), environment: storekitapi.Sandbox, want: `"environment":"Sandbox"`},
		{name: "production external purchase token", payload: externalPurchase("1a2b3c"), environment: storekitapi.Production, want: `"environment":"Production"`},
		{
			name:        "unclaimed seats",
			payload:     `{"notificationType":"UNCLAIM_SEATS","notificationUUID":"uuid-1","unclaimInfo":{"appAppleId":1234567890,"bundleId":"com.example.app","environment":"Production","originalTransactionId":"12345","unclaimSeatIds":["8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c"]},"version":"2.0","signedDate":1735718400000}`,
			environment: storekitapi.Production,
			want:        `"environment":"Production"`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := unsignedNotificationBody(test.payload)
			var stdout, stderr bytes.Buffer
			receiver := &notificationReceiver{out: &stdout, errOut: &stderr, now: time.Now, environment: test.environment, bundleID: "com.example.app"}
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

func TestNotificationReceiverDeduplicatesVerifiedReplayAndSanitizesLogs(t *testing.T) {
	t.Setenv("ASC_PRIVATE_KEY", "secret-key")
	t.Setenv("ASC_STOREKIT_PRIVATE_KEY", "storekit-secret")
	t.Setenv("CUSTOM_HOOK_TOKEN", "keep-custom")

	var stdout, stderr bytes.Buffer
	receiver := &notificationReceiver{
		out: &stdout, errOut: &stderr, now: time.Now,
		roots: storekitapi.AppleRootCertPool(),
		decodeNotification: func(signedPayload string, roots *x509.CertPool, now time.Time) (*asc.StoreKitNotification, error) {
			return &asc.StoreKitNotification{
				Verified:         true,
				NotificationType: "CONSUMPTION_REQUEST",
				NotificationUUID: "uuid-replay\x1b]52;c;ZmlsZQ==\x07\nforged",
				BundleID:         "com.example.app",
				Environment:      "Sandbox",
			}, nil
		},
		execTimeout: time.Minute,
	}

	envCapturePath := filepath.Join(t.TempDir(), "env.txt")
	body := `{"signedPayload":"ignored-by-stub"}`

	// First run: fail exec -> UUID must be forgotten so Apple retry still runs, and log must strip ANSI/newlines.
	receiver.execCommand = "printf '%s\\n' \"$ASC_PRIVATE_KEY|$ASC_STOREKIT_PRIVATE_KEY|$CUSTOM_HOOK_TOKEN\" > '" + envCapturePath + "'; echo '\x1b[31mbad' 1>&2; exit 2"
	rec1 := httptest.NewRecorder()
	receiver.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	if rec1.Code != http.StatusInternalServerError {
		t.Fatalf("first status = %d, want 500", rec1.Code)
	}
	envData, err := os.ReadFile(envCapturePath)
	if err != nil {
		t.Fatalf("read exec env: %v", err)
	}
	if string(envData) != "||keep-custom\n" {
		t.Fatalf("exec leaked ASC secrets or dropped custom var: %q", string(envData))
	}
	if strings.ContainsAny(stderr.String(), "\x1b\x07") || strings.Contains(stderr.String(), "\nforged") {
		t.Fatalf("stderr contained unsanitized control sequences or forged newline: %q", stderr.String())
	}

	// Second run: succeeds -> records UUID, stdout emits second line.
	stdout.Reset()
	stderr.Reset()
	countFile := filepath.Join(t.TempDir(), "count")
	receiver.execCommand = "printf x >> '" + countFile + "'"
	rec2 := httptest.NewRecorder()
	receiver.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("second status = %d, want 200 (stderr %q)", rec2.Code, stderr.String())
	}

	// Third run (replay): acknowledged 200 without re-running exec or re-printing stdout.
	stdout.Reset()
	rec3 := httptest.NewRecorder()
	receiver.ServeHTTP(rec3, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	if rec3.Code != http.StatusOK {
		t.Fatalf("replay status = %d, want 200", rec3.Code)
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected duplicate replay not to print stdout, got %q", stdout.String())
	}
	countBytes, err := os.ReadFile(countFile)
	if err != nil || string(countBytes) != "x" {
		t.Fatalf("expected exec to run once on replay, got %q (%v)", string(countBytes), err)
	}
}

// brokenWriter keeps half of a write that fails, like a disk that fills up.
type brokenWriter struct {
	bytes.Buffer
	err error
}

func (w *brokenWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		n, _ := w.Buffer.Write(p[:len(p)/2])
		return n, w.err
	}
	return w.Buffer.Write(p)
}

// blockedWriter reports that a write started and fails it once released.
type blockedWriter struct{ started, release chan struct{} }

func (w blockedWriter) Write([]byte) (int, error) {
	close(w.started)
	<-w.release
	return 0, errors.New("no space left on device")
}

func TestNotificationReceiverDoesNotAcknowledgeWhileFirstDeliveryRuns(t *testing.T) {
	stdout := blockedWriter{started: make(chan struct{}), release: make(chan struct{})}
	receiver := &notificationReceiver{
		out: stdout, errOut: &bytes.Buffer{}, now: time.Now,
		roots: storekitapi.AppleRootCertPool(),
		decodeNotification: func(string, *x509.CertPool, time.Time) (*asc.StoreKitNotification, error) {
			return &asc.StoreKitNotification{Verified: true, NotificationType: "REFUND", NotificationUUID: "uuid-1"}, nil
		},
	}
	deliver := func() int {
		recorder := httptest.NewRecorder()
		receiver.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"signedPayload":"ignored-by-stub"}`)))
		return recorder.Code
	}
	first := make(chan int, 1)
	go func() { first <- deliver() }()
	<-stdout.started
	second := deliver()
	close(stdout.release)
	if status := <-first; status != http.StatusInternalServerError || second != http.StatusServiceUnavailable {
		t.Fatalf("first status = %d, second = %d; want 500, and 503 so that Apple sends it again", status, second)
	}
}

func TestNotificationReceiverAsksForRetryWhenStdoutFails(t *testing.T) {
	stdout := &brokenWriter{err: errors.New("no space left on device")}
	execOut := filepath.Join(t.TempDir(), "exec.json")
	var stderr bytes.Buffer
	receiver := &notificationReceiver{
		out: stdout, errOut: &stderr, now: time.Now,
		roots: storekitapi.AppleRootCertPool(),
		decodeNotification: func(string, *x509.CertPool, time.Time) (*asc.StoreKitNotification, error) {
			return &asc.StoreKitNotification{Verified: true, NotificationType: "REFUND", NotificationUUID: "uuid-1"}, nil
		},
		execCommand: "cat > '" + execOut + "'", execTimeout: time.Minute,
	}
	deliver := func() int {
		recorder := httptest.NewRecorder()
		receiver.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"signedPayload":"ignored-by-stub"}`)))
		return recorder.Code
	}

	if status := deliver(); status != http.StatusInternalServerError || !strings.Contains(stderr.String(), "no space left on device") {
		t.Fatalf("status = %d, stderr = %q, want 500 and the write error", status, stderr.String())
	}
	if _, err := os.Stat(execOut); !os.IsNotExist(err) {
		t.Fatalf("exec ran for a notification that Apple will send again: %v", err)
	}
	stdout.err = nil
	if status := deliver(); status != http.StatusOK {
		t.Fatalf("redelivery status = %d, want 200", status)
	}
	if _, err := os.Stat(execOut); err != nil {
		t.Fatalf("redelivery was dropped as a duplicate: %v", err)
	}
	if lines := strings.Split(strings.TrimSpace(stdout.String()), "\n"); len(lines) != 2 || !json.Valid([]byte(lines[1])) {
		t.Fatalf("stdout = %q, want the resent notification on a line of its own", stdout.String())
	}
}

func TestPrintServerPageQuotesPaginationToken(t *testing.T) {
	var stdout, stderr bytes.Buffer
	d := &shared.Deps{IO: &shared.IO{Out: &stdout, ErrOut: &stderr}}
	outFormat := "json"
	pretty := false
	flags := serverReadFlags{output: shared.OutputFlags{Output: &outFormat, Pretty: &pretty}}

	// Safe token with shell metacharacters gets shell-quoted; unsafe control token is omitted.
	if err := printServerPage(d, []byte(`{"hasMore":true,"revision":"abc;id"}`), flags, transactionInfoTable, false, storekitapi.SignedTransactionPages, "--revision"); err != nil {
		t.Fatalf("printServerPage(metachar) error: %v", err)
	}
	if !strings.Contains(stderr.String(), "--revision 'abc;id'") {
		t.Fatalf("expected quoted token in stderr, got %q", stderr.String())
	}

	stderr.Reset()
	if err := printServerPage(d, []byte(`{"hasMore":true,"revision":"bad\u001b[2Jtoken"}`), flags, transactionInfoTable, false, storekitapi.SignedTransactionPages, "--revision"); err != nil {
		t.Fatalf("printServerPage(control) error: %v", err)
	}
	if strings.Contains(stderr.String(), "\x1b") || strings.Contains(stderr.String(), "--revision") {
		t.Fatalf("expected unsafe control token to be omitted from stderr, got %q", stderr.String())
	}
}

func TestNotificationHistoryTableUsesNewestAttempt(t *testing.T) {
	_, rows, err := notificationHistoryTable([]byte(`{"notificationHistory":[
		{"sendAttempts":[{"attemptDate":2000,"sendAttemptResult":"SUCCESS"},{"attemptDate":1000,"sendAttemptResult":"TIMED_OUT"}]},
		{"sendAttempts":[{"attemptDate":1000,"sendAttemptResult":"TIMED_OUT"},{"attemptDate":2000,"sendAttemptResult":"SUCCESS"}]}
	]}`))
	if err != nil {
		t.Fatalf("notificationHistoryTable() error = %v", err)
	}
	for i, row := range rows {
		if got := row[len(row)-1]; got != "SUCCESS" {
			t.Errorf("row %d last attempt = %q, want SUCCESS", i, got)
		}
	}
}
