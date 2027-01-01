package shared

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

// Version-resolution diagnostics run after a lookup or create has already
// failed, and before a dry run plans to create a version. They read the app's versions, every page within a fixed
// time budget, so the error can name what exists instead of leaving the
// caller to guess. The read is best effort: when any page fails or the budget
// runs out, the original error is returned unchanged.
const (
	appStoreVersionDiagnosticPageLimit = 200
	appStoreVersionDiagnosticShown     = 10
	appStoreVersionDiagnosticBudget    = 5 * time.Second
)

// appStoreVersionEditableStates lists states whose version string can still be
// changed with asc versions update, so the version can be renamed instead of
// creating another one.
var appStoreVersionEditableStates = map[string]struct{}{
	"DEVELOPER_REJECTED":     {},
	"INVALID_BINARY":         {},
	"METADATA_REJECTED":      {},
	"PREPARE_FOR_SUBMISSION": {},
	"READY_FOR_REVIEW":       {},
	"REJECTED":               {},
}

// appStoreVersionSettledStates lists states of versions that are live or no
// longer in progress. Any other known state is an unreleased version, which
// is what App Store Connect refuses to stack another new version on.
var appStoreVersionSettledStates = map[string]struct{}{
	"DEVELOPER_REMOVED_FROM_SALE": {},
	"NOT_APPLICABLE":              {},
	"PREORDER_READY_FOR_SALE":     {},
	"READY_FOR_DISTRIBUTION":      {},
	"READY_FOR_SALE":              {},
	"REMOVED_FROM_SALE":           {},
	"REPLACED_WITH_NEW_VERSION":   {},
}

type appStoreVersionDiagnosticRow struct {
	ID              string
	VersionString   string
	Platform        string
	State           string
	createdAt       time.Time
	hasCreatedAt    bool
	exactReadTarget bool
}

type appStoreVersionDiagnosticListing struct {
	Rows []appStoreVersionDiagnosticRow
}

// AppStoreVersionRetryCommand formats exact replacement flags for one version
// and platform from a diagnostic listing. Its arguments have already been
// bounded and sanitized for display.
type AppStoreVersionRetryCommand func(version, platform string) string

// WithAppStoreVersionNotFoundDiagnostics appends the app's existing App Store
// versions, newest first, and the command that targets or creates the
// requested version to a "version not found" error. An empty platform lists
// every platform. The returned error keeps notFound's classification; when
// the extra read fails, notFound is returned unchanged.
func WithAppStoreVersionNotFoundDiagnostics(ctx context.Context, client *asc.Client, appID, version, platform string, notFound error) error {
	return withAppStoreVersionNotFoundDiagnostics(ctx, client, appID, version, platform, nil, notFound)
}

// WithAppStoreVersionNotFoundReadDiagnostics appends an exact read retry to a
// "version not found" error. Unlike the default write-oriented diagnostics,
// it never suggests creating or renaming a version. When the listing cannot
// identify one exact version and platform, it says so instead of guessing.
func WithAppStoreVersionNotFoundReadDiagnostics(ctx context.Context, client *asc.Client, appID, version, platform string, retryCommand AppStoreVersionRetryCommand, notFound error) error {
	return withAppStoreVersionNotFoundDiagnostics(ctx, client, appID, version, platform, retryCommand, notFound)
}

func withAppStoreVersionNotFoundDiagnostics(ctx context.Context, client *asc.Client, appID, version, platform string, retryCommand AppStoreVersionRetryCommand, notFound error) error {
	if notFound == nil {
		return nil
	}
	appID = strings.TrimSpace(appID)
	version = strings.TrimSpace(version)
	platform = strings.ToUpper(strings.TrimSpace(platform))
	listing, err := readAppStoreVersionDiagnosticListing(ctx, client, appID, platform)
	if err != nil {
		return withAppStoreVersionNotFoundRecovery(notFound)
	}

	safeAppID := sanitizeAmbiguousText(appID)
	safeVersion := sanitizeAmbiguousText(version)
	safePlatform := sanitizeAmbiguousText(platform)
	lines := make([]string, 0, appStoreVersionDiagnosticShown+4)
	if len(listing.Rows) == 0 {
		if retryCommand != nil {
			lines = append(lines, noExistingAppStoreVersionReadLine(safeVersion, safePlatform))
		} else if safePlatform == "" {
			lines = append(lines, fmt.Sprintf("App %q has no App Store versions. Create one: asc versions create --app %q --version %q --platform PLATFORM", safeAppID, safeAppID, safeVersion))
		} else {
			lines = append(lines, noAppStoreVersionsOnPlatformLine(ctx, client, appID, safeAppID, safeVersion, safePlatform))
		}
		return withAppStoreVersionNotFoundRecovery(appendAppStoreVersionDiagnostics(notFound, lines))
	}

	if safePlatform == "" {
		lines = append(lines, fmt.Sprintf("Existing App Store versions for app %q (newest first):", safeAppID))
	} else {
		lines = append(lines, fmt.Sprintf("Existing App Store versions for app %q on %s (newest first):", safeAppID, safePlatform))
	}
	lines = append(lines, formatAppStoreVersionDiagnosticRows(listing, safeAppID, safePlatform)...)

	if retryCommand != nil {
		lines = append(lines, appStoreVersionReadRetryLine(listing, safeVersion, safePlatform, retryCommand))
	} else if same, found := equivalentAppStoreVersionRow(listing.Rows, safeVersion); found {
		lines = append(lines, fmt.Sprintf("%s is the same version number written differently. Retry with version %s on %s.", same.VersionString, same.VersionString, same.Platform))
	} else if safePlatform == "" {
		lines = append(lines, "Retry with one of the listed version strings and its platform.")
	} else if editable, found := newestEditableAppStoreVersion(listing.Rows); found {
		lines = append(lines, fmt.Sprintf(
			"Retry with one of the listed version strings, or, if editable version %s is the release you meant, rename it: asc versions update --version-id %q --version %q",
			editable.VersionString, editable.ID, safeVersion,
		))
	} else {
		lines = append(lines, fmt.Sprintf("Retry with one of the listed version strings, or create it: %s", versionsCreateCommand(safeAppID, safeVersion, safePlatform)))
	}
	result := withAppStoreVersionNotFoundRecovery(appendAppStoreVersionDiagnostics(notFound, lines))
	var exact []appStoreVersionDiagnosticRow
	for _, row := range listing.Rows {
		if row.exactReadTarget && row.ID != "" && row.VersionString == version && (platform == "" || row.Platform == platform) {
			exact = append(exact, row)
		}
	}
	if len(exact) == 1 {
		// A list can lag behind a rename, so read the version itself.
		if current, err := ResolveOwnedAppStoreVersionByID(ctx, client, appID, exact[0].ID, platform); err == nil && strings.TrimSpace(current.Attributes.VersionString) == version {
			return &listedAppStoreVersionError{error: result, version: current}
		}
	}
	return result
}

// listedAppStoreVersionError is a version that the filtered lookup did not
// return although the app's version list has exactly one with that version
// string and platform, as can happen right after it was created.
type listedAppStoreVersionError struct {
	error
	version asc.Resource[asc.AppStoreVersionAttributes]
}

func (e *listedAppStoreVersionError) Unwrap() error { return e.error }

// ListedAppStoreVersion returns the version that notFound's listing has under
// the exact version string and platform the caller asked for.
func ListedAppStoreVersion(notFound error) (id, state, platform string, ok bool) {
	listed, ok := errors.AsType[*listedAppStoreVersionError](notFound)
	if !ok {
		return "", "", "", false
	}
	return listed.version.ID, asc.ResolveAppStoreVersionState(listed.version.Attributes), string(listed.version.Attributes.Platform), true
}

// appStoreVersionNotFoundJSONHint is the JSON error's fixed recovery for a
// missing version. The text error carries the listing and exact retry values;
// the JSON hint stays source-defined, so it names placeholders only.
const appStoreVersionNotFoundJSONHint = "No App Store version matches this --version on this --platform. List the app's versions with asc versions list --app APP_ID --platform PLATFORM --output json, then retry with an exact data[].attributes.versionString and its platform."

// withAppStoreVersionNotFoundRecovery classifies a missing version as a
// resource_not_found on --version with a fixed JSON recovery hint.
func withAppStoreVersionNotFoundRecovery(err error) error {
	return WithDiagnostic(WithJSONRecoveryHint(err, appStoreVersionNotFoundJSONHint), DiagnosticResourceNotFound, "--version")
}

// WithNoDefaultAppStoreVersionReadDiagnostics appends the app's versions on
// every platform to a failed default-version selection for a read, which
// considers only editable and live versions, and the exact retry when one
// listed version can be read. An empty or failed listing returns notFound.
// notFound keeps its own classification and JSON hint, since the caller
// passed no --version or --platform to blame.
func WithNoDefaultAppStoreVersionReadDiagnostics(ctx context.Context, client *asc.Client, appID string, retryCommand AppStoreVersionRetryCommand, notFound error) error {
	appID = strings.TrimSpace(appID)
	listing, err := readAppStoreVersionDiagnosticListing(ctx, client, appID, "")
	if err != nil || len(listing.Rows) == 0 {
		return notFound
	}
	safeAppID := sanitizeAmbiguousText(appID)
	lines := []string{fmt.Sprintf("Existing App Store versions for app %q (newest first):", safeAppID)}
	lines = append(lines, formatAppStoreVersionDiagnosticRows(listing, safeAppID, "")...)
	var targets []appStoreVersionDiagnosticRow
	for _, row := range listing.Rows {
		platform, err := NormalizeAppStoreVersionPlatform(row.Platform)
		if err == nil && row.exactReadTarget && IsAppStoreVersionString(row.VersionString) {
			row.Platform = platform
			targets = append(targets, row)
		}
	}
	if len(targets) == 1 {
		lines = append(lines, "Retry with that version: "+retryCommand(targets[0].VersionString, targets[0].Platform))
	} else {
		lines = append(lines, "Retry with one of the listed version strings and its platform.")
	}
	return appendAppStoreVersionDiagnostics(notFound, lines)
}

func noExistingAppStoreVersionReadLine(version, platform string) string {
	if platform == "" {
		return fmt.Sprintf("No existing App Store versions match version %q; no exact version and platform are available to retry.", version)
	}
	return fmt.Sprintf("No existing App Store versions match version %q on %s; no exact version is available to retry.", version, platform)
}

func appStoreVersionReadRetryLine(listing appStoreVersionDiagnosticListing, safeVersion, safePlatform string, retryCommand AppStoreVersionRetryCommand) string {
	var candidates, exact []appStoreVersionDiagnosticRow
	for _, row := range listing.Rows {
		platform, err := NormalizeAppStoreVersionPlatform(row.Platform)
		if err != nil || !row.exactReadTarget || !IsAppStoreVersionString(row.VersionString) || (safePlatform != "" && platform != safePlatform) {
			continue
		}
		row.Platform = platform
		candidates = append(candidates, row)
		if row.VersionString == safeVersion {
			exact = append(exact, row)
		}
	}

	if len(exact) == 1 {
		return fmt.Sprintf("Retry with the exact existing version and platform: %s", retryCommand(exact[0].VersionString, exact[0].Platform))
	}
	if len(exact) > 1 {
		platforms := make([]string, 0, len(exact))
		for _, row := range exact {
			if !slices.Contains(platforms, row.Platform) {
				platforms = append(platforms, row.Platform)
			}
		}
		if len(platforms) > 1 {
			return fmt.Sprintf("Version %q exists on multiple platforms (%s); retry with --platform set to one of them.", safeVersion, strings.Join(platforms, ", "))
		}
		return fmt.Sprintf("Version %q has multiple matching entries on %s; use the intended listed version ID.", safeVersion, platforms[0])
	}

	if same, found := equivalentAppStoreVersionRow(candidates, safeVersion); found {
		candidates = []appStoreVersionDiagnosticRow{same}
	}

	scope := ""
	if safePlatform != "" {
		scope = " on " + safePlatform
	}
	switch len(candidates) {
	case 0:
		return noExistingAppStoreVersionReadLine(safeVersion, safePlatform)
	case 1:
		row := candidates[0]
		return fmt.Sprintf("No existing App Store version exactly matches %q%s; retry with the exact existing version and platform: %s", safeVersion, scope, retryCommand(row.VersionString, row.Platform))
	default:
		return fmt.Sprintf("No existing App Store version exactly matches %q%s; retry with one of the exact listed version strings and its platform.", safeVersion, scope)
	}
}

// WithAppStoreVersionCreateConflictDiagnostics explains an HTTP 409 from
// POST /v1/appStoreVersions. Apple answers both a reused version string and a
// platform that already has an unreleased version with "You cannot create a
// new version of the App in the current state.", so this reads the platform's
// versions and names the existing version with that string or the unreleased
// versions, with the command that reuses, renames, or releases each one. It
// reports current state without claiming which version caused the rejection.
// Other failures, and a failed diagnostic read, return createErr unchanged.
func WithAppStoreVersionCreateConflictDiagnostics(ctx context.Context, client *asc.Client, appID, version, platform string, createErr error) error {
	return withAppStoreVersionCreateConflictDiagnostics(ctx, client, appID, version, platform, func(string) string {
		return "Reuse it with --if-exists skip or --if-exists update, or inspect it"
	}, true, createErr)
}

// WithAppStoreVersionCreateConflictRerunDiagnostics explains the same 409 for
// commands such as release stage that can rerun to reuse an editable version.
// Settled duplicates need a new version number; other states require inspection.
func WithAppStoreVersionCreateConflictRerunDiagnostics(ctx context.Context, client *asc.Client, appID, version, platform string, createErr error) error {
	return withAppStoreVersionCreateConflictDiagnostics(ctx, client, appID, version, platform, rerunDuplicateGuidance, false, createErr)
}

// PlannedAppStoreVersionCreateConflict is the dry-run counterpart of
// WithAppStoreVersionCreateConflictRerunDiagnostics, for a plan that would
// create the version: it reads the platform's versions and, when one is not
// live yet, returns an error classified as asc.ErrConflict that names them
// with the same lines a refused create gets. It returns nil when no
// unreleased version is listed, or when the read fails, so the plan stands;
// a failed read is reported on stderr so the unchecked plan is visible.
func PlannedAppStoreVersionCreateConflict(ctx context.Context, stderr io.Writer, client *asc.Client, appID, version, platform string) error {
	conflict, err := readAppStoreVersionCreateConflict(ctx, client, appID, version, platform, func(string) string {
		return "Inspect it"
	})
	if err != nil {
		fmt.Fprintf(stderr, "Warning: could not read the %s versions to check that creating version %q would not be refused; the plan to create it is unchecked: %s\n",
			sanitizeAmbiguousText(strings.ToUpper(platform)), sanitizeAmbiguousText(version), sanitizeAmbiguousText(err.Error(), AmbiguousDiagnosticTextLimit))
		return nil
	}
	if !conflict.unreleased {
		return nil
	}
	refusal := NewErrorWithCause(
		fmt.Errorf("would create version %q on %s, which App Store Connect usually refuses while another version is not live yet", conflict.version, conflict.platform),
		asc.ErrConflict,
	)
	return appendAppStoreVersionDiagnostics(refusal, conflict.lines)
}

// rerunDuplicateGuidance tells a command that can rerun what to do with the
// version that already has the requested string. Settled duplicates need a
// new version number; other states require inspection.
func rerunDuplicateGuidance(state string) string {
	if _, settled := appStoreVersionSettledStates[state]; settled {
		return "Choose a new version number, or inspect it"
	}
	if _, editable := appStoreVersionEditableStates[state]; editable {
		return "Run the command again to use it, or inspect it"
	}
	return "Inspect it"
}

// WithAppStoreVersionCreateConflictInspectDiagnostics explains the same 409
// without suggesting a rerun that would repeat publish appstore's upload.
func WithAppStoreVersionCreateConflictInspectDiagnostics(ctx context.Context, client *asc.Client, appID, version, platform string, createErr error) error {
	return withAppStoreVersionCreateConflictDiagnostics(ctx, client, appID, version, platform, func(string) string {
		return "Inspect it"
	}, false, createErr)
}

// diagnostic classifies the conflict by what the platform's versions show,
// since App Store Connect answers each case with the same 409: the requested
// version string is taken, an editable draft is open, a version is in
// progress, or nothing visible explains the refusal.
func (conflict appStoreVersionCreateConflict) diagnostic() (DiagnosticCode, string) {
	switch {
	case conflict.duplicate:
		return DiagnosticResourceConflict, "--version"
	case conflict.editable:
		return DiagnosticResourceConflict, "--platform"
	case conflict.unreleased:
		return DiagnosticStateNotReady, "--platform"
	}
	return DiagnosticDependencyFailed, ""
}

// withAppStoreVersionCreateConflictDiagnostics explains the 409 for every
// variant. duplicateGuidance returns, for the state of the version that
// already has the requested string, what to do with that version.
func withAppStoreVersionCreateConflictDiagnostics(ctx context.Context, client *asc.Client, appID, version, platform string, duplicateGuidance func(state string) string, allowIfExists bool, createErr error) error {
	var apiErr *asc.APIError
	if createErr == nil || !errors.As(createErr, &apiErr) || apiErr == nil || apiErr.StatusCode != http.StatusConflict {
		return createErr
	}
	conflict, err := readAppStoreVersionCreateConflict(ctx, client, appID, version, platform, duplicateGuidance)
	if err != nil {
		return createErr
	}
	code, parameter := conflict.diagnostic()
	annotated := WithDiagnostic(appendAppStoreVersionDiagnostics(createErr, conflict.lines), code, parameter)
	if jsonHint := versionsCreateConflictJSONHint(conflict, allowIfExists); jsonHint != "" {
		return WithJSONRecoveryHint(annotated, jsonHint)
	}
	return annotated
}

// appStoreVersionCreateConflict is what the platform's versions say about
// creating a version: the lines naming the version that already has the
// requested string and those not live yet, whether any is not live yet,
// whether a version already has the requested string, and whether the
// first version not live yet is still editable, and its state.
type appStoreVersionCreateConflict struct {
	version, platform string
	lines             []string
	unreleased        bool
	duplicate         bool
	editable          bool
	unreleasedState   string
}

func versionsCreateConflictJSONHint(conflict appStoreVersionCreateConflict, allowIfExists bool) JSONHint {
	switch {
	case conflict.duplicate && allowIfExists:
		return "This version already exists on the selected platform. Reuse it with --if-exists skip or --if-exists update, or inspect versions with asc versions list --app APP_ID."
	case conflict.duplicate:
		return "This version already exists on the selected platform. Check existing versions with asc versions list --app APP_ID."
	case conflict.editable:
		return "An editable unreleased version usually blocks creating another version. Rename it with asc versions update --version-id VERSION_ID --version VERSION, or list versions with asc versions list --app APP_ID."
	case conflict.unreleased:
		return inFlightAppStoreVersionJSONHint(conflict.unreleasedState)
	default:
		return "Check existing versions with asc versions list --app APP_ID or active review submissions with asc review submissions-list --app APP_ID. An expired or unaccepted agreement may also cause this: asc web business agreements list."
	}
}

// readAppStoreVersionCreateConflict reads the platform's versions and explains
// them for a create of version. It fails without a platform or when the
// read fails. duplicateGuidance returns, for the state of the version that
// already has the requested string, what to do with that version.
func readAppStoreVersionCreateConflict(ctx context.Context, client *asc.Client, appID, version, platform string, duplicateGuidance func(state string) string) (appStoreVersionCreateConflict, error) {
	appID = strings.TrimSpace(appID)
	version = strings.TrimSpace(version)
	platform = strings.ToUpper(strings.TrimSpace(platform))
	if platform == "" {
		return appStoreVersionCreateConflict{}, fmt.Errorf("platform is %w", inputerror.ErrRequired)
	}
	listing, err := readAppStoreVersionDiagnosticListing(ctx, client, appID, platform)
	if err != nil {
		return appStoreVersionCreateConflict{}, err
	}

	safeAppID := sanitizeAmbiguousText(appID)
	safeVersion := sanitizeAmbiguousText(version)
	safePlatform := sanitizeAmbiguousText(platform)
	lines := make([]string, 0, 4)
	duplicateID := ""
	for _, row := range listing.Rows {
		if row.VersionString == safeVersion {
			duplicateID = row.ID
			lines = append(lines, fmt.Sprintf(
				"Version %q already exists on %s as %s (%s). %s: asc versions view --version-id %q",
				safeVersion, safePlatform, row.ID, diagnosticStateLabel(row.State), duplicateGuidance(row.State), row.ID,
			))
			break
		}
	}

	unreleased := make([]appStoreVersionDiagnosticRow, 0, 1)
	for _, row := range listing.Rows {
		if row.ID != duplicateID && isUnreleasedAppStoreVersionState(row.State) {
			unreleased = append(unreleased, row)
		}
	}
	editable, unreleasedState := false, ""
	if len(unreleased) > 0 {
		unreleasedState = unreleased[0].State
		_, editable = appStoreVersionEditableStates[unreleasedState]
		lines = append(lines, fmt.Sprintf("%s versions that are not live yet (an unreleased version usually blocks creating another):", safePlatform))
		lines = append(lines, formatAppStoreVersionDiagnosticRows(appStoreVersionDiagnosticListing{Rows: unreleased}, safeAppID, safePlatform)...)
		lines = append(lines, unreleasedAppStoreVersionGuidance(unreleased[0], safeAppID, safeVersion))
	} else if duplicateID == "" {
		lines = append(lines, fmt.Sprintf("No unreleased %s version was found; review every version: asc versions list --app %q --platform %s", safePlatform, safeAppID, safePlatform),
			"An expired or unaccepted agreement may also cause this; list the agreements: asc web business agreements list")
	}
	return appStoreVersionCreateConflict{
		version:         safeVersion,
		platform:        safePlatform,
		lines:           lines,
		unreleased:      len(unreleased) > 0,
		duplicate:       duplicateID != "",
		editable:        editable,
		unreleasedState: unreleasedState,
	}, nil
}

func readAppStoreVersionDiagnosticListing(ctx context.Context, client *asc.Client, appID, platform string) (appStoreVersionDiagnosticListing, error) {
	if client == nil || appID == "" {
		return appStoreVersionDiagnosticListing{}, fmt.Errorf("app ID is %w", inputerror.ErrRequired)
	}
	if err := ctx.Err(); err != nil {
		return appStoreVersionDiagnosticListing{}, err
	}
	diagnosticCtx, cancel := context.WithTimeout(asc.WithNoRedirectReads(ctx), appStoreVersionDiagnosticBudget)
	defer cancel()

	opts := []asc.AppStoreVersionsOption{asc.Limit[asc.AppStoreVersionsOption](appStoreVersionDiagnosticPageLimit)}
	if platform != "" {
		opts = append(opts, asc.WithAppStoreVersionsPlatforms([]string{platform}))
	}
	firstPage, err := client.GetAppStoreVersions(diagnosticCtx, appID, opts...)
	if err != nil {
		return appStoreVersionDiagnosticListing{}, err
	}
	if firstPage == nil {
		return appStoreVersionDiagnosticListing{}, errors.New("empty app store versions response")
	}
	// "Newest" guidance is only sound over every version: one page of an
	// unordered collection can miss the newest or the matching version. Read
	// every page within the budget, or give up and keep the original error.
	expectedPath := fmt.Sprintf("/v1/apps/%s/appStoreVersions", appID)
	allPages, err := asc.PaginateAll(diagnosticCtx, firstPage, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		continuation, err := client.ValidateNoRedirectReadContinuation(pageCtx, nextURL, expectedPath)
		if err != nil {
			return nil, err
		}
		return client.GetAppStoreVersions(pageCtx, appID, asc.NextURL[asc.AppStoreVersionsOption](continuation))
	})
	if err != nil {
		return appStoreVersionDiagnosticListing{}, err
	}
	resp, ok := allPages.(*asc.AppStoreVersionsResponse)
	if !ok || resp == nil {
		return appStoreVersionDiagnosticListing{}, fmt.Errorf("unexpected app store versions response %T", allPages)
	}

	rows := make([]appStoreVersionDiagnosticRow, 0, len(resp.Data))
	for _, item := range resp.Data {
		row := appStoreVersionDiagnosticRow{
			ID:            sanitizeAmbiguousText(item.ID, AmbiguousDiagnosticTextLimit),
			VersionString: sanitizeAmbiguousText(item.Attributes.VersionString, AmbiguousDiagnosticTextLimit),
			Platform:      sanitizeAmbiguousText(string(item.Attributes.Platform), AmbiguousDiagnosticTextLimit),
			State:         strings.ToUpper(sanitizeAmbiguousText(ResolveAppStoreVersionState(item.Attributes), AmbiguousDiagnosticTextLimit)),
		}
		row.exactReadTarget = row.VersionString == item.Attributes.VersionString && row.Platform == string(item.Attributes.Platform)
		if createdAt, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(item.Attributes.CreatedDate)); parseErr == nil {
			row.createdAt = createdAt
			row.hasCreatedAt = true
		}
		rows = append(rows, row)
	}
	// Apple does not document the collection order and the endpoint has no
	// sort parameter, so order by createdDate here. Versions without a
	// parsable createdDate keep their response order after the dated ones.
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].hasCreatedAt != rows[j].hasCreatedAt {
			return rows[i].hasCreatedAt
		}
		return rows[i].createdAt.After(rows[j].createdAt)
	})
	return appStoreVersionDiagnosticListing{Rows: rows}, nil
}

func formatAppStoreVersionDiagnosticRows(listing appStoreVersionDiagnosticListing, safeAppID, safePlatform string) []string {
	shown := listing.Rows
	if len(shown) > appStoreVersionDiagnosticShown {
		shown = shown[:appStoreVersionDiagnosticShown]
	}
	versionWidth, platformWidth, stateWidth := 0, 0, 0
	for _, row := range shown {
		versionWidth = max(versionWidth, len(diagnosticVersionLabel(row.VersionString)))
		platformWidth = max(platformWidth, len(diagnosticPlatformLabel(row.Platform)))
		stateWidth = max(stateWidth, len(diagnosticStateLabel(row.State)))
	}
	lines := make([]string, 0, len(shown)+1)
	for _, row := range shown {
		lines = append(lines, fmt.Sprintf(
			"  %-*s  %-*s  %-*s  %s",
			versionWidth, diagnosticVersionLabel(row.VersionString),
			platformWidth, diagnosticPlatformLabel(row.Platform),
			stateWidth, diagnosticStateLabel(row.State),
			diagnosticIDLabel(row.ID),
		))
	}

	if remaining := len(listing.Rows) - len(shown); remaining > 0 {
		listCommand := fmt.Sprintf("asc versions list --app %q", safeAppID)
		if safePlatform != "" {
			listCommand += " --platform " + safePlatform
		}
		lines = append(lines, fmt.Sprintf("  ... and %d more; list every version: %s --paginate", remaining, listCommand))
	}
	return lines
}

// equivalentAppStoreVersionRow returns the only row whose version string is
// another spelling of version, such as 1.0.0 for 1.0.
func equivalentAppStoreVersionRow(rows []appStoreVersionDiagnosticRow, version string) (appStoreVersionDiagnosticRow, bool) {
	var match appStoreVersionDiagnosticRow
	found := false
	for _, row := range rows {
		platform, err := NormalizeAppStoreVersionPlatform(row.Platform)
		if err != nil || !row.exactReadTarget || row.VersionString == version || !IsEquivalentAppStoreVersion(version, row.VersionString) {
			continue
		}
		row.Platform = platform
		if found {
			return appStoreVersionDiagnosticRow{}, false
		}
		match, found = row, true
	}
	return match, found
}

func newestEditableAppStoreVersion(rows []appStoreVersionDiagnosticRow) (appStoreVersionDiagnosticRow, bool) {
	for _, row := range rows {
		if _, ok := appStoreVersionEditableStates[row.State]; ok && row.ID != "" {
			return row, true
		}
	}
	return appStoreVersionDiagnosticRow{}, false
}

func isUnreleasedAppStoreVersionState(state string) bool {
	if _, known := appStoreVersionStates[state]; !known {
		return false
	}
	_, settled := appStoreVersionSettledStates[state]
	return !settled
}

func unreleasedAppStoreVersionGuidance(row appStoreVersionDiagnosticRow, safeAppID, safeVersion string) string {
	if _, editable := appStoreVersionEditableStates[row.State]; editable {
		return fmt.Sprintf(
			"To ship %q from editable version %s, rename it: asc versions update --version-id %q --version %q",
			safeVersion, row.VersionString, row.ID, safeVersion,
		)
	}
	return inFlightAppStoreVersionGuidance(row, safeAppID)
}

// InFlightAppStoreVersionGuidance gives the next step for a version that is
// not live yet, which keeps App Store Connect from creating another version
// on its platform. It reports false for a live, settled or unknown state.
func InFlightAppStoreVersionGuidance(appID, id, versionString, state string) (string, bool) {
	if !isUnreleasedAppStoreVersionState(state) {
		return "", false
	}
	return inFlightAppStoreVersionGuidance(appStoreVersionDiagnosticRow{ID: id, VersionString: versionString, State: state}, appID), true
}

// CancelApprovedReleaseAdvice is the way back from PENDING_DEVELOPER_RELEASE.
// The App Store Connect API can only request the release.
const CancelApprovedReleaseAdvice = "To change or drop it instead, you may be able to choose Cancel This Release on the version's page in App Store Connect."

func inFlightAppStoreVersionGuidance(row appStoreVersionDiagnosticRow, appID string) string {
	switch row.State {
	case "PENDING_DEVELOPER_RELEASE":
		return fmt.Sprintf("Version %s is approved and waiting for release; release it: asc versions release --version-id %q --confirm. "+CancelApprovedReleaseAdvice, row.VersionString, row.ID)
	case "WAITING_FOR_EXPORT_COMPLIANCE":
		return fmt.Sprintf("Version %s is waiting for its build's export compliance answer; find the build with asc versions view --version-id %q --include-build, then answer it: asc builds update --build-id BUILD_ID --uses-non-exempt-encryption=false (or =true with an encryption declaration)", row.VersionString, row.ID)
	case "READY_FOR_REVIEW":
		return fmt.Sprintf("Version %s is in a review submission that is not submitted yet; submit it, or remove it from that submission to edit it. See the submission and its next step: asc review status --app %q --version-id %q", row.VersionString, appID, row.ID)
	case "PENDING_CONTRACT":
		return fmt.Sprintf("Version %s is waiting for an App Store Connect agreement; list the agreements to accept: asc web business agreements list", row.VersionString)
	}
	return fmt.Sprintf("Version %s is %s; wait until review finishes or it is released, or inspect it: asc versions view --version-id %q", row.VersionString, row.State, row.ID)
}

// inFlightAppStoreVersionJSONHint is the JSON counterpart of
// inFlightAppStoreVersionGuidance for a version that blocks a create.
func inFlightAppStoreVersionJSONHint(state string) JSONHint {
	switch state {
	case "PENDING_DEVELOPER_RELEASE":
		return "A version that is approved and waiting for release blocks creating another version. Find it with asc versions list --app APP_ID, then release it with asc versions release --version-id VERSION_ID --confirm. " + CancelApprovedReleaseAdvice
	case "WAITING_FOR_EXPORT_COMPLIANCE":
		return "A version waiting for its build's export compliance answer blocks creating another version. Find the build with asc versions view --version-id VERSION_ID --include-build, then answer it with asc builds update --build-id BUILD_ID --uses-non-exempt-encryption=false (or =true with an encryption declaration)."
	case "PENDING_CONTRACT":
		return "A version waiting for an App Store Connect agreement blocks creating another version. List the agreements to accept with asc web business agreements list."
	}
	return "A version that is not live yet and can no longer be edited usually blocks creating another version. Check its state with asc versions list --app APP_ID, then wait until review finishes or it is released, or inspect it with asc versions view --version-id VERSION_ID."
}

// noAppStoreVersionsOnPlatformLine explains an empty platform listing. The
// platform is often the IOS default rather than the caller's choice, so a
// create suggestion could add a platform the app never shipped on. When the
// app has versions on other platforms, point at --platform first.
func noAppStoreVersionsOnPlatformLine(ctx context.Context, client *asc.Client, appID, safeAppID, safeVersion, safePlatform string) string {
	createCommand := versionsCreateCommand(safeAppID, safeVersion, safePlatform)
	listing, err := readAppStoreVersionDiagnosticListing(ctx, client, appID, "")
	var withVersion, others []string
	if err == nil {
		for _, row := range listing.Rows {
			if row.Platform == "" || row.Platform == safePlatform {
				continue
			}
			others = append(others, row.Platform)
			if row.VersionString == safeVersion {
				withVersion = append(withVersion, row.Platform)
			}
		}
	}
	slices.Sort(withVersion)
	withVersion = slices.Compact(withVersion)
	slices.Sort(others)
	others = slices.Compact(others)

	switch {
	case len(withVersion) > 0:
		return fmt.Sprintf("App %q has no App Store versions on %s, but version %q exists on %s. %s.", safeAppID, safePlatform, safeVersion, strings.Join(withVersion, ", "), retryWithPlatform(withVersion))
	case len(others) > 0:
		return fmt.Sprintf("App %q has no App Store versions on %s; it has versions on %s. %s, or create one on %s: %s", safeAppID, safePlatform, strings.Join(others, ", "), retryWithPlatform(others), safePlatform, createCommand)
	default:
		return fmt.Sprintf("App %q has no App Store versions on %s. Create one: %s", safeAppID, safePlatform, createCommand)
	}
}

func retryWithPlatform(platforms []string) string {
	if len(platforms) == 1 {
		return "Retry with --platform " + platforms[0]
	}
	return "Retry with --platform set to one of them"
}

func versionsCreateCommand(safeAppID, safeVersion, safePlatform string) string {
	return fmt.Sprintf("asc versions create --app %q --version %q --platform %s", safeAppID, safeVersion, safePlatform)
}

func appendAppStoreVersionDiagnostics(original error, lines []string) error {
	if len(lines) == 0 {
		return original
	}
	return NewErrorWithCause(
		errors.New(original.Error()+"\n"+strings.Join(lines, "\n")),
		original,
	)
}

func diagnosticVersionLabel(value string) string {
	return diagnosticLabel(value, "<no version>")
}

func diagnosticPlatformLabel(value string) string {
	return diagnosticLabel(value, "<no platform>")
}

func diagnosticStateLabel(value string) string {
	return diagnosticLabel(value, "<no state>")
}

func diagnosticIDLabel(value string) string {
	return diagnosticLabel(value, "<no id>")
}

func diagnosticLabel(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
