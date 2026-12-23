package shots

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/screenshots"
)

type shotsMatrixCommandDependencies struct {
	loadPlan  func(string) (*screenshots.MatrixPlan, error)
	runMatrix func(context.Context, string, *screenshots.MatrixPlan, screenshots.MatrixOptions) (*screenshots.MatrixResult, error)
}

// NewShotsMatrixCommand returns the local screenshot matrix subcommand.
func NewShotsMatrixCommand(d *shared.Deps) *ffcli.Command {
	return shotsMatrixCommandWithDependencies(d, shotsMatrixCommandDependencies{
		loadPlan:  screenshots.LoadMatrixPlan,
		runMatrix: screenshots.RunMatrix,
	})
}

func shotsMatrixCommandWithDependencies(d *shared.Deps, dependencies shotsMatrixCommandDependencies) *ffcli.Command {
	fs := d.NewFlagSet("matrix", flag.ExitOnError)
	planPath := fs.String("plan", ".asc/screenshots-matrix.json", "Path to screenshot matrix plan JSON")
	maxConcurrency := fs.Int("max-concurrency", 0, "Override matrix worker count (1-8; 0 uses plan value)")
	maxAttempts := fs.Int("max-attempts", 0, "Override total attempts per cell (1-3; 0 uses plan value)")
	retryBackoff := fs.Duration("retry-backoff", 0, "Override retry backoff duration (0 uses plan value unless explicitly set)")
	progressFile := fs.String("progress-file", "", "Stream lifecycle events as JSONL to a new file")
	resume := fs.Bool("resume", false, "Skip cells whose settings, plan inputs, and images are unchanged since a run with --resume")
	devices := shared.BindOnceCSVFlag(fs, "device", "Capture only these plan device ID(s), comma-separated")
	locales := shared.BindOnceCSVFlag(fs, "locale", "Capture only these plan locale(s), comma-separated")
	variants := shared.BindOnceCSVFlag(fs, "content-variant", "Capture only these plan content variant ID(s), comma-separated")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "matrix",
		ShortUsage: "asc screenshots matrix [--plan .asc/screenshots-matrix.json] [flags]",
		ShortHelp:  "Capture a bounded local screenshot matrix and write an offline review.",
		LongHelp: `Capture an existing screenshot plan across device, locale, appearance,
and content-variant axes.

Target simulators must already exist and be booted. This command is local-only:
it does not upload screenshots or change App Store Connect state. Every run
writes review/manifest.json and review/index.html, including failed cells.
Required AXe capabilities, and that AXe can load the selected Xcode's
simulator frameworks, are checked before simulator settings or app launches
change. An unmet requirement is reported on stderr and marks affected cells
as preflight failures.

A plan device names one simulator with "udid", or a pool of identical
simulators with "udids". Each of the device's cells is captured once, by
whichever pool simulator is free. Set the concurrency to at least the pool
size to use all of them.

A content variant can set "steps", in the base plan's step format, to replace
the base plan's steps for its cells.

Set defaults.failure_screenshot in the base plan to true to retain the current
simulator display after each failed step, including attempts followed by a
successful retry. The five-second capture budget respects cancellation; the
original failure remains. Evidence paths are relative to rawDir. A display
capture may show another app or the home screen; it does not relaunch the app.

A base plan's defaults.status_bar is applied once per cell and cleared after
it (needs AXe 2.0+ and Xcode 27+).
A base plan's defaults.location is applied before each cell attempt and
remains set after the run. Each cell's location receipt reports command
acknowledgement; use app readback to verify delivery.

Use --resume to capture only what changed. List what the screenshots depend on
in the plan's "inputs", such as the built app: files or directories, relative
to the plan. A cell is skipped when its plan settings, simulator model and
runtime, and the inputs' content match the last run with --resume and its
images are unmodified. The command does not install the app, so install a new
build first. Skipped cells succeed with "skipped": true and zero attempts.

Use --device, --locale, and --content-variant to capture part of the plan. The
result and review then cover only the selected cells.

Use --max-concurrency, --max-attempts, and --retry-backoff to override the
execution values in the matrix plan.

Use --progress-file with a new file for live JSONL attempt events and final
cell and run states. Cell IDs match the final receipt. Terminal cell events
follow artifact verification and cleanup. Provider identifiers, launch arguments,
paths, and subprocess output are omitted. Later progress write failures warn
without changing the matrix outcome; final stdout output is unchanged.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}

			maxConcurrencySet := false
			maxAttemptsSet := false
			retryBackoffSet := false
			progressSet := false
			fs.Visit(func(value *flag.Flag) {
				switch value.Name {
				case "max-concurrency":
					maxConcurrencySet = true
				case "max-attempts":
					maxAttemptsSet = true
				case "progress-file":
					progressSet = true
				case "retry-backoff":
					retryBackoffSet = true
				}
			})
			planValue := *planPath
			if strings.TrimSpace(planValue) == "" {
				return d.RequiredFlag("--plan")
			}
			// Both flags advertise "0 uses plan value". Honor that sentinel
			// instead of rejecting it, so a script computing an override can
			// pass 0 to defer to the plan. Only a stated non-zero value counts
			// as an override, and it must fall inside the documented range.
			if *maxConcurrency == 0 {
				maxConcurrencySet = false
			}
			if *maxAttempts == 0 {
				maxAttemptsSet = false
			}
			if maxConcurrencySet && (*maxConcurrency < 1 || *maxConcurrency > 8) {
				fmt.Fprintln(d.IO.ErrOut, "Error: --max-concurrency must be between 1 and 8 when set")
				return shared.InvalidValueUsageError("--max-concurrency")
			}
			if maxAttemptsSet && (*maxAttempts < 1 || *maxAttempts > 3) {
				fmt.Fprintln(d.IO.ErrOut, "Error: --max-attempts must be between 1 and 3 when set")
				return shared.InvalidValueUsageError("--max-attempts")
			}
			if *retryBackoff < 0 {
				fmt.Fprintln(d.IO.ErrOut, "Error: --retry-backoff must be >= 0")
				return shared.InvalidValueUsageError("--retry-backoff")
			}

			if progressSet && strings.TrimSpace(*progressFile) == "" {
				return d.InvalidUsageError("--progress-file must not be empty")
			}

			filters := make(map[string][]string)
			for _, filter := range []struct {
				name  string
				value *shared.OnceCSVValue
			}{{"--device", devices}, {"--locale", locales}, {"--content-variant", variants}} {
				filters[filter.name] = shared.SplitCSV(filter.value.String())
				if filter.value.Provided() && len(filters[filter.name]) == 0 {
					return d.InvalidUsageError(filter.name + " must not be empty")
				}
			}

			absPlanPath, err := d.Abs(planValue)
			if err != nil {
				return fmt.Errorf("screenshots matrix: resolve plan path: %w", err)
			}
			matrixPlan, err := dependencies.loadPlan(absPlanPath)
			if err != nil {
				if errors.Is(err, screenshots.ErrMatrixPlanParseJSON) || errors.Is(err, screenshots.ErrMatrixPlanRead) {
					return reportMatrixUsageError(d, err, "--plan")
				}
				return fmt.Errorf("screenshots matrix: %w", err)
			}
			var progress *shared.ProgressFile
			defer func() { progress.Close() }()
			var prepareProgress func([]string) error
			var observe func(screenshots.MatrixProgressEvent)
			var progressPath string
			if *progressFile != "" {
				progressPath, err = d.Abs(*progressFile)
				if err != nil {
					return d.UsageErr(fmt.Errorf("--progress-file: %w", err))
				}
				prepareProgress = func(outputPaths []string) error {
					if err := screenshots.ValidateMatrixProgressPath(progressPath, outputPaths); err != nil {
						return d.UsageErr(fmt.Errorf("--progress-file: %w", err))
					}
					var err error
					progress, err = d.OpenProgressFile(progressPath)
					if err != nil {
						return d.UsageErr(fmt.Errorf("--progress-file: %w", err))
					}
					return nil
				}
				observe = func(event screenshots.MatrixProgressEvent) { progress.Emit(event) }
			}
			result, runErr := dependencies.runMatrix(ctx, absPlanPath, matrixPlan, screenshots.MatrixOptions{
				MaxConcurrency:    *maxConcurrency,
				MaxConcurrencySet: maxConcurrencySet,
				MaxAttempts:       *maxAttempts,
				MaxAttemptsSet:    maxAttemptsSet,
				RetryBackoff:      *retryBackoff,
				RetryBackoffSet:   retryBackoffSet,
				Resume:            *resume,
				Devices:           filters["--device"],
				Locales:           filters["--locale"],
				ContentVariants:   filters["--content-variant"],
				PrepareProgress:   prepareProgress,
				ProgressPath:      progressPath,
				Progress:          observe,
			})
			if result != nil {
				if result.ResumeStateErr != nil {
					fmt.Fprintf(d.IO.ErrOut, "Warning: resume state was not saved, so the next --resume run may capture completed cells again: %s\n", shared.SanitizeTerminal(result.ResumeStateErr.Error()))
				}
				if printErr := d.PrintOutput(matrixResultOutput(result), *output.Output, *output.Pretty); printErr != nil {
					return printErr
				}
			}
			if runErr != nil {
				var validationErr *screenshots.MatrixValidationError
				if errors.As(runErr, &validationErr) {
					return reportMatrixUsageError(d, validationErr, cmp.Or(validationErr.Flag, "--plan"))
				}
				return fmt.Errorf("screenshots matrix: %w", runErr)
			}
			return nil
		},
	}
}

func reportMatrixUsageError(d *shared.Deps, err error, parameter string) error {
	fmt.Fprintf(d.IO.ErrOut, "Error: %s\n", shared.SanitizeTerminal(err.Error()))
	return shared.NewErrorWithCause(shared.InvalidValueUsageError(parameter), err)
}
