package cmdtest

import (
	"encoding/json"
	"strings"
	"testing"
)

func checkStateRecoveryHint(t *testing.T, stderr string, code, status int, want, private []string) {
	t.Helper()
	var envelope struct {
		Error struct {
			ExitCode   int    `json:"exit_code"`
			HTTPStatus int    `json:"http_status"`
			Hint       string `json:"hint"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
		t.Fatalf("decode JSON error: %v, got %q", err, stderr)
	}
	if envelope.Error.ExitCode != code || envelope.Error.HTTPStatus != status {
		t.Fatalf("unexpected JSON error: %+v", envelope.Error)
	}
	for _, token := range want {
		if !strings.Contains(envelope.Error.Hint, token) {
			t.Errorf("hint %q missing %q", envelope.Error.Hint, token)
		}
	}
	for _, token := range private {
		if strings.Contains(stderr, token) {
			t.Fatalf("JSON error exposed private data: %s", stderr)
		}
	}
}
