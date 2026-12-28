package assetlibrary

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func normalizeAssetCategory(value string) (string, error) {
	category := strings.ToUpper(strings.TrimSpace(value))
	if category != "CREATIVE_ASSETS" && category != "APP_SCREENSHOTS_AND_PREVIEWS" {
		return "", &shared.InvalidFlagValueError{Flag: "--category", Allowed: []string{"CREATIVE_ASSETS", "APP_SCREENSHOTS_AND_PREVIEWS"}, Message: "--category must be CREATIVE_ASSETS or APP_SCREENSHOTS_AND_PREVIEWS"}
	}
	return category, nil
}

func bindUploadReferenceNameFlag(fs *flag.FlagSet) *string {
	return fs.String("reference-name", "", "Internal reference name (defaults to Apple's name derived from the file name)")
}

// uploadReferenceName returns the trimmed --reference-name, rejecting an
// explicitly blank value instead of silently falling back to Apple's default.
func uploadReferenceName(fs *flag.FlagSet, value string) (string, error) {
	name := strings.TrimSpace(value)
	if name != "" {
		return name, nil
	}
	set := shared.FlagProvided(fs, "reference-name")
	if set {
		return "", fmt.Errorf("--reference-name must not be blank")
	}
	return "", nil
}

// uploadTimeCode returns the trimmed --time-code. An explicitly blank value
// fails the format check instead of silently dropping the requested frame.
func uploadTimeCode(fs *flag.FlagSet, value string) (string, error) {
	timeCode := strings.TrimSpace(value)
	set := shared.FlagProvided(fs, "time-code")
	if set && !libraryTimeCode.MatchString(timeCode) {
		return "", fmt.Errorf("--time-code must be HH:MM:SS:FF, where FF is a frame number")
	}
	return timeCode, nil
}

func videosUploadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("videos upload", flag.ExitOnError)
	library := shared.BindResourceIDFlag(fs, "library-id", "appAssetLibraries", "Asset Library ID")
	app := bindLibraryAppFlag(fs)
	path := fs.String("file", "", "Video file to upload (.mp4, .m4v, or .mov)")
	category := fs.String("category", "CREATIVE_ASSETS", "Asset category: CREATIVE_ASSETS or APP_SCREENSHOTS_AND_PREVIEWS")
	referenceName := bindUploadReferenceNameFlag(fs)
	timeCode := fs.String("time-code", "", "Poster frame time code: HH:MM:SS:FF, where FF is a frame number")
	noWait := fs.Bool("no-wait", false, "Return once the video is uploaded and committed instead of waiting for App Store Connect processing; check later with `asc asset-library videos view --id VIDEO_ID`")
	pollInterval := shared.BindMediaPollIntervalFlag(fs)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{Name: "upload", ShortUsage: "asc asset-library videos upload (--library-id ID | --app APP) --file video.mp4 [flags]", ShortHelp: "Upload a video to the Asset Library (waits for processing unless --no-wait is set).", LongHelp: `Upload a video independently of an app version, placement or review submission.

Requires ffprobe (FFmpeg) to inspect the file. Dimensions, frame rate, duration,
audio and file size must match Apple's current asset reference specifications.
ASC_UPLOAD_TIMEOUT bounds upload and processing (default 30m for videos, since
Apple commonly takes 10 to 15 minutes to process one). Failures after reservation print
a partial receipt with the video ID and failedPhase, the step that stopped:
transfer, commit or processing. No automatic deletion occurs.

--no-wait returns once the video is uploaded and committed instead of polling
for App Store Connect processing; check later with
asc asset-library videos view --id VIDEO_ID. --no-wait cannot be combined with
--poll-interval.

--time-code sets the poster frame on the upload request. By default the command
waits for Apple to finish that frame, and a frame Apple cannot generate fails
the command. With --no-wait, --time-code is still sent on the upload request
without waiting for Apple to finish generating the frame.

Examples:
  asc asset-library videos upload --app APP_ID --file ./header.mp4
  asc asset-library videos upload --library-id LIBRARY_ID --file ./header.mp4
  asc asset-library videos upload --library-id LIBRARY_ID --file ./header.mp4 --no-wait
  asc asset-library videos upload --library-id LIBRARY_ID --file ./duo-preview.mp4 --category APP_SCREENSHOTS_AND_PREVIEWS
  asc asset-library videos upload --library-id LIBRARY_ID --file ./cms-8f3a21.mp4 --reference-name "Hero en-US 3.14"
  asc asset-library videos upload --library-id LIBRARY_ID --file ./header.mp4 --time-code 00:00:03:00`, FlagSet: fs, UsageFunc: d.DefaultUsageFunc, Exec: func(ctx context.Context, args []string) error {
		if *noWait {
			pollSet := shared.FlagProvided(fs, "poll-interval")
			if pollSet {
				return d.InvalidUsageError("asset-library videos upload: --no-wait cannot be combined with --poll-interval")
			}
		}
		ctx, pollErr := pollInterval.ApplyWith(ctx, d)
		if pollErr != nil {
			return pollErr
		}
		if err := shared.ValidateBoundOutputFlags(fs); err != nil {
			return d.UsageErr(fmt.Errorf("asset-library videos upload: %w", err))
		}
		selected, err := normalizeAssetCategory(*category)
		if err != nil {
			return d.UsageErr(fmt.Errorf("asset-library videos upload: %w", err))
		}
		selectedReferenceName, err := uploadReferenceName(fs, *referenceName)
		if err != nil {
			return d.UsageErr(shared.WithDiagnostic(fmt.Errorf("asset-library videos upload: %w", err), shared.DiagnosticInvalidInput, "--reference-name"))
		}
		selectedTimeCode, err := uploadTimeCode(fs, *timeCode)
		if err != nil {
			return d.UsageErr(shared.WithDiagnostic(fmt.Errorf("asset-library videos upload: %w", err), shared.DiagnosticInvalidInput, "--time-code"))
		}
		id, appValue := strings.TrimSpace(*library), strings.TrimSpace(*app)
		if err := validateLibrarySelector(d, "asset-library videos upload", id, appValue); err != nil {
			return err
		}
		source := strings.TrimSpace(*path)
		if source == "" {
			return d.RequiredFlagError("--file", "asset-library videos upload: --file is required")
		}
		staged, err := stageLibraryVideo(ctx, d, "asset-library videos upload", "--file", source)
		if err != nil {
			return err
		}
		defer staged.close()
		client, err := d.Client()
		if err != nil {
			return fmt.Errorf("asset-library videos upload: %w", err)
		}
		requestCtx, cancel := d.Timeout(ctx)
		reference, err := client.RawRequest(requestCtx, "GET", "/v1/appAssetLibraryRefData", nil)
		cancel()
		if err != nil {
			return fmt.Errorf("asset-library videos upload: read specifications: %w", err)
		}
		if err := matchLibraryVideoSpec(reference, selected, staged.properties, staged.size, filepath.Ext(source)); err != nil {
			return d.UsageErr(shared.WithDiagnostic(fmt.Errorf("asset-library videos upload: %w", err), shared.DiagnosticFileInvalidFormat, "--file"))
		}
		if err := checkPosterFrameInVideo(selectedTimeCode, staged.properties); err != nil {
			return d.InvalidUsageErrorf("asset-library videos upload: --time-code %v", err)
		}
		if _, err := staged.file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if appValue != "" {
			if id, err = appLibraryID(ctx, d, client, appValue); err != nil {
				return fmt.Errorf("asset-library videos upload: %w", err)
			}
		}
		uploadCtx, cancel := libraryVideoUploadContext(ctx, d)
		defer cancel()
		if *noWait {
			uploadCtx = asc.WithAssetLibraryVideoNoWait(uploadCtx)
		}
		telemetry.RecordVideoUpload(uploadCtx, staged.size)
		result, uploadErr := client.UploadAssetLibraryVideoWithCategory(uploadCtx, d.IO.ErrOut, id, filepath.Base(source), staged.file, staged.size, selected, selectedReferenceName, selectedTimeCode, d.Timeout)
		if uploadErr == nil || result.VideoID != "" {
			if err := d.PrintOutput(&result, *output.Output, *output.Pretty); err != nil {
				return err
			}
		}
		if uploadErr != nil {
			if errors.Is(uploadErr, asc.ErrAssetLibraryVideoCommitNotConfirmed) {
				uploadErr = shared.WithDiagnostic(shared.NewValidationError(uploadErr), shared.DiagnosticStateNotReady, "")
			}
			if errors.Is(uploadCtx.Err(), context.DeadlineExceeded) {
				return asc.MarkUploadDeadline(fmt.Errorf("asset-library videos upload operation: %w", uploadErr))
			}
			return fmt.Errorf("asset-library videos upload: %w", uploadErr)
		}
		return nil
	}}
}

// stagedLibraryVideo is a private copy of a video that ffprobe has inspected.
type stagedLibraryVideo struct {
	file       *os.File
	size       int64
	properties libraryVideoProperties
	dir        string
}

func (v *stagedLibraryVideo) close() {
	if v.file != nil {
		v.file.Close()
	}
	os.RemoveAll(v.dir)
}

// libraryFileError reports a local file that cannot be uploaded and names the
// flag that selected it, unless err already says what else is wrong.
func libraryFileError(d *shared.Deps, flagName string, err error) error {
	if _, diagnosed := shared.DiagnosticFromError(err); !diagnosed && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		if errors.Is(err, rootfs.ErrSymlink) {
			return shared.WithJSONRecoveryHint(d.UsageErr(shared.WithDiagnostic(err, shared.DiagnosticInvalidInput, flagName)), "The path goes through a symbolic link. Pass the path of the file itself.")
		}
		if code, ok := shared.LocalFileDiagnostic(err, shared.DiagnosticFileInvalidFormat); ok {
			err = shared.WithDiagnostic(err, code, flagName)
		}
	}
	var hint shared.JSONHint
	switch diagnostic, _ := shared.DiagnosticFromError(err); diagnostic.Code {
	case shared.DiagnosticFileNotFound:
		hint = "Check that the path names an existing file, then retry."
	case shared.DiagnosticFileInvalidFormat:
		hint = "The Asset Library accepts PNG and JPEG images and MP4, M4V, and MOV videos of at most 500 MiB. Check the file against asc asset-library specs."
	case shared.DiagnosticDependencyFailed:
		hint = "The video is checked with ffprobe before the upload. Check that FFmpeg is installed and that ffprobe -version runs, then retry."
	}
	return shared.WithJSONRecoveryHint(d.UsageErr(err), hint)
}

// stageLibraryVideo inspects a private staged copy. Callers upload that same
// copy so a source-path replacement cannot change the bytes validated by ffprobe.
func stageLibraryVideo(ctx context.Context, d *shared.Deps, command, flagName, source string) (result *stagedLibraryVideo, err error) {
	switch strings.ToLower(filepath.Ext(source)) {
	case ".mp4", ".m4v", ".mov":
	default:
		return nil, libraryFileError(d, flagName, fmt.Errorf("%s: %s must have a .mp4, .m4v, or .mov extension", command, flagName))
	}
	file, err := rootfs.OpenFile(source)
	if err != nil {
		return nil, libraryFileError(d, flagName, fmt.Errorf("%s: %s: %w", command, flagName, err))
	}
	defer file.Close()
	return stageLibraryVideoFile(ctx, d, command, flagName, source, file)
}

func stageLibraryVideoFile(ctx context.Context, d *shared.Deps, command, flagName, source string, file *os.File) (result *stagedLibraryVideo, err error) {
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", command, err)
	}
	if err := asc.ValidateAssetFileInfo(source, info); err != nil {
		return nil, libraryFileError(d, flagName, fmt.Errorf("%s: %w", command, err))
	}
	if info.Size() > 524288000 {
		return nil, libraryFileError(d, flagName, fmt.Errorf("%s: file exceeds 500 MiB", command))
	}
	staged := &stagedLibraryVideo{size: info.Size()}
	if staged.dir, err = os.MkdirTemp("", "asc-library-video-"); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			staged.close()
		}
	}()
	root, err := rootfs.New(staged.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	stagedName := "video" + strings.ToLower(filepath.Ext(source))
	copied, err := root.WriteFrom(stagedName, io.LimitReader(file, info.Size()+1), 0o600)
	if err != nil {
		return nil, err
	}
	if copied != info.Size() {
		return nil, creativeStateConflict(fmt.Errorf("%s: source changed while staging", command))
	}
	if staged.file, err = root.OpenFile(stagedName); err != nil {
		return nil, err
	}
	if staged.properties, err = inspectLibraryVideo(ctx, filepath.Join(staged.dir, stagedName)); err != nil {
		return nil, libraryFileError(d, flagName, fmt.Errorf("%s: %w", command, err))
	}
	return staged, nil
}

// libraryVideoUploadTimeout bounds a library video upload and Apple's
// processing of it. Processing commonly takes 10 to 15 minutes, so the general
// 5 minute upload default would expire before most videos finish.
const libraryVideoUploadTimeout = 30 * time.Minute

func libraryVideoUploadContext(ctx context.Context, d *shared.Deps) (context.Context, context.CancelFunc) {
	return d.ResolvedUploadTimeout(ctx, libraryVideoUploadTimeout)
}
