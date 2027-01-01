package shared

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

const AppStoreVersionIDNotFoundHint = `--version-id expects an App Store version ID, not an app ID (list them with: asc versions list --app "APP_ID")`

func WithAppStoreVersionIDRecovery(err error) error {
	return WithNotFoundRecovery(err, "--version-id", AppStoreVersionIDNotFoundHint)
}

var appStoreVersionStringPattern = &lazyregexp.Regexp{Expr: `^[0-9]+(\.[0-9]+)*$`}

// IsAppStoreVersionString reports whether a selector is a numeric dotted version string.
func IsAppStoreVersionString(value string) bool {
	return appStoreVersionStringPattern.MatchString(value)
}

// RequireSingleFilterValue rejects a selector value that names one item but
// holds a comma, which App Store Connect reads as a list of alternatives.
// Report the error with UsageErr.
func RequireSingleFilterValue(parameter, value string) error {
	if !strings.Contains(value, ",") {
		return nil
	}
	return WithDiagnostic(fmt.Errorf("%s takes one value, not a comma-separated list: %q", parameter, value), DiagnosticInvalidInput, parameter)
}

// ResolveAppStoreVersionIDAndState finds a version ID and state by version string and platform.
func ResolveAppStoreVersionIDAndState(ctx context.Context, client *asc.Client, appID, version, platform string) (string, string, error) {
	return ResolveAppStoreVersionIDAndStateWithFlag(ctx, client, appID, version, platform, "--version-id")
}

// ResolveAppStoreVersionIDAndStateWithFlag finds a version ID and state by
// version string and platform. versionIDFlag names the command's explicit
// version-ID flag (for example "--version-id"), or "" when the command accepts
// no version ID.
func ResolveAppStoreVersionIDAndStateWithFlag(ctx context.Context, client *asc.Client, appID, version, platform, versionIDFlag string) (string, string, error) {
	return resolveAppStoreVersionIDAndState(ctx, client, appID, version, platform, versionIDFlag, nil)
}

// ResolveAppStoreVersionIDAndStateForReadWithFlag finds a version for a read
// command, uses exact, read-only retry guidance when the requested version is
// not present, and names versionIDFlag (or "" when unsupported) if duplicate
// matches require an explicit version ID. A nil retryCommand keeps the
// write-oriented diagnostics, for helpers shared by read and write commands.
func ResolveAppStoreVersionIDAndStateForReadWithFlag(ctx context.Context, client *asc.Client, appID, version, platform, versionIDFlag string, retryCommand AppStoreVersionRetryCommand) (string, string, error) {
	return resolveAppStoreVersionIDAndState(ctx, client, appID, version, platform, versionIDFlag, retryCommand)
}

// VersionAndPlatformRetryCommand formats the --version and --platform flags
// that retry a read command against one listed version.
func VersionAndPlatformRetryCommand(version, platform string) string {
	return fmt.Sprintf("--version %s --platform %s", version, platform)
}

func resolveAppStoreVersionIDAndState(ctx context.Context, client *asc.Client, appID, version, platform, versionIDFlag string, retryCommand AppStoreVersionRetryCommand) (string, string, error) {
	if err := RequireSingleFilterValue("--version", version); err != nil {
		return "", "", UsageErr(err)
	}
	opts := []asc.AppStoreVersionsOption{
		asc.WithAppStoreVersionsVersionStrings([]string{version}),
		asc.WithAppStoreVersionsPlatforms([]string{platform}),
		asc.Limit[asc.AppStoreVersionsOption](10),
	}
	resp, err := client.GetAppStoreVersions(ctx, appID, opts...)
	if err != nil {
		return "", "", err
	}
	if resp == nil {
		return "", "", NewErrorWithCause(
			fmt.Errorf("app store version not found for version %q and platform %q", version, platform),
			asc.ErrNotFound,
		)
	}
	pageHasNext := strings.TrimSpace(resp.Links.Next) != ""
	if pageHasNext {
		return "", "", MarkAmbiguousSelectionSample(AmbiguousAppStoreVersionError(version, platform, resp.Data, "", versionIDFlag))
	}
	if len(resp.Data) == 0 {
		notFound := NewErrorWithCause(
			fmt.Errorf("app store version not found for version %q and platform %q", version, platform),
			asc.ErrNotFound,
		)
		if retryCommand != nil {
			return "", "", WithAppStoreVersionNotFoundReadDiagnostics(ctx, client, appID, version, platform, retryCommand, notFound)
		}
		return "", "", WithAppStoreVersionNotFoundDiagnostics(ctx, client, appID, version, platform, notFound)
	}
	if len(resp.Data) > 1 {
		return "", "", AmbiguousAppStoreVersionError(version, platform, resp.Data, "", versionIDFlag)
	}
	return resp.Data[0].ID, asc.ResolveAppStoreVersionState(resp.Data[0].Attributes), nil
}

// ResolveAppStoreVersionID finds a version ID by version string and platform.
func ResolveAppStoreVersionID(ctx context.Context, client *asc.Client, appID, version, platform string) (string, error) {
	versionID, _, err := ResolveAppStoreVersionIDAndState(ctx, client, appID, version, platform)
	return versionID, err
}

// ResolveOwnedAppStoreVersionByID fetches a version by ID and validates its app ownership and optional platform.
func ResolveOwnedAppStoreVersionByID(ctx context.Context, client *asc.Client, appID, versionID, platform string) (asc.Resource[asc.AppStoreVersionAttributes], error) {
	trimmedVersionID := strings.TrimSpace(versionID)
	ctx = asc.WithNoRedirectReads(ctx)
	resp, err := client.GetAppStoreVersion(ctx, trimmedVersionID, asc.WithAppStoreVersionInclude([]string{"app"}))
	if err != nil {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, err
	}
	return VerifyOwnedAppStoreVersionResponse(resp, appID, trimmedVersionID, platform)
}

// VerifyOwnedAppStoreVersionResponse validates that a fetched App Store version
// response belongs to appID and optional platform.
func VerifyOwnedAppStoreVersionResponse(resp *asc.AppStoreVersionResponse, appID, versionID, platform string) (asc.Resource[asc.AppStoreVersionAttributes], error) {
	if resp == nil {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, fmt.Errorf("app store version %q returned an empty response", strings.TrimSpace(versionID))
	}
	trimmedVersionID := strings.TrimSpace(versionID)
	if resp.Data.Type != asc.ResourceTypeAppStoreVersions {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, fmt.Errorf("expected resource type %q, got %q when reading app store version %q", asc.ResourceTypeAppStoreVersions, resp.Data.Type, trimmedVersionID)
	}
	if resp.Data.ID != trimmedVersionID {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, fmt.Errorf("expected app store version %q, got %q", trimmedVersionID, resp.Data.ID)
	}
	relatedAppID, err := asc.AppStoreVersionAppID(resp)
	if err != nil {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, err
	}
	if !strings.EqualFold(strings.TrimSpace(relatedAppID), strings.TrimSpace(appID)) {
		mismatch := &AppScopeMismatchError{Err: fmt.Errorf("version %q belongs to app %q, not %q", trimmedVersionID, relatedAppID, appID), OwnerAppID: relatedAppID, SelectedAppID: appID}
		return asc.Resource[asc.AppStoreVersionAttributes]{}, WithDiagnostic(NewValidationError(mismatch), DiagnosticInvalidInput, "--version-id")
	}
	resolvedPlatform := strings.TrimSpace(string(resp.Data.Attributes.Platform))
	if strings.TrimSpace(platform) != "" && !strings.EqualFold(resolvedPlatform, strings.TrimSpace(platform)) {
		mismatch := fmt.Errorf("version %q is on platform %q, not %q", strings.TrimSpace(resp.Data.ID), resolvedPlatform, strings.TrimSpace(platform))
		return asc.Resource[asc.AppStoreVersionAttributes]{}, WithDiagnostic(NewValidationError(mismatch), DiagnosticInvalidInput, "--version-id")
	}
	return resp.Data, nil
}

// ResolveAppInfoID resolves the app info ID, optionally using a provided
// override supplied through --app-info. An explicit override is checked
// against appID when an app is selected; app-less direct IDs remain supported.
// The auto-selection notice goes to d's stderr.
func (d *Deps) ResolveAppInfoID(ctx context.Context, client *asc.Client, appID, appInfoID string) (string, error) {
	return d.ResolveAppInfoIDWithFlag(ctx, client, appID, appInfoID, "--app-info")
}

// ResolveAppInfoIDWithFlag resolves the app info ID, optionally using a
// provided override. appInfoFlag names the command's override flag so an
// ambiguity error can tell the caller which flag accepts one candidate ID. An
// explicit override is checked against appID when an app is selected; app-less
// direct IDs remain supported. The auto-selection notice goes to d's stderr.
func (d *Deps) ResolveAppInfoIDWithFlag(ctx context.Context, client *asc.Client, appID, appInfoID, appInfoFlag string) (string, error) {
	return resolveOwnedAppInfoIDTo(ctx, d.IO.ErrOut, client, appID, appInfoID, appInfoFlag)
}

func resolveAppInfoIDUncheckedTo(ctx context.Context, stderr io.Writer, client *asc.Client, appID, appInfoID, appInfoFlag string) (string, error) {
	if strings.TrimSpace(appInfoID) != "" {
		return strings.TrimSpace(appInfoID), nil
	}
	if strings.TrimSpace(appID) == "" {
		return "", fmt.Errorf("app id is %w", inputerror.ErrRequired)
	}

	resp, err := client.GetAppInfos(ctx, appID)
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", fmt.Errorf("empty app infos response for app %q", appID)
	}
	pageHasNext := strings.TrimSpace(resp.Links.Next) != ""
	if pageHasNext {
		return "", MarkAmbiguousSelectionSample(AmbiguousAppInfoError(appID, appInfoFlag, asc.AppInfoCandidates(resp.Data)))
	}
	if len(resp.Data) == 0 {
		return "", fmt.Errorf("no app info found for app %q", appID)
	}
	candidates := asc.AppInfoCandidates(resp.Data)
	if current := asc.CurrentAppInfoCandidates(candidates); len(current) > 0 {
		candidates = current
	}
	if len(candidates) == 1 {
		return candidates[0].ID, nil
	}
	if selected, ok := AutoSelectAppInfo(candidates); ok {
		printAppInfoAutoSelected(stderr, appID, selected)
		return selected.ID, nil
	}
	return "", AmbiguousAppInfoError(appID, appInfoFlag, candidates)
}

// AutoSelectAppInfo picks the app info for the app's next version when an app
// has several current ones: the one prepared for submission, else the only
// one that is not live. That app info is shared by every platform, so its
// state follows the next version through review (WAITING_FOR_REVIEW,
// IN_REVIEW, REJECTED, ...).
func AutoSelectAppInfo(candidates []asc.AppInfoCandidate) (asc.AppInfoCandidate, bool) {
	id, _, ok := asc.AutoResolveAppInfoIDByVersionState(candidates, "PREPARE_FOR_SUBMISSION")
	if !ok {
		return asc.AppInfoCandidate{}, false
	}
	return appInfoCandidateByID(candidates, id)
}

// AutoResolveVersionAppInfoID resolves the app info backing a version in
// versionState and writes the auto-selection notice to stderr when no app info
// matched that state and the sole non-live one was picked instead.
func AutoResolveVersionAppInfoID(stderr io.Writer, appID string, candidates []asc.AppInfoCandidate, versionState string) (string, bool) {
	id, fallback, ok := asc.AutoResolveAppInfoIDByVersionState(candidates, versionState)
	if ok && fallback {
		if selected, found := appInfoCandidateByID(candidates, id); found {
			printAppInfoAutoSelected(stderr, appID, selected)
		}
	}
	return id, ok
}

func appInfoCandidateByID(candidates []asc.AppInfoCandidate, id string) (asc.AppInfoCandidate, bool) {
	for _, candidate := range candidates {
		if candidate.ID == id {
			return candidate, true
		}
	}
	return asc.AppInfoCandidate{}, false
}

func printAppInfoAutoSelected(stderr io.Writer, appID string, selected asc.AppInfoCandidate) {
	fmt.Fprintf(stderr, "Multiple app infos found for app %s, auto-selected %s (%s).\n", appID, selected.ID, selected.State)
}

// ResolveOwnedAppInfoID resolves the app info ID and verifies that an explicit
// override belongs to the requested app. The auto-selection notice goes to d's
// stderr.
func (d *Deps) ResolveOwnedAppInfoID(ctx context.Context, client *asc.Client, appID, appInfoID string) (string, error) {
	return d.ResolveAppInfoIDWithFlag(ctx, client, appID, appInfoID, "--app-info")
}

func resolveOwnedAppInfoIDTo(ctx context.Context, stderr io.Writer, client *asc.Client, appID, appInfoID, appInfoFlag string) (string, error) {
	resolvedAppID := strings.TrimSpace(appID)
	if resolvedAppID != "" {
		var err error
		resolvedAppID, err = ResolveAppIDWithExactLookup(ctx, client, resolvedAppID)
		if err != nil {
			return "", err
		}
	}

	if resolvedAppID != "" {
		ctx = asc.WithNoRedirectReads(ctx)
	}
	resolvedAppInfoID, err := resolveAppInfoIDUncheckedTo(ctx, stderr, client, resolvedAppID, appInfoID, appInfoFlag)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(appInfoID) == "" || resolvedAppID == "" {
		return resolvedAppInfoID, nil
	}

	ownerAppID, err := ReadAppInfoAppID(ctx, client, resolvedAppInfoID)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(strings.TrimSpace(ownerAppID), resolvedAppID) {
		return "", &AppScopeMismatchError{Err: fmt.Errorf("app info %q belongs to app %q, not %q", resolvedAppInfoID, ownerAppID, resolvedAppID), OwnerAppID: ownerAppID, SelectedAppID: resolvedAppID}
	}
	return resolvedAppInfoID, nil
}

// ReadAppInfoAppID returns the ID of the app that owns appInfoID.
func ReadAppInfoAppID(ctx context.Context, client *asc.Client, appInfoID string) (string, error) {
	resp, err := client.GetAppInfo(ctx, appInfoID, asc.WithAppInfoInclude([]string{"app"}))
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", fmt.Errorf("empty app info response for app info %q", appInfoID)
	}
	if resp.Data.Type != asc.ResourceTypeAppInfos {
		return "", fmt.Errorf("expected resource type %q, got %q when reading app info %q", asc.ResourceTypeAppInfos, resp.Data.Type, appInfoID)
	}
	if resp.Data.ID != appInfoID {
		return "", fmt.Errorf("expected app info %q, got %q", appInfoID, resp.Data.ID)
	}
	return asc.AppInfoAppID(resp)
}
