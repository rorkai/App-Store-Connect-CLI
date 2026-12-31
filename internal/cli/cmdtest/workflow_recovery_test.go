package cmdtest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// TestWorkflowRun_ResumeCommandKeepsTheRunsProtectionAndVariables follows the
// printed command of a failed run: it must stay read-only and load the same
// variables, or it sends what the first run refused and skips the failed step.
func TestWorkflowRun_ResumeCommandKeepsTheRunsProtectionAndVariables(t *testing.T) {
	dir := t.TempDir()
	path := writeWorkflowJSON(t, dir, `{"workflows": {"ship": {"steps": ["true", {"if": "WF_SHIP", "run": "exit 7"}]}}}`)
	envA, envB := filepath.Join(dir, "a b.env"), filepath.Join(dir, "b.env")
	for _, envPath := range []string{envA, envB} {
		if err := os.WriteFile(envPath, []byte("WF_SHIP=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	stdout, stderr, code := runWithDeps(t, nil, "--read-only", "workflow", "run", "--file", path, "--env-file", envA, "ship", "--env-file", envB)
	if code != rootcmd.ExitError {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	var result struct {
		RunID  string `json:"run_id"`
		Resume struct {
			Command string `json:"command"`
		} `json:"resume"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("stdout %q: %v", stdout, err)
	}
	want := "asc --read-only workflow run --file '" + path + "' --env-file '" + envA + "' --env-file '" + envB + "' 'ship' --resume '" + result.RunID + "'"
	if result.Resume.Command != want {
		t.Errorf("resume command = %s\nwant             %s", result.Resume.Command, want)
	}
}

// TestWorkflowRun_EmptyResumeStartsNothing covers --resume "$RUN_ID" with an
// unset variable, which must not start a new run and repeat finished steps.
func TestWorkflowRun_EmptyResumeStartsNothing(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "ledger")
	path := writeWorkflowJSON(t, dir, `{"workflows": {"ship": {"steps": ["echo sent >> `+ledger+`"]}}}`)

	_, stderr, code := runWithDeps(t, nil, "workflow", "run", "--file", path, "--resume", " ", "ship")
	if code != rootcmd.ExitUsage || !strings.Contains(stderr, "--resume requires a value") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(ledger); !os.IsNotExist(err) {
		t.Errorf("a step ran: %v", err)
	}
}

func TestWorkflowRunRefusesFlagsAfterTheTerminator(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	path := writeWorkflowJSON(t, dir, `{"workflows": {"beta": {"steps": ["touch '`+marker+`'"]}}}`)

	_, stderr, code := runWithDeps(t, nil, "workflow", "run", "--dry-run", "--file", path, "--", "beta", "--dry-run=false")
	if code != rootcmd.ExitUsage || !strings.Contains(stderr, `"--dry-run=false" comes after --`) {
		t.Fatalf("exit code = %d, stderr = %q; want the flag after -- refused", code, stderr)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the workflow ran despite --dry-run: %v", err)
	}

	if _, stderr, code := runWithDeps(t, nil, "workflow", "run", "--dry-run", "--file", path, "--", "beta", "KEY:value"); code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, stderr = %q; want the dry run to pass", code, stderr)
	}
}
