package cmdtest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// TestLocalFileFailuresNameTheirCause covers a --file the command cannot use:
// a script reading --error-format json must see what is wrong with the file.
func TestLocalFileFailuresNameTheirCause(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")
	malformed := filepath.Join(dir, "workflow.json")
	unreadable := filepath.Join(dir, "App.dmg")
	if err := os.WriteFile(malformed, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unreadable, []byte("fixture"), 0o000); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name, wantType, wantText string
		permissions              bool
		args                     []string
	}{
		{name: "notarization submit", wantType: "file_not_found", wantText: "no such file", args: []string{"notarization", "submit", "--file", missing + ".dmg"}},
		{name: "notarization validate", wantType: "file_permission_denied", wantText: "permission denied", permissions: true, args: []string{"notarization", "validate", "--file", unreadable}},
		{name: "workflows create", wantType: "file_not_found", wantText: "no such file", args: []string{"xcode-cloud", "workflows", "create", "--file", missing}},
		{name: "workflows update", wantType: "file_invalid_format", wantText: "invalid JSON", args: []string{"xcode-cloud", "workflows", "update", "--id", "WORKFLOW_ID", "--file", malformed}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if runtime.GOOS == "windows" || test.permissions && os.Geteuid() == 0 {
				t.Skip("needs POSIX file errors for a regular user")
			}
			_, stderr, _ := runWithDeps(t, nil, test.args...)
			if !strings.Contains(stderr, test.wantText) {
				t.Errorf("stderr %q does not contain %q", stderr, test.wantText)
			}
			stdout, stderr, code := runWithDeps(t, nil, append([]string{"--error-format", "json"}, test.args...)...)
			var envelope struct {
				Error struct {
					Type string `json:"type"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("stderr %q: %v", stderr, err)
			}
			if stdout != "" || code != cmd.ExitError || envelope.Error.Type != test.wantType {
				t.Errorf("exit %d, stdout %q, stderr %s, want type %s", code, stdout, stderr, test.wantType)
			}
		})
	}
}
