package web

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

var getWebAppRemovalStateFn = func(ctx context.Context, client *webcore.Client, appID string) (*webcore.AppRemovalState, error) {
	return client.GetAppRemovalState(ctx, appID)
}

const (
	webAppRemovalSettleReads    = 10
	webAppRemovalSettleInterval = 2 * time.Second
)

// waitForWebAppRemovalState re-reads an app after a removal or restore PATCH
// until it reports the wanted removed state, because a read right after the
// PATCH can still show the previous value. After a fixed number of reads it
// returns the last state read, and the caller decides whether that state
// confirms the change.
func waitForWebAppRemovalState(ctx context.Context, client *webcore.Client, appID string, wantRemoved bool) (*webcore.AppRemovalState, error) {
	for read := 1; ; read++ {
		state, err := getWebAppRemovalStateFn(ctx, client, appID)
		// The PATCH already applied, so a timeout or server error on one read
		// only costs that read.
		if err != nil && (ctx.Err() != nil || read == webAppRemovalSettleReads || !webAppCreateOutcomeUnknown(err)) {
			return nil, err
		}
		if (state != nil && state.RemovedKnown && state.Removed == wantRemoved) || read == webAppRemovalSettleReads {
			return state, nil
		}
		timer := time.NewTimer(webAppRemovalSettleInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

var appRemovalBlockedStates = map[string]struct{}{
	"READY_FOR_REVIEW":   {},
	"WAITING_FOR_REVIEW": {},
	"IN_REVIEW":          {},
	"METADATA_REJECTED":  {},
	"REJECTED":           {},
}

// newWebAppsDeleteCommand removes apps using the internal web API.
func newWebAppsDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web apps delete", flag.ExitOnError)

	app := fs.String("app", "", "App Store Connect app ID or exact bundle ID")
	expectedBundleID := fs.String("expected-bundle-id", "", "Require the app bundle ID to match before deleting")
	expectedName := fs.String("expected-name", "", "Require the app name to match before deleting")
	confirm := fs.Bool("confirm", false, "Confirm deleting this app (required unless --dry-run)")
	dryRun := fs.Bool("dry-run", false, "Check removal eligibility without mutating")
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "delete",
		ShortUsage: "asc web apps delete --app APP_ID_OR_BUNDLE_ID [--dry-run | --confirm] [flags]",
		ShortHelp:  "Delete an app via Apple web API.",
		LongHelp: `WEB SESSION WORKFLOWS

Delete an app through Apple's web API using a web-session login.

The public App Store Connect API does not expose app deletion. This command uses
the same web-session PATCH observed from App Store Connect: it marks the app
resource as removed. Pass an explicit App Store Connect app ID, or an exact
bundle ID for a web API lookup before deletion. Exact identity guard flags can
be used to stop before mutation if the resolved app is not the one expected.

Before mutating, the command reads current app and availability state and fails
closed when an observable Apple removal prerequisite is unmet. After the PATCH
it re-reads the app and only reports success when the server confirms
removed=true. --dry-run runs that preflight without mutating.

Observable prerequisites: removed from sale in all territories, not in a
blocking review state, and not using a non-App-Store marketplace attribute.
In-app purchases still on sale, alternative-marketplace Integrations
membership, in-progress app transfers, and app-bundle membership are not
checked because those are not exposed by the existing web readers used here.

Examples:
  asc web apps delete --app "1234567890" --dry-run
  asc web apps delete --app "1234567890" --confirm
  asc web apps delete --app "com.example.throwaway" --confirm
  asc web apps delete --app "1234567890" --expected-bundle-id "com.example.throwaway" --confirm
  asc web apps delete --app "1234567890" --expected-name "Throwaway" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RejectBlankFlags(fs, "expected-bundle-id", "expected-name"); err != nil {
				return err
			}
			selector := strings.TrimSpace(*app)
			wantBundleID := strings.TrimSpace(*expectedBundleID)
			wantName := strings.TrimSpace(*expectedName)
			if selector == "" {
				return d.RequiredFlagError("--app", "--app is required")
			}
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return err
			}
			client := newWebClientFn(session)

			appID, _, err := resolveWebAppDeleteTarget(requestCtx, client, selector)
			if err != nil {
				return err
			}

			snapshot, err := getWebAppRemovalStateFn(requestCtx, client, appID)
			if err != nil {
				return withWebAuthHint(err, "web apps delete")
			}
			if snapshot == nil || strings.TrimSpace(snapshot.ID) == "" {
				return webAppDeleteUnconfirmable(fmt.Errorf("web apps delete failed: app %q could not be loaded", appID))
			}

			if err := validateWebAppDeleteGuards(appResponseFromRemovalState(snapshot), wantBundleID, wantName); err != nil {
				return err
			}
			if !snapshot.RemovedKnown {
				return webAppDeleteUnconfirmable(fmt.Errorf("web apps delete failed: could not confirm removed for app %q; Apple omitted or mistyped the removed attribute", snapshot.ID))
			}
			if snapshot.Removed {
				return printWebAppDeleteResult(d, webAppDeleteResultFromState(snapshot, *dryRun), *output.Output, *output.Pretty)
			}
			if err := validateWebAppDeleteRemovalState(snapshot); err != nil {
				return err
			}

			availability, err := getWebAppAvailabilityFn(requestCtx, client, snapshot.ID)
			if err != nil && !webcore.IsAppAvailabilityNotFound(err) {
				return withWebAuthHint(fmt.Errorf("web apps delete failed: could not read availability for app %q: %w", snapshot.ID, err), "web apps delete")
			}
			if err := validateWebAppDeleteAvailability(snapshot.ID, availability); err != nil {
				return err
			}

			if *dryRun {
				return printWebAppDeleteResult(d, webAppDeleteResultFromState(snapshot, true), *output.Output, *output.Pretty)
			}

			if _, err := deleteWebAppFn(requestCtx, client, snapshot.ID); err != nil {
				return withWebAuthHint(err, "web apps delete")
			}

			verified, err := waitForWebAppRemovalState(requestCtx, client, snapshot.ID, true)
			if err != nil {
				return withWebAuthHint(fmt.Errorf("web apps delete failed: could not re-read app %q after PATCH: %w", snapshot.ID, err), "web apps delete")
			}
			if verified == nil || !verified.RemovedKnown || !verified.Removed {
				err := shared.WithRecoveryTemplate(fmt.Errorf("web apps delete failed: Apple did not confirm app %q is removed after PATCH", snapshot.ID),
					`Check again with asc web apps delete --app "APP_ID" --dry-run, which reports removed=true once Apple shows the app removed. Rerunning with --confirm is safe.`, "APP_ID", snapshot.ID)
				if verified == nil || !verified.RemovedKnown {
					return webAppDeleteUnconfirmable(err)
				}
				return webAppDeleteRefusal(err, shared.DiagnosticStateNotReady)
			}

			return printWebAppDeleteResult(d, webAppDeleteResultFromState(verified, false), *output.Output, *output.Pretty)
		},
	}
}

func resolveWebAppDeleteTarget(ctx context.Context, client *webcore.Client, selector string) (string, *webcore.AppResponse, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return "", nil, fmt.Errorf("app selector is %w", inputerror.ErrRequired)
	}
	if shared.IsNumericAppID(selector) {
		return selector, nil, nil
	}

	app, err := findWebAppFn(ctx, client, selector)
	if err != nil {
		return "", nil, withWebAuthHint(err, "web apps delete")
	}
	if app == nil || strings.TrimSpace(app.Data.ID) == "" {
		return "", nil, webAppDeleteRefusal(shared.NewErrorWithCause(fmt.Errorf("web apps delete failed: app %q not found by exact bundle ID; pass the App Store Connect app ID", selector), asc.ErrNotFound), shared.DiagnosticResourceNotFound)
	}
	actualBundleID := webAppAttrString(app, "bundleId")
	if actualBundleID == "" {
		return "", nil, webAppDeleteUnconfirmable(fmt.Errorf("web apps delete failed: Apple did not return a bundle ID for app %q; pass the App Store Connect app ID", selector))
	}
	if actualBundleID != selector {
		return "", nil, webAppDeleteUnconfirmable(fmt.Errorf("web apps delete failed: exact bundle ID lookup for %q returned %q; pass the App Store Connect app ID", selector, actualBundleID))
	}
	return strings.TrimSpace(app.Data.ID), app, nil
}

// webAppDeleteRefusal marks an Apple removal prerequisite the app does not
// meet, or a selector that names no app, as an expected outcome about --app.
func webAppDeleteRefusal(err error, code shared.DiagnosticCode) error {
	return shared.WithDiagnostic(shared.NewValidationError(err), code, "--app")
}

// webAppDeleteReviewStateRefusal refuses an app in a review state that blocks
// its removal and names what can change that state, if anything asc does can.
func webAppDeleteReviewStateRefusal(appID, subject, state string) error {
	err := fmt.Errorf("web apps delete failed: app %q %s in %s; Apple does not allow removal while an app is Ready for Review, Waiting for Review, In Review, Metadata Rejected, or Rejected", appID, subject, state)
	var hint shared.JSONHint
	switch state {
	case "READY_FOR_REVIEW":
		hint = `The version is in a review submission that was not sent. Find it with asc review submissions-list --app "APP_ID" --state READY_FOR_REVIEW --paginate and its items with asc review items list --submission "SUBMISSION_ID" --include appStoreVersion --paginate --output json. Take out the item that holds the version, by its data[].id, with asc review items remove --id "ITEM_ID" --confirm. Then check again with --dry-run.`
	case "WAITING_FOR_REVIEW", "IN_REVIEW":
		hint = `Find the review submission of the version with asc review submissions-list --app "APP_ID" --state WAITING_FOR_REVIEW,IN_REVIEW --include appStoreVersionForReview --paginate --output json, and see what else it holds with asc review items list --submission "SUBMISSION_ID" --paginate --output table. asc review submissions-cancel --id "SUBMISSION_ID" --confirm --wait withdraws all of its items from review. Then check again with --dry-run.`
	default:
		hint = "Canceling or replacing the review submission does not change this state."
	}
	return webAppDeleteRefusal(shared.WithRecoveryTemplate(err, hint, "APP_ID", appID), shared.DiagnosticStateNotReady)
}

// webAppDeleteUnconfirmable marks an Apple response that omits or mistypes a
// field the removal check reads as a failed request, not a CLI defect.
func webAppDeleteUnconfirmable(err error) error {
	return shared.WithDiagnostic(malformedWebAppResponse{err}, shared.DiagnosticRequestFailed, "")
}

type malformedWebAppResponse struct{ error }

func (e malformedWebAppResponse) Unwrap() error { return e.error }

func (malformedWebAppResponse) MalformedUpstreamResponse() bool { return true }

// webAppDeleteIdentityMismatch refuses an app whose identity differs from the
// one an --expected-* flag requires.
func webAppDeleteIdentityMismatch(err error, flagName, appID string) error {
	err = shared.WithRecoveryTemplate(err, `Check which app --app names with asc apps view --id "APP_ID", then pass the intended app or correct the --expected-* value.`, "APP_ID", appID)
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticConflictingInput, flagName)
}

func validateWebAppDeleteGuards(app *webcore.AppResponse, expectedBundleID, expectedName string) error {
	if expectedBundleID == "" && expectedName == "" {
		return nil
	}
	if app == nil {
		return webAppDeleteUnconfirmable(fmt.Errorf("web apps delete failed: app identity could not be loaded"))
	}
	appID := strings.TrimSpace(app.Data.ID)
	if expectedBundleID != "" {
		actual := webAppAttrString(app, "bundleId")
		if actual == "" {
			return webAppDeleteUnconfirmable(fmt.Errorf("web apps delete failed: expected bundle ID %q, but Apple did not return a bundle ID for app %q", expectedBundleID, appID))
		}
		if actual != expectedBundleID {
			return webAppDeleteIdentityMismatch(fmt.Errorf("web apps delete failed: expected bundle ID %q, got %q for app %q", expectedBundleID, actual, appID), "--expected-bundle-id", appID)
		}
	}
	if expectedName != "" {
		actual := webAppAttrString(app, "name")
		if actual == "" {
			return webAppDeleteUnconfirmable(fmt.Errorf("web apps delete failed: expected name %q, but Apple did not return a name for app %q", expectedName, appID))
		}
		if actual != expectedName {
			return webAppDeleteIdentityMismatch(fmt.Errorf("web apps delete failed: expected name %q, got %q for app %q", expectedName, actual, appID), "--expected-name", appID)
		}
	}
	return nil
}

func validateWebAppDeleteRemovalState(state *webcore.AppRemovalState) error {
	if state == nil {
		return webAppDeleteUnconfirmable(fmt.Errorf("web apps delete failed: app identity could not be loaded"))
	}
	status := strings.ToUpper(strings.TrimSpace(state.AppStoreLegacyStatus))
	if _, blocked := appRemovalBlockedStates[status]; blocked {
		return webAppDeleteReviewStateRefusal(state.ID, "is", status)
	}
	for _, versionState := range state.VersionStates {
		normalized := strings.ToUpper(strings.TrimSpace(versionState))
		if _, blocked := appRemovalBlockedStates[normalized]; blocked {
			return webAppDeleteReviewStateRefusal(state.ID, "has a version", normalized)
		}
	}
	if !state.DisplayableVersionsLoaded {
		return webAppDeleteUnconfirmable(fmt.Errorf("web apps delete failed: could not confirm displayableVersions for app %q; Apple omitted the version linkage or included payload", state.ID))
	}
	if strings.TrimSpace(state.AppStoreLegacyStatus) == "" && len(state.VersionStates) == 0 {
		return webAppDeleteUnconfirmable(fmt.Errorf("web apps delete failed: could not confirm appStoreLegacyStatus for app %q; Apple omitted the app-level review status and no displayable version states were present", state.ID))
	}
	marketplace := strings.ToUpper(strings.TrimSpace(state.Marketplace))
	if marketplace != "" && marketplace != "APP_STORE" {
		return webAppDeleteRefusal(fmt.Errorf("web apps delete failed: app %q is still distributed via marketplace %q; remove it from alternative marketplace distribution first", state.ID, strings.TrimSpace(state.Marketplace)), shared.DiagnosticStateNotReady)
	}
	return nil
}

func validateWebAppDeleteAvailability(appID string, availability *webcore.AppAvailability) error {
	if availability == nil {
		return nil
	}
	if len(availability.AvailableTerritories) > 0 {
		return webAppDeleteRefusal(fmt.Errorf("web apps delete failed: app %q is still available in territories %s; remove it from sale in all territories first", appID, strings.Join(availability.AvailableTerritories, ", ")), shared.DiagnosticStateNotReady)
	}
	if !availability.AvailableTerritoriesLoaded {
		return webAppDeleteUnconfirmable(fmt.Errorf("web apps delete failed: could not confirm availableTerritories for app %q; Apple omitted or nulled the territory linkage", appID))
	}
	if !availability.AvailableInNewTerritoriesKnown {
		return webAppDeleteUnconfirmable(fmt.Errorf("web apps delete failed: could not confirm availableInNewTerritories for app %q; Apple omitted or mistyped the new-territory setting", appID))
	}
	if availability.AvailableInNewTerritories {
		return webAppDeleteRefusal(fmt.Errorf("web apps delete failed: app %q is still available in new territories; disable new-territory availability first", appID), shared.DiagnosticStateNotReady)
	}
	return nil
}

func appResponseFromRemovalState(state *webcore.AppRemovalState) *webcore.AppResponse {
	if state == nil {
		return nil
	}
	resp := &webcore.AppResponse{}
	resp.Data.ID = strings.TrimSpace(state.ID)
	resp.Data.Type = "apps"
	resp.Data.Attributes = map[string]any{
		"name":     state.Name,
		"bundleId": state.BundleID,
		"removed":  state.Removed,
	}
	return resp
}

func webAppDeleteResultFromState(state *webcore.AppRemovalState, dryRun bool) asc.WebAppDeleteResult {
	if state == nil {
		return asc.WebAppDeleteResult{DryRun: dryRun}
	}
	return asc.WebAppDeleteResult{
		AppID:    strings.TrimSpace(state.ID),
		Name:     strings.TrimSpace(state.Name),
		BundleID: strings.TrimSpace(state.BundleID),
		Removed:  state.Removed,
		DryRun:   dryRun,
	}
}

func webAppAttrString(app *webcore.AppResponse, key string) string {
	if app == nil || app.Data.Attributes == nil {
		return ""
	}
	value, ok := app.Data.Attributes[key]
	if !ok || value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func printWebAppDeleteResult(d *shared.Deps, result asc.WebAppDeleteResult, format string, pretty bool) error {
	return d.PrintOutput(&result, format, pretty)
}
