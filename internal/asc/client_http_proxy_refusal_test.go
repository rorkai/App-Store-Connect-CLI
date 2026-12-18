package asc

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

// An HTTPS proxy that refuses the tunnel to App Store Connect is reported as a
// proxy refusal naming the target host, not as a bare "Forbidden" that reads
// like an App Store Connect permission error, and the refusal is not retried.
func TestClientDo_ReportsProxyRefusal(t *testing.T) {
	setFastRetryEnv(t, "3")
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connects.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := newDefaultHTTPClient(5 * time.Second)
	httpClient.Transport.(*http.Transport).Proxy = http.ProxyURL(proxyURL)
	client := newMutationRetryTestClient(t, httpClient)

	_, err = client.do(context.Background(), http.MethodGet, "https://api.appstoreconnect.apple.com/v1/apps", nil)

	refused, ok := errors.AsType[*ProxyRefusedError](err)
	if !ok || refused.Target != "api.appstoreconnect.apple.com:443" || refused.StatusCode != http.StatusForbidden || connects.Load() != 1 {
		t.Fatalf("do() err = %v (%T), proxy CONNECTs = %d, want one refused tunnel to api.appstoreconnect.apple.com:443", err, err, connects.Load())
	}
}
