package reviews

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const reviewAttachmentSelectorHelp = `Select the review detail with --review-detail, or let the command look it up
from --version-id, or from --app with --version (and --platform for a platform
other than IOS). Selectors given together must belong together.`

// reviewAttachmentTarget holds the flags that name the review detail whose
// attachments a command reads or changes.
type reviewAttachmentTarget struct {
	fs                                            *flag.FlagSet
	detailID, versionID, appID, version, platform *string
	// app is what validate found, so a later change of the configuration cannot
	// point resolve at another app.
	app shared.AppSelector
}

func bindReviewAttachmentTarget(fs *flag.FlagSet) *reviewAttachmentTarget {
	return &reviewAttachmentTarget{
		fs:        fs,
		detailID:  shared.BindResourceIDFlag(fs, "review-detail", "appStoreReviewDetails", "App Store review detail ID"),
		versionID: shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID: use that version's review detail"),
		appID:     fs.String("app", "", "App Store Connect app ID, bundle ID, or exact name (or ASC_APP_ID): used with --version, or requires the other selectors to be this app's"),
		version:   fs.String("version", "", "App Store version string: use that version's review detail (with --app)"),
		platform:  fs.String("platform", "IOS", "Platform for --version: IOS, MAC_OS, TV_OS, VISION_OS"),
	}
}

func (t *reviewAttachmentTarget) validate(d *shared.Deps) error {
	version := strings.TrimSpace(*t.version)
	if strings.TrimSpace(*t.detailID+*t.versionID+version) == "" {
		return d.RequiredFlagError("--review-detail", "--review-detail is required; or pass --version-id, or --app with --version")
	}
	if err := d.RejectBlankFlags(t.fs, "review-detail", "version-id", "app", "version", "platform"); err != nil {
		return err
	}
	t.app = d.ResolveAppSelector(*t.appID)
	if version != "" && strings.TrimSpace(*t.versionID) != "" {
		return shared.WithDiagnostic(d.InvalidUsageError("--version and --version-id are mutually exclusive"), shared.DiagnosticConflictingInput, "--version")
	}
	if version == "" {
		if shared.FlagProvided(t.fs, "platform") {
			return shared.WithDiagnostic(d.InvalidUsageError("--platform requires --version"), shared.DiagnosticConflictingInput, "--platform")
		}
		return nil
	}
	if t.app.Value == "" {
		return d.RequiredFlagError("--app", "--app is required with --version (or set ASC_APP_ID)")
	}
	if _, err := shared.NormalizeAppStoreVersionPlatform(*t.platform); err != nil {
		return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--platform")
	}
	return nil
}

// resolve returns the ID of the selected review detail after checking that
// every selector given belongs to it. A configured app is only checked against
// a version, so a standalone --review-detail keeps working beside it. Redirected
// reads are refused, so another version's detail cannot stand in.
func (t *reviewAttachmentTarget) resolve(ctx context.Context, client *asc.Client, command string) (string, error) {
	detailID, versionID := strings.TrimSpace(*t.detailID), strings.TrimSpace(*t.versionID)
	app := t.app
	ctx = asc.WithNoRedirectReads(ctx)
	if version := strings.TrimSpace(*t.version); version != "" {
		appID, err := shared.ResolveScopedAppID(ctx, client, app)
		if err != nil {
			return "", fmt.Errorf("%s: %w", command, err)
		}
		platform, err := shared.NormalizeAppStoreVersionPlatform(*t.platform)
		if err != nil {
			return "", fmt.Errorf("%s: %w", command, err)
		}
		if versionID, err = shared.ResolveAppStoreVersionID(ctx, client, appID, version, platform); err != nil {
			return "", fmt.Errorf("%s: %w", command, err)
		}
		app = shared.AppSelector{}
	}
	if detailID != "" {
		if app.Source == shared.AppSelectorFromConfiguration && versionID == "" {
			app = shared.AppSelector{}
		}
		return detailID, verifyReviewDetailsDetailOwner(ctx, client, app, detailID, versionID, command)
	}
	if err := verifyReviewDetailsVersionOwner(ctx, client, app, versionID, command); err != nil {
		return "", err
	}
	resp, err := client.GetAppStoreReviewDetailForVersion(ctx, versionID)
	if err != nil && !asc.IsNotFound(err) {
		return "", fmt.Errorf("%s: failed to read the review detail of version %q: %w", command, versionID, err)
	}
	if err != nil || resp == nil || strings.TrimSpace(resp.Data.ID) == "" {
		return "", fmt.Errorf("%s: no review detail found for version %q, so it cannot hold an attachment; check it with `asc review details-get --version-id %s`: %w", command, versionID, versionID, asc.ErrNotFound)
	}
	return strings.TrimSpace(resp.Data.ID), nil
}
