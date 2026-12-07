package cmd

import (
	"bytes"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestRunWithDepsKeychainInteractionSuppression(t *testing.T) {
	prev := suppressKeychainInteractionFn
	t.Cleanup(func() { suppressKeychainInteractionFn = prev })

	tests := []struct {
		name           string
		args           []string
		stdinTTY       bool
		stderrTTY      bool
		wantSuppressed int
		wantRestored   int
	}{
		{
			name:           "help skips interaction suppression",
			args:           []string{"auth", "--help"},
			stdinTTY:       false,
			stderrTTY:      false,
			wantSuppressed: 0,
			wantRestored:   0,
		},
		{
			name:           "non-tty command suppresses and restores",
			args:           []string{"auth", "status", "--output", "json"},
			stdinTTY:       false,
			stderrTTY:      false,
			wantSuppressed: 1,
			wantRestored:   1,
		},
		{
			name:           "piped output from tty stdin stays interactive",
			args:           []string{"auth", "status", "--output", "json"},
			stdinTTY:       true,
			stderrTTY:      false,
			wantSuppressed: 0,
			wantRestored:   0,
		},
		{
			name:           "piped input with tty stderr stays interactive",
			args:           []string{"auth", "status", "--output", "json"},
			stdinTTY:       false,
			stderrTTY:      true,
			wantSuppressed: 0,
			wantRestored:   0,
		},
		{
			name:           "full tty stays interactive",
			args:           []string{"auth", "status", "--output", "json"},
			stdinTTY:       true,
			stderrTTY:      true,
			wantSuppressed: 0,
			wantRestored:   0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			suppressed, restored := 0, 0
			suppressKeychainInteractionFn = func() func() {
				suppressed++
				return func() { restored++ }
			}

			d := shared.DefaultDeps()
			d.IO = &shared.IO{
				In:        &bytes.Buffer{},
				Out:       &bytes.Buffer{},
				ErrOut:    &bytes.Buffer{},
				StdinTTY:  tc.stdinTTY,
				StderrTTY: tc.stderrTTY,
			}

			_ = RunWithDeps(tc.args, "test", d)
			if suppressed != tc.wantSuppressed || restored != tc.wantRestored {
				t.Fatalf("suppressed=%d restored=%d, want %d/%d",
					suppressed, restored, tc.wantSuppressed, tc.wantRestored)
			}
		})
	}
}
