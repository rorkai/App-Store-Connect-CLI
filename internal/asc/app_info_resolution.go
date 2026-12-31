package asc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

type appStoreVersionRelationships struct {
	App *Relationship `json:"app"`
}

type appInfoRelationships struct {
	App *Relationship `json:"app"`
}

// AppStoreVersionAppID extracts the related app ID from an app store version response.
func AppStoreVersionAppID(resp *AppStoreVersionResponse) (string, error) {
	if resp == nil {
		return "", fmt.Errorf("app store version response is required")
	}

	var relationships appStoreVersionRelationships
	if len(resp.Data.Relationships) > 0 {
		if err := json.Unmarshal(resp.Data.Relationships, &relationships); err != nil {
			return "", fmt.Errorf("failed to parse app store version relationships: %w", err)
		}
	}

	if relationships.App == nil {
		return "", fmt.Errorf("app relationship missing for app store version %q", strings.TrimSpace(resp.Data.ID))
	}
	appID := strings.TrimSpace(relationships.App.Data.ID)
	if appID == "" {
		return "", fmt.Errorf("app relationship missing for app store version %q", strings.TrimSpace(resp.Data.ID))
	}
	if appType := relationships.App.Data.Type; appType != ResourceTypeApps {
		return "", fmt.Errorf("expected app relationship type %q, got %q for app store version %q", ResourceTypeApps, appType, resp.Data.ID)
	}
	return appID, nil
}

// AppInfoAppID extracts the related app ID from an app info response.
func AppInfoAppID(resp *AppInfoResponse) (string, error) {
	if resp == nil {
		return "", fmt.Errorf("app info response is required")
	}

	var relationships appInfoRelationships
	if len(resp.Data.Relationships) > 0 {
		if err := json.Unmarshal(resp.Data.Relationships, &relationships); err != nil {
			return "", fmt.Errorf("failed to parse app info relationships: %w", err)
		}
	}

	if relationships.App == nil {
		return "", fmt.Errorf("app relationship missing for app info %q", strings.TrimSpace(resp.Data.ID))
	}
	appID := strings.TrimSpace(relationships.App.Data.ID)
	if appID == "" {
		return "", fmt.Errorf("app relationship missing for app info %q", strings.TrimSpace(resp.Data.ID))
	}
	if appType := relationships.App.Data.Type; appType != ResourceTypeApps {
		return "", fmt.Errorf("expected app relationship type %q, got %q for app info %q", ResourceTypeApps, appType, resp.Data.ID)
	}
	return appID, nil
}

// AppInfoCandidate describes an app info resource considered for auto-resolution.
type AppInfoCandidate struct {
	ID    string
	State string
}

// ListAppInfoCandidatesForApp lists every app info candidate for an app.
func (c *Client) ListAppInfoCandidatesForApp(ctx context.Context, appID string) ([]AppInfoCandidate, error) {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return nil, fmt.Errorf("appID is required")
	}
	ctx = WithNoRedirectReads(ctx)

	firstPage, err := c.GetAppInfos(
		ctx,
		appID,
		WithAppInfoFields([]string{"state"}),
		Limit[AppInfoOption](200),
	)
	if err != nil {
		return nil, err
	}
	allPages, err := PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (PaginatedResponse, error) {
		if err := validateAppInfoCandidatesNextURL(nextURL, appID); err != nil {
			return nil, err
		}
		canonicalURL, err := c.ValidateNoRedirectReadContinuation(ctx, nextURL, fmt.Sprintf("/v1/apps/%s/appInfos", appID))
		if err != nil {
			return nil, err
		}
		return c.GetAppInfos(ctx, appID, NextURL[AppInfoOption](canonicalURL))
	})
	if err != nil {
		return nil, err
	}
	appInfos, ok := allPages.(*AppInfosResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected app info pagination response %T", allPages)
	}
	return AppInfoCandidates(appInfos.Data), nil
}

func validateAppInfoCandidatesNextURL(nextURL, appID string) error {
	parsed, err := url.Parse(nextURL)
	if err != nil {
		return fmt.Errorf("invalid app info pagination URL: %w", err)
	}
	parts := strings.Split(parsed.Path, "/")
	if len(parts) != 5 || parts[0] != "" || parts[1] != "v1" || parts[2] != "apps" || parts[4] != "appInfos" {
		return fmt.Errorf("app info pagination URL must target /v1/apps/{id}/appInfos")
	}
	nextAppID := parts[3]
	if nextAppID == "" || strings.Contains(nextAppID, "%") || nextAppID != appID {
		return fmt.Errorf("app info pagination URL target app %q does not match selected app %q", nextAppID, appID)
	}
	return nil
}

// CurrentAppInfoCandidates excludes historical app info records.
func CurrentAppInfoCandidates(candidates []AppInfoCandidate) []AppInfoCandidate {
	current := make([]AppInfoCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if strings.EqualFold(candidate.State, "REPLACED_WITH_NEW_INFO") || strings.EqualFold(candidate.State, "REPLACED_WITH_NEW_VERSION") {
			continue
		}
		current = append(current, candidate)
	}
	return current
}

// ResolveAppInfoIDForAppStoreVersion resolves the app info backing a version-scoped workflow.
func (c *Client) ResolveAppInfoIDForAppStoreVersion(ctx context.Context, versionID string) (string, error) {
	versionID = strings.TrimSpace(versionID)
	if versionID == "" {
		return "", fmt.Errorf("versionID is required")
	}

	versionResp, err := c.GetAppStoreVersion(ctx, versionID, WithAppStoreVersionInclude([]string{"app"}))
	if err != nil {
		return "", err
	}

	appID, err := AppStoreVersionAppID(versionResp)
	if err != nil {
		return "", err
	}

	appInfos, err := c.ListAppInfoCandidatesForApp(ctx, appID)
	if err != nil {
		return "", err
	}
	if len(appInfos) == 0 {
		return "", fmt.Errorf("no app info found for app %q", appID)
	}
	if len(appInfos) == 1 {
		return strings.TrimSpace(appInfos[0].ID), nil
	}

	candidates := appInfos

	if resolvedID, _, ok := AutoResolveAppInfoIDByVersionState(candidates, ResolveAppStoreVersionState(versionResp.Data.Attributes)); ok {
		return resolvedID, nil
	}

	return "", fmt.Errorf(
		"multiple app infos found for app %q (%s); run `asc apps info list --app %q` to inspect candidates and use the app-info based age-rating flow explicitly",
		appID,
		FormatAppInfoCandidates(candidates),
		appID,
	)
}

// ResolveAppStoreVersionState prefers AppVersionState and falls back to AppStoreState.
func ResolveAppStoreVersionState(attrs AppStoreVersionAttributes) string {
	if trimmed := strings.TrimSpace(attrs.AppVersionState); trimmed != "" {
		return trimmed
	}
	return strings.TrimSpace(attrs.AppStoreState)
}

// AppInfoCandidates returns sorted app info resolution candidates for a response payload.
func AppInfoCandidates(appInfos []Resource[AppInfoAttributes]) []AppInfoCandidate {
	candidates := make([]AppInfoCandidate, 0, len(appInfos))
	for _, item := range appInfos {
		candidates = append(candidates, AppInfoCandidate{
			ID:    strings.TrimSpace(item.ID),
			State: appInfoState(item.Attributes),
		})
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].ID < candidates[j].ID
	})
	return candidates
}

// AutoResolveAppInfoIDByVersionState resolves the app info backing a version:
// the single candidate matching the version state, else, for a version that has
// not shipped, the sole non-live app info. fallback reports the latter.
func AutoResolveAppInfoIDByVersionState(candidates []AppInfoCandidate, versionState string) (id string, fallback, ok bool) {
	if id, ok := matchAppInfoIDByVersionState(candidates, versionState); ok {
		return id, false, true
	}
	if !versionUsesNextAppInfo(versionState) {
		return "", false, false
	}
	selected, ok := SoleNonLiveAppInfo(candidates)
	return selected.ID, ok, ok
}

// SoleNonLiveAppInfo returns the only current app info that is not live. An
// app info without a state could be either, so it keeps the choice ambiguous.
func SoleNonLiveAppInfo(candidates []AppInfoCandidate) (AppInfoCandidate, bool) {
	var selected AppInfoCandidate
	for _, candidate := range CurrentAppInfoCandidates(candidates) {
		if IsLiveAppStoreVersionState(candidate.State) {
			continue
		}
		if candidate.ID == "" || strings.TrimSpace(candidate.State) == "" || selected.ID != "" {
			return AppInfoCandidate{}, false
		}
		selected = candidate
	}
	return selected, selected.ID != ""
}

// IsLiveAppStoreVersionState reports whether a resolved version state means
// the version is live on the App Store. appVersionState reports this as
// READY_FOR_DISTRIBUTION, while the legacy appStoreState uses READY_FOR_SALE.
func IsLiveAppStoreVersionState(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "READY_FOR_DISTRIBUTION", "READY_FOR_SALE":
		return true
	default:
		return false
	}
}

// versionUsesNextAppInfo reports whether a version has not shipped yet, so its
// metadata lives on the app's non-live app info. That app info is shared by
// every platform, so its state follows whichever platform moved last
// (WAITING_FOR_REVIEW, IN_REVIEW, REJECTED, ...) rather than this version. Only
// known unreleased states count: any other version may be an old one, and its
// edits must not reach the next version's app info.
func versionUsesNextAppInfo(versionState string) bool {
	switch strings.ToUpper(strings.TrimSpace(versionState)) {
	case "ACCEPTED", "DEVELOPER_REJECTED", "IN_REVIEW", "INVALID_BINARY", "METADATA_REJECTED",
		"PENDING_APPLE_RELEASE", "PENDING_CONTRACT", "PENDING_DEVELOPER_RELEASE", "PREPARE_FOR_SUBMISSION",
		"PROCESSING_FOR_APP_STORE", "PROCESSING_FOR_DISTRIBUTION", "READY_FOR_REVIEW", "REJECTED",
		"WAITING_FOR_EXPORT_COMPLIANCE", "WAITING_FOR_REVIEW":
		return true
	default:
		return false
	}
}

func matchAppInfoIDByVersionState(candidates []AppInfoCandidate, versionState string) (string, bool) {
	resolvedVersionState := strings.TrimSpace(versionState)
	if resolvedVersionState == "" {
		return "", false
	}

	acceptableStates := acceptableAppInfoStatesForVersionState(resolvedVersionState)
	matches := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.ID == "" || !matchesAppInfoState(candidate.State, acceptableStates) {
			continue
		}
		matches = append(matches, candidate.ID)
	}
	if len(matches) != 1 {
		return "", false
	}
	return matches[0], true
}

func acceptableAppInfoStatesForVersionState(versionState string) []string {
	resolvedVersionState := strings.TrimSpace(versionState)
	if resolvedVersionState == "" {
		return nil
	}

	switch resolvedVersionState {
	case "PENDING_DEVELOPER_RELEASE", "PENDING_APPLE_RELEASE":
		return []string{resolvedVersionState, "PENDING_RELEASE"}
	case "REPLACED_WITH_NEW_VERSION":
		return []string{resolvedVersionState, "REPLACED_WITH_NEW_INFO"}
	case "READY_FOR_SALE", "PREORDER_READY_FOR_SALE":
		return []string{resolvedVersionState, "READY_FOR_DISTRIBUTION"}
	default:
		return []string{resolvedVersionState}
	}
}

func matchesAppInfoState(candidateState string, acceptableStates []string) bool {
	resolvedCandidateState := strings.TrimSpace(candidateState)
	if resolvedCandidateState == "" {
		return false
	}

	for _, acceptableState := range acceptableStates {
		if strings.EqualFold(resolvedCandidateState, strings.TrimSpace(acceptableState)) {
			return true
		}
	}
	return false
}

func appInfoState(attributes AppInfoAttributes) string {
	for _, key := range []string{"state", "appStoreState"} {
		rawValue, exists := attributes[key]
		if !exists || rawValue == nil {
			continue
		}
		value, ok := rawValue.(string)
		if !ok {
			continue
		}
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// FormatAppInfoCandidates formats app info candidates for error messages.
func FormatAppInfoCandidates(candidates []AppInfoCandidate) string {
	if len(candidates) == 0 {
		return "none"
	}

	parts := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		state := candidate.State
		if state == "" {
			state = "unknown"
		}
		parts = append(parts, fmt.Sprintf("%s[state=%s]", candidate.ID, state))
	}
	return strings.Join(parts, ", ")
}
