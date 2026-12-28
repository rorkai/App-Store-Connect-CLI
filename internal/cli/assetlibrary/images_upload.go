package assetlibrary

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

func imagesUploadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("images upload", flag.ExitOnError)
	libraryID := shared.BindResourceIDFlag(fs, "library-id", "appAssetLibraries", "Asset Library ID")
	app := bindLibraryAppFlag(fs)
	path := fs.String("file", "", "Image file to upload")
	category := fs.String("category", "CREATIVE_ASSETS", "Asset category: CREATIVE_ASSETS or APP_SCREENSHOTS_AND_PREVIEWS")
	referenceName := bindUploadReferenceNameFlag(fs)
	progress := fs.Bool("progress", false, "Emit structured upload progress as JSONL on stderr")
	pollInterval := shared.BindMediaPollIntervalFlag(fs)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "upload", ShortUsage: "asc asset-library images upload (--library-id ID | --app APP) --file image.png [flags]",
		ShortHelp: "Upload an image to the Asset Library and wait for processing.",
		LongHelp: `Upload an image to the Asset Library without assigning it to a placement or submitting review.

The command waits for processed image data under ASC_UPLOAD_TIMEOUT (default
11 minutes plus 30 seconds per MiB of the image, at most 1 hour). On failure
after reservation, it prints a partial receipt with the image ID for inspection
or cleanup. It never automatically deletes the reserved image.

Examples:
  asc asset-library images upload --app APP_ID --file ./header.png
  asc asset-library images upload --library-id LIBRARY_ID --file ./header.png
  asc asset-library images upload --library-id LIBRARY_ID --file ./cms-8f3a21.png --reference-name "Hero en-US 3.14"`,
		FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			ctx, pollErr := pollInterval.ApplyWith(ctx, d)
			if pollErr != nil {
				return pollErr
			}
			if err := shared.ValidateBoundOutputFlags(fs); err != nil {
				return d.UsageErr(fmt.Errorf("asset-library images upload: %w", err))
			}
			selectedCategory, categoryErr := normalizeAssetCategory(*category)
			if categoryErr != nil {
				return d.UsageErr(fmt.Errorf("asset-library images upload: %w", categoryErr))
			}
			selectedReferenceName, referenceNameErr := uploadReferenceName(fs, *referenceName)
			if referenceNameErr != nil {
				return d.UsageErr(shared.WithDiagnostic(fmt.Errorf("asset-library images upload: %w", referenceNameErr), shared.DiagnosticInvalidInput, "--reference-name"))
			}
			id, appValue := strings.TrimSpace(*libraryID), strings.TrimSpace(*app)
			if err := validateLibrarySelector(d, "asset-library images upload", id, appValue); err != nil {
				return err
			}
			filePath := strings.TrimSpace(*path)
			if filePath == "" {
				return d.RequiredFlagError("--file", "asset-library images upload: --file is required")
			}
			file, size, err := openLibraryImage(d, "asset-library images upload", "--file", filePath)
			if err != nil {
				return err
			}
			defer file.Close()
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("asset-library images upload: %w", err)
			}
			if appValue != "" {
				if id, err = appLibraryID(ctx, d, client, appValue); err != nil {
					return fmt.Errorf("asset-library images upload: %w", err)
				}
			}
			uploadCtx, cancel := libraryImageUploadContext(ctx, d, size)
			defer cancel()
			if *progress {
				uploadCtx = asc.WithAssetLibraryImageUploadProgress(uploadCtx, func(event asc.AssetLibraryImageUploadEvent) { _ = json.NewEncoder(d.IO.ErrOut).Encode(event) })
			}
			result, uploadErr := client.UploadAssetLibraryImageWithCategory(uploadCtx, d.IO.ErrOut, id, filepath.Base(filePath), file, size, selectedCategory, selectedReferenceName, d.Timeout)
			if uploadErr == nil || result.ImageID != "" {
				if err := d.PrintOutput(&result, *output.Output, *output.Pretty); err != nil {
					return err
				}
			}
			if uploadErr != nil {
				return fmt.Errorf("asset-library images upload: %w", libraryImageDeadlineError(uploadCtx, result, uploadErr))
			}
			return nil
		},
	}
}

// libraryImageDeadlineError marks an upload deadline hit and, once the image
// was committed, says that Apple may still finish processing it.
func libraryImageDeadlineError(uploadCtx context.Context, result asc.AssetLibraryImageUploadResult, err error) error {
	if !errors.Is(uploadCtx.Err(), context.DeadlineExceeded) {
		return err
	}
	err = asc.MarkUploadDeadline(err)
	if !result.Uploaded || result.ImageID == "" {
		return err
	}
	return fmt.Errorf("%w; the image was uploaded and App Store Connect may still finish processing it; check it with `asc asset-library images view --id %s`", err, result.ImageID)
}

// openLibraryImage validates an image and returns it rewound for upload.
func openLibraryImage(d *shared.Deps, command, flagName, filePath string) (*os.File, int64, error) {
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".png", ".jpg", ".jpeg":
	default:
		return nil, 0, libraryFileError(d, flagName, fmt.Errorf("%s: %s must have a .png, .jpg, or .jpeg extension", command, flagName))
	}
	file, err := rootfs.OpenFile(filePath)
	if err != nil {
		return nil, 0, libraryFileError(d, flagName, fmt.Errorf("%s: %s: %w", command, flagName, err))
	}
	size, err := validateLibraryImage(d, command, flagName, filePath, file)
	if err != nil {
		file.Close()
		return nil, 0, err
	}
	return file, size, nil
}

func validateLibraryImage(d *shared.Deps, command, flagName, filePath string, file *os.File) (int64, error) {
	info, err := file.Stat()
	if err != nil {
		return 0, fmt.Errorf("%s: stat file: %w", command, err)
	}
	if err := asc.ValidateAssetFileInfo(filePath, info); err != nil {
		return 0, libraryFileError(d, flagName, fmt.Errorf("%s: %s: %w", command, flagName, err))
	}
	if info.Size() > 524288000 {
		return 0, libraryFileError(d, flagName, fmt.Errorf("%s: file exceeds 500 MiB", command))
	}
	format, err := asc.ReadAppStoreImageFormatFrom(file)
	if err != nil {
		return 0, libraryFileError(d, flagName, fmt.Errorf("%s: %s: %w", command, flagName, err))
	}
	if format != "png" && format != "jpeg" {
		return 0, libraryFileError(d, flagName, fmt.Errorf("%s: %s must be a PNG or JPEG image", command, flagName))
	}
	if err := asc.ValidateImageFormatMatchesExtension(filePath, format); err != nil {
		return 0, libraryFileError(d, flagName, fmt.Errorf("%s: %s: %w", command, flagName, err))
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, fmt.Errorf("%s: rewind file: %w", command, err)
	}
	return info.Size(), nil
}

// libraryImageUploadContext bounds one image's upload and Apple's processing
// of it with the same size-scaled default as screenshot uploads.
func libraryImageUploadContext(ctx context.Context, d *shared.Deps, size int64) (context.Context, context.CancelFunc) {
	return d.MediaUploadTimeout(ctx, size)
}
