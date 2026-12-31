package cmdtest

import (
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebhooksValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "list missing app",
			args:    []string{"webhooks", "list"},
			wantErr: "--app is required",
		},
		{
			name:    "get missing webhook id",
			args:    []string{"webhooks", "view"},
			wantErr: "--webhook-id is required",
		},
		{
			name:    "create missing app",
			args:    []string{"webhooks", "create", "--name", "Build Updates", "--url", "https://example.com/webhook", "--secret", "secret", "--events", "BUILD_UPLOAD_STATE_UPDATED", "--enabled", "true"},
			wantErr: "--app is required",
		},
		{
			name:    "create missing name",
			args:    []string{"webhooks", "create", "--app", "APP_ID", "--url", "https://example.com/webhook", "--secret", "secret", "--events", "BUILD_UPLOAD_STATE_UPDATED", "--enabled", "true"},
			wantErr: "--name is required",
		},
		{
			name:    "create missing url",
			args:    []string{"webhooks", "create", "--app", "APP_ID", "--name", "Build Updates", "--secret", "secret", "--events", "BUILD_UPLOAD_STATE_UPDATED", "--enabled", "true"},
			wantErr: "--url is required",
		},
		{
			name:    "create missing secret",
			args:    []string{"webhooks", "create", "--app", "APP_ID", "--name", "Build Updates", "--url", "https://example.com/webhook", "--events", "BUILD_UPLOAD_STATE_UPDATED", "--enabled", "true"},
			wantErr: "--secret is required",
		},
		{
			name:    "create missing events",
			args:    []string{"webhooks", "create", "--app", "APP_ID", "--name", "Build Updates", "--url", "https://example.com/webhook", "--secret", "secret", "--enabled", "true"},
			wantErr: "--events is required",
		},
		{
			name:    "create missing enabled",
			args:    []string{"webhooks", "create", "--app", "APP_ID", "--name", "Build Updates", "--url", "https://example.com/webhook", "--secret", "secret", "--events", "BUILD_UPLOAD_STATE_UPDATED"},
			wantErr: "--enabled is required",
		},
		{
			name:    "create invalid event",
			args:    []string{"webhooks", "create", "--app", "APP_ID", "--name", "Build Updates", "--url", "https://example.com/webhook", "--secret", "secret", "--events", "SUBSCRIPTION.CREATED", "--enabled", "true"},
			wantErr: `invalid --events value "SUBSCRIPTION.CREATED"`,
		},
		{
			name:    "ensure missing confirm",
			args:    []string{"webhooks", "ensure", "--app", "APP_ID", "--url", "https://example.com/webhook", "--events", "BUILD_UPLOAD_STATE_UPDATED"},
			wantErr: "--confirm is required",
		},
		{
			name:    "ensure blank secret env",
			args:    []string{"webhooks", "ensure", "--app", "APP_ID", "--url", "https://example.com/webhook", "--events", "BUILD_UPLOAD_STATE_UPDATED", "--secret-env", "   ", "--confirm"},
			wantErr: "--secret-env requires an environment variable name",
		},
		{
			name:    "ensure blank name",
			args:    []string{"webhooks", "ensure", "--app", "APP_ID", "--url", "https://example.com/webhook", "--events", "BUILD_UPLOAD_STATE_UPDATED", "--name", "  ", "--confirm"},
			wantErr: "--name cannot be blank",
		},
		{
			name:    "update missing webhook id",
			args:    []string{"webhooks", "update", "--url", "https://example.com/webhook"},
			wantErr: "--webhook-id is required",
		},
		{
			name:    "update missing fields",
			args:    []string{"webhooks", "update", "--webhook-id", "wh-1"},
			wantErr: "at least one update flag is required (--name, --url, --secret, --events, --enabled)",
		},
		{
			name:    "update blank url",
			args:    []string{"webhooks", "update", "--webhook-id", "wh-1", "--url", " ", "--enabled", "true"},
			wantErr: "--url must not be empty",
		},
		{
			name:    "update invalid event",
			args:    []string{"webhooks", "update", "--webhook-id", "wh-1", "--events", "BUILD_UPLOAD_STATE_UPDATED,SUBSCRIPTION.CREATED"},
			wantErr: `invalid --events value "SUBSCRIPTION.CREATED"`,
		},
		{
			name:    "delete missing confirm",
			args:    []string{"webhooks", "delete", "--webhook-id", "wh-1"},
			wantErr: "--confirm is required",
		},
		{
			name:    "delete missing webhook id",
			args:    []string{"webhooks", "delete", "--confirm"},
			wantErr: "--webhook-id is required",
		},
		{
			name:    "deliveries missing webhook id",
			args:    []string{"webhooks", "deliveries"},
			wantErr: "--webhook-id is required",
		},
		{
			name:    "deliveries missing created after",
			args:    []string{"webhooks", "deliveries", "--webhook-id", "wh-1"},
			wantErr: "--created-after is required",
		},
		{
			name:    "deliveries created before without created after",
			args:    []string{"webhooks", "deliveries", "--webhook-id", "wh-1", "--created-before", "2026-02-01T00:00:00Z"},
			wantErr: "--created-after is required",
		},
		{
			name:    "deliveries more than one created after",
			args:    []string{"webhooks", "deliveries", "--webhook-id", "wh-1", "--created-after", "2026-01-01T00:00:00Z,2026-01-02T00:00:00Z"},
			wantErr: "--created-after accepts exactly one timestamp",
		},
		{
			name:    "deliveries empty created before csv",
			args:    []string{"webhooks", "deliveries", "--webhook-id", "wh-1", "--created-after", "2026-01-01T00:00:00Z", "--created-before", ","},
			wantErr: "--created-before must include at least one value",
		},
		{
			name:    "deliveries redeliver missing delivery id",
			args:    []string{"webhooks", "deliveries", "redeliver"},
			wantErr: "--delivery-id is required",
		},
		{
			name:    "deliveries relationships paginate missing webhook id",
			args:    []string{"webhooks", "deliveries", "links", "--paginate"},
			wantErr: "--webhook-id is required",
		},
		{
			name:    "ping missing webhook id",
			args:    []string{"webhooks", "ping"},
			wantErr: "--webhook-id is required",
		},
		{
			name:    "serve invalid port high",
			args:    []string{"webhooks", "serve", "--port", "70000"},
			wantErr: "--port must be between 0 and 65535",
		},
		{
			name:    "serve invalid output",
			args:    []string{"webhooks", "serve", "--output", "table"},
			wantErr: "--output must be one of: text, json",
		},
		{
			name:    "serve empty host",
			args:    []string{"webhooks", "serve", "--host", ""},
			wantErr: "--host is required",
		},
		{
			name:    "serve invalid max body bytes",
			args:    []string{"webhooks", "serve", "--max-body-bytes", "0"},
			wantErr: "--max-body-bytes must be greater than 0",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, err := runRootWithDeps(t, nil, test.args...)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected ErrHelp, got %v", err)
			}

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected error %q, got %q", test.wantErr, stderr)
			}
		})
	}
}

// TestWebhooksSendTheSecretUnchanged covers a secret that ends in a line break:
// serve --secret-env checks signatures with the exact value.
func TestWebhooksSendTheSecretUnchanged(t *testing.T) {
	for _, tc := range []struct {
		request string
		status  int
		args    []string
	}{
		{"POST /v1/webhooks", http.StatusCreated, []string{"webhooks", "create", "--app", "APP_ID", "--name", "Builds", "--url", "https://example.com/webhook", "--events", "BUILD_UPLOAD_STATE_UPDATED", "--enabled", "true"}},
		{"PATCH /v1/webhooks/wh-1", http.StatusOK, []string{"webhooks", "update", "--webhook-id", "wh-1"}},
	} {
		t.Run(tc.args[1], func(t *testing.T) {
			var request, body string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, _ := io.ReadAll(r.Body)
				request, body = r.Method+" "+r.URL.Path, string(data)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"data":{"type":"webhooks","id":"wh-1","attributes":{}},"links":{"self":"https://api.appstoreconnect.apple.com/v1/webhooks/wh-1"}}`)
			}))
			defer server.Close()

			_, stderr, err := runRootWithDeps(t, accessibilityServerClient(t, server), append(tc.args, "--secret", ",\n")...)
			if err != nil {
				t.Fatalf("run error: %v (stderr %q)", err, stderr)
			}
			if request != tc.request || !strings.Contains(body, `"secret":",\n"`) {
				t.Errorf("sent %s %s", request, body)
			}
		})
	}
}
