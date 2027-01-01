package webhooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestWebhooksServeReceivesAndWritesEvent(t *testing.T) {
	eventsDir := filepath.Join(t.TempDir(), "events")
	port := freeLocalPort(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	cmd, stdout, stderr := newServeTestCommand(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err := cmd.Parse([]string{
		"--host", "127.0.0.1",
		"--port", fmt.Sprintf("%d", port),
		"--dir", eventsDir,
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	go func() {
		errCh <- cmd.Run(ctx)
	}()

	statusCode := postJSONWithRetry(t, fmt.Sprintf("http://127.0.0.1:%d", port), `{
		"id":"evt-123",
		"eventType":"BUILD_UPLOAD_STATE_UPDATED",
		"data":{"type":"webhookEvents"}
	}`)
	if statusCode != http.StatusAccepted {
		t.Fatalf("expected status %d, got %d", http.StatusAccepted, statusCode)
	}

	payload := waitForJSONPayloadFile(t, eventsDir)
	if payload["id"] != "evt-123" {
		t.Fatalf("expected id evt-123, got %v", payload["id"])
	}
	if payload["eventType"] != "BUILD_UPLOAD_STATE_UPDATED" {
		t.Fatalf("expected eventType BUILD_UPLOAD_STATE_UPDATED, got %v", payload["eventType"])
	}
	shutdownServeCommand(t, cancel, errCh)

	dirJSON, err := json.Marshal(eventsDir)
	if err != nil {
		t.Fatalf("marshal dir: %v", err)
	}
	wantStdout := fmt.Sprintf(`{"url":"http://127.0.0.1:%d","host":"127.0.0.1","port":%d,"dir":%s,"execEnabled":false,"maxBodyBytes":1048576}`+"\n", port, port, dirJSON)
	if got, want := stdout.String(), wantStdout; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	compact := `{"id":"evt-123","eventType":"BUILD_UPLOAD_STATE_UPDATED","data":{"type":"webhookEvents"}}`
	wantStderr := webhooksServeUnverifiedWarning + fmt.Sprintf("webhooks serve: received event type=BUILD_UPLOAD_STATE_UPDATED id=evt-123 bytes=%d\n", len(compact)) +
		"webhooks serve: wrote event payload to " + filepath.Join(eventsDir, "20260102T030405.000000000Z-000001-build_upload_state_updated.json") + "\n"
	if got := stderr.String(); got != wantStderr {
		t.Fatalf("stderr = %q, want %q", got, wantStderr)
	}
}

func TestWebhooksServeExecReceivesPayload(t *testing.T) {
	tempDir := t.TempDir()
	outPath := filepath.Join(tempDir, "payload.json")
	port := freeLocalPort(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	cmd, stdout, stderr := newServeTestCommand(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err := cmd.Parse([]string{
		"--host", "127.0.0.1",
		"--port", fmt.Sprintf("%d", port),
		"--exec", fmt.Sprintf("cat > %q", outPath),
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	go func() {
		errCh <- cmd.Run(ctx)
	}()

	payload := `{"id":"evt-exec-1","eventType":"TEST_EVENT"}`
	statusCode := postJSONWithRetry(t, fmt.Sprintf("http://127.0.0.1:%d", port), payload)
	if statusCode != http.StatusAccepted {
		t.Fatalf("expected status %d, got %d", http.StatusAccepted, statusCode)
	}

	waitForFileContains(t, outPath, `"id":"evt-exec-1"`)
	shutdownServeCommand(t, cancel, errCh)

	if got, want := stdout.String(), fmt.Sprintf("Listening for webhook events on http://127.0.0.1:%d\n", port); got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	if got, want := stderr.String(), webhooksServeUnverifiedWarning+fmt.Sprintf("webhooks serve: received event type=TEST_EVENT id=evt-exec-1 bytes=%d\n", len(payload)); got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}

const webhooksServeUnverifiedWarning = "Warning: deliveries are unverified; pass --secret-env to check x-apple-signature\n"

func TestWebhooksServeSecretRejectsUnsignedAndIgnoresDuplicates(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "payloads.log")
	port := freeLocalPort(t)
	secret := "test-webhook-secret"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
	cmd := newWebhooksServeCommand(&shared.Deps{
		IO:    &shared.IO{Out: stdout, ErrOut: stderr},
		Now:   time.Now,
		Getwd: os.Getwd,
		LookupEnv: func(name string) (string, bool) {
			if name == "WEBHOOK_SECRET" {
				return secret, true
			}
			return "", false
		},
	})
	if err := cmd.Parse([]string{
		"--port", fmt.Sprintf("%d", port),
		"--secret-env", "WEBHOOK_SECRET",
		"--exec", fmt.Sprintf("cat >> %q", outPath),
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	go func() {
		errCh <- cmd.Run(ctx)
	}()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	unsigned := `{"data":{"type":"buildUploadStateUpdated","id":"evt-unsigned"}}`
	if got := postWebhookWithRetry(t, baseURL, unsigned, ""); got != http.StatusUnauthorized {
		t.Fatalf("unsigned status = %d, want %d", got, http.StatusUnauthorized)
	}

	signed := `{ "data": { "type": "buildUploadStateUpdated", "id": "evt-signed" } }`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signed))
	signature := "hmacsha256=" + hex.EncodeToString(mac.Sum(nil))
	if got := postWebhookWithRetry(t, baseURL, signed, signature); got != http.StatusAccepted {
		t.Fatalf("signed status = %d, want %d", got, http.StatusAccepted)
	}
	waitForFileContains(t, outPath, `"id":"evt-signed"`)
	if got := postWebhookWithRetry(t, baseURL, signed, signature); got != http.StatusOK {
		t.Fatalf("duplicate status = %d, want %d", got, http.StatusOK)
	}
	shutdownServeCommand(t, cancel, errCh)

	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read exec output: %v", err)
	}
	if got, want := string(data), `{"data":{"type":"buildUploadStateUpdated","id":"evt-signed"}}`; got != want {
		t.Fatalf("exec received %q, want only the signed payload once %q", got, want)
	}
	if strings.Contains(stderr.String(), secret) || strings.Contains(stderr.String(), "unverified") {
		t.Fatalf("stderr = %q, want no secret and no unverified warning", stderr.String())
	}
}

func TestWebhooksServeSecretProcessesRedeliveryOfFailedEvent(t *testing.T) {
	secret := []byte("test-webhook-secret")
	failWrite := true
	writes := 0
	serveRuntime := &webhookServeRuntime{
		stderr:       io.Discard,
		now:          time.Now,
		dir:          t.TempDir(),
		maxBodyBytes: webhooksServeDefaultMaxBodyBytes,
		eventQueue:   make(chan webhookServeEvent, 1),
		secret:       secret,
		writeFile: func(string, io.Reader) (int64, error) {
			writes++
			if failWrite {
				return 0, errors.New("disk full")
			}
			return 0, nil
		},
	}
	handler := serveRuntime.newHandler()
	body := `{"data":{"type":"buildUploadStateUpdated","id":"evt-retry"}}`
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(body))
	deliver := func() int {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set(webhooksServeSignatureHeader, webhooksServeSignaturePrefix+hex.EncodeToString(mac.Sum(nil)))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code == http.StatusAccepted {
			serveRuntime.processEvent(<-serveRuntime.eventQueue)
		}
		return rec.Code
	}

	if got := deliver(); got != http.StatusAccepted {
		t.Fatalf("first delivery status = %d, want %d", got, http.StatusAccepted)
	}
	failWrite = false
	if got := deliver(); got != http.StatusAccepted {
		t.Fatalf("redelivery after failed processing status = %d, want %d", got, http.StatusAccepted)
	}
	if got := deliver(); got != http.StatusOK {
		t.Fatalf("redelivery after successful processing status = %d, want %d", got, http.StatusOK)
	}
	if writes != 2 {
		t.Fatalf("writes = %d, want 2", writes)
	}
}

func TestWebhooksServeSecretEnvRequiresValue(t *testing.T) {
	tests := []struct {
		name      string
		secretEnv string
		want      string
	}{
		{name: "unset variable", secretEnv: "MISSING_SECRET", want: "Error: --secret-env MISSING_SECRET: environment variable is not set or empty\n"},
		{name: "blank name", secretEnv: " ", want: "Error: --secret-env requires an environment variable name\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd, stdout, stderr := newServeTestCommand(time.Time{})
			if err := cmd.Parse([]string{"--port", "0", "--secret-env", test.secretEnv}); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if err := cmd.Run(ctx); !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected ErrHelp, got %v", err)
			}
			if got := stdout.String(); got != "" {
				t.Fatalf("stdout = %q, want empty", got)
			}
			if !strings.HasPrefix(stderr.String(), test.want) {
				t.Fatalf("stderr = %q, want prefix %q", stderr.String(), test.want)
			}
		})
	}
}

func TestValidWebhookSignature(t *testing.T) {
	// Apple's documented example: secret "This is my secret", body "Hello, World!".
	secret := []byte("This is my secret")
	body := []byte("Hello, World!")
	const digest = "7f062172b01cb00b53ca068614674a3d982a34062a0f5d37687d5e3377e54657"
	tests := []struct {
		name   string
		body   []byte
		header string
		want   bool
	}{
		{name: "apple example", body: body, header: "hmacsha256=" + digest, want: true},
		{name: "tampered body", body: []byte("Hello, World?"), header: "hmacsha256=" + digest},
		{name: "missing header", body: body, header: ""},
		{name: "missing prefix", body: body, header: digest},
		{name: "not hex", body: body, header: "hmacsha256=zz"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := validWebhookSignature(secret, test.body, test.header); got != test.want {
				t.Fatalf("validWebhookSignature() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestWebhooksServeRejectsNonLoopbackWithoutAllowRemote(t *testing.T) {
	cmd, stdout, stderr := newServeTestCommand(time.Time{})
	if err := cmd.Parse([]string{
		"--host", "0.0.0.0",
		"--port", "0",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := cmd.Run(ctx)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp for non-loopback bind without --allow-remote, got %v", err)
	}
	if got := stdout.String(); got != "" {
		t.Fatalf("stdout = %q, want empty", got)
	}
	got := stderr.String()
	if want := "Error: binding to non-loopback host \"0.0.0.0\" requires --allow-remote\n"; !strings.HasPrefix(got, want) {
		t.Fatalf("stderr = %q, want it to start with %q", got, want)
	}
	if !strings.Contains(got, "\nUSAGE\n") {
		t.Fatalf("stderr = %q, want the usage page", got)
	}
}

func TestWebhooksServeAllowsNonLoopbackWithAllowRemote(t *testing.T) {
	port := freeLocalPort(t)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	cmd, _, _ := newServeTestCommand(time.Time{})
	if err := cmd.Parse([]string{
		"--host", "0.0.0.0",
		"--port", fmt.Sprintf("%d", port),
		"--allow-remote",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	go func() {
		errCh <- cmd.Run(ctx)
	}()
	defer shutdownServeCommand(t, cancel, errCh)

	statusCode := postJSONWithRetry(t, fmt.Sprintf("http://127.0.0.1:%d", port), `{"id":"evt-remote-1","eventType":"REMOTE_EVENT"}`)
	if statusCode != http.StatusAccepted {
		t.Fatalf("expected status %d, got %d", http.StatusAccepted, statusCode)
	}
}

func TestWebhookServeRuntimeStopsWorkersImmediatelyAfterStart(t *testing.T) {
	previousProcs := runtime.GOMAXPROCS(1)
	t.Cleanup(func() { runtime.GOMAXPROCS(previousProcs) })

	serveRuntime := &webhookServeRuntime{
		eventQueue:  make(chan webhookServeEvent),
		workerCount: webhooksServeDefaultWorkerCount,
	}
	serveRuntime.startWorkers(context.Background())
	serveRuntime.stopWorkers()
}

// Events already answered 202 must still run --exec when shutdown drains the
// queue; Apple will not redeliver them.
func TestWebhookServeRuntimeShutdownDrainRunsQueuedExec(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "payload.json")
	var stderr bytes.Buffer
	serveRuntime := &webhookServeRuntime{
		eventQueue:  make(chan webhookServeEvent, 1),
		workerCount: 1,
		execCommand: fmt.Sprintf("cat > '%s'", outPath),
		execTimeout: webhooksServeDefaultExecTimeout,
		stderr:      &stderr,
	}
	serveRuntime.eventQueue <- webhookServeEvent{Payload: []byte(`{"id":"evt-drain"}`), EventID: "evt-drain"}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	serveRuntime.startWorkers(ctx)
	serveRuntime.stopWorkers()

	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("queued exec did not run after shutdown: %v (stderr: %s)", err, stderr.String())
	}
	if string(got) != `{"id":"evt-drain"}` {
		t.Fatalf("exec stdin = %q, want event payload", got)
	}
}

func TestReadWebhookServeJSONPayloadAllowsMaxInt64Limit(t *testing.T) {
	payload, err := readWebhookServeBody(
		io.NopCloser(strings.NewReader(`{"id":"evt-max-int","eventType":"TEST_EVENT"}`)),
		math.MaxInt64,
	)
	if err != nil {
		t.Fatalf("expected payload to be accepted with max int64 limit, got error: %v", err)
	}
	if got, want := string(payload), `{"id":"evt-max-int","eventType":"TEST_EVENT"}`; got != want {
		t.Fatalf("expected payload %q, got %q", want, got)
	}
}

func TestReadWebhookServeJSONPayloadAllowsExactLimit(t *testing.T) {
	const rawPayload = `{"id":"evt-exact"}`
	payload, err := readWebhookServeBody(io.NopCloser(strings.NewReader(rawPayload)), int64(len(rawPayload)))
	if err != nil {
		t.Fatalf("expected exact-limit payload to be accepted, got %v", err)
	}
	if string(payload) != rawPayload {
		t.Fatalf("expected payload %q, got %q", rawPayload, string(payload))
	}
}

func TestReadWebhookServeJSONPayloadRejectsOneByteOverLimit(t *testing.T) {
	const rawPayload = `{"id":"evt-over"}`
	_, err := readWebhookServeBody(io.NopCloser(strings.NewReader(rawPayload)), int64(len(rawPayload)-1))
	if !errors.Is(err, errWebhookPayloadTooLarge) {
		t.Fatalf("expected payload-too-large error, got %v", err)
	}
}

func TestWebhooksServeHandlerRejectsNonPOST(t *testing.T) {
	runtime := &webhookServeRuntime{maxBodyBytes: webhooksServeDefaultMaxBodyBytes}
	handler := runtime.newHandler()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected status %d, got %d", http.StatusMethodNotAllowed, rec.Code)
	}

	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("expected JSON response body: %v", err)
	}
	if payload["error"] != "method not allowed" {
		t.Fatalf("expected method-not-allowed response, got %v", payload)
	}
}

func TestWebhooksServeHandlerRejectsInvalidJSON(t *testing.T) {
	runtime := &webhookServeRuntime{maxBodyBytes: webhooksServeDefaultMaxBodyBytes}
	handler := runtime.newHandler()

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{invalid"))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
	}

	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("expected JSON response body: %v", err)
	}
	if payload["error"] != "invalid JSON payload" {
		t.Fatalf("expected invalid-json response, got %v", payload)
	}
}

func TestWebhooksServeHandlerRejectsLargePayload(t *testing.T) {
	runtime := &webhookServeRuntime{maxBodyBytes: 8}
	handler := runtime.newHandler()

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"id":"evt-oversized"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected status %d, got %d", http.StatusRequestEntityTooLarge, rec.Code)
	}

	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("expected JSON response body: %v", err)
	}
	if payload["error"] != "payload too large" {
		t.Fatalf("expected payload-too-large response, got %v", payload)
	}
}

func TestPrepareWebhookServeDirectoryRejectsFilePath(t *testing.T) {
	tempDir := t.TempDir()
	filePath := filepath.Join(tempDir, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	_, err := prepareWebhookServeDirectory(shared.DefaultDeps(), filePath)
	if err == nil {
		t.Fatal("expected error for non-directory path")
	}
	if !strings.Contains(err.Error(), "--dir must point to a directory") {
		t.Fatalf("expected directory validation error, got %v", err)
	}
}

func TestPrepareWebhookServeDirectoryRejectsSymlinkPath(t *testing.T) {
	tempDir := t.TempDir()
	targetDir := filepath.Join(tempDir, "target")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}

	symlinkPath := filepath.Join(tempDir, "events-link")
	if err := os.Symlink(targetDir, symlinkPath); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not supported") {
			t.Skipf("symlink not supported: %v", err)
		}
		t.Fatalf("create symlink: %v", err)
	}

	_, err := prepareWebhookServeDirectory(shared.DefaultDeps(), symlinkPath)
	if err == nil {
		t.Fatal("expected symlink path error")
	}
	if !strings.Contains(err.Error(), "refusing to use symlink directory") {
		t.Fatalf("expected symlink rejection error, got %v", err)
	}
}

func TestExtractWebhookServeEventMetadataHeaderPrecedence(t *testing.T) {
	header := make(http.Header)
	header.Set("X-Apple-Event-Type", "HEADER_EVENT")
	header.Set("X-Request-ID", "header-1")

	eventType, eventID := extractWebhookServeEventMetadata(header, []byte(`{
		"id":"payload-1",
		"eventType":"PAYLOAD_EVENT"
	}`))
	if eventType != "HEADER_EVENT" {
		t.Fatalf("expected header event type, got %q", eventType)
	}
	if eventID != "header-1" {
		t.Fatalf("expected header event id, got %q", eventID)
	}
}

func TestExtractWebhookServeEventMetadataPayloadFallback(t *testing.T) {
	eventType, eventID := extractWebhookServeEventMetadata(http.Header{}, []byte(`{
		"data": {"id":"nested-1","type":"NESTED_EVENT"}
	}`))
	if eventType != "NESTED_EVENT" {
		t.Fatalf("expected payload fallback event type, got %q", eventType)
	}
	if eventID != "nested-1" {
		t.Fatalf("expected payload fallback event id, got %q", eventID)
	}
}

func TestSanitizeWebhookServeFilenameSegment(t *testing.T) {
	got := sanitizeWebhookServeFilenameSegment("  BUILD.UPLOAD/STATE*UPDATED  ")
	if got != "build_upload_state_updated" {
		t.Fatalf("unexpected sanitized filename segment: %q", got)
	}

	longValue := sanitizeWebhookServeFilenameSegment(strings.Repeat("x", 120))
	if len(longValue) > 48 {
		t.Fatalf("expected max filename segment length 48, got %d", len(longValue))
	}
}

func TestRunWebhookExecCommandReturnsStderrOnFailure(t *testing.T) {
	err := runWebhookExecCommand(context.Background(), `echo "boom" 1>&2; exit 2`, []byte(`{"id":"evt-1"}`))
	if err == nil {
		t.Fatal("expected exec failure")
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected stderr content in error, got %v", err)
	}
}

func TestRunWebhookExecCommandAcceptsBackgroundProcessHoldingOutput(t *testing.T) {
	previous := webhooksServeExecWaitDelay
	webhooksServeExecWaitDelay = 10 * time.Millisecond
	t.Cleanup(func() { webhooksServeExecWaitDelay = previous })

	if err := runWebhookExecCommand(context.Background(), `cat >/dev/null; sleep 2 &`, []byte(`{"id":"evt-1"}`)); err != nil {
		t.Fatalf("a command that exited 0 failed, so a redelivery would run it again: %v", err)
	}
}

func TestRunWebhookExecCommandStripsSecretEnvAndBoundsStderr(t *testing.T) {
	t.Setenv("WEBHOOK_SECRET", "top-secret-hmac")
	t.Setenv("ASC_PRIVATE_KEY", "top-secret-key")
	t.Setenv("HOOK_CUSTOM", "keep-me")

	outPath := filepath.Join(t.TempDir(), "env.txt")
	cmd := fmt.Sprintf("printf '%%s|%%s|%%s' \"$WEBHOOK_SECRET\" \"$ASC_PRIVATE_KEY\" \"$HOOK_CUSTOM\" > %q", outPath)
	if err := runWebhookExecCommand(context.Background(), cmd, []byte(`{"id":"evt-1"}`), "WEBHOOK_SECRET"); err != nil {
		t.Fatalf("runWebhookExecCommand: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read env file: %v", err)
	}
	if string(got) != "||keep-me" {
		t.Fatalf("exec env = %q, want ||keep-me", string(got))
	}
}

func TestWebhooksServeSanitizesLoggedMetadataAndPrefersSignedBody(t *testing.T) {
	secret := []byte("signed-secret")
	var stderr lockedBuffer
	serveRuntime := &webhookServeRuntime{
		stderr:        &stderr,
		now:           time.Now,
		maxBodyBytes:  webhooksServeDefaultMaxBodyBytes,
		eventQueue:    make(chan webhookServeEvent, 2),
		secret:        secret,
		secretEnvName: "WEBHOOK_SECRET",
	}
	handler := serveRuntime.newHandler()
	body := `{"eventType":"signed\u001b]52;c;abc\u0007Type","id":"signed\nforgedId"}`
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(body))

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set(webhooksServeSignatureHeader, webhooksServeSignaturePrefix+hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("X-Apple-Event-Type", "unsigned-header-type")
	req.Header.Set("X-Request-ID", "unsigned-header-id")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	logged := stderr.String()
	if strings.ContainsAny(logged, "\x1b\x07") || strings.Contains(logged, "forgedId") && strings.Contains(logged, "\nforged") {
		t.Fatalf("stderr contained unsanitized escapes/newlines: %q", logged)
	}
	if strings.Contains(logged, "unsigned-header") {
		t.Fatalf("signed mode logged unsigned header metadata: %q", logged)
	}
	if !strings.Contains(logged, "signed]52;c;abcType") || !strings.Contains(logged, "signed forgedId") {
		t.Fatalf("expected sanitized signed metadata in log, got %q", logged)
	}
}

// lockedBuffer is a bytes.Buffer that the serve goroutines can write to while
// the test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newServeTestCommand(now time.Time) (*ffcli.Command, *lockedBuffer, *lockedBuffer) {
	stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
	cmd := newWebhooksServeCommand(&shared.Deps{
		IO:    &shared.IO{Out: stdout, ErrOut: stderr},
		Now:   func() time.Time { return now },
		Getwd: os.Getwd,
	})
	return cmd, stdout, stderr
}

func freeLocalPort(t *testing.T) int {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for free port: %v", err)
	}
	defer listener.Close()

	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("expected TCP addr, got %T", listener.Addr())
	}
	return tcpAddr.Port
}

func postJSONWithRetry(t *testing.T, baseURL string, payload string) int {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	for time.Now().Before(deadline) {
		resp, err := client.Post(baseURL, "application/json", strings.NewReader(payload))
		if err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}

	t.Fatalf("timed out posting webhook payload to %s", baseURL)
	return 0
}

func postWebhookWithRetry(t *testing.T, baseURL, payload, signature string) int {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	for time.Now().Before(deadline) {
		req, err := http.NewRequest(http.MethodPost, baseURL, strings.NewReader(payload))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		if signature != "" {
			req.Header.Set("x-apple-signature", signature)
		}
		resp, err := client.Do(req)
		if err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}

	t.Fatalf("timed out posting webhook payload to %s", baseURL)
	return 0
}

func waitForJSONPayloadFile(t *testing.T, dir string) map[string]any {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		entries, err := os.ReadDir(dir)
		if err == nil {
			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}
				if strings.HasSuffix(entry.Name(), ".json") {
					data, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
					if readErr != nil {
						continue
					}

					var payload map[string]any
					if err := json.Unmarshal(data, &payload); err == nil {
						return payload
					}
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}

	t.Fatalf("timed out waiting for a valid JSON payload file in %q", dir)
	return nil
}

func waitForFileContains(t *testing.T, path, substring string) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), substring) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("timed out waiting for file %q to contain %q: %v", path, substring, err)
	}
	t.Fatalf("timed out waiting for file %q to contain %q, got %q", path, substring, string(data))
}

func shutdownServeCommand(t *testing.T, cancel context.CancelFunc, errCh <-chan error) {
	t.Helper()

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("serve command returned error on shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for serve command shutdown")
	}
}

func TestWebhooksServeHandlerRefusesBrowserRequests(t *testing.T) {
	tests := []struct {
		name       string
		host       string
		header     string
		value      string
		wantStatus int
	}{
		{name: "server delivery", host: "127.0.0.1:8787", wantStatus: http.StatusAccepted},
		{name: "localhost delivery", host: "localhost:8787", wantStatus: http.StatusAccepted},
		{name: "cross-origin form post", host: "127.0.0.1:8787", header: "Origin", value: "https://attacker.example", wantStatus: http.StatusForbidden},
		{name: "cross-site fetch", host: "127.0.0.1:8787", header: "Sec-Fetch-Site", value: "cross-site", wantStatus: http.StatusForbidden},
		{name: "tunneled delivery", host: "receiver.example", wantStatus: http.StatusAccepted},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stderr bytes.Buffer
			serveRuntime := &webhookServeRuntime{
				stderr:       &stderr,
				now:          time.Now,
				maxBodyBytes: webhooksServeDefaultMaxBodyBytes,
				eventQueue:   make(chan webhookServeEvent, 1),
			}
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"id":"evt-1"}`))
			req.Host = test.host
			if test.header != "" {
				req.Header.Set(test.header, test.value)
			}
			rec := httptest.NewRecorder()
			serveRuntime.newHandler().ServeHTTP(rec, req)

			if rec.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, test.wantStatus, rec.Body.String())
			}
			if queued := len(serveRuntime.eventQueue) == 1; queued != (test.wantStatus == http.StatusAccepted) {
				t.Fatalf("event queued = %v for status %d", queued, rec.Code)
			}
			if test.wantStatus == http.StatusForbidden && !strings.Contains(stderr.String(), "webhooks serve: rejected request from a web browser") {
				t.Fatalf("stderr = %q, want a rejection line", stderr.String())
			}
		})
	}
}

// failingWriter also cancels the command, so one that ignores the failed write
// ends without an error instead of running on.
type failingWriter struct{ cancel context.CancelFunc }

func (w failingWriter) Write([]byte) (int, error) {
	w.cancel()
	return 0, errors.New("broken stdout")
}

func TestWebhooksServeClosesServerOnOutputError(t *testing.T) {
	for _, format := range []string{"json", "text"} {
		t.Run(format, func(t *testing.T) { testWebhooksServeClosesServerOnOutputError(t, format) })
	}
}

func testWebhooksServeClosesServerOnOutputError(t *testing.T, format string) {
	t.Helper()
	port := freeLocalPort(t)
	var stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &shared.Deps{
		IO:        &shared.IO{Out: failingWriter{cancel: cancel}, ErrOut: &stderr},
		Now:       time.Now,
		LookupEnv: os.LookupEnv,
		Getwd:     os.Getwd,
	}
	cmd := newWebhooksServeCommand(d)
	if err := cmd.Parse([]string{
		"--host", "127.0.0.1",
		"--port", fmt.Sprintf("%d", port),
		"--output", format,
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	err := cmd.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "broken stdout") {
		t.Fatalf("Run() error = %v, want broken stdout", err)
	}

	rebound, listenErr := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if listenErr != nil {
		t.Fatalf("expected server on port %d to be closed after early output error: %v", port, listenErr)
	}
	_ = rebound.Close()

	stackBuf := make([]byte, 1<<20)
	stack := string(stackBuf[:runtime.Stack(stackBuf, true)])
	if strings.Contains(stack, "(*webhookServeRuntime).startWorkers.func1") {
		t.Fatalf("expected webhook worker goroutines to stop after early output error")
	}
}

func TestRunWebhookExecCommandStopsChildProcessesOnTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the process tree is stopped with taskkill on Windows")
	}
	dir := t.TempDir()
	started, late := filepath.Join(dir, "started"), filepath.Join(dir, "late")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	go func() {
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for ctx.Err() == nil {
			if _, err := os.Stat(started); err == nil {
				cancel()
			}
			<-ticker.C
		}
	}()

	command := fmt.Sprintf(`sh -c 'echo > "$1"; sleep 3; echo > "$2"' handler %q %q; true`, started, late)
	if err := runWebhookExecCommand(ctx, command, []byte(`{"id":"evt-1"}`)); err == nil {
		t.Fatal("expected the stopped command to fail")
	}
	if _, err := os.Stat(started); err != nil {
		t.Fatalf("the child process never started: %v", err)
	}
	if _, err := os.Stat(late); !os.IsNotExist(err) {
		t.Fatalf("the handler went on after its delivery was reported as failed: %v", err)
	}
}
