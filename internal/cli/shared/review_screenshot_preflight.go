package shared

import (
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // Registers JPEG for image.DecodeConfig.
	_ "image/png"  // Registers PNG for image.DecodeConfig.
	"io"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// PreflightReviewScreenshot checks the bytes of an in-app purchase or
// subscription App Review screenshot that are about to be uploaded. A format
// problem or a far too small image is returned as an error before any request.
// Another undocumented size, an alpha channel, and a payload that does not
// fully decode are printed to d's stderr as warnings.
func (d *Deps) PreflightReviewScreenshot(path string, file io.ReaderAt, size int64) error {
	return preflightReviewScreenshotTo(d.IO.ErrOut, path, file, size)
}

func preflightReviewScreenshotTo(stderr io.Writer, path string, file io.ReaderAt, size int64) error {
	warnings, err := asc.CheckReviewScreenshotImage(path, io.NewSectionReader(file, 0, size))
	if err != nil {
		return err
	}
	if warning := asc.ReviewScreenshotDecodeWarning(path, file, size); warning != "" {
		warnings = append(warnings, warning)
	}
	for _, warning := range warnings {
		fmt.Fprintf(stderr, "Warning: %s\n", warning)
	}
	return nil
}

// promotionalImageSide is the documented width and height of a promotional
// image: https://developer.apple.com/help/app-store-connect/reference/in-app-purchase-information
const promotionalImageSide = 1024

// WarnPromotionalImageSize warns when the image of an in-app purchase or
// subscription version does not have the documented size, which usually means
// that it was meant as the App Review screenshot of reviewCommand.
func (d *Deps) WarnPromotionalImageSize(path string, file io.ReaderAt, size int64, reviewCommand string) {
	cfg, _, err := image.DecodeConfig(io.NewSectionReader(file, 0, size))
	if err != nil || (cfg.Width == promotionalImageSide && cfg.Height == promotionalImageSide) {
		return
	}
	fmt.Fprintf(d.IO.ErrOut, "Warning: %q is %dx%d pixels, but App Store Connect asks for a promotional image of 1024x1024 pixels; for the App Review screenshot use %s.\n", path, cfg.Width, cfg.Height, reviewCommand)
}

// ReviewScreenshotUsageError reports a review screenshot rejected before any
// request. It prints message as one "Error:" line on d's stderr and returns a
// usage error (exit 2) that does not wrap flag.ErrHelp, so the command's full
// usage page does not follow and bury the one actionable line. parameter names
// the flag that supplied the screenshot for diagnostics. Commands under a
// re-parented tree pass message through RewriteUsageMessage first.
func (d *Deps) ReviewScreenshotUsageError(parameter, message string) error {
	return reviewScreenshotUsageErrorTo(d.IO.ErrOut, parameter, message)
}

func reviewScreenshotUsageErrorTo(stderr io.Writer, parameter, message string) error {
	message = strings.TrimSpace(SanitizeTerminal(message))
	fmt.Fprintf(stderr, "Error: %s\n", message)
	return WithDiagnostic(WithJSONRecoveryHint(NewReportedUsageError(UsageErrorInvalidValue, message), reviewScreenshotFileHint), DiagnosticInvalidInput, parameter)
}

// RequireReviewScreenshotReplaceConfirm checks --replace and --confirm of a
// review screenshot upload.
func (d *Deps) RequireReviewScreenshotReplaceConfirm(replace, confirm bool) error {
	switch {
	case replace && !confirm:
		return d.RequiredFlag("--confirm")
	case confirm && !replace:
		return d.InvalidUsageError("--confirm only applies to --replace")
	}
	return nil
}

// CheckReviewScreenshotReplacement refuses, before the existing review
// screenshot is deleted, a file that App Store Connect would refuse after the
// upload because of its transparent pixels.
func CheckReviewScreenshotReplacement(file io.ReaderAt, size int64) error {
	if !asc.ReviewScreenshotHasTranslucentPixels(file, size) {
		return nil
	}
	err := NewValidationError(errors.New("--file has transparent pixels, and App Store Connect refuses such a review screenshot; the existing review screenshot was not deleted and nothing was changed"))
	const hint = "Flatten the picture onto an opaque background, re-export it, and run the same command again."
	return WithRecoveryHints(WithDiagnostic(err, DiagnosticInvalidInput, "--file"), hint, hint)
}

// AfterDeletedReviewScreenshot says, after a failed replacement, that the old
// review screenshot is gone: on stderr and in the JSON recovery hint.
func (d *Deps) AfterDeletedReviewScreenshot(screenshotID string, err error) error {
	fmt.Fprintf(d.IO.ErrOut, "Note: the previous review screenshot %q was deleted. When the cause is fixed, the same command uploads the file.\n", screenshotID)
	var hint JSONHint = "The previous review screenshot was already deleted. When the cause is fixed, the same command uploads the file."
	if carried := CarriedJSONHint(err); carried != "" {
		hint += " " + carried
	}
	return WithJSONRecoveryHint(err, hint)
}

const reviewScreenshotFileHint = "App Store Connect accepts review screenshots only as PNG or JPEG data in a file named .png, .jpg, or .jpeg, at a screenshot size the app supports. Re-export or resize the image as the error message says, then retry."

// ReviewScreenshotDeliveryError reports a review screenshot that App Store
// Connect rejected after upload as invalid --file input. The failed screenshot
// stays attached and blocks a new upload, so the message names the delete
// command of group.
func ReviewScreenshotDeliveryError(group, screenshotID string, details []asc.StateDetail) error {
	parts := make([]string, 0, len(details))
	for _, detail := range details {
		code := strings.TrimSpace(detail.Code)
		description := strings.TrimSpace(detail.Description)
		switch {
		case code != "" && description != "":
			parts = append(parts, fmt.Sprintf("%s (%s)", code, description))
		case code != "":
			parts = append(parts, code)
		case description != "":
			parts = append(parts, description)
		}
	}
	reason := strings.Join(parts, ", ")
	if reason == "" {
		reason = "unknown error"
	}
	quotedID, ok := ShellQuote(screenshotID)
	if !ok {
		quotedID = "SCREENSHOT_ID"
	}
	message := fmt.Sprintf("screenshot %s delivery failed: %s; run %s delete --screenshot-id %s --confirm, then upload a corrected file", screenshotID, reason, group, quotedID)
	failure := reviewScreenshotDeliveryFailure{err: errors.New(SanitizeTerminal(message)), details: details}
	return WithDiagnostic(NewValidationError(failure), DiagnosticInvalidInput, "--file")
}

type reviewScreenshotDeliveryFailure struct {
	err     error
	details []asc.StateDetail
}

func (e reviewScreenshotDeliveryFailure) Error() string { return e.err.Error() }

func (e reviewScreenshotDeliveryFailure) Unwrap() error { return e.err }

// ExplainTranslucentReviewScreenshot adds the likely cause to a review
// screenshot delivery failure: App Store Connect reports a screenshot with
// transparent pixels as IMAGE_INCORRECT_DIMENSIONS even at a supported size.
// err is returned unchanged unless the uploaded file has transparent pixels.
func ExplainTranslucentReviewScreenshot(err error, file io.ReaderAt, size int64) error {
	failure, ok := errors.AsType[reviewScreenshotDeliveryFailure](err)
	if !ok {
		return err
	}
	incorrectDimensions := false
	for _, detail := range failure.details {
		incorrectDimensions = incorrectDimensions || strings.EqualFold(strings.TrimSpace(detail.Code), "IMAGE_INCORRECT_DIMENSIONS")
	}
	if !incorrectDimensions || !asc.ReviewScreenshotHasTranslucentPixels(file, size) {
		return err
	}
	return &HintedError{Err: err, Hint: "The file has transparent pixels, which App Store Connect reports as IMAGE_INCORRECT_DIMENSIONS even at a supported size. Flatten it onto an opaque background and re-export it, then delete the failed screenshot and upload again."}
}
