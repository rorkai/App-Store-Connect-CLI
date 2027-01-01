package workflow

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

// MaxCallDepth is the maximum nesting depth for sub-workflow calls.
const MaxCallDepth = 16

// RunOptions configures a workflow execution.
type RunOptions struct {
	WorkflowName string
	Params       map[string]string
	// FileEnv holds values loaded with --env-file. They act like variables
	// exported before the run: the process environment and every workflow,
	// step, and parameter value override them.
	FileEnv map[string]string
	// FlagEnv holds the root flags of this run as the variables a child asc
	// reads. It overrides the process environment and FileEnv; workflow, step,
	// and parameter values override it. A step that brings its own credentials
	// gets an empty ASC_PROFILE instead of the selected one.
	FlagEnv map[string]string
	// RootFlags are the quoted root flags the printed resume command repeats.
	// OmitResumeCommand is set when they cannot be quoted, because a command
	// without them would use another account.
	RootFlags         []string
	OmitResumeCommand bool
	// EnvFiles are the paths FileEnv was loaded from, in order. The resume
	// command names them again, because their values are not persisted.
	EnvFiles     []string
	DryRun       bool
	Stdout       io.Writer
	Stderr       io.Writer
	WorkflowFile string
	StateDir     string
	ResumeRunID  string
	Progress     func(ProgressEvent)
}

// credentialEnvNames are the variables that select an account on their own. A
// profile would take their place in a child asc.
var credentialEnvNames = []string{"ASC_KEY_ID", "ASC_BEARER_TOKEN", "ASC_BEARER_TOKEN_COMMAND"}

// privateKeyEnvNames are the sources of the private key for ASC_KEY_ID. asc
// uses the first one that is set.
var privateKeyEnvNames = []string{"ASC_PRIVATE_KEY_PATH", "ASC_PRIVATE_KEY_B64", "ASC_PRIVATE_KEY"}

// childEnv puts the workflow, step, and parameter values of one step or hook
// over FileEnv and FlagEnv. With --profile and own credentials, ASC_PROFILE is
// emptied, not left out, so that an exported one does not take their place. An
// own complete key is marked, so that the config file does not take its place
// either when the keychain is bypassed, and empties inherited private keys.
func (o RunOptions) childEnv(own map[string]string) map[string]string {
	flagEnv := o.FlagEnv
	set := map[string]string{}
	for name, value := range own {
		if value = strings.TrimSpace(value); value != "" {
			set[environmentKey(name)] = value
		}
		if flagEnv["ASC_PROFILE"] != "" && slices.Contains(credentialEnvNames, environmentKey(name)) && value != "" {
			flagEnv = maps.Clone(flagEnv)
			flagEnv["ASC_PROFILE"] = ""
		}
	}
	generated := map[string]string{}
	hasPrivateKey := slices.ContainsFunc(privateKeyEnvNames, func(name string) bool { return set[name] != "" })
	hasIssuer := set["ASC_ISSUER_ID"] != "" || config.IsIndividualCredentialKeyType(set["ASC_KEY_TYPE"])
	if set["ASC_KEY_ID"] != "" && hasPrivateKey && hasIssuer {
		generated[auth.WorkflowKeyIDEnv] = set["ASC_KEY_ID"]
		for _, name := range privateKeyEnvNames {
			if set[name] == "" {
				generated[name] = ""
			}
		}
	}
	return mergeEnv(o.FileEnv, flagEnv, own, generated)
}

// StepResult records one executed step.
type StepResult struct {
	Index          int               `json:"index"`
	Name           string            `json:"name,omitempty"`
	Command        string            `json:"command,omitempty"`
	Workflow       string            `json:"workflow,omitempty"`
	ParentWorkflow string            `json:"parent_workflow,omitempty"`
	Status         string            `json:"status"`
	DurationMS     int64             `json:"duration_ms"`
	FailureReason  string            `json:"failure_reason,omitempty"`
	Error          string            `json:"error,omitempty"`
	Attempts       []AttemptResult   `json:"attempts,omitempty"`
	Outputs        map[string]string `json:"outputs,omitempty"`

	ContinuedOnError bool `json:"continued_on_error,omitempty"`
}

// AttemptResult records one configured run-step attempt.
type AttemptResult struct {
	Invocation    int    `json:"invocation"`
	Attempt       int    `json:"attempt"`
	Status        string `json:"status"`
	DurationMS    int64  `json:"duration_ms"`
	FailureReason string `json:"failure_reason,omitempty"`
	Error         string `json:"error,omitempty"`
}

// HookResult records execution of a hook command (before_all/after_all/error).
type HookResult struct {
	Command    string `json:"command,omitempty"`
	Status     string `json:"status"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

// HooksResult records hook outcomes for a run.
type HooksResult struct {
	BeforeAll *HookResult `json:"before_all,omitempty"`
	AfterAll  *HookResult `json:"after_all,omitempty"`
	Error     *HookResult `json:"error,omitempty"`
}

// ResumeInfo describes how to continue a partially completed workflow run.
type ResumeInfo struct {
	Command string `json:"command,omitempty"`
}

// RunResult is the structured output of a workflow execution.
type RunResult struct {
	Workflow       string                       `json:"workflow"`
	Status         string                       `json:"status"`
	Error          string                       `json:"error,omitempty"`
	FailedStep     string                       `json:"failed_step,omitempty"`
	Recoverable    bool                         `json:"recoverable,omitempty"`
	Terminal       bool                         `json:"terminal,omitempty"`
	TerminalReason string                       `json:"terminal_reason,omitempty"`
	RunID          string                       `json:"run_id,omitempty"`
	RunFile        string                       `json:"run_file,omitempty"`
	Resumed        bool                         `json:"resumed,omitempty"`
	Resume         *ResumeInfo                  `json:"resume,omitempty"`
	Outputs        map[string]map[string]string `json:"outputs,omitempty"`
	Hooks          *HooksResult                 `json:"hooks,omitempty"`
	Steps          []StepResult                 `json:"steps"`
	DurationMS     int64                        `json:"duration_ms"`
}

type runner struct {
	def            *Definition
	opts           RunOptions
	result         *RunResult
	state          *persistedRunState
	statePath      string
	definitionHash string
	outputs        map[string]map[string]string
	outputOwners   map[string]outputOwner
	failedStepKey  string
}

// outputOwner is the step that produced an outputs entry. The entry has the
// trimmed name that references use; the result keeps the declared name.
type outputOwner struct {
	stepKey string
	name    string
}

// errToleratedFailureReplayed unwinds a resumed sub-workflow to the step whose
// continue_on_error tolerated the failure, so no later sibling runs.
var errToleratedFailureReplayed = errors.New("workflow: tolerated failure replayed")

func (r *RunResult) ensureHooks() *HooksResult {
	if r.Hooks == nil {
		r.Hooks = &HooksResult{}
	}
	return r.Hooks
}

// errorHookGrace bounds the error hook when the run context is already done, so
// an interrupted or timed-out run still gets its cleanup and notification hook
// without hanging past the interrupt.
const errorHookGrace = 30 * time.Second

func recordErrorHook(ctx context.Context, command string, env map[string]string, opts RunOptions, result *RunResult) {
	hookCtx := ctx
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		hookCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), errorHookGrace)
		defer cancel()
	}

	env = mergeEnv(env, map[string]string{
		"ASC_WORKFLOW_NAME":        opts.WorkflowName,
		"ASC_WORKFLOW_FAILED_STEP": result.FailedStep,
		"ASC_WORKFLOW_ERROR":       result.Error,
	})
	ehr, hookErr := runHookAndRecord(hookCtx, command, env, opts.DryRun, opts.Stdout, opts.Stderr)
	if ehr == nil {
		return
	}
	result.ensureHooks().Error = ehr
	_ = hookErr // error hook failures never override the original error
}

// Run executes a named workflow from the Definition.
func Run(ctx context.Context, def *Definition, opts RunOptions) (*RunResult, error) {
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}

	wf, ok := def.Workflows[opts.WorkflowName]
	if !ok {
		return nil, markError(fmt.Errorf("workflow: unknown workflow %q", opts.WorkflowName), ErrUnknownWorkflow)
	}
	if wf.Private {
		return nil, markError(fmt.Errorf("workflow: %q is private and cannot be run directly", opts.WorkflowName), ErrPrivateWorkflow)
	}

	result := &RunResult{
		Workflow: opts.WorkflowName,
		Steps:    make([]StepResult, 0),
	}
	start := time.Now()
	defer func() {
		result.DurationMS = time.Since(start).Milliseconds()
	}()

	fileEnv := make(map[string]string, len(opts.FileEnv))
	for k, v := range opts.FileEnv {
		if _, set := os.LookupEnv(k); !set {
			fileEnv[k] = v
		}
	}
	opts.FileEnv = fileEnv

	r, err := newRunner(def, opts, result)
	if err != nil {
		result.Status = "error"
		result.Error = err.Error()
		return result, err
	}

	r.emitProgress(ProgressEvent{Event: "run_started", Status: "running"})
	defer func() { r.emitProgress(ProgressEvent{Event: "run_finished", Status: result.Status}) }()

	env := mergeEnv(def.Env, wf.Env, r.opts.Params)
	hookEnv := opts.childEnv(env)

	if resumed := r.resumedHook("before_all", def.BeforeAll); resumed != nil {
		result.ensureHooks().BeforeAll = resumed
	} else if hr, hookErr := runHookAndRecord(ctx, def.BeforeAll, hookEnv, opts.DryRun, opts.Stdout, opts.Stderr); hr != nil {
		result.ensureHooks().BeforeAll = hr
		if hookErr != nil {
			wrapped := markCommandError(ctx, fmt.Errorf("workflow: before_all hook failed: %w", hookErr))
			r.markFailure(wrapped, "before_all")
			recordErrorHook(ctx, def.Error, hookEnv, opts, result)
			return result, wrapped
		}
		if persistErr := r.persistHook("before_all", hr); persistErr != nil {
			r.markFailure(persistErr, "before_all")
			recordErrorHook(ctx, def.Error, hookEnv, opts, result)
			return result, persistErr
		}
	}

	if execErr := r.executeSteps(ctx, opts.WorkflowName, wf.Steps, env, "", 0); execErr != nil {
		r.markFailure(execErr, result.FailedStep)
		recordErrorHook(ctx, def.Error, hookEnv, opts, result)
		return result, execErr
	}

	if resumed := r.resumedHook("after_all", def.AfterAll); resumed != nil {
		result.ensureHooks().AfterAll = resumed
	} else if hr, hookErr := runHookAndRecord(ctx, def.AfterAll, hookEnv, opts.DryRun, opts.Stdout, opts.Stderr); hr != nil {
		result.ensureHooks().AfterAll = hr
		if hookErr != nil {
			wrapped := markCommandError(ctx, fmt.Errorf("workflow: after_all hook failed: %w", hookErr))
			r.markFailure(wrapped, "after_all")
			recordErrorHook(ctx, def.Error, hookEnv, opts, result)
			return result, wrapped
		}
		if persistErr := r.persistHook("after_all", hr); persistErr != nil {
			r.markFailure(persistErr, "after_all")
			recordErrorHook(ctx, def.Error, hookEnv, opts, result)
			return result, persistErr
		}
	}

	if finishErr := r.finishSuccess(); finishErr != nil {
		r.markFailure(finishErr, "")
		return result, finishErr
	}
	result.Status = "ok"
	return result, nil
}

func newRunner(def *Definition, opts RunOptions, result *RunResult) (*runner, error) {
	r := &runner{
		def:     def,
		opts:    opts,
		result:  result,
		outputs: map[string]map[string]string{},

		outputOwners: map[string]outputOwner{},
	}

	if opts.DryRun {
		return r, nil
	}

	if strings.TrimSpace(opts.ResumeRunID) != "" && strings.TrimSpace(opts.StateDir) == "" {
		return nil, fmt.Errorf("workflow: --resume requires a state directory")
	}
	if strings.TrimSpace(opts.StateDir) == "" {
		return r, nil
	}

	hash, err := definitionFingerprint(def)
	if err != nil {
		return nil, err
	}
	r.definitionHash = hash

	if strings.TrimSpace(opts.ResumeRunID) != "" {
		runFile := runStateFilePath(opts.StateDir, opts.ResumeRunID)
		state, err := loadRunState(runFile)
		if err != nil {
			return nil, err
		}
		if state == nil {
			return nil, markError(fmt.Errorf("workflow: resume run %q not found", opts.ResumeRunID), ErrResumeRunNotFound)
		}
		given := map[string]string{}
		r.opts.Params = cloneStringMap(r.opts.Params)
		for _, name := range secretParams(r.opts.Params) {
			given[name] = r.opts.Params[name]
			delete(r.opts.Params, name)
		}
		if len(r.opts.Params) == 0 && len(state.Params) > 0 {
			r.opts.Params = cloneStringMap(state.Params)
		}
		if err := r.validateResumeState(state); err != nil {
			return nil, markError(err, ErrResumeRejected)
		}
		if err := r.restoreSecretParams(state, given); err != nil {
			return nil, markError(err, ErrResumeRejected)
		}
		if len(given) > 0 {
			if err := saveRunState(runFile, *state); err != nil {
				return nil, err
			}
		}
		r.state = state
		r.statePath = runFile
		r.result.RunID = state.RunID
		r.result.RunFile = runFile
		r.result.Resumed = true
		return r, nil
	}

	state, err := newPersistedRunState(opts.WorkflowName, opts.WorkflowFile, hash, opts.Params)
	if err != nil {
		return nil, err
	}
	for _, name := range state.OmittedParams {
		if opts.shadowsInherited(name, opts.Params[name]) {
			state.ShadowedParams = append(state.ShadowedParams, name)
		}
	}
	runFile := runStateFilePath(opts.StateDir, state.RunID)
	if err := saveRunState(runFile, state); err != nil {
		return nil, err
	}
	r.state = &state
	r.statePath = runFile
	r.result.RunID = state.RunID
	r.result.RunFile = runFile
	return r, nil
}

func (r *runner) validateResumeState(state *persistedRunState) error {
	terminalReason := terminalReasonForState(state)
	switch {
	case terminalReason != "":
		return fmt.Errorf("workflow: resume run %q cannot be resumed: %s", state.RunID, terminalReason)
	case state.Workflow != r.opts.WorkflowName:
		return fmt.Errorf("workflow: resume run %q belongs to workflow %q, not %q", state.RunID, state.Workflow, r.opts.WorkflowName)
	case state.WorkflowFile != r.opts.WorkflowFile:
		return fmt.Errorf("workflow: resume run %q was created from a different workflow file", state.RunID)
	case state.DefinitionHash != r.definitionHash:
		return fmt.Errorf("workflow: resume run %q does not match the current workflow definition", state.RunID)
	case !maps.Equal(state.Params, r.opts.Params):
		return fmt.Errorf("workflow: resume run %q does not match the current workflow parameters", state.RunID)
	case state.Status == "ok":
		return fmt.Errorf("workflow: resume run %q cannot be resumed: it already finished successfully; without --resume, asc workflow run starts a new run from the first step", state.RunID)
	case !stateHasResumeCheckpoint(state):
		return fmt.Errorf("workflow: resume run %q cannot be resumed: no successful checkpoint or retry-enabled failed step", state.RunID)
	default:
		return nil
	}
}

// inheritedValue returns the value a step would see without workflow, step, and
// parameter values.
func (o RunOptions) inheritedValue(name string) string {
	if value, set := os.LookupEnv(name); set {
		return value
	}
	for key, value := range o.FileEnv {
		if environmentKey(key) == environmentKey(name) {
			return value
		}
	}
	return ""
}

// shadowsInherited reports whether value replaces another usable value that a
// later resume would find in the environment.
func (o RunOptions) shadowsInherited(name, value string) bool {
	inherited := o.inheritedValue(name)
	return hasSecret(name, inherited) && inherited != value
}

// restoreSecretParams completes the parameters of a resumed run. A secret given
// on the resume wins. One that is not in the run file is otherwise taken from
// the environment, unless the run started with another value there. Without a
// value the resume stops, because its steps could run with another account. A
// given secret also takes the place of one that an earlier version saved, so
// that the next resume does not go back to the saved one.
func (r *runner) restoreSecretParams(state *persistedRunState, given map[string]string) error {
	params := mergeEnv(r.opts.Params)
	recorded := append(secretParams(state.Params), state.OmittedParams...)
	for givenName, value := range given {
		i := slices.IndexFunc(recorded, func(name string) bool { return environmentKey(name) == environmentKey(givenName) })
		if i < 0 {
			return fmt.Errorf("workflow: resume run %q did not start with a value for the parameter %s, so a resume cannot add it", state.RunID, givenName)
		}
		name := recorded[i]
		params[name] = value
		if _, saved := state.Params[name]; saved {
			delete(state.Params, name)
			state.OmittedParams = append(state.OmittedParams, name)
		}
		if !slices.Contains(state.ShadowedParams, name) && r.opts.shadowsInherited(name, value) {
			state.ShadowedParams = append(state.ShadowedParams, name)
		}
	}
	var inherited, missing []string
	hint := "pass it again as KEY:VALUE, export it, or use --env-file"
	for _, name := range state.OmittedParams {
		value := r.opts.inheritedValue(name)
		switch {
		case params[name] != "":
		case slices.Contains(state.ShadowedParams, name):
			missing = append(missing, name)
			hint = "pass it again as KEY:VALUE, because the environment had another value when it was given"
		case !hasSecret(name, value):
			missing = append(missing, name)
		default:
			params[name] = value
			inherited = append(inherited, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("workflow: resume run %q needs %s again: it was a parameter of the run, and asc no longer writes its value to the run file; %s", state.RunID, strings.Join(missing, ", "), hint)
	}
	r.opts.Params = params
	if len(inherited) > 0 {
		fmt.Fprintf(r.opts.Stderr, "Note: using %s from the environment, because the run file does not hold the value the run started with.\n", strings.Join(inherited, ", "))
	}
	return nil
}

// recordOutputs makes the outputs of a finished step available to later steps.
func (r *runner) recordOutputs(stepKey, name string, values map[string]string) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(values) == 0 {
		return
	}
	r.outputs[trimmed] = cloneStringMap(values)
	r.outputOwners[trimmed] = outputOwner{stepKey: stepKey, name: name}
	r.updateResultOutputs()
}

func (r *runner) updateResultOutputs() {
	r.result.Outputs = make(map[string]map[string]string, len(r.outputs))
	for trimmed, values := range r.outputs {
		r.result.Outputs[r.outputOwners[trimmed].name] = cloneStringMap(values)
	}
}

// restoreOutputs records the saved outputs of a step that finished before this
// resume but is skipped now. It follows a sub-workflow the way it ran, so a
// later call replaces what an earlier one produced.
func (r *runner) restoreOutputs(step Step, stepKey string) {
	if r.state == nil {
		return
	}
	if persisted := r.state.Steps[stepKey]; persisted.Status == "ok" {
		r.recordOutputs(stepKey, persisted.Name, persisted.Outputs)
	}
	ref := strings.TrimSpace(step.Workflow)
	if ref == "" || (r.state.Steps[stepKey].Status != statusCalled && !r.hasChildState(stepKey)) {
		return
	}
	r.resetOutputs(ref)
	for i, child := range r.def.Workflows[ref].Steps {
		r.restoreOutputs(child, appendStepKey(stepKey, ref, i+1))
	}
}

// failureInside returns the tolerated failure recorded inside this sub-workflow
// call, if it also stopped the workflow that made the call.
func (r *runner) failureInside(step Step, stepKey string) (persistedStepState, bool) {
	ref := strings.TrimSpace(step.Workflow)
	if r.state == nil || ref == "" || step.ContinueOnError || !r.hasChildState(stepKey) {
		return persistedStepState{}, false
	}
	for i, child := range r.def.Workflows[ref].Steps {
		childKey := appendStepKey(stepKey, ref, i+1)
		if failure, ok := r.failureInside(child, childKey); ok {
			return failure, true
		}
		if persisted := r.state.Steps[childKey]; persisted.ContinuedOnError && !child.ContinueOnError {
			return persisted, true
		}
	}
	return persistedStepState{}, false
}

// resetOutputs forgets what earlier calls of a sub-workflow produced, also in
// the workflows it called, so a step skipped in this call has no output. The
// caller's own outputs stay.
func (r *runner) resetOutputs(workflowName string) {
	maps.DeleteFunc(r.outputs, func(name string, _ map[string]string) bool {
		return strings.Contains("/"+r.outputOwners[name].stepKey, "/"+workflowName+"[")
	})
}

func (r *runner) resumedHook(which, command string) *HookResult {
	if r.state == nil || r.state.Hooks == nil {
		return nil
	}

	var persisted *persistedHookState
	switch which {
	case "before_all":
		persisted = r.state.Hooks.BeforeAll
	case "after_all":
		persisted = r.state.Hooks.AfterAll
	default:
		return nil
	}
	if persisted == nil || persisted.Status != "ok" {
		return nil
	}
	return &HookResult{
		Command:    command,
		Status:     "resumed",
		DurationMS: 0,
	}
}

func (r *runner) persistHook(which string, hook *HookResult) error {
	if r.state == nil || hook == nil || hook.Status != "ok" {
		return nil
	}
	if r.state.Hooks == nil {
		r.state.Hooks = &persistedRunHooks{}
	}
	persisted := &persistedHookState{
		Command: hook.Command,
		Status:  "ok",
	}
	switch which {
	case "before_all":
		r.state.Hooks.BeforeAll = persisted
	case "after_all":
		r.state.Hooks.AfterAll = persisted
	default:
		return nil
	}
	return saveRunState(r.statePath, *r.state)
}

func (r *runner) executeSteps(ctx context.Context, workflowName string, steps []Step, env map[string]string, callPath string, depth int) error {
	for i, step := range steps {
		idx := i + 1
		stepKey := appendStepKey(callPath, workflowName, idx)
		stepStart := time.Now()

		sr := StepResult{
			Index:    idx,
			Name:     step.Name,
			Command:  step.Run,
			Workflow: strings.TrimSpace(step.Workflow),
		}
		if workflowName != r.opts.WorkflowName {
			sr.ParentWorkflow = workflowName
		}
		stepEnv := env
		if len(step.Env) > 0 {
			stepEnv = mergeEnv(env, step.Env)
		}
		runEnv := r.opts.childEnv(stepEnv)

		// A recorded tolerated failure is replayed before the step's condition
		// is evaluated again: the condition may read differently on resume, and
		// the steps after this one must stay unrun either way.
		if r.state != nil {
			if persisted, ok := r.state.Steps[stepKey]; ok && persisted.ContinuedOnError && !r.hasFailedChild(stepKey) {
				sr.Status = "resumed"
				sr.FailureReason = persisted.FailureReason
				sr.Error = persisted.Error
				sr.Attempts = cloneAttemptResults(persisted.Attempts)
				sr.ContinuedOnError = true
				r.recordStep(stepKey, sr)
				if !step.ContinueOnError {
					return errToleratedFailureReplayed
				}
				continue
			}
		}

		if strings.TrimSpace(step.If) != "" {
			ifEnv := runEnv
			if len(step.Env) > 0 {
				ifEnv = r.opts.childEnv(mergeEnv(env, resolveKnownStepOutputs(step.Env, r.outputs)))
			}
			pass, err := evalStepIf(step.If, ifEnv)
			if err != nil {
				fmt.Fprintf(r.opts.Stderr, "Warning: workflow %q step %d: if %q is not a supported condition, so the step is skipped; %v. A future major release will reject it.\n", workflowName, idx, step.If, err)
			}
			if !pass {
				r.restoreOutputs(step, stepKey)
				sr.Status = "skipped"
				sr.DurationMS = time.Since(stepStart).Milliseconds()
				failure, failed := r.failureInside(step, stepKey)
				if failed {
					// Replay the failure without running anything in the call.
					sr.Status = "resumed"
					sr.FailureReason = failure.FailureReason
					sr.Error = failure.Error
					sr.Attempts = cloneAttemptResults(failure.Attempts)
					sr.ContinuedOnError = true
				}
				r.recordStep(stepKey, sr)
				if failed {
					return errToleratedFailureReplayed
				}
				continue
			}
		}

		if len(step.Env) > 0 && !r.opts.DryRun {
			resolvedEnv, err := interpolateMapValues(step.Env, r.outputs)
			if err != nil {
				wrapped := fmt.Errorf("workflow: %s step %d: %w", workflowName, idx, err)
				sr.Status = "error"
				sr.Error = err.Error()
				sr.DurationMS = time.Since(stepStart).Milliseconds()
				r.recordStep(stepKey, sr)
				r.failStep(step.Name, stepKey)
				if err := r.continueOnError(ctx, step, stepKey, wrapped); err != nil {
					return err
				}
				continue
			}
			stepEnv = mergeEnv(env, resolvedEnv)
			runEnv = r.opts.childEnv(stepEnv)
		}

		if ref := sr.Workflow; ref != "" {
			if step.Retry != nil || step.Timeout != nil {
				err := fmt.Errorf("workflow: %s step %d: retry and timeout are only supported on run steps", workflowName, idx)
				sr.Status = "error"
				sr.FailureReason = "invalid_policy"
				sr.Error = "retry and timeout are only supported on run steps"
				sr.DurationMS = time.Since(stepStart).Milliseconds()
				r.recordStep(stepKey, sr)
				r.failStep(step.Name, stepKey)
				return err
			}
			if depth+1 > MaxCallDepth {
				err := fmt.Errorf("workflow: %s step %d: max call depth %d exceeded", workflowName, idx, MaxCallDepth)
				sr.Status = "error"
				sr.Error = fmt.Sprintf("max call depth %d exceeded", MaxCallDepth)
				sr.DurationMS = time.Since(stepStart).Milliseconds()
				r.recordStep(stepKey, sr)
				r.failStep(step.Name, stepKey)
				if err := r.continueOnError(ctx, step, stepKey, err); err != nil {
					return err
				}
				continue
			}

			subWf, ok := r.def.Workflows[ref]
			if !ok {
				err := fmt.Errorf("workflow: %s step %d: unknown workflow %q", workflowName, idx, ref)
				sr.Status = "error"
				sr.Error = fmt.Sprintf("unknown workflow %q", ref)
				sr.DurationMS = time.Since(stepStart).Milliseconds()
				r.recordStep(stepKey, sr)
				r.failStep(step.Name, stepKey)
				return err
			}

			resolvedWith := cloneStringMap(step.With)
			var err error
			if !r.opts.DryRun {
				resolvedWith, err = interpolateMapValues(step.With, r.outputs)
				if err != nil {
					wrapped := fmt.Errorf("workflow: %s step %d: %w", workflowName, idx, err)
					sr.Status = "error"
					sr.Error = err.Error()
					sr.DurationMS = time.Since(stepStart).Milliseconds()
					r.recordStep(stepKey, sr)
					r.failStep(step.Name, stepKey)
					if err := r.continueOnError(ctx, step, stepKey, wrapped); err != nil {
						return err
					}
					continue
				}
			}

			subEnv := mergeEnv(subWf.Env, stepEnv, resolvedWith)
			if r.opts.DryRun {
				fmt.Fprintf(r.opts.Stderr, "[dry-run] step %d: workflow %s\n", idx, ref)
			}

			r.resetOutputs(ref)
			r.markCalled(stepKey, ref)
			if err := r.executeSteps(ctx, ref, subWf.Steps, subEnv, stepKey, depth+1); err != nil {
				if errors.Is(err, errToleratedFailureReplayed) && step.ContinueOnError {
					continue
				}
				if err := r.continueOnError(ctx, step, stepKey, err); err != nil {
					return err
				}
			}
			continue
		}

		if r.state != nil {
			if persisted, ok := r.state.Steps[stepKey]; ok && persisted.Status == "ok" {
				sr.Status = "resumed"
				sr.Outputs = cloneStringMap(persisted.Outputs)
				sr.Attempts = cloneAttemptResults(persisted.Attempts)
				sr.DurationMS = 0
				r.recordStep(stepKey, sr)
				r.recordOutputs(stepKey, persisted.Name, persisted.Outputs)
				continue
			}
		}

		if r.opts.DryRun {
			fmt.Fprintf(r.opts.Stderr, "[dry-run] step %d: %s\n", idx, step.Run)
			sr.Status = "dry-run"
			sr.DurationMS = time.Since(stepStart).Milliseconds()
			r.recordStep(stepKey, sr)
			continue
		}

		command, err := interpolateCommand(step.Run, r.outputs)
		if err != nil {
			wrapped := fmt.Errorf("workflow: %s step %d: %w", workflowName, idx, err)
			sr.Status = "error"
			sr.Error = err.Error()
			sr.DurationMS = time.Since(stepStart).Milliseconds()
			r.recordStep(stepKey, sr)
			r.failStep(step.Name, stepKey)
			if err := r.continueOnError(ctx, step, stepKey, wrapped); err != nil {
				return err
			}
			continue
		}

		if err := r.executeRunStep(ctx, workflowName, idx, stepKey, step, command, runEnv, &sr); err != nil {
			sr.DurationMS = time.Since(stepStart).Milliseconds()
			r.recordStep(stepKey, sr)
			r.failStep(step.Name, stepKey)
			if err := r.continueOnError(ctx, step, stepKey, err); err != nil {
				return err
			}
			continue
		}

		sr.DurationMS = time.Since(stepStart).Milliseconds()
		r.recordStep(stepKey, sr)
	}
	return nil
}

// continueOnError tolerates a failed step that sets continue_on_error, unless
// the run was canceled. It returns the error that stops the run, if any. A
// tolerated failure is persisted as completed so resume never repeats it, and
// it no longer makes the run terminal.
func (r *runner) continueOnError(ctx context.Context, step Step, stepKey string, err error) error {
	if !step.ContinueOnError || ctx.Err() != nil || len(r.result.Steps) == 0 {
		return err
	}
	failed := &r.result.Steps[len(r.result.Steps)-1]
	if failed.Status != "error" {
		return err
	}
	failed.ContinuedOnError = true
	r.result.FailedStep = ""
	r.result.Terminal = false
	r.result.TerminalReason = ""
	fmt.Fprintf(r.opts.Stderr, "Warning: %v; continuing because continue_on_error is set\n", err)
	if r.state == nil {
		return nil
	}
	r.state.Status = "running"
	r.state.TerminalReason = ""
	if r.failedStepKey != stepKey {
		if err := r.persistStep(r.failedStepKey, *failed, false); err != nil {
			return err
		}
	}
	return r.persistStep(stepKey, *failed, step.Retry != nil)
}

func (r *runner) failStep(name, stepKey string) {
	r.result.FailedStep = failedStepName(name, stepKey)
	r.failedStepKey = stepKey
}

func (r *runner) hasChildState(stepKey string) bool {
	for key := range r.state.Steps {
		if strings.HasPrefix(key, stepKey+"/") {
			return true
		}
	}
	return false
}

// hasFailedChild reports whether a tolerated failure of this step came from
// inside the sub-workflow it called, not from the step itself.
func (r *runner) hasFailedChild(stepKey string) bool {
	for key, child := range r.state.Steps {
		if child.ContinuedOnError && strings.HasPrefix(key, stepKey+"/") {
			return true
		}
	}
	return false
}

func (r *runner) persistStep(stepKey string, sr StepResult, retryEnabled bool) error {
	if r.state == nil {
		return nil
	}
	r.state.Steps[stepKey] = persistedStepState{
		Name:           sr.Name,
		Workflow:       sr.Workflow,
		ParentWorkflow: sr.ParentWorkflow,
		Status:         sr.Status,
		FailureReason:  sr.FailureReason,
		Error:          sr.Error,
		RetryEnabled:   retryEnabled,
		Attempts:       cloneAttemptResults(sr.Attempts),
		Outputs:        cloneStringMap(sr.Outputs),

		ContinuedOnError: sr.ContinuedOnError,
	}
	return saveRunState(r.statePath, *r.state)
}

// statusCalled marks a sub-workflow call that was entered. A call whose steps
// were all skipped leaves nothing else, yet it forgot earlier outputs.
const statusCalled = "called"

// markCalled is saved with the next checkpoint or with the end of the run.
func (r *runner) markCalled(stepKey, workflowName string) {
	if r.state == nil {
		return
	}
	if _, saved := r.state.Steps[stepKey]; !saved {
		r.state.Steps[stepKey] = persistedStepState{Workflow: workflowName, Status: statusCalled}
	}
}

func cloneAttemptResults(in []AttemptResult) []AttemptResult {
	if len(in) == 0 {
		return nil
	}
	return slices.Clone(in)
}

func (r *runner) finishSuccess() error {
	r.updateResultOutputs()
	if r.state == nil {
		return nil
	}
	r.state.Status = "ok"
	r.state.FailedStep = ""
	return saveRunState(r.statePath, *r.state)
}

func (r *runner) markFailure(err error, failedStep string) {
	r.result.Status = "error"
	r.result.Error = err.Error()
	r.updateResultOutputs()
	if strings.TrimSpace(failedStep) != "" {
		r.result.FailedStep = failedStep
	}

	terminalReason := terminalReasonForState(r.state)
	if terminalReason == "" {
		terminalReason = terminalReasonForResult(r.result)
	}
	if terminalReason != "" {
		r.result.Terminal = true
		r.result.TerminalReason = terminalReason
	}

	if r.state == nil {
		return
	}
	if terminalReason != "" {
		r.state.Status = "terminal"
		r.state.TerminalReason = terminalReason
	} else {
		r.state.Status = "error"
	}
	r.state.FailedStep = r.result.FailedStep
	if err := saveRunState(r.statePath, *r.state); err != nil {
		r.result.Terminal = true
		if terminalReason == "" {
			r.result.TerminalReason = fmt.Sprintf("the run state could not be saved (%v); do not resume this run, because that can repeat steps that already finished", err)
		}
		return
	}

	if r.hasRecoverableState() {
		r.result.Recoverable = true
		if !r.opts.OmitResumeCommand {
			r.result.Resume = &ResumeInfo{Command: r.resumeCommand()}
		}
	}
}

func (r *runner) setTerminalReason(reason string) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return
	}
	r.result.Terminal = true
	r.result.TerminalReason = reason
	if r.state != nil {
		r.state.Status = "terminal"
		r.state.TerminalReason = reason
	}
}

func (r *runner) hasRecoverableState() bool {
	if r.state == nil {
		return false
	}
	if r.result != nil && r.result.Terminal {
		return false
	}
	if terminalReasonForState(r.state) != "" {
		return false
	}
	return stateHasResumeCheckpoint(r.state)
}

func stateHasResumeCheckpoint(state *persistedRunState) bool {
	if state == nil {
		return false
	}
	for _, step := range state.Steps {
		if step.Status == "ok" || step.RetryEnabled || step.ContinuedOnError {
			return true
		}
	}
	return state.Hooks != nil && state.Hooks.BeforeAll != nil && state.Hooks.BeforeAll.Status == "ok"
}

func terminalReasonForResult(result *RunResult) string {
	if result == nil {
		return ""
	}
	if reason := strings.TrimSpace(result.TerminalReason); reason != "" {
		return reason
	}
	for _, step := range result.Steps {
		if step.FailureReason != "output_error" || step.ContinuedOnError {
			continue
		}
		label := strings.TrimSpace(step.Name)
		if label == "" {
			label = fmt.Sprintf("%d", step.Index)
		}
		return terminalOutputReason(label)
	}
	return ""
}

func terminalReasonForState(state *persistedRunState) string {
	if state == nil {
		return ""
	}
	if strings.TrimSpace(state.TerminalReason) != "" {
		return state.TerminalReason
	}
	for _, stepKey := range slices.Sorted(maps.Keys(state.Steps)) {
		step := state.Steps[stepKey]
		if step.FailureReason != "output_error" || step.ContinuedOnError {
			continue
		}
		label := strings.TrimSpace(step.Name)
		if label == "" {
			label = stepKey
		}
		return terminalOutputReason(label)
	}
	return ""
}

func terminalOutputReason(label string) string {
	return fmt.Sprintf("step %q command completed but output extraction failed; automatic resume is disabled to avoid repeating possible side effects", label)
}

func terminalTimeoutReason(label string) string {
	return fmt.Sprintf("step %q timed out without retry; automatic resume is disabled because the command may have completed remotely", label)
}

func (r *runner) resumeCommand() string {
	if strings.TrimSpace(r.result.RunID) == "" {
		return ""
	}

	parts := append([]string{"asc"}, r.opts.RootFlags...)
	if readonly.Enabled() {
		parts = append(parts, "--"+readonly.FlagName)
	}
	parts = append(parts, "workflow", "run")
	if strings.TrimSpace(r.opts.WorkflowFile) != "" {
		parts = append(parts, "--file", shellQuote(r.opts.WorkflowFile))
	}
	for _, path := range r.opts.EnvFiles {
		parts = append(parts, "--env-file", shellQuote(path))
	}
	parts = append(parts, shellQuote(r.opts.WorkflowName), "--resume", shellQuote(r.result.RunID))
	return strings.Join(parts, " ")
}

func runHookAndRecord(ctx context.Context, command string, env map[string]string, dryRun bool, stdout, stderr io.Writer) (*HookResult, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil, nil
	}

	start := time.Now()
	err := runHook(ctx, command, env, dryRun, stdout, stderr)

	hr := &HookResult{
		Command:    command,
		DurationMS: time.Since(start).Milliseconds(),
	}
	if dryRun {
		hr.Status = "dry-run"
		if err != nil {
			hr.Status = "error"
			hr.Error = err.Error()
			return hr, err
		}
		return hr, nil
	}
	if err != nil {
		hr.Status = "error"
		hr.Error = err.Error()
		return hr, err
	}

	hr.Status = "ok"
	return hr, nil
}

func appendStepKey(callPath, workflowName string, idx int) string {
	segment := fmt.Sprintf("%s[%d]", workflowName, idx)
	if strings.TrimSpace(callPath) == "" {
		return segment
	}
	return callPath + "/" + segment
}

func failedStepName(name, stepKey string) string {
	if strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return stepKey
}
