package cmdtest

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// Requests to services other than App Store Connect never answer. The command
// sets no deadline of its own, so the run ends only if each client bounds its
// requests, and each request must end at the request timeout.
func TestServiceRequestsEndAtTheRequestTimeoutWithoutACommandDeadline(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*testing.T)
		// answered lists requests that get an empty success instead of
		// hanging, such as the web session check before a Console call.
		answered map[string]bool
		args     []string
	}{
		{
			name: "cloudkit management",
			setup: func(t *testing.T) {
				isolateCloudKitEnv(t)
				t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
			},
			args: []string{"cloudkit", "containers", "list", "--output", "json"},
		},
		{
			name: "cloudkit console",
			setup: func(t *testing.T) {
				isolateCloudKitEnv(t)
				seedConsoleSession(t)
			},
			answered: map[string]bool{"GET /users/current/setup": true},
			args:     []string{"cloudkit", "admin", "team-members", "--container", "iCloud.com.example.app", "--team-id", "TEAM123", "--apple-id", consoleTestAppleID, "--output", "json"},
		},
		{
			name: "cloudkit console session probe",
			setup: func(t *testing.T) {
				isolateCloudKitEnv(t)
				seedConsoleSession(t)
				t.Setenv("ASC_WEB_APPLE_ID", consoleTestAppleID)
			},
			args: []string{"cloudkit", "auth", "status", "--output", "json"},
		},
		{
			name: "system status",
			args: []string{"system-status", "--output", "json"},
		},
		{
			name: "reviews ratings",
			args: []string{"reviews", "ratings", "--app", "123", "--output", "json"},
		},
		{
			name: "keywords rank",
			args: []string{"optimize", "keywords", "rank", "--app", "1234567890", "--keywords", "focus timer", "--output", "json"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ASC_TIMEOUT", "")
			t.Setenv("ASC_TIMEOUT_SECONDS", "")
			if tt.setup != nil {
				tt.setup(t)
			}

			var mu sync.Mutex
			var waits []time.Duration
			rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if tt.answered[req.Method+" "+req.URL.Path] {
					return cloudKitJSONResponse(http.StatusNoContent, ""), nil
				}
				start := time.Now()
				<-req.Context().Done()
				mu.Lock()
				waits = append(waits, time.Since(start))
				mu.Unlock()
				return nil, req.Context().Err()
			})
			swapConsoleDefaultTransport(t, rt)

			d, _, stderr := newTestDeps(t, nil)
			d.HTTPTransport = func() http.RoundTripper { return rt }
			d.Timeout = func(ctx context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) }

			runWithDepsOnFakeClock(t, d, "1.2.3", tt.args...)
			mu.Lock()
			defer mu.Unlock()
			if len(waits) == 0 {
				t.Fatalf("no request reached the service (stderr %q)", stderr.String())
			}
			for _, wait := range waits {
				if wait != asc.DefaultTimeout {
					t.Fatalf("stalled request ended after %v, want the %v request timeout", wait, asc.DefaultTimeout)
				}
			}
		})
	}
}
