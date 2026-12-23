package cmdtest

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestRoutingCoverageWarnsAboutDeprecationAndStillRuns(t *testing.T) {
	setupAuth(t)
	client := newAppEventsTestClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		status, body := http.StatusOK, `{"data":{"type":"routingAppCoverages","id":"cov-1","attributes":{}}}`
		if req.Method == http.MethodDelete {
			status, body = http.StatusNoContent, ""
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
	}))

	for _, args := range [][]string{
		{"routing-coverage", "view", "--version-id", "ver-1", "--output", "json"},
		{"routing-coverage", "info", "--id", "cov-1", "--output", "json"},
		{"routing-coverage", "delete", "--id", "cov-1", "--confirm", "--output", "json"},
	} {
		stdout, stderr, err := runRootWithDeps(t, func() (*asc.Client, error) { return client, nil }, args...)
		if err != nil {
			t.Fatalf("%v: run error: %v", args, err)
		}
		if !strings.Contains(stdout, `"cov-1"`) || strings.Contains(stdout, "deprecated") {
			t.Errorf("%v: stdout = %q, want the unchanged result", args, stdout)
		}
		if !strings.Contains(stderr, "Warning: Apple deprecated geographic coverage files") {
			t.Errorf("%v: stderr = %q, want the deprecation warning", args, stderr)
		}
	}
}
