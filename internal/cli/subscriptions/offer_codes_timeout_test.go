package subscriptions

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestSubscriptionsOfferCodesListPaginateRequestTimeout(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_TIMEOUT_SECONDS", "")

	for _, timeout := range []string{"", "30s"} {
		t.Run("ASC_TIMEOUT="+timeout, func(t *testing.T) {
			t.Setenv("ASC_TIMEOUT", timeout)

			requests := 0
			client := newPricesDeleteTestClient(t, func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptions/1234567890/offerCodes" {
					return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
				}
				requests++
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(16 * time.Second):
				}

				body := `{"data":[{"type":"subscriptionOfferCodes","id":"offer-1"}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/subscriptions/1234567890/offerCodes?cursor=next"}}`
				if req.URL.Query().Get("cursor") == "next" {
					body = `{"data":[{"type":"subscriptionOfferCodes","id":"offer-2"}]}`
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    req,
				}, nil
			})

			synctest.Test(t, func(t *testing.T) {
				var out bytes.Buffer
				d := shared.DefaultDeps()
				d.IO = &shared.IO{Out: &out, ErrOut: &bytes.Buffer{}}
				d.Client = func() (*asc.Client, error) { return client, nil }

				cmd := newSubscriptionsOfferCodesListCommand(d)
				err := cmd.ParseAndRun(t.Context(), []string{
					"--subscription-id", "1234567890",
					"--paginate",
					"--output", "json",
				})
				if timeout != "" {
					if !errors.Is(err, context.DeadlineExceeded) || out.Len() != 0 {
						t.Fatalf("expected command timeout without partial output, got %v, %q", err, out.String())
					}
					return
				}
				if err != nil {
					t.Fatalf("expected both pages, got error: %v", err)
				}
				if requests != 2 {
					t.Fatalf("expected 2 requests, got %d", requests)
				}
				if !strings.Contains(out.String(), `"id":"offer-1"`) || !strings.Contains(out.String(), `"id":"offer-2"`) {
					t.Fatalf("expected both pages in output, got %q", out.String())
				}
			})
		})
	}
}
