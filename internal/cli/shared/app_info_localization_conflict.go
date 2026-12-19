package shared

import (
	"fmt"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// LocalizationEditableAppInfoStates are the appInfo state values in which
// App Store Connect accepts edits to name, subtitle, privacyPolicyUrl,
// privacyChoicesUrl, and privacyPolicyText.
var LocalizationEditableAppInfoStates = []string{
	"PREPARE_FOR_SUBMISSION",
	"DEVELOPER_REJECTED",
	"REJECTED",
}

// NotEditableAppInfoLocalizationFacts explains App Store Connect's 409 on an
// app-info localization write when the owning app info, appInfoID in state,
// is not editable, using the app's app info candidates. retry gives the next
// step on an editable app info for the calling command. It reports false when
// the app info is editable or its state is unknown, since neither explains
// the refusal.
func NotEditableAppInfoLocalizationFacts(appID, appInfoID, state string, candidates []asc.AppInfoCandidate, retry func(editable asc.AppInfoCandidate) (string, JSONHint)) (string, JSONHint, bool) {
	if appID == "" || state == "" || slices.Contains(LocalizationEditableAppInfoStates, state) {
		return "", "", false
	}
	line := fmt.Sprintf("App info %s is %s. App Store Connect edits app-info localizations only while an app info is %s.",
		appInfoID, state, strings.Join(LocalizationEditableAppInfoStates, ", "))
	if editable := slices.IndexFunc(candidates, func(candidate asc.AppInfoCandidate) bool {
		return slices.Contains(LocalizationEditableAppInfoStates, candidate.State)
	}); editable >= 0 {
		retryLine, hint := retry(candidates[editable])
		return line + "\n" + retryLine, hint, true
	}
	if inFlight, ok := asc.SoleNonLiveAppInfo(candidates); ok {
		line += fmt.Sprintf("\nNo app info for app %s is editable, and app info %s is %s: a version is in review or awaiting release, and App Store Connect refuses another version on its platform until it is released or leaves review. Inspect it with `asc versions list --app %q`.", appID, inFlight.ID, inFlight.State, appID)
		return line, "The app info is not editable while a version is in review or awaiting release. Inspect it with asc versions list --app APP_ID.", true
	}
	line += fmt.Sprintf("\nNo app info for app %s is editable: inspect candidates with `asc apps info list --app %q` or create a new editable version with `asc versions create --app %q --version NEXT_VERSION --platform PLATFORM` before retrying.", appID, appID, appID)
	return line, "The app info is not editable. Inspect candidates with asc apps info list --app APP_ID or create an editable version first.", true
}
