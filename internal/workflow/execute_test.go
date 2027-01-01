package workflow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestDefinition() *Definition {
	return &Definition{
		Env: map[string]string{"GLOBAL": "g"},
		Workflows: map[string]Workflow{
			"main": {
				Env:   map[string]string{"LOCAL": "l"},
				Steps: []Step{{Run: "echo hello"}},
			},
		},
	}
}

func runOpts(name string) RunOptions {
	return RunOptions{
		WorkflowName: name,
		Stdout:       &bytes.Buffer{},
		Stderr:       &bytes.Buffer{},
	}
}

func TestRun_SimpleEcho(t *testing.T) {
	def := newTestDefinition()
	opts := runOpts("main")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected status ok, got %q", result.Status)
	}
	if len(result.Steps) != 1 {
		t.Fatalf("expected 1 step, got %d", len(result.Steps))
	}
	if result.Steps[0].Status != "ok" {
		t.Fatalf("expected step status ok, got %q", result.Steps[0].Status)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "hello") {
		t.Fatalf("expected stdout to contain 'hello', got %q", stdout)
	}
}

func TestRun_StepEnvInterpolatesStepOutputs(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {
				Steps: []Step{
					{
						Name:    "s1",
						Run:     `printf '{"val":"hello #world"}'`,
						Outputs: map[string]string{"VAL": "$.val"},
					},
					{
						Name: "s2",
						Env:  map[string]string{"OUT": "${steps.s1.VAL}"},
						Run:  `printf '%s' "$OUT"`,
					},
				},
			},
		},
	}
	opts := runOpts("main")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("status = %q, want ok", result.Status)
	}
	if got := opts.Stdout.(*bytes.Buffer).String(); !strings.HasSuffix(got, "hello #world") {
		t.Fatalf("stdout = %q, want suffix %q", got, "hello #world")
	}
}

func TestRun_StepEnvMissingOutputFails(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {
				Steps: []Step{
					{
						Name:    "s1",
						Run:     `printf '{"val":"ok"}'`,
						Outputs: map[string]string{"VAL": "$.val"},
					},
					{
						Name: "s2",
						Env:  map[string]string{"OUT": "${steps.s1.MISSING}"},
						Run:  `printf '%s' "$OUT"`,
					},
				},
			},
		},
	}
	opts := runOpts("main")

	_, err := Run(context.Background(), def, opts)
	if !errors.Is(err, ErrStepOutputUnavailable) {
		t.Fatalf("Run error = %v, want ErrStepOutputUnavailable", err)
	}
}

func TestRun_SkippedStepDoesNotResolveStepEnv(t *testing.T) {
	t.Setenv("DEPLOY", "false")
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {
				Steps: []Step{
					{Name: "upload", If: "DEPLOY", Run: `printf '{"id":"b1"}'`, Outputs: map[string]string{"BUILD_ID": "$.id"}},
					{Name: "wait", If: "DEPLOY", Env: map[string]string{"BUILD_ID": "${steps.upload.BUILD_ID}"}, Run: `printf '%s' "$BUILD_ID"`},
				},
			},
		},
	}

	result, err := Run(context.Background(), def, runOpts("main"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, step := range result.Steps {
		if step.Status != "skipped" {
			t.Fatalf("step %q status = %q, want skipped", step.Name, step.Status)
		}
	}
}

func TestRun_StepIfSeesStepEnvResolvedFromOutputs(t *testing.T) {
	for _, cond := range []string{`$READY == "true"`, "READY"} {
		t.Run(cond, func(t *testing.T) {
			def := &Definition{
				Workflows: map[string]Workflow{
					"main": {
						Steps: []Step{
							{Name: "check", Run: `printf '{"ready":true}'`, Outputs: map[string]string{"READY": "$.ready"}},
							{Name: "ship", If: cond, Env: map[string]string{"READY": "${steps.check.READY}"}, Run: `printf 'shipped'`},
						},
					},
				},
			}
			opts := runOpts("main")

			result, err := Run(context.Background(), def, opts)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got := result.Steps[1].Status; got != "ok" {
				t.Fatalf("ship status = %q, want ok", got)
			}
			if got := opts.Stdout.(*bytes.Buffer).String(); !strings.HasSuffix(got, "shipped") {
				t.Fatalf("stdout = %q, want suffix %q", got, "shipped")
			}
		})
	}
}

func TestRun_DryRun(t *testing.T) {
	def := newTestDefinition()
	opts := runOpts("main")
	opts.DryRun = true

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected status ok, got %q", result.Status)
	}
	if result.Steps[0].Status != "dry-run" {
		t.Fatalf("expected step status dry-run, got %q", result.Steps[0].Status)
	}
	// Verify echo was not actually executed
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if strings.Contains(stdout, "hello") {
		t.Fatal("dry-run should not execute commands")
	}
	// Verify dry-run preview on stderr
	stderr := opts.Stderr.(*bytes.Buffer).String()
	if !strings.Contains(stderr, "[dry-run]") {
		t.Fatalf("expected stderr to contain [dry-run], got %q", stderr)
	}
}

func TestRun_DryRunShowsRawCommand(t *testing.T) {
	def := &Definition{
		Env: map[string]string{"NAME": "world"},
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "echo $NAME"}}},
		},
	}
	opts := runOpts("test")
	opts.DryRun = true

	_, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stderr := opts.Stderr.(*bytes.Buffer).String()
	// Dry-run must NOT expand env values (avoids leaking secrets).
	if strings.Contains(stderr, "echo world") {
		t.Fatalf("dry-run must not expand env vars, got %q", stderr)
	}
	if !strings.Contains(stderr, "echo $NAME") {
		t.Fatalf("expected raw command in dry-run, got %q", stderr)
	}
}

func TestRun_ConditionalTruthy(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"test": {
				Env:   map[string]string{"DO_IT": "true"},
				Steps: []Step{{Run: "echo yes", If: "DO_IT"}},
			},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Steps[0].Status != "ok" {
		t.Fatalf("expected status ok, got %q", result.Steps[0].Status)
	}
}

func TestRun_ConditionalFalsy(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "echo no", If: "MISSING_VAR"}}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Steps[0].Status != "skipped" {
		t.Fatalf("expected status skipped, got %q", result.Steps[0].Status)
	}
}

func TestRun_IfComparison(t *testing.T) {
	tests := []struct {
		expr string
		env  map[string]string
		want string
		warn bool
	}{
		{expr: "$DO_IT", env: map[string]string{"DO_IT": "true"}, want: "ok"},
		{expr: "DEPLOY == yes", env: map[string]string{"DEPLOY": "yes"}, want: "ok"},
		{expr: "$DEPLOY == 'yes'", env: map[string]string{"DEPLOY": "no"}, want: "skipped"},
		{expr: "CHANNEL != beta", env: map[string]string{"CHANNEL": "prod"}, want: "ok"},
		{expr: `$CHANNEL != "beta"`, env: map[string]string{"CHANNEL": "beta"}, want: "skipped"},
		{expr: `MISSING_VAR == ""`, want: "ok"},
		{expr: "DEPLOY && SUBMIT", env: map[string]string{"DEPLOY": "true"}, want: "skipped", warn: true},
		{expr: "A == yes && B == no", env: map[string]string{"A": "yes"}, want: "skipped", warn: true},
		{expr: `A == "yes" && B == "yes"`, env: map[string]string{"A": "yes", "B": "yes"}, want: "skipped", warn: true},
		{expr: "test($AUTO_SUBMIT)", env: map[string]string{"AUTO_SUBMIT": "true"}, want: "skipped", warn: true},
		{expr: "deploy-flag", env: map[string]string{"deploy-flag": "true"}, want: "ok"},
	}
	for _, test := range tests {
		t.Run(test.expr, func(t *testing.T) {
			def := &Definition{Workflows: map[string]Workflow{
				"test": {Env: test.env, Steps: []Step{{Run: "echo gated", If: test.expr}}},
			}}
			opts := runOpts("test")
			result, err := Run(context.Background(), def, opts)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if result.Steps[0].Status != test.want {
				t.Fatalf("expected %s, got %q", test.want, result.Steps[0].Status)
			}
			stderr := opts.Stderr.(*bytes.Buffer).String()
			warned := strings.Contains(stderr, `workflow "test" step 1`) && strings.Contains(stderr, "NAME != VALUE")
			if warned != test.warn {
				t.Fatalf("expected warning=%v, got stderr %q", test.warn, stderr)
			}
		})
	}
}

func TestRun_SkippedWorkflowStepIncludesWorkflowName(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {Steps: []Step{
				{Workflow: "helper", If: "SKIP_ME"},
				{Run: "echo done"},
			}},
			"helper": {Steps: []Step{{Run: "echo from-helper"}}},
		},
	}
	opts := runOpts("main")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
	if len(result.Steps) != 2 {
		t.Fatalf("expected 2 steps (skipped + done), got %d", len(result.Steps))
	}
	skipped := result.Steps[0]
	if skipped.Status != "skipped" {
		t.Fatalf("expected first step skipped, got %q", skipped.Status)
	}
	if skipped.Workflow != "helper" {
		t.Fatalf("expected skipped step to include workflow='helper', got %q", skipped.Workflow)
	}
}

func TestRun_SkippedRunStepIncludesCommand(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{
				{Run: "echo guarded", If: "NOPE"},
			}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	skipped := result.Steps[0]
	if skipped.Status != "skipped" {
		t.Fatalf("expected skipped, got %q", skipped.Status)
	}
	if skipped.Command != "echo guarded" {
		t.Fatalf("expected skipped step to include command='echo guarded', got %q", skipped.Command)
	}
}

func TestRun_ConditionalFalsyValues(t *testing.T) {
	values := []string{"0", "false", "no", "off"}
	for _, val := range values {
		t.Run(val, func(t *testing.T) {
			def := &Definition{
				Workflows: map[string]Workflow{
					"test": {
						Env:   map[string]string{"FLAG": val},
						Steps: []Step{{Run: "echo no", If: "FLAG"}},
					},
				},
			}
			opts := runOpts("test")
			result, err := Run(context.Background(), def, opts)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if result.Steps[0].Status != "skipped" {
				t.Fatalf("expected skipped for %q, got %q", val, result.Steps[0].Status)
			}
		})
	}
}

func TestRun_IfChecksOsEnv(t *testing.T) {
	t.Setenv("WORKFLOW_TEST_IF_VAR", "true")
	def := &Definition{
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "echo yes", If: "WORKFLOW_TEST_IF_VAR"}}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Steps[0].Status != "ok" {
		t.Fatalf("expected ok (from os env), got %q", result.Steps[0].Status)
	}
}

func TestRun_EnvMerging(t *testing.T) {
	def := &Definition{
		Env: map[string]string{"VAR": "global"},
		Workflows: map[string]Workflow{
			"test": {
				Env:   map[string]string{"VAR": "local"},
				Steps: []Step{{Run: "echo $VAR"}},
			},
		},
	}
	opts := runOpts("test")
	opts.Params = map[string]string{"VAR": "param"}

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "param") {
		t.Fatalf("expected params to override, got %q", stdout)
	}
	if result.Steps[0].Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Steps[0].Status)
	}
}

func TestRun_StepEnvAppliesToThatStepOnly(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"test": {
				Env: map[string]string{"VAR": "workflow"},
				Steps: []Step{
					{Run: "echo own=$VAR", If: "VAR == step", Env: map[string]string{"VAR": "step"}},
					{Workflow: "helper", Env: map[string]string{"VAR": "call"}},
					{Run: "echo next=$VAR"},
				},
			},
			"helper": {Steps: []Step{{Run: "echo helper=$VAR"}}},
		},
	}
	opts := runOpts("test")

	if _, err := Run(context.Background(), def, opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if stdout != "own=step\nhelper=call\nnext=workflow\n" {
		t.Fatalf("expected step env on its own step only, got %q", stdout)
	}
}

func TestRun_ContinueOnError(t *testing.T) {
	for _, continueOnError := range []bool{true, false} {
		t.Run(fmt.Sprint(continueOnError), func(t *testing.T) {
			def := &Definition{
				Error: "echo error-hook",
				Workflows: map[string]Workflow{
					"test": {Steps: []Step{
						{Name: "notify", Run: "exit 3", ContinueOnError: continueOnError},
						{Run: "echo after"},
					}},
				},
			}
			opts := runOpts("test")

			result, err := Run(context.Background(), def, opts)
			stdout := opts.Stdout.(*bytes.Buffer).String()
			failed := result.Steps[0]
			if failed.Status != "error" || failed.Error == "" || failed.ContinuedOnError != continueOnError {
				t.Fatalf("expected the failure recorded with continued_on_error=%v, got %+v", continueOnError, failed)
			}
			if !continueOnError {
				if err == nil || result.Status != "error" || result.FailedStep != "notify" || len(result.Steps) != 1 || !strings.Contains(stdout, "error-hook") {
					t.Fatalf("expected the workflow to stop and run the error hook, got err=%v result=%+v stdout=%q", err, result, stdout)
				}
				return
			}
			if err != nil || result.Status != "ok" || result.FailedStep != "" || len(result.Steps) != 2 || result.Steps[1].Status != "ok" {
				t.Fatalf("expected the workflow to continue and succeed, got err=%v result=%+v", err, result)
			}
			if stdout != "after\n" {
				t.Fatalf("expected the next step to run without the error hook, got %q", stdout)
			}
			if stderr := opts.Stderr.(*bytes.Buffer).String(); !strings.Contains(stderr, "continue_on_error") {
				t.Fatalf("expected a stderr note about the tolerated failure, got %q", stderr)
			}
		})
	}
}

func TestRun_ExtractsDeclaredOutputs(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"release": {
				Steps: []Step{
					{
						Name: "upload",
						Run:  `printf '{"buildId":"build-42","processingState":"VALID"}'`,
						Outputs: map[string]string{
							"BUILD_ID":         "$.buildId",
							"PROCESSING_STATE": "$.processingState",
						},
					},
					{
						Name: "distribute",
						Run:  `if [ ${steps.upload.BUILD_ID} = 'build-42' ]; then echo distributed; else exit 9; fi`,
					},
				},
			},
		},
	}

	opts := runOpts("release")
	opts.WorkflowFile = filepath.Join(t.TempDir(), "workflow.json")
	opts.StateDir = filepath.Join(t.TempDir(), "runs")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected status ok, got %q", result.Status)
	}
	if strings.TrimSpace(result.RunID) == "" {
		t.Fatal("expected non-empty run_id")
	}
	if strings.TrimSpace(result.RunFile) == "" {
		t.Fatal("expected non-empty run_file")
	}
	if result.Outputs["upload"]["BUILD_ID"] != "build-42" {
		t.Fatalf("expected BUILD_ID=build-42, got %#v", result.Outputs["upload"])
	}
	if result.Steps[0].Outputs["PROCESSING_STATE"] != "VALID" {
		t.Fatalf("expected first step outputs to include PROCESSING_STATE=VALID, got %#v", result.Steps[0].Outputs)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "distributed") {
		t.Fatalf("expected interpolated command output on stdout, got %q", stdout)
	}
	if _, statErr := os.Stat(result.RunFile); statErr != nil {
		t.Fatalf("expected run file to exist: %v", statErr)
	}
}

func TestRun_ExtractsDeclaredOutputsInQuotedCommand(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"release": {
				Steps: []Step{
					{
						Name: "upload",
						Run:  `printf '{"buildId":"build-42","processingState":"VALID"}'`,
						Outputs: map[string]string{
							"BUILD_ID":         "$.buildId",
							"PROCESSING_STATE": "$.processingState",
						},
					},
					{
						Name: "distribute",
						Run:  `if [ "${steps.upload.BUILD_ID}" = "build-42" ]; then echo distributed; else exit 9; fi`,
					},
				},
			},
		},
	}

	opts := runOpts("release")
	opts.WorkflowFile = filepath.Join(t.TempDir(), "workflow.json")
	opts.StateDir = filepath.Join(t.TempDir(), "runs")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected status ok, got %q", result.Status)
	}
	if result.Outputs["upload"]["BUILD_ID"] != "build-42" {
		t.Fatalf("expected BUILD_ID=build-42, got %#v", result.Outputs["upload"])
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "distributed") {
		t.Fatalf("expected interpolated command output on stdout, got %q", stdout)
	}
}

func TestRun_ExtractsDeclaredOutputsInEmbeddedDoubleQuotedCommand(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"release": {
				Steps: []Step{
					{
						Name: "upload",
						Run:  `printf '{"ipaPath":"artifacts/My App.ipa"}'`,
						Outputs: map[string]string{
							"IPA_PATH": "$.ipaPath",
						},
					},
					{
						Name: "distribute",
						Run:  `if [ "selected=${steps.upload.IPA_PATH}" = "selected=artifacts/My App.ipa" ]; then echo distributed; else exit 9; fi`,
					},
				},
			},
		},
	}

	opts := runOpts("release")
	opts.WorkflowFile = filepath.Join(t.TempDir(), "workflow.json")
	opts.StateDir = filepath.Join(t.TempDir(), "runs")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected status ok, got %q", result.Status)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "distributed") {
		t.Fatalf("expected interpolated command output on stdout, got %q", stdout)
	}
}

func TestRun_ExtractsDeclaredOutputsInEmbeddedSingleQuotedCommand(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"release": {
				Steps: []Step{
					{
						Name: "upload",
						Run:  `printf '{"buildId":"build-42"}'`,
						Outputs: map[string]string{
							"BUILD_ID": "$.buildId",
						},
					},
					{
						Name: "distribute",
						Run:  `if [ 'artifact-${steps.upload.BUILD_ID}.ipa' = 'artifact-build-42.ipa' ]; then echo distributed; else exit 9; fi`,
					},
				},
			},
		},
	}

	opts := runOpts("release")
	opts.WorkflowFile = filepath.Join(t.TempDir(), "workflow.json")
	opts.StateDir = filepath.Join(t.TempDir(), "runs")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected status ok, got %q", result.Status)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "distributed") {
		t.Fatalf("expected interpolated command output on stdout, got %q", stdout)
	}
}

func TestRun_ResumeSkipsCompletedStepsAndReusesOutputs(t *testing.T) {
	dir := t.TempDir()
	counterPath := filepath.Join(dir, "upload-count.txt")
	allowPath := filepath.Join(dir, "allow-distribute")

	def := &Definition{
		Workflows: map[string]Workflow{
			"release": {
				Steps: []Step{
					{
						Name: "upload",
						Run: fmt.Sprintf(
							`printf 'hit\n' >> %q && printf '{"buildId":"build-42"}'`,
							counterPath,
						),
						Outputs: map[string]string{
							"BUILD_ID": "$.buildId",
						},
					},
					{
						Name: "distribute",
						Run: fmt.Sprintf(
							`if [ -f %q ] && [ ${steps.upload.BUILD_ID} = 'build-42' ]; then echo distributed; else echo blocked >&2; exit 17; fi`,
							allowPath,
						),
					},
				},
			},
		},
	}

	runFile := filepath.Join(dir, "workflow.json")
	stateDir := filepath.Join(dir, "runs")

	firstOpts := runOpts("release")
	firstOpts.WorkflowFile = runFile
	firstOpts.StateDir = stateDir

	firstResult, err := Run(context.Background(), def, firstOpts)
	if err == nil {
		t.Fatal("expected first run to fail")
	}
	if firstResult == nil {
		t.Fatal("expected structured result on failure")
		return
	}
	if firstResult.Status != "error" {
		t.Fatalf("expected status error, got %q", firstResult.Status)
	}
	if !firstResult.Recoverable {
		t.Fatal("expected failure to be recoverable")
	}
	if firstResult.FailedStep != "distribute" {
		t.Fatalf("expected failed_step=distribute, got %q", firstResult.FailedStep)
	}
	if firstResult.Outputs["upload"]["BUILD_ID"] != "build-42" {
		t.Fatalf("expected persisted BUILD_ID on failure, got %#v", firstResult.Outputs["upload"])
	}
	if firstResult.Resume == nil || strings.TrimSpace(firstResult.Resume.Command) == "" {
		t.Fatalf("expected resume command on recoverable failure, got %+v", firstResult.Resume)
	}

	countBytes, readErr := os.ReadFile(counterPath)
	if readErr != nil {
		t.Fatalf("read upload counter: %v", readErr)
	}
	if got := strings.Count(string(countBytes), "hit\n"); got != 1 {
		t.Fatalf("expected upload to run once before resume, got %d", got)
	}

	if writeErr := os.WriteFile(allowPath, []byte("ok"), 0o600); writeErr != nil {
		t.Fatalf("write allow file: %v", writeErr)
	}

	resumeOpts := runOpts("release")
	resumeOpts.WorkflowFile = runFile
	resumeOpts.StateDir = stateDir
	resumeOpts.ResumeRunID = firstResult.RunID

	resumeResult, resumeErr := Run(context.Background(), def, resumeOpts)
	if resumeErr != nil {
		t.Fatalf("resume Run: %v", resumeErr)
	}
	if !resumeResult.Resumed {
		t.Fatal("expected resumed=true")
	}
	if resumeResult.Status != "ok" {
		t.Fatalf("expected resumed run status ok, got %q", resumeResult.Status)
	}
	if resumeResult.Steps[0].Status != "resumed" {
		t.Fatalf("expected first step status resumed, got %q", resumeResult.Steps[0].Status)
	}
	if resumeResult.Steps[0].Outputs["BUILD_ID"] != "build-42" {
		t.Fatalf("expected resumed step outputs to include BUILD_ID, got %#v", resumeResult.Steps[0].Outputs)
	}

	countBytes, readErr = os.ReadFile(counterPath)
	if readErr != nil {
		t.Fatalf("read upload counter after resume: %v", readErr)
	}
	if got := strings.Count(string(countBytes), "hit\n"); got != 1 {
		t.Fatalf("expected upload step to stay at one execution after resume, got %d", got)
	}
}

func TestRun_ResumeReusesOriginalParams(t *testing.T) {
	dir := t.TempDir()
	allowPath := filepath.Join(dir, "allow-deploy")

	def := &Definition{
		Workflows: map[string]Workflow{
			"release": {
				Steps: []Step{
					{
						Name: "prepare",
						Run:  "echo prepared",
					},
					{
						Name: "deploy",
						Run: fmt.Sprintf(
							`if [ -f %q ] && [ "$TARGET" = 'prod' ]; then echo deployed; else echo blocked >&2; exit 17; fi`,
							allowPath,
						),
					},
				},
			},
		},
	}

	runFile := filepath.Join(dir, "workflow.json")
	stateDir := filepath.Join(dir, "runs")

	firstOpts := runOpts("release")
	firstOpts.WorkflowFile = runFile
	firstOpts.StateDir = stateDir
	firstOpts.Params = map[string]string{"TARGET": "prod"}

	firstResult, err := Run(context.Background(), def, firstOpts)
	if err == nil {
		t.Fatal("expected first run to fail")
	}
	if firstResult == nil {
		t.Fatal("expected structured result on failure")
		return
	}
	if !firstResult.Recoverable {
		t.Fatal("expected first failure to be recoverable")
	}
	if strings.TrimSpace(firstResult.RunID) == "" {
		t.Fatal("expected run_id on recoverable failure")
	}

	if writeErr := os.WriteFile(allowPath, []byte("ok"), 0o600); writeErr != nil {
		t.Fatalf("write allow file: %v", writeErr)
	}

	resumeOpts := runOpts("release")
	resumeOpts.WorkflowFile = runFile
	resumeOpts.StateDir = stateDir
	resumeOpts.ResumeRunID = firstResult.RunID

	resumeResult, resumeErr := Run(context.Background(), def, resumeOpts)
	if resumeErr != nil {
		t.Fatalf("resume Run: %v", resumeErr)
	}
	if !resumeResult.Resumed {
		t.Fatal("expected resumed=true")
	}
	if resumeResult.Status != "ok" {
		t.Fatalf("expected resumed status ok, got %q", resumeResult.Status)
	}
	if len(resumeResult.Steps) != 2 {
		t.Fatalf("expected two steps in resumed result, got %d", len(resumeResult.Steps))
	}
	if resumeResult.Steps[0].Status != "resumed" {
		t.Fatalf("expected first step resumed, got %q", resumeResult.Steps[0].Status)
	}
	stdout := resumeOpts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "deployed") {
		t.Fatalf("expected resumed run to reuse TARGET param, got %q", stdout)
	}
}

func TestRun_ResumeNeedsSecretParamAgain(t *testing.T) {
	const token = "ASC_BEARER_TOKEN"
	t.Setenv("ASC_WEBHOOK_SECRET", "hook")
	fresh := map[string]string{token: "fresh"}
	for name, tc := range map[string]struct {
		atStart, fileEnv, params map[string]string
		stops                    bool
	}{
		"no value":                     {stops: true},
		"blank value":                  {fileEnv: map[string]string{token: " "}, stops: true},
		"env file":                     {fileEnv: fresh},
		"parameter":                    {params: fresh},
		"value the run had overridden": {atStart: fresh, fileEnv: fresh, stops: true},
		"parameter over that value":    {atStart: map[string]string{token: "other"}, fileEnv: map[string]string{token: "other"}, params: fresh},
	} {
		t.Run(name, func(t *testing.T) {
			unsetBearerToken(t)
			def, workflowPath := loadWorkflowForRetryTest(t, `{"env": {"ASC_BEARER_TOKEN": "declared"}, "workflows": {"ship": {"steps": [
				"true",
				"test \"$ASC_BEARER_TOKEN $ASC_KEY_ID\" = \"fresh ID\""
			]}}}`)
			opts := runOpts("ship")
			opts.WorkflowFile = workflowPath
			opts.StateDir = filepath.Join(t.TempDir(), "runs")
			opts.FileEnv = tc.atStart
			opts.Params = map[string]string{token: "old", "ASC_KEY_ID": "ID", "ASC_WEBHOOK_SECRET": "hook"}
			first, err := Run(context.Background(), def, opts)
			if err == nil || !first.Recoverable {
				t.Fatalf("err = %v, result = %+v", err, first)
			}
			if saved := readFileOrEmpty(t, first.RunFile); strings.Contains(saved, `"old"`) || strings.Contains(saved, `"fresh"`) || strings.Contains(saved, `"hook"`) {
				t.Errorf("run file holds a secret: %s", saved)
			}

			opts.FileEnv, opts.Params, opts.ResumeRunID = tc.fileEnv, tc.params, first.RunID
			result, err := Run(context.Background(), def, opts)
			if !tc.stops && err != nil {
				t.Errorf("resume: %v", err)
			}
			if tc.stops && (!errors.Is(err, ErrResumeRejected) || !strings.Contains(err.Error(), token) || len(result.Steps) != 0) {
				t.Errorf("err = %v, result = %+v; want the resume stopped before a step", err, result)
			}
		})
	}
}

// A parameter given on one resume must not give way to the environment's value,
// which can belong to another account, on the next one.
func TestRun_SecondResumeKeepsSecretOverEnvironment(t *testing.T) {
	const token = "ASC_BEARER_TOKEN"
	unsetBearerToken(t)
	def, workflowPath := loadWorkflowForRetryTest(t, `{"workflows": {"ship": {"steps": ["true", "exit 7"]}}}`)
	opts := runOpts("ship")
	opts.WorkflowFile = workflowPath
	opts.StateDir = filepath.Join(t.TempDir(), "runs")
	opts.Params = map[string]string{token: "own"}
	first, _ := Run(context.Background(), def, opts)

	opts.ResumeRunID = first.RunID
	opts.FileEnv = map[string]string{token: "other"}
	if _, err := Run(context.Background(), def, opts); !errors.Is(err, ErrCommandFailed) {
		t.Fatalf("err = %v, want the second step to run and fail", err)
	}
	opts.Params = nil
	if _, err := Run(context.Background(), def, opts); !errors.Is(err, ErrResumeRejected) {
		t.Errorf("err = %v, want the overridden value refused", err)
	}
}

func TestRun_ResumeOfOlderRunFileWithSecret(t *testing.T) {
	const token = "ASC_BEARER_TOKEN"
	unsetBearerToken(t)
	def, workflowPath := loadWorkflowForRetryTest(t, `{"workflows": {"ship": {"steps": ["true", "case $ASC_BEARER_TOKEN in fresh) ;; old) exit 1 ;; *) exit 9 ;; esac"]}}}`)
	opts := runOpts("ship")
	opts.WorkflowFile = workflowPath
	opts.StateDir = filepath.Join(t.TempDir(), "runs")
	first, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected the second step to fail")
	}
	state, err := loadRunState(first.RunFile)
	if err != nil {
		t.Fatal(err)
	}
	state.Params = map[string]string{token: "old"}
	if err := saveRunState(first.RunFile, *state); err != nil {
		t.Fatal(err)
	}

	opts.ResumeRunID = first.RunID
	for range 2 {
		result, _ := Run(context.Background(), def, opts)
		if len(result.Steps) != 2 || result.Steps[1].Error != "exit status 1" {
			t.Fatalf("resume without a new value must use the saved one: %+v", result)
		}
	}
	opts.Params = map[string]string{token: "newer"}
	if result, _ := Run(context.Background(), def, opts); len(result.Steps) != 2 || result.Steps[1].Error != "exit status 9" {
		t.Errorf("a new value must win over the saved one: %+v", result)
	}
	if saved := readFileOrEmpty(t, first.RunFile); strings.Contains(saved, `"old"`) {
		t.Errorf("run file still holds the replaced secret: %s", saved)
	}
	opts.Params = nil
	if _, err := Run(context.Background(), def, opts); !errors.Is(err, ErrResumeRejected) {
		t.Errorf("err = %v, want the next resume to ask for the replaced secret", err)
	}
	opts.Params = map[string]string{token: "fresh"}
	if _, err := Run(context.Background(), def, opts); err != nil {
		t.Errorf("resume with the secret passed again: %v", err)
	}
}

func unsetBearerToken(t *testing.T) {
	t.Helper()
	t.Setenv("ASC_BEARER_TOKEN", "")
	if err := os.Unsetenv("ASC_BEARER_TOKEN"); err != nil {
		t.Fatal(err)
	}
}

func TestRun_RuntimeParamAffectsOutput(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "echo GREETING_IS_$GREETING"}}},
		},
	}
	opts := runOpts("test")
	opts.Params = map[string]string{"GREETING": "hello-world"}

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "GREETING_IS_hello-world") {
		t.Fatalf("expected runtime param in output, got %q", stdout)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
}

func TestRun_RuntimeParamControlsConditional(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{
				{Run: "echo skipped-step", If: "SHOULD_RUN"},
				{Run: "echo always-runs"},
			}},
		},
	}

	// Without the param — step skipped
	opts1 := runOpts("test")
	result1, err := Run(context.Background(), def, opts1)
	if err != nil {
		t.Fatalf("Run without param: %v", err)
	}
	if result1.Steps[0].Status != "skipped" {
		t.Fatalf("expected skipped without param, got %q", result1.Steps[0].Status)
	}

	// With the param — step runs
	opts2 := runOpts("test")
	opts2.Params = map[string]string{"SHOULD_RUN": "true"}
	result2, err := Run(context.Background(), def, opts2)
	if err != nil {
		t.Fatalf("Run with param: %v", err)
	}
	if result2.Steps[0].Status != "ok" {
		t.Fatalf("expected ok with param, got %q", result2.Steps[0].Status)
	}
	stdout := opts2.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "skipped-step") {
		t.Fatalf("expected conditional step to run, got %q", stdout)
	}
}

func TestRun_SubWorkflow(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {Steps: []Step{
				{Workflow: "helper"},
			}},
			"helper": {Steps: []Step{{Run: "echo from-helper"}}},
		},
	}
	opts := runOpts("main")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
	// Flattened: helper step has ParentWorkflow set
	found := false
	for _, s := range result.Steps {
		if s.ParentWorkflow == "helper" && s.Status == "ok" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected flattened sub-workflow step with ParentWorkflow=helper, got %v", result.Steps)
	}
}

func TestRun_SubWorkflowWithEnv(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {Steps: []Step{
				{Workflow: "helper", With: map[string]string{"MSG": "hello"}},
			}},
			"helper": {Steps: []Step{{Run: "echo $MSG"}}},
		},
	}
	opts := runOpts("main")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "hello") {
		t.Fatalf("expected 'hello' from with env, got %q", stdout)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
}

func TestRun_SubWorkflowWithEnv_WithOverridesSubWorkflowEnv(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {Steps: []Step{
				{Workflow: "helper", With: map[string]string{"MSG": "from-with"}},
			}},
			"helper": {
				Env:   map[string]string{"MSG": "from-helper-env"},
				Steps: []Step{{Run: "echo $MSG"}},
			},
		},
	}
	opts := runOpts("main")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "from-with") {
		t.Fatalf("expected with env to override sub-workflow env, got %q", stdout)
	}
	if strings.Contains(stdout, "from-helper-env") {
		t.Fatalf("expected sub-workflow env to be overridden, got %q", stdout)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
}

func TestRun_SubWorkflow_CallerEnvOverridesSubWorkflowEnv(t *testing.T) {
	// CLI params (via caller env) should beat sub-workflow env defaults.
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {Steps: []Step{
				{Workflow: "helper"},
			}},
			"helper": {
				Env:   map[string]string{"MSG": "from-helper-env"},
				Steps: []Step{{Run: "echo $MSG"}},
			},
		},
	}
	opts := runOpts("main")
	opts.Params = map[string]string{"MSG": "from-cli-param"}

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "from-cli-param") {
		t.Fatalf("expected CLI params to override sub-workflow env, got %q", stdout)
	}
	if strings.Contains(stdout, "from-helper-env") {
		t.Fatalf("sub-workflow env should not override CLI params, got %q", stdout)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
}

// TestRun_SubWorkflowWithOverridesRuntimeParams pins the top of the precedence
// chain: mergeEnv(subWf.Env, env, resolvedWith) applies `with` last, so a value
// hardcoded on a workflow-call step cannot be overridden with a KEY:VALUE
// parameter at run time. The documentation must describe this order, not the
// intuitive "parameters always win".
func TestRun_SubWorkflowWithOverridesRuntimeParams(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {Steps: []Step{
				{Workflow: "helper", With: map[string]string{"MSG": "from-with"}},
			}},
			"helper": {Steps: []Step{{Run: "echo $MSG"}}},
		},
	}
	opts := runOpts("main")
	opts.Params = map[string]string{"MSG": "from-cli-param"}

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "from-with") {
		t.Fatalf("expected step `with` to override the runtime parameter, got %q", stdout)
	}
	if strings.Contains(stdout, "from-cli-param") {
		t.Fatalf("expected the runtime parameter to lose to step `with`, got %q", stdout)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
}

// TestRun_SubWorkflowWithValuesAreLiteral records that `with` values are not
// shell-expanded: only ${steps.NAME.OUTPUT} references are interpolated, so a
// documented `"MESSAGE": "v$VERSION"` reaches the step as the literal text.
func TestRun_SubWorkflowWithValuesAreLiteral(t *testing.T) {
	def := &Definition{
		Env: map[string]string{"VERSION": "1.2.0"},
		Workflows: map[string]Workflow{
			"main": {Steps: []Step{
				{Workflow: "helper", With: map[string]string{"MSG": "build v$VERSION"}},
			}},
			"helper": {Steps: []Step{{Run: `echo "[$MSG]"`}}},
		},
	}
	opts := runOpts("main")

	if _, err := Run(context.Background(), def, opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "[build v$VERSION]") {
		t.Fatalf("expected `with` values to stay literal, got %q", stdout)
	}
}

func TestRun_SubWorkflowEnvDoesNotLeak(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {Steps: []Step{
				{Workflow: "helper", With: map[string]string{"LEAKED": "yes"}},
				{Run: "echo LEAKED_IS_${LEAKED:-empty}"},
			}},
			"helper": {Steps: []Step{{Run: "echo $LEAKED"}}},
		},
	}
	opts := runOpts("main")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	// Helper sees LEAKED=yes
	if !strings.Contains(stdout, "yes") {
		t.Fatalf("helper should see LEAKED=yes, got %q", stdout)
	}
	// Parent's second step should not see LEAKED
	if strings.Contains(stdout, "LEAKED_IS_yes") {
		t.Fatal("LEAKED should not be visible in parent workflow")
	}
	if !strings.Contains(stdout, "LEAKED_IS_empty") {
		t.Fatalf("expected LEAKED_IS_empty in parent, got %q", stdout)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
}

func TestRun_PrivateWorkflow_DirectRunFails(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"secret": {
				Private: true,
				Steps:   []Step{{Run: "echo secret"}},
			},
		},
	}
	opts := runOpts("secret")

	_, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected error for private workflow")
	}
	if !strings.Contains(err.Error(), "private") {
		t.Fatalf("expected private error, got %v", err)
	}
}

func TestRun_PrivateWorkflow_SubWorkflowCallWorks(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {Steps: []Step{{Workflow: "secret"}}},
			"secret": {
				Private: true,
				Steps:   []Step{{Run: "echo secret"}},
			},
		},
	}
	opts := runOpts("main")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
}

func TestRun_StepFailure(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{
				{Run: "echo before"},
				{Run: "exit 1", Name: "failing"},
				{Run: "echo after"},
			}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected error on step failure")
	}
	if result.Status != "error" {
		t.Fatalf("expected status error, got %q", result.Status)
	}
	if result.Error == "" || !strings.Contains(result.Error, "step 2") {
		t.Fatalf("expected result.Error to mention step 2, got %q", result.Error)
	}
	// Partial results: first step ok, second error, third not reached
	if len(result.Steps) != 2 {
		t.Fatalf("expected 2 steps (partial), got %d", len(result.Steps))
	}
	if result.Steps[0].Status != "ok" {
		t.Fatalf("expected first step ok, got %q", result.Steps[0].Status)
	}
	if result.Steps[1].Status != "error" {
		t.Fatalf("expected second step error, got %q", result.Steps[1].Status)
	}
}

func TestRun_AfterAllDoesNotRunOnStepFailure(t *testing.T) {
	def := &Definition{
		AfterAll: "echo after_all_should_not_run",
		Error:    "echo error_hook_ran",
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "exit 1"}}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected error on step failure")
	}
	if result.Status != "error" {
		t.Fatalf("expected status error, got %q", result.Status)
	}
	if result.Hooks == nil || result.Hooks.Error == nil {
		t.Fatalf("expected error hook to be recorded, got %+v", result.Hooks)
	}
	if result.Hooks.AfterAll != nil {
		t.Fatalf("expected after_all hook to not run on step failure, got %+v", result.Hooks.AfterAll)
	}

	stdout := opts.Stdout.(*bytes.Buffer).String()
	if strings.Contains(stdout, "after_all_should_not_run") {
		t.Fatalf("after_all hook should not have executed on step failure, got stdout %q", stdout)
	}
	if !strings.Contains(stdout, "error_hook_ran") {
		t.Fatalf("expected error hook output, got stdout %q", stdout)
	}
}

func TestRun_PipelineFailure(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{
				{Run: "false | cat", Name: "pipeline"},
			}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected error on pipeline failure")
	}
	if result.Status != "error" {
		t.Fatalf("expected status error, got %q", result.Status)
	}
	if len(result.Steps) != 1 {
		t.Fatalf("expected 1 step, got %d", len(result.Steps))
	}
	if result.Steps[0].Status != "error" {
		t.Fatalf("expected step status error, got %q", result.Steps[0].Status)
	}
}

func TestRun_MaxCallDepthExceeded(t *testing.T) {
	// Create a chain that exceeds MaxCallDepth
	// We can't actually create a cycle (validation would catch it),
	// so we create a long chain
	for _, continueOnError := range []bool{false, true} {
		t.Run(fmt.Sprint(continueOnError), func(t *testing.T) {
			workflows := make(map[string]Workflow)
			for i := 0; i <= MaxCallDepth+1; i++ {
				name := "w" + strings.Repeat("x", i)
				nextName := "w" + strings.Repeat("x", i+1)
				if i > MaxCallDepth {
					workflows[name] = Workflow{Steps: []Step{{Run: "echo done"}}}
				} else {
					workflows[name] = Workflow{Steps: []Step{{Workflow: nextName, ContinueOnError: continueOnError && i == MaxCallDepth}}}
				}
			}
			def := &Definition{Workflows: workflows}
			opts := runOpts("w")

			result, err := Run(context.Background(), def, opts)
			if continueOnError {
				last := result.Steps[len(result.Steps)-1]
				if err != nil || result.Status != "ok" || !last.ContinuedOnError || !strings.Contains(last.Error, "max call depth") {
					t.Fatalf("expected the depth failure to be tolerated, got err=%v result=%+v", err, result)
				}
				return
			}
			if err == nil {
				t.Fatal("expected error for max call depth")
			}
			if !strings.Contains(err.Error(), "max call depth") {
				t.Fatalf("expected max call depth error, got %v", err)
			}
		})
	}
}

func TestRun_ErrorHook_DryRunDoesNotExecute(t *testing.T) {
	workflows := make(map[string]Workflow)
	for i := 0; i <= MaxCallDepth+1; i++ {
		name := "w" + strings.Repeat("x", i)
		nextName := "w" + strings.Repeat("x", i+1)
		if i > MaxCallDepth {
			workflows[name] = Workflow{Steps: []Step{{Run: "echo done"}}}
		} else {
			workflows[name] = Workflow{Steps: []Step{{Workflow: nextName}}}
		}
	}
	def := &Definition{
		Error:     "echo error_hook_ran",
		Workflows: workflows,
	}
	opts := runOpts("w")
	opts.DryRun = true

	result, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected error for max call depth")
	}
	if result.Status != "error" {
		t.Fatalf("expected error status, got %q", result.Status)
	}

	// Dry-run should never execute hooks (only preview them).
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if strings.Contains(stdout, "error_hook_ran") {
		t.Fatalf("expected error hook to not execute in dry-run, got stdout %q", stdout)
	}
	stderr := opts.Stderr.(*bytes.Buffer).String()
	if !strings.Contains(stderr, "[dry-run] hook:") || !strings.Contains(stderr, "error_hook_ran") {
		t.Fatalf("expected dry-run hook preview in stderr, got %q", stderr)
	}
}

func TestRun_BeforeAllHook(t *testing.T) {
	def := &Definition{
		BeforeAll: "echo before_all",
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "echo main"}}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "before_all") {
		t.Fatalf("expected before_all output, got %q", stdout)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
}

func TestRun_BeforeAllHookFailure(t *testing.T) {
	def := &Definition{
		BeforeAll: "exit 1",
		Error:     "echo error_hook_ran",
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "echo should-not-run"}}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected error on before_all failure")
	}
	if result.Status != "error" {
		t.Fatalf("expected error status, got %q", result.Status)
	}
	if result.Error == "" || !strings.Contains(result.Error, "before_all") {
		t.Fatalf("expected result.Error to mention before_all, got %q", result.Error)
	}
	if result.Hooks == nil || result.Hooks.BeforeAll == nil {
		t.Fatal("expected hooks.before_all to be recorded")
	}
	if result.Hooks.BeforeAll.Status != "error" {
		t.Fatalf("expected before_all hook status=error, got %q", result.Hooks.BeforeAll.Status)
	}
	if result.Hooks.BeforeAll.Error == "" {
		t.Fatal("expected before_all hook error detail")
	}
	if result.Hooks.Error == nil || result.Hooks.Error.Status != "ok" {
		t.Fatalf("expected error hook status=ok, got %+v", result.Hooks.Error)
	}
	// Steps should not have run
	if len(result.Steps) != 0 {
		t.Fatalf("expected 0 steps, got %d", len(result.Steps))
	}
	// Error hook should have fired
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "error_hook_ran") {
		t.Fatalf("expected error hook output, got %q", stdout)
	}
}

func TestRun_AfterAllHook(t *testing.T) {
	def := &Definition{
		AfterAll: "echo after_all",
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "echo main"}}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "after_all") {
		t.Fatalf("expected after_all output, got %q", stdout)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
}

func TestRun_ErrorHook(t *testing.T) {
	def := &Definition{
		Error: "echo error_hook_ran",
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "exit 1"}}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected error")
	}
	if result.Error == "" {
		t.Fatal("expected result.Error to be populated on failure")
	}
	if result.Hooks == nil || result.Hooks.Error == nil || result.Hooks.Error.Status != "ok" {
		t.Fatalf("expected hooks.error status=ok, got %+v", result.Hooks)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "error_hook_ran") {
		t.Fatalf("expected error hook output, got %q", stdout)
	}
	if result.Status != "error" {
		t.Fatalf("expected error status, got %q", result.Status)
	}
}

func TestRun_ErrorHookReceivesFailureContext(t *testing.T) {
	const record = `printf %s "$ASC_WORKFLOW_NAME" > "$OUT/name"; printf %s "$ASC_WORKFLOW_FAILED_STEP" > "$OUT/step"; printf %s "$ASC_WORKFLOW_ERROR" > "$OUT/error"`
	const ordinary = `printf %s "${ASC_WORKFLOW_NAME-unset} ${ASC_WORKFLOW_FAILED_STEP-unset} ${ASC_WORKFLOW_ERROR-unset}" > "$OUT/ordinary"`
	hostile := "it's \"quoted\"\nline two $(exit 9) `exit 9`"

	tests := []struct {
		name           string
		workflow       string
		beforeAll      string
		env            map[string]string
		steps          []Step
		wantFailedStep string
	}{
		{
			name:           "failing named step",
			workflow:       "release",
			steps:          []Step{{Run: ordinary}, {Name: "upload", Run: "exit 3"}},
			wantFailedStep: "upload",
		},
		{
			name:           "failing before_all replaces a stale user value",
			workflow:       "release",
			beforeAll:      "exit 1",
			env:            map[string]string{"ASC_WORKFLOW_FAILED_STEP": "stale"},
			steps:          []Step{{Run: "echo should-not-run"}},
			wantFailedStep: "before_all",
		},
		{
			name:           "workflow name and error with quotes and a newline",
			workflow:       hostile,
			steps:          []Step{{Run: "exit 1"}},
			wantFailedStep: hostile + "[1]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := t.TempDir()
			def := &Definition{
				Env:       mergeEnv(map[string]string{"OUT": out}, tt.env),
				BeforeAll: tt.beforeAll,
				Error:     record,
				Workflows: map[string]Workflow{tt.workflow: {Steps: tt.steps}},
			}

			result, err := Run(context.Background(), def, runOpts(tt.workflow))
			if err == nil {
				t.Fatal("expected run to fail")
			}
			if result.Hooks == nil || result.Hooks.Error == nil || result.Hooks.Error.Status != "ok" {
				t.Fatalf("expected error hook status=ok, got %+v", result.Hooks)
			}

			read := func(name string) string {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(out, name))
				if err != nil {
					t.Fatalf("read %s: %v", name, err)
				}
				return string(data)
			}
			if got := read("name"); got != tt.workflow {
				t.Fatalf("ASC_WORKFLOW_NAME = %q, want %q", got, tt.workflow)
			}
			if got := read("step"); got != tt.wantFailedStep || got != result.FailedStep {
				t.Fatalf("ASC_WORKFLOW_FAILED_STEP = %q, want %q (result failed_step %q)", got, tt.wantFailedStep, result.FailedStep)
			}
			if got := read("error"); got != err.Error() || got != result.Error {
				t.Fatalf("ASC_WORKFLOW_ERROR = %q, want %q (result error %q)", got, err.Error(), result.Error)
			}
			if tt.steps[0].Run == ordinary {
				if got := read("ordinary"); got != "unset unset unset" {
					t.Fatalf("ordinary step saw failure context %q", got)
				}
			}
		})
	}
}

func TestRun_HooksDryRun(t *testing.T) {
	def := &Definition{
		BeforeAll: "echo should-not-execute",
		AfterAll:  "echo should-not-execute",
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "echo hello"}}},
		},
	}
	opts := runOpts("test")
	opts.DryRun = true

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if strings.Contains(stdout, "should-not-execute") {
		t.Fatal("hooks should not execute in dry-run mode")
	}
	stderr := opts.Stderr.(*bytes.Buffer).String()
	if !strings.Contains(stderr, "[dry-run] hook:") {
		t.Fatalf("expected dry-run hook preview, got stderr %q", stderr)
	}
	if result.Hooks == nil || result.Hooks.BeforeAll == nil || result.Hooks.AfterAll == nil {
		t.Fatalf("expected before_all/after_all hooks to be recorded in dry-run, got %+v", result.Hooks)
	}
	if result.Hooks.BeforeAll.Status != "dry-run" || result.Hooks.AfterAll.Status != "dry-run" {
		t.Fatalf("expected hooks to have status=dry-run, got before_all=%+v after_all=%+v", result.Hooks.BeforeAll, result.Hooks.AfterAll)
	}
	if result.Hooks.Error != nil {
		t.Fatalf("expected hooks.error to be nil on success, got %+v", result.Hooks.Error)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
}

func TestRun_ContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	def := &Definition{
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "sleep 10"}}},
		},
	}
	opts := runOpts("test")

	result, err := Run(ctx, def, opts)
	if err == nil {
		t.Fatal("expected error on cancelled context")
	}
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrCommandFailed) {
		t.Fatalf("error = %v, want cancellation rather than a failed command", err)
	}
	if result.Status != "error" {
		t.Fatalf("expected error status, got %q", result.Status)
	}
}

func TestRun_ContextCancellationStillRunsErrorHook(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	def := &Definition{
		Error: "echo error_hook_ran",
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "sleep 10"}}},
		},
	}
	opts := runOpts("test")

	result, err := Run(ctx, def, opts)
	if err == nil {
		t.Fatal("expected error on cancelled context")
	}
	if result.Hooks == nil || result.Hooks.Error == nil {
		t.Fatalf("expected error hook to be recorded after cancellation, got %+v", result.Hooks)
	}
	if result.Hooks.Error.Status != "ok" {
		t.Fatalf("expected error hook status=ok after cancellation, got %+v", result.Hooks.Error)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "error_hook_ran") {
		t.Fatalf("expected error hook output after cancellation, got %q", stdout)
	}
}

func TestRun_UnknownWorkflow(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {Steps: []Step{{Run: "echo hi"}}},
		},
	}
	opts := runOpts("nonexistent")

	_, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected error for unknown workflow")
	}
	if !strings.Contains(err.Error(), "unknown workflow") {
		t.Fatalf("expected unknown workflow error, got %v", err)
	}
}

func TestRun_AfterAllHookFailure(t *testing.T) {
	def := &Definition{
		AfterAll: "exit 1",
		Error:    "echo error_hook_fired",
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "echo main"}}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected error on after_all failure")
	}
	if result.Status != "error" {
		t.Fatalf("expected error status, got %q", result.Status)
	}
	if result.Error == "" || !strings.Contains(result.Error, "after_all") {
		t.Fatalf("expected result.Error to mention after_all, got %q", result.Error)
	}
	if result.Hooks == nil || result.Hooks.AfterAll == nil {
		t.Fatal("expected hooks.after_all to be recorded")
	}
	if result.Hooks.AfterAll.Status != "error" {
		t.Fatalf("expected after_all hook status=error, got %q", result.Hooks.AfterAll.Status)
	}
	if result.Hooks.AfterAll.Error == "" {
		t.Fatal("expected after_all hook error detail")
	}
	if result.Hooks.Error == nil || result.Hooks.Error.Status != "ok" {
		t.Fatalf("expected error hook status=ok, got %+v", result.Hooks.Error)
	}
	if !strings.Contains(err.Error(), "after_all") {
		t.Fatalf("expected after_all in error, got %v", err)
	}
	// Steps should have completed before hook failed
	if len(result.Steps) != 1 {
		t.Fatalf("expected 1 step, got %d", len(result.Steps))
	}
	if result.Steps[0].Status != "ok" {
		t.Fatalf("expected step ok, got %q", result.Steps[0].Status)
	}
	// Error hook should fire on after_all failure
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "error_hook_fired") {
		t.Fatalf("expected error hook to fire on after_all failure, got %q", stdout)
	}
}

func TestRun_DryRunSubWorkflow(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"main":   {Steps: []Step{{Workflow: "helper"}}},
			"helper": {Steps: []Step{{Run: "echo from-helper"}}},
		},
	}
	opts := runOpts("main")
	opts.DryRun = true

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
	stderr := opts.Stderr.(*bytes.Buffer).String()
	if !strings.Contains(stderr, "[dry-run] step 1: workflow helper") {
		t.Fatalf("expected dry-run sub-workflow preview, got %q", stderr)
	}
	// Helper step should also be dry-run
	if !strings.Contains(stderr, "[dry-run] step 1: echo from-helper") {
		t.Fatalf("expected dry-run helper step preview, got %q", stderr)
	}
	// Should not actually execute
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if strings.Contains(stdout, "from-helper") {
		t.Fatal("dry-run should not execute sub-workflow commands")
	}
}

func TestRun_DryRun_AllowsInterpolatedStepValues(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {
				Steps: []Step{
					{
						Name: "upload",
						Run:  `printf '{"buildId":"build-42"}'`,
						Outputs: map[string]string{
							"BUILD_ID": "$.buildId",
						},
					},
					{
						Workflow: "distribute",
						Env:      map[string]string{"UPLOADED_BUILD_ID": "${steps.upload.BUILD_ID}"},
						With: map[string]string{
							"BUILD_ID": "${steps.upload.BUILD_ID}",
						},
					},
				},
			},
			"distribute": {
				Steps: []Step{
					{Run: "echo $BUILD_ID"},
				},
			},
		},
	}

	opts := runOpts("main")
	opts.DryRun = true

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
	stderr := opts.Stderr.(*bytes.Buffer).String()
	if !strings.Contains(stderr, `[dry-run] step 1: printf '{"buildId":"build-42"}'`) {
		t.Fatalf("expected first dry-run preview, got %q", stderr)
	}
	if !strings.Contains(stderr, "[dry-run] step 2: workflow distribute") {
		t.Fatalf("expected workflow dry-run preview, got %q", stderr)
	}
	if !strings.Contains(stderr, "[dry-run] step 1: echo $BUILD_ID") {
		t.Fatalf("expected child dry-run preview, got %q", stderr)
	}
}

func TestRun_RuntimeUnknownSubWorkflow(t *testing.T) {
	// Bypass validation — directly construct a definition with a bad reference
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {Steps: []Step{{Workflow: "nonexistent"}}},
		},
	}
	opts := runOpts("main")

	result, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected error for unknown sub-workflow at runtime")
	}
	if !strings.Contains(err.Error(), "unknown workflow") {
		t.Fatalf("expected unknown workflow error, got %v", err)
	}
	if result.Status != "error" {
		t.Fatalf("expected error status, got %q", result.Status)
	}
	// The failing step should be recorded
	if len(result.Steps) != 1 {
		t.Fatalf("expected 1 step, got %d", len(result.Steps))
	}
	if result.Steps[0].Status != "error" {
		t.Fatalf("expected step error, got %q", result.Steps[0].Status)
	}
}

func TestRun_NilStdoutStderr(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "echo hello"}}},
		},
	}
	opts := RunOptions{
		WorkflowName: "test",
		// Stdout and Stderr are nil — should default to os.Stdout/os.Stderr
	}

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
}

func TestRun_MaxCallDepth_ExactLimit(t *testing.T) {
	// Create a chain of exactly MaxCallDepth levels — should succeed.
	// depth=0 is the entry workflow, so we need MaxCallDepth workflows
	// chained together to hit depth MaxCallDepth-1 (the last allowed).
	workflows := make(map[string]Workflow)
	for i := 0; i < MaxCallDepth; i++ {
		name := fmt.Sprintf("w%d", i)
		nextName := fmt.Sprintf("w%d", i+1)
		if i == MaxCallDepth-1 {
			workflows[name] = Workflow{Steps: []Step{{Run: "echo leaf"}}}
		} else {
			workflows[name] = Workflow{Steps: []Step{{Workflow: nextName}}}
		}
	}
	def := &Definition{Workflows: workflows}
	opts := runOpts("w0")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("expected success at exact max depth, got: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(stdout, "leaf") {
		t.Fatalf("expected leaf output, got %q", stdout)
	}
}

func TestRun_ErrorHookFailure_OriginalErrorReturned(t *testing.T) {
	// When the error hook itself fails, the original step error should
	// still be returned (error hook failure is silently swallowed).
	def := &Definition{
		Error: "exit 42",
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "echo fail && exit 1"}}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected error")
	}
	// The error should be about the step failure, not the error hook failure.
	if strings.Contains(err.Error(), "exit status 42") {
		t.Fatalf("expected original step error, not error hook failure; got %v", err)
	}
	if !strings.Contains(err.Error(), "step 1") {
		t.Fatalf("expected step 1 error, got %v", err)
	}
	// But the error hook failure should be recorded in the structured result.
	if result.Hooks == nil || result.Hooks.Error == nil || result.Hooks.Error.Status != "error" {
		t.Fatalf("expected hooks.error status=error, got %+v", result.Hooks)
	}
	if !strings.Contains(result.Hooks.Error.Error, "exit status 42") {
		t.Fatalf("expected error hook detail to mention exit status 42, got %q", result.Hooks.Error.Error)
	}
}

func TestRun_SubWorkflow_EnvIsolation(t *testing.T) {
	// "with" overrides should not leak back to parent.
	// Parent sets X=parent, call-site overrides X=child via with.
	// A step after the sub-workflow call should see X=parent.
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {
				Env: map[string]string{"X": "parent"},
				Steps: []Step{
					{Workflow: "child", With: map[string]string{"X": "child"}},
					{Run: "echo X_IS_$X"},
				},
			},
			"child": {
				Steps: []Step{{Run: "echo CHILD_X_IS_$X"}},
			},
		},
	}
	opts := runOpts("main")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	// Child should see X=child (from with: override)
	if !strings.Contains(stdout, "CHILD_X_IS_child") {
		t.Fatalf("expected child to see X=child via with, got %q", stdout)
	}
	// Parent step after sub-workflow should still see X=parent
	if !strings.Contains(stdout, "X_IS_parent") {
		t.Fatalf("expected parent to see X=parent after sub-workflow, got %q", stdout)
	}
}

func TestRun_SubWorkflow_EnvDefaultsVsCallerOverride(t *testing.T) {
	// Sub-workflow env provides defaults; caller env should win.
	def := &Definition{
		Workflows: map[string]Workflow{
			"main": {
				Env: map[string]string{"X": "caller"},
				Steps: []Step{
					{Workflow: "child"},
				},
			},
			"child": {
				Env:   map[string]string{"X": "default", "Y": "child-only"},
				Steps: []Step{{Run: "echo X_IS_$X Y_IS_$Y"}},
			},
		},
	}
	opts := runOpts("main")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stdout := opts.Stdout.(*bytes.Buffer).String()
	// X: caller env should win over child default
	if !strings.Contains(stdout, "X_IS_caller") {
		t.Fatalf("expected caller env to override sub-workflow default, got %q", stdout)
	}
	// Y: child default should apply since caller doesn't set it
	if !strings.Contains(stdout, "Y_IS_child-only") {
		t.Fatalf("expected sub-workflow default for Y, got %q", stdout)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
}

func TestRun_DurationMS_Populated(t *testing.T) {
	def := &Definition{
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "echo fast"}}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.DurationMS < 0 {
		t.Fatalf("expected non-negative DurationMS, got %d", result.DurationMS)
	}
	if len(result.Steps) == 0 {
		t.Fatal("expected at least one step")
	}
	if result.Steps[0].DurationMS < 0 {
		t.Fatalf("expected non-negative step DurationMS, got %d", result.Steps[0].DurationMS)
	}
}

func TestRun_DurationMS_IncludesAfterAll(t *testing.T) {
	// after_all hook sleeps 100ms. DurationMS must include that time.
	def := &Definition{
		AfterAll: "sleep 0.1",
		Workflows: map[string]Workflow{
			"test": {Steps: []Step{{Run: "echo fast"}}},
		},
	}
	opts := runOpts("test")

	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected ok, got %q", result.Status)
	}
	// The after_all hook sleeps 100ms, so total duration must be >= 100ms.
	if result.DurationMS < 100 {
		t.Fatalf("expected DurationMS >= 100 (must include after_all time), got %d", result.DurationMS)
	}
}

func TestRun_RefusesSymlinkedStateDirectory(t *testing.T) {
	workflowDir := t.TempDir()
	outside := t.TempDir()
	stateDir := filepath.Join(workflowDir, "runs")
	if err := os.Symlink(outside, stateDir); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}

	opts := runOpts("main")
	opts.WorkflowFile = filepath.Join(workflowDir, "workflow.json")
	opts.StateDir = stateDir

	if _, err := Run(context.Background(), newTestDefinition(), opts); err == nil {
		t.Fatal("expected Run to refuse a symlinked state directory")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected nothing written outside the workflow directory, found %d entries", len(entries))
	}
}

func TestRun_RepeatedSubWorkflowDoesNotReuseEarlierOutputs(t *testing.T) {
	dir := t.TempDir()
	ledger, allow := filepath.Join(dir, "ledger"), filepath.Join(dir, "allow")
	def, workflowPath := loadWorkflowForRetryTest(t, fmt.Sprintf(`{
		"env": {"LEDGER": %q, "ALLOW": %q},
		"workflows": {
			"ship": {"steps": [
				{"name": "write", "run": "echo '{\"id\":\"B\"}'", "outputs": {"ID": "$.id"}},
				{"workflow": "one", "with": {"LOOKUP": "1"}},
				{"workflow": "one", "with": {"LOOKUP": "0", "CALLER": "${steps.write.ID}"}}
			]},
			"one": {"steps": [
				{"name": "lookup", "if": "LOOKUP", "run": "echo '{\"id\":\"A\"}'", "outputs": {"ID": "$.id"}},
				{"name": "gate", "run": "test -f \"$ALLOW\""},
				{"name": "write", "run": "echo ${steps.lookup.ID} >> \"$LEDGER\""}
			]}
		}
	}`, ledger, allow))

	opts := runOpts("ship")
	opts.WorkflowFile = workflowPath
	opts.StateDir = filepath.Join(dir, "runs")
	first, err := Run(context.Background(), def, opts)
	if err == nil || !first.Recoverable {
		t.Fatalf("expected gate to fail recoverably, got err=%v result=%+v", err, first)
	}
	if err := os.WriteFile(allow, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	opts.ResumeRunID = first.RunID
	_, err = Run(context.Background(), def, opts)
	if err == nil || !strings.Contains(err.Error(), "one step 3") {
		t.Errorf("second call without a lookup: err = %v, want its missing output", err)
	}
	if got := readFileOrEmpty(t, ledger); got != "A\n" {
		t.Errorf("ledger = %q, want the first call's output once", got)
	}
}

func TestRun_NestedSubWorkflowOutputsBelongToOneCall(t *testing.T) {
	ledger := filepath.Join(t.TempDir(), "ledger")
	def, _ := loadWorkflowForRetryTest(t, fmt.Sprintf(`{
		"env": {"LEDGER": %q, "ID": "caller"},
		"workflows": {
			"bare": {"steps": [
				{"workflow": "one", "with": {"LOOKUP": "1", "ID": "first"}},
				{"workflow": "one", "with": {"LOOKUP": "0"}}
			]},
			"found": {"steps": [
				{"workflow": "find"},
				{"workflow": "one", "with": {"LOOKUP": "0"}}
			]},
			"one": {"steps": [
				{"workflow": "find", "if": "LOOKUP"},
				"echo ${steps.lookup.ID} >> \"$LEDGER\""
			]},
			"find": {"steps": [
				{"name": " lookup ", "run": "echo '{\"id\":\"'$ID'\"}'", "outputs": {"ID": "$.id"}}
			]}
		}
	}`, ledger))

	if _, err := Run(context.Background(), def, runOpts("bare")); err == nil || !strings.Contains(err.Error(), "one step 2") {
		t.Errorf("second call without a lookup: err = %v, want its missing output", err)
	}
	if _, err := Run(context.Background(), def, runOpts("found")); err != nil {
		t.Errorf("call after the caller's own lookup: %v", err)
	}
	if got, want := readFileOrEmpty(t, ledger), "first\ncaller\n"; got != want {
		t.Errorf("ledger = %q, want %q", got, want)
	}
}

func TestRun_UnsavedFinishedStepOffersNoResume(t *testing.T) {
	dir := t.TempDir()
	state := filepath.ToSlash(filepath.Join(dir, "runs"))
	def, workflowPath := loadWorkflowForRetryTest(t, fmt.Sprintf(`{"env": {"STATE": %q}, "workflows": {"ship": {"steps": [
		"true",
		"mv \"$STATE\" \"$STATE.old\" && echo full > \"$STATE\""
	]}}}`, state))
	opts := runOpts("ship")
	opts.WorkflowFile = workflowPath
	opts.StateDir = state

	result, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected the unsaved step to fail the run")
	}
	if result.Recoverable || result.Resume != nil || !result.Terminal || !strings.Contains(result.TerminalReason, "could not be saved") {
		t.Errorf("a resume would repeat step 2, got %+v", result)
	}
}

func TestRun_ResumeRestoresOutputsInOrder(t *testing.T) {
	dir := t.TempDir()
	ledger, allow := filepath.Join(dir, "ledger"), filepath.Join(dir, "allow")
	def, workflowPath := loadWorkflowForRetryTest(t, fmt.Sprintf(`{
		"env": {"LEDGER": %q, "ALLOW": %q},
		"workflows": {
			"ship": {"steps": [
				{"workflow": "find", "with": {"ID": "0"}},
				{"workflow": "one"}
			]},
			"one": {"steps": [
				{"env": {"GO": "${steps.lookup.ID}"}, "if": "GO", "run": "echo ran >> \"$LEDGER\""},
				{"workflow": "find", "with": {"ID": "1"}},
				"test -f \"$ALLOW\""
			]},
			"find": {"steps": [
				{"name": " lookup ", "run": "echo '{\"id\":\"'$ID'\"}'", "outputs": {"ID": "$.id"}}
			]}
		}
	}`, ledger, allow))
	opts := runOpts("ship")
	opts.WorkflowFile = workflowPath
	opts.StateDir = filepath.Join(dir, "runs")
	first, err := Run(context.Background(), def, opts)
	if err == nil {
		t.Fatal("expected the last step to fail")
	}
	if err := os.WriteFile(allow, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	opts.ResumeRunID = first.RunID
	result, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFileOrEmpty(t, ledger); got != "" {
		t.Errorf("resume ran a step the first run skipped: %q", got)
	}
	if got := result.Outputs[" lookup "]["ID"]; got != "1" {
		t.Errorf("outputs = %v, want the declared step name", result.Outputs)
	}
}

// The condition of a finished sub-workflow can read false on resume. Its
// outputs must still be those of its last call, not of the last key in the
// alphabet or of a call that a later one replaced.
func TestRun_ResumeRestoresSkippedSubWorkflowLikeItRan(t *testing.T) {
	for name, tc := range map[string]struct{ steps, findTail, want string }{
		"tenth step after second": {`"true", {"workflow": "find", "with": {"ID": "two"}}, "true", "true", "true", "true", "true", "true", "true", {"workflow": "find", "with": {"ID": "ten"}}`, `, "true"`, "ten"},
		"last call found nothing": {`{"workflow": "find", "with": {"ID": "old"}}, {"workflow": "find", "with": {"ID": ""}}`, `, "true"`, ""},
		"last call skipped all":   {`{"workflow": "find", "with": {"ID": "old"}}, {"workflow": "find", "with": {"ID": ""}}`, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			def, workflowPath := loadWorkflowForRetryTest(t, fmt.Sprintf(`{"workflows": {
				"ship": {"steps": [{"workflow": "many", "if": "WF_TEST_MANY"}, "exit 7"]},
				"many": {"steps": [%s]},
				"find": {"steps": [
					{"name": "lookup", "if": "ID != ''", "run": "echo '{\"id\":\"'$ID'\"}'", "outputs": {"ID": "$.id"}}%s
				]}
			}}`, tc.steps, tc.findTail))
			opts := runOpts("ship")
			opts.WorkflowFile = workflowPath
			opts.StateDir = filepath.Join(dir, "runs")
			t.Setenv("WF_TEST_MANY", "1")
			first, _ := Run(context.Background(), def, opts)
			t.Setenv("WF_TEST_MANY", "0")
			opts.ResumeRunID = first.RunID
			resumed, _ := Run(context.Background(), def, opts)
			if got := resumed.Outputs["lookup"]["ID"]; !resumed.Resumed || got != tc.want {
				t.Errorf("restored ID %q, want %q (%+v)", got, tc.want, resumed)
			}
		})
	}
}

func TestRun_ResumeOfFinishedRunRunsNothing(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "ledger")
	def, workflowPath := loadWorkflowForRetryTest(t, fmt.Sprintf(`{"env": {"LEDGER": %q}, "workflows": {"ship": {"steps": [
		"true",
		{"if": "WF_TEST_SEND", "run": "echo sent >> \"$LEDGER\""}
	]}}}`, ledger))
	opts := runOpts("ship")
	opts.WorkflowFile = workflowPath
	opts.StateDir = filepath.Join(dir, "runs")
	t.Setenv("WF_TEST_SEND", "0")
	first, err := Run(context.Background(), def, opts)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("WF_TEST_SEND", "1")
	opts.ResumeRunID = first.RunID
	_, err = Run(context.Background(), def, opts)
	if !errors.Is(err, ErrResumeRejected) || !strings.Contains(err.Error(), "already finished successfully") {
		t.Errorf("err = %v, want the finished run refused", err)
	}
	if got := readFileOrEmpty(t, ledger); got != "" {
		t.Errorf("resume ran a step the finished run had skipped: %q", got)
	}
}
