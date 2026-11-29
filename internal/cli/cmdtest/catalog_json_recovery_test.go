package cmdtest

import (
	"encoding/json"
	"strings"
	"testing"
)

func checkCatalogCommandHint(t *testing.T, stdout, stderr string, code, status int, want string, private []string) {
	t.Helper()
	var envelope struct {
		Error struct {
			ExitCode   int    `json:"exit_code"`
			HTTPStatus int    `json:"http_status"`
			Hint       string `json:"hint"`
		} `json:"error"`
	}
	err := json.Unmarshal([]byte(stderr), &envelope)
	if stdout != "" || err != nil || envelope.Error.ExitCode != code || envelope.Error.HTTPStatus != status {
		t.Fatalf("stdout=%q, stderr=%q, decode error=%v", stdout, stderr, err)
	}
	if !strings.Contains(envelope.Error.Hint, want) {
		t.Errorf("JSON hint %q missing %q", envelope.Error.Hint, want)
	}
	for _, raw := range private {
		if strings.Contains(stderr, raw) {
			t.Errorf("JSON stderr contains private data: %q", stderr)
		}
	}
}
