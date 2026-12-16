package iap

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

type setupPriceScheduleRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn setupPriceScheduleRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestFindExistingIAPSetupPriceScheduleMatchesBase64PricePointID(t *testing.T) {
	pricePointID := base64.RawStdEncoding.EncodeToString([]byte(`{"s":"iap-1","t":"USA","p":"10035"}`))
	priceID := base64.RawStdEncoding.EncodeToString([]byte(`{"s":"iap-1","t":"USA","p":"10035","sd":0,"ed":0}`))

	httpClient := &http.Client{
		Transport: setupPriceScheduleRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			body := `{
				"data": {
					"type": "inAppPurchasePriceSchedules",
					"id": "sched-1",
					"relationships": {
						"baseTerritory": {"data": {"type": "territories", "id": "USA"}},
						"manualPrices": {"data": [{"type": "inAppPurchasePrices", "id": "` + priceID + `"}]}
					}
				},
				"included": [
					{
						"type": "inAppPurchasePrices",
						"id": "` + priceID + `",
						"attributes": {"startDate": "2026-04-01", "manual": true},
						"relationships": {
							"territory": {"data": {"type": "territories", "id": "USA"}}
						}
					}
				]
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    req,
			}, nil
		}),
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey() error = %v", err)
	}
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	client, err := asc.NewClientWithHTTPClient("KEY123", "ISS456", keyPath, httpClient)
	if err != nil {
		t.Fatalf("NewClientWithHTTPClient() error = %v", err)
	}

	scheduleID, matches, err := findExistingIAPSetupPriceSchedule(context.Background(), client, "iap-1", pricePointID, iapSetupOptions{
		BaseTerritory: "USA",
		StartDate:     "2026-04-01",
	})
	if err != nil {
		t.Fatalf("findExistingIAPSetupPriceSchedule() error = %v", err)
	}
	if scheduleID != "sched-1" || !matches {
		t.Fatalf("findExistingIAPSetupPriceSchedule() = (%q, %v), want (sched-1, true)", scheduleID, matches)
	}
}
