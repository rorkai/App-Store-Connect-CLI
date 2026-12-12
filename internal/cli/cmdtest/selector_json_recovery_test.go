package cmdtest

import (
	"encoding/json"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestRawAPIJSONRecoveryBeforeRequests(t *testing.T) {
	const value = "private-fixture-input"
	for _, test := range []struct {
		name string
		args []string
		want []string
	}{
		{"fields", []string{"GET", "/v1/apps", "--fields", value}, []string{"--query", "fields[TYPE]"}},
		{"include", []string{"GET", "/v1/apps", "--include", value}, []string{"--query", "include=RELATIONSHIP"}},
		{"build runs", []string{"GET", "/v1/ciBuildRuns", "--query", "filter[workflow]=" + value}, []string{"GET /v1/ciProducts/PRODUCT_ID/buildRuns", "GET /v1/ciWorkflows/WORKFLOW_ID/buildRuns"}},
		{"confirmation", []string{"POST", "/v1/betaGroups", "--body", `{"data":{"type":"betaGroups","attributes":{"name":"private-fixture-input"}}}`}, []string{"--confirm", "intentionally"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := append([]string{"--error-format", "json", "api"}, test.args...)
			stdout, stderr, code := runWithDeps(t, func() (*asc.Client, error) {
				t.Fatal("invalid input must stop before creating an API client")
				return nil, nil
			}, args...)
			checkSelectorRecovery(t, stdout, stderr, code, rootcmd.ExitUsage, test.want, []string{value})
		})
	}
}

func checkSelectorRecovery(t *testing.T, stdout, stderr string, code, wantCode int, want, private []string) {
	t.Helper()
	if code != wantCode || stdout != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	var envelope struct {
		Version int `json:"schema_version"`
		Error   struct {
			ExitCode   int    `json:"exit_code"`
			Hint       string `json:"hint"`
			HTTPStatus int    `json:"http_status"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
		t.Fatalf("decode JSON error: %v, got %q", err, stderr)
	}
	if envelope.Version != 1 || envelope.Error.ExitCode != code || envelope.Error.HTTPStatus != 0 {
		t.Fatalf("unexpected error: %+v", envelope)
	}
	for _, token := range private {
		if strings.Contains(stderr, token) {
			t.Fatalf("JSON diagnostic exposed private data: %s", stderr)
		}
	}
	for _, token := range want {
		if !strings.Contains(envelope.Error.Hint, token) {
			t.Errorf("hint %q missing %q", envelope.Error.Hint, token)
		}
	}
}
