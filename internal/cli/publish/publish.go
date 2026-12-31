package publish

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	submitcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/submit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

const (
	publishDefaultTimeout    = 30 * time.Minute
	publishPlanStatusPlanned = "planned"
	publishPlanStatusVerify  = "verify"

	publishPlanStepArchiveLocalBuild      = "archive_local_build"
	publishPlanStepExportLocalBuild       = "export_local_build"
	publishPlanStepUploadBuild            = "upload_build"
	publishPlanStepWaitForBuildProcessing = "wait_for_build_processing"
	publishPlanStepAnswerExportCompliance = "answer_export_compliance"
	publishPlanStepEnsureVersion          = "ensure_version"
	publishPlanStepApplyReleaseSettings   = "apply_release_settings"
	publishPlanStepApplyMetadata          = "apply_metadata"
	publishPlanStepAttachBuild            = "attach_build"
	publishPlanStepSubmitReview           = "submit_review"

	publishPartialStatus                  = "partial"
	publishCompletedStageArchive          = "archive"
	publishCompletedStageExport           = "export"
	publishCompletedStageUpload           = "upload"
	publishCompletedStageBuildProcessing  = "build_processing"
	publishCompletedStageExportCompliance = "export_compliance"
	publishCompletedStageTestNotes        = "test_notes"
	publishCompletedStageBetaDistribution = "beta_group_distribution"
	publishFailureStageBuildProcessing    = "build_processing"
	publishFailureStageExportCompliance   = "export_compliance"
	publishFailureStageTestNotes          = "test_notes"
	publishFailureStageBetaDistribution   = "beta_group_distribution"
	publishFailureStageNotification       = "notification"
	publishFailureStageBetaReview         = "beta_review_submission"
)

// NewPublishCommand returns the publish command with subcommands, built on d.
func NewPublishCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "publish",
		ShortUsage: "asc publish <subcommand> [flags]",
		ShortHelp:  "High-level publish workflows for TestFlight and App Store.",
		LongHelp: `High-level publish workflows.

Use:
  - asc publish testflight for TestFlight distribution
  - asc publish appstore for the canonical App Store upload + submit flow
  - asc release stage to prepare an App Store version without submitting it

Examples:
  asc publish testflight --app APP_ID --ipa app.ipa --group GROUP_ID
  asc publish appstore --app APP_ID --ipa app.ipa --version 1.2.3 --submit --confirm`,
	},
		newPublishTestFlightCommand(d),
		newPublishAppStoreCommand(d),
	)
}

// newPublishTestFlightCommand uploads a build and optionally distributes it to TestFlight groups.
func newPublishTestFlightCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("publish testflight", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (required, or ASC_APP_ID env)")
	ipaPath := fs.String("ipa", "", "Path to prebuilt .ipa file (iOS, tvOS, visionOS; use --pkg for macOS)")
	pkgPath := fs.String("pkg", "", "Path to prebuilt macOS .pkg file (requires --version and --build-number)")
	buildID := shared.BindResourceIDFlag(fs, "build-id", "builds", "Existing build ID to distribute (skip upload)")
	version := fs.String("version", "", "CFBundleShortVersionString (auto-extracted from IPA if not provided; required with --pkg; optional filter with --build-number)")
	buildNumber := fs.String("build-number", "", "CFBundleVersion (required with --pkg; used for build lookup when no artifact is provided)")
	shared.BindBuildFlagAlias(fs)
	platform := fs.String("platform", "IOS", "Platform: IOS, MAC_OS, TV_OS, VISION_OS (auto-detected from prebuilt artifacts when omitted)")
	groupIDs := shared.OnceCSVFlag(fs, "group", "", "Beta group ID(s) or name(s), comma-separated")
	uploadOnly := fs.Bool("upload-only", false, "Upload the build without adding it to beta groups or submitting beta review")
	notify := fs.Bool("notify", false, "Request a build-wide tester notification after adding groups")
	submit := fs.Bool("submit", false, "Submit build for beta app review after adding external groups")
	confirm := fs.Bool("confirm", false, "Confirm beta app review submission (required with --submit)")
	wait := fs.Bool("wait", false, "Wait for build processing to complete")
	pollInterval := fs.Duration("poll-interval", shared.PublishDefaultPollInterval, "Polling interval for --wait and build discovery")
	timeout := fs.Duration("timeout", 0, "Override upload + processing timeout (e.g., 30m)")
	testNotes := fs.String("test-notes", "", "What to Test notes for the build")
	locale := fs.String("locale", "", "Locale for --test-notes (e.g., en-US)")
	fromDir := fs.String("from-dir", "", "Directory with What to Test notes, one UTF-8 text file per App Store language (en-US.txt)")
	encryption := bindPublishEncryptionFlag(fs)
	localBuild := bindPublishLocalBuildFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "testflight",
		ShortUsage: "asc publish testflight [flags]",
		ShortHelp:  "Upload and distribute to TestFlight.",
		LongHelp: `Upload or local-build a binary, then optionally distribute it to TestFlight beta groups.

Steps:
1. Build locally with Xcode or upload an IPA or macOS PKG (unless --build-id/--build-number is provided)
2. Wait for processing when needed (--wait, --test-notes, --from-dir, --submit, or --uses-non-exempt-encryption)
3. Stop and return the build metadata with --upload-only, or add the build to specified beta groups
4. Optionally request build-wide notification with --notify
5. Optionally submit for beta app review with --submit --confirm

--uses-non-exempt-encryption answers export compliance for a build that has no
answer yet, which is a build whose Info.plist does not set
ITSAppUsesNonExemptEncryption. It waits for processing, leaves a build with the
same answer unchanged, and stops when the build has the opposite answer.
Without the flag the command never answers for you. An app that answers true
may also need an encryption declaration (asc encryption declarations).

--from-dir sets the What to Test notes in several languages: one UTF-8 text file
per App Store language, named after it (en-US.txt, de-DE.txt). Every .txt file is
checked before the build starts or the upload begins; other files are ignored.
All notes are saved before the build is added to any group. If a language fails,
the command names the saved and the failed ones and adds no group.

With --submit and external groups, readiness is checked before changing notes,
assigning groups or notifying testers. Existing external group assignments are
retained with or without --submit. A repeat with only already-assigned external
groups does not notify again. Delivery remains unknown and no replay command is offered.
Notification applies to every eligible tester for the build, including groups
not selected here. Adding a group may also trigger Apple automatic notifications.
An existing beta review submission is reused. Apple can still reject a submission
after preflight; the failure receipt records completed steps. Notification
failures report unknown delivery without a notification replay command.
Group membership does not establish whether a notification was delivered.

Examples:
  asc publish testflight --app "123" --ipa app.ipa --upload-only --output json
  asc publish testflight --app "123" --pkg MacApp.pkg --version 1.2.3 --build-number 42 --upload-only --output json
  asc publish testflight --app "123" --ipa app.ipa --upload-only --wait --output json
  asc publish testflight --app "123" --ipa app.ipa --group "GROUP_ID"
  asc publish testflight --app "123" --workspace App.xcworkspace --scheme App --version 1.2.3 --group "GROUP_ID"
  asc publish testflight --app "123" --workspace MacApp.xcworkspace --scheme MacApp --version 1.2.3 --platform MAC_OS --pkg-path .asc/artifacts/MacApp.pkg --group "GROUP_ID"
  asc publish testflight --app "123" --workspace App.xcworkspace --scheme App --version 1.2.3 --group "GROUP_ID" --signing-style manual --team-id TEAM_ID
  asc publish testflight --app "123" --ipa app.ipa --group "External Testers"
  asc publish testflight --app "123" --ipa app.ipa --group "G1,G2" --wait --notify
  asc publish testflight --app "123" --ipa app.ipa --group "External Testers" --submit --confirm
  asc publish testflight --app "123" --ipa app.ipa --group "External Testers" --uses-non-exempt-encryption false --submit --confirm
  asc publish testflight --app "123" --ipa app.ipa --group "GROUP_ID" --test-notes "Test instructions" --locale "en-US" --wait
  asc publish testflight --app "123" --ipa app.ipa --group "GROUP_ID" --from-dir "./test-notes"
  asc publish testflight --app "123" --build-id "BUILD_ID" --group "GROUP_ID" --wait
  asc publish testflight --app "123" --build-number "42" --group "GROUP_ID" --wait`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			ctx = asc.WithNoRedirectReads(ctx)
			appSelector := d.ResolveAppSelector(*appID)
			if appSelector.Value == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)\n\n")
				return shared.MissingRequiredUsageError("--app")
			}

			setFlags := collectSetFlags(fs)
			ipaValue := strings.TrimSpace(*ipaPath)
			pkgValue := strings.TrimSpace(*pkgPath)
			buildIDValue := strings.TrimSpace(*buildID)
			buildNumberValue := strings.TrimSpace(*buildNumber)
			versionValue := strings.TrimSpace(*version)
			if err := shared.RequireSingleFilterValue("--version", versionValue); err != nil {
				return d.UsageErr(err)
			}
			if err := shared.RequireSingleFilterValue("--build-number", buildNumberValue); err != nil {
				return d.UsageErr(err)
			}
			testNotesValue := strings.TrimSpace(*testNotes)
			localeValue := strings.TrimSpace(*locale)
			localBuildMode := localBuild.localBuildMode()
			if *uploadOnly {
				for _, flagName := range []string{"group", "notify", "submit", "confirm", "test-notes", "locale", "from-dir"} {
					if setFlags[flagName] {
						return d.InvalidUsageErrorf("--%s cannot be used with --upload-only", flagName)
					}
				}
				if setFlags["build-id"] {
					return d.InvalidUsageError("--build-id cannot be used with --upload-only")
				}
			}
			if err := validateLocalBuildFlagUsage(d, localBuild, setFlags); err != nil {
				return err
			}
			if localBuildMode {
				if err := validatePublishExportOptionsFlags(d, localBuild, setFlags); err != nil {
					return err
				}
				if err := validatePublishExportXcodebuildArgs(d, localBuild.exportXcodebuildArg); err != nil {
					return err
				}
			}

			if ipaValue != "" && pkgValue != "" {
				return d.InvalidUsageError("--ipa and --pkg are mutually exclusive")
			}
			uploadMode := ipaValue != "" || pkgValue != ""
			switch {
			case localBuildMode:
				if err := validateLocalBuildSelectors(d, localBuild, buildNumberValue); err != nil {
					return err
				}
				if ipaValue != "" {
					return d.InvalidUsageError("--ipa cannot be combined with --workspace or --project")
				}
				if pkgValue != "" {
					return d.InvalidUsageError("--pkg cannot be combined with --workspace or --project")
				}
				if buildIDValue != "" {
					return d.InvalidUsageError("--build-id cannot be combined with --workspace or --project")
				}
				if versionValue == "" {
					return d.RequiredFlagError("--version", "--version is required")
				}
			case uploadMode:
				if buildIDValue != "" {
					if ipaValue != "" {
						return d.InvalidUsageError("--ipa and --build-id are mutually exclusive")
					}
					return d.InvalidUsageError("--pkg and --build-id are mutually exclusive")
				}
				if pkgValue != "" {
					if err := validatePublishPKGMetadata(d, versionValue, buildNumberValue); err != nil {
						return err
					}
				}
			default:
				if *uploadOnly {
					return d.UsageError("--upload-only requires --ipa, --pkg, --workspace, or --project")
				}
				if buildIDValue == "" && buildNumberValue == "" {
					return d.MissingUsageError("--ipa or --pkg is required unless --build-id or --build-number is provided")
				}
				if buildIDValue != "" && buildNumberValue != "" {
					return d.InvalidUsageError("--build-id and --build-number are mutually exclusive when --ipa is not provided")
				}
				if versionValue != "" && buildNumberValue == "" {
					return d.InvalidUsageError("--version cannot be combined with --build-id")
				}
			}

			parsedGroupIDs := shared.SplitCSV(*groupIDs)
			var localizedNotes []shared.LocalizedTestNotes
			if !*uploadOnly {
				if len(parsedGroupIDs) == 0 {
					fmt.Fprintf(d.IO.ErrOut, "Error: --group is required\n\n")
					return shared.MissingRequiredUsageError("--group")
				}
				if *submit && !*confirm {
					fmt.Fprintln(d.IO.ErrOut, "Error: --confirm is required with --submit")
					return shared.MissingRequiredUsageError("--confirm")
				}
				if *confirm && !*submit {
					return shared.WithDiagnostic(d.InvalidUsageError("--confirm requires --submit. Leave out --confirm to only distribute the build, or add --submit to also submit it for beta app review."), shared.DiagnosticInvalidInput, "--confirm")
				}

				if setFlags["from-dir"] {
					if setFlags["test-notes"] || setFlags["locale"] {
						return d.InvalidUsageError("--from-dir cannot be used with --test-notes or --locale")
					}
					if err := d.RejectBlankFlags(fs, "from-dir"); err != nil {
						return err
					}
					notes, err := d.ReadTestNotesDir(strings.TrimSpace(*fromDir))
					if err != nil {
						return err
					}
					localizedNotes = notes
				}
				if testNotesValue != "" && localeValue == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --locale is required with --test-notes")
					return shared.MissingRequiredUsageError("--locale")
				}
				if testNotesValue == "" && localeValue != "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --test-notes is required with --locale")
					return shared.MissingRequiredUsageError("--test-notes")
				}
				if testNotesValue != "" {
					if err := shared.ValidateBuildLocalizationLocale(localeValue); err != nil {
						return d.UsageErr(err)
					}
					normalizedNotes, normalizeErr := shared.NormalizeTestNotesForCommand(d.IO.ErrOut, "--test-notes", testNotesValue)
					if normalizeErr != nil {
						return normalizeErr
					}
					testNotesValue = normalizedNotes
				}
			}

			encryptionAnswer, err := publishEncryptionAnswer(d, fs, *encryption)
			if err != nil {
				return err
			}
			if *pollInterval <= 0 {
				return d.InvalidUsageError("--poll-interval must be greater than 0")
			}
			if *timeout < 0 {
				return d.InvalidUsageError("--timeout must be greater than 0")
			}

			normalizedPlatform, err := shared.NormalizeAppStoreVersionPlatform(*platform)
			if err != nil {
				return d.UsageErr(err)
			}
			normalizedPlatform, err = validatePublishPrebuiltArtifactPlatform(d, ipaValue, pkgValue, normalizedPlatform, setFlags["platform"])
			if err != nil {
				return err
			}
			if localBuildMode {
				if err := validateLocalBuildArtifactFlags(d, localBuild, setFlags, normalizedPlatform); err != nil {
					return err
				}
			}

			var uploadFileInfo os.FileInfo
			uploadVersionValue := ""
			uploadBuildNumberValue := ""
			if uploadMode {
				if pkgValue != "" {
					uploadFileInfo, err = validatePublishPKGPathFn(d.OSPath(pkgValue))
					uploadVersionValue, uploadBuildNumberValue = versionValue, buildNumberValue
				} else {
					var info shared.IPABundleInfo
					uploadFileInfo, info, err = resolvePublishIPA(d, ipaValue, *version, *buildNumber, normalizedPlatform, setFlags["platform"])
					uploadVersionValue, uploadBuildNumberValue, normalizedPlatform = info.Version, info.BuildNumber, string(info.Platform)
				}
				if err != nil {
					return fmt.Errorf("publish testflight: %w", err)
				}
			}

			timeoutValue := resolvePublishTimeout(d, *timeout)
			client, err := publishClient(d, timeoutValue)
			if err != nil {
				return fmt.Errorf("publish testflight: %w", err)
			}
			newPublishRequestCtx := func() (context.Context, context.CancelFunc) {
				return shared.ContextWithTimeoutDuration(ctx, timeoutValue)
			}
			requestCtx, cancel := newPublishRequestCtx()
			if !localBuildMode {
				defer cancel()
			}

			preflightCtx := requestCtx
			if localBuildMode {
				cancel()
				var preflightCancel context.CancelFunc
				preflightCtx, preflightCancel = newPublishRequestCtx()
				defer preflightCancel()
			}
			resolvedPublishAppID, err := resolvePublishScopedAppIDFn(preflightCtx, client, appSelector)
			if err != nil {
				failure := fmt.Errorf("publish testflight: resolve app: %w", err)
				if localBuildMode || uploadMode {
					return failure
				}
				return writePublishPreflightFailure(d, *output.Output, *output.Pretty, buildIDValue, "app_resolution", "app_resolution_failed", failure)
			}

			var resolvedGroups []shared.ResolvedBetaGroup
			if !*uploadOnly {
				groupLookupCtx := preflightCtx
				resolvedGroups, err = resolvePublishBetaGroups(groupLookupCtx, client, resolvedPublishAppID, *groupIDs)
				if err != nil {
					return writePublishPreflightFailure(d, *output.Output, *output.Pretty, buildIDValue, "group_discovery", "group_discovery_failed", fmt.Errorf("publish testflight: %w", err))
				}
			}

			hasExternalGroups := shared.PlanBuildBetaGroupAssignment(resolvedGroups, shared.AddBuildBetaGroupsOptions{}).IncludesExternalGroup()
			buildAppVerified, appPrimaryLocale := false, ""
			platformValue := asc.Platform(normalizedPlatform)
			timeoutOverride := *timeout > 0
			uploaded := false
			resolvedVersionValue := ""
			resolvedBuildNumberValue := ""
			mode := asc.PublishModeExistingBuild
			var localBuildResult *publishLocalBuildExecutionResult

			var buildResp *asc.BuildResponse
			if localBuildMode {
				buildNumberValue, err = resolvePublishBuildNumber(preflightCtx, d, client, resolvedPublishAppID, versionValue, normalizedPlatform, localBuild, buildNumberValue)
				if err != nil {
					return fmt.Errorf("publish testflight: %w", err)
				}
				localBuildConfig, err := resolveLocalBuildConfig(d, localBuild, normalizedPlatform, versionValue, buildNumberValue)
				if err != nil {
					return fmt.Errorf("publish testflight: %w", err)
				}
				localBuildResult, err = runPublishLocalBuild(ctx, d, client, resolvedPublishAppID, normalizedPlatform, versionValue, buildNumberValue, *pollInterval, timeoutValue, timeoutOverride, localBuildConfig)
				if err != nil {
					return fmt.Errorf("publish testflight: %w", explainTestFlightUpload(d, err, fs, resolvedPublishAppID, normalizedPlatform, *uploadOnly))
				}
				requestCtx, cancel = newPublishRequestCtx()
				defer cancel()
				buildResp = localBuildResult.Build
				uploaded = localBuildResult.Uploaded
				resolvedVersionValue = localBuildResult.Version
				resolvedBuildNumberValue = localBuildResult.BuildNumber
				mode = asc.PublishModeLocalBuild
			} else if uploadMode {
				uploadArtifact := uploadBuildAndWaitForIDFn
				artifactPath := d.OSPath(ipaValue)
				mode = asc.PublishModeIPAUpload
				if pkgValue != "" {
					uploadArtifact = uploadPKGBuildAndWaitForIDFn
					artifactPath = d.OSPath(pkgValue)
					mode = asc.PublishModePKGUpload
				}
				uploadResult, err := uploadArtifact(
					requestCtx,
					d,
					client,
					resolvedPublishAppID,
					artifactPath,
					uploadFileInfo,
					uploadVersionValue,
					uploadBuildNumberValue,
					platformValue,
					*pollInterval,
					timeoutValue,
					timeoutOverride,
				)
				if err != nil {
					return fmt.Errorf("publish testflight: %w", explainTestFlightUpload(d, err, fs, resolvedPublishAppID, normalizedPlatform, *uploadOnly))
				}
				cancel()
				requestCtx, cancel = newPublishRequestCtx()
				defer cancel()

				buildResp = uploadResult.Build
				uploaded = true
				resolvedVersionValue = uploadResult.Version
				resolvedBuildNumberValue = uploadResult.BuildNumber
			} else if buildIDValue != "" {
				if appPrimaryLocale, err = shared.CheckBuildAppOwnership(requestCtx, client, resolvedPublishAppID, buildIDValue); err != nil {
					return writePublishPreflightFailure(d, *output.Output, *output.Pretty, buildIDValue, "build_ownership", "build_ownership_failed", fmt.Errorf("publish testflight: %w", err))
				}
				buildAppVerified = true
				buildResp, err = client.GetBuild(requestCtx, buildIDValue)
				if err != nil {
					return writePublishPreflightFailure(d, *output.Output, *output.Pretty, buildIDValue, "build_lookup", "build_lookup_failed", fmt.Errorf("publish testflight: failed to fetch build: %w", err))
				}
				if err := validatePublishBuildIdentity(buildResp, buildIDValue); err != nil {
					return writePublishPreflightFailure(d, *output.Output, *output.Pretty, buildIDValue, "build_identity", "build_identity_mismatch", fmt.Errorf("publish testflight: %w", err))
				}
				if setFlags["platform"] {
					resolvedVersionValue, err = verifyPublishBuildPlatform(requestCtx, client, buildIDValue, platformValue)
					if err != nil {
						return writePublishPreflightFailure(d, *output.Output, *output.Pretty, buildIDValue, "build_identity", "build_platform_unverified", fmt.Errorf("publish testflight: %w", err))
					}
				}
				resolvedBuildNumberValue = strings.TrimSpace(buildResp.Data.Attributes.Version)
			} else {
				buildResp, err = findPublishBuildByNumber(requestCtx, d, client, resolvedPublishAppID, versionValue, buildNumberValue, normalizedPlatform)
				if err != nil {
					return writePublishPreflightFailure(d, *output.Output, *output.Pretty, "", "build_lookup", "build_lookup_failed", fmt.Errorf("publish testflight: %w", err))
				}
				if appPrimaryLocale, err = shared.CheckBuildAppOwnership(requestCtx, client, resolvedPublishAppID, buildResp.Data.ID); err != nil {
					return writePublishPreflightFailure(d, *output.Output, *output.Pretty, buildResp.Data.ID, "build_ownership", "build_ownership_failed", fmt.Errorf("publish testflight: %w", err))
				}
				resolvedVersionValue, err = verifyPublishBuildPlatform(requestCtx, client, buildResp.Data.ID, platformValue)
				if err != nil {
					return writePublishPreflightFailure(d, *output.Output, *output.Pretty, buildResp.Data.ID, "build_identity", "build_platform_unverified", fmt.Errorf("publish testflight: %w", err))
				}
				buildAppVerified = true
				resolvedBuildNumberValue = strings.TrimSpace(buildResp.Data.Attributes.Version)
			}

			result := &asc.TestFlightPublishResult{
				Mode:            mode,
				BuildID:         buildResp.Data.ID,
				BuildVersion:    resolvedVersionValue,
				BuildNumber:     resolvedBuildNumberValue,
				GroupIDs:        resolvedPublishBetaGroupIDs(resolvedGroups),
				Uploaded:        uploaded,
				UploadOnly:      *uploadOnly,
				ProcessingState: buildResp.Data.Attributes.ProcessingState,
			}
			populateBuildVersion := func() {
				if buildIDValue == "" || result.BuildVersion != "" || requestCtx.Err() != nil {
					return
				}
				// Enrich receipts after required work, bounded by a short timeout
				// and the remaining publish budget, including caller cancellation.
				receiptCtx, cancel := shared.ContextWithTimeoutDuration(requestCtx, 5*time.Second)
				defer cancel()
				if preRelease, err := readPublishBuildPreRelease(receiptCtx, client, buildIDValue); err == nil {
					result.BuildVersion = strings.TrimSpace(preRelease.Version)
				}
			}
			completedStages := make([]string, 0, 6)
			hasProgress := uploaded
			if uploaded {
				if localBuildResult != nil {
					completedStages = append(completedStages, publishCompletedStageArchive, publishCompletedStageExport)
				}
				completedStages = append(completedStages, publishCompletedStageUpload)
			}
			reportPartialFailure := func(stage string, failure error) error {
				result.Status = "failed"
				if hasProgress {
					result.Status = publishPartialStatus
				}
				result.FailureStage = stage
				result.FailureCode = stage + "_failed"
				if stage == publishFailureStageNotification && result.NotificationRecovery != nil {
					result.FailureCode = "notification_delivery_unknown"
				}
				result.CompletedStages = append([]string(nil), completedStages...)
				result.ProcessingState = buildResp.Data.Attributes.ProcessingState
				populateBuildVersion()
				attachTestFlightLocalPublishResult(result, localBuildResult)
				if localBuildResult != nil && uploaded {
					steps := testFlightNextSteps(d, fs, resolvedPublishAppID, resolvedVersionValue, resolvedBuildNumberValue, normalizedPlatform, *uploadOnly, true)
					failure = withUploadedBuildSteps(failure, steps, testFlightStepsHint(fs))
				}
				return writePublishFailure(d, *output.Output, *output.Pretty, result, failure)
			}

			if *wait || encryptionAnswer != nil || testNotesValue != "" || len(localizedNotes) > 0 || (*submit && !isPublishBuildProcessed(buildResp)) || (uploaded && asc.BuildProcessingFailure(buildResp) != nil) {
				cancel()
				requestCtx, cancel = newPublishRequestCtx()
				defer cancel()
				processedBuildResp, waitErr := waitForPublishedBuild(requestCtx, d, client, buildResp, *pollInterval)
				result.UploadWarnings = shared.UploadWarnings(processedBuildResp, buildResp)
				shared.PrintUploadWarnings(d.IO.ErrOut, result.UploadWarnings)
				if !uploaded && processedBuildResp != nil {
					if err := validatePublishBuildIdentity(processedBuildResp, buildResp.Data.ID); err != nil {
						return reportPartialFailure(publishFailureStageBuildProcessing, fmt.Errorf("publish testflight: %w", err))
					}
				}
				if processedBuildResp != nil && strings.TrimSpace(processedBuildResp.Data.ID) == strings.TrimSpace(buildResp.Data.ID) {
					buildResp = processedBuildResp
					result.ProcessingState = buildResp.Data.Attributes.ProcessingState
				}
				if waitErr != nil {
					return reportPartialFailure(publishFailureStageBuildProcessing, fmt.Errorf("publish testflight: %w", waitErr))
				}
				completedStages = append(completedStages, publishCompletedStageBuildProcessing)
				cancel()
				requestCtx, cancel = newPublishRequestCtx()
				defer cancel()
			}

			answerExportCompliance := func() error {
				if encryptionAnswer == nil {
					return nil
				}
				answered, err := answerPublishExportCompliance(requestCtx, d, client, resolvedPublishAppID, buildResp, *encryptionAnswer, *pollInterval, testFlightContinueHint)
				if err != nil {
					return reportPartialFailure(publishFailureStageExportCompliance, fmt.Errorf("publish testflight: %w", err))
				}
				hasProgress = hasProgress || answered
				completedStages = append(completedStages, publishCompletedStageExportCompliance)
				if answered && !*uploadOnly {
					if _, err := shared.WaitForSettledExternalBuildState(requestCtx, d.IO.ErrOut, client, buildResp.Data.ID, buildResp.Data.Attributes.UsesNonExemptEncryption, *pollInterval); err != nil && !asc.IsNotFound(err) {
						return reportPartialFailure(publishFailureStageBetaDistribution, fmt.Errorf("publish testflight: read the TestFlight state of build %q: %w", buildResp.Data.ID, err))
					}
				}
				return nil
			}

			if *uploadOnly {
				if err := answerExportCompliance(); err != nil {
					return err
				}
				attachTestFlightLocalPublishResult(result, localBuildResult)
				return d.PrintOutput(result, *output.Output, *output.Pretty)
			}

			if !uploaded {
				if err := validatePublishBuildProcessingForDistribution(buildResp); err != nil {
					return reportPartialFailure(publishFailureStageBuildProcessing, err)
				}
			}
			if err := validatePublishBuildDistribution(buildResp, hasExternalGroups); err != nil {
				return reportPartialFailure(publishFailureStageBetaDistribution, err)
			}
			if err := answerExportCompliance(); err != nil {
				return err
			}
			groupsToAssign := resolvedGroups
			submissionGroupIDs := resolvedPublishBetaGroupIDs(resolvedGroups)
			externalSubmission := *submit && hasExternalGroups
			if externalSubmission {
				if !buildAppVerified {
					if appPrimaryLocale, err = shared.CheckBuildAppOwnership(requestCtx, client, resolvedPublishAppID, buildResp.Data.ID); err != nil {
						return reportPartialFailure(publishFailureStageBetaReview, fmt.Errorf("publish testflight: %w", err))
					}
				}
				if err := shared.CheckBuildBetaReviewReadiness(requestCtx, client, resolvedPublishAppID, buildResp.Data.ID, shared.BuildBetaReviewReadinessOptions{
					PrimaryLocale:           appPrimaryLocale,
					UsesNonExemptEncryption: buildResp.Data.Attributes.UsesNonExemptEncryption,
					PollInterval:            *pollInterval,
					Stderr:                  d.IO.ErrOut,
				}); err != nil {
					return reportPartialFailure(publishFailureStageBetaReview, fmt.Errorf("publish testflight: %w", err))
				}
			}
			if externalSubmission || (!uploaded && (hasExternalGroups || !*notify)) {
				groupsToAssign, err = missingPublishBuildGroups(requestCtx, client, buildResp.Data.ID, resolvedGroups, uploaded)
				if err != nil {
					return reportPartialFailure(publishFailureStageBetaDistribution, err)
				}
			}

			if *notify && !uploaded && hasExternalGroups && len(groupsToAssign) == 0 {
				result.NotificationRecovery = publishNotificationRecovery(buildResp.Data.ID)
			}

			if testNotesValue != "" || len(localizedNotes) > 0 {
				upsertOpts := shared.UpsertBetaBuildLocalizationOptions{
					AppID:        resolvedPublishAppID,
					Diagnostics:  d.IO.ErrOut,
					NotesWritten: func() { hasProgress = true },
					AppLocalizationCreated: func() {
						hasProgress = true
						if !slices.Contains(completedStages, "beta_app_localization") {
							completedStages = append(completedStages, "beta_app_localization")
						}
					},
				}
				if len(localizedNotes) > 0 {
					saved, err := shared.UpsertTestNotes(requestCtx, client, buildResp.Data.ID, localizedNotes, upsertOpts)
					if err != nil {
						if partial, ok := errors.AsType[*shared.TestNotesLanguagesError](err); ok {
							result.SavedTestNotesLocales, result.FailedTestNotesLocales, result.UnconfirmedTestNotesLocales = partial.Saved, partial.Failed, partial.Unconfirmed
						}
						hint := testNotesDirRetryHint
						if uploaded && localBuildResult == nil {
							hint = committedUploadLead + "Fix the cause first. " + testFlightNextSteps(d, fs, resolvedPublishAppID, resolvedVersionValue, resolvedBuildNumberValue, normalizedPlatform, false, true)
						}
						return reportPartialFailure(publishFailureStageTestNotes, shared.WithRecoveryHints(fmt.Errorf("publish testflight: %w", err), hint, testNotesDirJSONHint))
					}
					result.SavedTestNotesLocales = saved
				} else if _, err := shared.UpsertBetaBuildLocalization(requestCtx, client, buildResp.Data.ID, localeValue, testNotesValue, upsertOpts); err != nil {
					recoveryErr := shared.NewTestNotesRecoveryError(buildResp.Data.ID, localeValue, testNotesValue, uploaded, err)
					result.Recovery = recoveryErr.Recovery()
					return reportPartialFailure(publishFailureStageTestNotes, fmt.Errorf("publish testflight: %w", recoveryErr))
				}
				completedStages = append(completedStages, publishCompletedStageTestNotes)
			}

			addOptions := shared.AddBuildBetaGroupsOptions{
				// Apple requires Xcode Cloud builds to be added to internal groups manually,
				// so only skip redundant internal-group adds for builds uploaded by this command.
				SkipInternalWithAllBuilds: uploaded,
				Notify:                    *notify && result.NotificationRecovery == nil,
			}
			addGroups := func(groups []shared.ResolvedBetaGroup) (*shared.AddBuildBetaGroupsResult, error) {
				if uploaded {
					return addUploadedBuildBetaGroupsFn(requestCtx, d, client, buildResp.Data.ID, groups, addOptions)
				} else if *wait {
					return addBuildBetaGroupsWithPropagation(requestCtx, d, client, buildResp.Data.ID, groups, addOptions, "TestFlight build")
				}
				return shared.AddBuildBetaGroups(requestCtx, client, buildResp.Data.ID, groups, addOptions)
			}
			addResult, err := addGroups(groupsToAssign)
			if !uploaded && shared.IsInternalGroupRefusal(err) {
				// Apple refuses the whole request when it includes an internal
				// group that gets the build by itself, so add only the others.
				plan := shared.PlanBuildBetaGroupAssignment(groupsToAssign, shared.AddBuildBetaGroupsOptions{SkipInternalWithAllBuilds: true})
				if covered := plan.SkippedInternalAllBuildsGroups; len(covered) > 0 {
					if addOptions.Notify && len(plan.GroupsToAdd) == 0 {
						addOptions.Notify = false
						result.NotificationRecovery = publishNotificationRecovery(buildResp.Data.ID)
					}
					if addResult, err = addGroups(plan.GroupsToAdd); err == nil {
						for _, group := range covered {
							result.AlreadyCoveredGroupIDs = append(result.AlreadyCoveredGroupIDs, group.ID)
							shared.NoteInternalGroupCovered(d.IO.ErrOut, group)
						}
					}
				}
			}
			if err != nil {
				failureStage := publishFailureStageBetaDistribution
				var processingFailure *postUploadBuildProcessingFailure
				if errors.As(err, &processingFailure) {
					buildResp = processingFailure.build
					result.ProcessingState = buildResp.Data.Attributes.ProcessingState
					return reportPartialFailure(publishFailureStageBuildProcessing, fmt.Errorf("publish testflight: %w", err))
				}
				var partialErr *asc.BuildBetaGroupsPartialError
				if errors.As(err, &partialErr) {
					hasProgress = true
					completedStages = append(completedStages, publishCompletedStageBetaDistribution)
					failureStage = publishFailureStageNotification
					result.NotificationRecovery = publishNotificationRecovery(buildResp.Data.ID)
				}
				wrapped := wrapPublishTestFlightAddGroupsError(err)
				if shared.IsMissingBetaAppDescription(err) {
					return reportPartialFailure(failureStage, shared.DiagnoseMissingBetaAppDescription(wrapped, resolvedPublishAppID))
				}
				return reportPartialFailure(failureStage, shared.DiagnoseBuildBetaGroupNotFound(wrapped, shared.BuildBetaGroupNotFoundOptions{
					AppID:              resolvedPublishAppID,
					BuildID:            buildResp.Data.ID,
					ProcessingState:    buildResp.Data.Attributes.ProcessingState,
					Groups:             groupsToAssign,
					CanSuggestWaitFlag: !uploaded && !*wait,
					RetriedPropagation: uploaded || *wait,
					NoTestFlightRecord: !hasExternalGroups &&
						shared.IsBuildBetaGroupBuildNotFoundError(err, buildResp.Data.ID) &&
						shared.BuildHasNoTestFlightRecord(requestCtx, client, buildResp.Data.ID),
				}))
			}
			hasProgress = hasProgress || len(addResult.AddedGroupIDs) > 0
			completedStages = append(completedStages, publishCompletedStageBetaDistribution)

			var notified *bool
			if addOptions.Notify {
				value := addResult.NotificationAction == asc.BuildBetaGroupsNotificationActionManual
				notified = &value
			}
			result.Notified = notified
			result.NotificationAction = addResult.NotificationAction

			submissionResult, err := shared.SubmitBuildBetaReviewIfNeeded(requestCtx, client, buildResp.Data.ID, resolvedGroups, submissionGroupIDs, *submit, "publish testflight")
			if err != nil {
				return reportPartialFailure(publishFailureStageBetaReview, err)
			}
			if submissionResult.Message != "" {
				fmt.Fprintln(d.IO.ErrOut, submissionResult.Message)
			}

			var betaReviewSubmitted *bool
			if *submit {
				value := submissionResult.Submitted
				betaReviewSubmitted = &value
			}

			reportSkippedInternalAllBuildsGroups(d, addResult.SkippedInternalAllBuildsGroups)
			result.BetaReviewSubmitted = betaReviewSubmitted
			result.BetaReviewSubmissionID = submissionResult.SubmissionID
			result.BetaReviewState = submissionResult.ReviewState
			if result.NotificationRecovery != nil {
				if submissionResult.Created {
					hasProgress = true
					completedStages = append(completedStages, "beta_review_submission")
				}
				return reportPartialFailure(publishFailureStageNotification, errors.New(result.NotificationRecovery.Message))
			}
			populateBuildVersion()
			// A submission that Apple approved earlier may still wait for its release.
			reusedApproval := submissionResult.Submitted && !submissionResult.Created && strings.EqualFold(submissionResult.ReviewState, "APPROVED")
			if hasExternalGroups && (!*submit || reusedApproval) {
				detailCtx, cancelDetail := context.WithTimeout(requestCtx, 5*time.Second)
				if detail, err := client.GetBuildBuildBetaDetail(detailCtx, buildResp.Data.ID); err == nil {
					if !*submit {
						result.ExternalBuildState = detail.Data.Attributes.ExternalBuildState
					}
					// A notification sent here released an approved build already.
					detail.Data.Attributes.AutoNotifyEnabled = detail.Data.Attributes.AutoNotifyEnabled || result.NotificationAction == asc.BuildBetaGroupsNotificationActionManual
					if reusedApproval {
						shared.NoteApprovedBuildNotReleased(d.IO.ErrOut, buildResp.Data.ID, detail.Data.Attributes)
					} else {
						shared.NoteExternalTestersWait(d.IO.ErrOut, buildResp.Data.ID, detail.Data.Attributes)
					}
				}
				cancelDetail()
			}
			shared.NoteBetaGroupsWithoutTesters(requestCtx, d, client, resolvedPublishAppID, resolvedGroups)
			attachTestFlightLocalPublishResult(result, localBuildResult)

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func reportSkippedInternalAllBuildsGroups(d *shared.Deps, groups []shared.ResolvedBetaGroup) {
	for _, group := range groups {
		fmt.Fprintf(
			d.IO.ErrOut,
			"Skipped internal group %q (%s) because it already receives all builds\n",
			group.NameForDisplay(),
			shared.SanitizeTerminal(group.ID),
		)
	}
}

// newPublishAppStoreCommand uploads a prebuilt artifact or local build, attaches it to an App Store version, and optionally submits it.
func newPublishAppStoreCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("publish appstore", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (required, or ASC_APP_ID env)")
	ipaPath := fs.String("ipa", "", "Path to prebuilt .ipa file (iOS, tvOS, visionOS; use --pkg for macOS)")
	pkgPath := fs.String("pkg", "", "Path to prebuilt macOS .pkg file (requires --version and --build-number)")
	version := fs.String("version", "", "App Store version string (defaults to IPA version; required with --pkg)")
	buildNumber := fs.String("build-number", "", "CFBundleVersion (auto-extracted from IPA; required with --pkg)")
	platform := fs.String("platform", "IOS", "Platform: IOS, MAC_OS, TV_OS, VISION_OS (auto-detected from prebuilt artifacts when omitted)")
	releaseFlags := shared.BindVersionReleaseFlags(fs)
	metadataDir := fs.String("metadata-dir", "", "Metadata directory with version/<version>/*.json files to apply after ensuring the App Store version")
	submit := fs.Bool("submit", false, "Submit for review after attaching build")
	confirm := fs.Bool("confirm", false, "Confirm submission (required with --submit)")
	dryRun := fs.Bool("dry-run", false, "Preview high-level publish plan without uploading or submitting")
	wait := fs.Bool("wait", false, "Wait for build processing")
	pollInterval := fs.Duration("poll-interval", shared.PublishDefaultPollInterval, "Polling interval for --wait and build discovery")
	timeout := fs.Duration("timeout", 0, "Override upload + processing timeout; also applies to submission with --submit (e.g., 30m)")
	restart := fs.Bool("restart", false, "Ignore the journal of an earlier run of this publish and start from the first step")
	encryption := bindPublishEncryptionFlag(fs)
	localBuild := bindPublishLocalBuildFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "appstore",
		ShortUsage: "asc publish appstore [flags]",
		ShortHelp:  "Canonical App Store upload + submit workflow.",
		LongHelp: `Use this as the canonical high-level App Store publish command.

Workflow:
1. Build locally with Xcode or upload an IPA or macOS PKG
2. Wait for build processing (if --wait or --uses-non-exempt-encryption)
3. Find or create the App Store version
4. Set the release type and phased release (if --release-type or --phased-release)
5. Apply version localization metadata (if --metadata-dir)
6. Attach the build to the version
7. Optionally submit for review with --submit --confirm

--release-type sets how the version goes live after approval, and SCHEDULED
needs --earliest-release-date. --phased-release creates a phased release when
the version has none. On an existing version only the settings you pass are
changed, and only when they differ. If App Store Connect does not take them, the
command stops before the review submission. Without these flags the version
keeps its release settings.

--uses-non-exempt-encryption answers export compliance for a build that has no
answer yet, which is a build whose Info.plist does not set
ITSAppUsesNonExemptEncryption. It waits for processing, leaves a build with the
same answer unchanged, and stops when the build has the opposite answer.
Without the flag the command never answers for you. An app that answers true
may also need an encryption declaration (asc encryption declarations).

If the version is already in a draft review submission that also holds
subscription items, --submit sends them to App Review with the version: it
names each one on stderr before submitting, and the JSON receipt lists every
submitted item in reviewItems.

Runs with --ipa or --pkg are resumable. Each completed step and the IDs it
produced are recorded in .asc/publish/journals/ under the working directory.
Rerunning the same command (same app, version, platform, and build number)
resumes from that journal: each recorded step is re-verified in App Store
Connect and skipped only if it still holds, otherwise it runs again. Pass
--restart to ignore the journal. The JSON receipt lists each step in steps
with status done, skipped-verified, redone, or failed; a failed step carries
the command that resumes the run. After --submit, the receipt's next field
names the command that waits for App Review; this command does not wait.

Use ` + "`asc release stage`" + ` when you want metadata-driven preparation without
submission. Use ` + "`asc validate`" + ` to run readiness checks before you add
` + "`--submit`" + `. Use ` + "`--dry-run`" + ` to preview the planned mutation
sequence without uploading or submitting.

Examples:
  asc publish appstore --app "123" --ipa app.ipa --version 1.2.3
  asc publish appstore --app "123" --pkg MacApp.pkg --version 1.2.3 --build-number 42
  asc publish appstore --app "123" --ipa app.ipa --version 1.2.3 --metadata-dir ./metadata --submit --confirm
  asc publish appstore --app "123" --ipa app.ipa --version 1.2.3 --submit --dry-run
  asc publish appstore --app "123" --ipa app.ipa --version 1.2.3 --release-type MANUAL --phased-release --submit --confirm
  asc publish appstore --app "123" --ipa app.ipa --version 1.2.3 --uses-non-exempt-encryption false --submit --confirm
  asc publish appstore --app "123" --workspace App.xcworkspace --scheme App --version 1.2.3
  asc publish appstore --app "123" --workspace MacApp.xcworkspace --scheme MacApp --version 1.2.3 --platform MAC_OS --pkg-path .asc/artifacts/MacApp.pkg
  asc publish appstore --app "123" --workspace App.xcworkspace --scheme App --version 1.2.3 --signing-style manual --team-id TEAM_ID
  asc publish appstore --app "123" --ipa app.ipa --version 1.2.3 --submit --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) (retErr error) {
			if *submit && !*confirm && !*dryRun {
				fmt.Fprintln(d.IO.ErrOut, "Error: --confirm is required with --submit")
				return shared.MissingRequiredUsageError("--confirm")
			}
			if *confirm && !*submit {
				return shared.WithDiagnostic(d.InvalidUsageError("--confirm requires --submit. Leave out --confirm to publish without a review submission, or add --submit to also submit the version."), shared.DiagnosticInvalidInput, "--confirm")
			}

			appSelector := d.ResolveAppSelector(*appID)
			if appSelector.Value == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)\n\n")
				return shared.MissingRequiredUsageError("--app")
			}

			setFlags := collectSetFlags(fs)
			ipaValue := strings.TrimSpace(*ipaPath)
			pkgValue := strings.TrimSpace(*pkgPath)
			versionValue := strings.TrimSpace(*version)
			buildNumberValue := strings.TrimSpace(*buildNumber)
			if err := shared.RequireSingleFilterValue("--version", versionValue); err != nil {
				return d.UsageErr(err)
			}
			if err := shared.RequireSingleFilterValue("--build-number", buildNumberValue); err != nil {
				return d.UsageErr(err)
			}
			metadataDirValue := strings.TrimSpace(*metadataDir)
			localBuildMode := localBuild.localBuildMode()
			if err := validateLocalBuildFlagUsage(d, localBuild, setFlags); err != nil {
				return err
			}
			if localBuildMode {
				if err := validatePublishExportOptionsFlags(d, localBuild, setFlags); err != nil {
					return err
				}
				if err := validatePublishExportXcodebuildArgs(d, localBuild.exportXcodebuildArg); err != nil {
					return err
				}
			}
			if setFlags["metadata-dir"] && metadataDirValue == "" {
				return d.InvalidUsageError("--metadata-dir cannot be empty")
			}
			if *restart && localBuildMode {
				return d.UsageError("--restart applies to --ipa and --pkg runs, which keep a journal")
			}
			if ipaValue != "" && pkgValue != "" {
				return d.InvalidUsageError("--ipa and --pkg are mutually exclusive")
			}
			switch {
			case localBuildMode:
				if err := validateLocalBuildSelectors(d, localBuild, buildNumberValue); err != nil {
					return err
				}
				if ipaValue != "" {
					return d.InvalidUsageError("--ipa cannot be combined with --workspace or --project")
				}
				if pkgValue != "" {
					return d.InvalidUsageError("--pkg cannot be combined with --workspace or --project")
				}
				if versionValue == "" {
					return d.RequiredFlagError("--version", "--version is required")
				}
			case ipaValue == "" && pkgValue == "":
				fmt.Fprintf(d.IO.ErrOut, "Error: --ipa or --pkg is required\n\n")
				return shared.MissingRequiredUsageError("")
			case pkgValue != "":
				if err := validatePublishPKGMetadata(d, versionValue, buildNumberValue); err != nil {
					return err
				}
			}
			encryptionAnswer, err := publishEncryptionAnswer(d, fs, *encryption)
			if err != nil {
				return err
			}
			releaseSettings, err := releaseFlags.Settings(d, "publish appstore")
			if err != nil {
				return err
			}
			waitForProcessing := *wait || encryptionAnswer != nil
			if *pollInterval <= 0 {
				return d.InvalidUsageError("--poll-interval must be greater than 0")
			}
			if *timeout < 0 {
				return d.InvalidUsageError("--timeout must be greater than 0")
			}

			normalizedPlatform, err := shared.NormalizeAppStoreVersionPlatform(*platform)
			if err != nil {
				return d.UsageErr(err)
			}
			normalizedPlatform, err = validatePublishPrebuiltArtifactPlatform(d, ipaValue, pkgValue, normalizedPlatform, setFlags["platform"])
			if err != nil {
				return err
			}
			if localBuildMode {
				if err := validateLocalBuildArtifactFlags(d, localBuild, setFlags, normalizedPlatform); err != nil {
					return err
				}
			}

			var fileInfo os.FileInfo
			ipaBundleID := ""
			if ipaValue != "" || pkgValue != "" {
				if pkgValue != "" {
					fileInfo, err = validatePublishPKGPathFn(d.OSPath(pkgValue))
				} else {
					var info shared.IPABundleInfo
					fileInfo, info, err = resolvePublishIPA(d, ipaValue, *version, *buildNumber, normalizedPlatform, setFlags["platform"])
					versionValue, buildNumberValue, normalizedPlatform = info.Version, info.BuildNumber, string(info.Platform)
					ipaBundleID = info.BundleID
				}
				if err != nil {
					return fmt.Errorf("publish appstore: %w", err)
				}
			}

			var metadataValuesByLocale map[string]map[string]string
			if metadataDirValue != "" {
				var nullFields []publishNullMetadataField
				metadataValuesByLocale, nullFields, err = loadPublishVersionMetadata(d.OSPath(metadataDirValue), versionValue)
				if err != nil {
					return d.UsageErr(fmt.Errorf("--metadata-dir %q: %w", metadataDirValue, err))
				}
				if err := shared.ValidateVersionLocalizationValueSet(metadataValuesByLocale); err != nil {
					return d.UsageErr(fmt.Errorf("--metadata-dir %q: %w", metadataDirValue, err))
				}
				warnPublishNullMetadata(d, nullFields, versionValue, normalizedPlatform)
			}

			platformValue := asc.Platform(normalizedPlatform)
			timeoutOverride := *timeout > 0
			mode := asc.PublishModeIPAUpload
			if pkgValue != "" {
				mode = asc.PublishModePKGUpload
			}
			var localBuildConfig publishLocalBuildConfig
			timeoutValue := resolvePublishTimeout(d, *timeout)
			newPublishRequestCtx := func() (context.Context, context.CancelFunc) {
				return shared.ContextWithTimeoutDuration(ctx, timeoutValue)
			}

			var client *asc.Client
			var requestCtx context.Context
			var cancel context.CancelFunc
			resolvedPublishAppID := appSelector.Value

			if *dryRun && canPlanAppStorePublishWithoutASC(resolvedPublishAppID, localBuildMode, buildNumberValue) {
				if localBuildMode {
					localBuildConfig, err = resolveLocalBuildConfig(d, localBuild, normalizedPlatform, versionValue, buildNumberValue)
					if err != nil {
						return fmt.Errorf("publish appstore: %w", err)
					}
					mode = asc.PublishModeLocalBuild
				}
			} else {
				client, err = publishClient(d, timeoutValue)
				if err != nil {
					return fmt.Errorf("publish appstore: %w", err)
				}
				requestCtx, cancel = newPublishRequestCtx()
				if !localBuildMode {
					defer cancel()
				}

				preflightCtx := requestCtx
				if localBuildMode {
					cancel()
					var preflightCancel context.CancelFunc
					preflightCtx, preflightCancel = newPublishRequestCtx()
					defer preflightCancel()
				}
				resolvedPublishAppID, err = resolvePublishScopedAppIDFn(preflightCtx, client, appSelector)
				if err != nil {
					return fmt.Errorf("publish appstore: resolve app: %w", err)
				}

				if localBuildMode {
					buildNumberValue, err = resolvePublishBuildNumber(preflightCtx, d, client, resolvedPublishAppID, versionValue, normalizedPlatform, localBuild, buildNumberValue)
					if err != nil {
						return fmt.Errorf("publish appstore: %w", err)
					}
					localBuildConfig, err = resolveLocalBuildConfig(d, localBuild, normalizedPlatform, versionValue, buildNumberValue)
					if err != nil {
						return fmt.Errorf("publish appstore: %w", err)
					}
					mode = asc.PublishModeLocalBuild
				}
			}

			checkMetadataURLs := func(ctx context.Context, version string) error {
				err := requireAcceptedMetadataURLs(ctx, d, client, resolvedPublishAppID, version, normalizedPlatform, metadataValuesByLocale)
				if shared.IsLocalizationInputError(err) {
					return d.UsageErr(fmt.Errorf("--metadata-dir %q: %w", metadataDirValue, err))
				}
				return err
			}
			switch {
			case localBuildMode && !*dryRun:
				// The exported build decides the version.
				requestedVersion := versionValue
				localBuildConfig.beforeUpload = func(ctx context.Context, exported string) error {
					if metadataDirValue != "" && !shared.IsEquivalentAppStoreVersion(requestedVersion, exported) {
						return exportedVersionMetadataError(requestedVersion, exported)
					}
					return checkMetadataURLs(ctx, exported)
				}
			case client != nil && !localBuildMode:
				if err := checkMetadataURLs(ctx, versionValue); err != nil {
					return fmt.Errorf("publish appstore: %w", err)
				}
				cancel()
				requestCtx, cancel = newPublishRequestCtx()
				defer cancel()
			default:
				if err := shared.ValidateVersionLocalizationURLs(metadataValuesByLocale); err != nil {
					fmt.Fprintf(d.IO.ErrOut, "Warning: --metadata-dir %q: %v; unless App Store Connect already has this text, the publish stops before the upload\n", metadataDirValue, err)
				}
			}

			var run *publishRun
			if !localBuildMode && publishJournalsEnabled() {
				run = &publishRun{
					d:    d,
					path: publishJournalPath(resolvedPublishAppID, versionValue, normalizedPlatform),
					journal: publishJournal{
						SchemaVersion: publishJournalSchemaVersion,
						AppID:         resolvedPublishAppID,
						Version:       versionValue,
						Platform:      normalizedPlatform,
						BuildNumber:   buildNumberValue,
						Completed:     []string{},
					},
				}
				run.prior, err = loadPublishJournal(d, run.path, buildNumberValue, *restart)
				if err != nil {
					return fmt.Errorf("publish appstore: %w", err)
				}
				if run.prior == nil {
					run.prior = &publishJournal{}
				}
			}

			if *dryRun {
				result := plannedAppStorePublishResult(mode, versionValue, buildNumberValue, waitForProcessing, encryptionAnswer != nil, *submit, metadataDirValue != "", localBuildMode, localBuildConfig, releaseSettings)
				for i, step := range result.Plan {
					if run != nil && run.prior.done(step.Name) {
						result.Plan[i].Status = publishPlanStatusVerify
						result.Plan[i].Message = "Completed by an earlier run (journal " + run.path + "); re-verified in App Store Connect and skipped if it still holds."
						if step.Name == publishPlanStepApplyReleaseSettings {
							result.Plan[i].Message = step.Message + " " + result.Plan[i].Message
						}
					}
				}
				return d.PrintOutput(result, *output.Output, *output.Pretty)
			}

			uploaded, attached := false, false
			var uploadWarnings []asc.StateDetail
			var releaseSettingsResult *asc.AppStoreVersionReleaseSettings
			defer func() {
				retErr = appStoreContinuation{
					appID:       resolvedPublishAppID,
					version:     versionValue,
					buildNumber: buildNumberValue,
					platform:    normalizedPlatform,
					metadataDir: d.TypedFlagValue(fs.Lookup("metadata-dir")),
					submit:      *submit,
					release:     releaseSettings,
				}.explain(retErr, localBuildMode, uploaded)
			}()
			if run != nil {
				if len(run.prior.Completed) > 0 {
					fmt.Fprintf(d.IO.ErrOut, "Resuming after step %s, journal %s.\n", run.prior.Completed[len(run.prior.Completed)-1], run.path)
				} else if run.prior.BuildUploadID != "" {
					fmt.Fprintf(d.IO.ErrOut, "Resuming committed build upload %s, journal %s.\n", run.prior.BuildUploadID, run.path)
				}
				artifactFlag := "ipa"
				if pkgValue != "" {
					artifactFlag = "pkg"
				}
				rerun := publishAppStoreRerunCommand(resolvedPublishAppID, artifactFlag, d.TypedFlagValue(fs.Lookup(artifactFlag)), versionValue, buildNumberValue, normalizedPlatform, d.TypedFlagValue(fs.Lookup("metadata-dir")), *wait, *submit)
				if timeoutOverride && rerun != "" {
					rerun += " --timeout " + timeout.String()
				}
				if *pollInterval != shared.PublishDefaultPollInterval && rerun != "" {
					rerun += " --poll-interval " + pollInterval.String()
				}
				if encryptionAnswer != nil && rerun != "" {
					rerun += fmt.Sprintf(" --%s %t", publishEncryptionFlag, *encryptionAnswer)
				}
				if releaseSettings.Requested() && rerun != "" {
					rerun += " " + strings.Join(releaseSettings.Args(), " ")
				}
				defer func() {
					if _, refused := errors.AsType[*landedUploadError](retErr); refused {
						rerun = ""
					}
					if retErr == nil || run.current == "" {
						return
					}
					if _, ok := errors.AsType[*oppositeComplianceAnswerError](retErr); ok {
						rerun = ""
					}
					if _, refused := errors.AsType[*shared.PhasedReleaseRefusedError](retErr); refused {
						rerun = ""
					}
					run.fail(run.current, rerun)
					receipt := &asc.AppStorePublishResult{
						Mode:         mode,
						BuildVersion: versionValue,
						BuildNumber:  buildNumberValue,
						BuildID:      run.journal.BuildID,
						VersionID:    run.journal.VersionID,
						Uploaded:     uploaded,
						Attached:     attached,
						Journal:      run.recordedPath(),
						Steps:        run.steps,

						ReleaseSettings: releaseSettingsResult,
						UploadWarnings:  uploadWarnings,
					}
					_ = d.PrintOutput(receipt, *output.Output, *output.Pretty)
				}()
			}

			var buildResp *asc.BuildResponse
			reuploadReason := ""
			var localBuildResult *publishLocalBuildExecutionResult
			if localBuildMode {
				localBuildResult, err = runPublishLocalBuild(ctx, d, client, resolvedPublishAppID, normalizedPlatform, versionValue, buildNumberValue, *pollInterval, timeoutValue, timeoutOverride, localBuildConfig)
				if err != nil {
					return fmt.Errorf("publish appstore: %w", err)
				}
				buildResp = localBuildResult.Build
				versionValue = localBuildResult.Version
				buildNumberValue = localBuildResult.BuildNumber
				uploaded = localBuildResult.Uploaded
			} else {
				run.start(publishPlanStepUploadBuild)
				if ipaBundleID != "" && run.priorDone(publishPlanStepUploadBuild) {
					// The upload checks this itself; a resumed run skips the upload.
					lookupCtx, lookupCancel := d.Timeout(requestCtx)
					err := shared.ValidateIPAAppBundleID(lookupCtx, client, resolvedPublishAppID, ipaBundleID)
					lookupCancel()
					if err != nil {
						return fmt.Errorf("publish appstore: %w", err)
					}
				}
				if run != nil && run.prior.BuildUploadID != "" {
					buildResp, reuploadReason, err = resumeCommittedUpload(requestCtx, d, client, resolvedPublishAppID, run.prior.BuildUploadID, versionValue, buildNumberValue, normalizedPlatform, *pollInterval)
					if err != nil {
						return fmt.Errorf("publish appstore: %w", err)
					}
				} else if run.priorDone(publishPlanStepUploadBuild) {
					existing, getErr := client.GetBuild(requestCtx, run.prior.BuildID, journaledBuildInclude)
					switch {
					case getErr == nil && journaledBuildMatches(existing, resolvedPublishAppID, versionValue, buildNumberValue, normalizedPlatform):
						buildResp = existing
					case getErr == nil || asc.IsMissingResourceOfType(getErr, "builds"):
						reuploadReason = fmt.Sprintf("journaled build %s is not build %s of version %s for %s in App Store Connect", run.prior.BuildID, buildNumberValue, versionValue, normalizedPlatform)
					default:
						return fmt.Errorf("publish appstore: %w", unverifiedJournalError("build "+run.prior.BuildID, getErr))
					}
				}
				if buildResp != nil {
					state := strings.ToUpper(strings.TrimSpace(buildResp.Data.Attributes.ProcessingState))
					if state == asc.BuildProcessingStateFailed || state == asc.BuildProcessingStateInvalid {
						reuploadReason = fmt.Sprintf("App Store Connect could not process journaled build %s (processingState %s)", buildResp.Data.ID, state)
						buildResp = nil
					}
				}
			}
			if !localBuildMode && buildResp == nil {
				uploadArtifact := uploadBuildAndWaitForIDFn
				artifactPath := d.OSPath(ipaValue)
				if pkgValue != "" {
					uploadArtifact = uploadPKGBuildAndWaitForIDFn
					artifactPath = d.OSPath(pkgValue)
				}
				uploadResult, err := uploadArtifact(requestCtx, d, client, resolvedPublishAppID, artifactPath, fileInfo, versionValue, buildNumberValue, platformValue, *pollInterval, timeoutValue, timeoutOverride)
				if err != nil {
					_, committed := errors.AsType[*committedUploadError](err)
					uploaded = committed && !buildUploadRejected(err)
					run.recordCommittedUpload(err)
					return fmt.Errorf("publish appstore: %w", err)
				}
				buildResp = uploadResult.Build
				versionValue = uploadResult.Version
				buildNumberValue = uploadResult.BuildNumber
				uploaded = true
			}
			if run != nil {
				run.journal.BuildID = buildResp.Data.ID
				run.finish(publishPlanStepUploadBuild, !uploaded, reuploadReason)
			}

			if waitForProcessing || asc.BuildProcessingFailure(buildResp) != nil {
				run.start(publishPlanStepWaitForBuildProcessing)
				processed := run.priorDone(publishPlanStepWaitForBuildProcessing) && !uploaded && isPublishBuildProcessed(buildResp)
				if !processed {
					cancel()
					requestCtx, cancel = newPublishRequestCtx()
					defer cancel()
					processedBuildResp, err := waitForPublishedBuild(requestCtx, d, client, buildResp, *pollInterval)
					uploadWarnings = shared.UploadWarnings(processedBuildResp, buildResp)
					shared.PrintUploadWarnings(d.IO.ErrOut, uploadWarnings)
					if err != nil {
						return fmt.Errorf("publish appstore: %w", err)
					}
					buildResp = processedBuildResp
					cancel()
					requestCtx, cancel = newPublishRequestCtx()
					defer cancel()
				}
				if run != nil {
					run.finish(publishPlanStepWaitForBuildProcessing, processed, fmt.Sprintf("build %s was not processed", buildResp.Data.ID))
				}
			}

			if encryptionAnswer != nil {
				run.start(publishPlanStepAnswerExportCompliance)
				answered, err := answerPublishExportCompliance(requestCtx, d, client, resolvedPublishAppID, buildResp, *encryptionAnswer, *pollInterval, appStoreContinueHintFor(releaseSettings))
				if err != nil {
					return fmt.Errorf("publish appstore: %w", err)
				}
				if run != nil {
					run.finish(publishPlanStepAnswerExportCompliance, !answered, fmt.Sprintf("build %s had no export compliance answer", buildResp.Data.ID))
				}
			}

			run.start(publishPlanStepEnsureVersion)
			versionResp, versionCreated, err := findOrCreatePublishAppStoreVersion(ctx, d, client, resolvedPublishAppID, versionValue, platformValue, releaseSettings)
			if err != nil {
				return fmt.Errorf("publish appstore: %w", err)
			}
			if run != nil {
				run.journal.VersionID = versionResp.Data.ID
				sameVersion := run.prior.done(publishPlanStepEnsureVersion) && run.prior.VersionID == versionResp.Data.ID
				run.finish(publishPlanStepEnsureVersion, sameVersion, fmt.Sprintf("journaled version %s is now %s", run.prior.VersionID, versionResp.Data.ID))
			}

			if releaseSettings.Requested() {
				run.start(publishPlanStepApplyReleaseSettings)
				releaseSettingsResult, err = shared.EnsureVersionReleaseSettings(ctx, d, client, versionResp.Data.ID, versionResp, versionCreated, releaseSettings, false)
				if err != nil {
					return fmt.Errorf("publish appstore: %w", err)
				}
				if run != nil {
					run.finish(publishPlanStepApplyReleaseSettings, len(releaseSettingsResult.Changes) == 0, fmt.Sprintf("version %s did not have the requested release settings", versionResp.Data.ID))
				}
			}

			if metadataDirValue != "" {
				run.start(publishPlanStepApplyMetadata)
				_, metadataErr := applyPublishVersionMetadataFn(ctx, d, client, publishVersionMetadataOptions{
					VersionID:      versionResp.Data.ID,
					Version:        versionValue,
					Dir:            metadataDirValue,
					ValuesByLocale: metadataValuesByLocale,
				})
				if metadataErr != nil {
					if shared.IsLocalizationInputError(metadataErr) {
						return d.UsageErr(fmt.Errorf("--metadata-dir %q: %w", metadataDirValue, metadataErr))
					}
					return fmt.Errorf("publish appstore: apply metadata: %w", metadataErr)
				}
				if run != nil {
					run.finish(publishPlanStepApplyMetadata, false, "metadata is reapplied on every run")
				}
			}

			resolvedBuildNumberValue := shared.FirstNonEmpty(strings.TrimSpace(buildResp.Data.Attributes.Version), buildNumberValue)

			result := &asc.AppStorePublishResult{
				Mode:         mode,
				BuildVersion: versionValue,
				BuildNumber:  resolvedBuildNumberValue,
				BuildID:      buildResp.Data.ID,
				VersionID:    versionResp.Data.ID,
				Uploaded:     uploaded,
				Attached:     false,
				Submitted:    false,

				ReleaseSettings: releaseSettingsResult,
				UploadWarnings:  uploadWarnings,
			}

			attachLocalPublishResult := func() {
				if localBuildResult == nil {
					return
				}
				result.Archive = localBuildResult.Archive
				result.Export = localBuildResult.Export
				result.Publish = &asc.AppStorePublishStageResult{
					BuildVersion: result.BuildVersion,
					BuildNumber:  result.BuildNumber,
					BuildID:      result.BuildID,
					VersionID:    result.VersionID,
					SubmissionID: result.SubmissionID,
					Uploaded:     result.Uploaded,
					Attached:     result.Attached,
					Submitted:    result.Submitted,
				}
			}

			cancel()

			if *submit {
				run.start(publishPlanStepSubmitReview)
				existingSubmissionID, err := submitcli.LookupExistingSubmissionForBuild(
					ctx,
					client,
					resolvedPublishAppID,
					versionResp.Data.ID,
					buildResp.Data.ID,
					false,
					timeoutValue,
				)
				if err != nil {
					holderCtx, holderCancel := d.Timeout(ctx)
					err = submitcli.ExplainReplaceableSubmission(holderCtx, client, err, resolvedPublishAppID, normalizedPlatform, versionResp.Data.ID, buildResp.Data.ID)
					holderCancel()
					return fmt.Errorf("publish appstore: %w", err)
				}
				if existingSubmissionID != "" {
					result.SubmissionID = existingSubmissionID
					result.Attached = true
					result.Submitted = true
					if run != nil {
						run.journal.SubmissionID = existingSubmissionID
						run.finish(publishPlanStepAttachBuild, true, "")
						run.finish(publishPlanStepSubmitReview, true, "")
						result.Journal, result.Steps = run.recordedPath(), run.steps
					}
					attachLocalPublishResult()
					result.Next = publishAppStoreNextCommand(d, resolvedPublishAppID, normalizedPlatform)
					return d.PrintOutput(result, *output.Output, *output.Pretty)
				}
			}

			if !*submit {
				run.start(publishPlanStepAttachBuild)
				attachResult, err := submitcli.EnsureBuildAttachedWith(ctx, d, client, versionResp.Data.ID, buildResp.Data.ID, false)
				if err != nil {
					return fmt.Errorf("publish appstore: %w", err)
				}
				result.Attached = attachResult.Attached || attachResult.AlreadyAttached
				if run != nil {
					run.finish(publishPlanStepAttachBuild, attachResult.AlreadyAttached, fmt.Sprintf("version %s no longer carried build %s", versionResp.Data.ID, buildResp.Data.ID))
				}
			}

			if *submit {
				if err := submitcli.SubmissionLocalizationPreflightWithTimeout(
					ctx,
					d,
					client,
					resolvedPublishAppID,
					versionResp.Data.ID,
					normalizedPlatform,
					timeoutValue,
					"asc publish appstore --submit",
				); err != nil {
					return fmt.Errorf("publish appstore: %w", err)
				}
				if err := submitcli.SubmissionAgeRatingPreflightWith(ctx, d, client, resolvedPublishAppID, versionResp.Data.ID, timeoutValue, "asc publish appstore --submit"); err != nil {
					return fmt.Errorf("publish appstore: %w", err)
				}
				submitcli.SubmissionSubscriptionPreflightWithTimeout(
					ctx,
					d,
					client,
					resolvedPublishAppID,
					timeoutValue,
					"asc publish appstore --submit",
				)

				submitResult, err := submitcli.SubmitResolvedVersionWith(ctx, d, client, submitcli.SubmitResolvedVersionOptions{
					AppID:                    resolvedPublishAppID,
					VersionID:                versionResp.Data.ID,
					VersionString:            versionValue,
					VersionState:             shared.ResolveAppStoreVersionState(versionResp.Data.Attributes),
					BuildID:                  buildResp.Data.ID,
					Platform:                 normalizedPlatform,
					RequestTimeout:           timeoutValue,
					EnsureBuildAttached:      true,
					LookupExistingSubmission: false,
					DryRun:                   false,
					Emit: func(message string) {
						fmt.Fprintln(d.IO.ErrOut, message)
					},
				})
				if run != nil && err == nil {
					run.journal.SubmissionID = submitResult.SubmissionID
				}
				if attachment := submitResult.BuildAttachment; attachment != nil {
					attached = attachment.Attached || attachment.AlreadyAttached
					result.Attached = attached
					if run != nil && attached {
						run.finish(publishPlanStepAttachBuild, attachment.AlreadyAttached, fmt.Sprintf("version %s no longer carried build %s", versionResp.Data.ID, buildResp.Data.ID))
						run.start(publishPlanStepSubmitReview)
					}
				}
				if err != nil {
					return fmt.Errorf("publish appstore: %w", err)
				}
				result.ReviewItems = submitResult.ReviewItems
				result.SubmissionID = submitResult.SubmissionID
				result.Submitted = submitResult.SubmissionID != ""
				if run != nil {
					run.finish(publishPlanStepSubmitReview, submitResult.AlreadySubmitted, fmt.Sprintf("journaled submission %s no longer held the version", run.prior.SubmissionID))
				}
				result.Next = publishAppStoreNextCommand(d, resolvedPublishAppID, normalizedPlatform)
			}
			if run != nil {
				result.Journal, result.Steps = run.recordedPath(), run.steps
			}
			attachLocalPublishResult()

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func plannedAppStorePublishResult(mode asc.PublishMode, version, buildNumber string, wait, answerEncryption, submit, applyMetadata, localBuildMode bool, localBuildConfig publishLocalBuildConfig, release shared.VersionReleaseSettings) *asc.AppStorePublishResult {
	result := &asc.AppStorePublishResult{
		Mode:         mode,
		DryRun:       true,
		BuildVersion: version,
		BuildNumber:  buildNumber,
		Uploaded:     false,
		Attached:     false,
		Submitted:    false,
		Plan:         plannedAppStorePublishSteps(localBuildMode, mode == asc.PublishModePKGUpload || localBuildConfig.PKGPath != "", wait, answerEncryption, submit, applyMetadata, release),
	}

	if !localBuildMode {
		return result
	}

	result.Archive = &asc.PublishArchiveStageResult{
		ArchivePath:   localBuildConfig.ArchivePath,
		Version:       version,
		BuildNumber:   buildNumber,
		Scheme:        localBuildConfig.Scheme,
		Configuration: localBuildConfig.Configuration,
	}
	result.Export = &asc.PublishExportStageResult{
		ArchivePath:       localBuildConfig.ArchivePath,
		IPAPath:           localBuildConfig.IPAPath,
		PKGPath:           localBuildConfig.PKGPath,
		Version:           version,
		BuildNumber:       buildNumber,
		ExportOptionsPath: localBuildConfig.ExportOptionsPath,
		DirectUpload:      false,
	}

	return result
}

func plannedAppStorePublishSteps(localBuildMode, pkgArtifact, wait, answerEncryption, submit, applyMetadata bool, release shared.VersionReleaseSettings) []asc.PublishPlanStep {
	steps := make([]asc.PublishPlanStep, 0, 9)
	if localBuildMode {
		artifactName := "IPA"
		if pkgArtifact {
			artifactName = "PKG"
		}
		steps = append(
			steps,
			newPublishPlanStep(publishPlanStepArchiveLocalBuild, "Archive the selected Xcode workspace or project to a local .xcarchive."),
			newPublishPlanStep(publishPlanStepExportLocalBuild, "Export the archive to a local App Store "+artifactName+" artifact."),
		)
	}

	artifactName := "IPA"
	if pkgArtifact {
		artifactName = "PKG"
	}
	steps = append(steps, newPublishPlanStep(publishPlanStepUploadBuild, "Upload the "+artifactName+" to App Store Connect and wait for the build record to appear."))
	if wait {
		steps = append(steps, newPublishPlanStep(publishPlanStepWaitForBuildProcessing, "Wait for App Store Connect build processing to reach a terminal state."))
	}
	if answerEncryption {
		steps = append(steps, newPublishPlanStep(publishPlanStepAnswerExportCompliance, "Answer export compliance for the build if it has no answer yet."))
	}
	steps = append(steps, newPublishPlanStep(publishPlanStepEnsureVersion, "Find the requested App Store version or create it if missing."))
	if release.Requested() {
		steps = append(steps, newPublishPlanStep(publishPlanStepApplyReleaseSettings, "Make sure the App Store version has "+release.String()+", changing only what differs."))
	}
	if applyMetadata {
		steps = append(steps, newPublishPlanStep(publishPlanStepApplyMetadata, "Apply version localization metadata from --metadata-dir."))
	}
	steps = append(steps, newPublishPlanStep(publishPlanStepAttachBuild, "Attach the resolved build to the App Store version."))
	if submit {
		steps = append(steps, newPublishPlanStep(publishPlanStepSubmitReview, "Run submission preflight and submit the version for App Store review."))
	}

	return steps
}

func canPlanAppStorePublishWithoutASC(appID string, localBuildMode bool, buildNumber string) bool {
	if !shared.IsNumericAppID(strings.TrimSpace(appID)) {
		return false
	}
	if !localBuildMode {
		return true
	}
	return strings.TrimSpace(buildNumber) != ""
}

func isPublishBuildProcessed(buildResp *asc.BuildResponse) bool {
	if buildResp == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(buildResp.Data.Attributes.ProcessingState), asc.BuildProcessingStateValid)
}

// waitForPublishedBuild waits until buildResp is processed. A build that App
// Store Connect already failed to process is refused without reading it again.
func waitForPublishedBuild(ctx context.Context, d *shared.Deps, client *asc.Client, buildResp *asc.BuildResponse, pollInterval time.Duration) (*asc.BuildResponse, error) {
	if err := shared.BuildProcessingFailureWithDetails(ctx, client, buildResp); err != nil {
		return buildResp, err
	}
	return waitForPublishBuildProcessingFn(d, ctx, client, "", buildResp.Data.ID, pollInterval)
}

func newPublishPlanStep(name, message string) asc.PublishPlanStep {
	return asc.PublishPlanStep{
		Name:    name,
		Status:  publishPlanStatusPlanned,
		Message: message,
	}
}

type publishUploadResult struct {
	Build       *asc.BuildResponse
	Version     string
	BuildNumber string
}

func uploadBuildAndWaitForID(ctx context.Context, d *shared.Deps, client *asc.Client, appID, ipaPath string, fileInfo os.FileInfo, version, buildNumber string, platform asc.Platform, pollInterval time.Duration, uploadTimeout time.Duration, overrideUploadTimeout bool) (*publishUploadResult, error) {
	return uploadBuildArtifactAndWaitForID(ctx, d, client, appID, ipaPath, fileInfo, version, buildNumber, platform, asc.UTIIPA, pollInterval, uploadTimeout, overrideUploadTimeout)
}

func uploadPKGBuildAndWaitForID(ctx context.Context, d *shared.Deps, client *asc.Client, appID, pkgPath string, fileInfo os.FileInfo, version, buildNumber string, platform asc.Platform, pollInterval time.Duration, uploadTimeout time.Duration, overrideUploadTimeout bool) (*publishUploadResult, error) {
	return uploadBuildArtifactAndWaitForID(ctx, d, client, appID, pkgPath, fileInfo, version, buildNumber, platform, asc.UTIPKG, pollInterval, uploadTimeout, overrideUploadTimeout)
}

func uploadBuildArtifactAndWaitForID(ctx context.Context, d *shared.Deps, client *asc.Client, appID, artifactPath string, fileInfo os.FileInfo, version, buildNumber string, platform asc.Platform, fileUTI asc.UTI, pollInterval time.Duration, uploadTimeout time.Duration, overrideUploadTimeout bool) (*publishUploadResult, error) {
	var (
		artifactFile *os.File
		openedInfo   os.FileInfo
		err          error
	)
	if fileUTI == asc.UTIPKG {
		artifactFile, openedInfo, err = shared.OpenValidatedPKGPath(artifactPath)
	} else {
		artifactFile, openedInfo, err = shared.OpenValidatedIPAPath(artifactPath)
	}
	if err != nil {
		return nil, err
	}
	defer artifactFile.Close()
	if fileInfo != nil && !os.SameFile(fileInfo, openedInfo) {
		return nil, fmt.Errorf("build artifact changed before upload")
	}
	if fileUTI == asc.UTIIPA {
		info, inspectErr := shared.ExtractBundleInfoFromIPAFile(artifactFile)
		if inspectErr != nil {
			return nil, fmt.Errorf("inspect IPA metadata before upload: %w", inspectErr)
		}
		if info.Platform != "" && info.Platform != platform {
			return nil, fmt.Errorf("IPA platform %s does not match upload platform %s", info.Platform, platform)
		}
		if info.BundleID == "" {
			return nil, shared.WithDiagnostic(shared.NewValidationError(errors.New("IPA top-level app Info.plist is missing CFBundleIdentifier")), shared.DiagnosticInvalidInput, "--ipa")
		}
		lookupCtx, cancel := d.Timeout(ctx)
		err := shared.ValidateIPAAppBundleID(lookupCtx, client, appID, info.BundleID)
		cancel()
		if err != nil {
			return nil, err
		}
	}

	uploadResp, fileResp, err := shared.PrepareBuildUpload(ctx, client, appID, openedInfo, version, buildNumber, platform, fileUTI)
	if err != nil {
		if errors.Is(err, asc.ErrConflict) {
			if landed, lookupErr := shared.FindLandedBuildUpload(ctx, client, appID, version, buildNumber, platform); lookupErr == nil && landed != nil {
				return nil, &landedUploadError{landed: landed, version: version, buildNumber: buildNumber, platform: platform, err: err}
			}
		}
		return nil, err
	}

	if len(fileResp.Data.Attributes.UploadOperations) == 0 {
		return nil, fmt.Errorf("no upload operations returned")
	}

	fmt.Fprintf(d.IO.ErrOut, "Uploading %s (%d bytes) to App Store Connect...\n", fileInfo.Name(), fileInfo.Size())
	var uploadCtx context.Context
	var uploadCancel context.CancelFunc
	if overrideUploadTimeout {
		uploadCtx, uploadCancel = shared.ContextWithTimeoutDuration(ctx, uploadTimeout)
	} else {
		uploadCtx, uploadCancel = d.MediaUploadTimeout(shared.ContextWithoutTimeout(ctx), fileInfo.Size())
	}
	err = asc.ExecuteUploadOperationsFromFile(uploadCtx, artifactFile, fileResp.Data.Attributes.UploadOperations)
	uploadCancel()
	if err != nil {
		return nil, err
	}

	commitCtx, commitCancel := contextWithPublishUploadTimeout(ctx, d, uploadTimeout, overrideUploadTimeout)
	_, err = shared.CommitBuildUploadFile(commitCtx, client, uploadResp.Data.ID, fileResp.Data.ID, nil)
	commitCancel()
	if err != nil {
		return nil, err
	}

	fmt.Fprintln(d.IO.ErrOut, "Upload committed in App Store Connect.")
	fmt.Fprintf(d.IO.ErrOut, "Waiting for build %s (%s) to appear in App Store Connect...\n", buildNumber, version)
	waitCtx := ctx
	if !overrideUploadTimeout {
		discoveryTimeout := uploadTimeout
		if discoveryTimeout <= 0 {
			discoveryTimeout = resolvePublishTimeout(d, 0)
		}
		var waitCancel context.CancelFunc
		waitCtx, waitCancel = shared.ContextWithTimeoutDuration(shared.ContextWithoutTimeout(ctx), discoveryTimeout)
		defer waitCancel()
	}
	buildResp, err := d.WaitForBuildByNumberOrUploadFailure(waitCtx, client, appID, uploadResp.Data.ID, version, buildNumber, string(platform), pollInterval)
	if err != nil {
		return nil, &committedUploadError{uploadID: uploadResp.Data.ID, version: version, buildNumber: buildNumber, err: err}
	}

	return &publishUploadResult{
		Build:       buildResp,
		Version:     version,
		BuildNumber: buildNumber,
	}, nil
}

// committedUploadError is a failure to find the build of an upload App Store
// Connect already accepted. Uploading the same build number again is refused.
type committedUploadError struct {
	uploadID    string
	version     string
	buildNumber string
	err         error
}

func (e *committedUploadError) Error() string { return e.err.Error() }

func (e *committedUploadError) Unwrap() error { return e.err }

// unverifiedJournalError reports a failed read of a journaled resource. App
// Store Connect can answer build upload reads with a 404 about the app, so
// only a 404 that names the resource itself means that it is gone.
func unverifiedJournalError(resource string, err error) error {
	unverified := fmt.Errorf("could not verify journaled %s: %w; run the same command again to resume without uploading again", resource, err)
	if !asc.IsNotFound(err) {
		return unverified
	}
	const hint = "App Store Connect did not confirm the uploaded build. Run the same command again to resume without uploading again."
	return shared.WithDiagnostic(shared.WithRecoveryHints(unverified, hint, hint), shared.DiagnosticRequestFailed, "")
}

// resumeCommittedUpload waits for the build of an upload an earlier run
// committed. It returns no build, and the reason to upload again, when App
// Store Connect failed that upload or no longer has it.
func resumeCommittedUpload(ctx context.Context, d *shared.Deps, client *asc.Client, appID, uploadID, version, buildNumber, platform string, pollInterval time.Duration) (*asc.BuildResponse, string, error) {
	upload, err := client.GetBuildUpload(ctx, uploadID)
	if asc.IsMissingResourceOfType(err, "buildUploads") {
		return nil, fmt.Sprintf("journaled build upload %s is no longer in App Store Connect", uploadID), nil
	}
	if err != nil {
		return nil, "", unverifiedJournalError("build upload "+uploadID, err)
	}
	attributes := upload.Data.Attributes
	if !journaledValuesMatch(attributes.CFBundleShortVersionString, string(attributes.Platform), version, platform) || !unknownOrEqual(attributes.CFBundleVersion, buildNumber) {
		return nil, fmt.Sprintf("journaled build upload %s is for version %s build %s on %s", uploadID, attributes.CFBundleShortVersionString, attributes.CFBundleVersion, attributes.Platform), nil
	}
	if shared.BuildUploadFailureError(upload) != nil {
		return nil, fmt.Sprintf("App Store Connect failed journaled build upload %s", uploadID), nil
	}
	fmt.Fprintf(d.IO.ErrOut, "Waiting for build %s (%s) to appear in App Store Connect...\n", buildNumber, version)
	build, err := d.WaitForBuildByNumberOrUploadFailure(ctx, client, appID, uploadID, version, buildNumber, platform, pollInterval)
	if err != nil {
		return nil, "", err
	}
	// The upload does not name its app, but its build does. A build that is not
	// readable by ID yet is new, so it stays the build of this upload.
	scoped, err := client.GetBuild(ctx, build.Data.ID, journaledBuildInclude)
	if err != nil && !asc.IsMissingResourceOfType(err, "builds") {
		return nil, "", unverifiedJournalError("build "+build.Data.ID, err)
	}
	if err == nil && !journaledBuildMatches(scoped, appID, version, buildNumber, platform) {
		return nil, fmt.Sprintf("build %s of journaled build upload %s is not build %s of version %s for %s in app %s", build.Data.ID, uploadID, buildNumber, version, platform, appID), nil
	}
	if err == nil && asc.BuildProcessingFailure(scoped) != nil {
		return scoped, "", nil
	}
	return build, "", nil
}

func findPublishBuildByNumber(ctx context.Context, d *shared.Deps, client *asc.Client, appID, version, buildNumber, platform string) (*asc.BuildResponse, error) {
	buildNumber = strings.TrimSpace(buildNumber)
	if buildNumber == "" {
		return nil, fmt.Errorf("build number is %w", inputerror.ErrRequired)
	}
	version = strings.TrimSpace(version)
	platform = strings.TrimSpace(platform)

	opts := []asc.BuildsOption{
		asc.WithBuildsBuildNumber(buildNumber),
		asc.WithBuildsSort("-uploadedDate"),
		asc.Limit[asc.BuildsOption](200),
		asc.WithBuildsProcessingStates([]string{
			asc.BuildProcessingStateProcessing,
			asc.BuildProcessingStateFailed,
			asc.BuildProcessingStateInvalid,
			asc.BuildProcessingStateValid,
		}),
	}
	if version != "" {
		preReleaseVersionIDs, err := d.FindPreReleaseVersionIDs(ctx, client, appID, version, platform)
		if err != nil {
			return nil, err
		}
		if len(preReleaseVersionIDs) == 0 {
			return nil, shared.NewErrorWithCause(
				fmt.Errorf("no build found for app %q with build number %q for version %q and platform %s", appID, buildNumber, version, platform),
				asc.ErrNotFound,
			)
		}
		opts = append(opts, asc.WithBuildsPreReleaseVersions(preReleaseVersionIDs))
	} else if platform != "" {
		opts = append(opts, asc.WithBuildsPreReleaseVersionPlatforms([]string{platform}))
	}

	buildsResp, err := client.GetBuilds(ctx, appID, opts...)
	if err != nil {
		return nil, err
	}
	if buildsResp == nil || len(buildsResp.Data) == 0 {
		if version != "" {
			return nil, shared.NewErrorWithCause(
				fmt.Errorf("no build found for app %q with build number %q for version %q and platform %s", appID, buildNumber, version, platform),
				asc.ErrNotFound,
			)
		}
		return nil, shared.NewErrorWithCause(
			fmt.Errorf("no build found for app %q with build number %q", appID, buildNumber),
			asc.ErrNotFound,
		)
	}

	hasMore := strings.TrimSpace(buildsResp.Links.Next) != ""
	if len(buildsResp.Data) > 1 || hasMore {
		description := fmt.Sprintf("build number %q", buildNumber)
		if version != "" && platform != "" {
			description += fmt.Sprintf(" for version %q and platform %s", version, platform)
		} else if version != "" {
			description += fmt.Sprintf(" for version %q", version)
		} else if platform != "" {
			description += fmt.Sprintf(" for platform %s", platform)
		}
		description += fmt.Sprintf(" for app %s", appID)

		hint := ""
		if version == "" {
			hint = "Or narrow the match with --version."
		}
		if hasMore {
			hint = strings.TrimSpace("The listed builds are a sample; additional matches may exist. " + hint)
		}
		return nil, &shared.AmbiguousSelectionError{
			Kind:                "build",
			Description:         description,
			Flag:                "--build-id",
			Candidates:          shared.BuildCandidates(buildsResp.Data),
			CandidatesAreSample: hasMore,
			Hint:                hint,
		}
	}

	build := &asc.BuildResponse{Data: buildsResp.Data[0], Links: buildsResp.Links}
	if err := validatePublishBuildIdentity(build, build.Data.ID); err != nil {
		return nil, err
	}
	if build.Data.Attributes.Version != buildNumber {
		return nil, fmt.Errorf("build lookup did not return the requested build number")
	}
	return build, nil
}

func validatePublishPKGMetadata(d *shared.Deps, version, buildNumber string) error {
	missingFlags := make([]string, 0, 2)
	if strings.TrimSpace(version) == "" {
		missingFlags = append(missingFlags, "--version")
	}
	if strings.TrimSpace(buildNumber) == "" {
		missingFlags = append(missingFlags, "--build-number")
	}
	if len(missingFlags) > 0 {
		return d.MissingUsageErrorf("%s required for PKG uploads", strings.Join(missingFlags, " and "))
	}
	return nil
}

func resolvePublishIPA(d *shared.Deps, ipaPath, version, buildNumber, platform string, platformWasSet bool) (os.FileInfo, shared.IPABundleInfo, error) {
	fileInfo, err := validatePublishIPAPathFn(d.OSPath(ipaPath))
	if err != nil {
		return nil, shared.IPABundleInfo{}, err
	}
	info, err := shared.ResolveBundleInfoForIPA(d.OSPath(ipaPath), version, buildNumber)
	if err != nil {
		return nil, shared.IPABundleInfo{}, err
	}
	if info.BundleID == "" {
		return nil, shared.IPABundleInfo{}, shared.WithDiagnostic(shared.NewValidationError(errors.New("IPA top-level app Info.plist is missing CFBundleIdentifier")), shared.DiagnosticInvalidInput, "--ipa")
	}
	if info.Platform == "" {
		info.Platform = asc.Platform(platform)
	} else if platformWasSet && platform != string(info.Platform) {
		return nil, shared.IPABundleInfo{}, d.InvalidUsageErrorf("--platform %s does not match IPA platform %s", platform, info.Platform)
	}
	_, err = validatePublishPrebuiltArtifactPlatform(d, ipaPath, "", string(info.Platform), platformWasSet)
	return fileInfo, info, err
}

func validatePublishPrebuiltArtifactPlatform(d *shared.Deps, ipaPath, pkgPath, platform string, platformWasSet bool) (string, error) {
	if strings.TrimSpace(ipaPath) != "" && platform == string(asc.PlatformMacOS) {
		if !platformWasSet {
			return "", d.UsageError("--ipa contains a macOS app; use --pkg with --version and --build-number")
		}
		return "", d.InvalidUsageError("--ipa is not supported with --platform MAC_OS; use --pkg with --version and --build-number")
	}
	if strings.TrimSpace(pkgPath) == "" {
		return platform, nil
	}
	if platformWasSet && platform != string(asc.PlatformMacOS) {
		return "", d.InvalidUsageErrorf("--platform %s does not match PKG platform MAC_OS", platform)
	}
	return string(asc.PlatformMacOS), nil
}

func resolvePublishTimeout(d *shared.Deps, timeout time.Duration) time.Duration {
	if timeout > 0 {
		return timeout
	}
	return d.ResolveTimeout(shared.RequestTimeoutSetting, publishDefaultTimeout)
}

func contextWithPublishUploadTimeout(ctx context.Context, d *shared.Deps, timeout time.Duration, override bool) (context.Context, context.CancelFunc) {
	if override {
		return shared.ContextWithTimeoutDuration(ctx, timeout)
	}
	return d.UploadTimeout(shared.ContextWithoutTimeout(ctx))
}

func wrapPublishTestFlightAddGroupsError(err error) error {
	var partialErr *asc.BuildBetaGroupsPartialError
	if errors.As(err, &partialErr) {
		return fmt.Errorf("publish testflight: %w", err)
	}
	return fmt.Errorf("publish testflight: failed to add groups: %w", err)
}

func attachTestFlightLocalPublishResult(result *asc.TestFlightPublishResult, localBuildResult *publishLocalBuildExecutionResult) {
	if result == nil || localBuildResult == nil {
		return
	}
	result.Archive = localBuildResult.Archive
	result.Export = localBuildResult.Export
	result.Publish = &asc.TestFlightPublishStageResult{
		BuildID:                result.BuildID,
		BuildVersion:           result.BuildVersion,
		BuildNumber:            result.BuildNumber,
		GroupIDs:               append([]string(nil), result.GroupIDs...),
		Uploaded:               result.Uploaded,
		UploadOnly:             result.UploadOnly,
		ProcessingState:        result.ProcessingState,
		Notified:               result.Notified,
		NotificationAction:     result.NotificationAction,
		BetaReviewSubmitted:    result.BetaReviewSubmitted,
		BetaReviewSubmissionID: result.BetaReviewSubmissionID,
	}
}
