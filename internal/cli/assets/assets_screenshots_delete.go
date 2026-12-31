package assets

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/localizations"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const screenshotDeleteNotFoundHint = "Find and verify the screenshot in its original device set. For App Store version localizations: " + screenshotSetInspectionRecovery +
	" For custom product pages use asc product-pages custom-pages localizations screenshot-sets list --localization-id LOCALIZATION_ID --include-screenshots --paginate." +
	" For experiment treatments use asc product-pages experiments treatments localizations screenshot-sets list --localization-id LOCALIZATION_ID --include-screenshots --paginate." +
	" Verify the screenshot ID from the matching set before retrying. Direct set results use data[].id. Localization listings with screenshots use sets[].screenshots[].id."

type screenshotDeleteNotFoundError struct{ error }

func (e screenshotDeleteNotFoundError) Unwrap() error { return e.error }

// ScreenshotDeleteRecoveryHint returns safe guidance for a missing screenshot placement.
func ScreenshotDeleteRecoveryHint(err error) string {
	if _, ok := errors.AsType[screenshotDeleteNotFoundError](err); ok {
		return screenshotDeleteNotFoundHint
	}
	return ""
}

// NewAssetsScreenshotsDeleteCommand returns the screenshot delete subcommand.
func NewAssetsScreenshotsDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("delete", flag.ExitOnError)
	id := shared.BindResourceIDListFlag(fs, "id", "appScreenshots", "Screenshot ID, or several comma-separated IDs")
	confirm := fs.Bool("confirm", false, "Confirm deletion")
	pruneLibrary := fs.Bool("prune-library", false, "Also delete the Asset Library image with the screenshot's ID when nothing else places it (requires --confirm)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "delete",
		ShortUsage: "asc screenshots delete --id \"SCREENSHOT_ID[,SCREENSHOT_ID...]\" --confirm [--prune-library]",
		ShortHelp:  "Delete one or more screenshots by ID.",
		LongHelp: `Delete one or more screenshots by ID.

With several comma-separated IDs every ID is tried, also after one fails. JSON
output then has total, deleted and failed counts and a results array with one
entry per ID, and the command exits non-zero if any ID failed.

Deleting the last screenshot in a set leaves the empty set behind, which
asc validate and asc review doctor report as screenshots.required.set_nonempty.
To remove the set itself, for example so App Store Connect uses a larger
display size's screenshots instead, run:
  asc localizations screenshot-sets delete --id "SET_ID" --confirm

Deleting a screenshot removes it from its screenshot set, but App Store Connect
keeps the Asset Library image it was uploaded as, under the same ID. Add
--prune-library to delete that image too. The image is deleted only when Apple
lists no placement for it; otherwise it is kept and reported as "kept". Right
after the delete, the listed placement can be the one just removed, so rerun
the check later with asc asset-library placements list --image-id SCREENSHOT_ID.
A screenshot with no matching library image is reported as "absent". If the
placement check gives no clear answer the image is kept and reported as
"checkFailed"; if the image delete fails it is reported as "deleteFailed".
Both print the receipt with the error and exit non-zero.

Examples:
  asc screenshots delete --id "SCREENSHOT_ID" --confirm
  asc screenshots delete --id "SCREENSHOT_ID" --confirm --prune-library
  asc screenshots delete --id "FIRST_ID,SECOND_ID" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			screenshotID := strings.TrimSpace(*id)
			if screenshotID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --id is required")
				return shared.MissingRequiredUsageError("--id")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("screenshots delete: %w", err)
			}

			ids := shared.SplitUniqueCSV(screenshotID)
			if len(ids) > 1 {
				return deleteScreenshots(ctx, d, client, ids, *pruneLibrary, output)
			}
			screenshotID = ids[0]
			libraryImage, err := deleteScreenshot(ctx, d, client, screenshotID, *pruneLibrary, true)
			if err != nil && libraryImage == nil {
				return fmt.Errorf("screenshots delete: %w", err)
			}
			if libraryImage == nil {
				return d.PrintOutput(&asc.AssetDeleteResult{ID: screenshotID, Deleted: true}, *output.Output, *output.Pretty)
			}
			// The screenshot is gone either way, so the receipt still goes to
			// stdout and names the step that failed; the command exits non-zero.
			printErr := d.PrintOutput(&asc.ScreenshotDeleteResult{ID: screenshotID, Deleted: true, LibraryImage: libraryImage}, *output.Output, *output.Pretty)
			if err == nil {
				return printErr
			}
			err = fmt.Errorf("screenshots delete: %w", err)
			if printErr != nil {
				return errors.Join(err, printErr)
			}
			return shared.NewReportedError(err)
		},
	}
}

// deleteScreenshots deletes every ID in turn and goes on after a failure. The
// receipt has one entry per ID; the error covers every ID that failed.
func deleteScreenshots(ctx context.Context, d *shared.Deps, client *asc.Client, ids []string, pruneLibrary bool, output shared.OutputFlags) error {
	result := &asc.ScreenshotsDeleteResult{Total: len(ids)}
	var failures []error
	explained := false
	for _, id := range ids {
		var libraryImage *asc.ScreenshotLibraryImageResult
		err := ctx.Err()
		if err != nil {
			err = fmt.Errorf("not attempted: %w", err)
		} else {
			libraryImage, err = deleteScreenshot(ctx, d, client, id, pruneLibrary, !explained)
		}
		item := asc.ScreenshotDeleteItem{ScreenshotDeleteResult: asc.ScreenshotDeleteResult{ID: id, Deleted: err == nil || libraryImage != nil, LibraryImage: libraryImage}}
		if item.Deleted {
			result.Deleted++
		} else {
			item.Error = err.Error()
			result.Failed++
		}
		if err != nil {
			explained = explained || errors.Is(err, asc.ErrConflict)
			failures = append(failures, fmt.Errorf("screenshot %s: %w", id, err))
		}
		result.Results = append(result.Results, item)
	}
	printErr := d.PrintOutput(result, *output.Output, *output.Pretty)
	if len(failures) == 0 {
		return printErr
	}
	if printErr != nil {
		return fmt.Errorf("screenshots delete: %w", errors.Join(append(failures, printErr)...))
	}
	err := failures[0]
	if len(failures) > 1 {
		// Every failure is printed; the first one sets the exit code.
		_ = localeUploadFailure(d, "screenshots delete", failures)
		err = shared.NewStderrReportedError(err)
	}
	pruneFailed := result.Failed < len(failures)
	switch {
	case pruneFailed && result.Failed > 0:
		err = shared.WithJSONRecoveryHint(err, screenshotsDeleteRetryHint+" "+screenshotsDeletePruneHint)
	case pruneFailed:
		err = shared.WithJSONRecoveryHint(err, screenshotsDeletePruneHint)
	case len(failures) > 1:
		err = shared.WithJSONRecoveryHint(err, screenshotsDeleteRetryHint)
	}
	return shared.NewReportedError(fmt.Errorf("screenshots delete: %w", err))
}

const (
	screenshotsDeleteRetryHint shared.JSONHint = "Read results in the receipt: an entry with deleted false has an error and its screenshot may still exist. Find those screenshots with asc screenshots list, fix the cause, and rerun with only their IDs."
	screenshotsDeletePruneHint shared.JSONHint = "Where results[].libraryImage has an error, the screenshot was deleted but its Asset Library image may still exist: check it with asc asset-library placements list --image-id IMAGE_ID --paginate, and delete the image only if no placement is listed."
)

// deleteScreenshot deletes one screenshot and, with pruneLibrary, the unplaced
// Asset Library image it leaves behind. A non-nil image result means that the
// screenshot itself was deleted, also when an error is returned.
func deleteScreenshot(ctx context.Context, d *shared.Deps, client *asc.Client, screenshotID string, pruneLibrary, explainConflict bool) (*asc.ScreenshotLibraryImageResult, error) {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	if err := client.DeleteAppScreenshot(requestCtx, screenshotID); err != nil {
		if asc.IsNotFound(err) {
			err = &shared.HintedError{Err: screenshotDeleteNotFoundError{err}, Hint: screenshotDeleteNotFoundHint}
		} else if explainConflict && errors.Is(err, asc.ErrConflict) {
			err = withScreenshotOwnerVersionFacts(ctx, d, client, screenshotID, err)
		}
		return nil, err
	}
	if !pruneLibrary {
		return nil, nil
	}
	// The prune gets its own timeout so a slow screenshot delete
	// does not leave it too little time.
	pruneCtx, pruneCancel := d.Timeout(ctx)
	defer pruneCancel()
	state, err := pruneScreenshotLibraryImage(pruneCtx, client, screenshotID)
	image := &asc.ScreenshotLibraryImageResult{ID: screenshotID, State: state}
	if err == nil {
		return image, nil
	}
	var deleteErr *libraryImageDeleteError
	var pruneErr error
	var recovery shared.JSONHint = "The screenshot was deleted. Use libraryImage.id from the receipt to verify the intended image and inspect its placements with asc asset-library placements list --image-id IMAGE_ID --paginate."
	if errors.As(err, &deleteErr) {
		image.State = screenshotLibraryImageDeleteFailed
		recovery += " Only after confirming the image is unplaced, retry that step with asc asset-library images delete --id IMAGE_ID --confirm."
		image.Error = deleteErr.err.Error()
		pruneErr = fmt.Errorf("screenshot %s was deleted, but deleting its unplaced Asset Library image failed: %w; to retry, run asc asset-library images delete --id %q --confirm", screenshotID, deleteErr.err, screenshotID)
	} else {
		image.State = screenshotLibraryImageCheckFailed
		image.Error = err.Error()
		pruneErr = fmt.Errorf("screenshot %s was deleted; its Asset Library image was kept because asc could not confirm that nothing places it: %w; check with asc asset-library placements list --image-id %q and delete the image only if no placement is listed", screenshotID, err, screenshotID)
	}
	return image, shared.WithJSONRecoveryHint(pruneErr, recovery)
}

const screenshotVersionNotEditableHint shared.JSONHint = "The screenshot's App Store version is not editable. A version created with --copy-metadata-from has its own localizations and screenshots with different IDs. Find the editable version with asc versions list --app APP_ID, then list its screenshots with asc screenshots list --version VERSION_ID."

const screenshotVersionCreateNextHint shared.JSONHint = "The screenshot's App Store version is not editable and no version on its platform is editable, so create the next one with asc versions create --app APP_ID --version NEXT_VERSION --platform PLATFORM --copy-metadata-from VERSION, then list its screenshots with asc screenshots list --version VERSION_ID."

const screenshotVersionInFlightHint shared.JSONHint = "The screenshot's App Store version is not editable, no version on its platform is editable, and App Store Connect creates no new version there until the version in progress is released or leaves review. Find that version and its state with asc versions list --app APP_ID --platform PLATFORM, then see its next step with asc review status --app APP_ID --version-id VERSION_ID."

// withScreenshotOwnerVersionFacts names the App Store version that owns a
// screenshot when App Store Connect refuses to change it. The reads are best
// effort; when one fails, err is returned unchanged.
func withScreenshotOwnerVersionFacts(ctx context.Context, d *shared.Deps, client *asc.Client, screenshotID string, err error) error {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	setID := screenshotRelatedID(requestCtx, client, "/v1/appScreenshots/", screenshotID, "appScreenshotSet")
	if setID == "" {
		return err
	}
	localizationID := screenshotRelatedID(requestCtx, client, "/v1/appScreenshotSets/", setID, "appStoreVersionLocalization")
	if localizationID == "" {
		return err
	}
	return withScreenshotVersionFacts(requestCtx, client, "Screenshot "+screenshotID, localizationID, err)
}

// withScreenshotVersionFacts names the App Store version that owns
// localizationID when that version is not editable, and the localization to
// use instead.
func withScreenshotVersionFacts(ctx context.Context, client *asc.Client, subject, localizationID string, err error) error {
	owner, ok := localizations.NotEditableVersionLocalizationOwner(ctx, client, localizationID)
	if !ok {
		return err
	}
	line := fmt.Sprintf("%s belongs to version %s (%s, id %s), which is %s, and App Store Connect changes screenshots only on an editable version. A version created with --copy-metadata-from has its own localizations and screenshots with different IDs.",
		subject, owner.VersionString, owner.Platform, owner.VersionID, owner.State)
	hint := screenshotVersionNotEditableHint
	switch {
	case owner.EditableLocalizationID != "":
		line += fmt.Sprintf("\nVersion %s (%s) is editable: use its %s localization, listed with `asc screenshots list --version-localization %q`.", owner.EditableVersionString, owner.EditableState, owner.Locale, owner.EditableLocalizationID)
	case owner.EditableVersionID != "":
		line += fmt.Sprintf("\nVersion %s (%s) is editable: list its screenshots with `asc screenshots list --version %q`.", owner.EditableVersionString, owner.EditableState, owner.EditableVersionID)
	case owner.InFlight != "":
		line += "\n" + owner.InFlight
		hint = screenshotVersionInFlightHint
	default:
		hint = screenshotVersionCreateNextHint
		line += fmt.Sprintf("\nNo %s version is editable: create the next one with `asc versions create --app %q --version NEXT_VERSION --platform %s --copy-metadata-from %q`.", owner.Platform, owner.AppID, owner.Platform, owner.VersionString)
	}
	return shared.WithRecoveryHints(err, line, hint)
}

// screenshotRelatedID reads the ID of a to-one relationship, or "" when the
// read fails or the relationship is empty.
func screenshotRelatedID(ctx context.Context, client *asc.Client, pathPrefix, id, relationship string) string {
	body, err := client.RawRequestWithQuery(ctx, "GET", pathPrefix+url.PathEscape(id), url.Values{"include": {relationship}}, nil)
	if err != nil {
		return ""
	}
	var response struct {
		Data struct {
			Relationships map[string]struct {
				Data json.RawMessage `json:"data"`
			} `json:"relationships"`
		} `json:"data"`
	}
	// Other relationships of the resource can hold arrays.
	var related struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(body, &response) != nil || json.Unmarshal(response.Data.Relationships[relationship].Data, &related) != nil {
		return ""
	}
	return strings.TrimSpace(related.ID)
}

// Screenshot library image outcomes of --prune-library.
const (
	screenshotLibraryImageDeleted = "deleted"
	screenshotLibraryImageKept    = "kept"
	screenshotLibraryImageAbsent  = "absent"
	// The image was not deleted: the placement check could not confirm that
	// nothing places it.
	screenshotLibraryImageCheckFailed = "checkFailed"
	// The placement check found none, but the image DELETE failed.
	screenshotLibraryImageDeleteFailed = "deleteFailed"
)

// libraryImageDeleteError marks a failure of the image DELETE itself, after
// the checks found no placement.
type libraryImageDeleteError struct{ err error }

func (e *libraryImageDeleteError) Error() string { return e.err.Error() }

// pruneScreenshotLibraryImage deletes the Asset Library image that shares a
// deleted screenshot's ID, unless a placement still uses it. It deletes only
// on a clear answer: the image read must name this image, and the placements
// response must carry a data list. Anything else keeps the image.
func pruneScreenshotLibraryImage(ctx context.Context, client *asc.Client, imageID string) (string, error) {
	path := "/v1/appAssetLibraryImages/" + url.PathEscape(imageID)
	// Placements of an unknown image ID come back as an empty list, so the
	// image itself is read first to tell an absent image from an unplaced one.
	raw, err := client.RawRequest(ctx, "GET", path, nil)
	if asc.IsNotFound(err) {
		return screenshotLibraryImageAbsent, nil
	}
	if err != nil {
		return "", fmt.Errorf("read it: %w", err)
	}
	var image struct {
		Data *struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &image); err != nil {
		return "", fmt.Errorf("parse it: %w", err)
	}
	if image.Data == nil || image.Data.Type != "appAssetLibraryImages" || image.Data.ID != imageID {
		return "", fmt.Errorf("the image read did not return appAssetLibraryImages %s", imageID)
	}

	raw, err = client.RawRequestWithQuery(ctx, "GET", path+"/placements", url.Values{"limit": {"1"}}, nil)
	if err != nil {
		return "", fmt.Errorf("list its placements: %w", err)
	}
	var placements struct {
		Data *[]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &placements); err != nil {
		return "", fmt.Errorf("parse its placements: %w", err)
	}
	if placements.Data == nil {
		return "", fmt.Errorf("the placements response has no data list")
	}
	if len(*placements.Data) > 0 {
		return screenshotLibraryImageKept, nil
	}
	if _, err := client.RawRequest(ctx, "DELETE", path, nil); err != nil {
		return "", &libraryImageDeleteError{err: err}
	}
	return screenshotLibraryImageDeleted, nil
}
