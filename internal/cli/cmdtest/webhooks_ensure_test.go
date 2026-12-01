package cmdtest

import (
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestWebhooksEnsure(t *testing.T) {
	const hookURL = "https://example.com/webhook"
	tests := []struct {
		name         string
		list         string
		wantRequests []string
		wantStdout   string
		wantNote     bool
	}{
		{
			name: "created",
			list: `{"data":[{"type":"webhooks","id":"wh-other","attributes":{"url":"https://example.com/other","enabled":true}}],"links":{}}`,
			wantRequests: []string{
				"GET /v1/apps/APP_ID/webhooks?limit=200",
				`POST /v1/webhooks {"data":{"type":"webhooks","attributes":{"enabled":true,"eventTypes":["BUILD_UPLOAD_STATE_UPDATED"],"name":"example.com","secret":"s3cret","url":"https://example.com/webhook"},"relationships":{"app":{"data":{"type":"apps","id":"APP_ID"}}}}}`,
			},
			wantStdout: `{"action":"created","webhookId":"wh-new","appId":"APP_ID","url":"https://example.com/webhook","enabled":true,"eventTypes":["BUILD_UPLOAD_STATE_UPDATED"]}`,
		},
		{
			name: "updated",
			list: `{"data":[{"type":"webhooks","id":"wh-1","attributes":{"url":"https://example.com/webhook","enabled":false,"eventTypes":["APP_STORE_VERSION_APP_VERSION_STATE_UPDATED"]}}],"links":{}}`,
			wantRequests: []string{
				"GET /v1/apps/APP_ID/webhooks?limit=200",
				`PATCH /v1/webhooks/wh-1 {"data":{"type":"webhooks","id":"wh-1","attributes":{"enabled":true,"eventTypes":["BUILD_UPLOAD_STATE_UPDATED"]}}}`,
			},
			wantNote:   true,
			wantStdout: `{"action":"updated","webhookId":"wh-1","appId":"APP_ID","url":"https://example.com/webhook","enabled":true,"eventTypes":["BUILD_UPLOAD_STATE_UPDATED"]}`,
		},
		{
			name: "unchanged",
			list: `{"data":[{"type":"webhooks","id":"wh-1","attributes":{"url":"https://example.com/webhook","enabled":true,"eventTypes":["BUILD_UPLOAD_STATE_UPDATED"]}}],"links":{}}`,
			wantRequests: []string{
				"GET /v1/apps/APP_ID/webhooks?limit=200",
			},
			wantNote:   true,
			wantStdout: `{"action":"unchanged","webhookId":"wh-1","appId":"APP_ID","url":"https://example.com/webhook","enabled":true,"eventTypes":["BUILD_UPLOAD_STATE_UPDATED"]}`,
		},
		{
			name: "unchanged when only the scheme and host case differ",
			list: `{"data":[{"type":"webhooks","id":"wh-1","attributes":{"url":"HTTPS://EXAMPLE.com/webhook","enabled":true,"eventTypes":["BUILD_UPLOAD_STATE_UPDATED"]}}],"links":{}}`,
			wantRequests: []string{
				"GET /v1/apps/APP_ID/webhooks?limit=200",
			},
			wantNote:   true,
			wantStdout: `{"action":"unchanged","webhookId":"wh-1","appId":"APP_ID","url":"https://example.com/webhook","enabled":true,"eventTypes":["BUILD_UPLOAD_STATE_UPDATED"]}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("TEST_WEBHOOK_SECRET", "s3cret")
			var mu sync.Mutex
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				entry := r.Method + " " + r.URL.RequestURI()
				if len(body) > 0 {
					entry += " " + strings.TrimSpace(string(body))
				}
				mu.Lock()
				requests = append(requests, entry)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				switch r.Method {
				case http.MethodGet:
					_, _ = io.WriteString(w, test.list)
				case http.MethodPost:
					w.WriteHeader(http.StatusCreated)
					_, _ = io.WriteString(w, `{"data":{"type":"webhooks","id":"wh-new","attributes":{"url":"https://example.com/webhook"}}}`)
				case http.MethodPatch:
					_, _ = io.WriteString(w, `{"data":{"type":"webhooks","id":"wh-1","attributes":{"url":"https://example.com/webhook"}}}`)
				}
			}))
			defer server.Close()

			stdout, stderr, err := runRootWithDeps(t, accessibilityServerClient(t, server),
				"webhooks", "ensure", "--app", "APP_ID", "--url", hookURL,
				"--events", "BUILD_UPLOAD_STATE_UPDATED", "--secret-env", "TEST_WEBHOOK_SECRET",
				"--confirm", "--output", "json")
			if err != nil {
				t.Fatalf("run error: %v (stderr %q)", err, stderr)
			}
			if got := strings.TrimSpace(stdout); got != test.wantStdout {
				t.Fatalf("stdout = %s, want %s", got, test.wantStdout)
			}
			note := `Note: webhook wh-1 already exists, so --secret-env was not sent; to rotate its secret run: asc webhooks update --webhook-id "wh-1" --secret "$TEST_WEBHOOK_SECRET"`
			if strings.Contains(stderr, note) != test.wantNote {
				t.Fatalf("stderr = %q, want rotate note %v", stderr, test.wantNote)
			}
			if strings.Contains(stdout+stderr, "s3cret") {
				t.Fatalf("secret leaked to output: stdout %q stderr %q", stdout, stderr)
			}
			mu.Lock()
			defer mu.Unlock()
			if strings.Join(requests, "\n") != strings.Join(test.wantRequests, "\n") {
				t.Fatalf("requests =\n%s\nwant\n%s", strings.Join(requests, "\n"), strings.Join(test.wantRequests, "\n"))
			}
		})
	}
}

func TestWebhooksEnsureCreateRequiresSecret(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[],"links":{}}`)
	}))
	defer server.Close()

	stdout, stderr, err := runRootWithDeps(t, accessibilityServerClient(t, server),
		"webhooks", "ensure", "--app", "APP_ID", "--url", "https://example.com/webhook",
		"--events", "BUILD_UPLOAD_STATE_UPDATED", "--confirm")
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp, got %v", err)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if want := "--secret-env is required to create a webhook for https://example.com/webhook"; !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(methods, ",") != "GET" {
		t.Fatalf("methods = %v, want only the list GET", methods)
	}
}
