package workflow

import (
	"bytes"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func FuzzInterpolateCommand(f *testing.F) {
	f.Add(uint8(0), "plain")
	f.Add(uint8(1), "a'; touch /tmp/pwn; echo 'b")
	f.Add(uint8(2), `a"$(touch /tmp/pwn)`+"`id`")
	f.Add(uint8(3), "line1\nEOF\ntouch /tmp/pwn")
	f.Add(uint8(4), "line1\nEOF\ntouch /tmp/pwn")
	f.Add(uint8(5), "comment\ntouch /tmp/pwn")

	templates := []string{
		"printf '%s' ${steps.s.out}",
		"printf '%s' '${steps.s.out}'",
		`printf '%s' "${steps.s.out}"`,
		"cat <<'EOF'\n${steps.s.out}\nEOF",
		"cat <<EOF\n${steps.s.out}\nEOF",
		"# ${steps.s.out}\necho ok",
	}

	f.Fuzz(func(t *testing.T, kind uint8, val string) {
		tmpl := templates[int(kind)%len(templates)]
		outputs := map[string]map[string]string{"s": {"out": val}}

		rendered, err := interpolateCommand(tmpl, outputs)
		switch int(kind) % len(templates) {
		case 3:
			if err == nil {
				body := strings.TrimPrefix(rendered, "cat <<'EOF'\n")
				body = strings.TrimSuffix(body, "\nEOF")
				for _, line := range strings.Split(body, "\n") {
					if line == "EOF" {
						t.Fatalf("quoted heredoc produced early closing delimiter line for %q -> %q", val, rendered)
					}
				}
			}
		case 4:
			if err == nil {
				t.Fatalf("unquoted heredoc unexpectedly succeeded for %q -> %q", val, rendered)
			}
		case 5:
			if strings.Contains(val, "\n") && err == nil {
				t.Fatalf("shell comment accepted multi-line value %q -> %q", val, rendered)
			}
		}

		if _, missErr := interpolateCommand(tmpl, map[string]map[string]string{}); missErr == nil {
			t.Fatalf("expected error for missing step output on %q", tmpl)
		}
	})
}

func TestInterpolateCommandShellCanaryOracle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh oracle")
	}
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skip("/bin/sh unavailable")
	}

	tmpDir := t.TempDir()
	canary := filepath.Join(tmpDir, "pwned")
	rng := rand.New(rand.NewPCG(77, 88))
	fragments := []string{
		"hello", " ", "\t", "\n", ";", "|", "&", "&&", "||",
		"'", `"`, "`", "$", "$(", ")", "${x}", "\\", "#", "EOF",
		"touch " + canary, "$(touch " + canary + ")", "`touch " + canary + "`",
		"'; touch " + canary + "; '", `"; touch ` + canary + `; "`,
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

	for range 30 {
		var b strings.Builder
		parts := 1 + rng.IntN(5)
		for range parts {
			b.WriteString(fragments[rng.IntN(len(fragments))])
		}
		val := b.String()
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
