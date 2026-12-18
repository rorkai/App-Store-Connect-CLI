package localizations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// localizationEditableVersionStates are the appVersionState values in which
// App Store Connect accepts edits to a version's description, keywords,
// whatsNew, supportUrl and marketingUrl.
var localizationEditableVersionStates = []string{
	"PREPARE_FOR_SUBMISSION",
	"DEVELOPER_REJECTED",
	"REJECTED",
	"METADATA_REJECTED",
	"INVALID_BINARY",
}

// localizationReleasedVersionStates are the states of a version that has
// been on the App Store. An app with none of them has never been released,
// and App Store Connect takes What's New only for updates.
var localizationReleasedVersionStates = []string{
	"READY_FOR_DISTRIBUTION",
	"READY_FOR_SALE",
	"REPLACED_WITH_NEW_VERSION",
	"REMOVED_FROM_SALE",
	"DEVELOPER_REMOVED_FROM_SALE",
	"PREORDER_READY_FOR_SALE",
}

type localizationVersionRow struct {
	id, versionString, platform, state string
}

// localizationEditableAppInfoStates are the appInfo state values in which
// App Store Connect accepts edits to name, subtitle, privacyPolicyUrl,
// privacyChoicesUrl, and privacyPolicyText.
var localizationEditableAppInfoStates = []string{
	"PREPARE_FOR_SUBMISSION",
	"DEVELOPER_REJECTED",
	"REJECTED",
}

func isLocalizationStateConflict(err error) bool {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr == nil || apiErr.StatusCode != http.StatusConflict {
		return false
	}
	return strings.HasPrefix(apiErr.Code, "STATE_ERROR") || strings.Contains(apiErr.Code, "INVALID_STATE")
}

// withVersionLocalizationConflictFacts adds what App Store Connect's 409 on
// PATCH /v1/appStoreVersionLocalizations/{id} does not say: the state of the
// version the localization belongs to, and which version the fields can be
// edited on instead. The reads are best effort; when one fails, patchErr is
// returned unchanged.
func withVersionLocalizationConflictFacts(ctx context.Context, d *shared.Deps, client *asc.Client, localizationID, versionID, locale string, fields []string, patchErr error) error {
	if !isLocalizationStateConflict(patchErr) {
		return patchErr
	}
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	if versionID == "" {
		id, err := localizationVersionID(requestCtx, client, localizationID)
		if err != nil || id == "" {
			return patchErr
		}
		versionID = id
	}
	current, appID, rows, err := versionAndAppVersions(requestCtx, client, versionID)
	if err != nil {
		return patchErr
	}

	if slices.Contains(localizationEditableVersionStates, current.state) {
		if !slices.Contains(fields, "whatsNew") || slices.ContainsFunc(rows, func(row localizationVersionRow) bool {
			return slices.Contains(localizationReleasedVersionStates, row.state)
		}) {
			return patchErr
		}
		return shared.WithRecoveryHints(patchErr, fmt.Sprintf("Version %s (%s) is %s, but the app has no released version on %s yet, and App Store Connect takes whatsNew only for an update to a released app. Retry without --whats-new.",
			current.versionString, current.platform, current.state, current.platform), "App Store Connect accepts what’s new text only for an update to a released app. Retry the first release without --whats-new.")
	}

	line := fmt.Sprintf("Version %s (%s, id %s) is %s. App Store Connect edits description, keywords, whatsNew, supportUrl and marketingUrl only while a version is %s; promotionalText can change in any state.",
		current.versionString, current.platform, current.id, current.state, strings.Join(localizationEditableVersionStates, ", "))
	editable := slices.IndexFunc(rows, func(row localizationVersionRow) bool {
		return slices.Contains(localizationEditableVersionStates, row.state)
	})
	var hint shared.JSONHint = "The version is not editable. Inspect the app's current versions with asc versions list --app APP_ID --platform PLATFORM."
	if editable >= 0 {
		row := rows[editable]
		localeFlag := "--locale LOCALE"
		if locale != "" {
			localeFlag = fmt.Sprintf("--locale %q", locale)
		}
		hint += " Choose the editable version and retry with --version VERSION_ID --locale LOCALE."
		line += fmt.Sprintf("\nVersion %s (%s) is editable: retry with --version %q %s.", row.versionString, row.state, row.id, localeFlag)
	} else if inFlight := inFlightVersionLine(appID, current.platform, rows); inFlight != "" {
		line += "\n" + inFlight
	} else {
		line += fmt.Sprintf("\nNo %s version is editable: create the next one with `asc versions create --app %q --version NEXT_VERSION --platform %s`, then retry on it.", current.platform, appID, current.platform)
	}
	return shared.WithRecoveryHints(patchErr, line, hint)
}

// versionAndAppVersions reads a version, its app, and the app's versions on
// the same platform.
func versionAndAppVersions(ctx context.Context, client *asc.Client, versionID string) (localizationVersionRow, string, []localizationVersionRow, error) {
	version, err := client.GetAppStoreVersion(ctx, versionID, asc.WithAppStoreVersionInclude([]string{"app"}))
	if err != nil {
		return localizationVersionRow{}, "", nil, err
	}
	appID := relationshipID(version.Data.Relationships, "app")
	current := localizationVersionRow{
		id:            versionID,
		versionString: version.Data.Attributes.VersionString,
		platform:      string(version.Data.Attributes.Platform),
		state:         localizationVersionState(version.Data.Attributes),
	}
	if appID == "" || current.state == "" {
		return localizationVersionRow{}, "", nil, fmt.Errorf("version %s has no app or state", versionID)
	}
	rows, err := appVersionRows(ctx, client, appID, current.platform)
	return current, appID, rows, err
}

// inFlightVersionLine names the newest version in rows that is not live yet,
// since App Store Connect creates no new version on its platform until that
// one is released or leaves review. It returns "" when no version blocks a
// new one.
func inFlightVersionLine(appID, platform string, rows []localizationVersionRow) string {
	for _, row := range rows {
		if guidance, ok := shared.InFlightAppStoreVersionGuidance(appID, row.id, row.versionString, row.state); ok {
			return fmt.Sprintf("No %s version is editable, and App Store Connect refuses a new %s version until version %s is released or leaves review. %s", platform, platform, row.versionString, guidance)
		}
	}
	return ""
}

// VersionLocalizationOwner is the App Store version that owns a version
// localization, and the app's editable version on the same platform with its
// localization for the same locale. The Editable fields are empty when the
// app has no editable version or it lacks that locale. InFlight explains,
// when the app has no editable version, which version keeps App Store
// Connect from creating one.
type VersionLocalizationOwner struct {
	AppID, Locale                                           string
	VersionID, VersionString, Platform, State               string
	EditableVersionID, EditableVersionString, EditableState string
	EditableLocalizationID                                  string
	InFlight                                                string
}

// NotEditableVersionLocalizationOwner reads which version owns a version
// localization. It reports false when that version is editable, so its state
// does not explain a failure, or when a read fails.
func NotEditableVersionLocalizationOwner(ctx context.Context, client *asc.Client, localizationID string) (VersionLocalizationOwner, bool) {
	query := url.Values{"include": {"appStoreVersion"}, "fields[appStoreVersionLocalizations]": {"locale,appStoreVersion"}}
	body, err := client.RawRequestWithQuery(ctx, http.MethodGet, "/v1/appStoreVersionLocalizations/"+url.PathEscape(localizationID), query, nil)
	if err != nil {
		return VersionLocalizationOwner{}, false
	}
	var localization struct {
		Data struct {
			Attributes struct {
				Locale string `json:"locale"`
			} `json:"attributes"`
			Relationships json.RawMessage `json:"relationships"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &localization) != nil {
		return VersionLocalizationOwner{}, false
	}
	versionID := relationshipID(localization.Data.Relationships, "appStoreVersion")
	if versionID == "" {
		return VersionLocalizationOwner{}, false
	}
	current, appID, rows, err := versionAndAppVersions(ctx, client, versionID)
	if err != nil || slices.Contains(localizationEditableVersionStates, current.state) {
		return VersionLocalizationOwner{}, false
	}
	owner := VersionLocalizationOwner{
		AppID: appID, Locale: localization.Data.Attributes.Locale,
		VersionID: current.id, VersionString: current.versionString, Platform: current.platform, State: current.state,
	}
	editable := slices.IndexFunc(rows, func(row localizationVersionRow) bool {
		return slices.Contains(localizationEditableVersionStates, row.state)
	})
	if editable < 0 {
		owner.InFlight = inFlightVersionLine(owner.AppID, owner.Platform, rows)
		return owner, true
	}
	row := rows[editable]
	owner.EditableVersionID, owner.EditableVersionString, owner.EditableState = row.id, row.versionString, row.state
	if owner.Locale != "" {
		localizations, err := client.GetAppStoreVersionLocalizations(ctx, row.id, asc.WithAppStoreVersionLocalizationLocales([]string{owner.Locale}))
		if err == nil && len(localizations.Data) == 1 {
			owner.EditableLocalizationID = strings.TrimSpace(localizations.Data[0].ID)
		}
	}
	return owner, true
}

// withAppInfoLocalizationConflictFacts adds what App Store Connect's 409 on
// PATCH /v1/appInfoLocalizations/{id} omits: the state of the app info the
// localization belongs to, and any editable app info candidate on the app. An
// app info that is already editable does not explain the 409, so patchErr is
// returned unchanged.
func withAppInfoLocalizationConflictFacts(ctx context.Context, d *shared.Deps, client *asc.Client, localizationID, appInfoID, appID, locale string, patchErr error) error {
	if !isLocalizationStateConflict(patchErr) {
		return patchErr
	}
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	if appInfoID == "" {
		id, err := localizationRelatedID(requestCtx, client, "/v1/appInfoLocalizations/", "appInfoLocalizations", "appInfo", localizationID)
		if err != nil || id == "" {
			return patchErr
		}
		appInfoID = id
	}
	appInfo, err := client.GetAppInfo(requestCtx, appInfoID, asc.WithAppInfoInclude([]string{"app"}))
	if err != nil {
		return patchErr
	}
	ownerAppID, err := asc.AppInfoAppID(appInfo)
	if err != nil || ownerAppID == "" {
		ownerAppID = strings.TrimSpace(appID)
	}
	currentCandidates := asc.AppInfoCandidates([]asc.Resource[asc.AppInfoAttributes]{appInfo.Data})
	currentState := ""
	if len(currentCandidates) > 0 {
		currentState = currentCandidates[0].State
	}
	if ownerAppID == "" || currentState == "" || slices.Contains(localizationEditableAppInfoStates, currentState) {
		return patchErr
	}
	appInfos, err := client.GetAppInfos(requestCtx, ownerAppID, asc.Limit[asc.AppInfoOption](200))
	if err != nil {
		return patchErr
	}
	candidates := asc.AppInfoCandidates(appInfos.Data)
	line := fmt.Sprintf("App info %s is %s. App Store Connect edits app-info localizations only while an app info is %s.",
		appInfoID, currentState, strings.Join(localizationEditableAppInfoStates, ", "))
	editable := slices.IndexFunc(candidates, func(candidate asc.AppInfoCandidate) bool {
		return slices.Contains(localizationEditableAppInfoStates, candidate.State)
	})
	var hint shared.JSONHint
	if editable >= 0 {
		candidate := candidates[editable]
		localeFlag := "--locale LOCALE"
		if locale != "" {
			localeFlag = fmt.Sprintf("--locale %q", locale)
		}
		line += fmt.Sprintf("\nApp info %s (%s) is editable: retry with --type app-info --app %q --app-info %q %s.", candidate.ID, candidate.State, ownerAppID, candidate.ID, localeFlag)
		hint = "Inspect the app's app infos with asc apps info list --app APP_ID and retry with --type app-info --app APP_ID --app-info APP_INFO_ID --locale LOCALE."
	} else if inFlight, ok := asc.SoleNonLiveAppInfo(candidates); ok {
		line += fmt.Sprintf("\nNo app info for app %s is editable, and app info %s is %s: a version is in review or awaiting release, and App Store Connect refuses another version on its platform until it is released or leaves review. Inspect it with `asc versions list --app %q`.", ownerAppID, inFlight.ID, inFlight.State, ownerAppID)
		hint = "The app info is not editable while a version is in review or awaiting release. Inspect it with asc versions list --app APP_ID."
	} else {
		line += fmt.Sprintf("\nNo app info for app %s is editable: inspect candidates with `asc apps info list --app %q` or create a new editable version with `asc versions create --app %q --version NEXT_VERSION --platform PLATFORM` before retrying.", ownerAppID, ownerAppID, ownerAppID)
		hint = "The app info is not editable. Inspect candidates with asc apps info list --app APP_ID or create an editable version first."
	}
	return shared.WithRecoveryHints(patchErr, line, hint)
}

// localizationVersionState prefers appVersionState, which replaces the
// deprecated appStoreState.
func localizationVersionState(attrs asc.AppStoreVersionAttributes) string {
	if state := strings.TrimSpace(attrs.AppVersionState); state != "" {
		return state
	}
	return strings.TrimSpace(attrs.AppStoreState)
}

func localizationVersionID(ctx context.Context, client *asc.Client, localizationID string) (string, error) {
	return localizationRelatedID(ctx, client, "/v1/appStoreVersionLocalizations/", "appStoreVersionLocalizations", "appStoreVersion", localizationID)
}

func localizationRelatedID(ctx context.Context, client *asc.Client, pathPrefix, fieldsResource, relName, localizationID string) (string, error) {
	query := url.Values{}
	query.Set("include", relName)
	query.Set("fields["+fieldsResource+"]", relName)
	body, err := client.RawRequestWithQuery(ctx, http.MethodGet, pathPrefix+url.PathEscape(localizationID), query, nil)
	if err != nil {
		return "", err
	}
	var response struct {
		Data struct {
			Relationships json.RawMessage `json:"relationships"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return "", err
	}
	return relationshipID(response.Data.Relationships, relName), nil
}

func verifyVersionLocalizationOwner(ctx context.Context, d *shared.Deps, client *asc.Client, appID, localizationID string) error {
	appSelector := d.ResolveAppSelector(appID)
	if appSelector.Value == "" {
		return nil
	}
	ownerAppID, err := shared.ResolveScopedAppID(ctx, client, appSelector)
	if err != nil {
		return fmt.Errorf("resolve selected app: %w", err)
	}
	versionID, err := localizationVersionOwnershipID(ctx, client, localizationID)
	if err != nil {
		return fmt.Errorf("verify localization ownership: %w", err)
	}
	if _, err := shared.ResolveOwnedAppStoreVersionByID(ctx, client, ownerAppID, versionID, ""); err != nil {
		return fmt.Errorf("verify localization ownership: %w", err)
	}
	return nil
}

func localizationVersionOwnershipID(ctx context.Context, client *asc.Client, localizationID string) (string, error) {
	query := url.Values{}
	query.Set("include", "appStoreVersion")
	query.Set("fields[appStoreVersionLocalizations]", "appStoreVersion")
	body, err := client.RawRequestWithQuery(ctx, http.MethodGet, "/v1/appStoreVersionLocalizations/"+url.PathEscape(localizationID), query, nil)
	if err != nil {
		return "", err
	}
	var response struct {
		Data struct {
			Type          asc.ResourceType `json:"type"`
			ID            string           `json:"id"`
			Relationships json.RawMessage  `json:"relationships"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return "", err
	}
	return typedLocalizationVersionID(response.Data.Type, response.Data.ID, response.Data.Relationships, localizationID)
}

func typedLocalizationVersionID(resourceType asc.ResourceType, resourceID string, relationships json.RawMessage, expectedID string) (string, error) {
	if resourceType != asc.ResourceTypeAppStoreVersionLocalizations {
		return "", fmt.Errorf("expected resource type %q, got %q for localization %q", asc.ResourceTypeAppStoreVersionLocalizations, resourceType, expectedID)
	}
	if resourceID != strings.TrimSpace(expectedID) {
		return "", fmt.Errorf("expected localization %q, got %q", expectedID, resourceID)
	}
	return typedRelationshipID(relationships, "appStoreVersion", asc.ResourceTypeAppStoreVersions)
}

func typedRelationshipID(relationships json.RawMessage, name string, expectedType asc.ResourceType) (string, error) {
	var parsed map[string]struct {
		Data *struct {
			Type asc.ResourceType `json:"type"`
			ID   string           `json:"id"`
		} `json:"data"`
	}
	if len(relationships) == 0 {
		return "", fmt.Errorf("relationship %q is missing", name)
	}
	if err := json.Unmarshal(relationships, &parsed); err != nil {
		return "", err
	}
	rel, ok := parsed[name]
	if !ok || rel.Data == nil {
		return "", fmt.Errorf("relationship %q is missing", name)
	}
	if rel.Data.Type != expectedType {
		return "", fmt.Errorf("expected %s relationship type %q, got %q", name, expectedType, rel.Data.Type)
	}
	if strings.TrimSpace(rel.Data.ID) == "" {
		return "", fmt.Errorf("relationship %q has no ID", name)
	}
	return strings.TrimSpace(rel.Data.ID), nil
}

func relationshipID(relationships json.RawMessage, name string) string {
	var parsed map[string]struct {
		Data *struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if len(relationships) == 0 || json.Unmarshal(relationships, &parsed) != nil {
		return ""
	}
	if rel, ok := parsed[name]; ok && rel.Data != nil {
		return strings.TrimSpace(rel.Data.ID)
	}
	return ""
}

// appVersionRows lists the app's versions on one platform, newest first as
// App Store Connect returns them.
func appVersionRows(ctx context.Context, client *asc.Client, appID, platform string) ([]localizationVersionRow, error) {
	opts := []asc.AppStoreVersionsOption{asc.Limit[asc.AppStoreVersionsOption](200)}
	if platform != "" {
		opts = append(opts, asc.WithAppStoreVersionsPlatforms([]string{platform}))
	}
	versions, err := client.GetAppStoreVersions(ctx, appID, opts...)
	if err != nil {
		return nil, err
	}
	rows := make([]localizationVersionRow, 0, len(versions.Data))
	for _, version := range versions.Data {
		rows = append(rows, localizationVersionRow{
			id:            strings.TrimSpace(version.ID),
			versionString: version.Attributes.VersionString,
			platform:      string(version.Attributes.Platform),
			state:         localizationVersionState(version.Attributes),
		})
	}
	return rows, nil
}
