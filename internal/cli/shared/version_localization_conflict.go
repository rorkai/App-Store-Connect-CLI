package shared

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// LocalizationEditableVersionStates are the appVersionState values in which
// App Store Connect accepts edits to a version's description, keywords,
// whatsNew, supportUrl and marketingUrl.
var LocalizationEditableVersionStates = []string{
	"PREPARE_FOR_SUBMISSION",
	"DEVELOPER_REJECTED",
	"REJECTED",
	"METADATA_REJECTED",
	"INVALID_BINARY",
}

// IsLocalizationStateConflict reports whether App Store Connect refused a
// localization write with a 409 for the state of the version or app info.
func IsLocalizationStateConflict(err error) bool {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr == nil || apiErr.StatusCode != http.StatusConflict {
		return false
	}
	return strings.HasPrefix(apiErr.Code, "STATE_ERROR") || strings.Contains(apiErr.Code, "INVALID_STATE")
}

// AppNameTakenCode is Apple's 409 code for an app name that an app on another
// developer account already uses.
const AppNameTakenCode = "ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE.DIFFERENT_ACCOUNT"

// IsAppNameTaken reports whether App Store Connect refused an app info
// localization write because another account's app uses the name.
func IsAppNameTaken(err error) bool {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	return ok && apiErr != nil && slices.Contains(apiErr.AllCodes, AppNameTakenCode)
}

// LocalizationVersion is an App Store version as a version-localization
// conflict explanation names it.
type LocalizationVersion struct {
	ID, VersionString, Platform, State string
}

// NotEditableVersionLocalizationFacts explains App Store Connect's 409 on a
// version localization write when the owning version, current, is not
// editable, using the app's versions on the same platform, newest first. retry
// gives the next step on an editable version for the calling command. It
// reports false when current is editable, since its state does not explain
// the refusal.
func NotEditableVersionLocalizationFacts(appID string, current LocalizationVersion, rows []LocalizationVersion, retry func(editable LocalizationVersion) (string, JSONHint)) (string, JSONHint, bool) {
	if slices.Contains(LocalizationEditableVersionStates, current.State) {
		return "", "", false
	}
	line := fmt.Sprintf("Version %s (%s, id %s) is %s. App Store Connect edits description, keywords, whatsNew, supportUrl and marketingUrl only while a version is %s; promotionalText can change in any state.",
		current.VersionString, current.Platform, current.ID, current.State, strings.Join(LocalizationEditableVersionStates, ", "))
	var hint JSONHint = "The version is not editable. Inspect the app's current versions with asc versions list --app APP_ID --platform PLATFORM."
	if editable := slices.IndexFunc(rows, func(row LocalizationVersion) bool {
		return slices.Contains(LocalizationEditableVersionStates, row.State)
	}); editable >= 0 {
		retryLine, retryHint := retry(rows[editable])
		return line + "\n" + retryLine, hint + " " + retryHint, true
	}
	if inFlight := InFlightVersionLine(appID, current.Platform, rows); inFlight != "" {
		return line + "\n" + inFlight, hint, true
	}
	line += fmt.Sprintf("\nNo %s version is editable: create the next one with `asc versions create --app %q --version NEXT_VERSION --platform %s`, then retry on it.", current.Platform, appID, current.Platform)
	return line, hint, true
}

// InFlightVersionLine names the newest version in rows that is not live yet,
// since App Store Connect creates no new version on its platform until that
// one is released or leaves review. It returns "" when no version blocks a
// new one.
func InFlightVersionLine(appID, platform string, rows []LocalizationVersion) string {
	for _, row := range rows {
		if guidance, ok := InFlightAppStoreVersionGuidance(appID, row.ID, row.VersionString, row.State); ok {
			return fmt.Sprintf("No %s version is editable, and App Store Connect refuses a new %s version until version %s is released or leaves review. %s", platform, platform, row.VersionString, guidance)
		}
	}
	return ""
}

// AppLocalizationVersions lists the app's versions on one platform, newest
// first as App Store Connect returns them.
func AppLocalizationVersions(ctx context.Context, client *asc.Client, appID, platform string) ([]LocalizationVersion, error) {
	opts := []asc.AppStoreVersionsOption{asc.Limit[asc.AppStoreVersionsOption](200)}
	if platform != "" {
		opts = append(opts, asc.WithAppStoreVersionsPlatforms([]string{platform}))
	}
	versions, err := client.GetAppStoreVersions(ctx, appID, opts...)
	if err != nil {
		return nil, err
	}
	return LocalizationVersionsFrom(versions), nil
}

// LocalizationVersionsFrom lists the versions of an App Store versions page.
func LocalizationVersionsFrom(versions *asc.AppStoreVersionsResponse) []LocalizationVersion {
	rows := make([]LocalizationVersion, 0, len(versions.Data))
	for _, version := range versions.Data {
		rows = append(rows, LocalizationVersion{
			ID:            strings.TrimSpace(version.ID),
			VersionString: version.Attributes.VersionString,
			Platform:      string(version.Attributes.Platform),
			State:         LocalizationVersionState(version.Attributes),
		})
	}
	return rows
}

// LocalizationVersionState prefers appVersionState, which replaces the
// deprecated appStoreState.
func LocalizationVersionState(attrs asc.AppStoreVersionAttributes) string {
	if state := strings.TrimSpace(attrs.AppVersionState); state != "" {
		return state
	}
	return strings.TrimSpace(attrs.AppStoreState)
}
