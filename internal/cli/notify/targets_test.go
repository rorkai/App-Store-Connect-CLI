package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// rewriteTransport sends every request to server while the command keeps the
// real provider URL, so host validation runs unchanged.
type rewriteTransport struct{ server *url.URL }

func (t rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme = t.server.Scheme
	r.URL.Host = t.server.Host
	return http.DefaultTransport.RoundTrip(r)
}

const (
	targetSecret = "asc-red-sentinel-target-7c21e0"
	headerSecret = "asc-red-sentinel-header-52d9aa"
)

type targetCase struct {
	name    string
	envVar  string
	newCmd  func(*shared.Deps) *ffcli.Command
	webhook string
	status  int
	args    []string
	want    string
	label   string
}

func targetCases() []targetCase {
	return []targetCase{
		{
			name:    "discord",
			envVar:  discordWebhookEnvVar,
			newCmd:  newDiscordCommand,
			webhook: "https://discord.com/api/webhooks/123/" + targetSecret + "?thread_id=9",
			status:  http.StatusNoContent,
			want:    `{"content":"Review approved","allowed_mentions":{"parse":[]}}`,
			label:   "Discord",
		},
		{
			name:    "teams",
			envVar:  teamsWebhookEnvVar,
			newCmd:  newTeamsCommand,
			webhook: "https://prod-01.westus.logic.azure.com/workflows/abc/triggers/manual/paths/invoke?api-version=2016-06-01&sig=" + targetSecret,
			status:  http.StatusAccepted,
			want:    `{"type":"message","attachments":[{"contentType":"application/vnd.microsoft.card.adaptive","content":{"$schema":"http://adaptivecards.io/schemas/adaptive-card.json","type":"AdaptiveCard","version":"1.4","body":[{"type":"TextBlock","text":"Review approved","wrap":true}]}}]}`,
			label:   "Teams",
		},
		{
			name:    "webhook",
			envVar:  genericWebhookEnvVar,
			newCmd:  newWebhookCommand,
			webhook: "https://hooks.example.com/asc/" + targetSecret,
			status:  http.StatusOK,
			args:    []string{"--header", "Authorization: Bearer " + headerSecret, "--header", "X-Source: asc"},
			want:    `{"message":"Review approved"}`,
			label:   "webhook",
		},
	}
}

func runTargetCommand(t *testing.T, tc targetCase, handler http.HandlerFunc) (string, error) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	serverURL, _ := url.Parse(server.URL)

	t.Setenv(tc.envVar, "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	d, stderr := newNotifyTestDeps(rewriteTransport{server: serverURL})
	cmd := tc.newCmd(d)
	cmd.FlagSet.SetOutput(io.Discard)
	args := append([]string{"--webhook", tc.webhook, "--message", "Review approved"}, tc.args...)
	if err := cmd.Parse(args); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	err := cmd.Run(context.Background())
	return stderr.String(), err
}

func TestNotifyTargetsPostProviderPayload(t *testing.T) {
	for _, tc := range targetCases() {
		t.Run(tc.name, func(t *testing.T) {
			var requests int
			stderr, err := runTargetCommand(t, tc, func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.Method != http.MethodPost {
					t.Errorf("method = %s, want POST", r.Method)
				}
				if got := r.Header.Get("Content-Type"); got != "application/json" {
					t.Errorf("Content-Type = %q", got)
				}
				if tc.name == "webhook" {
					if got := r.Header.Get("Authorization"); got != "Bearer "+headerSecret {
						t.Errorf("Authorization = %q", got)
					}
					if got := r.Header.Get("X-Source"); got != "asc" {
						t.Errorf("X-Source = %q", got)
					}
				}
				body, _ := io.ReadAll(r.Body)
				var got, want any
				if err := json.Unmarshal(body, &got); err != nil {
					t.Errorf("unmarshal body %q: %v", body, err)
				}
				_ = json.Unmarshal([]byte(tc.want), &want)
				if !reflect.DeepEqual(got, want) {
					t.Errorf("body = %s, want %s", body, tc.want)
				}
				w.WriteHeader(tc.status)
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if requests != 1 {
				t.Fatalf("requests = %d, want 1", requests)
			}
			if want := "Message sent to " + tc.label + " successfully\n"; stderr != want {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
		})
	}
}

func TestNotifyTargetsRedactWebhookSecretsFromErrors(t *testing.T) {
	for _, tc := range targetCases() {
		t.Run(tc.name, func(t *testing.T) {
			stderr, err := runTargetCommand(t, tc, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, "bad request for "+r.URL.String()+" token="+strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			})
			if err == nil {
				t.Fatal("expected an error for a 400 response")
			}
			if !strings.Contains(err.Error(), "notify "+tc.name+": unexpected response 400") {
				t.Fatalf("error = %q", err.Error())
			}
			if leaked := err.Error() + stderr; strings.Contains(leaked, targetSecret) || strings.Contains(leaked, headerSecret) {
				t.Fatalf("webhook secret leaked: err=%q stderr=%q", err.Error(), stderr)
			}
		})
	}
}

func TestNotifyTargetsValidateWebhook(t *testing.T) {
	tests := []struct {
		name    string
		newCmd  func(*shared.Deps) *ffcli.Command
		args    []string
		wantErr string
	}{
		{name: "discord missing webhook", newCmd: newDiscordCommand, args: []string{"--message", "hi"}, wantErr: "Error: --webhook is required or set ASC_DISCORD_WEBHOOK env var\n"},
		{name: "discord wrong host", newCmd: newDiscordCommand, args: []string{"--webhook", "https://example.com/api/webhooks/1/" + targetSecret, "--message", "hi"}, wantErr: "Error: --webhook must be a Discord webhook URL (https://discord.com/api/webhooks/...)\n"},
		{name: "teams plain http", newCmd: newTeamsCommand, args: []string{"--webhook", "http://example.com/" + targetSecret, "--message", "hi"}, wantErr: "Error: --webhook must use https\n"},
		{name: "webhook missing message", newCmd: newWebhookCommand, args: []string{"--webhook", "https://example.com/hook"}, wantErr: "Error: --message is required\n"},
		{name: "webhook bad header", newCmd: newWebhookCommand, args: []string{"--webhook", "https://example.com/hook", "--message", "hi", "--header", "NoColon"}, wantErr: "Error: --header must be in 'Key: Value' format\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, env := range []string{discordWebhookEnvVar, teamsWebhookEnvVar, genericWebhookEnvVar} {
				t.Setenv(env, "")
			}
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			d, stderr := newNotifyTestDeps(http.DefaultTransport)
			cmd := test.newCmd(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse(test.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			err := cmd.Run(context.Background())
			if shared.ClassifyUsageError(err) == "" {
				t.Fatalf("error = %v, want usage error", err)
			}
			if stderr.String() != test.wantErr {
				t.Fatalf("stderr = %q, want %q", stderr.String(), test.wantErr)
			}
		})
	}
}
