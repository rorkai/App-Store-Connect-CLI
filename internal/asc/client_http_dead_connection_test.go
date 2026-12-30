package asc

import (
	"context"
	"errors"
	"net"
	"net/http"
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

// A connection attempt without an answer gets a second one beside it. The first
// is never cut short, so a slow connection still succeeds, and when neither
// attempt connects the first one's own error comes back at its own time.
func TestClientDo_ConnectsAgainWhenFirstAttemptIsUnanswered(t *testing.T) {
	const never = time.Hour
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	for _, tc := range []struct {
		name          string
		method        string
		first, second time.Duration
		firstErr      error
		limit, want   time.Duration
		wantErr       error
		wantDials     int32
	}{
		{"fast connection", http.MethodGet, time.Second, never, nil, 30 * time.Second, time.Second, nil, 1},
		{"read, first unanswered", http.MethodGet, never, time.Second, nil, 30 * time.Second, 11 * time.Second, nil, 2},
		{"write, first unanswered", http.MethodPost, never, time.Second, nil, 30 * time.Second, 11 * time.Second, nil, 2},
		{"slow connection, second unanswered", http.MethodGet, 29 * time.Second, never, nil, 30 * time.Second, 29 * time.Second, nil, 2},
		{"every connection takes 25 seconds", http.MethodPost, 25 * time.Second, 25 * time.Second, nil, 30 * time.Second, 25 * time.Second, nil, 2},
		{"first refused late", http.MethodPost, 12 * time.Second, never, refused, 30 * time.Second, 12 * time.Second, refused, 2},
		{"no answer at all", http.MethodGet, never, never, nil, 30 * time.Second, 30 * time.Second, context.DeadlineExceeded, 2},
		{"short limit", http.MethodGet, never, never, nil, 5 * time.Second, 5 * time.Second, context.DeadlineExceeded, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setFastRetryEnv(t, "0")
			original := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = original })
			synctest.Test(t, func(t *testing.T) {
				server := asctest.StartSlowPeerServer(`{"data":[]}`, time.Nanosecond)
				var dials, unclosed atomic.Int32
				http.DefaultTransport = &http.Transport{
					Protocols: asctest.UnencryptedHTTP2Only(),
					DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
						delay, err := tc.first, tc.firstErr
						if dials.Add(1) == 2 {
							delay, err = tc.second, nil
						}
						select {
						case <-time.After(delay):
						case <-ctx.Done():
							return nil, ctx.Err()
						}
						if err != nil {
							return nil, err
						}
						conn, err := server.Dial(ctx, network, address)
						if err != nil {
							return nil, err
						}
						unclosed.Add(1)
						return &countedConn{Conn: conn, open: &unclosed}, nil
					},
				}
				httpClient := newDefaultHTTPClient(tc.limit)
				client := newMutationRetryTestClient(t, httpClient)
				ctx, cancel := context.WithTimeout(context.Background(), tc.limit)
				start := time.Now()
				_, err := client.do(ctx, tc.method, "http://asc.test/v1/apps", nil)
				elapsed := time.Since(start)
				cancel()
				httpClient.CloseIdleConnections()
				synctest.Wait()
				server.Close()

				if (err == nil) != (tc.wantErr == nil) || !errors.Is(err, tc.wantErr) {
					t.Errorf("do() error = %v, want %v", err, tc.wantErr)
				}
				if elapsed.Round(time.Second) != tc.want || dials.Load() != tc.wantDials || unclosed.Load() != 0 {
					t.Errorf("took %s with %d attempts and left %d connections open, want %s, %d and 0", elapsed, dials.Load(), unclosed.Load(), tc.want, tc.wantDials)
				}
			})
		})
	}
}

type countedConn struct {
	net.Conn
	open *atomic.Int32
	once atomic.Bool
}

func (c *countedConn) Close() error {
	if c.once.CompareAndSwap(false, true) {
		c.open.Add(-1)
	}
	return c.Conn.Close()
}
