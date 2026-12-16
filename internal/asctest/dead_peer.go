package asctest

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// PeerServer serves unencrypted HTTP/2 over in-memory connections and answers
// every request with body. Its first request either loses its peer or is slow.
type PeerServer struct {
	server   *http.Server
	listener *pipeListener
	release  chan struct{}
	requests atomic.Int32
}

type deadPeerConnKey struct{}

// StartDeadPeerServer starts a PeerServer whose connection that carries the
// first request then stops answering, like a peer that vanished. Point a
// transport at it with Dial and UnencryptedHTTP2Only, and Close it before the
// test ends.
func StartDeadPeerServer(body string) *PeerServer {
	return startPeerServer(body, 0)
}

// StartSlowPeerServer starts a PeerServer that answers its first request after
// delay over a connection that stays healthy. Call it inside synctest.Test so
// the delay runs on the fake clock.
func StartSlowPeerServer(body string, delay time.Duration) *PeerServer {
	return startPeerServer(body, delay)
}

func startPeerServer(body string, firstDelay time.Duration) *PeerServer {
	s := &PeerServer{
		listener: &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})},
		release:  make(chan struct{}),
	}
	s.server = &http.Server{
		Protocols: UnencryptedHTTP2Only(),
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			return context.WithValue(ctx, deadPeerConnKey{}, conn)
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if s.requests.Add(1) == 1 {
				if firstDelay > 0 {
					<-time.After(firstDelay)
				} else {
					req.Context().Value(deadPeerConnKey{}).(*blackholeConn).dead.Store(true)
					<-s.release
					return
				}
			}
			_, _ = io.WriteString(w, body)
		}),
	}
	go func() { _ = s.server.Serve(s.listener) }()
	return s
}

// Dial connects to the server; use it as a transport's DialContext.
func (s *PeerServer) Dial(context.Context, string, string) (net.Conn, error) {
	clientEnd, serverEnd := net.Pipe()
	select {
	case s.listener.conns <- &blackholeConn{Conn: serverEnd}:
		return clientEnd, nil
	case <-s.listener.done:
		return nil, net.ErrClosed
	}
}

// Requests reports how many requests reached the server.
func (s *PeerServer) Requests() int32 { return s.requests.Load() }

// Close stops the server and every connection it accepted.
func (s *PeerServer) Close() {
	close(s.release)
	_ = s.server.Close()
}

// UnencryptedHTTP2Only selects HTTP/2 without TLS, for http:// URLs.
func UnencryptedHTTP2Only() *http.Protocols {
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	return protocols
}

// blackholeConn, once dead, reads and drops everything the client sends and
// answers nothing.
type blackholeConn struct {
	net.Conn
	dead atomic.Bool
}

func (c *blackholeConn) Read(p []byte) (int, error) {
	for {
		n, err := c.Conn.Read(p)
		if err != nil || !c.dead.Load() {
			return n, err
		}
	}
}

func (c *blackholeConn) Write(p []byte) (int, error) {
	if c.dead.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }
