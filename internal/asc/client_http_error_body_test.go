package asc

import (
	"context"
	"io"
	"net/http"
	"testing"
)

type countingBody struct {
	remaining int
	read      int
}

func (b *countingBody) Read(p []byte) (int, error) {
	if b.remaining == 0 {
		return 0, io.EOF
	}
	n := min(len(p), b.remaining)
	for i := range p[:n] {
		p[i] = 'x'
	}
	b.remaining -= n
	b.read += n
	return n, nil
}

func (b *countingBody) Close() error { return nil }

func TestErrorResponseBodyIsReadWithALimit(t *testing.T) {
	const size = 32 << 20
	var body *countingBody
	client := newMutationRetryTestClient(t, &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body = &countingBody{remaining: size}
		return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{}, Body: body, Request: req}, nil
	})})

	requests := map[string]func() error{
		"request": func() error {
			_, err := client.GetApp(context.Background(), "app-1")
			return err
		},
		"download": func() error {
			_, err := client.DownloadPerfPowerMetricsForBuild(context.Background(), "build-1")
			return err
		},
	}
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			body = nil
			if err := request(); err == nil {
				t.Fatal("expected the 403 response to fail")
			}
			if body == nil || body.read == 0 || body.read == size {
				t.Fatalf("body = %+v, want a bounded part of the %d-byte error body read", body, size)
			}
		})
	}
}
