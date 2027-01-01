package builds

import (
	"context"
	"encoding/json"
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
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
)

const (
	buildWaitDefaultTimeout = 30 * time.Minute
)

const buildsUploadDryRunReservesWarning = "Warning: builds upload --dry-run reserves an upload in App Store Connect (POST /v1/buildUploads and /v1/buildUploadFiles) without sending the file. Use --reserve-only to reserve an upload without this warning."

const (
	buildUploadLookup     = "asc builds uploads list --app APP_ID --cf-bundle-version BUILD_NUMBER --cf-bundle-short-version VERSION --platform PLATFORM"
	buildUploadStatusHint = "The status check failed after the commit request. Inspect the upload with " + buildUploadLookup + " before uploading again."
)

func buildUploadError(phase asc.UploadPhase, err error, hint shared.JSONHint) error {
	if errors.Is(err, context.DeadlineExceeded) || errfmt.IsNetworkFailure(err) {
		err = shared.WithJSONRecoveryHint(err, hint)
	}
	return asc.WithUploadPhase(phase, fmt.Errorf("builds upload: %w", err))
}

// newBuildsUploadCommand returns a command to upload a build
func newBuildsUploadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("upload", flag.ExitOnError)

	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID; IPA uploads also accept an exact bundle ID or exact name (required, or ASC_APP_ID env)")
	ipaPath := fs.String("ipa", "", "Path to .ipa file (for iOS, tvOS, visionOS apps)")
	pkgPath := fs.String("pkg", "", "Path to .pkg file (for macOS apps)")
	version := fs.String("version", "", "CFBundleShortVersionString (e.g., 1.0.0, auto-extracted from IPA if not provided)")
	buildNumber := fs.String("build-number", "", "CFBundleVersion (e.g., 123, auto-extracted from IPA if not provided)")
	platform := fs.String("platform", "", "Platform: IOS, MAC_OS, TV_OS, VISION_OS (auto-detected for --ipa and --pkg)")
	dryRun := fs.Bool("dry-run", false, "Same as --reserve-only, with a warning that it reserves an upload in App Store Connect")
	reserveOnly := fs.Bool("reserve-only", false, "Reserve the upload in App Store Connect and print its upload operations without sending the file (creates a build upload)")
	concurrency := fs.Int("concurrency", asc.DefaultUploadConcurrency, "Upload concurrency")
	verifyChecksum := fs.Bool("checksum", false, "Verify upload checksums if provided by API")
	testNotes := fs.String("test-notes", "", "What to Test notes (waits for build discovery)")
	locale := fs.String("locale", "", "Locale for --test-notes (e.g., en-US)")
	fromDir := fs.String("from-dir", "", "Directory with What to Test notes, one UTF-8 text file per App Store language (en-US.txt; waits for build discovery)")
	wait := fs.Bool("wait", false, "Wait for build processing to complete")
	pollInterval := fs.Duration("poll-interval", shared.PublishDefaultPollInterval, "Polling interval for --wait, --test-notes, and --from-dir")
	timeout := fs.Duration("timeout", 0, "Maximum time for --wait, --test-notes, and --from-dir after the upload is committed (default 30m, or ASC_TIMEOUT when it is longer)")
	verifyTimeout := fs.Duration("verify-timeout", 0, "How long to watch for immediate post-commit upload failures (0 to disable)")
	ifExists := shared.BindIfExistsFlag(fs, shared.IfExistsSkip)
	output := d.BindOutputFlags(fs)
	includeSensitive := shared.BindIncludeSensitiveFlag(fs)

	return &ffcli.Command{
		Name:       "upload",
		ShortUsage: "asc builds upload [flags]",
		ShortHelp:  "Upload a build to App Store Connect.",
		LongHelp: `Upload a build to App Store Connect.

By default, this command uploads the IPA/PKG to the presigned URLs and commits
the file immediately. Use --verify-timeout to briefly watch for immediate
post-commit processing failures, or --wait for full build discovery and
processing.
When --wait, --test-notes, or --verify-timeout sees the build App Store Connect
created from the upload, the receipt includes its buildId. If verification
ends before the build is visible, a notice on stderr explains how to look it up.
When --test-notes is set, the command waits only until the build appears, then
creates or updates the requested localization. Add --wait when the invocation
must also wait for processing to complete. --from-dir does the same for several
languages: one UTF-8 text file per App Store language, named after it (en-US.txt,
de-DE.txt). Every .txt file is checked before the upload starts; other files are
ignored. These waits last up to 30m, or ASC_TIMEOUT when it is longer; set
another limit with --timeout. It starts when the upload is committed, and
ASC_UPLOAD_TIMEOUT bounds the file transfer.
Use --if-exists skip to make reruns safe: when App Store Connect already accepted
an upload with the same version, build number, and platform, the command sends
nothing and prints that upload's receipt with alreadyUploaded set; --wait,
--test-notes, --from-dir, and --verify-timeout do not run for it. Without --if-exists skip,
a duplicate rejection names the upload that already landed.
Use --reserve-only to create the build upload in App Store Connect and print its
upload operations without sending the file. --dry-run does the same and prints
a warning on stderr, because it creates the build upload in App Store Connect.
Presigned URLs and request-header values are redacted from output by default.
Pass --include-sensitive only when another tool must consume those capabilities.

Check an IPA for known rejections before you upload it with
asc validate ipa --ipa "path/to/app.ipa" --app "APP_ID". Uploading never runs
that check for you.

Use --ipa for iOS, tvOS, and visionOS apps. Its platform is detected from the
top-level app Info.plist when available, with IOS retained as the compatibility
default for older archives without platform metadata. Use --pkg for macOS apps;
its platform is automatically set to MAC_OS.

Examples:
  asc builds upload --app "123456789" --ipa "path/to/app.ipa"
  asc builds upload --app "123456789" --ipa "app.ipa" --version "1.0.0" --build-number "123"
  asc builds upload --app "123456789" --ipa "app.ipa" --wait --timeout 1h
  asc builds upload --app "123456789" --ipa "app.ipa" --if-exists skip
  asc builds upload --app "123456789" --ipa "app.ipa" --reserve-only
  asc builds upload --app "123456789" --ipa "app.ipa" --reserve-only --include-sensitive
  asc builds upload --app "123456789" --ipa "app.ipa" --test-notes "Test flow" --locale "en-US"
  asc builds upload --app "123456789" --ipa "app.ipa" --from-dir "./test-notes"
  asc builds upload --app "123456789" --pkg "path/to/app.pkg" --version "1.0.0" --build-number "123"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			// Validate required flags
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)\n\n")
				return shared.MissingRequiredUsageError("--app")
			}

			// Validate that exactly one of --ipa or --pkg is provided
			hasIPA := *ipaPath != ""
			hasPKG := *pkgPath != ""
			if !hasIPA && !hasPKG {
				fmt.Fprintf(d.IO.ErrOut, "Error: --ipa or --pkg is required\n\n")
				return shared.MissingRequiredUsageError("")
			}
			if hasIPA && hasPKG {
				fmt.Fprintf(d.IO.ErrOut, "Error: --ipa and --pkg are mutually exclusive\n\n")
				return flag.ErrHelp
			}
			ifExistsMode, err := d.ParseIfExistsMode(*ifExists, shared.IfExistsSkip)
			if err != nil {
				return err
			}
			if *dryRun && *reserveOnly {
				return d.InvalidUsageError("builds upload: --dry-run and --reserve-only are mutually exclusive")
			}
			reserve := *dryRun || *reserveOnly
			reserveFlag := "--reserve-only"
			if *dryRun {
				reserveFlag = "--dry-run"
			}
			if *verifyTimeout < 0 {
				return d.InvalidUsageError("--verify-timeout must be zero or greater")
			}
			if reserve && *verifyTimeout > 0 {
				return d.InvalidUsageError("--verify-timeout is not supported with " + reserveFlag)
			}

			// Determine file path and UTI based on provided flag
			var filePath string
			var fileUTI asc.UTI
			if hasIPA {
				filePath = *ipaPath
				fileUTI = asc.UTIIPA
			} else {
				filePath = *pkgPath
				fileUTI = asc.UTIPKG
			}

			// Validate file exists
			var (
				artifactFile *os.File
				fileInfo     os.FileInfo
			)
			if hasIPA {
				artifactFile, fileInfo, err = shared.OpenValidatedIPAPath(filePath)
				if err != nil {
					return fmt.Errorf("builds upload: %w", err)
				}
			} else {
				artifactFile, fileInfo, err = shared.OpenValidatedPKGPath(filePath)
				if err != nil {
					return fmt.Errorf("builds upload: %w", err)
				}
			}
			defer artifactFile.Close()

			// Determine platform
			var platformValue asc.Platform
			if hasPKG {
				// For PKG files, platform must be MAC_OS
				if *platform != "" && strings.ToUpper(*platform) != "MAC_OS" {
					return d.UsageError("builds upload: --pkg requires --platform MAC_OS (or omit --platform)")
				}
				platformValue = asc.PlatformMacOS
			} else {
				// For IPA files, retain IOS as the compatibility default until
				// metadata inspection can provide a more specific platform.
				platformStr := strings.ToUpper(*platform)
				if platformStr == "" {
					platformStr = "IOS"
				}
				platformValue = asc.Platform(platformStr)
			}

			// Validate platform
			switch platformValue {
			case asc.PlatformIOS, asc.PlatformMacOS, asc.PlatformTVOS, asc.PlatformVisionOS:
			default:
				return d.InvalidUsageError("builds upload: --platform must be IOS, MAC_OS, TV_OS, or VISION_OS")
			}
			concurrencySet := shared.FlagProvided(fs, "concurrency")
			if reserve {
				if concurrencySet {
					return d.InvalidUsageError("builds upload: --concurrency is not supported with " + reserveFlag)
				}
				if *verifyChecksum {
					return d.InvalidUsageError("builds upload: --checksum is not supported with " + reserveFlag)
				}
				if *wait {
					return d.InvalidUsageError("builds upload: --wait is not supported with " + reserveFlag)
				}
			} else if *concurrency < 1 {
				return d.InvalidUsageError("builds upload: --concurrency must be at least 1")
			}

			testNotesValue := strings.TrimSpace(*testNotes)
			localeValue := strings.TrimSpace(*locale)
			var localizedNotes []shared.LocalizedTestNotes
			if shared.FlagProvided(fs, "from-dir") {
				if shared.FlagProvided(fs, "test-notes", "locale") {
					return d.InvalidUsageError("builds upload: --from-dir cannot be used with --test-notes or --locale")
				}
				if reserve {
					return d.InvalidUsageError("builds upload: --from-dir is not supported with " + reserveFlag)
				}
				if err := d.RejectBlankFlags(fs, "from-dir"); err != nil {
					return err
				}
				localizedNotes, err = d.ReadTestNotesDir(strings.TrimSpace(*fromDir))
				if err != nil {
					return fmt.Errorf("builds upload: %w", err)
				}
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
				if reserve {
					return d.InvalidUsageError("builds upload: --test-notes is not supported with " + reserveFlag)
				}
				if err := shared.ValidateBuildLocalizationLocale(localeValue); err != nil {
					return d.UsageErr(fmt.Errorf("builds upload: %w", err))
				}
				normalizedNotes, normalizeErr := shared.NormalizeTestNotesForCommand(d.IO.ErrOut, "--test-notes", testNotesValue)
				if normalizeErr != nil {
					return fmt.Errorf("builds upload: %w", normalizeErr)
				}
				testNotesValue = normalizedNotes
			}
			hasTestNotes := testNotesValue != "" || len(localizedNotes) > 0
			if (*wait || hasTestNotes) && *pollInterval <= 0 {
				return d.InvalidUsageError("builds upload: --poll-interval must be greater than 0")
			}
			timeoutSet := shared.FlagProvided(fs, "timeout")
			if timeoutSet && *timeout <= 0 {
				return d.InvalidUsageError("builds upload: --timeout must be greater than 0")
			}
			if timeoutSet && !*wait && !hasTestNotes {
				return d.InvalidUsageError("builds upload: --timeout requires --wait, --test-notes, or --from-dir; ASC_UPLOAD_TIMEOUT bounds the file transfer")
			}

			versionValue := strings.TrimSpace(*version)
			buildNumberValue := strings.TrimSpace(*buildNumber)
			var ipaBundleID string
			if hasIPA {
				ipaInfo, extractErr := shared.ExtractBundleInfoFromIPAFile(artifactFile)
				if extractErr != nil {
					return invalidIPAFormat(fmt.Errorf("builds upload: inspect IPA metadata: %w", extractErr))
				}
				ipaBundleID = strings.TrimSpace(ipaInfo.BundleID)
				if ipaBundleID == "" {
					return invalidIPAFormat(errors.New("builds upload: IPA top-level app Info.plist is missing CFBundleIdentifier"))
				}
				if versionValue == "" {
					versionValue = ipaInfo.Version
				}
				if buildNumberValue == "" {
					buildNumberValue = ipaInfo.BuildNumber
				}
				if ipaInfo.Platform != "" {
					if strings.TrimSpace(*platform) != "" && platformValue != ipaInfo.Platform {
						return d.InvalidUsageErrorf("builds upload: --platform %s does not match IPA platform %s", platformValue, ipaInfo.Platform)
					}
					platformValue = ipaInfo.Platform
				}
			} else if versionValue == "" || buildNumberValue == "" {
				// PKG files require explicit version and build number
				missingFlags := make([]string, 0, 2)
				if versionValue == "" {
					missingFlags = append(missingFlags, "--version")
				}
				if buildNumberValue == "" {
					missingFlags = append(missingFlags, "--build-number")
				}
				return d.MissingUsageErrorf("builds upload: %s required for PKG uploads", strings.Join(missingFlags, " and "))
			}
			if versionValue == "" || buildNumberValue == "" {
				missingFields := make([]string, 0, 2)
				missingFlags := make([]string, 0, 2)
				if versionValue == "" {
					missingFields = append(missingFields, "CFBundleShortVersionString")
					missingFlags = append(missingFlags, "--version")
				}
				if buildNumberValue == "" {
					missingFields = append(missingFields, "CFBundleVersion")
					missingFlags = append(missingFlags, "--build-number")
				}
				return invalidIPAFormat(fmt.Errorf("builds upload: missing Info.plist keys %s; provide %s", strings.Join(missingFields, " and "), strings.Join(missingFlags, " and ")))
			}

			if *dryRun {
				fmt.Fprintln(d.IO.ErrOut, buildsUploadDryRunReservesWarning)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("builds upload: %w", err)
			}

			timeoutValue := d.ResolveTimeout(shared.RequestTimeoutSetting, asc.DefaultTimeout)
			if *wait || hasTestNotes {
				timeoutValue = max(d.ResolveTimeout(shared.RequestTimeoutSetting, buildWaitDefaultTimeout), buildWaitDefaultTimeout)
			}
			requestCtx, cancel := shared.ContextWithTimeoutDuration(ctx, timeoutValue)
			defer cancel()

			if hasIPA {
				resolvedAppID, err = shared.ResolveAppIDWithExactLookup(requestCtx, client, resolvedAppID)
				if err != nil {
					return fmt.Errorf("builds upload: %w", err)
				}
				if err := shared.ValidateIPAAppBundleID(requestCtx, client, resolvedAppID, ipaBundleID); err != nil {
					return fmt.Errorf("builds upload: %w", err)
				}
			}

			// resolveLanded looks for an upload of this artifact identity that
			// App Store Connect already accepted. With --if-exists skip it
			// prints that upload's receipt; otherwise it names the upload in
			// cause. handled is false when no landed upload was found.
			resolveLanded := func(cause error) (handled bool, err error) {
				landed, lookupErr := shared.FindLandedBuildUpload(requestCtx, client, resolvedAppID, versionValue, buildNumberValue, platformValue)
				if lookupErr != nil && cause == nil {
					fmt.Fprintf(d.IO.ErrOut, "Warning: could not check for an existing upload, uploading anyway: %v\n", lookupErr)
				}
				if landed == nil {
					return false, nil
				}
				identity := fmt.Sprintf("version %s build %s for %s is already uploaded as build upload %q (state %s", versionValue, buildNumberValue, platformValue, landed.UploadID, landed.State)
				if landed.BuildID != "" {
					identity += fmt.Sprintf(", build %q", landed.BuildID)
				}
				identity += ")"
				if ifExistsMode != shared.IfExistsSkip {
					return false, fmt.Errorf("builds upload: %s; rerun with --if-exists skip to treat it as success: %w", identity, cause)
				}
				fmt.Fprintf(d.IO.ErrOut, "Skipping upload: %s.\n", identity)
				uploaded := true
				return true, d.PrintOutput(&asc.BuildUploadResult{
					UploadID:        landed.UploadID,
					FileName:        fileInfo.Name(),
					FileSize:        fileInfo.Size(),
					Uploaded:        &uploaded,
					BuildID:         landed.BuildID,
					AlreadyUploaded: true,
				}, *output.Output, *output.Pretty)
			}

			if ifExistsMode == shared.IfExistsSkip {
				if handled, err := resolveLanded(nil); handled || err != nil {
					return err
				}
			}

			uploadStarted := d.Now()
			uploadResp, fileResp, err := shared.PrepareBuildUpload(requestCtx, client, resolvedAppID, fileInfo, versionValue, buildNumberValue, platformValue, fileUTI)
			if err != nil {
				if errors.Is(err, asc.ErrConflict) {
					if handled, landedErr := resolveLanded(asc.WithUploadPhase(asc.UploadPhaseReserve, err)); handled || landedErr != nil {
						return landedErr
					}
				}
				return buildUploadError(asc.UploadPhaseReserve, err, "The upload reservation could not be confirmed. Check "+buildUploadLookup+" before reserving again.")
			}

			outputOperations := fileResp.Data.Attributes.UploadOperations
			if *includeSensitive {
				shared.WarnIncludeSensitive(d.IO.ErrOut, true)
			} else {
				outputOperations = asc.RedactUploadOperations(outputOperations)
			}

			// Return upload metadata. Capability-bearing URL and header values
			// require an explicit per-invocation opt-in.
			result := &asc.BuildUploadResult{
				UploadID:   uploadResp.Data.ID,
				FileID:     fileResp.Data.ID,
				FileName:   fileResp.Data.Attributes.FileName,
				FileSize:   fileResp.Data.Attributes.FileSize,
				Operations: outputOperations,
			}

			if !reserve {
				if len(fileResp.Data.Attributes.UploadOperations) == 0 {
					return asc.WithUploadPhase(asc.UploadPhaseReserve, fmt.Errorf("builds upload: no upload operations returned"))
				}

				uploadOpts := []asc.UploadOption{
					asc.WithUploadConcurrency(*concurrency),
				}
				fmt.Fprintf(d.IO.ErrOut, "Uploading %s (%d bytes) to App Store Connect...\n", fileInfo.Name(), fileInfo.Size())
				uploadCtx, uploadCancel := d.MediaUploadTimeout(ctx, fileInfo.Size())
				err = asc.ExecuteUploadOperationsFromFile(uploadCtx, artifactFile, fileResp.Data.Attributes.UploadOperations, uploadOpts...)
				uploadCancel()
				if err != nil {
					return buildUploadError(asc.UploadPhaseTransfer, fmt.Errorf("upload failed: %w", err), "The file transfer stopped before commit. Check the connection and ASC_UPLOAD_TIMEOUT before retrying.")
				}

				var verifiedChecksums *asc.Checksums
				var checksumVerified *bool
				if *verifyChecksum {
					src := fileResp.Data.Attributes.SourceFileChecksums
					if src == nil || (src.File == nil && src.Composite == nil) {
						fmt.Fprintln(d.IO.ErrOut, "Warning: --checksum requested but API provided no checksums to verify; skipping")
					} else {
						checksums, err := asc.VerifySourceFileChecksumsFromFile(artifactFile, src)
						if err != nil {
							return asc.WithUploadPhase(asc.UploadPhaseTransfer, fmt.Errorf("builds upload: checksum verification failed: %w", err))
						}
						verifiedChecksums = checksums
						verified := true
						checksumVerified = &verified
					}
				}

				commitCtx, commitCancel := d.UploadTimeout(ctx)
				commitResp, err := shared.CommitBuildUploadFile(commitCtx, client, uploadResp.Data.ID, fileResp.Data.ID, verifiedChecksums)
				commitCancel()
				if err != nil {
					return buildUploadError(asc.UploadPhaseCommit, err, "The file transfer finished but the upload commit could not be confirmed. Check "+buildUploadLookup+" before uploading again.")
				}

				if commitResp != nil && commitResp.Data.Attributes.Uploaded != nil {
					result.Uploaded = commitResp.Data.Attributes.Uploaded
				} else {
					uploaded := true
					result.Uploaded = &uploaded
				}
				fmt.Fprintln(d.IO.ErrOut, "Upload committed in App Store Connect.")
				result.ChecksumVerified = checksumVerified
				result.SourceFileChecksums = verifiedChecksums
				result.Operations = nil

				buildLookup := fmt.Sprintf("asc builds info --app %q --build-number %q --version %q --platform %s --wait", resolvedAppID, buildNumberValue, versionValue, platformValue)
				if *wait || hasTestNotes {
					waitTimeout := timeoutValue
					if timeoutSet {
						waitTimeout = *timeout
					}
					waitCtx, waitCancel := shared.ContextWithTimeoutDuration(ctx, waitTimeout)
					defer waitCancel()
					if createdDate := uploadResp.Data.Attributes.CreatedDate; createdDate != nil {
						if created, err := time.Parse(time.RFC3339Nano, *createdDate); err == nil {
							uploadStarted = created
						}
					}
					resumeSelector := []string{"--app", resolvedAppID, "--version", versionValue, "--build-number", buildNumberValue, "--platform", string(platformValue), "--since", uploadStarted.UTC().Format(time.RFC3339)}
					markWaitDeadline := func(err error) error {
						if timeoutSet && errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
							return shared.MarkTimeoutFlagDeadline(err)
						}
						return err
					}
					waitError := func(err error) error {
						_, tokenEnded := errors.AsType[*shared.WaitTokenEndError](err)
						if errors.Is(err, context.DeadlineExceeded) && (tokenEnded || errors.Is(waitCtx.Err(), context.DeadlineExceeded)) && ctx.Err() == nil {
							notReady := fmt.Sprintf("upload %s is committed, but build %s (%s) was not ready", uploadResp.Data.ID, buildNumberValue, versionValue)
							if !tokenEnded {
								notReady += fmt.Sprintf(" within %s", waitTimeout)
							}
							if resume, ok := buildsWaitCommand(append(resumeSelector, "--fail-on-invalid", "--timeout", "30m")); ok {
								notReady += "; keep waiting with: " + resume
							}
							stateRead := result.BuildID != "" || shared.BuildStateWasRead(err)
							err = markWaitDeadline(fmt.Errorf("%s: %w", notReady, err))
							if stateRead {
								err = shared.WithDiagnostic(err, shared.DiagnosticStateNotReady, "")
							}
						}
						return buildUploadError(asc.UploadPhaseProcessing, err, buildUploadStatusHint)
					}
					fmt.Fprintf(d.IO.ErrOut, "Waiting for build %s (%s) to appear in App Store Connect...\n", buildNumberValue, versionValue)
					buildResp, err := d.WaitForBuildByNumberOrUploadFailure(waitCtx, client, resolvedAppID, uploadResp.Data.ID, versionValue, buildNumberValue, string(platformValue), *pollInterval)
					if err != nil {
						return waitError(err)
					}
					if buildResp == nil {
						return asc.WithUploadPhase(asc.UploadPhaseProcessing, fmt.Errorf("builds upload: failed to resolve build for version %q build %q", versionValue, buildNumberValue))
					}
					result.BuildID = buildResp.Data.ID
					resumeSelector = []string{"--build-id", buildResp.Data.ID}

					if len(localizedNotes) > 0 {
						fmt.Fprintf(d.IO.ErrOut, "Build %s discovered; setting What to Test notes in %d languages...\n", buildResp.Data.ID, len(localizedNotes))
						upsertOpts := shared.UpsertBetaBuildLocalizationOptions{AppID: resolvedAppID, Diagnostics: d.IO.ErrOut}
						if _, err := shared.UpsertTestNotes(waitCtx, client, buildResp.Data.ID, localizedNotes, upsertOpts); err != nil {
							return shared.WithTestNotesDirRetry(fmt.Errorf("builds upload: %w", markWaitDeadline(err)), buildResp.Data.ID, strings.TrimSpace(*fromDir))
						}
					} else if testNotesValue != "" {
						fmt.Fprintf(d.IO.ErrOut, "Build %s discovered; setting What to Test notes...\n", buildResp.Data.ID)
						upsertOpts := shared.UpsertBetaBuildLocalizationOptions{AppID: resolvedAppID, Diagnostics: d.IO.ErrOut}
						if _, err := shared.UpsertBetaBuildLocalization(waitCtx, client, buildResp.Data.ID, localeValue, testNotesValue, upsertOpts); err != nil {
							return fmt.Errorf("builds upload: %w", shared.NewTestNotesRecoveryError(buildResp.Data.ID, localeValue, testNotesValue, true, markWaitDeadline(err)))
						}
					}

					if *wait {
						fmt.Fprintf(d.IO.ErrOut, "Build %s discovered; waiting for processing...\n", buildResp.Data.ID)
						processed, err := d.WaitForBuildProcessingWithDetails(waitCtx, client, resolvedAppID, buildResp.Data.ID, *pollInterval)
						result.UploadWarnings = shared.UploadWarnings(processed, buildResp)
						shared.PrintUploadWarnings(d.IO.ErrOut, result.UploadWarnings)
						if err != nil {
							return waitError(err)
						}
					} else {
						result.UploadWarnings = shared.UploadWarnings(buildResp)
						shared.PrintUploadWarnings(d.IO.ErrOut, result.UploadWarnings)
					}
				} else if *verifyTimeout > 0 {
					fmt.Fprintf(d.IO.ErrOut, "Verifying initial App Store Connect processing for up to %s...\n", verifyTimeout.String())
					buildID, warnings, err := shared.VerifyBuildUploadAfterCommit(ctx, client, resolvedAppID, uploadResp.Data.ID, *pollInterval, *verifyTimeout)
					shared.PrintUploadWarnings(d.IO.ErrOut, warnings)
					if err != nil {
						return buildUploadError(asc.UploadPhaseProcessing, err, buildUploadStatusHint)
					}
					result.UploadWarnings = warnings
					if buildID != "" {
						result.BuildID = buildID
					} else {
						fmt.Fprintf(d.IO.ErrOut, "Build ID for upload %s is not available yet: verification ended before App Store Connect exposed the build; look it up later with: %s\n", uploadResp.Data.ID, buildLookup)
					}
				} else {
					fmt.Fprintf(d.IO.ErrOut, "Build ID for upload %s is not available yet: App Store Connect exposes the build after it starts processing; look it up with: %s\n", uploadResp.Data.ID, buildLookup)
				}
			}

			format := *output.Output

			return d.PrintOutput(result, format, *output.Pretty)
		},
	}
}

// NewBuildsCommand returns the builds command with subcommands
func NewBuildsCommand(d *shared.Deps) *ffcli.Command {
	// Parent command has no flags - subcommands define their own
	listCmd := newBuildsListCommand(d)

	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "builds",
		ShortUsage: "asc builds <subcommand> [flags]",
		ShortHelp:  "Manage builds in App Store Connect.",
		LongHelp: `Manage builds in App Store Connect and compile or package iOS apps locally.

compile and package run locally with installed xtool and rcodesign on Linux
or macOS. They make no App Store Connect requests, do not provision Apple
resources, and do not upload the resulting artifacts. xtool may rebuild an
outdated installed SDK; use a compatible xtool/SDK pair.

Examples:
  asc builds list --app "123456789"
  asc builds count --app "123456789"
  asc builds wait --build-id "BUILD_ID"
  asc builds wait --app "123456789" --latest
  asc builds info --build-id "BUILD_ID"
  asc builds info --app "123456789" --latest
  asc builds info --app "123456789" --latest --version "1.2.3" --platform IOS
  asc builds info --app "123456789" --build-number "42" --platform IOS
  asc builds next-build-number --app "123456789" --version "1.2.3" --platform IOS
  asc builds expire --app "123456789" --latest --confirm
  asc builds expire-all --app "123456789" --older-than 90d --dry-run
  asc builds upload --app "123456789" --ipa "app.ipa"
  asc builds upload --app "123456789" --pkg "app.pkg" --version "1.0.0" --build-number "1"
  asc builds uploads list --app "123456789"
  asc builds test-notes list --build-id "BUILD_ID"
  asc builds groups list --build-id "BUILD_ID"
  asc builds individual-testers list --app "123456789" --latest
  asc builds update --app "123456789" --latest --uses-non-exempt-encryption=false
  asc builds add-groups --app "123456789" --latest --group "GROUP_ID"
  asc builds add-groups --app "123456789" --latest --group "GROUP_ID" --submit --confirm
  asc builds remove-groups --app "123456789" --latest --group "GROUP_ID" --confirm
  asc builds app view --app "123456789" --latest
  asc builds pre-release-version view --app "123456789" --latest
  asc builds icons list --app "123456789" --latest
  asc builds beta-app-review-submission view --app "123456789" --latest
  asc builds build-beta-detail view --app "123456789" --latest
  asc builds links view --app "123456789" --latest --type "app"
  asc builds metrics beta-usages --app "123456789" --latest
  asc builds dsyms --build-id "BUILD_ID" --output-dir "./dsyms"
  asc builds dsyms --app "123456789" --version live --wait
  asc builds compile --package-path ./AppPackage --product App --app-path ./artifacts/App.app --platform device
  asc builds package --app-path ./artifacts/App.app --ipa-path ./artifacts/App.ipa --ad-hoc`,
	},
		listCmd,
		newBuildsCountCommand(d),
		newBuildsNextBuildNumberCommand(d),
		newBuildsWaitCommand(d),
		newBuildsInfoCommand(d),
		newBuildsExpireCommand(d),
		newBuildsExpireAllCommand(d),
		newBuildsUploadCommand(d),
		newBuildsUploadsCommand(d),
		newBuildsTestNotesCommand(d),
		newBuildsAppEncryptionDeclarationCommand(d),
		newBuildsGroupsCommand(d),
		newBuildsUpdateCommand(d),
		newBuildsAddGroupsCommand(d),
		newBuildsRemoveGroupsCommand(d),
		newBuildsIndividualTestersCommand(d),
		newBuildsAppCommand(d),
		newBuildsPreReleaseVersionCommand(d),
		newBuildsIconsCommand(d),
		newBuildsBetaAppReviewSubmissionCommand(d),
		newBuildsBuildBetaDetailCommand(d),
		newBuildsRelationshipsCommand(d),
		newBuildsMetricsCommand(d),
		newBuildsDsymsCommand(d),
		newBuildsCompileCommand(d),
		newBuildsPackageCommand(d),
	)
}

// buildsListSortValues lists the sort keys accepted by GET /v1/builds.
var buildsListSortValues = []string{
	"version",
	"-version",
	"uploadedDate",
	"-uploadedDate",
	"preReleaseVersion",
	"-preReleaseVersion",
}

// buildsListBetaReviewStates lists the beta review states accepted by
// filter[betaAppReviewSubmission.betaReviewState] on GET /v1/builds.
var buildsListBetaReviewStates = []string{"WAITING_FOR_REVIEW", "IN_REVIEW", "REJECTED", "APPROVED"}

// normalizeBuildsListBetaReviewStates upper-cases and validates a comma-separated
// beta review state filter, rejecting values the API does not accept.
func normalizeBuildsListBetaReviewStates(d *shared.Deps, value string) ([]string, error) {
	states := shared.SplitCSVUpper(value)
	if strings.TrimSpace(value) != "" && len(states) == 0 {
		return nil, d.InvalidUsageErrorf("--beta-review-state must be a comma-separated list of: %s", strings.Join(buildsListBetaReviewStates, ", "))
	}
	for _, state := range states {
		if !slices.Contains(buildsListBetaReviewStates, state) {
			return nil, d.InvalidUsageErrorf("--beta-review-state must be a comma-separated list of: %s", strings.Join(buildsListBetaReviewStates, ", "))
		}
	}
	return states, nil
}

func bindBuildsGroupFilterFlag(fs *flag.FlagSet) *shared.OnceCSVValue {
	groups := shared.BindOnceCSVFlag(fs, "group", "Filter by beta group ID or name, comma-separated")
	shared.BindFlagAlias(fs, "group-id", "group")
	return groups
}

// resolveBuildsGroupFilter turns a --group filter value into the app's beta
// group IDs. An empty value is no filter.
func resolveBuildsGroupFilter(ctx context.Context, client *asc.Client, appID, value string) ([]string, error) {
	if value == "" {
		return nil, nil
	}
	resolved, err := shared.ResolveBetaGroups(ctx, client, appID, value, shared.ResolveBetaGroupsOptions{ExistingOnly: true})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(resolved))
	for _, group := range resolved {
		ids = append(ids, group.ID)
	}
	return ids, nil
}

// buildsListDefaultInclude is always requested so the table renderer can resolve
// each build's marketing version.
const buildsListDefaultInclude = "preReleaseVersion"

// buildsListIncludeValues lists the relationships accepted by include on
// GET /v1/builds.
var buildsListIncludeValues = []string{
	buildsListDefaultInclude,
	"individualTesters",
	"betaGroups",
	"betaBuildLocalizations",
	"appEncryptionDeclaration",
	"betaAppReviewSubmission",
	"app",
	"buildBetaDetail",
	"appStoreVersion",
	"icons",
	"buildBundles",
	"buildUpload",
}

// buildsIncludedResources maps each --include value to the resource it returns.
var buildsIncludedResources = map[string]string{
	"preReleaseVersion":        "preReleaseVersions",
	"individualTesters":        "betaTesters",
	"betaGroups":               "betaGroups",
	"betaBuildLocalizations":   "betaBuildLocalizations",
	"appEncryptionDeclaration": "appEncryptionDeclarations",
	"betaAppReviewSubmission":  "betaAppReviewSubmissions",
	"app":                      "apps",
	"buildBetaDetail":          "buildBetaDetails",
	"appStoreVersion":          "appStoreVersions",
	"icons":                    "buildIcons",
	"buildBundles":             "buildBundles",
	"buildUpload":              "buildUploads",
}

// resolveBuildsListInclude validates a comma-separated include value and unions
// it with the default relationship the table renderer depends on.
func resolveBuildsListInclude(d *shared.Deps, value string) ([]string, error) {
	hint := shared.JSONHint("Pass a comma-separated list of valid --include values: " + strings.Join(buildsListIncludeValues, ", ") + ".")
	if err := shared.ValidateInclude(value, buildsListIncludeValues...); err != nil {
		return nil, shared.WithDiagnostic(shared.WithJSONRecoveryHint(d.UsageErr(err), hint), shared.DiagnosticInvalidInput, "--include")
	}
	items := shared.SplitUniqueCSV(value)
	include := []string{buildsListDefaultInclude}
	for _, item := range items {
		if item != buildsListDefaultInclude {
			include = append(include, item)
		}
	}
	return include, nil
}

// newBuildsListCommand returns the builds list subcommand
func newBuildsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID env)")
	shared.BindFlagAlias(fs, "app-id", "app")
	output := d.BindOutputFlags(fs)
	sort := fs.String("sort", "", "Sort by "+strings.Join(buildsListSortValues, ", ")+"; version is the build number")
	version := fs.String("version", "", "Filter by marketing version string (CFBundleShortVersionString)")
	buildNumber := fs.String("build-number", "", "Filter by build number (CFBundleVersion)")
	platform := fs.String("platform", "", "Filter by platform: IOS, MAC_OS, TV_OS, VISION_OS")
	processingState := fs.String("processing-state", "", "Filter by processing state: VALID, PROCESSING, FAILED, INVALID, or all")
	betaReviewState := fs.String("beta-review-state", "", "Filter by beta app review state, comma-separated ("+strings.Join(buildsListBetaReviewStates, ", ")+")")
	groups := bindBuildsGroupFilterFlag(fs)
	include := fs.String("include", "", "Include related resources, comma-separated ("+strings.Join(buildsListIncludeValues, ", ")+")")
	fields := fs.String("fields", "", "Build fields to include, comma-separated: "+strings.Join(shared.IncludedResourceFields("builds"), ", "))
	includedFields := shared.BindIncludedFieldFlags(fs, buildsIncludedResources)
	excludeExpired := fs.Bool("exclude-expired", false, "Exclude expired builds")
	notExpired := fs.Bool("not-expired", false, "Alias for --exclude-expired")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc builds list [flags]",
		ShortHelp:  "List builds for an app in App Store Connect.",
		LongHelp: `List builds for an app in App Store Connect.

This command fetches builds uploaded to App Store Connect,
including processing status and expiration dates.
Use --fields to select build attributes. Included relationships are retained.

Examples:
  asc builds list --app "123456789"
  asc builds list --app "123456789" --version "1.2.3"
  asc builds list --app "123456789" --build-number "123"
  asc builds list --app "123456789" --platform TV_OS
  asc builds list --app "123456789" --platform IOS --version "1.2.3"
  asc builds list --app "123456789" --processing-state "PROCESSING"
  asc builds list --app "123456789" --processing-state "all"
  asc builds list --app "123456789" --beta-review-state "WAITING_FOR_REVIEW,IN_REVIEW"
  asc builds list --app "123456789" --group "External Testers"
  asc builds list --app "123456789" --include "buildBetaDetail,betaGroups"
  asc builds list --app "123456789" --fields "version,processingState,expired"
  asc builds list --app "123456789" --exclude-expired
  asc builds list --app "123456789" --version "1.2.3" --build-number "123"
  asc builds list --app "123456789" --limit 10
  asc builds list --app "123456789" --sort "-version"
  asc builds list --app "123456789" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			// A links.next URL already carries the query that produced it, and
			// GetBuilds follows it verbatim, so these flags would be discarded.
			if err := d.ValidatePaginationFlags(
				ctx,
				fs,
				"builds list",
				200,
				"beta-review-state", "group", "include", "fields", "sort", "platform", "processing-state",
				"version", "build-number", "limit", "exclude-expired", "not-expired",
			); err != nil {
				return err
			}
			if err := d.RejectBlankFlags(fs, "group"); err != nil {
				return err
			}
			nextValue := strings.TrimSpace(*next)

			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" && nextValue == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)\n\n")
				return shared.MissingRequiredUsageError("--app")
			}

			if err := shared.ValidateSort(*sort, buildsListSortValues...); err != nil {
				return d.UsageErr(fmt.Errorf("builds: %w; version is the build number", err))
			}

			platformValue := ""
			if strings.TrimSpace(*platform) != "" {
				normalizedPlatform, err := shared.NormalizePlatform("--platform", *platform)
				if err != nil {
					return d.UsageErr(err)
				}
				platformValue = string(normalizedPlatform)
			}

			versionValue := strings.TrimSpace(*version)
			buildNumberValue := strings.TrimSpace(*buildNumber)
			processingStateValues, err := normalizeBuildProcessingStateFilter(d, *processingState)
			if err != nil {
				return err
			}

			betaReviewStateValues, err := normalizeBuildsListBetaReviewStates(d, *betaReviewState)
			if err != nil {
				return err
			}

			includeValues, err := resolveBuildsListInclude(d, *include)
			if err != nil {
				return err
			}
			included, err := includedFields.ResolveWith(d, "builds list", nextValue, includeValues)
			if err != nil {
				return err
			}
			fieldValues, err := shared.NormalizeSelection(*fields, shared.IncludedResourceFields("builds"), "--fields")
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("builds list: %w", err)), shared.DiagnosticInvalidInput, "--fields")
			}
			fieldsProvided := shared.FlagProvided(fs, "fields")
			if fieldsProvided && len(fieldValues) == 0 {
				return shared.WithDiagnostic(d.InvalidUsageError("builds list: --fields must not be empty"), shared.DiagnosticInvalidInput, "--fields")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("builds: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if resolvedAppID != "" && nextValue == "" {
				resolvedAppID, err = shared.ResolveScopedAppID(requestCtx, client, d.ResolveAppSelector(*appID))
				if err != nil {
					return fmt.Errorf("builds: %w", err)
				}
			}

			groupIDs, err := resolveBuildsGroupFilter(requestCtx, client, resolvedAppID, groups.String())
			if err != nil {
				return fmt.Errorf("builds: %w", err)
			}

			preReleaseVersionIDs := []string{}
			if versionValue != "" && nextValue == "" {
				preReleaseVersionIDs, err = d.FindPreReleaseVersionIDs(requestCtx, client, resolvedAppID, versionValue, platformValue)
				if err != nil {
					return fmt.Errorf("builds: %w", err)
				}
				if len(preReleaseVersionIDs) == 0 {
					noteEmptyBuildNumberList(d, resolvedAppID, versionValue, buildNumberValue, platformValue)
					return d.PrintOutput(&asc.BuildsResponse{Data: []asc.Resource[asc.BuildAttributes]{}}, *output.Output, *output.Pretty)
				}
			}

			opts := []asc.BuildsOption{
				asc.Limit[asc.BuildsOption](*limit),
				asc.NextURL[asc.BuildsOption](nextValue),
				asc.WithBuildsInclude(includeValues),
				asc.WithBuildsFields(fieldValues),
				asc.WithIncludedFields[asc.BuildsOption](included),
			}
			if strings.TrimSpace(*sort) != "" {
				opts = append(opts, asc.WithBuildsSort(*sort))
			}
			if buildNumberValue != "" {
				opts = append(opts, asc.WithBuildsBuildNumber(buildNumberValue))
			}
			if platformValue != "" {
				opts = append(opts, asc.WithBuildsPreReleaseVersionPlatforms([]string{platformValue}))
			}
			if len(processingStateValues) > 0 {
				opts = append(opts, asc.WithBuildsProcessingStates(processingStateValues))
			}
			if len(betaReviewStateValues) > 0 {
				opts = append(opts, asc.WithBuildsBetaReviewStates(betaReviewStateValues))
			}
			if len(groupIDs) > 0 {
				opts = append(opts, asc.WithBuildsBetaGroups(groupIDs))
			}
			if *excludeExpired || *notExpired {
				opts = append(opts, asc.WithBuildsExpired(false))
			}
			if len(preReleaseVersionIDs) > 0 {
				opts = append(opts, asc.WithBuildsPreReleaseVersions(preReleaseVersionIDs))
			}

			if *paginate {
				paginateOpts := append(opts, asc.Limit[asc.BuildsOption](200))
				builds, err := d.PaginateWithSpinner(
					requestCtx,
					func(ctx context.Context) (asc.PaginatedResponse, error) {
						return client.GetBuilds(ctx, resolvedAppID, paginateOpts...)
					},
					func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						return client.GetBuilds(ctx, resolvedAppID, asc.NextURL[asc.BuildsOption](nextURL))
					},
				)
				if err != nil {
					return fmt.Errorf("builds: %w", err)
				}

				if page, ok := builds.(*asc.BuildsResponse); ok && len(page.Data) == 0 {
					noteEmptyBuildNumberList(d, resolvedAppID, versionValue, buildNumberValue, platformValue)
				}

				format := *output.Output
				return d.PrintOutput(builds, format, *output.Pretty)
			}

			builds, err := client.GetBuilds(requestCtx, resolvedAppID, opts...)
			if err != nil {
				return fmt.Errorf("builds: failed to fetch: %w", err)
			}
			if len(builds.Data) == 0 && strings.TrimSpace(builds.Links.Next) == "" {
				noteEmptyBuildNumberList(d, resolvedAppID, versionValue, buildNumberValue, platformValue)
			}

			format := *output.Output

			return d.PrintOutput(builds, format, *output.Pretty)
		},
	}
}

// noteEmptyBuildNumberList names the wait command when a list for one build
// number is empty: App Store Connect lists a new upload only after a while, and
// the empty answer alone reads like a wrong number.
func noteEmptyBuildNumberList(d *shared.Deps, appID, version, buildNumber, platform string) {
	if buildNumber == "" || shared.RequireSingleFilterValue("--build-number", buildNumber) != nil {
		return
	}
	hint := shared.BuildsWaitHint(appID, version, buildNumber, platform)
	if platform == "" {
		hint += " and --platform PLATFORM"
	}
	fmt.Fprintf(d.IO.ErrOut, "No build %s matches these filters; %s\n", shared.SanitizeTerminal(buildNumber), hint)
}

func normalizeBuildProcessingStateFilter(d *shared.Deps, raw string) ([]string, error) {
	return d.NormalizeBuildProcessingStateFilter(raw, shared.BuildProcessingStateFilterOptions{
		FlagName:          "--processing-state",
		AllowedValuesHelp: "VALID, PROCESSING, FAILED, INVALID, or all",
	})
}

func attachBuildInfoPreReleaseVersion(
	ctx context.Context,
	client *asc.Client,
	build *asc.BuildResponse,
) error {
	if client == nil || build == nil {
		return nil
	}
	if strings.TrimSpace(build.Data.ID) == "" {
		return nil
	}

	preReleaseVersion, err := client.GetBuildPreReleaseVersion(ctx, build.Data.ID)
	if err != nil {
		return nil
	}

	included, err := json.Marshal([]asc.PreReleaseVersion{preReleaseVersion.Data})
	if err != nil {
		return fmt.Errorf("failed to encode pre-release version include: %w", err)
	}
	build.Included = included

	relationships, err := mergeBuildRelationship(build.Data.Relationships, "preReleaseVersion", map[string]any{
		"preReleaseVersion": map[string]any{
			"data": map[string]string{
				"type": "preReleaseVersions",
				"id":   preReleaseVersion.Data.ID,
			},
		},
	})
	if err != nil {
		return err
	}
	build.Data.Relationships = relationships
	return nil
}

func mergeBuildRelationship(relationships json.RawMessage, key string, value map[string]any) (json.RawMessage, error) {
	merged := make(map[string]json.RawMessage)
	if len(relationships) > 0 {
		if err := json.Unmarshal(relationships, &merged); err != nil {
			return nil, fmt.Errorf("failed to decode existing build relationships: %w", err)
		}
	}

	entry, ok := value[key]
	if !ok {
		return nil, fmt.Errorf("missing %s relationship payload", key)
	}
	encodedEntry, err := json.Marshal(entry)
	if err != nil {
		return nil, fmt.Errorf("failed to encode %s relationship: %w", key, err)
	}
	merged[key] = encodedEntry

	raw, err := json.Marshal(merged)
	if err != nil {
		return nil, fmt.Errorf("failed to encode merged build relationships: %w", err)
	}
	return raw, nil
}

// newBuildsInfoCommand returns a build info subcommand.
func newBuildsInfoCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("builds info", flag.ExitOnError)

	buildID := shared.BindResourceIDFlag(fs, "build-id", "builds", "Build ID")
	shared.BindFlagAlias(fs, "id", "build-id")
	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID, bundle ID, or exact app name (required when --build-id is not provided)")
	latest := fs.Bool("latest", false, "Show details for the latest build in --app context")
	version := fs.String("version", "", "Optional marketing version filter (CFBundleShortVersionString) for --app selectors")
	buildNumber := fs.String("build-number", "", "Build number (CFBundleVersion) for --app unique lookup")
	shared.BindBuildFlagAlias(fs)
	platform := fs.String("platform", "", readPlatformUsage)
	processingState := fs.String("processing-state", "", "Optional processing state filter for --latest: VALID, PROCESSING, FAILED, INVALID, or all")
	excludeExpired := fs.Bool("exclude-expired", false, "Exclude expired builds when resolving --latest")
	notExpired := fs.Bool("not-expired", false, "Alias for --exclude-expired")
	include := fs.String("include", "", "Include related resources, comma-separated ("+strings.Join(buildsListIncludeValues, ", ")+")")
	includedFields := shared.BindIncludedFieldFlags(fs, buildsIncludedResources)
	wait := fs.Bool("wait", false, "Wait until a build matching the --app selector is visible in App Store Connect (does not wait for processing; with --latest an existing older build matches, so use --build-number or asc builds wait for a new upload)")
	timeout := fs.Duration("timeout", buildsWaitDefaultTimeout, "Maximum time to wait with --wait")
	pollInterval := fs.Duration("poll-interval", buildsWaitDefaultPollInterval, "Polling interval for --wait")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "info",
		ShortUsage: "asc builds info (--build-id BUILD_ID | --app APP --latest | --app APP --build-number BUILD_NUMBER --platform PLATFORM) [flags]",
		ShortHelp:  "Show details for a specific build.",
		LongHelp: `Show details for a specific build.

Selector modes:
  --build-id BUILD_ID
  --app APP --latest [--version VERSION] [--platform PLATFORM]
                     [--processing-state STATES]
                     [--exclude-expired | --not-expired]
  --app APP --build-number BUILD_NUMBER --platform PLATFORM [--version VERSION]

A just-uploaded build can take several minutes to become visible. With --app
selectors, --wait polls until a matching build appears instead of returning
not found, then shows it; it does not wait for processing to finish.
With --latest, an existing older build satisfies the wait; use --build-number
(or asc builds wait) to wait for a specific upload.

--include buildBetaDetail and betaAppReviewSubmission put the TestFlight state in
included[] of the JSON output: externalBuildState and internalBuildState are in
the buildBetaDetails resource, not in data.
--include betaGroups can leave out groups with access to all builds; asc builds
groups list --build-id BUILD_ID lists those too.

Examples:
  asc builds info --build-id "BUILD_ID"
  asc builds info --app "123456789" --latest
  asc builds info --app "123456789" --latest --version "1.2.3" --platform IOS
  asc builds info --app "123456789" --latest --processing-state "PROCESSING,VALID"
  asc builds info --app "123456789" --build-number "42" --platform IOS
  asc builds info --app "123456789" --build-number "42" --version "1.2.3" --platform IOS
  asc builds info --app "123456789" --build-number "42" --platform IOS --wait --timeout 20m
  asc builds info --build-id "BUILD_ID" --include buildBetaDetail,betaAppReviewSubmission,betaGroups`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			excludeExpiredValue := *excludeExpired || *notExpired
			processingStateValues, err := normalizeBuildProcessingStateFilter(d, *processingState)
			if err != nil {
				return err
			}

			resolveOpts := ResolveBuildOptions{
				BuildID:               strings.TrimSpace(*buildID),
				AppID:                 strings.TrimSpace(*appID),
				Version:               strings.TrimSpace(*version),
				BuildNumber:           strings.TrimSpace(*buildNumber),
				Platform:              strings.TrimSpace(*platform),
				Latest:                *latest,
				ProcessingStateValues: processingStateValues,
				ExcludeExpired:        excludeExpiredValue,
				InferPlatform:         !shared.FlagProvided(fs, "platform"),
			}
			if err := validateResolveBuildOptions(d, resolveOpts); err != nil {
				return err
			}
			if *wait {
				if resolveOpts.BuildID != "" {
					return d.UsageError("--wait requires --app with --latest or --build-number")
				}
				if *timeout <= 0 {
					return d.InvalidUsageError("--timeout must be greater than 0")
				}
				if *pollInterval <= 0 {
					return d.InvalidUsageError("--poll-interval must be greater than 0")
				}
			} else {
				waitFlagSet := false
				fs.Visit(func(f *flag.Flag) {
					if f.Name == "timeout" || f.Name == "poll-interval" {
						waitFlagSet = true
					}
				})
				if waitFlagSet {
					return d.UsageError("--timeout and --poll-interval require --wait")
				}
			}
			var includeValues []string
			if strings.TrimSpace(*include) != "" {
				includeValues, err = resolveBuildsListInclude(d, *include)
				if err != nil {
					return err
				}
			}
			included, err := includedFields.ResolveWith(d, "builds info", "", includeValues)
			if err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("builds info: %w", err)
			}

			var waited *asc.BuildResponse
			if *wait {
				waited, err = waitForBuildInfo(ctx, d, client, resolveOpts, *timeout, *pollInterval)
				if err != nil {
					return fmt.Errorf("builds info: %w", err)
				}
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if len(includeValues) > 0 {
				buildIDValue := resolveOpts.BuildID
				if waited != nil {
					buildIDValue = waited.Data.ID
				} else if buildIDValue == "" {
					resolved, err := ResolveBuild(requestCtx, d, client, resolveOpts)
					if err != nil {
						return fmt.Errorf("builds info: %w", err)
					}
					buildIDValue = resolved.Data.ID
				} else if err := requireBuildOfApp(requestCtx, client, resolveOpts.AppID, buildIDValue); err != nil {
					return withBuildInfoIDRecovery(requestCtx, client, buildIDValue, fmt.Errorf("builds info: %w", err))
				}
				build, err := client.GetBuild(requestCtx, buildIDValue, asc.WithBuildInclude(includeValues), asc.WithIncludedFields[asc.BuildOption](included))
				if err != nil {
					return withBuildInfoIDRecovery(requestCtx, client, resolveOpts.BuildID, fmt.Errorf("builds info: failed to fetch build %s: %w", buildIDValue, err))
				}
				return d.PrintOutput(build, *output.Output, *output.Pretty)
			}

			build := waited
			if build == nil {
				build, err = ResolveBuild(requestCtx, d, client, resolveOpts)
				if err != nil {
					return withBuildInfoIDRecovery(requestCtx, client, resolveOpts.BuildID, fmt.Errorf("builds info: %w", err))
				}
			}
			if err := attachBuildInfoPreReleaseVersion(requestCtx, client, build); err != nil {
				return fmt.Errorf("builds info: %w", err)
			}

			format := *output.Output

			return d.PrintOutput(build, format, *output.Pretty)
		},
	}
}

// withBuildIDNotFoundRecovery names --build-id and how to find a build's ID
// when App Store Connect has no build with the ID passed to --build-id.
func withBuildIDNotFoundRecovery(err error) error {
	return shared.WithNotFoundRecovery(err, "--build-id", "--build-id takes the build's ID, not its build number. Find it with asc builds list --app APP_ID --paginate --output json and pass the matching build's data[].id, or select the build with --app APP_ID --build-number BUILD_NUMBER --platform PLATFORM.")
}

// newBuildsExpireCommand returns a build expiration subcommand.
func newBuildsExpireCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("builds expire", flag.ExitOnError)

	selectors := bindBuildSelectorFlags(d, fs, buildSelectorFlagOptions{})
	confirm := fs.Bool("confirm", false, "Confirm expiration")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "expire",
		ShortUsage: "asc builds expire (--build-id BUILD_ID | --app APP --latest | --app APP --build-number BUILD_NUMBER --platform PLATFORM [--version VERSION]) --confirm [flags]",
		ShortHelp:  "Expire a build for TestFlight.",
		LongHelp: `Expire a build for TestFlight.

This action is irreversible for the specified build.

Examples:
  asc builds expire --build-id "BUILD_ID" --confirm
  asc builds expire --app "123456789" --latest --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := selectors.validateForWrite(fs); err != nil {
				return err
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("builds expire: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			buildID, err := selectors.resolveBuildID(requestCtx, client)
			if err != nil {
				return fmt.Errorf("builds expire: %w", err)
			}

			build, err := client.ExpireBuild(requestCtx, buildID)
			if err != nil {
				return fmt.Errorf("builds expire: failed to expire: %w", err)
			}

			format := *output.Output

			return d.PrintOutput(build, format, *output.Pretty)
		},
	}
}

func invalidIPAFormat(err error) error {
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticFileInvalidFormat, "--ipa")
}

func buildsWaitCommand(args []string) (string, bool) {
	parts, ok := shared.RootFlagsForNextCommand()
	if !ok {
		return "", false
	}
	parts = append([]string{"asc"}, parts...)
	parts = append(parts, "builds", "wait")
	for _, arg := range args {
		quoted, quotable := shared.ShellQuote(arg)
		if !quotable {
			return "", false
		}
		parts = append(parts, quoted)
	}
	return strings.Join(parts, " "), true
}
