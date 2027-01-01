package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	wf "github.com/rudrankriyam/App-Store-Connect-CLI/internal/workflow"
)

// NewWorkflowCommand returns the top-level workflow command group.
func NewWorkflowCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "workflow",
		ShortUsage: "asc workflow <subcommand> [flags]",
		ShortHelp:  "Run multi-step automation workflows.",
		LongHelp: `Define named, multi-step automation sequences in .asc/workflow.json.
Each workflow composes existing asc commands and shell commands.
The file supports JSONC comments ('//' and '/* */').
Hooks are supported at the definition level: before_all, after_all, and error.
stdout is JSON-only; step/hook command output streams to stderr.
Commands run via bash (with pipefail) when available, otherwise sh; at least one must be in PATH.
On failure, stdout remains JSON-only and includes a top-level error message plus hook results.

Security note:
  Workflows intentionally execute arbitrary shell commands.
  Only run workflow files you trust (especially when using --file).
  Treat .asc/workflow.json like code: review it before running.
  Be careful with --file: it can point to any path, not just .asc/workflow.json.
  Steps inherit your process environment; be careful with secrets.
  Declared step outputs are persisted in the run-state file; do not map secrets into outputs.
  In CI, avoid running workflows on untrusted PRs with secrets/tokens.
  asc workflow validate checks structure, not safety of commands.

Tips:
  Use asc workflow validate before running a new workflow file.
  Preview the plan with asc workflow run --dry-run <name>.
  Run-step outputs can be referenced later as ${steps.resolve_build.BUILD_ID}.
  Run steps can opt into bounded retry with retry.max_attempts and retry.delay, plus a per-attempt timeout.
  Retry uses a fixed delay with no jitter; choose it only for commands that are safe to repeat.
  Output-producing step names only need to stay unique across workflows that can execute together in the same run graph.
  For asc commands that declare outputs, usually pass --output json.
  A proven local Xcode -> TestFlight shape is: asc builds next-build-number --app $APP_ID -> asc xcode archive -> asc xcode export -> asc publish testflight --group ... --wait.

Example workflow file (.asc/workflow.json):

{
  "env": {
    "APP_ID": "123456789",
    "VERSION": "1.0.0"
  },
  "before_all": "asc auth status",
  "after_all": "echo workflow_done",
  "error": "echo workflow_failed",
  "workflows": {
    "beta": {
      "description": "Distribute the latest iOS build to a TestFlight group",
      "env": {
        "GROUP_ID": ""
      },
      "steps": [
        {
          "name": "resolve_build",
          "run": "asc builds info --app $APP_ID --latest --platform IOS --output json",
          "outputs": {
            "BUILD_ID": "$.data.id"
          }
        },
        {
          "name": "add_build_to_group",
          "run": "asc builds add-groups --build-id ${steps.resolve_build.BUILD_ID} --group $GROUP_ID",
          "retry": {
            "max_attempts": 6,
            "delay": "10s"
          },
          "timeout": "2m"
        }
      ]
    },
    "release": {
      "description": "Run the canonical App Store publish flow",
      "steps": [
        {
          "workflow": "preflight",
          "with": {
            "NOTE": "running private sub-workflow"
          }
        },
        {
          "name": "publish",
          "run": "asc publish appstore --app $APP_ID --ipa ./build/MyApp.ipa --version $VERSION --submit --confirm"
        }
      ]
    },
    "preflight": {
      "private": true,
      "description": "Private helper workflow (callable only via workflow steps)",
      "steps": [
        {
          "name": "preflight",
          "run": "echo \"$NOTE\""
        }
      ]
    }
  }
}

After running the release workflow, monitor submission progress with:
  asc status --app "APP_ID"

Try it:
  asc workflow validate
  asc workflow list
  asc workflow run --dry-run beta
  asc workflow run beta GROUP_ID:abcdef
  asc workflow run beta --resume beta-20260312T120000Z-deadbeef

More docs:
  https://github.com/rorkai/App-Store-Connect-CLI/blob/main/docs/WORKFLOWS.md

Examples:
  asc workflow list
  asc workflow validate
  asc workflow run beta
  asc workflow run beta SUBMIT_BETA:true
  asc workflow run release VERSION:2.1.0
  asc workflow run --dry-run beta
  asc workflow run beta --resume beta-20260312T120000Z-deadbeef`,
	},
		workflowRunCommand(d),
		workflowValidateCommand(d),
		workflowListCommand(d),
	)
}

func workflowRunCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("workflow run", flag.ExitOnError)
	filePath := fs.String("file", wf.DefaultPath, "Path to workflow.json")
	dryRun := fs.Bool("dry-run", false, "Preview steps without executing")
	pretty := fs.Bool("pretty", false, "Pretty-print JSON output")
	resume := fs.String("resume", "", "Resume a prior workflow run by run ID")
	progressFile := fs.String("progress-file", "", "Stream lifecycle events as JSONL to a new file")
	var envFiles shared.MultiStringFlag
	fs.Var(&envFiles, "env-file", "Load KEY=VALUE environment variables from a file (repeatable)")

	return &ffcli.Command{
		Name:       "run",
		ShortUsage: "asc workflow run [flags] <name> [KEY:VALUE ...]",
		ShortHelp:  "Run a named workflow.",
		LongHelp: `Run a named workflow from workflow.json.

Run state is persisted in a repo-local runs directory next to the workflow file.
Use --resume with the emitted run ID to continue a partially completed run without
rerunning already-persisted successful steps. A run that finished successfully
cannot be resumed.
Resume reuses saved params and persisted outputs. The workflow name is required
and must match the original run. Use the original workflow file; if the run used
--file, repeat that flag with the same path when resuming.
Do not pass KEY:VALUE params with --resume, except secrets that were params of
the run.
The run file keeps only the name of a param that is a secret asc reads, such as
ASC_BEARER_TOKEN or ASC_PRIVATE_KEY. To resume, pass it again, export it, or use
--env-file. A run file from an earlier version can still hold the value; passing
the param again on a resume removes it.
If a step declares "outputs", the command must emit JSON on stdout; for asc commands,
usually pass --output json.
stdout stays machine-parseable JSON even on failure; step and hook output streams to stderr.
Use --progress-file with a new file for live JSONL run, step, and attempt events.
Events use native run and step IDs and omit commands, outputs, and environment values.
Later progress write failures warn without changing the workflow outcome.
Retry is opt-in on run steps. retry.max_attempts counts the initial attempt and
retry.delay is a fixed delay between failures. timeout applies to each attempt.
Attempt counts and delays are written to stderr and attempt outcomes are included
in the structured result and persisted run state.
Failed-attempt diagnostics alone do not make a run resumable; recovery requires
a successful checkpoint or a retry-enabled failed step.
If a successful command produces invalid declared outputs, the run is terminal and
--resume refuses to repeat the possibly mutating command.
A timeout without retry is also terminal because the command may have completed
remotely. A step with retry and timeout remains resumable because retry is the
explicit repeat-safety opt-in.
Workflow-call steps and before_all/after_all/error hooks do not accept retry or timeout.
Omit retry or timeout to disable it; explicit null values are invalid.

Environment files:
  --env-file loads variables from a file; repeat it to load several, and a later
  file overrides an earlier one. No file is loaded unless named with --env-file.
  A file value acts like a variable exported before the run: a variable already
  set in the process environment is never overridden by a file, and workflow env,
  step env, and KEY:VALUE params override file values.
  Format: one KEY=VALUE per line, with an optional leading "export ". Blank lines
  and lines starting with # are ignored. Matching single or double quotes around
  a value are removed. There is no interpolation, no escape sequences, and no
  multi-line values. A line that does not fit is a usage error naming the file
  and line number; values are never printed.
  Env files are not saved in run state; pass them again with --resume, as the
  printed resume command does.

Authentication:
  asc commands in steps and hooks use the --profile and --strict-auth of this
  run. ASC_PROFILE or ASC_STRICT_AUTH in workflow env, step env, or a KEY:VALUE
  param overrides the flag. With --profile, a step or hook whose env or params
  set ASC_KEY_ID, ASC_BEARER_TOKEN, or ASC_BEARER_TOKEN_COMMAND runs with those
  credentials and no profile. A complete key set there also comes before the
  config file when ASC_BYPASS_KEYCHAIN is on. Repeat the flags with --resume,
  as the printed resume command does.

Security note:
  Workflows intentionally execute arbitrary shell commands.
  Only run workflow files you trust (especially when using --file).
  In CI, avoid running workflows on untrusted PRs with secrets/tokens.
  Declared step outputs are persisted in the run-state file; do not map secrets into outputs.

Tip: See "asc workflow --help" for a complete workflow.json example and file format tips.

Examples:
  asc workflow run beta
  asc workflow run beta GROUP_ID:abcdef
  asc workflow run --env-file ./release.env beta
  asc workflow run --dry-run beta
  asc workflow run beta --resume beta-20260312T120000Z-deadbeef
  asc workflow run --file ./release-workflow.json beta --resume beta-20260312T120000Z-deadbeef`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			terminated := len(args) > 0 && args[0] == shared.FlagTerminatorSentinel
			if terminated {
				args = args[1:]
			}
			if len(args) == 0 {
				return d.MissingUsageError("workflow name is required")
			}

			workflowName := args[0]
			paramArgs, err := parseRunTailArgs(d, args[1:], fs, terminated)
			if err != nil {
				return err
			}

			absPath, err := workflowFilePath(d, strings.TrimSpace(*filePath))
			if err != nil {
				return fmt.Errorf("workflow run: resolve path: %w", err)
			}

			def, err := wf.Load(absPath)
			if err != nil {
				return classifyWorkflowLoadError(fmt.Errorf("workflow run: %w", err))
			}

			params, err := wf.ParseParams(paramArgs)
			if err != nil {
				return d.UsageErr(fmt.Errorf("%w", err))
			}
			if shared.FlagProvided(fs, "resume") && strings.TrimSpace(*resume) == "" {
				return d.UsageError("--resume requires a value")
			}
			if *dryRun && strings.TrimSpace(*resume) != "" {
				return d.InvalidUsageError("--resume cannot be used with --dry-run")
			}
			if strings.TrimSpace(*resume) != "" {
				for name := range params {
					if !wf.IsSecretParam(name) {
						return d.UsageError("resume runs do not accept additional KEY:VALUE parameters")
					}
				}
			}

			envFilePaths := make([]string, len(envFiles))
			for i, path := range envFiles {
				envFilePaths[i] = d.OSPath(path)
			}
			fileEnv, err := wf.LoadEnvFiles(envFilePaths)
			if err != nil {
				return d.UsageErr(fmt.Errorf("--env-file: %w", err))
			}

			if envFilePaths, err = absoluteEnvFiles(d, envFiles); err != nil {
				return fmt.Errorf("workflow run: resolve path: %w", err)
			}

			progressSet := shared.FlagProvided(fs, "progress-file")
			if progressSet && strings.TrimSpace(*progressFile) == "" {
				return d.InvalidUsageError("--progress-file must not be empty")
			}
			progress, err := d.OpenProgressFile(*progressFile)
			if err != nil {
				return d.UsageErr(fmt.Errorf("--progress-file: %w", err))
			}
			defer progress.Close()
			var observe func(wf.ProgressEvent)
			if progress != nil {
				observe = func(event wf.ProgressEvent) { progress.Emit(event) }
			}
			stateDir := filepath.Join(filepath.Dir(absPath), "runs")

			rootFlags, quotable := shared.RootFlagsForNextCommand()
			result, err := wf.Run(ctx, def, wf.RunOptions{
				WorkflowName: workflowName,
				Params:       params,
				FileEnv:      fileEnv,
				FlagEnv:      shared.RootAuthEnvironment(),
				RootFlags:    rootFlags,
				EnvFiles:     envFilePaths,
				DryRun:       *dryRun,
				WorkflowFile: absPath,
				StateDir:     stateDir,
				ResumeRunID:  strings.TrimSpace(*resume),

				OmitResumeCommand: !quotable,
				Progress:          observe,
				// Keep stdout machine-parseable JSON; stream step output to stderr.
				Stdout: d.IO.ChildStderr(),
				Stderr: d.IO.ChildStderr(),
			})
			if err != nil {
				if result != nil {
					_ = printJSON(d.IO.Out, result, *pretty)
					return shared.NewReportedError(classifyWorkflowRunError(err))
				}
				return classifyWorkflowRunError(fmt.Errorf("workflow run: %w", err))
			}

			return printJSON(d.IO.Out, result, *pretty)
		},
	}
}

// workflowFilePath returns the absolute path of the file that path names. In
// "link/../workflow.json" the ".." leaves the folder the link points to, so a
// lexically cleaned path can name another workflow file.
func workflowFilePath(d *shared.Deps, path string) (string, error) {
	cleaned, err := d.Abs(path)
	if err != nil || !strings.Contains(path, "..") {
		return cleaned, err
	}
	absolute, err := absoluteEnvFiles(d, []string{path})
	if err != nil {
		return "", err
	}
	dir, name := filepath.Split(absolute[0])
	actual, err := os.Stat(dir)
	if err != nil {
		// Reading this path reports the missing folder.
		return absolute[0], nil
	}
	if lexical, err := os.Stat(filepath.Dir(cleaned)); err == nil && os.SameFile(actual, lexical) {
		return cleaned, nil
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, name), nil
}

// absoluteEnvFiles returns paths that open the same files from any folder. A
// path with ".." is not cleaned, because the element before it can be a
// symbolic link.
func absoluteEnvFiles(d *shared.Deps, paths []string) ([]string, error) {
	absolute := make([]string, len(paths))
	for i, path := range paths {
		switch {
		case filepath.IsAbs(path):
			absolute[i] = path
		case strings.Contains(path, "..") && filepath.VolumeName(path) == "" && !os.IsPathSeparator(path[0]):
			wd, err := d.Getwd()
			if err != nil {
				return nil, err
			}
			absolute[i] = wd + string(filepath.Separator) + path
		default:
			resolved, err := d.Abs(path)
			if err != nil {
				return nil, err
			}
			absolute[i] = resolved
		}
	}
	return absolute, nil
}

func workflowValidateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("workflow validate", flag.ExitOnError)
	filePath := fs.String("file", wf.DefaultPath, "Path to workflow.json")
	output := shared.BindOutputFlagsWithAllowed(fs, "output", "json", "Output format: json", "json")

	return &ffcli.Command{
		Name:       "validate",
		ShortUsage: "asc workflow validate [flags]",
		ShortHelp:  "Validate workflow.json for errors and cycles.",
		LongHelp: `Validate workflow.json for structure, references, cycles, output declarations, and run-step retry/timeout policies.
This checks schema and wiring only; it does not assess shell-command safety.

Examples:
  asc workflow validate
  asc workflow validate --output json
  asc workflow validate --file ./.asc/workflow.json --output json --pretty`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(_ context.Context, args []string) error {
			absPath, err := workflowFilePath(d, strings.TrimSpace(*filePath))
			if err != nil {
				return fmt.Errorf("workflow validate: resolve path: %w", err)
			}

			def, err := wf.LoadUnvalidated(absPath)
			if err != nil {
				return classifyWorkflowLoadError(fmt.Errorf("workflow validate: %w", err))
			}

			errs := wf.Validate(def)

			type validationResult struct {
				Valid  bool                  `json:"valid"`
				Errors []*wf.ValidationError `json:"errors,omitempty"`
			}
			result := validationResult{
				Valid:  len(errs) == 0,
				Errors: errs,
			}

			if printErr := d.PrintOutput(result, *output.Output, *output.Pretty); printErr != nil {
				return printErr
			}

			if !result.Valid {
				return shared.NewReportedError(
					shared.WithDiagnostic(
						shared.NewValidationError(fmt.Errorf("workflow validate: found %d error(s)", len(errs))),
						shared.DiagnosticInvalidInput,
						"--file",
					),
				)
			}
			return nil
		},
	}
}

func workflowListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("workflow list", flag.ExitOnError)
	filePath := fs.String("file", wf.DefaultPath, "Path to workflow.json")
	pretty := fs.Bool("pretty", false, "Pretty-print JSON output")
	all := fs.Bool("all", false, "Include private workflows in listing")

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc workflow list [flags]",
		ShortHelp:  "List available workflows.",
		LongHelp: `List public workflows from workflow.json.
Use --all to include private helper workflows.

Examples:
  asc workflow list
  asc workflow list --all`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(_ context.Context, args []string) error {
			absPath, err := workflowFilePath(d, strings.TrimSpace(*filePath))
			if err != nil {
				return fmt.Errorf("workflow list: resolve path: %w", err)
			}

			def, err := wf.LoadUnvalidated(absPath)
			if err != nil {
				return classifyWorkflowLoadError(fmt.Errorf("workflow list: %w", err))
			}

			type workflowInfo struct {
				Name        string `json:"name"`
				Description string `json:"description,omitempty"`
				Private     bool   `json:"private,omitempty"`
				StepCount   int    `json:"step_count"`
			}

			workflows := make([]workflowInfo, 0, len(def.Workflows))
			for name, w := range def.Workflows {
				if w.Private && !*all {
					continue
				}
				workflows = append(workflows, workflowInfo{
					Name:        name,
					Description: w.Description,
					Private:     w.Private,
					StepCount:   len(w.Steps),
				})
			}

			sort.Slice(workflows, func(i, j int) bool {
				return workflows[i].Name < workflows[j].Name
			})

			return printJSON(d.IO.Out, workflows, *pretty)
		},
	}
}

// parseRunTailArgs reads the parameters and flags after the workflow name.
// When a -- came before the name, terminated is true and a flag here is
// refused: applying it would ignore the --, and dropping it could turn a dry
// run into a real one.
func parseRunTailArgs(d *shared.Deps, args []string, fs *flag.FlagSet, terminated bool) ([]string, error) {
	params := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		token := args[i]
		if token == "--" {
			params = append(params, args[i+1:]...)
			break
		}

		if terminated && isRunTailFlagToken(token) {
			return nil, d.UsageErrorf("%q comes after --, so it is not read as a flag; pass it before --", token)
		}
		if strings.HasPrefix(token, "--") {
			nameValue := strings.TrimPrefix(token, "--")
			name, value, hasValue := strings.Cut(nameValue, "=")

			switch name {
			case "dry-run", "pretty":
				if !hasValue {
					value = "true"
				}
				if err := fs.Set(name, value); err != nil {
					return nil, d.InvalidUsageErrorf("invalid value for --%s: %v", name, err)
				}
				continue
			case "file", "resume", "env-file", "progress-file":
				if !hasValue {
					if i+1 >= len(args) {
						return nil, d.UsageErrorf("--%s requires a value", name)
					}
					if isRunTailFlagToken(args[i+1]) || strings.HasPrefix(args[i+1], "--") {
						return nil, d.UsageErrorf("--%s requires a value", name)
					}
					i++
					value = args[i]
				}
				if strings.TrimSpace(value) == "" {
					return nil, d.UsageErrorf("--%s requires a value", name)
				}
				if err := fs.Set(name, value); err != nil {
					return nil, d.InvalidUsageErrorf("invalid value for --%s: %v", name, err)
				}
				continue
			default:
				return nil, d.UsageErrorf("unknown flag %q", token)
			}
		}

		if strings.HasPrefix(token, "-") {
			return nil, d.UsageErrorf("unknown flag %q", token)
		}

		params = append(params, token)
	}
	return params, nil
}

func isRunTailFlagToken(token string) bool {
	if !strings.HasPrefix(token, "--") {
		return false
	}
	nameValue := strings.TrimPrefix(token, "--")
	name, _, _ := strings.Cut(nameValue, "=")
	switch name {
	case "dry-run", "pretty", "file", "resume", "env-file", "progress-file":
		return true
	default:
		return false
	}
}

const workflowFileRecovery shared.JSONHint = "Create .asc/workflow.json (see https://github.com/rorkai/App-Store-Connect-CLI/blob/main/docs/WORKFLOWS.md), or pass --file with the path to an existing workflow file."

// classifyWorkflowLoadError marks a missing, unreadable, malformed, or
// invalid workflow file as a user input problem on --file. The message and
// exit code are unchanged.
func classifyWorkflowLoadError(err error) error {
	var validationErr *wf.ValidationError
	switch {
	case errors.Is(err, os.ErrNotExist):
		return shared.WithDiagnostic(shared.WithRecoveryHints(shared.NewValidationError(err), string(workflowFileRecovery), workflowFileRecovery), shared.DiagnosticFileNotFound, "--file")
	case errors.Is(err, os.ErrPermission):
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticFilePermissionDenied, "--file")
	case errors.Is(err, wf.ErrWorkflowParseJSON), errors.As(err, &validationErr):
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticFileInvalidFormat, "--file")
	default:
		return err
	}
}

// classifyWorkflowRunError marks expected workflow run failures: a user
// command that failed or exceeded its step timeout, an unavailable step output,
// an unknown or private workflow name, and a --resume run that does not exist or
// cannot be resumed.
// Cancellations already match their context errors. The message and exit code
// are unchanged.
func classifyWorkflowRunError(err error) error {
	switch {
	case errors.Is(err, wf.ErrCommandFailed), errors.Is(err, wf.ErrStepOutputUnavailable):
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticDependencyFailed, "")
	case errors.Is(err, wf.ErrUnknownWorkflow):
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticResourceNotFound, "")
	case errors.Is(err, wf.ErrPrivateWorkflow):
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "")
	case errors.Is(err, wf.ErrResumeRunNotFound):
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticResourceNotFound, "--resume")
	case errors.Is(err, wf.ErrResumeRejected):
		return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "--resume")
	default:
		return err
	}
}

// printJSON encodes data as JSON to the writer.
func printJSON(w io.Writer, data any, pretty bool) error {
	enc := json.NewEncoder(w)
	if pretty {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(data)
}
