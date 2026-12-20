package cmdtest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	webcmd "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestWebSandboxCreateNamesTheStepAppleRefused(t *testing.T) {
	tests := []struct {
		name       string
		refuse     int // 1-based request Apple answers with 400
		wantStderr []string
	}{
		{
			name:       "name and email",
			refuse:     1,
			wantStderr: []string{"Apple refused the tester's name or email", "already belong to an Apple Account", "asc sandbox list --email EMAIL", "Do not retry the same values unchanged"},
		},
		{
			name:       "password",
			refuse:     2,
			wantStderr: []string{"Apple refused the password", "Apple's password rules", "Do not retry the same values unchanged"},
		},
		{
			name:       "create",
			refuse:     3,
			wantStderr: []string{"Apple refused the create request", "--territory", "asc sandbox list --email EMAIL", "Do not retry the same values unchanged"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			// docs/openapi/web/latest.json: success reads no body fields and an
			// error is read by its status code only.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if requests == tt.refuse {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(server.Close)

			restoreSession := webcmd.SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
				return &webcore.AuthSession{Client: &http.Client{Transport: serverRoundTripper(t, server)}}, "cache", nil
			})
			t.Cleanup(restoreSession)

			stdout, stderr, code := runWithDeps(t, nil, "web", "sandbox", "create",
				"--first-name", "Jane", "--last-name", "Tester", "--email", "jane@example.com",
				"--password", "Passwordtest1", "--territory", "USA")
			if code != cmd.ExitHTTPBadRequest {
				t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", code, cmd.ExitHTTPBadRequest, stdout, stderr)
			}
			if requests != tt.refuse {
				t.Fatalf("requests = %d, want %d: the flow must stop at the refused step", requests, tt.refuse)
			}
			for _, want := range tt.wantStderr {
				if !strings.Contains(stderr, want) {
					t.Fatalf("expected stderr to contain %q, got %q", want, stderr)
				}
			}
		})
	}
}
