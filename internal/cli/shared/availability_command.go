package shared

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const (
	bulkAvailabilityTimeout = 5 * time.Minute
	// bulkAvailabilityWorkers matches the client-wide bulk write limit that
	// updateTerritoryAvailabilityTargets opts into, so every worker can hold a
	// write slot at once.
	bulkAvailabilityWorkers = asc.BulkMutatingRequestLimit
)

var availabilityClientFactory = getASCClient

// AvailabilitySetCommandConfig configures the availability set command.
type AvailabilitySetCommandConfig struct {
	FlagSetName                      string
	CommandName                      string
	ShortUsage                       string
	ShortHelp                        string
	LongHelp                         string
	ErrorPrefix                      string
	IncludeAvailableInNewTerritories bool
	// Deps supplies the streams and the request timeout. The client is not
	// taken from it: the command resolves credentials without the auth spinner
	// GetASCClient shows.
	Deps *Deps
}

// AvailabilityRemoveFromSaleCommandConfig configures the remove-from-sale command.
type AvailabilityRemoveFromSaleCommandConfig struct {
	ClientFactory func() (*asc.Client, error)
	// Deps supplies the streams and timeout.
	Deps *Deps
}

// NewAvailabilitySetCommand builds a shared availability set command.
func NewAvailabilitySetCommand(config AvailabilitySetCommandConfig) *ffcli.Command {
	d := config.Deps
	fs := d.NewFlagSet(config.FlagSetName, flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	territory := BindOnceCSVFlag(fs, "territory", "Territory inputs (comma-separated; accepts alpha-2, alpha-3, or exact English country names, e.g., US,USA,France)")
	allTerritories := fs.Bool("all-territories", false, "Apply to all territories (overrides --territory)")
	excludeTerritories := BindExcludeTerritoriesFlag(fs)
	var available OptionalBool
	fs.Var(&available, "available", "Set availability: true or false")
	var availableInNewTerritories OptionalBool
	if config.IncludeAvailableInNewTerritories {
		fs.Var(&availableInNewTerritories, "available-in-new-territories", "Verify the existing new-territory policy (optional; this API cannot change it): true or false")
	}
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       config.CommandName,
		ShortUsage: config.ShortUsage,
		ShortHelp:  config.ShortHelp,
		LongHelp:   config.LongHelp,
		FlagSet:    fs,
		UsageFunc:  d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return MissingRequiredUsageError("--app")
			}
			if !*allTerritories && strings.TrimSpace(territory.String()) == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --territory or --all-territories is required")
				return MissingRequiredUsageError("")
			}
			if !available.IsSet() {
				fmt.Fprintln(d.IO.ErrOut, "Error: --available is required (true or false)")
				return MissingRequiredUsageError("--available")
			}
			excluded, err := excludeTerritories.Resolve(d, *allTerritories)
			if err != nil {
				return err
			}
			var territories []string
			if !*allTerritories {
				normalizedTerritories, normalizeErr := normalizeASCTerritoryCSV(territory.String())
				if normalizeErr != nil {
					return d.UsageErr(TerritoryFlagError("--territory", normalizeErr))
				}
				for _, territoryID := range normalizedTerritories {
					if !slices.Contains(territories, territoryID) {
						territories = append(territories, territoryID)
					}
				}
				if len(territories) == 0 {
					fmt.Fprintln(d.IO.ErrOut, "Error: --territory must include at least one value")
					return flag.ErrHelp
				}
			}

			availableValue := available.Value()

			client, err := availabilityClientFactory()
			if err != nil {
				return fmt.Errorf("%s: %w", config.ErrorPrefix, err)
			}

			requestCtx, cancel := d.AvailabilityTimeout(ctx, *allTerritories)
			defer cancel()

			var expectedAvailableInNewTerritories *bool
			if config.IncludeAvailableInNewTerritories && availableInNewTerritories.IsSet() {
				value := availableInNewTerritories.Value()
				expectedAvailableInNewTerritories = &value
			}
			resp, _, err := executeTerritoryAvailabilityUpdate(requestCtx, d.IO.ErrOut, client, availabilityUpdateRequest{
				AppID:                             resolvedAppID,
				Territories:                       territories,
				AllTerritories:                    *allTerritories,
				ExcludedTerritories:               excluded,
				Available:                         availableValue,
				ExpectedAvailableInNewTerritories: expectedAvailableInNewTerritories,
				ErrorPrefix:                       config.ErrorPrefix,
			})
			if err != nil {
				return err
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// NewAvailabilityRemoveFromSaleCommand builds a command that makes every
// existing territory unavailable while preserving the app's new-territory policy.
func NewAvailabilityRemoveFromSaleCommand(config AvailabilityRemoveFromSaleCommandConfig) *ffcli.Command {
	d := config.Deps
	fs := d.NewFlagSet("pricing availability remove-from-sale", flag.ExitOnError)
	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	confirm := fs.Bool("confirm", false, "Confirm removal from sale in all current territories")
	allPlatforms := fs.Bool("all-platforms", false, "Acknowledge removal of every live platform listing (required when more than one platform is live)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "remove-from-sale",
		ShortUsage: "asc pricing availability remove-from-sale --app \"APP_ID\" --confirm",
		ShortHelp:  "Remove an app from sale in all current territories.",
		LongHelp: `Remove an app from sale in all current territories.

This command uses the public App Store Connect API. It makes every existing
territory unavailable and verifies the final state. It does not delete the app
record, and it preserves the existing availableInNewTerritories policy because
Apple does not expose an update operation for that setting.

Removal is always app-wide: every platform listing (iOS, macOS, tvOS,
visionOS) shares one availability record, and Apple does not support removing
a single platform from sale through the public API, the internal web API, or
the App Store Connect UI. When more than one platform has a live listing this
command lists them and requires --all-platforms as an extra acknowledgement.
If platform listings cannot be verified, the command fails closed unless
--all-platforms explicitly acknowledges the unknown app-wide blast radius.
To remove only one platform's listing, file an App Store Connect support
request instead. Preview the blast radius first with
"asc pricing availability platforms".

Examples:
  asc pricing availability remove-from-sale --app "123456789" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return MissingRequiredUsageError("--app")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}
			if config.ClientFactory == nil {
				return fmt.Errorf("pricing availability remove-from-sale: client factory is not configured")
			}
			client, err := config.ClientFactory()
			if err != nil {
				return fmt.Errorf("pricing availability remove-from-sale: %w", err)
			}

			requestCtx, cancel := d.AvailabilityTimeout(ctx, true)
			defer cancel()

			liveListings, listingsErr := fetchLiveAvailabilityPlatformListings(requestCtx, client, resolvedAppID)
			platformListingsVerified := listingsErr == nil
			platformListingsVerificationError := ""
			if listingsErr != nil {
				platformListingsVerificationError = strings.TrimSpace(listingsErr.Error())
				if !*allPlatforms {
					return fmt.Errorf("pricing availability remove-from-sale: could not verify live platform listings; retry or pass --all-platforms to acknowledge the unknown app-wide blast radius: %w", listingsErr)
				}
				fmt.Fprintf(d.IO.ErrOut, "Warning: could not verify live platform listings; proceeding because --all-platforms acknowledges the unknown app-wide blast radius: %v\n", listingsErr)
			} else if len(liveListings) > 0 {
				fmt.Fprintf(d.IO.ErrOut, "Removal is app-wide; %d live platform listing(s) leave sale together:\n", len(liveListings))
				for _, listing := range liveListings {
					fmt.Fprintf(d.IO.ErrOut, "  %s %s (%s)\n", listing.Platform, listing.VersionString, listing.State)
				}
				if len(liveListings) > 1 && !*allPlatforms {
					fmt.Fprintln(d.IO.ErrOut, "Error: --all-platforms is required because more than one platform is live. Apple does not support removing a single platform from sale; to remove one platform listing, file an App Store Connect support request.")
					return MissingRequiredUsageError("--all-platforms")
				}
			}

			_, summary, updateErr := executeTerritoryAvailabilityUpdate(requestCtx, d.IO.ErrOut, client, availabilityUpdateRequest{
				AppID:          resolvedAppID,
				AllTerritories: true,
				Available:      false,
				ErrorPrefix:    "pricing availability remove-from-sale",

				removalConfirmed: true,
			})
			if updateErr != nil && len(summary.FailedTerritories) == 0 && summary.VerificationError == "" {
				return updateErr
			}

			status := "removedFromSale"
			if updateErr != nil {
				status = "partialFailure"
			}
			removedPlatformListings := liveListings
			if updateErr != nil {
				removedPlatformListings = nil
			}
			result := &asc.AvailabilityRemoveFromSaleResult{
				AppID:                             resolvedAppID,
				AvailabilityID:                    summary.AvailabilityID,
				Status:                            status,
				AvailableInNewTerritories:         summary.AvailableInNewTerritories,
				TotalTerritories:                  summary.TotalTerritories,
				UpdatedTerritories:                summary.UpdatedTerritories,
				AlreadyUnavailableTerritories:     summary.SkippedTerritories,
				VerifiedUnavailableTerritories:    summary.VerifiedTerritories,
				FailedTerritories:                 append([]string{}, summary.FailedTerritories...),
				VerificationError:                 summary.VerificationError,
				PlatformListingsVerified:          platformListingsVerified,
				PlatformListingsVerificationError: platformListingsVerificationError,
				RemovedPlatformListings:           removedPlatformListings,
			}
			if updateErr != nil {
				fmt.Fprintf(
					d.IO.ErrOut,
					"App %s removal is incomplete: %d of %d current territories are verified unavailable; preserved availableInNewTerritories=%t.\n",
					resolvedAppID,
					result.VerifiedUnavailableTerritories,
					result.TotalTerritories,
					result.AvailableInNewTerritories,
				)
			} else {
				fmt.Fprintf(
					d.IO.ErrOut,
					"App %s is unavailable in all %d current territories; preserved availableInNewTerritories=%t.\n",
					resolvedAppID,
					result.VerifiedUnavailableTerritories,
					result.AvailableInNewTerritories,
				)
			}
			if result.AvailableInNewTerritories {
				fmt.Fprintln(d.IO.ErrOut, "Warning: Apple may automatically enable future App Store territories under the preserved policy.")
			}
			renderErr := d.PrintOutput(result, *output.Output, *output.Pretty)
			return errors.Join(updateErr, renderErr)
		},
	}
}

type availabilityUpdateRequest struct {
	AppID                             string
	Territories                       []string
	AllTerritories                    bool
	ExcludedTerritories               []string
	Available                         bool
	ExpectedAvailableInNewTerritories *bool
	ErrorPrefix                       string

	removalConfirmed bool
}

type availabilityUpdateSummary struct {
	AvailabilityID            string
	AvailableInNewTerritories bool
	TotalTerritories          int
	UpdatedTerritories        int
	SkippedTerritories        int
	VerifiedTerritories       int
	FailedTerritories         []string
	// VerificationError is set when the writes were sent but the final state
	// could not be read.
	VerificationError string
}

// recordUnverified reports the writes by their own answers, because the final
// state could not be read.
func (s *availabilityUpdateSummary) recordUnverified(pending []availabilityEditTarget, patchErrors map[string]error, err error) {
	s.VerificationError = err.Error()
	for _, target := range pending {
		if patchErrors[target.TerritoryID] != nil {
			s.FailedTerritories = append(s.FailedTerritories, target.TerritoryID)
			continue
		}
		s.UpdatedTerritories++
	}
}

// CreateAppAvailabilityHint is the next step for an app without availability.
const CreateAppAvailabilityHint JSONHint = "App APP_ID has no availability yet. Create it with asc pricing availability create --app APP_ID --territory TERRITORIES --available true --available-in-new-territories TRUE_OR_FALSE."

// AppAvailabilityNotFoundError reports that appID has no availability to read.
// cause is the 404 for which IsAppAvailabilityMissing is true, or nil when
// Apple's answer named no availability. createHint is the next step for an app
// whose availability was never created.
func AppAvailabilityNotFoundError(appID string, cause error, createHint JSONHint) error {
	hint := JSONHint("Verify the app ID with asc apps list --output json.")
	switch {
	case cause == nil:
		hint = "Verify the app ID with asc apps list --output json, or check and create app availability with asc pricing availability view --app APP_ID and asc pricing availability create --app APP_ID --territory TERRITORIES --available true --available-in-new-territories TRUE_OR_FALSE."
	case asc.IsMissingResourceOfType(cause, "appAvailabilities"):
		hint = createHint
	}
	err := NewErrorWithCause(fmt.Errorf("app availability not found for app %q: %w", appID, asc.ErrNotFound), cause)
	return WithDiagnostic(WithRecoveryTemplate(err, hint, "APP_ID", asc.SanitizeTerminalText(appID)), DiagnosticResourceNotFound, "--app")
}

// MissingTerritoryAvailabilityError reports territories without a record in
// the app's availability, before anything was changed.
func MissingTerritoryAvailabilityError(territories []string) error {
	return availabilityPreflightError(
		fmt.Errorf("territory availability not found for territories: %s", strings.Join(territories, ", ")),
		DiagnosticResourceNotFound, "--territory",
		"Check --territory against asc pricing availability territory-availabilities --app APP_ID --paginate. Only existing territory records can be edited.")
}

func availabilityPreflightError(err error, code DiagnosticCode, flag string, hint JSONHint) error {
	return WithDiagnostic(WithRecoveryHints(NewValidationError(err), string(hint), hint), code, flag)
}

func executeTerritoryAvailabilityUpdate(ctx context.Context, stderr io.Writer, client *asc.Client, request availabilityUpdateRequest) (*asc.AppAvailabilityV2Response, availabilityUpdateSummary, error) {
	summary := availabilityUpdateSummary{}
	resp, err := client.GetAppAvailabilityV2(ctx, request.AppID)
	if err != nil {
		if isAppAvailabilityMissing(err) {
			var hint JSONHint = "Verify the app ID with asc apps list --output json."
			if asc.IsMissingResourceOfType(err, "appAvailabilities") {
				hint = "This app has no availability yet. Create it with asc pricing availability create --app APP_ID --territory TERRITORIES --available TRUE_OR_FALSE --available-in-new-territories TRUE_OR_FALSE, using your own values. The new-territories choice cannot be changed later through the public API."
			}
			return nil, summary, WithJSONRecoveryHint(NewErrorWithCause(
				fmt.Errorf(
					"%s: app availability not found for app %q; this command only updates existing app availability, so use \"asc pricing availability create\" first. If Apple rejects public-API bootstrap, authenticate with \"asc web auth login --apple-id EMAIL\" and use \"asc web apps availability create\", or configure Pricing and Availability in App Store Connect: %w",
					request.ErrorPrefix,
					request.AppID,
					asc.ErrNotFound,
				),
				err,
			), hint)
		}
		return nil, summary, fmt.Errorf("%s: %w", request.ErrorPrefix, err)
	}
	availabilityID := strings.TrimSpace(resp.Data.ID)
	if availabilityID == "" {
		return nil, summary, fmt.Errorf("%s: app availability ID missing from response", request.ErrorPrefix)
	}
	summary.AvailabilityID = availabilityID
	summary.AvailableInNewTerritories = resp.Data.Attributes.AvailableInNewTerritories

	if request.ExpectedAvailableInNewTerritories != nil && resp.Data.Attributes.AvailableInNewTerritories != *request.ExpectedAvailableInNewTerritories {
		mismatch := fmt.Errorf(
			"%s: --available-in-new-territories does not match the existing policy (current value: %t); the public API cannot change this setting",
			request.ErrorPrefix,
			resp.Data.Attributes.AvailableInNewTerritories,
		)
		return nil, summary, availabilityPreflightError(mismatch, DiagnosticResourceConflict, "--available-in-new-territories",
			"Check asc pricing availability view --app APP_ID. On an existing record, --available-in-new-territories only verifies the policy. It cannot change it.")
	}

	territoryResp, err := FetchAllTerritoryAvailabilities(ctx, client, availabilityID, 200)
	if err != nil {
		return nil, summary, fmt.Errorf("%s: %w", request.ErrorPrefix, err)
	}
	territoryMap, err := mapTerritoryAvailabilities(territoryResp)
	if err != nil {
		return nil, summary, fmt.Errorf("%s: %w", request.ErrorPrefix, err)
	}

	var targets []availabilityEditTarget
	if request.AllTerritories {
		territoryIDs := make([]string, 0, len(territoryMap))
		for territoryID := range territoryMap {
			territoryIDs = append(territoryIDs, territoryID)
		}
		sort.Strings(territoryIDs)
		territoryIDs, err = ExcludeTerritoryIDs(territoryIDs, request.ExcludedTerritories)
		if err != nil {
			return nil, summary, fmt.Errorf("%s: %w", request.ErrorPrefix, err)
		}
		noteExcludedAvailableTerritories(stderr, territoryMap, request)
		targets = make([]availabilityEditTarget, 0, len(territoryIDs))
		for _, territoryID := range territoryIDs {
			availability := territoryMap[territoryID]
			targets = append(targets, availabilityEditTarget{TerritoryID: territoryID, AvailabilityID: availability.ID, Available: availability.Attributes.Available, Unreported: !availability.Attributes.AvailabilityReported()})
		}
	} else {
		missingTerritories := make([]string, 0)
		targets = make([]availabilityEditTarget, 0, len(request.Territories))
		for _, territoryID := range request.Territories {
			availability, ok := territoryMap[territoryID]
			if !ok {
				missingTerritories = append(missingTerritories, territoryID)
				continue
			}
			targets = append(targets, availabilityEditTarget{TerritoryID: territoryID, AvailabilityID: availability.ID, Available: availability.Attributes.Available, Unreported: !availability.Attributes.AvailabilityReported()})
		}
		if len(missingTerritories) > 0 {
			return nil, summary, fmt.Errorf("%s: %w", request.ErrorPrefix, MissingTerritoryAvailabilityError(missingTerritories))
		}
	}

	summary.TotalTerritories = len(targets)
	pending := make([]availabilityEditTarget, 0, len(targets))
	for _, target := range targets {
		if target.Available == request.Available && !target.Unreported {
			summary.SkippedTerritories++
			continue
		}
		pending = append(pending, target)
	}
	if len(pending) == 0 {
		summary.VerifiedTerritories = summary.SkippedTerritories
		fmt.Fprintf(stderr, "Updated 0 territories; %d already matched.\n", summary.SkippedTerritories)
		return resp, summary, nil
	}

	if !request.Available && !request.removalConfirmed && endsSales(territoryMap, pending) {
		if err := refuseUnconfirmedRemovalFromSale(ctx, client, request); err != nil {
			return nil, summary, err
		}
	}

	fmt.Fprintf(stderr, "Updating availability for %d territories (%d already matched)...\n", len(pending), summary.SkippedTerritories)
	patchErrors := updateTerritoryAvailabilityTargets(ctx, client, pending, request.Available)
	for _, target := range pending {
		// Read-only mode refuses every write before it is sent, so there is
		// nothing to verify.
		if refused := KeepReadOnlyRefusal(nil, patchErrors[target.TerritoryID]); refused != nil {
			for _, unchanged := range pending {
				summary.FailedTerritories = append(summary.FailedTerritories, unchanged.TerritoryID)
			}
			summary.VerifiedTerritories = summary.SkippedTerritories
			return nil, summary, NewBatchWriteError(fmt.Sprintf("%s: updated 0, skipped %d, failed %d (%s): %v", request.ErrorPrefix, summary.SkippedTerritories, len(pending), strings.Join(summary.FailedTerritories, ", "), refused), refused)
		}
	}
	verifiedResp, err := FetchAllTerritoryAvailabilities(ctx, client, availabilityID, 200)
	if err != nil {
		summary.recordUnverified(pending, patchErrors, err)
		return nil, summary, fmt.Errorf(
			"%s: attempted %d territory updates (%d request failures, %d skipped); final verification failed: %w",
			request.ErrorPrefix,
			len(pending),
			len(patchErrors),
			summary.SkippedTerritories,
			err,
		)
	}
	verifiedMap, err := mapTerritoryAvailabilities(verifiedResp)
	if err != nil {
		summary.recordUnverified(pending, patchErrors, err)
		return nil, summary, fmt.Errorf("%s: verify territory availabilities: %w", request.ErrorPrefix, err)
	}

	failureDetails := make([]string, 0)
	for _, target := range targets {
		verified, ok := verifiedMap[target.TerritoryID]
		if ok && verified.Attributes.Available == request.Available && verified.Attributes.AvailabilityReported() {
			if target.Available != request.Available || target.Unreported {
				summary.UpdatedTerritories++
			}
			continue
		}
		summary.FailedTerritories = append(summary.FailedTerritories, target.TerritoryID)
		if patchErr := patchErrors[target.TerritoryID]; patchErr != nil {
			detail := fmt.Sprintf("%s: %v", target.TerritoryID, patchErr)
			if ok && verified.Attributes.AvailabilityReported() && (isAmbiguousMutationError(ctx, patchErr) || asc.IsRetryBudgetExhausted(patchErr)) {
				detail += fmt.Sprintf(" (App Store Connect still shows %s as %s; running the same command again is safe)", target.TerritoryID, availabilityWord(verified.Attributes.Available))
			}
			failureDetails = append(failureDetails, detail)
		} else if !ok {
			failureDetails = append(failureDetails, fmt.Sprintf("%s: missing from verification response", target.TerritoryID))
		} else if !verified.Attributes.AvailabilityReported() {
			failureDetails = append(failureDetails, fmt.Sprintf("%s: verification response did not say whether it is available", target.TerritoryID))
		} else if target.Available == request.Available && !target.Unreported {
			failureDetails = append(failureDetails, fmt.Sprintf("%s: state changed during verification", target.TerritoryID))
		} else {
			failureDetails = append(failureDetails, fmt.Sprintf("%s: requested state was not observed", target.TerritoryID))
		}
	}

	summary.VerifiedTerritories = len(targets) - len(summary.FailedTerritories)
	if len(summary.FailedTerritories) > 0 {
		sort.Strings(summary.FailedTerritories)
		sort.Strings(failureDetails)
		message := fmt.Sprintf(
			"%s: updated %d, skipped %d, failed %d (%s): %s",
			request.ErrorPrefix,
			summary.UpdatedTerritories,
			summary.SkippedTerritories,
			len(summary.FailedTerritories),
			strings.Join(summary.FailedTerritories, ", "),
			strings.Join(failureDetails, "; "),
		)
		failure := &BatchWriteError{summary: message}
		for _, id := range summary.FailedTerritories {
			if !asc.IsRequiredAgreementError(patchErrors[id]) {
				return nil, summary, failure
			}
		}
		failure.cause = patchErrors[summary.FailedTerritories[0]]
		return nil, summary, failure
	}

	fmt.Fprintf(stderr, "Updated %d territories; %d already matched; verified %d updated territories.\n", summary.UpdatedTerritories, summary.SkippedTerritories, len(pending))
	return resp, summary, nil
}

func availabilityWord(available bool) string {
	if available {
		return "available"
	}
	return "unavailable"
}

// noteExcludedAvailableTerritories names the excluded territories that stay on
// sale, because leaving one out of an edit does not turn it off.
func noteExcludedAvailableTerritories(stderr io.Writer, territories map[string]asc.Resource[asc.TerritoryAvailabilityAttributes], request availabilityUpdateRequest) {
	available := make([]string, 0, len(request.ExcludedTerritories))
	for _, territoryID := range request.ExcludedTerritories {
		if territories[territoryID].Attributes.Available {
			available = append(available, territoryID)
		}
	}
	if !request.Available || len(available) == 0 {
		return
	}
	list := strings.Join(available, ",")
	fmt.Fprintf(stderr, "Note: excluded territories are not changed, and the app is available in %s now. To make it unavailable there: asc pricing availability edit --app %s --territory %s --available false\n",
		list, ShellQuoteFlagValueOr(request.AppID, "APP_ID"), list)
}

// endsSales reports whether making targets unavailable takes the app from being
// sold somewhere to being sold nowhere.
func endsSales(territories map[string]asc.Resource[asc.TerritoryAvailabilityAttributes], targets []availabilityEditTarget) bool {
	targeted := make(map[string]bool, len(targets))
	ends := false
	for _, target := range targets {
		targeted[target.TerritoryID] = true
		// A territory of unknown state may be the one that sells the app.
		ends = ends || target.Unreported
	}
	for territoryID, territory := range territories {
		if !sellsInTerritory(territory.Attributes) {
			continue
		}
		if !targeted[territoryID] {
			return false
		}
		ends = true
	}
	return ends
}

// sellsInTerritory reports whether an available territory sells the app or
// takes pre-orders. App Store Connect can keep a territory available and give
// only blocking content statuses, such as CANNOT_SELL.
func sellsInTerritory(attrs asc.TerritoryAvailabilityAttributes) bool {
	if !attrs.Available {
		return false
	}
	return len(attrs.ContentStatuses) == 0 || slices.ContainsFunc(attrs.ContentStatuses, func(status string) bool {
		return strings.HasPrefix(status, "AVAILABLE") || status == "PROCESSING_TO_AVAILABLE" || status == "PROCESSING_TO_PRE_ORDER"
	})
}

// refuseUnconfirmedRemovalFromSale stops an edit that would leave no territory
// selling the app while the app has a live listing, or when that cannot be ruled
// out. remove-from-sale makes the same change behind its confirmations.
func refuseUnconfirmedRemovalFromSale(ctx context.Context, client *asc.Client, request availabilityUpdateRequest) error {
	live, err := fetchLiveAvailabilityPlatformListings(ctx, client, request.AppID)
	if err == nil && len(live) == 0 {
		return nil
	}
	reason := "and it has a live App Store listing"
	if err != nil {
		reason = fmt.Sprintf("and its live App Store listings could not be checked (%v)", err)
	}
	refusal := fmt.Errorf("%s: this would leave app %s on sale in no territory, %s; nothing was changed", request.ErrorPrefix, request.AppID, reason)
	return availabilityPreflightError(NewErrorWithCause(refusal, err), DiagnosticResourceConflict, "--available",
		"See the live listings with asc pricing availability platforms --app APP_ID. To take the app off sale everywhere, use asc pricing availability remove-from-sale --app APP_ID --confirm, which asks for --all-platforms when more than one platform is live. To keep it on sale, leave at least one territory on sale.")
}

// RefuseTerritoryRemovalEndingSales applies the check of pricing availability
// edit to a command that makes one territory availability unavailable by ID.
func RefuseTerritoryRemovalEndingSales(ctx context.Context, client *asc.Client, territoryAvailabilityID, errorPrefix string) error {
	appID, territoryID := asc.ParseTerritoryAvailabilityID(territoryAvailabilityID)
	if appID == "" || territoryID == "" {
		return availabilityPreflightError(
			fmt.Errorf("%s: cannot tell which app and territory %q belongs to, so whether the app would still be on sale could not be checked; nothing was changed", errorPrefix, territoryAvailabilityID),
			DiagnosticInvalidInput, "--territory-availability",
			"Name the app and territory instead: asc pricing availability edit --app APP_ID --territory TERRITORY --available false")
	}
	availability, err := client.GetAppAvailabilityV2(ctx, appID)
	if err != nil {
		return fmt.Errorf("%s: read the availability of app %s: %w", errorPrefix, appID, err)
	}
	resp, err := FetchAllTerritoryAvailabilities(ctx, client, availability.Data.ID, 200)
	if err != nil {
		return fmt.Errorf("%s: read the territories of app %s: %w", errorPrefix, appID, err)
	}
	territories, err := mapTerritoryAvailabilities(resp)
	if err != nil {
		return fmt.Errorf("%s: %w", errorPrefix, err)
	}
	current, ok := territories[territoryID]
	if !ok {
		return availabilityPreflightError(
			fmt.Errorf("%s: app %s has no territory availability for %s; nothing was changed", errorPrefix, appID, territoryID),
			DiagnosticResourceNotFound, "--territory-availability",
			"Check the ID against asc pricing availability territory-availabilities --app APP_ID --paginate.")
	}
	reported := current.Attributes.AvailabilityReported()
	if reported && !current.Attributes.Available {
		return nil
	}
	if !endsSales(territories, []availabilityEditTarget{{TerritoryID: territoryID, Unreported: !reported}}) {
		return nil
	}
	return refuseUnconfirmedRemovalFromSale(ctx, client, availabilityUpdateRequest{AppID: appID, ErrorPrefix: errorPrefix})
}

// FetchAvailabilityPlatformListings returns one listing per platform: the
// newest live version when one exists, otherwise the newest version overall.
func FetchAvailabilityPlatformListings(ctx context.Context, client *asc.Client, appID string) ([]asc.AvailabilityPlatformListing, error) {
	newestLive := map[string]asc.AvailabilityPlatformListing{}
	newestAny := map[string]asc.AvailabilityPlatformListing{}
	platformStateKnown := map[string]bool{}
	order := []string{}
	firstPage, err := client.GetAppStoreVersions(ctx, appID, asc.Limit[asc.AppStoreVersionsOption](200))
	if err != nil {
		return nil, err
	}
	err = asc.PaginateEach(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetAppStoreVersions(ctx, appID, asc.NextURL[asc.AppStoreVersionsOption](nextURL))
	}, func(page asc.PaginatedResponse) error {
		resp, ok := page.(*asc.AppStoreVersionsResponse)
		if !ok {
			return fmt.Errorf("unexpected app store versions response type: %T", page)
		}
		for _, version := range resp.Data {
			platform := string(version.Attributes.Platform)
			state, live, stateKnown := availabilityListingStatus(version.Attributes)
			if platform == "" {
				if stateKnown && !live {
					continue
				}
				// It may be a live listing of any platform.
				stateKnown = false
			}
			listing := asc.AvailabilityPlatformListing{
				Platform:      platform,
				VersionString: version.Attributes.VersionString,
				State:         state,
				Live:          live,
				StateKnown:    stateKnown,
				CreatedDate:   version.Attributes.CreatedDate,
			}
			if _, seen := newestAny[platform]; !seen {
				order = append(order, platform)
				platformStateKnown[platform] = true
			}
			if !listing.StateKnown {
				platformStateKnown[platform] = false
			}
			if current, seen := newestAny[platform]; !seen || availabilityListingIsNewer(listing, current) {
				newestAny[platform] = listing
			}
			if listing.Live {
				if current, seen := newestLive[platform]; !seen || availabilityListingIsNewer(listing, current) {
					newestLive[platform] = listing
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	listings := make([]asc.AvailabilityPlatformListing, 0, len(order))
	for _, platform := range order {
		if live, ok := newestLive[platform]; ok {
			live.StateKnown = live.StateKnown && platformStateKnown[platform]
			listings = append(listings, live)
			continue
		}
		listing := newestAny[platform]
		listing.StateKnown = listing.StateKnown && platformStateKnown[platform]
		listings = append(listings, listing)
	}
	return listings, nil
}

func availabilityListingIsNewer(candidate, current asc.AvailabilityPlatformListing) bool {
	candidateTime, candidateValid := parseAvailabilityCreatedDate(candidate.CreatedDate)
	currentTime, currentValid := parseAvailabilityCreatedDate(current.CreatedDate)
	switch {
	case candidateValid && !currentValid:
		return true
	case !candidateValid:
		return false
	default:
		return candidateTime.After(currentTime)
	}
}

func parseAvailabilityCreatedDate(value string) (time.Time, bool) {
	parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
	return parsed, err == nil
}

// fetchLiveAvailabilityPlatformListings returns only platforms with a live listing.
func fetchLiveAvailabilityPlatformListings(ctx context.Context, client *asc.Client, appID string) ([]asc.AvailabilityPlatformListing, error) {
	listings, err := FetchAvailabilityPlatformListings(ctx, client, appID)
	if err != nil {
		return nil, err
	}
	live := make([]asc.AvailabilityPlatformListing, 0, len(listings))
	unverifiable := make([]string, 0)
	for _, listing := range listings {
		if !listing.StateKnown {
			state := strings.TrimSpace(listing.State)
			if state == "" {
				state = "<missing>"
			}
			platform := listing.Platform
			if platform == "" {
				platform = "<no platform>"
			}
			unverifiable = append(unverifiable, fmt.Sprintf("%s %s (%s)", platform, listing.VersionString, state))
			continue
		}
		if listing.Live {
			live = append(live, listing)
		}
	}
	if len(unverifiable) > 0 {
		sort.Strings(unverifiable)
		return nil, fmt.Errorf("platform listing states are unverifiable: %s", strings.Join(unverifiable, "; "))
	}
	return live, nil
}

func availabilityListingState(attributes asc.AppStoreVersionAttributes) string {
	if attributes.AppVersionState != "" {
		return strings.TrimSpace(attributes.AppVersionState)
	}
	return strings.TrimSpace(attributes.AppStoreState)
}

func availabilityListingStatus(attributes asc.AppStoreVersionAttributes) (string, bool, bool) {
	appStoreState := strings.TrimSpace(attributes.AppStoreState)
	appVersionState := strings.TrimSpace(attributes.AppVersionState)
	attributes.AppVersionState = appVersionState // a blank state must not hide a live legacy state
	state := availabilityListingState(attributes)
	if appStoreState == "" && appVersionState == "" {
		return state, false, false
	}

	stateKnown := true
	for _, candidate := range []string{appStoreState, appVersionState} {
		if candidate == "" {
			continue
		}
		if _, ok := appStoreVersionStates[strings.ToUpper(candidate)]; !ok {
			stateKnown = false
		}
	}

	live := IsLiveOrPreorderAppStoreVersion(attributes) || strings.EqualFold(appVersionState, preorderLiveAppStoreState)
	return state, live, stateKnown
}

type availabilityEditTarget struct {
	TerritoryID    string
	AvailabilityID string
	Available      bool
	// Unreported is set when Apple's answer left out the current value.
	Unreported bool
}

type territoryAvailabilityUpdateResult struct {
	TerritoryID string
	Err         error
}

func updateTerritoryAvailabilityTargets(ctx context.Context, client *asc.Client, targets []availabilityEditTarget, available bool) map[string]error {
	ctx = asc.WithBulkMutatingRequestLimit(ctx)
	workerCount := min(bulkAvailabilityWorkers, len(targets))
	jobs := make(chan availabilityEditTarget)
	results := make(chan territoryAvailabilityUpdateResult, len(targets))

	var workers sync.WaitGroup
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for target := range jobs {
				_, err := client.UpdateTerritoryAvailability(ctx, target.AvailabilityID, asc.TerritoryAvailabilityUpdateAttributes{
					Available: &available,
				})
				results <- territoryAvailabilityUpdateResult{TerritoryID: target.TerritoryID, Err: err}
			}
		}()
	}

	go func() {
		for _, target := range targets {
			jobs <- target
		}
		close(jobs)
		workers.Wait()
		close(results)
	}()

	errs := make(map[string]error)
	for result := range results {
		if result.Err != nil {
			errs[result.TerritoryID] = result.Err
		}
	}
	return errs
}

// FetchAllTerritoryAvailabilities reads every page of an app availability's
// territories, limit per page.
func FetchAllTerritoryAvailabilities(ctx context.Context, client *asc.Client, availabilityID string, limit int) (*asc.TerritoryAvailabilitiesResponse, error) {
	firstPage, err := client.GetTerritoryAvailabilities(ctx, availabilityID, asc.Limit[asc.TerritoryAvailabilitiesOption](limit))
	if err != nil {
		return nil, err
	}
	paginated, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetTerritoryAvailabilities(ctx, availabilityID, asc.NextURL[asc.TerritoryAvailabilitiesOption](nextURL))
	})
	if err != nil {
		return nil, err
	}
	resp, ok := paginated.(*asc.TerritoryAvailabilitiesResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected territory availabilities response")
	}
	return resp, nil
}

// FetchAvailableTerritoryIDs returns the sorted IDs of the territories where
// the app is set to be available.
func FetchAvailableTerritoryIDs(ctx context.Context, client *asc.Client, appID string) ([]string, error) {
	availability, err := client.GetAppAvailabilityV2(ctx, appID)
	if err != nil {
		return nil, fmt.Errorf("fetch app availability: %w", err)
	}
	availabilityID := strings.TrimSpace(availability.Data.ID)
	if availabilityID == "" {
		return nil, fmt.Errorf("app availability response did not include an ID")
	}
	resp, err := FetchAllTerritoryAvailabilities(ctx, client, availabilityID, 200)
	if err != nil {
		return nil, fmt.Errorf("fetch territory availabilities: %w", err)
	}
	availabilities, err := mapTerritoryAvailabilities(resp)
	if err != nil {
		return nil, err
	}
	territoryIDs := make([]string, 0, len(availabilities))
	for territoryID, availability := range availabilities {
		if availability.Attributes.Available {
			territoryIDs = append(territoryIDs, territoryID)
		}
	}
	sort.Strings(territoryIDs)
	return territoryIDs, nil
}

// MapTerritoryAvailabilityIDs maps territory IDs to territory-availability IDs.
func MapTerritoryAvailabilityIDs(resp *asc.TerritoryAvailabilitiesResponse) (map[string]string, error) {
	availabilities, err := mapTerritoryAvailabilities(resp)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]string, len(availabilities))
	for territoryID, availability := range availabilities {
		ids[territoryID] = availability.ID
	}
	return ids, nil
}

func mapTerritoryAvailabilities(resp *asc.TerritoryAvailabilitiesResponse) (map[string]asc.Resource[asc.TerritoryAvailabilityAttributes], error) {
	if resp == nil {
		return nil, fmt.Errorf("territory availabilities response is nil")
	}
	availabilities := make(map[string]asc.Resource[asc.TerritoryAvailabilityAttributes], len(resp.Data))
	for _, item := range resp.Data {
		territoryID, err := asc.TerritoryOfAvailability(item)
		if err != nil {
			return nil, err
		}
		availabilities[territoryID] = item
	}
	return availabilities, nil
}

// TerritoryAvailabilityUpdateRequest describes a territory availability change
// applied to an app's existing availability record.
type TerritoryAvailabilityUpdateRequest struct {
	// AppID is the App Store Connect app whose availability is updated.
	AppID string
	// Territories lists the territories to change. Ignored when AllTerritories
	// is set.
	Territories []string
	// AllTerritories applies the change to every territory in the record.
	AllTerritories bool
	// ExcludedTerritories lists the territories AllTerritories leaves unchanged.
	ExcludedTerritories []string
	// Available is the availability value applied to the selected territories.
	Available bool
	// ExpectedAvailableInNewTerritories, when set, verifies the record's
	// existing new-territory policy. Apple exposes no update operation for it.
	ExpectedAvailableInNewTerritories *bool
	// ErrorPrefix prefixes returned errors, for example "pricing availability create".
	ErrorPrefix string

	// removalConfirmed lets the update make the app unavailable everywhere.
	// Only remove-from-sale, which has its own confirmation, sets it.
	removalConfirmed bool
}

// ApplyTerritoryAvailabilityUpdate applies request to an app's existing
// availability record and returns Apple's response together with the number of
// territories whose availability actually changed (0 when every requested
// territory already matched). It is the same code path
// "asc pricing availability edit" runs, exported so a create-style command can
// route --if-exists update to it instead of duplicating the update logic.
// Progress lines go to d's stderr.
func (d *Deps) ApplyTerritoryAvailabilityUpdate(ctx context.Context, client *asc.Client, request TerritoryAvailabilityUpdateRequest) (*asc.AppAvailabilityV2Response, int, error) {
	return applyTerritoryAvailabilityUpdateTo(ctx, d.IO.ErrOut, client, request)
}

func applyTerritoryAvailabilityUpdateTo(ctx context.Context, stderr io.Writer, client *asc.Client, request TerritoryAvailabilityUpdateRequest) (*asc.AppAvailabilityV2Response, int, error) {
	resp, summary, err := executeTerritoryAvailabilityUpdate(ctx, stderr, client, availabilityUpdateRequest(request))
	if err != nil {
		return nil, 0, err
	}
	return resp, summary.UpdatedTerritories, nil
}
