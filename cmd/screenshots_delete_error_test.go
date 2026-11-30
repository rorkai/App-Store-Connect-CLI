package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestRunScreenshotDeleteNotFoundGuidance(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/appScreenshots/fixture-missing" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"errors":[{"code":"NOT_FOUND","detail":"fixture-private-detail"}]}`)
	}))
	defer server.Close()
	client := newHTTPStatusTestClient(t, server.URL)
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			before := requests.Load()
			deps := shared.DefaultDeps()
			deps.Client = func() (*asc.Client, error) { return client, nil }
			var stdout, stderr bytes.Buffer
			deps.IO.Out, deps.IO.ErrOut = &stdout, &stderr
			args := []string{"--error-format", format, "screenshots", "delete", "--id", "fixture-missing", "--confirm", "--prune-library"}
			if got := RunWithDeps(args, "test-version", deps); got != ExitNotFound || stdout.Len() != 0 || requests.Load()-before != 1 {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q, API calls = %d", got, stdout.String(), stderr.String(), requests.Load()-before)
			}
			guidance := stderr.String()
			if format == "json" {
				var envelope struct {
					Error jsonError `json:"error"`
				}
				if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
					t.Fatalf("decode stderr %q: %v", stderr.String(), err)
				}
				if envelope.Error.Type != "resource_not_found" || envelope.Error.ExitCode != ExitNotFound || envelope.Error.HTTPStatus != http.StatusNotFound {
					t.Fatalf("unexpected error envelope: %s", stderr.String())
				}
				if strings.Contains(guidance, "fixture-missing") || strings.Contains(guidance, "fixture-private-detail") {
					t.Fatalf("JSON stderr contains resource or provider details: %s", guidance)
				}
				guidance = envelope.Error.Hint
			}
			if !strings.Contains(guidance, "asc product-pages custom-pages localizations screenshot-sets list") || !strings.Contains(guidance, "asc product-pages experiments treatments localizations screenshot-sets list") || !strings.Contains(guidance, "asc screenshots list --version-localization LOCALIZATION_ID") || !strings.Contains(guidance, "asc screenshots list --set-id SET_ID --paginate --output json") || !strings.Contains(guidance, "Verify the screenshot ID from the matching set") {
				t.Fatalf("missing current screenshot ID guidance: %s", guidance)
			}
		})
	}
}
