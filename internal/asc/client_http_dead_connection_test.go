package asc

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// A read sent on an HTTP/2 connection that stopped answering is retried on a
// new connection instead of waiting out its deadline, while a slow answer on a
// healthy connection is still waited for.
func TestClientDo_RetriesReadOnDeadConnection(t *testing.T) {
	for _, tc := range []struct {
		name         string
		start        func(body string) *asctest.PeerServer
		wantRequests int32
	}{
		{name: "peer vanished", start: asctest.StartDeadPeerServer, wantRequests: 2},
		{name: "slow peer", start: func(body string) *asctest.PeerServer {
			return asctest.StartSlowPeerServer(body, 22*time.Second)
		}, wantRequests: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setFastRetryEnv(t, "3")
			synctest.Test(t, func(t *testing.T) {
				server := tc.start(`{"data":[]}`)
				httpClient := newDefaultHTTPClient(30 * time.Second)
				transport := httpClient.Transport.(*http.Transport)
				transport.Proxy = nil
				transport.Protocols = asctest.UnencryptedHTTP2Only()
				transport.DialContext = server.Dial
				client := newMutationRetryTestClient(t, httpClient)

				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				body, err := client.do(ctx, http.MethodGet, "http://asc.test/v1/apps", nil)
				cancel()
				transport.CloseIdleConnections()
				server.Close()

				if err != nil || string(body) != `{"data":[]}` || server.Requests() != tc.wantRequests {
					t.Fatalf("do() body=%q err=%v requests=%d, want success after %d requests", body, err, server.Requests(), tc.wantRequests)
				}
			})
		})
	}
}
