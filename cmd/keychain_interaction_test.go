package cmd

import (
	"bytes"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestRunWithDepsKeychainInteractionSuppression(t *testing.T) {
	prev, prevSerialize, prevVisible, prevClear := suppressKeychainInteractionFn, serializeKeychainInteractionFn, keychainPromptVisibleFn, clearUnansweredKeychainFn
	t.Cleanup(func() {
		clearUnansweredKeychainFn = prevClear
		suppressKeychainInteractionFn = prev
		serializeKeychainInteractionFn = prevSerialize
		keychainPromptVisibleFn = prevVisible
	})

	tests := []struct {
		name           string
		args           []string
		stdinTTY       bool
		stderrTTY      bool
		env            map[string]string
		noDialog       bool
		wantSuppressed int
		wantSerialized int
		wantWait       time.Duration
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
			name:           "non-tty local command serializes prompts and restores",
			args:           []string{"auth", "status", "--output", "json"},
			wantSerialized: 1,
			wantWait:       2 * time.Minute,
			wantRestored:   1,
		},
		{
			name:           "non-tty command started by a coding agent waits 30s for approval",
			args:           []string{"auth", "status", "--output", "json"},
			env:            map[string]string{"CLAUDE_CODE_CHILD_SESSION": "1"},
			wantSerialized: 1,
			wantWait:       30 * time.Second,
			wantRestored:   1,
		},
		{
			name:           "non-tty CI command suppresses and restores",
			args:           []string{"auth", "status", "--output", "json"},
			env:            map[string]string{"CI": "true"},
			wantSuppressed: 1,
			wantRestored:   1,
		},
		{
			name:           "non-tty SSH command suppresses and restores",
			args:           []string{"auth", "status", "--output", "json"},
			env:            map[string]string{"SSH_CONNECTION": "10.0.0.1 50000 10.0.0.2 22"},
			wantSuppressed: 1,
			wantRestored:   1,
		},
		{
			name:           "non-tty command without a desktop session suppresses and restores",
			args:           []string{"auth", "status", "--output", "json"},
			noDialog:       true,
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
			for _, key := range []string{
				"CI", "GITHUB_ACTIONS", "GITLAB_CI", "CIRCLECI", "BUILDKITE", "BITRISE_IO", "TF_BUILD", "TRAVIS", "APPVEYOR", "TEAMCITY_VERSION", "JENKINS_URL", "SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY",
				"PI_CODING_AGENT", "OPENCODE", "CLAUDE_CODE_CHILD_SESSION", "CURSOR_AGENT", "CODEX_SHELL", "CODEX_THREAD_ID",
			} {
				t.Setenv(key, "")
			}
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			keychainPromptVisibleFn = func() bool { return !tc.noDialog }
			suppressed, serialized, restored := 0, 0, 0
			var wait time.Duration
			suppressKeychainInteractionFn = func() func() {
				suppressed++
				return func() { restored++ }
			}
			serializeKeychainInteractionFn = func(_ string, timeout time.Duration) func() {
				serialized++
				wait = timeout
				return func() { restored++ }
			}
			cleared, wantCleared := 0, 0
			clearUnansweredKeychainFn = func(string) { cleared++ }
			if tc.stdinTTY || tc.stderrTTY {
				wantCleared = 1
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
			if suppressed != tc.wantSuppressed || serialized != tc.wantSerialized || restored != tc.wantRestored {
				t.Fatalf("suppressed=%d serialized=%d restored=%d, want %d/%d/%d",
					suppressed, serialized, restored, tc.wantSuppressed, tc.wantSerialized, tc.wantRestored)
			}
			if wait != tc.wantWait {
				t.Fatalf("approval wait = %s, want %s", wait, tc.wantWait)
			}
			if cleared != wantCleared {
				t.Fatalf("unanswered-dialog hold cleared %d times, want %d: only a run with a terminal ends it", cleared, wantCleared)
			}
		})
	}
}
