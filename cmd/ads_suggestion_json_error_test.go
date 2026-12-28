package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestRunAdsSuggestionQueryJSONError(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_ADS_PROFILE", "")
	t.Setenv("ASC_ADS_ACCESS_TOKEN", "fixture-ads-token")
	t.Setenv("ASC_ADS_STRICT_AUTH", "")
	t.Setenv("ASC_READ_ONLY", "1")
	t.Setenv("DO_NOT_TRACK", "1")

	for _, tt := range []struct {
		kind        string
		searchField string
	}{
		{"categories", "category"},
		{"phrases", "phrase"},
		{"keywords", ""},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/v1/suggestions/"+tt.kind+"/query" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"code":"BAD_REQUEST","message":"private-provider-detail"}`))
			}))
			defer server.Close()
			target, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}

			d := shared.DefaultDeps()
			d.HTTPTransport = func() http.RoundTripper { return &rewriteHostTransport{target: target} }
			body := `{"filters":[{"field":"promotedObjectId","operator":"EQUALS","value":["123456"]},{"field":"promotedObjectType","operator":"EQUALS","value":["APPSTORE_APP"]}]}`
			if tt.searchField != "" {
				body = `{"filters":[{"field":"queryType","operator":"EQUALS","value":["SEARCH"]},{"field":"` + tt.searchField + `","operator":"LIKE","value":["fit"]}]}`
			}
			d.IO.In = strings.NewReader(body)
			var stdout, stderr bytes.Buffer
			d.IO.Out, d.IO.ErrOut = &stdout, &stderr
			args := []string{"--error-format=json", "ads", "suggestions", tt.kind, "find", "--file", "-", "--ad-account", "12345"}
			if got := RunWithDeps(args, "test-version", d); got != ExitHTTPBadRequest || stdout.Len() != 0 || requests.Load() != 1 {
				t.Fatalf("exit = %d, requests = %d, stdout = %q, stderr = %q", got, requests.Load(), stdout.String(), stderr.String())
			}
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
				t.Fatalf("decode stderr %q: %v", stderr.String(), err)
			}
			failure := envelope.Error
			if failure.Type != "request_failed" || failure.ExitCode != ExitHTTPBadRequest || failure.HTTPStatus != http.StatusBadRequest {
				t.Fatalf("unexpected JSON error: %+v", failure)
			}
			if strings.Contains(stderr.String(), "private-provider-detail") {
				t.Fatalf("provider detail leaked into JSON stderr: %s", stderr.String())
			}
			if tt.searchField == "" {
				if strings.Contains(failure.Hint, "queryType") {
					t.Fatalf("unexpected filter guidance: %q", failure.Hint)
				}
				return
			}
			for _, detail := range []string{"--file", "queryType EQUALS SUGGESTION", "promotedObjectId and promotedObjectType", "queryType EQUALS SEARCH", tt.searchField + " filter using IN or LIKE"} {
				if !strings.Contains(failure.Hint, detail) {
					t.Errorf("hint = %q, missing %q", failure.Hint, detail)
				}
			}
		})
	}
}
