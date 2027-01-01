package cmdtest

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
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

// TestWorkflowRun_FileFollowsLinkBeforeParentFolder covers --file link/../x: it
// must run the file the system opens, not one beside the link.
func TestWorkflowRun_FileFollowsLinkBeforeParentFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows removes link/.. before it follows a link")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	releases := filepath.Join(dir, "releases")
	if err := os.MkdirAll(filepath.Join(releases, "v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(releases, "v1"), filepath.Join(dir, "current")); err != nil {
		t.Fatal(err)
	}
	writeWorkflowJSON(t, dir, `{"workflows": {"ship": {"steps": ["echo beside-link"]}}}`)
	writeWorkflowJSON(t, releases, `{"workflows": {"ship": {"steps": ["echo linked"]}}}`)

	stdout, stderr, code := runWithDeps(t, nil, "workflow", "run", "--file", dir+"/current/../.asc/workflow.json", "ship")
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, `"echo linked"`) || !strings.Contains(stdout, filepath.Join(releases, ".asc", "runs")) {
		t.Errorf("ran another workflow file or saved its run elsewhere: %s", stdout)
	}

	if err := os.RemoveAll(filepath.Join(releases, ".asc")); err != nil {
		t.Fatal(err)
	}
	stdout, _, code = runWithDeps(t, nil, "workflow", "run", "--file", dir+"/current/../.asc/workflow.json", "ship")
	if code != rootcmd.ExitError || stdout != "" {
		t.Errorf("a missing workflow was replaced by the one beside the link: exit %d, %s", code, stdout)
	}
}

// TestWorkflowRun_EmptyResumeStartsNothing covers --resume "$RUN_ID" with an
// unset variable, which must not start a new run and repeat finished steps.
func TestWorkflowRun_EmptyResumeStartsNothing(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "ledger")
	path := writeWorkflowJSON(t, dir, `{"workflows": {"ship": {"steps": ["echo sent >> `+ledger+`"]}}}`)

	_, stderr, code := runWithDeps(t, nil, "workflow", "run", "--file", path, "--resume", " ", "ship")
	if code != rootcmd.ExitUsage || !strings.Contains(stderr, "--resume must not be empty") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(ledger); !os.IsNotExist(err) {
		t.Errorf("a step ran: %v", err)
	}
}

// TestWorkflowRun_ResumeTakesOnlySecretParams covers the parameters a resume
// needs again. Every other one is saved, and a changed value would be lost.
func TestWorkflowRun_ResumeTakesOnlySecretParams(t *testing.T) {
	path := writeWorkflowJSON(t, t.TempDir(), `{"workflows": {"ship": {"steps": ["true", "test \"$ASC_BEARER_TOKEN\" = fresh"]}}}`)
	stdout, stderr, _ := runWithDeps(t, nil, "workflow", "run", "--file", path, "ship", "ASC_BEARER_TOKEN:old")
	var first struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal([]byte(stdout), &first); err != nil {
		t.Fatalf("stdout %q, stderr %q: %v", stdout, stderr, err)
	}
	resume := []string{"workflow", "run", "--file", path, "--resume", first.RunID, "ship", "ASC_BEARER_TOKEN:fresh"}
	if _, stderr, code := runWithDeps(t, nil, append(resume, "VERSION:2")...); code != rootcmd.ExitUsage || !strings.Contains(stderr, "do not accept additional") {
		t.Errorf("exit %d, stderr %q; want the other parameter refused", code, stderr)
	}
	if _, stderr, code := runWithDeps(t, nil, resume...); code != rootcmd.ExitSuccess {
		t.Errorf("exit %d, stderr %q; want the run resumed", code, stderr)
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

// TestWorkflowRun_StepsUseTheSelectedProfile covers --profile over an exported
// ASC_PROFILE: asc commands in hooks and steps, and the resume command, must
// not change the account the user did not select. A step with its own
// credentials keeps them instead of running as the selected profile.
func TestWorkflowRun_StepsUseTheSelectedProfile(t *testing.T) {
	t.Setenv("ASC_PROFILE", "production")
	dir := t.TempDir()
	ledger := filepath.Join(dir, "ledger")
	t.Setenv("LEDGER", ledger)
	record := `echo profile=$ASC_PROFILE $ASC_STRICT_AUTH >> \"$LEDGER\"`
	path := writeWorkflowJSON(t, dir, `{"before_all": "`+record+`", "workflows": {"ship": {"steps": [
		"`+record+`",
		{"env": {"ASC_PROFILE": "pinned"}, "run": "`+record+`"},
		{"env": {"ASC_KEY_ID": "OWN"}, "run": "`+record+`"},
		{"env": {"ASC_PRIVATE_KEY_PATH": "own.p8"}, "run": "`+record+`"},
		{"workflow": "upload", "with": {"ASC_BEARER_TOKEN": "own"}},
		"`+record+`",
		"exit 7"
	]}, "upload": {"private": true, "steps": ["`+record+`"]}}}`)

	stdout, stderr, code := runWithDeps(t, nil, "--profile", "staging", "--strict-auth", "workflow", "run", "--file", path, "ship")
	if code != rootcmd.ExitError {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	got, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatal(err)
	}
	if want := "profile=staging true\nprofile=staging true\nprofile=pinned true\nprofile= true\nprofile=staging true\nprofile= true\nprofile=staging true\n"; string(got) != want {
		t.Errorf("profiles = %q, want %q", got, want)
	}
	if !strings.Contains(stdout, `"command":"asc --profile staging --strict-auth workflow run `) {
		t.Errorf("resume command loses the profile: %s", stdout)
	}

	stdout, _, _ = runWithDeps(t, nil, "--profile", "a\x1b[0mb", "workflow", "run", "--file", path, "ship")
	if !strings.Contains(stdout, `"recoverable":true`) || strings.Contains(stdout, `"resume":`) {
		t.Errorf("a profile that cannot be quoted needs no resume command: %s", stdout)
	}
}

// TestWorkflowRun_StepUsesItsOwnKeyWhenKeychainIsBypassed runs asc in a step:
// the default config profile must not replace the complete key the step sets.
func TestWorkflowRun_StepUsesItsOwnKeyWhenKeychainIsBypassed(t *testing.T) {
	if ledger := os.Getenv("WF_STEP_LEDGER"); ledger != "" {
		t.Setenv("ASC_CONFIG_PATH", os.Getenv("WF_STEP_CONFIG"))
		stdout, stderr, _ := runWithDeps(t, nil, "auth", "issuer-id")
		stdout += " " + os.Getenv("ASC_PRIVATE_KEY_PATH")
		file, err := os.OpenFile(ledger, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.WriteString(stdout + stderr + "\n"); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		return
	}
	writeDefaultAuthConfig(t)
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "step.p8")
	writeECDSAPEM(t, keyPath)
	key, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASC_KEY_TYPE", "")
	ledger := filepath.Join(dir, "ledger")
	path := writeWorkflowJSON(t, dir, `{"workflows": {"ship": {"steps": [
		{"env": {"ASC_KEY_ID": "STEPKEY", "ASC_ISSUER_ID": "STEPISSUER", "ASC_PRIVATE_KEY_B64": "`+base64.StdEncoding.EncodeToString(key)+`"}, "run": "\"$WF_ASC\" -test.run='^`+t.Name()+`$' >&2"},
		"\"$WF_ASC\" -test.run='^`+t.Name()+`$' >&2"
	]}}}`)
	t.Setenv("WF_ASC", os.Args[0])
	t.Setenv("ASC_PRIVATE_KEY_PATH", "exported.p8")
	t.Setenv("WF_STEP_CONFIG", os.Getenv("ASC_CONFIG_PATH"))
	params := []string{"workflow", "run", "--file", path, "ship", "WF_STEP_LEDGER:" + ledger}
	if _, stderr, code := runWithDeps(t, nil, params...); code != rootcmd.ExitSuccess {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	got, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "STEPISSUER \nISS456 exported.p8\n" {
		t.Errorf("issuers = %q, want the step's own without the exported key file, and then the config file's", got)
	}
}
