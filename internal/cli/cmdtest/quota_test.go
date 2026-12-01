package cmdtest

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestQuotaRefreshRecordsBudgetFromResponseHeader(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps", "limit=1"), func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"data":[],"links":{}}`)),
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Rate-Limit": []string{"user-hour-lim:3600;user-hour-rem:3412;"},
			},
		}, nil
	})

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "quota", "--refresh", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v\nstderr=%s", err, stderr)
	}

	var result struct {
		Keys []struct {
			KeyID      string `json:"keyId"`
			Limit      int    `json:"limit"`
			Remaining  int    `json:"remaining"`
			ObservedAt string `json:"observedAt"`
			ResetsBy   string `json:"resetsBy"`
		} `json:"keys"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
	}
	if len(result.Keys) != 1 {
		t.Fatalf("expected one key, got %s", stdout)
	}
	key := result.Keys[0]
	if key.KeyID != "TEST_KEY" || key.Limit != 3600 || key.Remaining != 3412 {
		t.Fatalf("unexpected budget %+v", key)
	}
	observed, err := time.Parse(time.RFC3339, key.ObservedAt)
	if err != nil {
		t.Fatalf("parse observedAt: %v", err)
	}
	resetsBy, err := time.Parse(time.RFC3339, key.ResetsBy)
	if err != nil {
		t.Fatalf("parse resetsBy: %v", err)
	}
	if resetsBy.Sub(observed) != time.Hour {
		t.Fatalf("resetsBy %s is not one hour after observedAt %s", key.ResetsBy, key.ObservedAt)
	}

	// A later run reads the recorded budget without contacting Apple.
	stdout, stderr, err = runRootWithDeps(t, nil, "quota", "--output", "json")
	if err != nil {
		t.Fatalf("offline run error: %v\nstderr=%s", err, stderr)
	}
	if !strings.Contains(stdout, `"keyId":"TEST_KEY"`) || !strings.Contains(stdout, `"remaining":3412`) {
		t.Fatalf("expected recorded budget offline, got %s", stdout)
	}
}
