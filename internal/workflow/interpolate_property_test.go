package workflow

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestInterpolateCommandShellCanaryOracle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh oracle")
	}
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skip("/bin/sh unavailable")
	}

	canary := filepath.Join(t.TempDir(), "pwned")
	values := []string{
		"hello world",
		"a'; touch " + canary + "; echo 'b",
		`a"; touch ` + canary + `; echo "b`,
		"$(touch " + canary + ")",
		"`touch " + canary + "`",
		"${x}$HOME\\#",
		"line1\nEOF\ntouch " + canary,
		"a && touch " + canary + " || b | c &",
	}
	templates := []struct {
		name string
		tmpl string
	}{
		{"unquoted", "printf '%s' ${steps.s.out}"},
		{"single", "printf '%s' '${steps.s.out}'"},
		{"double", `printf '%s' "${steps.s.out}"`},
		{"quoted_heredoc", "sh <<'EOF'\nprintf '%s' ${steps.s.out}\nEOF"},
	}

	for _, val := range values {
		outputs := map[string]map[string]string{"s": {"out": val}}
		for _, tc := range templates {
			rendered, err := interpolateCommand(tc.tmpl, outputs)
			if err != nil {
				continue
			}
			cmd := exec.Command("/bin/sh", "-c", rendered)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if runErr := cmd.Run(); runErr != nil {
				t.Fatalf("%s: /bin/sh failed for val=%q rendered=%q: %v (stderr=%q)", tc.name, val, rendered, runErr, stderr.String())
			}
			if _, statErr := os.Stat(canary); statErr == nil {
				t.Fatalf("%s: shell injection executed canary for val=%q rendered=%q", tc.name, val, rendered)
			}
			if got := stdout.String(); got != val {
				t.Fatalf("%s: round-trip mismatch for val=%q\nrendered: %q\ngot:  %q\nwant: %q", tc.name, val, rendered, got, val)
			}
		}
	}
}
