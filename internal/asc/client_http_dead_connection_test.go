package asc

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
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

// A read whose connection attempt gets no answer is retried on a new one
// within the request's time limit. A write is not, and neither failure is
// reported as the request running out of time.
func TestClientDo_RetriesReadWhenConnectingGetsNoAnswer(t *testing.T) {
	for _, tc := range []struct {
		name, method string
		answered     bool
		wantDials    int32
	}{
		{"read", http.MethodGet, true, 2},
		{"read never answered", http.MethodGet, false, 2},
		{"write", http.MethodPost, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setFastRetryEnv(t, "3")
			original := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = original })
			synctest.Test(t, func(t *testing.T) {
				server := asctest.StartSlowPeerServer(`{"data":[]}`, time.Nanosecond)
				var dials atomic.Int32
				base := &http.Transport{Protocols: asctest.UnencryptedHTTP2Only()}
				base.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
					if dials.Add(1) == 1 || !tc.answered {
						<-ctx.Done()
						return nil, &net.OpError{Op: "dial", Net: network, Err: ctx.Err()}
					}
					return server.Dial(ctx, network, address)
				}
				http.DefaultTransport = base
				httpClient := newDefaultHTTPClient(30 * time.Second)
				client := newMutationRetryTestClient(t, httpClient)

				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				start := time.Now()
				_, err := client.do(ctx, tc.method, "http://asc.test/v1/apps", nil)
				elapsed := time.Since(start)
				cancel()
				httpClient.CloseIdleConnections()
				server.Close()
				time.Sleep(connectTimeout)

				succeeds := tc.answered && tc.method == http.MethodGet
				if (err == nil) != succeeds || dials.Load() != tc.wantDials || elapsed > 30*time.Second {
					t.Fatalf("do() err=%v after %s and %d connection attempts, want success=%t after %d", err, elapsed, dials.Load(), succeeds, tc.wantDials)
				}
				if err != nil && (!strings.Contains(err.Error(), "dial tcp") && !strings.Contains(err.Error(), "timed out while connecting")) {
					t.Fatalf("do() error = %v, want the connection named as the cause", err)
				}
			})
		})
	}
}
