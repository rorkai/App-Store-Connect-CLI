package devices

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"howett.net/plist"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestDeviceURLCallbackRegistersAndSkipsDuplicates(t *testing.T) {
	var posts int
	client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/devices"):
			return deviceURLJSON(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/devices":
			posts++
			return deviceURLJSON(http.StatusCreated, `{"data":{"type":"devices","id":"dev-1","attributes":{"name":"iPhone","udid":"ABCDEF0123456789","platform":"IOS"}}}`)
		default:
			t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
			return nil
		}
	})
	server := &deviceURLServer{
		token:    "token-1",
		platform: "IOS",
		confirm:  true,
		client:   client,
		timeout:  shared.ContextWithTimeout,
		seen:     map[string]struct{}{},
	}
	body := []byte(`{"UDID":"ABCDEF0123456789","PRODUCT":"iPhone"}`)
	firstToken := mustDeviceCallbackToken(t, server)
	first := httptest.NewRecorder()
	server.callback(first, httptest.NewRequest(http.MethodPost, "/callback?token="+firstToken, strings.NewReader(string(body))))
	if first.Code != http.StatusOK {
		t.Fatalf("first status %d body %s", first.Code, first.Body.String())
	}
	second := httptest.NewRecorder()
	server.callback(second, httptest.NewRequest(http.MethodPost, "/callback?token="+mustDeviceCallbackToken(t, server), strings.NewReader(string(body))))
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), `"skipped"`) {
		t.Fatalf("second status %d body %s", second.Code, second.Body.String())
	}
	if posts != 1 || len(server.devices) != 1 || server.devices[0].Status != "registered" {
		t.Fatalf("devices = %#v", server.devices)
	}
	for _, token := range []string{firstToken, "token-1", "other", ""} {
		unknown := httptest.NewRecorder()
		server.callback(unknown, httptest.NewRequest(http.MethodPost, "/callback?token="+token, strings.NewReader(string(body))))
		if unknown.Code != http.StatusForbidden {
			t.Fatalf("token %q status = %d", token, unknown.Code)
		}
	}
}

func TestDeviceURLCollectOnlyRoundTripsRegisterBatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.tsv")
	records := []deviceBatchRecord{{UDID: "ABCDEF0123456789", Name: "iPhone abcdef01", Platform: "IOS"}}
	if err := writeDeviceRegistrationBatch(path, records); err != nil {
		t.Fatal(err)
	}
	parsed, err := readDeviceBatchTSV(newTestDeps(), path, "IOS")
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 1 || parsed[0].UDID != records[0].UDID || parsed[0].Name != records[0].Name {
		t.Fatalf("parsed = %#v", parsed)
	}
}

func TestDeviceURLListenStaysOnLoopback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.tsv")
	result, err := serveDeviceRegistration(context.Background(), newTestDeps(), deviceURLServeOptions{
		Listen:     "127.0.0.1:0",
		TTL:        20 * time.Millisecond,
		Platform:   "IOS",
		OutputFile: path,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.URL, "127.0.0.1:") {
		t.Fatalf("url = %s", result.URL)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := validateDeviceRegisterListen(newTestDeps(), "0.0.0.0:8080", false); err == nil {
		t.Fatal("expected public bind without explicit listen to be rejected")
	}
	if err := validateDeviceRegisterListen(newTestDeps(), "0.0.0.0:8080", true); err != nil {
		t.Fatalf("explicit public bind rejected: %v", err)
	}
}

func newDeviceURLTestClient(t *testing.T, fn func(*http.Request) *http.Response) *asc.Client {
	t.Helper()
	transport := roundTripperFunc(fn)
	client, err := asc.NewClientWithHTTPClient("KEY", "ISSUER", writeDeviceURLKey(t), &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func mustDeviceCallbackToken(t *testing.T, server *deviceURLServer) string {
	t.Helper()
	token, err := server.issueCallbackToken()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

type roundTripperFunc func(*http.Request) *http.Response

func (fn roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	resp := fn(req)
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	return resp, nil
}

func deviceURLJSON(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func writeDeviceURLKey(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key.p8")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDeviceURLSignedCallback(t *testing.T) {
	body, err := os.ReadFile("testdata/device-callback.p7")
	if err != nil {
		t.Fatal(err)
	}
	var posts int
	client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
		if req.Method == http.MethodGet {
			return deviceURLJSON(http.StatusOK, `{"data":[]}`)
		}
		posts++
		payload, _ := io.ReadAll(req.Body)
		if !bytes.Contains(payload, []byte("00008110-001234567890001E")) {
			t.Errorf("missing signed UDID: %s", payload)
		}
		return deviceURLJSON(http.StatusCreated, `{"data":{"type":"devices","id":"dev-signed"}}`)
	})
	server := &deviceURLServer{token: "token", platform: "IOS", confirm: true, client: client, timeout: shared.ContextWithTimeout, seen: map[string]struct{}{}}
	req := httptest.NewRequest(http.MethodPost, "/callback?token="+mustDeviceCallbackToken(t, server), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/pkcs7-signature")
	response := httptest.NewRecorder()
	server.callback(response, req)
	if response.Code != http.StatusOK || posts != 1 {
		t.Fatalf("signed callback status=%d posts=%d body=%s", response.Code, posts, response.Body.String())
	}
}

func TestDeviceURLCallbackRetriesAfterAPIFailure(t *testing.T) {
	for _, failureMethod := range []string{http.MethodGet, http.MethodPost} {
		t.Run(failureMethod, func(t *testing.T) {
			failed := false
			posts := 0
			client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
				if req.Method == failureMethod && !failed {
					failed = true
					return deviceURLJSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"temporary credential failure"}]}`)
				}
				if req.Method == http.MethodGet {
					return deviceURLJSON(http.StatusOK, `{"data":[]}`)
				}
				posts++
				return deviceURLJSON(http.StatusCreated, `{"data":{"type":"devices","id":"dev-retry"}}`)
			})
			server := &deviceURLServer{token: "token", platform: "IOS", confirm: true, client: client, timeout: shared.ContextWithTimeout, seen: map[string]struct{}{}}
			token := mustDeviceCallbackToken(t, server)
			for attempt, step := range []struct {
				token      string
				udid       string
				wantStatus int
			}{
				{token, "ABCDEF0123456789", http.StatusBadGateway},
				// A failed token stays bound to its device and cannot switch UDIDs.
				{token, "FEDCBA9876543210", http.StatusForbidden},
				{token, "ABCDEF0123456789", http.StatusOK},
				{mustDeviceCallbackToken(t, server), "ABCDEF0123456789", http.StatusOK},
			} {
				response := httptest.NewRecorder()
				server.callback(response, httptest.NewRequest(http.MethodPost, "/callback?token="+step.token, strings.NewReader(`{"UDID":"`+step.udid+`","PRODUCT":"iPhone"}`)))
				if response.Code != step.wantStatus {
					t.Fatalf("attempt %d status=%d body=%s", attempt, response.Code, response.Body.String())
				}
			}
			if posts != 1 || len(server.devices) != 1 || server.devices[0].Status != "registered" {
				t.Fatalf("retry did not register: posts=%d devices=%#v", posts, server.devices)
			}
		})
	}
}

func TestDeviceURLCallbackRequestTimeout(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "20ms")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")
	for _, stalledMethod := range []string{http.MethodGet, http.MethodPost} {
		t.Run(stalledMethod, func(t *testing.T) {
			client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
				if req.Method != stalledMethod {
					return deviceURLJSON(http.StatusOK, `{"data":[]}`)
				}
				deadline, ok := req.Context().Deadline()
				if !ok || time.Until(deadline) > time.Second {
					t.Error("callback API request has no shared bounded timeout")
					return deviceURLJSON(http.StatusForbidden, `{"errors":[]}`)
				}
				<-req.Context().Done()
				return deviceURLJSON(http.StatusForbidden, `{"errors":[]}`)
			})
			server := &deviceURLServer{token: "token", platform: "IOS", confirm: true, client: client, timeout: shared.ContextWithTimeout, seen: map[string]struct{}{}}
			response := httptest.NewRecorder()
			server.callback(response, httptest.NewRequest(http.MethodPost, "/callback?token="+mustDeviceCallbackToken(t, server), strings.NewReader(`{"UDID":"ABCDEF0123456789"}`)))
			if response.Code != http.StatusBadGateway {
				t.Fatalf("status=%d", response.Code)
			}
		})
	}
}

func TestDeviceURLShutdownCancelsInFlightCallback(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "10s")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")
	entered := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
		close(entered)
		select {
		case <-req.Context().Done():
			close(canceled)
		case <-release:
		}
		return deviceURLJSON(http.StatusForbidden, `{"errors":[]}`)
	})
	pageURL, cancel, done := startDeviceURLTestSession(t, client)
	callbackURL := deviceURLProfileCallback(t, pageURL)
	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		resp, err := http.Post(callbackURL, "application/json", strings.NewReader(`{"UDID":"ABC123"}`))
		if err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("callback did not reach API")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not shut down")
	}
	select {
	case <-canceled:
	default:
		t.Error("shutdown left callback API request running")
	}
}

func TestDeviceURLCallbackRejectsTSVInjection(t *testing.T) {
	for _, body := range []string{`{"UDID":"ABC\nOTHER"}`, `{"UDID":"ABC","PRODUCT":"Phone\tOTHER"}`} {
		server := &deviceURLServer{token: "token", platform: "IOS", seen: map[string]struct{}{}}
		response := httptest.NewRecorder()
		server.callback(response, httptest.NewRequest(http.MethodPost, "/callback?token="+mustDeviceCallbackToken(t, server), strings.NewReader(body)))
		if response.Code != http.StatusBadRequest || len(server.devices) != 0 {
			t.Errorf("accepted TSV injection: status=%d devices=%v", response.Code, server.devices)
		}
	}
}

func TestDeviceURLSignedCallbackRejectsTampering(t *testing.T) {
	body, err := os.ReadFile("testdata/device-callback.p7")
	if err != nil {
		t.Fatal(err)
	}
	body = bytes.Replace(body, []byte("001234567890001E"), []byte("001234567890001F"), 1)
	if _, _, err := parseDeviceRegistrationCallback(body); err == nil {
		t.Fatal("accepted tampered signed callback")
	}
}

func TestDeviceURLCallbackRejectsOversizedBody(t *testing.T) {
	body := `{"UDID":"ABC123"}` + strings.Repeat(" ", 1<<20)
	server := &deviceURLServer{token: "token", platform: "IOS", seen: map[string]struct{}{}}
	response := httptest.NewRecorder()
	server.callback(response, httptest.NewRequest(http.MethodPost, "/callback?token="+mustDeviceCallbackToken(t, server), strings.NewReader(body)))
	if response.Code != http.StatusRequestEntityTooLarge || len(server.devices) != 0 {
		t.Fatalf("accepted oversized callback: status=%d", response.Code)
	}
}

// startDeviceURLTestSession exercises the real listener, callback, and shutdown path.
func startDeviceURLTestSession(t *testing.T, client *asc.Client) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	d, urls := newDeviceURLTestDeps(t, io.Discard)
	return startDeviceURLTestRunner(t, urls, func(ctx context.Context) error {
		_, err := serveDeviceRegistration(ctx, d, deviceURLServeOptions{Listen: "127.0.0.1:0", TTL: time.Minute, Platform: "IOS", Confirm: true, Client: client})
		return err
	})
}

// newDeviceURLTestDeps returns deps that write stdout to out and stderr to a
// pipe, and the page URLs a session prints to that stderr.
func newDeviceURLTestDeps(t *testing.T, out io.Writer) (*shared.Deps, <-chan string) {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { write.Close(); read.Close() })
	urls := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(read)
		for scanner.Scan() {
			if strings.HasPrefix(scanner.Text(), "http://") {
				urls <- scanner.Text()
			}
		}
	}()
	return &shared.Deps{IO: &shared.IO{Out: out, ErrOut: write}, Timeout: shared.ContextWithTimeout}, urls
}

func startDeviceURLTestRunner(t *testing.T, urls <-chan string, run func(context.Context) error) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx)
	}()
	select {
	case pageURL := <-urls:
		return pageURL, cancel, done
	case <-time.After(5 * time.Second):
		t.Fatal("server did not start")
		return "", cancel, done
	}
}

func TestDeviceURLSessionReportsUnrecoveredAPIFailure(t *testing.T) {
	for _, retry := range []bool{false, true} {
		t.Run(fmt.Sprint(retry), func(t *testing.T) {
			posts := 0
			client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
				if req.Method == http.MethodGet {
					return deviceURLJSON(http.StatusOK, `{"data":[]}`)
				}
				posts++
				if posts == 2 {
					return deviceURLJSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"registration failed"}]}`)
				}
				return deviceURLJSON(http.StatusCreated, `{"data":{"type":"devices","id":"created"}}`)
			})
			pageURL, cancel, done := startDeviceURLTestSession(t, client)
			ids := []string{"ABC123", "DEF456"}
			if retry {
				ids = append(ids, "DEF456")
			}
			for _, id := range ids {
				resp, err := http.Post(deviceURLProfileCallback(t, pageURL), "application/json", strings.NewReader(`{"UDID":"`+id+`"}`))
				if err != nil {
					t.Fatal(err)
				}
				_, copyErr := io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if copyErr != nil {
					t.Fatal(copyErr)
				}
			}
			cancel()
			select {
			case err := <-done:
				if !retry && err == nil {
					t.Fatal("session hid failed registration after earlier success")
				}
				if retry && err != nil {
					t.Fatalf("successful retry did not clear failure: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("server did not stop")
			}
		})
	}
}

func TestDevicesRegisterWarnsAboutDisabledDevice(t *testing.T) {
	client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
		if req.Method != http.MethodGet {
			t.Errorf("unexpected %s %s", req.Method, req.URL.Path)
		}
		return deviceURLJSON(http.StatusOK, `{"data":[{"type":"devices","id":"device-1","attributes":{"name":"Old iPhone","udid":"ABC123","platform":"IOS","status":"DISABLED"}}]}`)
	})
	const want = `asc devices update --id "device-1" --status ENABLED`

	for _, command := range []string{"register", "register-batch"} {
		t.Run(command, func(t *testing.T) {
			d := newTestDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			cmd := newDevicesRegisterCommand(d)
			args := []string{"--name", "iPhone", "--udid", "ABC123", "--platform", "IOS", "--output", "json"}
			if command == "register-batch" {
				cmd = newDevicesRegisterBatchCommand(d)
				args = []string{"--file", writeDeviceBatchTestFile(t, "ABC123\tiPhone\tIOS\n"), "--confirm", "--output", "json"}
			}
			if err := cmd.FlagSet.Parse(args); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Exec(context.Background(), nil); err != nil {
				t.Fatal(err)
			}
			if stderr := d.IO.ErrOut.(*bytes.Buffer).String(); !strings.Contains(stderr, want) {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
		})
	}

	t.Run("register --via-url", func(t *testing.T) {
		read, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { write.Close(); read.Close() })
		lines := scanDeviceURLLines(read)
		d := &shared.Deps{IO: &shared.IO{Out: io.Discard, ErrOut: write}, Timeout: shared.ContextWithTimeout}
		urls := make(chan string, 1)
		go func() {
			for line := range lines {
				if strings.HasPrefix(line, "http://") {
					urls <- line
					return
				}
			}
		}()
		pageURL, cancel, done := startDeviceURLTestRunner(t, urls, func(ctx context.Context) error {
			_, err := serveDeviceRegistration(ctx, d, deviceURLServeOptions{Listen: "127.0.0.1:0", TTL: time.Minute, Platform: "IOS", Confirm: true, Client: client})
			return err
		})
		if status, body := postDeviceURLCallback(t, deviceURLProfileCallback(t, pageURL), "ABC123"); status != http.StatusOK {
			t.Fatalf("callback status=%d body=%s", status, body)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		write.Close()
		var stderr strings.Builder
		for line := range lines {
			stderr.WriteString(line + "\n")
		}
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("stderr = %q, want %q", stderr.String(), want)
		}
	})
}

func TestDeviceURLCommandHonorsName(t *testing.T) {
	d, urls := newDeviceURLTestDeps(t, io.Discard)
	cmd := newDevicesRegisterCommand(d)
	path := filepath.Join(t.TempDir(), "devices.tsv")
	if err := cmd.FlagSet.Parse([]string{"--via-url", "--name", `QA "Phone"`, "--output-file", path}); err != nil {
		t.Fatal(err)
	}
	pageURL, cancel, done := startDeviceURLTestRunner(t, urls, func(ctx context.Context) error { return cmd.Exec(ctx, nil) })
	resp, err := http.Post(deviceURLProfileCallback(t, pageURL), "application/json", strings.NewReader(`{"UDID":"ABC123","PRODUCT":"iPhone"}`))
	if err != nil {
		t.Fatal(err)
	}
	var record struct {
		Name string `json:"name"`
	}
	err = json.NewDecoder(resp.Body).Decode(&record)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if record.Name != `QA "Phone"` {
		t.Fatalf("--name ignored: %q", record.Name)
	}
	rows, err := readDeviceBatchTSV(newTestDeps(), path, "IOS")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Name != record.Name {
		t.Fatalf("collected name did not round trip: %#v", rows)
	}
}

// deviceURLProfileCallback downloads a profile from the running session and
// returns the callback URL embedded in it, as an iOS device would use it.
func deviceURLProfileCallback(t *testing.T, pageURL string) string {
	t.Helper()
	resp, err := http.Get(strings.Replace(pageURL, "/enroll?", "/profile?", 1))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("profile status=%d body=%s", resp.StatusCode, body)
	}
	var profile struct {
		PayloadContent struct {
			URL string `plist:"URL"`
		} `plist:"PayloadContent"`
	}
	if _, err := plist.Unmarshal(body, &profile); err != nil {
		t.Fatal(err)
	}
	if profile.PayloadContent.URL == "" {
		t.Fatalf("profile has no callback URL: %s", body)
	}
	return profile.PayloadContent.URL
}

func postDeviceURLCallback(t *testing.T, callbackURL, udid string) (int, string) {
	t.Helper()
	resp, err := http.Post(callbackURL, "application/json", strings.NewReader(`{"UDID":"`+udid+`","PRODUCT":"iPhone"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func TestDeviceURLCallbackTokensAreSingleUsePerProfile(t *testing.T) {
	posts := 0
	client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
		if req.Method == http.MethodGet {
			return deviceURLJSON(http.StatusOK, `{"data":[]}`)
		}
		posts++
		return deviceURLJSON(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"devices","id":"dev-%d"}}`, posts))
	})
	pageURL, cancel, done := startDeviceURLTestSession(t, client)
	sessionToken, err := url.Parse(pageURL)
	if err != nil {
		t.Fatal(err)
	}

	// The shared enrollment token no longer authorizes callbacks directly.
	if status, body := postDeviceURLCallback(t, strings.Replace(pageURL, "/enroll?", "/callback?", 1), "AAAA0000"); status != http.StatusForbidden {
		t.Fatalf("session token callback status=%d body=%s", status, body)
	}

	first := deviceURLProfileCallback(t, pageURL)
	second := deviceURLProfileCallback(t, pageURL)
	firstURL, err := url.Parse(first)
	if err != nil {
		t.Fatal(err)
	}
	callbackToken := firstURL.Query().Get("token")
	if callbackToken == "" || callbackToken == sessionToken.Query().Get("token") || first == second {
		t.Fatalf("profiles must carry distinct per-profile callback tokens: session=%s first=%s second=%s", pageURL, first, second)
	}
	if len(callbackToken) < 32 {
		t.Fatalf("callback token is too short to be unguessable: %q", callbackToken)
	}

	if status, body := postDeviceURLCallback(t, first, "ABC123"); status != http.StatusOK || !strings.Contains(body, `"registered"`) {
		t.Fatalf("first callback status=%d body=%s", status, body)
	}
	// Replaying a used callback URL cannot register another device.
	if status, body := postDeviceURLCallback(t, first, "DEF456"); status != http.StatusForbidden {
		t.Fatalf("replayed callback status=%d body=%s", status, body)
	}
	if status, body := postDeviceURLCallback(t, first, "ABC123"); status != http.StatusForbidden {
		t.Fatalf("replayed same-device callback status=%d body=%s", status, body)
	}
	// A second profile download still registers a second device.
	if status, body := postDeviceURLCallback(t, second, "DEF456"); status != http.StatusOK || !strings.Contains(body, `"registered"`) {
		t.Fatalf("second profile callback status=%d body=%s", status, body)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
	if posts != 2 {
		t.Fatalf("posts = %d, want 2", posts)
	}
}

func readDeviceURLStreamLine(t *testing.T, lines <-chan string) string {
	t.Helper()
	select {
	case line, ok := <-lines:
		if !ok {
			t.Fatal("stream closed before the next receipt")
		}
		return line
	case <-time.After(5 * time.Second):
		t.Fatal("no receipt streamed for the arrival")
		return ""
	}
}

func scanDeviceURLLines(r io.Reader) <-chan string {
	lines := make(chan string, 16)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(r)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	return lines
}

func TestDeviceURLStreamsReceiptPerArrival(t *testing.T) {
	posts := 0
	client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
		if req.Method == http.MethodGet {
			return deviceURLJSON(http.StatusOK, `{"data":[]}`)
		}
		posts++
		if posts == 2 {
			return deviceURLJSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"registration failed"}]}`)
		}
		return deviceURLJSON(http.StatusCreated, `{"data":{"type":"devices","id":"dev-1"}}`)
	})
	streamRead, streamWrite := io.Pipe()
	t.Cleanup(func() { streamRead.Close() })
	lines := scanDeviceURLLines(streamRead)
	d, urls := newDeviceURLTestDeps(t, io.Discard)
	pageURL, cancel, done := startDeviceURLTestRunner(t, urls, func(ctx context.Context) error {
		defer streamWrite.Close()
		_, err := serveDeviceRegistration(ctx, d, deviceURLServeOptions{Listen: "127.0.0.1:0", TTL: time.Minute, Platform: "IOS", Confirm: true, Client: client, Stream: streamWrite})
		return err
	})

	for _, want := range []struct {
		udid, status, deviceID string
	}{
		{"ABC123", "registered", "dev-1"},
		{"DEF456", "failed", ""},
	} {
		postDeviceURLCallback(t, deviceURLProfileCallback(t, pageURL), want.udid)
		var record asc.DeviceURLRegistration
		line := readDeviceURLStreamLine(t, lines)
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("streamed receipt is not one JSON object per line: %q: %v", line, err)
		}
		if record.UDID != want.udid || record.Status != want.status || record.DeviceID != want.deviceID || record.Platform != "IOS" {
			t.Fatalf("streamed receipt = %#v, want %+v", record, want)
		}
		if want.status == "failed" && record.Error == "" {
			t.Fatalf("failed receipt has no error: %#v", record)
		}
	}
	// Rejected callbacks are not device arrivals and produce no receipt.
	if status, _ := postDeviceURLCallback(t, strings.Replace(pageURL, "/enroll?", "/callback?", 1), "GHI789"); status != http.StatusForbidden {
		t.Fatalf("session token callback status = %d", status)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("session hid failed registration")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
	if extra, ok := <-lines; ok {
		t.Fatalf("unexpected extra streamed receipt: %q", extra)
	}
}

func TestDeviceURLCommandStreamsJSONLinesThenSummary(t *testing.T) {
	stdoutRead, stdoutWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdoutWrite.Close(); stdoutRead.Close() })
	lines := scanDeviceURLLines(stdoutRead)

	d, urls := newDeviceURLTestDeps(t, stdoutWrite)
	cmd := newDevicesRegisterCommand(d)
	path := filepath.Join(t.TempDir(), "devices.tsv")
	if err := cmd.FlagSet.Parse([]string{"--via-url", "--stream", "--output", "json", "--output-file", path}); err != nil {
		t.Fatal(err)
	}
	pageURL, cancel, done := startDeviceURLTestRunner(t, urls, func(ctx context.Context) error { return cmd.Exec(ctx, nil) })
	postDeviceURLCallback(t, deviceURLProfileCallback(t, pageURL), "ABC123")

	// The arrival receipt reaches stdout while the session is still running.
	var record asc.DeviceURLRegistration
	if err := json.Unmarshal([]byte(readDeviceURLStreamLine(t, lines)), &record); err != nil {
		t.Fatal(err)
	}
	if record.UDID != "ABC123" || record.Status != "collected" {
		t.Fatalf("streamed receipt = %#v", record)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var summary asc.DeviceURLRegistrationResult
	if err := json.Unmarshal([]byte(readDeviceURLStreamLine(t, lines)), &summary); err != nil {
		t.Fatal(err)
	}
	if !summary.CollectOnly || len(summary.Devices) != 1 || summary.Devices[0] != record {
		t.Fatalf("final summary = %#v", summary)
	}
}

func TestDeviceURLProfileBoundsPendingCallbackTokens(t *testing.T) {
	server := &deviceURLServer{token: "token", platform: "IOS", publicURL: "http://127.0.0.1:1", seen: map[string]struct{}{}, callbackTokens: map[string]string{}}
	for i := 0; i < maxPendingDeviceCallbackTokens; i++ {
		server.callbackTokens[fmt.Sprint(i)] = ""
	}
	response := httptest.NewRecorder()
	server.profile(response, httptest.NewRequest(http.MethodGet, "/profile?token=token", nil))
	if response.Code != http.StatusServiceUnavailable || len(server.callbackTokens) != maxPendingDeviceCallbackTokens {
		t.Fatalf("status=%d pending=%d", response.Code, len(server.callbackTokens))
	}
}

func TestDeviceURLRejectsTerminalSequencesAndNeutralizesFormulas(t *testing.T) {
	if _, _, err := requireCallbackUDID("ABCD\x1b]0;pwn\x07", "iPhone"); err == nil {
		t.Fatal("expected callback UDID with escape sequence to be rejected")
	}

	path := filepath.Join(t.TempDir(), "devices.tsv")
	records := []deviceBatchRecord{
		{UDID: "ABCDEF0123456789", Name: "=cmd|'/C calc'!A0", Platform: "IOS"},
		{UDID: "1234567890ABCDEF", Name: "iPhone 16 Pro", Platform: "IOS"},
		{UDID: "00008110-0011223344550002", Name: "'=1+1", Platform: "IOS"},
		{UDID: "00008110-0011223344550003", Name: "'+foo", Platform: "IOS"},
		{UDID: "00008110-0011223344550009", Name: " '=1+1", Platform: "IOS"},
		{UDID: "00008110-0011223344550010", Name: "\t'+foo", Platform: "IOS"},
	}
	if err := writeDeviceRegistrationBatch(path, records); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	if !strings.Contains(content, "'=cmd|'/C calc'!A0") {
		t.Fatalf("expected formula-leading name to be neutralized, got %q", content)
	}
	if !strings.Contains(content, "iPhone 16 Pro") {
		t.Fatalf("expected ordinary name to remain intact, got %q", content)
	}
	roundTrip, err := readDeviceBatchTSVFromReader(newTestDeps(), strings.NewReader(content), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(roundTrip) != len(records) {
		t.Fatalf("register-batch read %d records, want %d", len(roundTrip), len(records))
	}
	for i, record := range records {
		if want := strings.TrimSpace(record.Name); roundTrip[i].Name != want {
			t.Errorf("register-batch read name %q, want %q", roundTrip[i].Name, want)
		}
	}
}

func TestDeviceURLConfirmDoesNotBlockEnrollProfileOrOtherCallbacksDuringAPI(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "10s")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")

	synctest.Test(t, func(t *testing.T) {
		const (
			udidA = "AAAA000011112222"
			udidB = "BBBB000011112222"
		)
		firstEntered := make(chan struct{})
		releaseFirst := make(chan struct{})
		var firstOnce, releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
		defer release()

		var posts atomic.Int32
		client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
			if req.Method == http.MethodGet {
				return deviceURLJSON(http.StatusOK, `{"data":[]}`)
			}
			payload, _ := io.ReadAll(req.Body)
			if bytes.Contains(payload, []byte(udidA)) {
				firstOnce.Do(func() { close(firstEntered) })
				select {
				case <-releaseFirst:
				case <-req.Context().Done():
					return deviceURLJSON(http.StatusGatewayTimeout, `{"errors":[]}`)
				}
			}
			id := posts.Add(1)
			return deviceURLJSON(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"devices","id":"dev-%d"}}`, id))
		})

		server := &deviceURLServer{
			token:     "token",
			platform:  "IOS",
			confirm:   true,
			client:    client,
			timeout:   shared.ContextWithTimeout,
			publicURL: "http://device.test",
			seen:      map[string]struct{}{},
		}
		serve := func(handler http.HandlerFunc, method, target, body string) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			handler(rec, httptest.NewRequest(method, target, strings.NewReader(body)))
			return rec
		}

		firstDone := make(chan *httptest.ResponseRecorder, 1)
		callbackA := "/callback?token=" + mustDeviceCallbackToken(t, server)
		go func() {
			firstDone <- serve(server.callback, http.MethodPost, callbackA, `{"UDID":"`+udidA+`","PRODUCT":"iPhone"}`)
		}()

		synctest.Wait()
		select {
		case <-firstEntered:
		default:
			t.Fatal("first callback did not reach ASC API")
		}
		if !server.mu.TryLock() {
			t.Fatal("first callback holds the session lock during its ASC API call")
		}
		server.mu.Unlock()

		if rec := serve(server.enroll, http.MethodGet, "/enroll?token=token", ""); rec.Code != http.StatusOK {
			t.Fatalf("enroll status = %d, want 200", rec.Code)
		}

		profileRec := serve(server.profile, http.MethodGet, "/profile?token=token", "")
		if profileRec.Code != http.StatusOK {
			t.Fatalf("profile status = %d body = %s", profileRec.Code, profileRec.Body)
		}
		var profile struct {
			PayloadContent struct {
				URL string `plist:"URL"`
			} `plist:"PayloadContent"`
		}
		if _, err := plist.Unmarshal(profileRec.Body.Bytes(), &profile); err != nil {
			t.Fatal(err)
		}

		second := serve(server.callback, http.MethodPost, profile.PayloadContent.URL, `{"UDID":"`+udidB+`","PRODUCT":"iPhone"}`)
		if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), `"registered"`) {
			t.Fatalf("second callback status = %d body = %s", second.Code, second.Body)
		}

		release()
		first := <-firstDone
		if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"registered"`) {
			t.Fatalf("first callback status = %d body = %s", first.Code, first.Body)
		}
		if got := posts.Load(); got != 2 {
			t.Fatalf("posts = %d, want 2", got)
		}
	})
}

func TestDeviceURLConcurrentSameUDIDAndMaxDevicesSafety(t *testing.T) {
	t.Run("same_udid_dedupes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			var enteredOnce, releaseOnce sync.Once
			releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
			defer releaseFn()

			var posts atomic.Int32
			client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
				if req.Method == http.MethodGet {
					return deviceURLJSON(http.StatusOK, `{"data":[]}`)
				}
				enteredOnce.Do(func() { close(entered) })
				<-release
				id := posts.Add(1)
				return deviceURLJSON(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"devices","id":"dev-%d"}}`, id))
			})

			server := &deviceURLServer{
				token:    "token",
				platform: "IOS",
				confirm:  true,
				client:   client,
				timeout:  shared.ContextWithTimeout,
				seen:     map[string]struct{}{},
			}
			tokens := []string{
				mustDeviceCallbackToken(t, server),
				mustDeviceCallbackToken(t, server),
				mustDeviceCallbackToken(t, server),
			}
			udids := []string{"ABCDEF0123456789", "abcdef01-2345-6789", "ABCDEF0123456789"}
			recorders := make([]*httptest.ResponseRecorder, len(tokens))

			var wg sync.WaitGroup
			runOne := func(i int) {
				wg.Add(1)
				go func() {
					defer wg.Done()
					rec := httptest.NewRecorder()
					req := httptest.NewRequest(http.MethodPost, "/callback?token="+tokens[i], strings.NewReader(`{"UDID":"`+udids[i]+`","PRODUCT":"iPhone"}`))
					server.callback(rec, req)
					recorders[i] = rec
				}()
			}

			runOne(0)
			synctest.Wait()
			select {
			case <-entered:
			default:
				t.Fatal("first request did not enter ASC API")
			}
			runOne(1)
			runOne(2)

			synctest.Wait()
			server.mu.Lock()
			ready := server.callbackTokens[tokens[1]] != "" && server.callbackTokens[tokens[2]] != ""
			server.mu.Unlock()
			if !ready {
				t.Fatal("concurrent same-UDID requests did not claim tokens while first was in-flight")
			}

			releaseFn()
			wg.Wait()

			if got := posts.Load(); got != 1 {
				t.Fatalf("posts = %d, want 1", got)
			}
			var registered, skipped int
			for i, rec := range recorders {
				if rec.Code != http.StatusOK {
					t.Fatalf("request %d status = %d body = %s", i, rec.Code, rec.Body.String())
				}
				var record asc.DeviceURLRegistration
				if err := json.Unmarshal(rec.Body.Bytes(), &record); err != nil {
					t.Fatalf("request %d decode error: %v", i, err)
				}
				switch record.Status {
				case "registered":
					registered++
				case "skipped":
					skipped++
				default:
					t.Fatalf("request %d unexpected status %q", i, record.Status)
				}
			}
			if registered != 1 || skipped != 2 {
				t.Fatalf("registered = %d skipped = %d, want 1 and 2", registered, skipped)
			}
			if len(server.devices) != 1 {
				t.Fatalf("len(server.devices) = %d, want 1", len(server.devices))
			}
		})
	})

	t.Run("max_devices_enforced", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const (
				maxDevices = 2
				total      = 5
			)
			entered := make(chan struct{}, total)
			release := make(chan struct{})
			var releaseOnce sync.Once
			releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
			defer releaseFn()

			var posts atomic.Int32
			client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
				if req.Method == http.MethodGet {
					return deviceURLJSON(http.StatusOK, `{"data":[]}`)
				}
				entered <- struct{}{}
				<-release
				id := posts.Add(1)
				return deviceURLJSON(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"devices","id":"dev-%d"}}`, id))
			})

			server := &deviceURLServer{
				token:      "token",
				platform:   "IOS",
				confirm:    true,
				client:     client,
				timeout:    shared.ContextWithTimeout,
				seen:       map[string]struct{}{},
				maxDevices: maxDevices,
				limitDone:  make(chan struct{}),
			}
			tokens := make([]string, total)
			for i := range tokens {
				tokens[i] = mustDeviceCallbackToken(t, server)
			}
			recorders := make([]*httptest.ResponseRecorder, total)

			var wg sync.WaitGroup
			for i := 0; i < total; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					rec := httptest.NewRecorder()
					udid := fmt.Sprintf("UDID0000000%d", idx)
					req := httptest.NewRequest(http.MethodPost, "/callback?token="+tokens[idx], strings.NewReader(`{"UDID":"`+udid+`","PRODUCT":"iPhone"}`))
					server.callback(rec, req)
					recorders[idx] = rec
				}(i)
			}

			synctest.Wait()
			if got := len(entered); got != maxDevices {
				t.Fatalf("%d requests entered ASC API concurrently, want %d", got, maxDevices)
			}
			server.mu.Lock()
			claimed := 0
			for _, tok := range tokens {
				if server.callbackTokens[tok] != "" {
					claimed++
				}
			}
			server.mu.Unlock()
			if claimed != total {
				t.Fatalf("only %d/%d requests claimed tokens", claimed, total)
			}

			releaseFn()
			wg.Wait()

			select {
			case <-server.limitDone:
			default:
				t.Fatal("limitDone was not closed after reaching --max-devices")
			}

			if got := posts.Load(); got != maxDevices {
				t.Fatalf("posts = %d, want %d", got, maxDevices)
			}
			var okCount, goneCount int
			for i, rec := range recorders {
				switch rec.Code {
				case http.StatusOK:
					if !strings.Contains(rec.Body.String(), `"registered"`) {
						t.Fatalf("request %d unexpected 200 body: %s", i, rec.Body.String())
					}
					okCount++
				case http.StatusGone:
					goneCount++
				default:
					t.Fatalf("request %d unexpected status %d body = %s", i, rec.Code, rec.Body.String())
				}
			}
			if okCount != maxDevices || goneCount != total-maxDevices {
				t.Fatalf("ok = %d gone = %d, want %d and %d", okCount, goneCount, maxDevices, total-maxDevices)
			}
			if len(server.devices) != maxDevices || server.accepted != maxDevices || !server.limitReached {
				t.Fatalf("devices = %d accepted = %d limitReached = %v", len(server.devices), server.accepted, server.limitReached)
			}
		})
	})
}

func TestDeviceURLStopRecordsDeviceCreatedDuringShutdown(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "10s")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")
	synctest.Test(t, func(t *testing.T) {
		entered := make(chan struct{})
		client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
			if req.Method == http.MethodGet {
				return deviceURLJSON(http.StatusOK, `{"data":[]}`)
			}
			close(entered)
			// The create outlasts the registration server's shutdown budget.
			time.Sleep(5 * time.Second)
			return deviceURLJSON(http.StatusCreated, `{"data":{"type":"devices","id":"dev-1"}}`)
		})
		server := &deviceURLServer{
			token:    "token",
			platform: "IOS",
			confirm:  true,
			client:   client,
			timeout:  shared.ContextWithTimeout,
			seen:     map[string]struct{}{},
		}
		sessionCtx, endSession := context.WithCancel(context.Background())
		mux := http.NewServeMux()
		mux.HandleFunc("/callback", server.callback)
		listener := newPipeListener()
		httpServer := &http.Server{Handler: mux, BaseContext: func(net.Listener) context.Context { return sessionCtx }}
		go func() { _ = httpServer.Serve(listener) }()
		transport := &http.Transport{DialContext: listener.dial}
		defer transport.CloseIdleConnections()
		callbackURL := "http://device.test/callback?token=" + mustDeviceCallbackToken(t, server)
		callbackDone := make(chan struct{})
		go func() {
			defer close(callbackDone)
			resp, err := (&http.Client{Transport: transport}).Post(callbackURL, "application/json", strings.NewReader(`{"UDID":"ABCDEF0123456789","PRODUCT":"iPhone"}`))
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}()
		<-entered

		// The session cancels every request context before it stops, as on TTL expiry, Ctrl-C, or --max-devices.
		endSession()
		if err := server.stop(httpServer); err != nil {
			t.Fatalf("stop = %v, want nil", err)
		}
		<-callbackDone
		if len(server.devices) != 1 || server.accepted != 1 || len(server.outputRows) != 1 {
			t.Fatalf("devices = %d accepted = %d outputRows = %d, want 1, 1, and 1", len(server.devices), server.accepted, len(server.outputRows))
		}
	})
}

func TestDeviceURLStopDuringRateLimitBackoffSendsNoNewCreate(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "10s")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "5s")
	t.Setenv("ASC_MAX_DELAY", "5s")
	synctest.Test(t, func(t *testing.T) {
		var posts atomic.Int32
		client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
			if req.Method == http.MethodGet {
				return deviceURLJSON(http.StatusOK, `{"data":[]}`)
			}
			if posts.Add(1) == 1 {
				return deviceURLJSON(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED"}]}`)
			}
			return deviceURLJSON(http.StatusCreated, `{"data":{"type":"devices","id":"dev-1"}}`)
		})
		server := &deviceURLServer{token: "token", platform: "IOS", confirm: true, client: client, timeout: shared.ContextWithTimeout, seen: map[string]struct{}{}}
		sessionCtx, endSession := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodPost, "/callback?token="+mustDeviceCallbackToken(t, server), strings.NewReader(`{"UDID":"ABCDEF0123456789","PRODUCT":"iPhone"}`)).WithContext(sessionCtx)
		go server.callback(httptest.NewRecorder(), req)
		synctest.Wait()

		endSession()
		if err := server.stop(&http.Server{}); err != nil {
			t.Fatalf("stop = %v, want nil", err)
		}
		if got := posts.Load(); got != 1 || len(server.devices) != 0 {
			t.Fatalf("posts = %d devices = %d, want 1 and 0", got, len(server.devices))
		}
	})
}

func TestDeviceURLSessionEndRefusesQueuedCallbacks(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "10s")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")
	tests := []struct {
		name       string
		maxDevices int
		queuedUDID string
	}{
		{name: "queued behind --max-devices", maxDevices: 1, queuedUDID: "1111111111111111"},
		{name: "queued behind the same UDID", queuedUDID: "ABCDEF0123456789"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
					if req.Method == http.MethodGet {
						return deviceURLJSON(http.StatusOK, `{"data":[]}`)
					}
					<-release
					return deviceURLJSON(http.StatusCreated, `{"data":{"type":"devices","id":"dev-1"}}`)
				})
				sessionCtx, endSession := context.WithCancel(context.Background())
				server := &deviceURLServer{token: "token", platform: "IOS", confirm: true, client: client, timeout: shared.ContextWithTimeout, seen: map[string]struct{}{}, session: sessionCtx, maxDevices: test.maxDevices, limitDone: make(chan struct{})}
				callback := func(udid string, rec *httptest.ResponseRecorder) {
					req := httptest.NewRequest(http.MethodPost, "/callback?token="+mustDeviceCallbackToken(t, server), strings.NewReader(`{"UDID":"`+udid+`","PRODUCT":"iPhone"}`)).WithContext(sessionCtx)
					server.callback(rec, req)
				}
				go callback("ABCDEF0123456789", httptest.NewRecorder())
				synctest.Wait()
				queued := httptest.NewRecorder()
				queuedDone := make(chan struct{})
				go func() {
					defer close(queuedDone)
					callback(test.queuedUDID, queued)
				}()
				synctest.Wait()

				endSession()
				<-queuedDone
				close(release)
				if err := server.stop(&http.Server{}); err != nil {
					t.Fatalf("stop = %v, want nil", err)
				}
				if queued.Code != http.StatusGone || len(server.failures) != 0 || len(server.devices) != 1 {
					t.Fatalf("queued status = %d failures = %#v devices = %d, want 410, none, and 1", queued.Code, server.failures, len(server.devices))
				}
			})
		})
	}
}

func TestDeviceURLTTLExpiryCreateOutcome(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "10s")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_BASE_DELAY", "5s")
	t.Setenv("ASC_MAX_DELAY", "5s")
	tests := []struct {
		name        string
		firstCreate func() *http.Response
		wantDevices int
	}{
		{
			name: "create dispatched before expiry finishes",
			firstCreate: func() *http.Response {
				time.Sleep(3 * time.Second)
				return deviceURLJSON(http.StatusCreated, `{"data":{"type":"devices","id":"dev-1"}}`)
			},
			wantDevices: 1,
		},
		{
			name: "expiry during retry backoff sends no new create",
			firstCreate: func() *http.Response {
				return deviceURLJSON(http.StatusTooManyRequests, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED"}]}`)
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var posts atomic.Int32
				client := newDeviceURLTestClient(t, func(req *http.Request) *http.Response {
					if req.Method == http.MethodGet {
						return deviceURLJSON(http.StatusOK, `{"data":[]}`)
					}
					if posts.Add(1) == 1 {
						return test.firstCreate()
					}
					return deviceURLJSON(http.StatusCreated, `{"data":{"type":"devices","id":"dev-2"}}`)
				})
				server := &deviceURLServer{token: "token", platform: "IOS", confirm: true, client: client, timeout: shared.ContextWithTimeout, seen: map[string]struct{}{}}
				sessionCtx, endSession := deviceRegistrationSessionContext(context.Background(), 5*time.Second)
				defer endSession()
				time.Sleep(4 * time.Second)
				req := httptest.NewRequest(http.MethodPost, "/callback?token="+mustDeviceCallbackToken(t, server), strings.NewReader(`{"UDID":"ABCDEF0123456789","PRODUCT":"iPhone"}`)).WithContext(sessionCtx)
				go server.callback(httptest.NewRecorder(), req)
				<-sessionCtx.Done()

				if err := server.stop(&http.Server{}); err != nil {
					t.Fatalf("stop = %v, want nil", err)
				}
				if got := posts.Load(); got != 1 || len(server.devices) != test.wantDevices {
					t.Fatalf("posts = %d devices = %d, want 1 and %d", got, len(server.devices), test.wantDevices)
				}
			})
		})
	}
}

// pipeListener serves in-memory connections, so a synctest bubble can run a real http.Server.
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return &net.UnixAddr{Name: "pipe", Net: "pipe"} }

func (l *pipeListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	serverConn, clientConn := net.Pipe()
	select {
	case l.conns <- serverConn:
		return clientConn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
