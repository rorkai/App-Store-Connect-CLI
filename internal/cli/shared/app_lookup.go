package shared

import (
	"context"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

type appLookupClient interface {
	GetApps(ctx context.Context, opts ...asc.AppsOption) (*asc.AppsResponse, error)
}

// ResolveAppIDWithExactLookup resolves scoped app selectors with the same
// identity checks as ResolveAppIDWithLookup.
func ResolveAppIDWithExactLookup(ctx context.Context, client appLookupClient, appID string) (string, error) {
	return ResolveAppIDWithLookup(ctx, client, appID)
}

// ResolveAppIDWithLookup resolves a numeric app ID, exact bundle ID or exact
// app name. Use apps list to discover apps when the exact selector is unknown.
func ResolveAppIDWithLookup(ctx context.Context, client appLookupClient, appID string) (string, error) {
	resolved := strings.TrimSpace(appID)
	if resolved == "" {
		return "", nil
	}
	if IsNumericAppID(resolved) {
		return resolved, nil
	}
	if client == nil {
		return "", fmt.Errorf("app lookup client is %w for non-numeric --app values", inputerror.ErrRequired)
	}

	appID, err := findAppIDByExactBundleID(ctx, client, resolved)
	if err != nil {
		return "", err
	}
	if appID != "" {
		return appID, nil
	}

	nameMatches, err := findExactAppNameMatches(ctx, client, resolved, true)
	if err != nil {
		return "", fmt.Errorf("resolve app by name: %w", err)
	}
	if len(nameMatches) == 1 {
		return nameMatches[0].ID, nil
	}
	if len(nameMatches) > 1 {
		return "", AmbiguousError("app", "--app", resolved, nameMatches)
	}

	// ASC name filtering is fuzzy in practice; full-scan fallback preserves exact-name semantics.
	nameMatches, err = findExactAppNameMatches(ctx, client, resolved, false)
	if err != nil {
		return "", fmt.Errorf("resolve app by name: %w", err)
	}
	if len(nameMatches) == 1 {
		return nameMatches[0].ID, nil
	}
	if len(nameMatches) > 1 {
		return "", AmbiguousError("app", "--app", resolved, nameMatches)
	}

	return "", appNotFoundError(fmt.Errorf("app %q not found (expected app ID, exact bundle ID, or exact app name); use asc apps list to discover apps", resolved))
}

// ResolveScopedAppID resolves an app selector with strict configured-bundle provenance.
// Configured bundle identifiers never fall back to an app name; explicit selectors
// retain the normal exact bundle-or-name behavior.
func ResolveScopedAppID(ctx context.Context, client *asc.Client, appSelector AppSelector) (string, error) {
	if appSelector.Source == AppSelectorFromConfiguration && isAppBundleIdentifier(appSelector.Value) {
		return ResolveAppIDByExactBundleID(ctx, client, appSelector.Value)
	}
	return ResolveAppIDWithExactLookup(ctx, client, appSelector.Value)
}

// ResolveAppIDByExactBundleID resolves a bundle identifier without falling
// back to the app's display name.
func ResolveAppIDByExactBundleID(ctx context.Context, client appLookupClient, bundleID string) (string, error) {
	bundleID = strings.TrimSpace(bundleID)
	if client == nil || bundleID == "" {
		return "", fmt.Errorf("app lookup client and bundle ID are %w", inputerror.ErrRequired)
	}
	id, err := findAppIDByExactBundleID(ctx, client, bundleID)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", appNotFoundError(fmt.Errorf("no app found for bundle ID %q (exact match required); use asc apps list to discover apps", bundleID))
	}
	return id, nil
}

// ResolveAppBundleIDSelector resolves an app selector that has the form of a
// bundle ID by exact bundle ID. Any other value is returned unchanged.
func ResolveAppBundleIDSelector(ctx context.Context, client appLookupClient, app string) (string, error) {
	if !isAppBundleIdentifier(app) {
		return app, nil
	}
	return ResolveAppIDByExactBundleID(ctx, client, app)
}

func appNotFoundError(err error) error {
	return WithDiagnostic(NewValidationError(NewErrorWithCause(err, asc.ErrNotFound)), DiagnosticResourceNotFound, "--app")
}

func findAppIDByExactBundleID(ctx context.Context, client appLookupClient, bundleID string) (string, error) {
	ctx = asc.WithNoRedirectReads(ctx)
	first, err := client.GetApps(ctx, asc.WithAppsBundleIDs([]string{bundleID}), asc.Limit[asc.AppsOption](200))
	if err != nil {
		return "", fmt.Errorf("resolve app by bundle ID: %w", err)
	}
	if first == nil {
		return "", fmt.Errorf("resolve app by bundle ID: empty response")
	}
	// App Store Connect's bundle filter can return prefix matches (observed
	// with apps view on asc 7.3.1, 2026-11-24).
	seen := map[string]struct{}{}
	var matches []AmbiguousCandidate
	err = asc.PaginateEach(ctx, first, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		nextURL, err := ScopedPaginationURL(nextURL, "/v1/apps")
		if err != nil {
			return nil, err
		}
		return client.GetApps(ctx, asc.NextURL[asc.AppsOption](nextURL))
	}, func(page asc.PaginatedResponse) error {
		for _, app := range page.(*asc.AppsResponse).Data {
			id := strings.TrimSpace(app.ID)
			if id == "" || !strings.EqualFold(strings.TrimSpace(app.Attributes.BundleID), bundleID) {
				continue
			}
			if _, ok := seen[id]; !ok {
				seen[id] = struct{}{}
				matches = append(matches, appCandidate(app))
			}
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("resolve app by bundle ID: %w", err)
	}
	if len(matches) > 1 {
		sortAmbiguousCandidatesByID(matches)
		return "", AmbiguousError("app", "--app", bundleID, matches)
	}
	if len(matches) == 1 {
		return matches[0].ID, nil
	}
	return "", nil
}

func findExactAppNameMatches(ctx context.Context, client appLookupClient, name string, useNameFilter bool) ([]AmbiguousCandidate, error) {
	name = strings.TrimSpace(name)
	if name == "" || client == nil {
		return nil, nil
	}
	ctx = asc.WithNoRedirectReads(ctx)

	opts := []asc.AppsOption{asc.Limit[asc.AppsOption](200)}
	if useNameFilter {
		opts = append(opts, asc.WithAppsNames([]string{name}))
	}

	firstPage, err := client.GetApps(ctx, opts...)
	if err != nil {
		return nil, err
	}
	if firstPage == nil {
		return nil, nil
	}

	seen := map[string]struct{}{}
	matches := make([]AmbiguousCandidate, 0, 1)
	collect := func(resp *asc.AppsResponse) {
		if resp == nil {
			return
		}
		for _, app := range resp.Data {
			if !strings.EqualFold(strings.TrimSpace(app.Attributes.Name), name) {
				continue
			}
			id := strings.TrimSpace(app.ID)
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			matches = append(matches, appCandidate(app))
		}
	}

	if err := asc.PaginateEach(
		ctx,
		firstPage,
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			nextURL, err := ScopedPaginationURL(nextURL, "/v1/apps")
			if err != nil {
				return nil, err
			}
			return client.GetApps(ctx, asc.NextURL[asc.AppsOption](nextURL))
		},
		func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.AppsResponse)
			if !ok {
				return fmt.Errorf("unexpected apps page type %T", page)
			}
			collect(resp)
			return nil
		},
	); err != nil {
		return nil, err
	}

	sortAmbiguousCandidatesByID(matches)
	return matches, nil
}

// IsNumericAppID reports whether a value is a non-empty decimal app ID.
func IsNumericAppID(value string) bool {
	if value == "" {
		return false
	}
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

// ForRead returns the app that a read checks its target against. The default
// app from ASC_APP_ID or config only stands in for a missing --app, so it is
// dropped when the call names a resource itself. An explicit --app is kept, and
// so is the app of a command that can replace local files.
func (s AppSelector) ForRead(resourceIDs ...string) AppSelector {
	if s.Source == AppSelectorFromConfiguration && !s.ReplacesFiles && strings.TrimSpace(strings.Join(resourceIDs, "")) != "" {
		return AppSelector{}
	}
	return s
}

// ResolveAppStoreVersionForRead reads the version a read command names by ID
// and returns it with its app. An app that ForRead keeps must own the version;
// a default app otherwise gives way to the one that does.
func ResolveAppStoreVersionForRead(ctx context.Context, client *asc.Client, appSelector AppSelector, versionID, platform string) (string, asc.Resource[asc.AppStoreVersionAttributes], error) {
	var none asc.Resource[asc.AppStoreVersionAttributes]
	if app := appSelector.ForRead(versionID); app.Value != "" {
		appID, err := ResolveScopedAppID(ctx, client, app)
		if err != nil {
			return "", none, err
		}
		version, err := ResolveOwnedAppStoreVersionByID(ctx, client, appID, versionID, platform)
		return appID, version, err
	}
	resp, err := client.GetAppStoreVersion(asc.WithNoRedirectReads(ctx), strings.TrimSpace(versionID), asc.WithAppStoreVersionInclude([]string{"app"}))
	if err != nil {
		return "", none, err
	}
	appID, err := asc.AppStoreVersionAppID(resp)
	if err != nil {
		return "", none, err
	}
	version, err := VerifyOwnedAppStoreVersionResponse(resp, appID, versionID, platform)
	return appID, version, err
}

// ResolveBuildReadApp returns the app of a read that names builds: the one app
// of the comma-separated buildIDs in place of a default one, otherwise
// appSelector unchanged.
func ResolveBuildReadApp(ctx context.Context, client *asc.Client, appSelector AppSelector, buildIDs string) (AppSelector, error) {
	ids := SplitUniqueCSV(buildIDs)
	if appSelector.ForRead(ids...) == appSelector {
		return appSelector, nil
	}
	appID := ""
	for _, buildID := range ids {
		owner, err := client.GetBuildAppRelationship(ctx, buildID)
		if err != nil {
			return AppSelector{}, fmt.Errorf("read app for build %q: %w", buildID, err)
		}
		ownerID := strings.TrimSpace(owner.Data.ID)
		if owner.Data.Type != asc.ResourceTypeApps || ownerID == "" {
			return AppSelector{}, fmt.Errorf("build %q returned no owning app", buildID)
		}
		if appID != "" && ownerID != appID {
			return AppSelector{}, UsageErrorf("--build-id names builds of apps %s and %s; pass builds of one app", appID, ownerID)
		}
		appID = ownerID
	}
	return AppSelector{Value: appID}, nil
}
