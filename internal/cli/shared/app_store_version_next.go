package shared

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// Marketing version bump levels for NextAppStoreVersion.
const (
	VersionBumpMajor = "major"
	VersionBumpMinor = "minor"
	VersionBumpPatch = "patch"
)

// NextAppStoreVersion returns the lowest marketing version App Store Connect
// accepts for a new App Store version of appID on platform, or the version
// still in progress there, which App Store Connect requires to be released or
// removed before it accepts another.
func NextAppStoreVersion(ctx context.Context, client *asc.Client, appID, platform, bump string) (*asc.AppStoreVersionNextResult, error) {
	firstPage, err := client.GetAppStoreVersions(ctx, appID,
		asc.WithAppStoreVersionsPlatforms([]string{platform}),
		asc.Limit[asc.AppStoreVersionsOption](200),
	)
	if err != nil {
		return nil, err
	}
	expectedPath := fmt.Sprintf("/v1/apps/%s/appStoreVersions", appID)
	allPages, err := asc.PaginateAll(ctx, firstPage, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		continuation, err := client.ValidateNoRedirectReadContinuation(pageCtx, nextURL, expectedPath)
		if err != nil {
			return nil, err
		}
		return client.GetAppStoreVersions(pageCtx, appID, asc.NextURL[asc.AppStoreVersionsOption](continuation))
	})
	if err != nil {
		return nil, err
	}
	versions, ok := allPages.(*asc.AppStoreVersionsResponse)
	if !ok || versions == nil {
		return nil, fmt.Errorf("unexpected app store versions response %T", allPages)
	}
	return nextAppStoreVersionFrom(appID, platform, bump, versions.Data)
}

func nextAppStoreVersionFrom(appID, platform, bump string, versions []asc.Resource[asc.AppStoreVersionAttributes]) (*asc.AppStoreVersionNextResult, error) {
	result := &asc.AppStoreVersionNextResult{AppID: appID, Platform: platform, Bump: bump}
	var highest, inProgress []int
	for _, version := range versions {
		parts, ok := parseMarketingVersion(version.Attributes.VersionString)
		if !ok {
			continue
		}
		versionString := strings.TrimSpace(version.Attributes.VersionString)
		if highest == nil || compareMarketingVersions(parts, highest) > 0 {
			highest = parts
			result.CurrentHighest = &versionString
		}
		state := strings.ToUpper(strings.TrimSpace(ResolveAppStoreVersionState(version.Attributes)))
		if _, settled := appStoreVersionSettledStates[state]; settled {
			continue
		}
		if inProgress == nil || compareMarketingVersions(parts, inProgress) > 0 {
			inProgress = parts
			result.Existing = true
			result.NextVersion = versionString
			result.ExistingVersionID = strings.TrimSpace(version.ID)
			result.ExistingState = state
		}
	}

	if result.Existing {
		result.Reason = fmt.Sprintf("version %s is still in progress (%s); App Store Connect accepts no new %s version until it is released or removed, so update it instead", result.NextVersion, result.ExistingState, platform)
		return result, nil
	}
	if highest == nil {
		result.NextVersion = "1.0.0"
		result.Reason = fmt.Sprintf("no App Store versions exist for %s", platform)
		return result, nil
	}
	next, err := bumpMarketingVersion(highest, bump)
	if err != nil {
		return nil, err
	}
	result.NextVersion = next
	result.Reason = fmt.Sprintf("%s bump of the highest %s version %s", bump, platform, *result.CurrentHighest)
	return result, nil
}

// parseMarketingVersion parses a CFBundleShortVersionString: one to three
// period-separated non-negative integers.
func parseMarketingVersion(value string) ([]int, bool) {
	segments := strings.Split(strings.TrimSpace(value), ".")
	if len(segments) > 3 {
		return nil, false
	}
	parts := make([]int, len(segments))
	for i, segment := range segments {
		if segment == "" || strings.Trim(segment, "0123456789") != "" {
			return nil, false
		}
		number, err := strconv.Atoi(segment)
		if err != nil {
			return nil, false
		}
		parts[i] = number
	}
	return parts, true
}

// compareMarketingVersions compares components numerically, treating missing
// trailing components as zero, so 1.9 < 1.10 and 1.2 equals 1.2.0.
func compareMarketingVersions(a, b []int) int {
	for i := 0; i < max(len(a), len(b)); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// CompareAppStoreVersions compares two marketing versions component by
// component. ok is false when either is not one to three integers.
func CompareAppStoreVersions(a, b string) (result int, ok bool) {
	left, leftOK := parseMarketingVersion(a)
	right, rightOK := parseMarketingVersion(b)
	if !leftOK || !rightOK {
		return 0, false
	}
	return compareMarketingVersions(left, right), true
}

// bumpMarketingVersion increments the bump component, zeroes the ones after
// it, and keeps the version's component count, padding it to reach the
// bumped component.
func bumpMarketingVersion(parts []int, bump string) (string, error) {
	index := map[string]int{VersionBumpMajor: 0, VersionBumpMinor: 1, VersionBumpPatch: 2}
	position, ok := index[bump]
	if !ok {
		return "", fmt.Errorf("unsupported bump %q", bump)
	}
	next := make([]int, max(len(parts), position+1))
	copy(next, parts)
	next[position]++
	for i := position + 1; i < len(next); i++ {
		next[i] = 0
	}
	segments := make([]string, len(next))
	for i, part := range next {
		segments[i] = strconv.Itoa(part)
	}
	return strings.Join(segments, "."), nil
}
