package shared

import "github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"

// ResolveAppStoreVersionState prefers the app version state when available.
func ResolveAppStoreVersionState(attrs asc.AppStoreVersionAttributes) string {
	if attrs.AppVersionState != "" {
		return attrs.AppVersionState
	}
	return attrs.AppStoreState
}

// IsLiveAppStoreVersionState reports whether a resolved version state means
// the version is live on the App Store.
func IsLiveAppStoreVersionState(state string) bool {
	return asc.IsLiveAppStoreVersionState(state)
}
