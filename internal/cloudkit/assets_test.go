package cloudkit

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestAssetTransportErrorsOmitSignedQuery(t *testing.T) {
	const signedURL = "https://127.0.0.1:1/upload/abc?X-Signature=SECRETSIG"
	tests := map[string]func() error{
		"upload": func() error {
			_, err := putAssetBytes(context.Background(), &http.Client{Transport: http.DefaultTransport}, signedURL, strings.NewReader("x"), 1)
			return err
		},
		"download": func() error {
			_, err := DownloadAsset(context.Background(), http.DefaultTransport, signedURL)
			return err
		},
	}
	for name, run := range tests {
		t.Run(name, func(t *testing.T) {
			err := run()
			if err == nil {
				t.Fatal("expected a dial failure")
			}
			if strings.Contains(err.Error(), "SECRETSIG") || strings.Contains(err.Error(), "X-Signature") {
				t.Fatalf("error leaks the signed query: %v", err)
			}
			if !strings.Contains(err.Error(), "https://127.0.0.1:1/upload/abc") {
				t.Fatalf("error = %v, want the URL without its query", err)
			}
		})
	}
}

func TestDownloadAssetRefusesRedirectAwayFromHTTPS(t *testing.T) {
	var requested []string
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requested = append(requested, req.URL.String())
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"http://cdn.example.com/asset"}}, Body: http.NoBody, Request: req}, nil
	})
	if _, err := DownloadAsset(context.Background(), transport, "https://cvws.icloud-content.com/asset"); err == nil {
		t.Fatal("DownloadAsset followed a redirect to http")
	}
	if len(requested) != 1 {
		t.Fatalf("requests = %v, want only the https one", requested)
	}
}
