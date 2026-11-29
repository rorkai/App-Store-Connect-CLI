package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

func checkCatalogRunnerHint(t *testing.T, stdout, stderr string, code, status int, kind string, want, private []string) {
	t.Helper()
	var envelope struct {
		Error jsonError `json:"error"`
	}
	if stdout != "" {
		t.Fatalf("unexpected stdout %q", stdout)
	}
	if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
		t.Fatalf("decode JSON %q: %v", stderr, err)
	}
	e := envelope.Error
	if e.ExitCode != code || e.HTTPStatus != status || e.Type != kind {
		t.Fatalf("unexpected error %+v", e)
	}
	for _, w := range want {
		if !strings.Contains(e.Hint, w) {
			t.Errorf("JSON hint %q is missing %q", e.Hint, w)
		}
	}
	for _, raw := range private {
		if strings.Contains(stderr, raw) {
			t.Errorf("JSON stderr contains private data: %q", stderr)
		}
	}
}
