package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/metadata"
	routingcoveragecli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/routingcoverage"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	submitcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/submit"
	validatecli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/validate"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

const (
	stepValidateBuild        = "validate_build"
	stepEnsureVersion        = "ensure_version"
	stepApplyReleaseSettings = "apply_release_settings"
	stepApplyMetadata        = "apply_metadata"
	stepApplyRoutingCoverage = "apply_routing_coverage"
	stepAttachBuild          = "attach_build"
	stepValidateReadiness    = "validate_readiness"
	releaseModeStage         = "stage"
	copySourceRemediation    = "Pass an existing version to --copy-metadata-from (try `asc versions list --app <id>`) and rerun."
	releaseRunTimeout        = 30 * time.Minute
)

var (
	metadataPushExecutor   = metadata.ExecutePushWith
	metadataCopyExecutor   = shared.CopyVersionMetadataFromSource
	readinessReportBuilder = validatecli.BuildReadinessReportWith
)

type metadataCopyOptions = shared.VersionMetadataCopyOptions

type runOptions struct {
	AppID                       string
	Version                     string
	BuildID                     string
	ReleaseSettings             shared.VersionReleaseSettings
	MetadataDir                 string
	CopyMetadataFrom            string
	SelectedCopyFields          []string
	WhatsNewCopyRequested       bool
	RoutingCoverageFile         string
	PreparedRoutingCoverageFile *routingcoveragecli.PreparedRoutingCoverageFile
	Platform                    string
	Timeout                     time.Duration
	DryRun                      bool
	Confirm                     bool
	AllowDeletes                bool
	StrictValidate              bool
	CheckpointFile              string
	Mode                        string
}

type stepResult struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Message     string `json:"message,omitempty"`
	Remediation string `json:"remediation,omitempty"`
	DurationMS  int64  `json:"durationMs"`
	Details     any    `json:"details,omitempty"`
}

type runResult struct {
	AppID               string       `json:"appId"`
	Version             string       `json:"version"`
	VersionID           string       `json:"versionId,omitempty"`
	BuildID             string       `json:"buildId"`
	MetadataDir         string       `json:"metadataDir,omitempty"`
	CopyMetadataFrom    string       `json:"copyMetadataFrom,omitempty"`
	RoutingCoverageFile string       `json:"routingCoverageFile,omitempty"`
	Platform            string       `json:"platform"`
	DryRun              bool         `json:"dryRun"`
	StrictValidate      bool         `json:"strictValidate,omitempty"`
	CheckpointFile      string       `json:"checkpointFile,omitempty"`
	Resumed             bool         `json:"resumed,omitempty"`
	Status              string       `json:"status"`
	FailedStep          string       `json:"failedStep,omitempty"`
	Error               string       `json:"error,omitempty"`
	Steps               []stepResult `json:"steps"`
}

func printStageResult(d *shared.Deps, result runResult, format string, pretty bool) error {
	headers := []string{"Step", "Status", "Duration (ms)", "Message"}
	rows := make([][]string, 0, len(result.Steps))
	for _, step := range result.Steps {
		rows = append(rows, []string{step.Name, step.Status, fmt.Sprintf("%d", step.DurationMS), step.Message})
	}
	return d.PrintOutputRows(result, format, pretty, headers, rows)
}

type runCheckpoint struct {
	AppID   string `json:"appId"`
	Version string `json:"version"`
	BuildID string `json:"buildId"`
	// asc 7.22.0 and older refuse to resume a checkpoint without the next three fields.
	MetadataDir         string          `json:"metadataDir,omitempty"`
	CopyMetadataFrom    string          `json:"copyMetadataFrom,omitempty"`
	SelectedCopyFields  []string        `json:"selectedCopyFields,omitempty"`
	RoutingCoverageFile string          `json:"routingCoverageFile,omitempty"`
	Platform            string          `json:"platform"`
	VersionID           string          `json:"versionId,omitempty"`
	Mode                string          `json:"mode,omitempty"`
	Completed           map[string]bool `json:"completed"`
	UpdatedAt           string          `json:"updatedAt,omitempty"`
}

type stepOutcome struct {
	Status      string
	Message     string
	Remediation string
	Details     any
	Persist     bool
	ResolvedID  string
}

// readinessBlockedError carries the readiness report so the stage command can
// summarize the blockers on stderr.
type readinessBlockedError struct {
	report validation.Report
	// plannedBuild is set when a dry run checked a build that is not attached.
	plannedBuild bool
}

func (e readinessBlockedError) Error() string {
	return fmt.Sprintf("validate readiness: found %d blocking issue(s)", e.report.Summary.Blocking)
}

func executeStage(ctx context.Context, d *shared.Deps, opts runOptions) (runResult, error) {
	opts.Mode = releaseModeStage
	return executePipeline(ctx, d, opts)
}

func executePipeline(ctx context.Context, d *shared.Deps, opts runOptions) (runResult, error) {
	stepCapacity := 5
	if strings.TrimSpace(opts.RoutingCoverageFile) != "" {
		stepCapacity++
	}
	result := runResult{
		AppID:               opts.AppID,
		Version:             opts.Version,
		BuildID:             opts.BuildID,
		MetadataDir:         opts.MetadataDir,
		CopyMetadataFrom:    opts.CopyMetadataFrom,
		RoutingCoverageFile: opts.RoutingCoverageFile,
		Platform:            opts.Platform,
		DryRun:              opts.DryRun,
		StrictValidate:      opts.StrictValidate,
		CheckpointFile:      opts.CheckpointFile,
		Status:              "ok",
		Steps:               make([]stepResult, 0, stepCapacity),
	}
	if opts.DryRun {
		result.Status = "dry-run"
	}
	if strings.TrimSpace(opts.RoutingCoverageFile) != "" {
		if opts.PreparedRoutingCoverageFile == nil {
			prepared, err := routingcoveragecli.PrepareRoutingCoverageFile(d, opts.RoutingCoverageFile)
			if err != nil {
				result.Status = "error"
				result.Error = err.Error()
				return result, err
			}
			opts.PreparedRoutingCoverageFile = &prepared
		}
		opts.RoutingCoverageFile = opts.PreparedRoutingCoverageFile.Path
		result.RoutingCoverageFile = opts.RoutingCoverageFile
	}

	checkpoint := runCheckpoint{
		AppID:               opts.AppID,
		Version:             opts.Version,
		BuildID:             opts.BuildID,
		MetadataDir:         opts.MetadataDir,
		CopyMetadataFrom:    opts.CopyMetadataFrom,
		SelectedCopyFields:  append([]string(nil), opts.SelectedCopyFields...),
		RoutingCoverageFile: opts.RoutingCoverageFile,
		Platform:            opts.Platform,
		Mode:                opts.Mode,
		Completed:           map[string]bool{},
	}

	// A dry-run loads the checkpoint too, read-only: the plan has to show the
	// steps the confirmed run would skip, and a checkpoint that no longer
	// matches the run arguments has to fail the preview rather than only the
	// confirmed run. Nothing below this point writes a checkpoint in dry-run.
	existing, err := loadCheckpoint(d, opts.CheckpointFile)
	if err != nil {
		result.Status = "error"
		result.Error = err.Error()
		return result, err
	}
	if existing != nil {
		if !checkpointMatchesRunArguments(existing, opts) {
			var hint shared.JSONHint = checkpointOtherInputsHint
			if !checkpointModeMatches(existing.Mode, opts.Mode) {
				hint = checkpointNewRunHint
			}
			err := checkpointRefusedError(errors.New("checkpoint does not match current run arguments"), hint)
			if isLegacyReleaseRunCheckpoint(existing.Mode, opts.Mode) {
				err = checkpointRefusedError(fmt.Errorf(
					"checkpoint mode %q belongs to the `asc release run` pipeline removed in 1.0; delete %q or pass a different --checkpoint-file to start a new `asc release stage` run",
					strings.TrimSpace(existing.Mode),
					opts.CheckpointFile,
				), hint)
			}
			result.Status = "error"
			result.Error = err.Error()
			return result, err
		}
		checkpoint = *existing
		checkpoint.MetadataDir = opts.MetadataDir
		checkpoint.CopyMetadataFrom = opts.CopyMetadataFrom
		checkpoint.SelectedCopyFields = append([]string(nil), opts.SelectedCopyFields...)
		checkpoint.RoutingCoverageFile = opts.RoutingCoverageFile
		if checkpoint.Completed == nil {
			checkpoint.Completed = map[string]bool{}
		}
		result.Resumed = len(checkpoint.Completed) > 0
		result.VersionID = checkpoint.VersionID
	}

	client, err := d.Client()
	if err != nil {
		result.Status = "error"
		result.Error = err.Error()
		return result, err
	}

	requestCtx, cancel := shared.ContextWithTimeoutDuration(ctx, opts.Timeout)
	defer cancel()

	if result.Resumed || strings.TrimSpace(checkpoint.VersionID) != "" {
		completedBeforeVerification := len(checkpoint.Completed)
		if err := verifyResumedCheckpointBinding(requestCtx, d, client, opts, &checkpoint, nil); err != nil {
			result.Status = "error"
			result.Error = err.Error()
			result.VersionID = ""
			return result, err
		}
		// Verification only ever discards completions. Persist those discards
		// before the pipeline mutates anything: otherwise a later checkpoint
		// write that fails leaves the stale flags on disk, and the next resume
		// finds the mutation already applied and skips the steps the discard
		// was meant to force.
		discarded := len(checkpoint.Completed) != completedBeforeVerification
		if !opts.DryRun && discarded {
			if saveErr := saveCheckpoint(d, opts.CheckpointFile, checkpoint); saveErr != nil {
				result.Status = "error"
				result.Error = saveErr.Error()
				return result, saveErr
			}
		}
		result.Resumed = len(checkpoint.Completed) > 0
		result.VersionID = strings.TrimSpace(checkpoint.VersionID)
	}

	versionID := strings.TrimSpace(checkpoint.VersionID)
	versionPlannedCreate := false
	// ensuredVersion is the version as ensure_version saw it; it stays nil when
	// a resumed run skips that step.
	var ensuredVersion *asc.AppStoreVersionResponse
	versionCreated := false

	runStep := func(name, remediation string, fn func() (stepOutcome, error)) error {
		start := d.Now()
		step := stepResult{Name: name}

		if checkpoint.Completed[name] {
			step.Status = "skipped"
			step.Message = "skipped (already completed in checkpoint)"
			if opts.DryRun {
				step.Status = "dry-run"
				step.Message = "would skip (already completed in checkpoint)"
			}
			step.DurationMS = d.Now().Sub(start).Milliseconds()
			result.Steps = append(result.Steps, step)
			return nil
		}

		outcome, stepErr := fn()
		step.DurationMS = d.Now().Sub(start).Milliseconds()
		if stepErr != nil {
			step.Status = "error"
			if strings.TrimSpace(outcome.Message) != "" {
				step.Message = outcome.Message
			} else {
				step.Message = stepErr.Error()
			}
			step.Remediation = remediation
			if strings.TrimSpace(outcome.Remediation) != "" {
				step.Remediation = outcome.Remediation
			}
			step.Details = outcome.Details
			result.Steps = append(result.Steps, step)
			result.Status = "error"
			result.FailedStep = name
			result.Error = stepErr.Error()
			return stepErr
		}

		if strings.TrimSpace(outcome.Status) == "" {
			outcome.Status = "ok"
		}
		step.Status = outcome.Status
		step.Message = outcome.Message
		step.Details = outcome.Details
		result.Steps = append(result.Steps, step)

		if strings.TrimSpace(outcome.ResolvedID) != "" {
			versionID = strings.TrimSpace(outcome.ResolvedID)
			result.VersionID = versionID
			checkpoint.VersionID = versionID
		}

		if !opts.DryRun && outcome.Persist {
			checkpoint.Completed[name] = true
			if saveErr := saveCheckpoint(d, opts.CheckpointFile, checkpoint); saveErr != nil {
				result.Status = "error"
				result.FailedStep = name
				result.Error = saveErr.Error()
				return saveErr
			}
		}

		return nil
	}

	// attach_build runs after the metadata and routing coverage steps, both of
	// which mutate. Resolve the requested build before any of them so a build
	// that does not exist, belongs to another app, or targets another platform
	// fails the run (and the dry-run preview) instead of the version being left
	// half-updated.
	var validatedBuild *asc.BuildResponse
	// plannedBuild is the build a dry run would attach, nil when the version
	// already carries it.
	var plannedBuild *validation.Build
	if err := runStep(stepValidateBuild, "Pass a --build-id that exists, belongs to --app, and matches --platform (try `asc builds list --app <id>`).", func() (stepOutcome, error) {
		build, buildErr := readBuildForValidation(requestCtx, client, opts.BuildID)
		if buildErr != nil {
			return stepOutcome{}, fmt.Errorf("validate build: %w", buildErr)
		}
		buildAppID, buildErr := buildOwningApp(build, opts.BuildID)
		if buildErr != nil {
			return stepOutcome{}, fmt.Errorf("validate build: %w", buildErr)
		}
		if !strings.EqualFold(buildAppID, strings.TrimSpace(opts.AppID)) {
			return stepOutcome{}, buildSelectionError(fmt.Errorf(
				"validate build: build %s belongs to app %s, not %s",
				strings.TrimSpace(opts.BuildID),
				buildAppID,
				strings.TrimSpace(opts.AppID),
			), "Pass the ID of a build of the selected app; list them with asc builds list --app APP_ID.")
		}

		buildPlatform, buildVersion, platformErr := buildPreReleaseScope(build, opts.BuildID)
		if platformErr != nil {
			return stepOutcome{}, fmt.Errorf("validate build: %w", platformErr)
		}
		if !strings.EqualFold(buildPlatform, strings.TrimSpace(opts.Platform)) {
			buildDetails := map[string]any{
				"buildId":           strings.TrimSpace(opts.BuildID),
				"appId":             buildAppID,
				"buildPlatform":     buildPlatform,
				"requestedPlatform": strings.TrimSpace(opts.Platform),
			}
			return stepOutcome{Details: buildDetails}, buildSelectionError(fmt.Errorf(
				"validate build: build %s is on platform %q, not %q",
				strings.TrimSpace(opts.BuildID),
				buildPlatform,
				strings.TrimSpace(opts.Platform),
			), "Pass --platform with the build's platform, or the ID of a build on the selected platform.")
		}
		if buildVersion != "" && !shared.IsEquivalentAppStoreVersion(opts.Version, buildVersion) {
			return stepOutcome{}, buildSelectionError(fmt.Errorf(
				"validate build: build %s is a build of version %q, not %q", strings.TrimSpace(opts.BuildID), buildVersion, strings.TrimSpace(opts.Version),
			), "Pass --version with the build's version, or the ID of a build of the selected version.")
		}

		if err := shared.RequireAppStoreBuildAudience(build); err != nil {
			return stepOutcome{}, fmt.Errorf("validate build: %w", err)
		}

		if state := strings.ToUpper(strings.TrimSpace(build.Data.Attributes.ProcessingState)); state == asc.BuildProcessingStateFailed || state == asc.BuildProcessingStateInvalid {
			return stepOutcome{Remediation: unprocessedBuildHint}, shared.WithDiagnostic(shared.WithRecoveryHints(
				shared.NewValidationError(fmt.Errorf("validate build: App Store Connect could not process build %s (processingState %s), so it cannot be attached", strings.TrimSpace(opts.BuildID), state)),
				unprocessedBuildHint, unprocessedBuildHint,
			), shared.DiagnosticStateNotReady, "--build-id")
		} else if state == asc.BuildProcessingStateProcessing {
			waitHint := fmt.Sprintf("Wait with %s builds wait --build-id %q, then rerun the command.", shared.NextCommandPrefix(), strings.TrimSpace(opts.BuildID))
			return stepOutcome{Remediation: waitHint}, shared.WithDiagnostic(shared.WithRecoveryHints(
				shared.NewValidationError(fmt.Errorf("validate build: App Store Connect is still processing build %s, so it cannot be attached yet", strings.TrimSpace(opts.BuildID))),
				waitHint,
				"Wait with asc builds wait --build-id BUILD_ID, then rerun the command.",
			), shared.DiagnosticStateNotReady, "--build-id")
		}
		validatedBuild = build

		status := "ok"
		message := "build belongs to app and matches platform"
		if opts.DryRun {
			status = "dry-run"
			message = "build belongs to app and matches platform (no action needed)"
		}
		return stepOutcome{
			Status:  status,
			Message: message,
			Details: map[string]any{
				"buildId":       strings.TrimSpace(opts.BuildID),
				"appId":         buildAppID,
				"buildPlatform": buildPlatform,
			},
			Persist: false,
		}, nil
	}); err != nil {
		return result, err
	}

	if err := runStep(stepEnsureVersion, "Verify app/version/platform and ensure only one matching version exists.", func() (stepOutcome, error) {
		versionResp, getErr := client.GetAppStoreVersions(
			requestCtx,
			opts.AppID,
			asc.WithAppStoreVersionsVersionStrings([]string{opts.Version}),
			asc.WithAppStoreVersionsPlatforms([]string{opts.Platform}),
			asc.Limit[asc.AppStoreVersionsOption](10),
		)
		if getErr != nil {
			return stepOutcome{}, fmt.Errorf("ensure version: %w", getErr)
		}
		if versionResp == nil {
			return stepOutcome{}, fmt.Errorf("ensure version: empty app store versions response")
		}
		pageHasNext := strings.TrimSpace(versionResp.Links.Next) != ""

		switch len(versionResp.Data) {
		case 0:
			if pageHasNext {
				return stepOutcome{}, fmt.Errorf("ensure version: %w", shared.MarkAmbiguousSelectionSample(shared.AmbiguousAppStoreVersionError(opts.Version, opts.Platform, versionResp.Data, "", "")))
			}
			if opts.CopyMetadataFrom != "" {
				if sourceErr := shared.RequireVersionMetadataCopySource(requestCtx, client, opts.AppID, opts.Platform, opts.CopyMetadataFrom, ""); sourceErr != nil {
					return stepOutcome{Remediation: copySourceRemediation}, fmt.Errorf("ensure version: %w", sourceErr)
				}
			}
			if opts.DryRun {
				// App Store Connect usually refuses a create while the
				// platform has a version that is not live yet; fail the plan
				// as the real run would rather than plan a create.
				if conflict := shared.PlannedAppStoreVersionCreateConflict(requestCtx, d.IO.ErrOut, client, opts.AppID, opts.Version, opts.Platform); conflict != nil {
					return stepOutcome{}, fmt.Errorf("ensure version: %w", conflict)
				}
				versionPlannedCreate = true
				return stepOutcome{
					Status:  "dry-run",
					Message: "would create app store version",
					Details: map[string]any{"action": "create", "platform": opts.Platform, "version": opts.Version},
					Persist: false,
				}, nil
			}
			created, createErr := client.CreateAppStoreVersion(requestCtx, opts.AppID, asc.AppStoreVersionCreateAttributes{
				Platform:            asc.Platform(opts.Platform),
				VersionString:       opts.Version,
				ReleaseType:         opts.ReleaseSettings.ReleaseType,
				EarliestReleaseDate: opts.ReleaseSettings.EarliestReleaseDate,
			})
			if createErr != nil {
				return stepOutcome{}, fmt.Errorf("ensure version: create app store version: %w", shared.WithAppStoreVersionCreateConflictRerunDiagnostics(requestCtx, client, opts.AppID, opts.Version, opts.Platform, createErr))
			}
			ensuredVersion, versionCreated = created, true
			return stepOutcome{
				Status:     "ok",
				Message:    "created app store version",
				Details:    map[string]any{"action": "created", "versionId": created.Data.ID},
				Persist:    true,
				ResolvedID: created.Data.ID,
			}, nil
		case 1:
			if pageHasNext {
				return stepOutcome{}, fmt.Errorf("ensure version: %w", shared.MarkAmbiguousSelectionSample(shared.AmbiguousAppStoreVersionError(opts.Version, opts.Platform, versionResp.Data, "", "")))
			}
			ensuredVersion = &asc.AppStoreVersionResponse{Data: versionResp.Data[0]}
			foundID := strings.TrimSpace(versionResp.Data[0].ID)
			status := "ok"
			message := "reused existing app store version"
			if opts.DryRun {
				status = "dry-run"
				message = "would reuse existing app store version"
			}
			return stepOutcome{
				Status:     status,
				Message:    message,
				Details:    map[string]any{"action": "reuse", "versionId": foundID},
				Persist:    !opts.DryRun,
				ResolvedID: foundID,
			}, nil
		default:
			ambiguous := shared.AmbiguousAppStoreVersionError(opts.Version, opts.Platform, versionResp.Data, "", "")
			if pageHasNext {
				ambiguous = shared.MarkAmbiguousSelectionSample(ambiguous)
			}
			return stepOutcome{}, fmt.Errorf("ensure version: %w", ambiguous)
		}
	}); err != nil {
		return result, err
	}

	const metadataRemediation = "Fix metadata files (try `asc metadata validate --dir <path>`) and rerun."
	pushMetadata := func(checkOnly bool) (metadata.PushPlanResult, error) {
		return metadataPushExecutor(requestCtx, d, metadata.PushExecutionOptions{
			AppID:        opts.AppID,
			Version:      opts.Version,
			Platform:     opts.Platform,
			Dir:          opts.MetadataDir,
			DirFlag:      "--metadata-dir",
			Include:      "localizations",
			DryRun:       opts.DryRun,
			CheckOnly:    checkOnly,
			AllowDeletes: opts.AllowDeletes,
			Confirm:      opts.Confirm,
		})
	}

	if opts.ReleaseSettings.Requested() {
		// The step is never recorded in the checkpoint, so a resumed run
		// checks the settings in App Store Connect again.
		if err := runStep(stepApplyReleaseSettings, "Check the version in App Store Connect and rerun.", func() (stepOutcome, error) {
			if opts.DryRun && versionPlannedCreate {
				return stepOutcome{
					Status:  "dry-run",
					Message: "would create the version with " + opts.ReleaseSettings.String(),
					Details: map[string]any{"deferred": true, "reason": "version would be created during real run"},
				}, nil
			}
			// ensure_version checked the source of a version it created.
			if opts.CopyMetadataFrom != "" && !versionCreated {
				if sourceErr := shared.RequireVersionMetadataCopySource(requestCtx, client, opts.AppID, opts.Platform, opts.CopyMetadataFrom, versionID); sourceErr != nil {
					return stepOutcome{Remediation: copySourceRemediation}, fmt.Errorf("apply release settings: %w", sourceErr)
				}
			}
			// Refuse metadata that cannot be applied before the settings of a
			// version that already exists change.
			if opts.MetadataDir != "" && !opts.DryRun && !versionCreated && !checkpoint.Completed[stepApplyMetadata] {
				if _, checkErr := pushMetadata(true); checkErr != nil {
					return stepOutcome{Remediation: metadataRemediation}, fmt.Errorf("apply release settings: check the metadata first: %w", checkErr)
				}
			}
			settings, settingsErr := shared.EnsureVersionReleaseSettings(requestCtx, d, client, versionID, ensuredVersion, versionCreated, opts.ReleaseSettings, opts.DryRun)
			if settingsErr != nil {
				return stepOutcome{Details: settings}, fmt.Errorf("apply release settings: %w", settingsErr)
			}
			outcome := stepOutcome{Status: "ok", Message: "version has " + opts.ReleaseSettings.String(), Details: settings}
			if opts.DryRun {
				outcome.Status = "dry-run"
				if len(settings.Changes) > 0 {
					outcome.Message = "would give the version " + opts.ReleaseSettings.String()
				}
			}
			return outcome, nil
		}); err != nil {
			return result, err
		}
	}

	if err := runStep(stepApplyMetadata, metadataRemediation, func() (stepOutcome, error) {
		if opts.DryRun && versionPlannedCreate && strings.TrimSpace(versionID) == "" {
			message := "metadata plan deferred until version exists"
			if strings.TrimSpace(opts.CopyMetadataFrom) != "" {
				message = "metadata copy plan deferred until version exists"
			}
			return stepOutcome{
				Status:  "dry-run",
				Message: message,
				Details: map[string]any{"deferred": true, "reason": "version would be created during real run"},
				Persist: false,
			}, nil
		}

		if strings.TrimSpace(opts.MetadataDir) != "" {
			pushResult, pushErr := pushMetadata(false)
			if pushErr != nil {
				outcome := stepOutcome{Remediation: shared.JSONRecoveryHint(pushErr)}
				if len(pushResult.Actions) > 0 {
					details := map[string]any{
						"actions":   pushResult.Actions,
						"succeeded": pushResult.Succeeded,
						"skipped":   pushResult.Skipped,
						"failed":    pushResult.Failed,
					}
					if pushResult.FailureArtifactPath != "" {
						details["failureArtifactPath"] = pushResult.FailureArtifactPath
					}
					if pushResult.FailureArtifactError != "" {
						details["failureArtifactError"] = pushResult.FailureArtifactError
					}
					outcome.Details = details
				}
				return outcome, fmt.Errorf("apply metadata: %w", pushErr)
			}

			details := map[string]any{
				"adds":     len(pushResult.Adds),
				"updates":  len(pushResult.Updates),
				"deletes":  len(pushResult.Deletes),
				"apiCalls": pushResult.APICalls,
			}

			// metadata.ExecutePushWith returns the plan before its delete guard when
			// DryRun is set. Apply the same requirement here so the preview and
			// the confirmed run agree instead of reporting a plan that --confirm
			// would refuse to apply.
			if opts.DryRun && len(pushResult.Deletes) > 0 && !opts.AllowDeletes {
				return stepOutcome{
					Message:     "metadata plan requires --allow-deletes",
					Remediation: "Add the missing localizations to --metadata-dir, or " + metadata.DeletePreviewAdvice,
					Details:     details,
				}, shared.NewValidationError(fmt.Errorf("apply metadata: --allow-deletes is %w to apply delete operations", inputerror.ErrRequired))
			}

			changeCount := len(pushResult.Adds) + len(pushResult.Updates) + len(pushResult.Deletes)
			status := "ok"
			message := "applied metadata changes"
			if opts.DryRun {
				status = "dry-run"
				message = "computed metadata dry-run plan"
			}
			if changeCount == 0 {
				if opts.DryRun {
					message = "metadata already in sync (no planned changes)"
				} else {
					message = "metadata already in sync (no changes applied)"
				}
			}

			return stepOutcome{
				Status:  status,
				Message: message,
				Details: details,
				Persist: !opts.DryRun,
			}, nil
		}

		copySummary, copyErr := metadataCopyExecutor(requestCtx, client, metadataCopyOptions{
			AppID:                opts.AppID,
			Platform:             opts.Platform,
			SourceVersion:        opts.CopyMetadataFrom,
			DestinationVersionID: versionID,
			SelectedFields:       append([]string(nil), opts.SelectedCopyFields...),
			DryRun:               opts.DryRun,
		})
		if !opts.DryRun && !opts.WhatsNewCopyRequested {
			shared.PrintCopiedWhatsNewNote(d.IO.ErrOut, copySummary, opts.AppID, opts.Version, versionID, " once this stage has finished, because a rerun copies the old text again")
		}
		if copyErr != nil {
			outcome := stepOutcome{Remediation: "Check the source version and the staged version in App Store Connect and rerun."}
			if diagnostic, ok := shared.DiagnosticFromError(copyErr); ok && diagnostic.Parameter == "--copy-metadata-from" {
				outcome.Remediation = copySourceRemediation
			}
			if copySummary != nil {
				outcome.Details = map[string]any{"summary": copySummary}
			}
			return outcome, fmt.Errorf("apply metadata: %w", copyErr)
		}

		status := "ok"
		message := "copied metadata from source version"
		if opts.DryRun {
			status = "dry-run"
			message = "computed metadata copy dry-run plan"
		}
		if copySummary.CopiedLocales == 0 && copySummary.CopiedFieldUpdates == 0 {
			if opts.DryRun {
				message = "metadata copy already in sync (no planned changes)"
			} else {
				message = "metadata copy already in sync (no changes applied)"
			}
		}

		return stepOutcome{
			Status:  status,
			Message: message,
			Details: map[string]any{
				"summary": copySummary,
			},
			Persist: !opts.DryRun,
		}, nil
	}); err != nil {
		return result, err
	}

	if strings.TrimSpace(opts.RoutingCoverageFile) != "" {
		if err := runStep(stepApplyRoutingCoverage, "Fix the routing coverage file or remove --routing-coverage-file and rerun.", func() (stepOutcome, error) {
			outcome, err := applyPreparedRoutingCoverageStep(requestCtx, d, client, versionID, *opts.PreparedRoutingCoverageFile, opts.DryRun)
			if err != nil {
				return outcome, fmt.Errorf("apply routing coverage: %w", err)
			}
			return outcome, nil
		}); err != nil {
			return result, err
		}
	}

	if err := runStep(stepAttachBuild, "Ensure --build-id points to a valid processed build for this app.", func() (stepOutcome, error) {
		if strings.TrimSpace(versionID) == "" {
			if opts.DryRun {
				return stepOutcome{
					Status:  "dry-run",
					Message: "build attach deferred until version exists",
					Details: map[string]any{"deferred": true},
					Persist: false,
				}, nil
			}
			return stepOutcome{}, fmt.Errorf("attach build: resolved version ID is empty")
		}

		attachResult, attachErr := submitcli.EnsureBuildAttachedWith(requestCtx, d, client, versionID, opts.BuildID, opts.DryRun)
		if attachErr != nil {
			return stepOutcome{}, attachErr
		}

		switch {
		case attachResult.AlreadyAttached:
			status := "skipped"
			message := "build already attached"
			if opts.DryRun {
				status = "dry-run"
				message = "build already attached (no action needed)"
			}
			return stepOutcome{
				Status:  status,
				Message: message,
				Details: attachResult,
				Persist: !opts.DryRun,
			}, nil
		case attachResult.WouldAttach:
			plannedBuild = validatecli.ReadinessBuild(validatedBuild)
			return stepOutcome{
				Status:  "dry-run",
				Message: "would attach build to version",
				Details: attachResult,
				Persist: false,
			}, nil
		default:
			return stepOutcome{
				Status:  "ok",
				Message: "attached build to version",
				Details: attachResult,
				Persist: true,
			}, nil
		}
	}); err != nil {
		return result, err
	}

	if err := runStep(stepValidateReadiness, "Resolve readiness issues (`asc validate ...`) before submitting.", func() (stepOutcome, error) {
		if strings.TrimSpace(versionID) == "" {
			if opts.DryRun {
				return stepOutcome{
					Status:  "dry-run",
					Message: "readiness checks deferred until version exists",
					Details: map[string]any{"deferred": true},
					Persist: false,
				}, nil
			}
			return stepOutcome{}, fmt.Errorf("validate readiness: resolved version ID is empty")
		}

		report, reportErr := readinessReportBuilder(requestCtx, d, validatecli.ReadinessOptions{
			AppID:     opts.AppID,
			VersionID: versionID,
			Platform:  opts.Platform,
			Strict:    opts.StrictValidate,
			Build:     plannedBuild,
		})
		if reportErr != nil {
			return stepOutcome{}, fmt.Errorf("validate readiness: %w", reportErr)
		}
		if report.Summary.Blocking > 0 {
			remediation := ""
			if plannedBuild != nil {
				remediation = plannedBuildRemediation
			}
			return stepOutcome{
				Message:     "readiness checks reported blocking issues",
				Details:     map[string]any{"report": report},
				Remediation: remediation,
			}, shared.NewValidationError(readinessBlockedError{report: report, plannedBuild: plannedBuild != nil})
		}

		status := "ok"
		if opts.DryRun {
			status = "dry-run"
		}
		message := releaseReadinessSuccessMessage(report, opts.DryRun)
		return stepOutcome{
			Status:  status,
			Message: message,
			Details: map[string]any{"report": report},
			Persist: !opts.DryRun,
		}, nil
	}); err != nil {
		return result, err
	}

	if strings.TrimSpace(result.VersionID) == "" {
		result.VersionID = strings.TrimSpace(versionID)
	}

	return result, nil
}

// readBuildForValidation reads the build with its app and pre-release version
// in one request, which both proves the build exists and carries everything
// the build preflight checks.
func readBuildForValidation(ctx context.Context, client *asc.Client, buildID string) (*asc.BuildResponse, error) {
	trimmedBuildID := strings.TrimSpace(buildID)
	if trimmedBuildID == "" {
		return nil, fmt.Errorf("build ID is %w", inputerror.ErrRequired)
	}
	build, err := client.GetBuild(ctx, trimmedBuildID, asc.WithBuildInclude([]string{"app", "preReleaseVersion"}))
	if err != nil {
		if asc.IsNotFound(err) {
			return nil, shared.NewErrorWithCause(fmt.Errorf("build %s was not found", trimmedBuildID), err)
		}
		return nil, fmt.Errorf("resolve app for build %s: %w", trimmedBuildID, err)
	}
	return build, nil
}

type buildValidationRelationships struct {
	App               asc.Relationship `json:"app"`
	PreReleaseVersion asc.Relationship `json:"preReleaseVersion"`
}

func buildRelationships(build *asc.BuildResponse) buildValidationRelationships {
	var relationships buildValidationRelationships
	if build != nil && len(build.Data.Relationships) > 0 {
		_ = json.Unmarshal(build.Data.Relationships, &relationships)
	}
	return relationships
}

// buildOwningApp reports the app that owns the build.
func buildOwningApp(build *asc.BuildResponse, buildID string) (string, error) {
	appID := strings.TrimSpace(buildRelationships(build).App.Data.ID)
	if appID == "" {
		return "", fmt.Errorf("build %s is missing a related app ID", strings.TrimSpace(buildID))
	}
	return appID, nil
}

// buildPreReleaseScope reads platform and version from the build's included
// pre-release version, so the selected build cannot be staged into another
// platform or version.
func buildPreReleaseScope(build *asc.BuildResponse, buildID string) (string, string, error) {
	trimmedBuildID := strings.TrimSpace(buildID)
	preReleaseVersionID := strings.TrimSpace(buildRelationships(build).PreReleaseVersion.Data.ID)
	var included []asc.Resource[asc.PrereleaseVersionAttributes]
	if preReleaseVersionID != "" && len(build.Included) > 0 {
		if err := json.Unmarshal(build.Included, &included); err != nil {
			return "", "", fmt.Errorf("resolve platform for build %s: %w", trimmedBuildID, err)
		}
	}
	for _, resource := range included {
		if resource.Type != asc.ResourceTypePreReleaseVersions || strings.TrimSpace(resource.ID) != preReleaseVersionID {
			continue
		}
		if platform := strings.TrimSpace(string(resource.Attributes.Platform)); platform != "" {
			return platform, strings.TrimSpace(resource.Attributes.Version), nil
		}
		break
	}
	return "", "", fmt.Errorf("build %s pre-release version has no platform", trimmedBuildID)
}

func releaseReadinessSuccessMessage(report validation.Report, dryRun bool) string {
	message := "readiness checks passed"
	if summary := releaseReadinessNonBlockingSummary(report.Summary); summary != "" {
		message += " with " + summary
	}
	if hasReleaseReadinessCheckID(report.Checks, "privacy.publish_state.unverified") {
		message += "; App Privacy may still block submission"
	}
	if dryRun {
		message += " (dry-run)"
	}
	return message
}

func releaseReadinessNonBlockingSummary(summary validation.Summary) string {
	parts := make([]string, 0, 2)
	if summary.Warnings > 0 {
		parts = append(parts, releaseReadinessCountLabel(summary.Warnings, "warning", "warnings"))
	}
	if summary.Infos > 0 {
		parts = append(parts, releaseReadinessCountLabel(summary.Infos, "advisory", "advisories"))
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	default:
		return parts[0] + " and " + parts[1]
	}
}

func releaseReadinessCountLabel(count int, singular, plural string) string {
	label := plural
	if count == 1 {
		label = singular
	}
	return fmt.Sprintf("%d %s", count, label)
}

func hasReleaseReadinessCheckID(checks []validation.CheckResult, wantID string) bool {
	for _, check := range checks {
		if strings.TrimSpace(check.ID) == wantID {
			return true
		}
	}
	return false
}

func defaultStageCheckpointPath(appID, version, buildID, platform string) string {
	fileName := fmt.Sprintf(
		"stage_%s_%s_%s_%s.json",
		sanitizeCheckpointToken(appID),
		sanitizeCheckpointToken(version),
		sanitizeCheckpointToken(buildID),
		sanitizeCheckpointToken(platform),
	)
	return filepath.Join(".asc", "release", "checkpoints", fileName)
}

// checkpointModeMatches reports whether an existing checkpoint was written by
// the pipeline that is being resumed. A checkpoint without a mode was written
// by the `release run` pipeline removed in 1.0, so it never matches.
func checkpointModeMatches(existingMode, desiredMode string) bool {
	return strings.TrimSpace(existingMode) == strings.TrimSpace(desiredMode)
}

func isLegacyReleaseRunCheckpoint(existingMode, desiredMode string) bool {
	existing := strings.TrimSpace(existingMode)
	desired := strings.TrimSpace(desiredMode)
	return desired == releaseModeStage && (existing == "" || existing == "run")
}

const (
	// checkpointNewRunHint is for a checkpoint that no arguments can resume.
	checkpointNewRunHint = "Delete the checkpoint file, or pass a different --checkpoint-file, to start a new run."
	// checkpointOtherInputsHint is for a checkpoint written for other arguments.
	checkpointOtherInputsHint = "Pass a different --checkpoint-file to start a new run, or rerun with the app, version, build, platform and routing coverage file the checkpoint was written for."
)

// checkpointRefusedError classifies a checkpoint that cannot be resumed with
// the given arguments.
func checkpointRefusedError(err error, hint shared.JSONHint) error {
	return shared.WithDiagnostic(shared.WithRecoveryHints(shared.NewValidationError(err), string(hint), hint), shared.DiagnosticConflictingInput, "--checkpoint-file")
}

// buildSelectionError classifies a build that cannot be staged with the
// flag values given.
const plannedBuildRemediation = "Fix these, then rerun asc release stage --dry-run with the same flags. asc validate does not check this build before it is attached."

const unprocessedBuildHint = "Pass the ID of a build with processing state VALID; list them with asc builds list --app APP_ID --processing-state VALID."

func buildSelectionError(err error, hint shared.JSONHint) error {
	return shared.WithDiagnostic(shared.WithRecoveryHints(shared.NewValidationError(err), string(hint), hint), shared.DiagnosticInvalidInput, "--build-id")
}

// checkpointMatchesRunArguments leaves out the metadata source: a resumed run
// always applies the metadata step again, so a different source is safe.
func checkpointMatchesRunArguments(existing *runCheckpoint, opts runOptions) bool {
	if existing == nil ||
		existing.AppID != opts.AppID ||
		existing.Version != opts.Version ||
		existing.BuildID != opts.BuildID ||
		existing.Platform != opts.Platform ||
		!checkpointModeMatches(existing.Mode, opts.Mode) {
		return false
	}
	if existing.RoutingCoverageFile == opts.RoutingCoverageFile {
		return true
	}
	return checkpointCanDropPendingRoutingCoverage(existing, opts.RoutingCoverageFile) ||
		checkpointCanAddRoutingCoverage(existing, opts.RoutingCoverageFile)
}

func checkpointCanDropPendingRoutingCoverage(existing *runCheckpoint, desiredFile string) bool {
	if strings.TrimSpace(existing.RoutingCoverageFile) == "" || strings.TrimSpace(desiredFile) != "" {
		return false
	}
	for name, completed := range existing.Completed {
		if !completed {
			continue
		}
		switch name {
		case stepEnsureVersion, stepApplyMetadata:
		default:
			return false
		}
	}
	return true
}

func checkpointCanAddRoutingCoverage(existing *runCheckpoint, desiredFile string) bool {
	if strings.TrimSpace(existing.RoutingCoverageFile) != "" || strings.TrimSpace(desiredFile) == "" {
		return false
	}
	for name, completed := range existing.Completed {
		if !completed {
			continue
		}
		switch name {
		case stepEnsureVersion, stepApplyMetadata, stepAttachBuild, stepValidateReadiness:
		default:
			return false
		}
	}
	return true
}

func sanitizeCheckpointToken(value string) string {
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

// checkpointRoot anchors checkpoint reads and writes to a trusted root so the
// checkpoint file and its staging file cannot redirect through symlinks.
//
// Checkpoints under the working directory (including the default
// .asc/release/checkpoints path) are anchored to the working directory so every
// repository-controlled directory component is validated. A checkpoint the
// operator placed outside the working directory is anchored to its own parent,
// which keeps explicitly selected external locations working.
func checkpointRoot(d *shared.Deps, path string) (rootfs.Root, string, error) {
	if path == "" {
		return rootfs.Root{}, "", fmt.Errorf("checkpoint path is empty")
	}
	absolute, err := d.Abs(path)
	if err != nil {
		return rootfs.Root{}, "", err
	}

	if cwd, cwdErr := d.Getwd(); cwdErr == nil {
		if root, rootErr := rootfs.New(cwd); rootErr == nil {
			if relative, relErr := filepath.Rel(root.Path(), absolute); relErr == nil {
				if relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
					return root, relative, nil
				}
			}
			_ = root.Close()
		}
	}

	root, err := rootfs.New(filepath.Dir(absolute))
	if err != nil {
		return rootfs.Root{}, "", err
	}
	return root, filepath.Base(absolute), nil
}

func loadCheckpoint(d *shared.Deps, path string) (*runCheckpoint, error) {
	root, name, err := checkpointRoot(d, path)
	if err != nil {
		return nil, fmt.Errorf("read checkpoint: %w", err)
	}
	defer root.Close()
	data, err := root.ReadFile(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read checkpoint: %w", err)
	}
	var checkpoint runCheckpoint
	if err := json.Unmarshal(data, &checkpoint); err != nil {
		return nil, shared.WithDiagnostic(shared.WithRecoveryHints(shared.NewValidationError(fmt.Errorf("parse checkpoint: %w", err)), checkpointNewRunHint, checkpointNewRunHint), shared.DiagnosticFileInvalidFormat, "--checkpoint-file")
	}
	if checkpoint.Completed == nil {
		checkpoint.Completed = map[string]bool{}
	}
	return &checkpoint, nil
}

func saveCheckpoint(d *shared.Deps, path string, checkpoint runCheckpoint) error {
	checkpoint.UpdatedAt = d.Now().UTC().Format(time.RFC3339)
	data, err := json.MarshalIndent(checkpoint, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal checkpoint: %w", err)
	}
	root, name, err := checkpointRoot(d, path)
	if err != nil {
		return fmt.Errorf("write checkpoint: %w", err)
	}
	defer root.Close()
	if err := root.WriteFile(name, data, 0o600); err != nil {
		return fmt.Errorf("write checkpoint: %w", err)
	}
	return nil
}
