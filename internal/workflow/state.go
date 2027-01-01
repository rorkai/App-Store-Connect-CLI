package workflow

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/credentialenv"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

type persistedHookState struct {
	Command string `json:"command,omitempty"`
	Status  string `json:"status,omitempty"`
}

type persistedRunHooks struct {
	BeforeAll *persistedHookState `json:"before_all,omitempty"`
	AfterAll  *persistedHookState `json:"after_all,omitempty"`
}

type persistedStepState struct {
	Name           string            `json:"name,omitempty"`
	Workflow       string            `json:"workflow,omitempty"`
	ParentWorkflow string            `json:"parent_workflow,omitempty"`
	Status         string            `json:"status,omitempty"`
	FailureReason  string            `json:"failure_reason,omitempty"`
	Error          string            `json:"error,omitempty"`
	RetryEnabled   bool              `json:"retry_enabled,omitempty"`
	Attempts       []AttemptResult   `json:"attempts,omitempty"`
	Outputs        map[string]string `json:"outputs,omitempty"`

	ContinuedOnError bool `json:"continued_on_error,omitempty"`
}

type persistedRunState struct {
	RunID          string            `json:"run_id"`
	Workflow       string            `json:"workflow"`
	WorkflowFile   string            `json:"workflow_file,omitempty"`
	DefinitionHash string            `json:"definition_hash,omitempty"`
	Params         map[string]string `json:"params,omitempty"`
	OmittedParams  []string          `json:"omitted_params,omitempty"`
	// ShadowedParams are the omitted parameters for which the environment had
	// another value when the run started.
	ShadowedParams []string                      `json:"shadowed_params,omitempty"`
	Status         string                        `json:"status,omitempty"`
	FailedStep     string                        `json:"failed_step,omitempty"`
	TerminalReason string                        `json:"terminal_reason,omitempty"`
	Hooks          *persistedRunHooks            `json:"hooks,omitempty"`
	Steps          map[string]persistedStepState `json:"steps,omitempty"`
	CreatedAt      string                        `json:"created_at,omitempty"`
	UpdatedAt      string                        `json:"updated_at,omitempty"`
}

func newPersistedRunState(workflowName, workflowFile, definitionHash string, params map[string]string) (persistedRunState, error) {
	runID, err := generateRunID(workflowName)
	if err != nil {
		return persistedRunState{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	params = cloneStringMap(params)
	omitted := secretParams(params)
	for _, name := range omitted {
		delete(params, name)
	}
	return persistedRunState{
		RunID:          runID,
		Workflow:       workflowName,
		WorkflowFile:   workflowFile,
		DefinitionHash: definitionHash,
		Params:         params,
		OmittedParams:  omitted,
		Status:         "running",
		Steps:          map[string]persistedStepState{},
		CreatedAt:      now,
		UpdatedAt:      now,
	}, nil
}

// IsSecretParam reports whether the value of a parameter is kept out of the run
// file, so that a resume may provide it again.
func IsSecretParam(name string) bool {
	return credentialenv.IsSecret(environmentKey(name))
}

// hasSecret reports whether asc would use value. It trims credentials, but a
// password may consist of spaces.
func hasSecret(name, value string) bool {
	if strings.HasSuffix(environmentKey(name), "_PASSWORD") {
		return value != ""
	}
	return strings.TrimSpace(value) != ""
}

func secretParams(params map[string]string) []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(params)) {
		if IsSecretParam(name) && hasSecret(name, params[name]) {
			names = append(names, name)
		}
	}
	return names
}

func loadRunState(path string) (_ *persistedRunState, returnErr error) {
	root, name, err := openRunStateRoot(path)
	if err != nil {
		return nil, fmt.Errorf("read workflow run state: %w", err)
	}
	defer func() {
		returnErr = errors.Join(returnErr, root.Close())
	}()
	data, found, err := root.ReadFileOptional(name)
	if err != nil {
		return nil, fmt.Errorf("read workflow run state: %w", err)
	}
	if !found {
		return nil, nil
	}
	var state persistedRunState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, markError(fmt.Errorf("parse workflow run state: %w", err), ErrResumeRejected)
	}
	if previous, key, ambiguous := ambiguousEnvironmentKeys(state.Params); ambiguous {
		return nil, markError(fmt.Errorf("workflow: saved run parameters have ambiguous environment keys %q and %q on Windows", previous, key), ErrResumeRejected)
	}
	if state.Steps == nil {
		state.Steps = map[string]persistedStepState{}
	}
	return &state, nil
}

func saveRunState(path string, state persistedRunState) (returnErr error) {
	state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal workflow run state: %w", err)
	}
	root, name, err := openRunStateRoot(path)
	if err != nil {
		return fmt.Errorf("write workflow run state: %w", err)
	}
	defer func() {
		returnErr = errors.Join(returnErr, root.Close())
	}()
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return fmt.Errorf("create workflow run state directory: %w", err)
	}
	if err := root.WriteFile(name, data, 0o600); err != nil {
		return fmt.Errorf("write workflow run state: %w", err)
	}
	return nil
}

// openRunStateRoot anchors run state at the directory holding the state
// directory, so a symlink at the state directory or file cannot redirect it.
func openRunStateRoot(path string) (rootfs.Root, string, error) {
	stateDir := filepath.Dir(path)
	root, err := rootfs.New(filepath.Dir(stateDir))
	if err != nil {
		return rootfs.Root{}, "", err
	}
	return root, filepath.Join(filepath.Base(stateDir), filepath.Base(path)), nil
}

func runStateFilePath(stateDir, runID string) string {
	return filepath.Join(stateDir, sanitizeStateToken(runID)+".json")
}

func definitionFingerprint(def *Definition) (string, error) {
	data, err := json.Marshal(def)
	if err != nil {
		return "", fmt.Errorf("marshal workflow definition: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func generateRunID(workflowName string) (string, error) {
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", fmt.Errorf("generate run id: %w", err)
	}
	return fmt.Sprintf(
		"%s-%s-%s",
		sanitizeStateToken(workflowName),
		time.Now().UTC().Format("20060102T150405Z"),
		hex.EncodeToString(suffix[:]),
	), nil
}

func sanitizeStateToken(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "unknown"
	}
	var b strings.Builder
	for _, r := range trimmed {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	result := strings.Trim(b.String(), "._")
	if result == "" {
		return "unknown"
	}
	return result
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
