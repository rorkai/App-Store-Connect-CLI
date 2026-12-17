package workflow

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

// ValidationCode classifies validation failures.
type ValidationCode string

const (
	ErrAmbiguousEnv                ValidationCode = "ambiguous_env"
	ErrInvalidEnvKey               ValidationCode = "invalid_env_key"
	ErrNoWorkflows                 ValidationCode = "no_workflows"
	ErrInvalidWorkflowName         ValidationCode = "invalid_workflow_name"
	ErrEmptySteps                  ValidationCode = "empty_steps"
	ErrStepNoAction                ValidationCode = "step_no_action"
	ErrStepEmptyRun                ValidationCode = "step_empty_run"
	ErrStepConflict                ValidationCode = "step_run_and_workflow"
	ErrWorkflowNotFound            ValidationCode = "workflow_not_found"
	ErrCyclicReference             ValidationCode = "cyclic_reference"
	ErrStepWithOnRun               ValidationCode = "step_with_on_run"
	ErrStepOutputsOnWorkflow       ValidationCode = "step_outputs_on_workflow"
	ErrStepOutputsRequireName      ValidationCode = "step_outputs_require_name"
	ErrDuplicateOutputProducerName ValidationCode = "duplicate_output_producer_name"
	ErrInvalidOutputName           ValidationCode = "invalid_output_name"
	ErrInvalidOutputExpr           ValidationCode = "invalid_output_expr"
	ErrStepRetryOnWorkflow         ValidationCode = "step_retry_on_workflow"
	ErrStepTimeoutOnWorkflow       ValidationCode = "step_timeout_on_workflow"
	ErrInvalidStepRetry            ValidationCode = "invalid_step_retry"
	ErrInvalidRetryMaxAttempts     ValidationCode = "invalid_retry_max_attempts"
	ErrInvalidRetryDelay           ValidationCode = "invalid_retry_delay"
	ErrInvalidStepTimeout          ValidationCode = "invalid_step_timeout"

	ErrInvalidStepContinueOnError ValidationCode = "invalid_step_continue_on_error"
)

const (
	minRetryAttempts  = 2
	maxRetryAttempts  = 100
	maxPolicyDuration = 24 * time.Hour
)

// ValidationError describes a structured workflow validation failure.
type ValidationError struct {
	Code     ValidationCode `json:"code"`
	Workflow string         `json:"workflow,omitempty"`
	Step     int            `json:"step,omitempty"`
	Path     string         `json:"path,omitempty"`
	Message  string         `json:"message"`
}

func (e *ValidationError) Error() string {
	return e.Message
}

// validWorkflowName matches alphanumeric, hyphens, and underscores, starting with a letter.
var (
	validWorkflowName = &lazyregexp.Regexp{Expr: `^[a-zA-Z][a-zA-Z0-9_-]*$`}
	validOutputName   = &lazyregexp.Regexp{Expr: `^[a-zA-Z][a-zA-Z0-9_]*$`}
	validOutputExpr   = &lazyregexp.Regexp{Expr: `^\$\.[a-zA-Z0-9_]+(?:\.[a-zA-Z0-9_]+)*$`}
)

// Validate checks a Definition for structural errors.
// Returns all validation errors found (not just the first).
func Validate(def *Definition) []*ValidationError {
	var errs []*ValidationError
	validateEnv := func(env map[string]string, path, workflow string, step int) {
		if previous, key, ambiguous := ambiguousEnvironmentKeys(env); ambiguous {
			errs = append(errs, &ValidationError{Code: ErrAmbiguousEnv, Path: path, Workflow: workflow, Step: step, Message: fmt.Sprintf("%s has ambiguous environment keys %q and %q on Windows", path, previous, key)})
		}
		for _, key := range slices.Sorted(maps.Keys(env)) {
			if isBlockedShellStartupEnvKey(key) {
				errs = append(errs, &ValidationError{
					Code:     ErrInvalidEnvKey,
					Path:     path,
					Workflow: workflow,
					Step:     step,
					Message:  fmt.Sprintf("%s contains disallowed environment key %q", path, key),
				})
			}
		}
	}
	validateEnv(def.Env, "env", "", 0)

	if len(def.Workflows) == 0 {
		errs = append(errs, &ValidationError{
			Code:    ErrNoWorkflows,
			Message: "workflow file must define at least one workflow",
		})
		return errs
	}

	// Sort workflow names for deterministic error ordering.
	names := slices.Sorted(maps.Keys(def.Workflows))

	for _, name := range names {
		if !validWorkflowName.MatchString(name) {
			errs = append(errs, &ValidationError{
				Code:     ErrInvalidWorkflowName,
				Workflow: name,
				Message:  fmt.Sprintf("workflow name %q must start with a letter and contain only letters, digits, hyphens, underscores", name),
			})
		}
	}

	outputProducerConflicts := collectOutputProducerConflicts(def)

	for _, name := range names {
		wf := def.Workflows[name]
		validateEnv(wf.Env, workflowValidationPath(name)+".env", name, 0)
		if len(wf.Steps) == 0 {
			errs = append(errs, &ValidationError{
				Code:     ErrEmptySteps,
				Workflow: name,
				Message:  fmt.Sprintf("workflow %q must have at least one step", name),
			})
			continue
		}

		for i, step := range wf.Steps {
			idx := i + 1
			stepPath := fmt.Sprintf("%s.steps[%d]", workflowValidationPath(name), i)
			validateEnv(step.Env, stepPath+".env", name, idx)
			validateEnv(step.With, stepPath+".with", name, idx)
			hasRun := strings.TrimSpace(step.Run) != ""
			hasWorkflow := strings.TrimSpace(step.Workflow) != ""
			hasRawRun := step.Run != ""

			if !hasRun && !hasWorkflow {
				if hasRawRun {
					errs = append(errs, &ValidationError{
						Code:     ErrStepEmptyRun,
						Workflow: name,
						Step:     idx,
						Message:  fmt.Sprintf("workflow %q step %d has empty run command", name, idx),
					})
				} else {
					errs = append(errs, &ValidationError{
						Code:     ErrStepNoAction,
						Workflow: name,
						Step:     idx,
						Message:  fmt.Sprintf("workflow %q step %d must have run or workflow", name, idx),
					})
				}
			}

			if hasRun && hasWorkflow {
				errs = append(errs, &ValidationError{
					Code:     ErrStepConflict,
					Workflow: name,
					Step:     idx,
					Message:  fmt.Sprintf("workflow %q step %d has both run and workflow (only one allowed)", name, idx),
				})
			}

			if hasRun && len(step.With) > 0 {
				errs = append(errs, &ValidationError{
					Code:     ErrStepWithOnRun,
					Workflow: name,
					Step:     idx,
					Message:  fmt.Sprintf("workflow %q step %d has 'with' on a run step (only allowed on workflow steps)", name, idx),
				})
			}

			if step.retryExplicitNull {
				errs = append(errs, &ValidationError{
					Code:     ErrInvalidStepRetry,
					Workflow: name,
					Step:     idx,
					Path:     stepPath + ".retry",
					Message:  fmt.Sprintf("%s must be an object, not null", stepPath+".retry"),
				})
			} else if step.Retry != nil {
				if !hasRun {
					errs = append(errs, &ValidationError{
						Code:     ErrStepRetryOnWorkflow,
						Workflow: name,
						Step:     idx,
						Path:     stepPath + ".retry",
						Message:  fmt.Sprintf("%s is only supported on run steps", stepPath+".retry"),
					})
				} else {
					if step.Retry.MaxAttempts < minRetryAttempts || step.Retry.MaxAttempts > maxRetryAttempts {
						errs = append(errs, &ValidationError{
							Code:     ErrInvalidRetryMaxAttempts,
							Workflow: name,
							Step:     idx,
							Path:     stepPath + ".retry.max_attempts",
							Message:  fmt.Sprintf("%s must be between %d and %d and counts the initial attempt", stepPath+".retry.max_attempts", minRetryAttempts, maxRetryAttempts),
						})
					}
					if _, err := parsePositivePolicyDuration(step.Retry.Delay); err != nil {
						errs = append(errs, &ValidationError{
							Code:     ErrInvalidRetryDelay,
							Workflow: name,
							Step:     idx,
							Path:     stepPath + ".retry.delay",
							Message:  fmt.Sprintf("%s must be a positive duration no greater than %s: %v", stepPath+".retry.delay", maxPolicyDuration, err),
						})
					}
				}
			}

			if step.continueOnErrorExplicitNull {
				errs = append(errs, &ValidationError{
					Code:     ErrInvalidStepContinueOnError,
					Workflow: name,
					Step:     idx,
					Path:     stepPath + ".continue_on_error",
					Message:  fmt.Sprintf("%s must be a boolean, not null", stepPath+".continue_on_error"),
				})
			}

			if step.timeoutExplicitNull {
				errs = append(errs, &ValidationError{
					Code:     ErrInvalidStepTimeout,
					Workflow: name,
					Step:     idx,
					Path:     stepPath + ".timeout",
					Message:  fmt.Sprintf("%s must be a duration string, not null", stepPath+".timeout"),
				})
			} else if step.Timeout != nil {
				if !hasRun {
					errs = append(errs, &ValidationError{
						Code:     ErrStepTimeoutOnWorkflow,
						Workflow: name,
						Step:     idx,
						Path:     stepPath + ".timeout",
						Message:  fmt.Sprintf("%s is only supported on run steps", stepPath+".timeout"),
					})
				} else if _, err := parsePositivePolicyDuration(*step.Timeout); err != nil {
					errs = append(errs, &ValidationError{
						Code:     ErrInvalidStepTimeout,
						Workflow: name,
						Step:     idx,
						Path:     stepPath + ".timeout",
						Message:  fmt.Sprintf("%s must be a positive duration no greater than %s: %v", stepPath+".timeout", maxPolicyDuration, err),
					})
				}
			}

			if len(step.Outputs) > 0 {
				if hasWorkflow {
					errs = append(errs, &ValidationError{
						Code:     ErrStepOutputsOnWorkflow,
						Workflow: name,
						Step:     idx,
						Message:  fmt.Sprintf("workflow %q step %d has 'outputs' on a workflow step (only allowed on run steps)", name, idx),
					})
				}

				trimmedName := strings.TrimSpace(step.Name)
				if trimmedName == "" || !validWorkflowName.MatchString(trimmedName) {
					errs = append(errs, &ValidationError{
						Code:     ErrStepOutputsRequireName,
						Workflow: name,
						Step:     idx,
						Message:  fmt.Sprintf("workflow %q step %d must use a reference-safe 'name' when declaring outputs", name, idx),
					})
				} else {
					if prevWorkflow, exists := outputProducerConflicts[name][idx]; exists {
						errs = append(errs, &ValidationError{
							Code:     ErrDuplicateOutputProducerName,
							Workflow: name,
							Step:     idx,
							Message:  fmt.Sprintf("workflow %q step %d reuses output-producing step name %q already declared in workflow %q", name, idx, trimmedName, prevWorkflow),
						})
					}
				}

				for _, outputName := range slices.Sorted(maps.Keys(step.Outputs)) {
					if !validOutputName.MatchString(outputName) {
						errs = append(errs, &ValidationError{
							Code:     ErrInvalidOutputName,
							Workflow: name,
							Step:     idx,
							Message:  fmt.Sprintf("workflow %q step %d has invalid output name %q", name, idx, outputName),
						})
					}
					if !validOutputExpr.MatchString(strings.TrimSpace(step.Outputs[outputName])) {
						errs = append(errs, &ValidationError{
							Code:     ErrInvalidOutputExpr,
							Workflow: name,
							Step:     idx,
							Message:  fmt.Sprintf("workflow %q step %d output %q must use a JSON path like $.field", name, idx, outputName),
						})
					}
				}
			}

			if hasWorkflow {
				ref := strings.TrimSpace(step.Workflow)
				if _, ok := def.Workflows[ref]; !ok {
					errs = append(errs, &ValidationError{
						Code:     ErrWorkflowNotFound,
						Workflow: name,
						Step:     idx,
						Message:  fmt.Sprintf("workflow %q step %d references unknown workflow %q", name, idx, ref),
					})
				}
			}
		}
	}

	if cycleErr := detectCycles(def); cycleErr != nil {
		errs = append(errs, cycleErr)
	}

	return errs
}

func workflowValidationPath(name string) string {
	if validWorkflowName.MatchString(name) {
		return "workflows." + name
	}
	return "workflows[" + strconv.Quote(name) + "]"
}

func parsePositivePolicyDuration(value string) (time.Duration, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0, fmt.Errorf("duration is %w", inputerror.ErrRequired)
	}
	duration, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("parse duration %q: %w", trimmed, err)
	}
	if duration <= 0 {
		return 0, fmt.Errorf("duration must be greater than zero")
	}
	if duration > maxPolicyDuration {
		return 0, fmt.Errorf("duration exceeds %s", maxPolicyDuration)
	}
	return duration, nil
}

func collectOutputProducerConflicts(def *Definition) map[string]map[int]string {
	conflicts := map[string]map[int]string{}
	reachabilityCache := map[string]map[string]struct{}{}

	for _, root := range slices.Sorted(maps.Keys(def.Workflows)) {
		reachable := workflowsReachableFrom(def, root, reachabilityCache, map[string]bool{})
		seen := map[string]string{}

		reachableNames := slices.Sorted(maps.Keys(reachable))
		for _, workflowName := range reachableNames {
			wf := def.Workflows[workflowName]
			for i, step := range wf.Steps {
				if len(step.Outputs) == 0 {
					continue
				}

				trimmedName := strings.TrimSpace(step.Name)
				if trimmedName == "" || !validWorkflowName.MatchString(trimmedName) {
					continue
				}

				if prevWorkflow, exists := seen[trimmedName]; exists {
					if conflicts[workflowName] == nil {
						conflicts[workflowName] = map[int]string{}
					}
					if _, recorded := conflicts[workflowName][i+1]; !recorded {
						conflicts[workflowName][i+1] = prevWorkflow
					}
					continue
				}

				seen[trimmedName] = workflowName
			}
		}
	}

	return conflicts
}

func workflowsReachableFrom(def *Definition, root string, cache map[string]map[string]struct{}, visiting map[string]bool) map[string]struct{} {
	if reachable, ok := cache[root]; ok {
		return reachable
	}
	if visiting[root] {
		return map[string]struct{}{root: {}}
	}

	visiting[root] = true
	reachable := map[string]struct{}{root: {}}

	if wf, ok := def.Workflows[root]; ok {
		for _, step := range wf.Steps {
			ref := strings.TrimSpace(step.Workflow)
			if ref == "" {
				continue
			}
			for name := range workflowsReachableFrom(def, ref, cache, visiting) {
				reachable[name] = struct{}{}
			}
		}
	}

	delete(visiting, root)
	if len(visiting) == 0 {
		cache[root] = reachable
	}
	return reachable
}

// detectCycles performs DFS across all workflows to find circular references.
// Uses white(0)/gray(1)/black(2) coloring.
func detectCycles(def *Definition) *ValidationError {
	const (
		white = 0
		gray  = 1
		black = 2
	)

	colors := make(map[string]int, len(def.Workflows))
	var path []string

	var dfs func(name string) *ValidationError
	dfs = func(name string) *ValidationError {
		colors[name] = gray
		path = append(path, name)

		wf, ok := def.Workflows[name]
		if !ok {
			path = path[:len(path)-1]
			colors[name] = black
			return nil
		}

		for _, step := range wf.Steps {
			ref := strings.TrimSpace(step.Workflow)
			if ref == "" {
				continue
			}
			switch colors[ref] {
			case gray:
				cycleStart := -1
				for i, p := range path {
					if p == ref {
						cycleStart = i
						break
					}
				}
				cycle := append(slices.Clone(path[cycleStart:]), ref)
				return &ValidationError{
					Code:     ErrCyclicReference,
					Workflow: name,
					Message:  fmt.Sprintf("cyclic workflow reference: %s", strings.Join(cycle, " -> ")),
				}
			case white:
				if err := dfs(ref); err != nil {
					return err
				}
			}
		}

		path = path[:len(path)-1]
		colors[name] = black
		return nil
	}

	sortedNames := slices.Sorted(maps.Keys(def.Workflows))
	for _, name := range sortedNames {
		if colors[name] == white {
			if err := dfs(name); err != nil {
				return err
			}
		}
	}
	return nil
}

func ambiguousEnvironmentKeys(env map[string]string) (string, string, bool) {
	seen := make(map[string]string, len(env))
	for _, key := range slices.Sorted(maps.Keys(env)) {
		identity := environmentKey(key)
		if previous, exists := seen[identity]; exists {
			return previous, key, true
		}
		seen[identity] = key
	}
	return "", "", false
}
