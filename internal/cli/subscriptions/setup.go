package subscriptions

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	validatecmd "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/validate"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

var errSubscriptionsSetupExistingResourceFound = errors.New("existing subscription setup resource found")

const (
	subscriptionsSetupStepEnsureGroup             = "ensure_group"
	subscriptionsSetupStepCreateGroupLocalization = "create_group_localization"
	subscriptionsSetupStepCreateSubscription      = "create_subscription"
	subscriptionsSetupStepCreateLocalization      = "create_localization"
	subscriptionsSetupStepUploadReviewScreenshot  = "upload_review_screenshot"
	subscriptionsSetupStepResolvePricePoint       = "resolve_price_point"
	subscriptionsSetupStepSetPrice                = "set_price"
	subscriptionsSetupStepSetAvailability         = "set_availability"
	subscriptionsSetupStepVerifyState             = "verify_state"
)

type subscriptionsSetupOptions struct {
	TypedApp                  string
	AppID                     string
	GroupID                   string
	GroupReferenceName        string
	GroupLocale               string
	GroupDisplayName          string
	GroupCustomAppName        string
	ReferenceName             string
	ProductID                 string
	SubscriptionPeriod        asc.SubscriptionPeriod
	ReviewNote                string
	GroupLevel                optionalInt
	FamilySharable            bool
	FamilySharableGiven       bool
	Locale                    string
	DisplayName               string
	Description               string
	DescriptionGiven          bool
	ReviewScreenshot          string
	PriceTerritory            string
	PricePointID              string
	Tier                      int
	Price                     string
	StartDate                 string
	RefreshTierCache          bool
	Territories               []string
	AllTerritories            bool
	ExcludedTerritories       []string
	AvailableInNewTerritories bool
	AvailableInNewGiven       bool
	EnableMonthlyCommitment   bool
	NoVerify                  bool
	Repair                    bool
}

func (o subscriptionsSetupOptions) hasPricing(startDateInput string) bool {
	return o.PriceTerritory != "" ||
		o.PricePointID != "" ||
		o.Tier > 0 ||
		o.Price != "" ||
		strings.TrimSpace(startDateInput) != "" ||
		o.RefreshTierCache
}

func (o subscriptionsSetupOptions) hasLocalization() bool {
	return o.Locale != "" || o.DisplayName != "" || o.Description != ""
}

func (o subscriptionsSetupOptions) hasGroupLocalization() bool {
	return o.GroupLocale != "" || o.GroupDisplayName != "" || o.GroupCustomAppName != ""
}

func (o subscriptionsSetupOptions) hasAvailability() bool {
	return len(o.Territories) > 0 || o.AllTerritories || o.AvailableInNewTerritories
}

type subscriptionsSetupStepResult struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	ID      string `json:"id,omitempty"`
	Message string `json:"message,omitempty"`
}

type subscriptionsSetupResult struct {
	Status               string                               `json:"status"`
	Error                string                               `json:"error,omitempty"`
	AppID                string                               `json:"appId,omitempty"`
	GroupID              string                               `json:"groupId,omitempty"`
	GroupReferenceName   string                               `json:"groupReferenceName,omitempty"`
	GroupLocalizationID  string                               `json:"groupLocalizationId,omitempty"`
	SubscriptionID       string                               `json:"subscriptionId,omitempty"`
	ReferenceName        string                               `json:"referenceName,omitempty"`
	ProductID            string                               `json:"productId,omitempty"`
	SubscriptionPeriod   string                               `json:"subscriptionPeriod,omitempty"`
	Locale               string                               `json:"locale,omitempty"`
	PriceTerritory       string                               `json:"priceTerritory,omitempty"`
	LocalizationID       string                               `json:"localizationId,omitempty"`
	ReviewScreenshotID   string                               `json:"reviewScreenshotId,omitempty"`
	AvailabilityID       string                               `json:"availabilityId,omitempty"`
	ResolvedPricePointID string                               `json:"resolvedPricePointId,omitempty"`
	Verification         *subscriptionsSetupVerification      `json:"verification,omitempty"`
	Diagnostics          []validation.SubscriptionDiagnostics `json:"diagnostics,omitempty"`
	FailedStep           string                               `json:"failedStep,omitempty"`
	Steps                []subscriptionsSetupStepResult       `json:"steps"`
}

type subscriptionsSetupVerification struct {
	Status                   string    `json:"status"`
	SubscriptionState        string    `json:"subscriptionState,omitempty"`
	GroupExists              *bool     `json:"groupExists,omitempty"`
	SubscriptionExists       bool      `json:"subscriptionExists,omitempty"`
	LocalizationExists       *bool     `json:"localizationExists,omitempty"`
	GroupLocalizationExists  *bool     `json:"groupLocalizationExists,omitempty"`
	ReviewScreenshotVerified *bool     `json:"reviewScreenshotVerified,omitempty"`
	ReviewScreenshotState    string    `json:"reviewScreenshotState,omitempty"`
	PriceVerified            *bool     `json:"priceVerified,omitempty"`
	AvailabilityVerified     *bool     `json:"availabilityVerified,omitempty"`
	PriceTerritory           string    `json:"priceTerritory,omitempty"`
	CurrentPrice             *subMoney `json:"currentPrice,omitempty"`
	ScheduledPrice           *subMoney `json:"scheduledPrice,omitempty"`
	ScheduledStartDate       string    `json:"scheduledStartDate,omitempty"`
	Territories              []string  `json:"territories,omitempty"`
	PriceCoverageVerified    *bool     `json:"priceCoverageVerified,omitempty"`
	PricedTerritories        []string  `json:"pricedTerritories,omitempty"`
	MissingPriceTerritories  []string  `json:"missingPriceTerritories,omitempty"`
}

type subscriptionsSetupConflictError struct {
	message string
}

func (e subscriptionsSetupConflictError) Error() string {
	return e.message
}

func (e subscriptionsSetupConflictError) Unwrap() error {
	return asc.ErrConflict
}

func newSubscriptionsSetupConflictError(format string, args ...any) error {
	return subscriptionsSetupConflictError{message: fmt.Sprintf(format, args...)}
}

// newSubscriptionsSetupCommand returns the high-level subscriptions bootstrap workflow command.
func newSubscriptionsSetupCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("setup", flag.ExitOnError)
	lastBool := &lastVisitedBoolFlag{}

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	groupID := shared.BindResourceIDFlag(fs, "group-id", "subscriptionGroups", "Existing subscription group ID")
	groupReferenceName := fs.String("group-reference-name", "", "Reference name for a new subscription group")
	groupRefNameAlias := fs.String("group-ref-name", "", "Reference name alias for a new subscription group")
	groupLocale := fs.String("group-locale", "", "Locale for the subscription group localization (e.g., en-US)")
	groupDisplayName := fs.String("group-display-name", "", "Localized display name for the subscription group")
	groupCustomAppName := fs.String("group-custom-app-name", "", "Optional custom app name for the subscription group localization")

	referenceName := fs.String("reference-name", "", "Subscription reference name")
	refNameAlias := fs.String("ref-name", "", "Subscription reference name alias")
	productID := fs.String("product-id", "", "Product ID (e.g., com.example.sub.monthly)")
	reviewNote := fs.String("review-note", "", "Review note for App Review")
	subscriptionPeriod := fs.String("subscription-period", "", "Subscription period: "+strings.Join(subscriptionPeriodValues, ", "))
	var groupLevel optionalInt
	fs.Var(&groupLevel, "group-level", "Subscription ordering level (positive integer)")
	familySharable := &bindVisitedBoolFlag(fs, lastBool, "family-sharable", "Enable Family Sharing (cannot be undone)").value

	locale := fs.String("locale", "", "Locale for the first subscription localization (e.g., en-US)")
	displayName := fs.String("display-name", "", "Display name for the first subscription localization")
	nameAlias := fs.String("name", "", "Display name alias")
	description := fs.String("description", "", fmt.Sprintf("Description for the first subscription localization (at most %d characters)", shared.ProductLocalizationDescriptionMaxLength))
	reviewScreenshot := fs.String("review-screenshot", "", "Path to the App Review screenshot for the subscription")

	priceTerritory := fs.String("price-territory", "", "Territory used to resolve and verify the initial subscription price (accepts alpha-2, alpha-3, or exact English country name); when setup creates the availability without --territories or --all-territories, it covers only this territory")
	pricePointID := shared.BindResourceIDFlag(fs, "price-point-id", "subscriptionPricePoints", "Explicit price point ID for the initial subscription price")
	tier := fs.Int("tier", 0, "Pricing tier number for the initial subscription price")
	price := fs.String("price", "", "Customer price for the initial subscription price")
	startDate := fs.String("start-date", "", "Start date for the initial subscription price (YYYY-MM-DD)")
	refresh := &bindVisitedBoolFlag(fs, lastBool, "refresh", "Force refresh of the subscription price-point tier cache when resolving --tier or --price").value

	territories := shared.OnceCSVFlag(fs, "territories", "", "Availability territories to enable after creation (comma-separated; accepts alpha-2, alpha-3, or exact English country names); without it or --all-territories, new availability covers only --price-territory")
	allTerritories := &bindVisitedBoolFlag(fs, lastBool, "all-territories", "Make the subscription available in every territory in Apple's current territory catalog (mutually exclusive with --territories)").value
	excludeTerritories := shared.BindExcludeTerritoriesFlag(fs)
	availableInNewTerritories := &bindVisitedBoolFlag(fs, lastBool, "available-in-new-territories", "Include new territories automatically when creating availability").value
	enableMonthlyCommitment := &bindVisitedBoolFlag(fs, lastBool, "enable-monthly-commitment", "Also configure Monthly with 12-Month Commitment availability for ONE_YEAR subscriptions").value
	noVerify := &bindVisitedBoolFlag(fs, lastBool, "no-verify", "Skip post-create readback verification for faster execution").value
	repair := &bindVisitedBoolFlag(fs, lastBool, "repair", "Atomically rebuild and re-save the complete equalized price matrix").value
	output := d.BindOutputFlags(fs)
	shared.SetCommandConstraints(fs, shared.ProductLocalizationDescriptionConstraints)

	shared.HideFlagFromHelp(fs.Lookup("group-ref-name"))
	shared.HideFlagFromHelp(fs.Lookup("ref-name"))
	shared.HideFlagFromHelp(fs.Lookup("name"))

	return &ffcli.Command{
		Name:       "setup",
		ShortUsage: "asc subscriptions setup [flags]",
		ShortHelp:  "Create or reconcile a subscription with complete App Store metadata.",
		LongHelp: `Create or reconcile a subscription and its required App Store metadata,
including group localization, subscription localization, review screenshot,
pricing, and availability.

The setup command is create-oriented: use it when you want a one-shot happy
path for a new subscription. Existing low-level commands remain available
for partial updates, repair flows, and advanced cases.

Setup uses Apple's price-point equalizations to materialize the complete App
Store price matrix. Sale availability remains the independently selected subset.

By default, setup reads Apple's final subscription state back and verifies the
resulting metadata, screenshot delivery, pricing, and availability. Verification
passes only when Apple reports a complete state, which needs group and
subscription localizations, a review screenshot, a price, and availability. A
final MISSING_METADATA state fails the command and includes deep diagnostics
when --app is available. Use --repair to atomically rebuild and re-save that
complete matrix even when the selected base price is unchanged. Add --no-verify
when an invocation leaves metadata for later commands, then check the result
with asc validate subscriptions once that metadata exists.

The subscription and group localization flags use Apple's deprecated v1
localization resources and remain only for compatibility. Setup writes the
localizations itself; do not create them again after it. To use version-scoped
localizations instead, leave these flags out, create or resolve subscription
and group versions, then use their localization commands.

Examples:
  asc subscriptions setup --app "APP_ID" --group-reference-name "Pro" --reference-name "Pro Monthly" --product-id "com.example.pro.monthly" --subscription-period ONE_MONTH --price "2.99" --price-territory "United States" --territories "US,Canada" --review-screenshot "./review.png" --no-verify
  asc subscriptions setup --group-id "GROUP_ID" --reference-name "Pro Monthly" --product-id "com.example.pro.monthly" --subscription-period ONE_MONTH --all-territories --available-in-new-territories --no-verify
  asc subscriptions setup --group-id "GROUP_ID" --reference-name "Pro Monthly" --product-id "com.example.pro.monthly" --subscription-period ONE_MONTH --all-territories --exclude-territories "CHN"
  asc subscriptions setup --group-id "GROUP_ID" --reference-name "Pro Monthly" --product-id "com.example.pro.monthly" --subscription-period ONE_MONTH --no-verify
  asc subscriptions setup --group-id "GROUP_ID" --reference-name "Pro Yearly" --product-id "com.example.pro.yearly" --subscription-period ONE_YEAR --group-level 1 --review-note "Same paywall structure, design may differ" --no-verify`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RecoverBoolFlagTailArgs(fs, args, lastBool.value); err != nil {
				return err
			}

			groupReferenceNameValue, err := resolveSubscriptionsSetupAlias(*groupReferenceName, *groupRefNameAlias, "--group-reference-name", "--group-ref-name")
			if err != nil {
				return d.UsageErr(err)
			}
			referenceNameValue, err := resolveSubscriptionsSetupAlias(*referenceName, *refNameAlias, "--reference-name", "--ref-name")
			if err != nil {
				return d.UsageErr(err)
			}
			displayNameValue, err := resolveSubscriptionsSetupAlias(*displayName, *nameAlias, "--display-name", "--name")
			if err != nil {
				return d.UsageErr(err)
			}

			priceTerritoryValue := strings.TrimSpace(*priceTerritory)
			if shared.FlagProvided(fs, "price-territory") && priceTerritoryValue == "" {
				return d.InvalidUsageError("--price-territory cannot be empty")
			}
			if priceTerritoryValue != "" {
				priceTerritoryValue, err = ascterritory.Normalize(priceTerritoryValue)
				if err != nil {
					return d.UsageErr(shared.TerritoryFlagError("--price-territory", err))
				}
			}
			territoryValues, err := shared.NormalizeASCTerritoryFlagCSV("--territories", *territories)
			if err != nil {
				return d.UsageErr(err)
			}

			if (strings.TrimSpace(*territories) != "" || shared.FlagProvided(fs, "territories")) && *allTerritories {
				fmt.Fprintln(d.IO.ErrOut, "Error: --territories and --all-territories are mutually exclusive")
				return shared.WithDiagnostic(shared.InvalidValueUsageError("--all-territories"), shared.DiagnosticConflictingInput, "--all-territories")
			}
			excludedTerritories, err := excludeTerritories.Resolve(d, *allTerritories)
			if err != nil {
				return err
			}

			opts := subscriptionsSetupOptions{
				TypedApp:                  d.TypedFlagValue(fs.Lookup("app")),
				AppID:                     d.ResolveAppID(*appID),
				GroupID:                   strings.TrimSpace(*groupID),
				GroupReferenceName:        groupReferenceNameValue,
				GroupLocale:               strings.TrimSpace(*groupLocale),
				GroupDisplayName:          strings.TrimSpace(*groupDisplayName),
				GroupCustomAppName:        strings.TrimSpace(*groupCustomAppName),
				ReferenceName:             referenceNameValue,
				ProductID:                 strings.TrimSpace(*productID),
				ReviewNote:                strings.TrimSpace(*reviewNote),
				GroupLevel:                groupLevel,
				FamilySharable:            *familySharable,
				FamilySharableGiven:       shared.FlagProvided(fs, "family-sharable"),
				Locale:                    strings.TrimSpace(*locale),
				DisplayName:               displayNameValue,
				Description:               strings.TrimSpace(*description),
				DescriptionGiven:          shared.FlagProvided(fs, "description"),
				ReviewScreenshot:          strings.TrimSpace(*reviewScreenshot),
				PriceTerritory:            priceTerritoryValue,
				PricePointID:              strings.TrimSpace(*pricePointID),
				Tier:                      *tier,
				Price:                     strings.TrimSpace(*price),
				Territories:               territoryValues,
				AllTerritories:            *allTerritories,
				ExcludedTerritories:       excludedTerritories,
				AvailableInNewTerritories: *availableInNewTerritories,
				AvailableInNewGiven:       shared.FlagProvided(fs, "available-in-new-territories"),
				EnableMonthlyCommitment:   *enableMonthlyCommitment,
				RefreshTierCache:          *refresh,
				NoVerify:                  *noVerify,
				Repair:                    *repair,
			}

			if opts.GroupID == "" && opts.GroupReferenceName == "" {
				return d.MissingUsageError("one of --group-id or --group-reference-name is required")
			}
			if opts.GroupID != "" && opts.GroupReferenceName != "" {
				return d.InvalidUsageError("--group-id and --group-reference-name are mutually exclusive")
			}
			if opts.GroupID == "" && opts.AppID == "" {
				return d.MissingUsageError("--app is required when creating a new group")
			}
			if opts.ReferenceName == "" {
				return d.RequiredFlagError("--reference-name", "--reference-name is required")
			}
			if opts.ProductID == "" {
				return d.RequiredFlagError("--product-id", "--product-id is required")
			}
			if err := validateSubscriptionReviewFlags(d, fs, opts.ReviewNote, opts.GroupLevel); err != nil {
				return err
			}

			normalizedPeriod, err := normalizeSubscriptionPeriod(*subscriptionPeriod, false)
			if err != nil {
				return d.UsageErr(err)
			}
			opts.SubscriptionPeriod = normalizedPeriod
			if opts.EnableMonthlyCommitment && opts.SubscriptionPeriod != asc.SubscriptionPeriodOneYear {
				return d.UsageError("--enable-monthly-commitment requires --subscription-period ONE_YEAR")
			}
			if opts.EnableMonthlyCommitment {
				return d.InvalidUsageError("--enable-monthly-commitment is not supported by setup yet; create the ONE_YEAR subscription first, then run `asc subscriptions pricing monthly-commitment enable`")
			}

			if opts.hasLocalization() ||
				shared.FlagProvided(fs, "locale", "display-name", "name") {
				if opts.Locale == "" {
					return d.MissingUsageError("--locale is required when localization flags are provided")
				}
				if opts.DisplayName == "" {
					return d.MissingUsageError("--display-name is required when localization flags are provided")
				}
				if err := shared.ValidateProductLocalizationDescription(d, opts.Description); err != nil {
					return err
				}
			}
			if opts.hasGroupLocalization() ||
				shared.FlagProvided(fs, "group-locale", "group-display-name") {
				if opts.GroupLocale == "" {
					return d.MissingUsageError("--group-locale is required when group localization flags are provided")
				}
				if opts.GroupDisplayName == "" {
					return d.MissingUsageError("--group-display-name is required when group localization flags are provided")
				}
			}
			if opts.hasLocalization() || opts.hasGroupLocalization() {
				fmt.Fprintln(d.IO.ErrOut, "Warning: localization flags on `asc subscriptions setup` use deprecated v1 localization resources. Setup writes these localizations itself, so do not create them again after it succeeds.")
			}
			if opts.Repair && !opts.hasPricing(*startDate) {
				return d.UsageError("--repair requires pricing flags")
			}
			if opts.ReviewScreenshot != "" {
				if err := validateSubscriptionReviewScreenshotFile(opts.ReviewScreenshot); err != nil {
					return d.ReviewScreenshotUsageError("--review-screenshot", fmt.Sprintf("invalid --review-screenshot: %v", err))
				}
			}

			if shared.FlagProvided(fs, "price-point-id") && opts.PricePointID == "" {
				return d.InvalidUsageError("--price-point-id cannot be empty")
			}
			if shared.FlagProvided(fs, "price") && opts.Price == "" {
				return d.InvalidUsageError("--price cannot be empty")
			}
			if err := shared.ValidateFinitePriceFlag("--price", opts.Price); err != nil {
				return d.UsageErr(err)
			}
			if shared.FlagProvided(fs, "tier") && opts.Tier <= 0 {
				return d.InvalidUsageError("--tier must be a positive integer")
			}
			hasPricing := opts.hasPricing(*startDate)
			if hasPricing {
				if opts.PriceTerritory == "" {
					return d.MissingUsageError("--price-territory is required when pricing flags are provided")
				}
				selectorCount := 0
				if opts.PricePointID != "" {
					selectorCount++
				}
				if opts.Tier > 0 {
					selectorCount++
				}
				if opts.Price != "" {
					selectorCount++
				}
				if selectorCount == 0 {
					return d.MissingUsageError("one of --price-point-id, --tier, or --price is required when pricing flags are provided")
				}
				if selectorCount > 1 {
					return d.InvalidUsageError("--price-point-id, --tier, and --price are mutually exclusive")
				}
				if err := d.PricePointTerritoryError(opts.PricePointID, "--price-territory", opts.PriceTerritory, "asc subscriptions pricing price-points list --subscription-id SUBSCRIPTION_ID"); err != nil {
					return err
				}
			}

			if strings.TrimSpace(*startDate) != "" {
				normalizedStartDate, err := shared.NormalizeDate(*startDate, "--start-date")
				if err != nil {
					return d.UsageErr(err)
				}
				opts.StartDate = normalizedStartDate
			}

			if opts.hasAvailability() && !opts.AllTerritories && len(subscriptionsSetupAvailabilityTerritories(opts)) == 0 {
				return d.MissingUsageError("--territories or --all-territories is required when availability flags are provided unless --price-territory can be used to derive availability")
			}

			result, runErr := executeSubscriptionsSetup(ctx, d, opts)
			if printErr := printSubscriptionsSetupResult(d, &result, *output.Output, *output.Pretty); printErr != nil {
				return printErr
			}
			if runErr != nil {
				writeSubscriptionsSetupFailure(d.IO.ErrOut, &result, runErr)
				return shared.NewStderrReportedError(runErr)
			}
			return nil
		},
	}
}

func writeSubscriptionsSetupFailure(w io.Writer, result *subscriptionsSetupResult, err error) {
	fmt.Fprintf(w, "Error: subscriptions setup: %s: %s\n", result.FailedStep, shared.SanitizeTerminal(result.Error))
	for _, diagnostic := range result.Diagnostics {
		for _, row := range diagnostic.Rows {
			if row.Blocking && row.Status != validation.DiagnosticStatusYes {
				fmt.Fprintf(w, "- %s: %s\n", row.Label, shared.SanitizeTerminal(row.Remediation))
			}
		}
	}
	if hint := cmp.Or(errfmt.ConflictNextStep("asc subscriptions setup", err), errfmt.Classify(err).Hint); hint != "" {
		fmt.Fprintf(w, "Hint: %s\n", shared.SanitizeTerminal(hint))
	}
}

func executeSubscriptionsSetup(ctx context.Context, d *shared.Deps, opts subscriptionsSetupOptions) (subscriptionsSetupResult, error) {
	result := subscriptionsSetupResult{
		Status:             "ok",
		AppID:              opts.AppID,
		GroupID:            opts.GroupID,
		GroupReferenceName: opts.GroupReferenceName,
		ReferenceName:      opts.ReferenceName,
		ProductID:          opts.ProductID,
		SubscriptionPeriod: string(opts.SubscriptionPeriod),
		Locale:             opts.Locale,
		PriceTerritory:     opts.PriceTerritory,
		Steps:              make([]subscriptionsSetupStepResult, 0, 7),
	}

	client, err := d.Client()
	if err != nil {
		result.Status = "error"
		result.Error = err.Error()
		result.FailedStep = subscriptionsSetupStepEnsureGroup
		result.Steps = append(result.Steps, subscriptionsSetupStepResult{
			Name:    subscriptionsSetupStepEnsureGroup,
			Status:  "failed",
			Message: err.Error(),
		})
		return result, fmt.Errorf("subscriptions setup: %w", err)
	}

	if opts.AllTerritories {
		opts.Territories, _, err = fetchAllTerritoryIDs(ctx, d, client, opts.ExcludedTerritories, false)
		if err != nil {
			return failSubscriptionsSetupStep(result, subscriptionsSetupStepSetAvailability, err, "failed to read the territory catalog")
		}
	}
	availabilityTerritories := subscriptionsSetupAvailabilityTerritories(opts)

	reusedGroup := strings.TrimSpace(opts.GroupID) != ""
	if strings.TrimSpace(opts.GroupID) == "" {
		groupCtx, groupCancel := d.Timeout(ctx)
		groupID, found, err := findExistingSubscriptionSetupGroup(groupCtx, client, opts.AppID, opts.GroupReferenceName)
		groupCancel()
		if err != nil {
			result.Status = "error"
			result.Error = err.Error()
			result.FailedStep = subscriptionsSetupStepEnsureGroup
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepEnsureGroup,
				Status:  "failed",
				Message: err.Error(),
			})
			return result, fmt.Errorf("subscriptions setup: failed to find existing group: %w", err)
		}
		if found {
			reusedGroup = true
			result.GroupID = groupID
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepEnsureGroup,
				Status:  "completed",
				ID:      result.GroupID,
				Message: "used existing group",
			})
		} else {
			groupCtx, groupCancel := d.Timeout(ctx)
			groupResp, err := client.CreateSubscriptionGroup(groupCtx, opts.AppID, asc.SubscriptionGroupCreateAttributes{
				ReferenceName: opts.GroupReferenceName,
			})
			groupCancel()
			if err != nil {
				result.Status = "error"
				result.Error = err.Error()
				result.FailedStep = subscriptionsSetupStepEnsureGroup
				result.Steps = append(result.Steps, subscriptionsSetupStepResult{
					Name:    subscriptionsSetupStepEnsureGroup,
					Status:  "failed",
					Message: err.Error(),
				})
				return result, fmt.Errorf("subscriptions setup: failed to create group: %w", err)
			}
			result.GroupID = strings.TrimSpace(groupResp.Data.ID)
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:   subscriptionsSetupStepEnsureGroup,
				Status: "completed",
				ID:     result.GroupID,
			})
		}
	} else {
		if strings.TrimSpace(opts.TypedApp) != "" {
			appID, err := requireSubscriptionSetupGroupInApp(ctx, d, client, opts.AppID, result.GroupID)
			if err != nil {
				return failSubscriptionsSetupStep(result, subscriptionsSetupStepEnsureGroup, err, "failed to verify the group")
			}
			opts.AppID, result.AppID = appID, appID
		} else if opts.AppID != "" {
			// The app comes from ASC_APP_ID or the configuration and may not own
			// the group. App Store Connect reports no app on a group, so a wrong
			// one is left out instead of replaced.
			appID, err := requireSubscriptionSetupGroupInApp(ctx, d, client, opts.AppID, result.GroupID)
			if err != nil {
				fmt.Fprintf(d.IO.ErrOut, "Note: the result names no app, because the configured app was not confirmed as the owner of the group: %s\n", shared.SanitizeTerminal(err.Error()))
			}
			opts.AppID, result.AppID = appID, appID
		}
		result.Steps = append(result.Steps, subscriptionsSetupStepResult{
			Name:    subscriptionsSetupStepEnsureGroup,
			Status:  "completed",
			ID:      result.GroupID,
			Message: "used existing group",
		})
	}

	if !opts.hasGroupLocalization() {
		result.Steps = append(result.Steps, subscriptionsSetupStepResult{
			Name:    subscriptionsSetupStepCreateGroupLocalization,
			Status:  "skipped",
			Message: "no group localization flags provided",
		})
	} else {
		groupLocCtx, groupLocCancel := d.Timeout(ctx)
		groupLocalization, found, err := findExistingSubscriptionSetupGroupLocalization(groupLocCtx, client, result.GroupID, opts.GroupLocale)
		groupLocCancel()
		if err != nil {
			return failSubscriptionsSetupStep(result, subscriptionsSetupStepCreateGroupLocalization, err, "failed to inspect group localization")
		}
		if found {
			if err := validateExistingSubscriptionSetupGroupLocalization(groupLocalization, opts); err != nil {
				return failSubscriptionsSetupStep(result, subscriptionsSetupStepCreateGroupLocalization, err, "group localization does not match")
			}
			result.GroupLocalizationID = strings.TrimSpace(groupLocalization.ID)
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepCreateGroupLocalization,
				Status:  "completed",
				ID:      result.GroupLocalizationID,
				Message: "used existing group localization",
			})
		} else {
			attrs := asc.SubscriptionGroupLocalizationCreateAttributes{
				Locale: opts.GroupLocale,
				Name:   opts.GroupDisplayName,
			}
			if opts.GroupCustomAppName != "" {
				attrs.CustomAppName = opts.GroupCustomAppName
			}
			groupLocCtx, groupLocCancel := d.Timeout(ctx)
			groupLocalizationResp, err := client.CreateSubscriptionGroupLocalization(groupLocCtx, result.GroupID, attrs) //nolint:staticcheck // Compatibility path retained during the App Store Connect API 4.4.1 deprecation window.
			groupLocCancel()
			if err != nil {
				return failSubscriptionsSetupStep(result, subscriptionsSetupStepCreateGroupLocalization, err, "failed to create group localization")
			}
			result.GroupLocalizationID = strings.TrimSpace(groupLocalizationResp.Data.ID)
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:   subscriptionsSetupStepCreateGroupLocalization,
				Status: "completed",
				ID:     result.GroupLocalizationID,
			})
		}
	}

	subAttrs := asc.SubscriptionCreateAttributes{
		Name:       opts.ReferenceName,
		ProductID:  opts.ProductID,
		ReviewNote: opts.ReviewNote,
	}
	if opts.SubscriptionPeriod != "" {
		subAttrs.SubscriptionPeriod = string(opts.SubscriptionPeriod)
	}
	if opts.GroupLevel.IsSet() {
		level := opts.GroupLevel.Value()
		subAttrs.GroupLevel = &level
	}
	if opts.FamilySharable {
		val := true
		subAttrs.FamilySharable = &val
	}

	reusedSubscription := false
	if reusedGroup {
		subCtx, subCancel := d.Timeout(ctx)
		existingSub, found, err := findExistingSubscriptionSetupSubscription(subCtx, client, result.GroupID, opts.ProductID)
		subCancel()
		if err != nil {
			result.Status = "error"
			result.Error = err.Error()
			result.FailedStep = subscriptionsSetupStepCreateSubscription
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepCreateSubscription,
				Status:  "failed",
				Message: err.Error(),
			})
			return result, fmt.Errorf("subscriptions setup: failed to find existing subscription: %w", err)
		}
		if found {
			if err := validateExistingSubscriptionSetupSubscription(existingSub, subAttrs, opts); err != nil {
				result.Status = "error"
				result.Error = err.Error()
				result.FailedStep = subscriptionsSetupStepCreateSubscription
				result.Steps = append(result.Steps, subscriptionsSetupStepResult{
					Name:    subscriptionsSetupStepCreateSubscription,
					Status:  "failed",
					Message: err.Error(),
				})
				return result, fmt.Errorf("subscriptions setup: %w", err)
			}
			reusedSubscription = true
			result.SubscriptionID = strings.TrimSpace(existingSub.ID)
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepCreateSubscription,
				Status:  "completed",
				ID:      result.SubscriptionID,
				Message: "used existing subscription",
			})
		}
	}
	if !reusedSubscription {
		subCtx, subCancel := d.Timeout(ctx)
		subResp, err := client.CreateSubscription(subCtx, result.GroupID, subAttrs)
		subCancel()
		if err != nil {
			result.Status = "error"
			result.Error = err.Error()
			result.FailedStep = subscriptionsSetupStepCreateSubscription
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepCreateSubscription,
				Status:  "failed",
				Message: err.Error(),
			})
			return result, fmt.Errorf("subscriptions setup: failed to create subscription: %w", err)
		}

		result.SubscriptionID = strings.TrimSpace(subResp.Data.ID)
		result.Steps = append(result.Steps, subscriptionsSetupStepResult{
			Name:   subscriptionsSetupStepCreateSubscription,
			Status: "completed",
			ID:     result.SubscriptionID,
		})
		if got := subResp.Data.Attributes.GroupLevel; subAttrs.GroupLevel != nil && got != 0 && got != *subAttrs.GroupLevel {
			fmt.Fprintf(d.IO.ErrOut, "Warning: App Store Connect created the subscription with group level %d, not %d. Change it with `asc subscriptions update --id %s --group-level %d`.\n", got, *subAttrs.GroupLevel, shared.SanitizeTerminal(result.SubscriptionID), *subAttrs.GroupLevel)
		}
	}

	var preflightPricePointID string
	var preflightFoundPrice bool
	var preflightHasExistingPrices bool
	pricePreflightDone := false
	if reusedSubscription && opts.hasPricing(opts.StartDate) {
		pricePointCtx, pricePointCancel := d.Timeout(ctx)
		resolvedPricePointID, err := resolveExpectedSubscriptionSetupPricePoint(pricePointCtx, d, client, result.SubscriptionID, opts)
		pricePointCancel()
		if err != nil {
			result.Status = "error"
			result.Error = err.Error()
			result.FailedStep = subscriptionsSetupStepResolvePricePoint
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepResolvePricePoint,
				Status:  "failed",
				Message: err.Error(),
			})
			return result, err
		}
		preflightPricePointID = resolvedPricePointID
		priceAttrs := asc.SubscriptionPriceCreateAttributes{
			StartDate: opts.StartDate,
			PlanType:  asc.SubscriptionPlanTypeUpfront,
		}
		priceCtx, priceCancel := d.Timeout(ctx)
		preflightFoundPrice, preflightHasExistingPrices, err = findExistingSubscriptionSetupPrice(priceCtx, d, client, result.SubscriptionID, resolvedPricePointID, opts.PriceTerritory, priceAttrs)
		priceCancel()
		if err != nil {
			result.Status = "error"
			result.Error = err.Error()
			result.FailedStep = subscriptionsSetupStepSetPrice
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepSetPrice,
				Status:  "failed",
				Message: err.Error(),
			})
			return result, fmt.Errorf("subscriptions setup: failed to find existing price: %w", err)
		}
		pricePreflightDone = true
		if preflightHasExistingPrices && !preflightFoundPrice && !opts.Repair {
			err := mismatchedExistingSubscriptionSetupPriceError(result.SubscriptionID)
			result.Status = "error"
			result.Error = err.Error()
			result.FailedStep = subscriptionsSetupStepSetPrice
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepSetPrice,
				Status:  "failed",
				Message: err.Error(),
			})
			return result, err
		}
	}

	var preflightAvailabilityID string
	var preflightFoundAvailability bool
	var preflightHasAvailability bool
	availabilityPreflightDone := false
	if reusedSubscription && len(availabilityTerritories) > 0 {
		availabilityCtx, availabilityCancel := d.Timeout(ctx)
		preflightAvailabilityID, preflightFoundAvailability, preflightHasAvailability, err = findExistingSubscriptionSetupAvailability(availabilityCtx, client, result.SubscriptionID, availabilityTerritories, opts)
		availabilityCancel()
		if err != nil {
			result.Status = "error"
			result.Error = err.Error()
			result.FailedStep = subscriptionsSetupStepSetAvailability
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepSetAvailability,
				Status:  "failed",
				Message: err.Error(),
			})
			return result, fmt.Errorf("subscriptions setup: failed to find existing availability: %w", err)
		}
		availabilityPreflightDone = true
		if preflightHasAvailability && !preflightFoundAvailability {
			err := mismatchedExistingSubscriptionSetupAvailabilityError(result.SubscriptionID, opts)
			result.Status = "error"
			result.Error = err.Error()
			result.FailedStep = subscriptionsSetupStepSetAvailability
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepSetAvailability,
				Status:  "failed",
				Message: err.Error(),
			})
			return result, err
		}
	}

	if !opts.hasLocalization() {
		result.Steps = append(result.Steps, subscriptionsSetupStepResult{
			Name:    subscriptionsSetupStepCreateLocalization,
			Status:  "skipped",
			Message: "no localization flags provided",
		})
	} else {
		reusedLocalization := false
		if reusedSubscription {
			locCtx, locCancel := d.Timeout(ctx)
			localization, found, err := findExistingSubscriptionSetupLocalization(locCtx, client, result.SubscriptionID, opts.Locale)
			locCancel()
			if err != nil {
				result.Status = "error"
				result.Error = err.Error()
				result.FailedStep = subscriptionsSetupStepCreateLocalization
				result.Steps = append(result.Steps, subscriptionsSetupStepResult{
					Name:    subscriptionsSetupStepCreateLocalization,
					Status:  "failed",
					Message: err.Error(),
				})
				return result, fmt.Errorf("subscriptions setup: failed to find existing localization: %w", err)
			}
			if found {
				if err := validateExistingSubscriptionSetupLocalization(localization, opts); err != nil {
					result.Status = "error"
					result.Error = err.Error()
					result.FailedStep = subscriptionsSetupStepCreateLocalization
					result.Steps = append(result.Steps, subscriptionsSetupStepResult{
						Name:    subscriptionsSetupStepCreateLocalization,
						Status:  "failed",
						Message: err.Error(),
					})
					return result, fmt.Errorf("subscriptions setup: %w", err)
				}
				reusedLocalization = true
				result.LocalizationID = strings.TrimSpace(localization.ID)
				result.Steps = append(result.Steps, subscriptionsSetupStepResult{
					Name:    subscriptionsSetupStepCreateLocalization,
					Status:  "completed",
					ID:      result.LocalizationID,
					Message: "used existing localization",
				})
			}
		}
		if !reusedLocalization {
			locCtx, locCancel := d.Timeout(ctx)
			locResp, err := client.CreateSubscriptionLocalization(locCtx, result.SubscriptionID, asc.SubscriptionLocalizationCreateAttributes{ //nolint:staticcheck // Compatibility path retained during the App Store Connect API 4.4.1 deprecation window.
				Name:        opts.DisplayName,
				Locale:      opts.Locale,
				Description: opts.Description,
			})
			locCancel()
			if err != nil {
				result.Status = "error"
				result.Error = err.Error()
				result.FailedStep = subscriptionsSetupStepCreateLocalization
				result.Steps = append(result.Steps, subscriptionsSetupStepResult{
					Name:    subscriptionsSetupStepCreateLocalization,
					Status:  "failed",
					Message: err.Error(),
				})
				return result, fmt.Errorf("subscriptions setup: failed to create localization: %w", err)
			}
			result.LocalizationID = strings.TrimSpace(locResp.Data.ID)
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:   subscriptionsSetupStepCreateLocalization,
				Status: "completed",
				ID:     result.LocalizationID,
			})
			if opts.Description == "" {
				fmt.Fprintf(d.IO.ErrOut, "Warning: the %s localization has no description, so the subscription is not ready for review. Find the version with `asc subscriptions versions list %s--subscription-id %s` and its localization with `asc subscriptions versions localizations list --version-id VERSION_ID`, then add one with `asc subscriptions versions localizations update --id LOCALIZATION_ID --description TEXT`.\n", shared.SanitizeTerminal(opts.Locale), subscriptionAppArg(opts.TypedApp), shared.SanitizeTerminal(result.SubscriptionID))
			}
		}
	}

	if opts.ReviewScreenshot == "" {
		result.Steps = append(result.Steps, subscriptionsSetupStepResult{
			Name:    subscriptionsSetupStepUploadReviewScreenshot,
			Status:  "skipped",
			Message: "no review screenshot provided",
		})
	} else {
		// Flag validation rejected an unusable file before any request; check
		// the snapshot being uploaded in case the file changed while earlier
		// steps ran, and warn here so warnings describe the uploaded bytes.
		snapshot, info, cleanupSnapshot, err := snapshotSubscriptionReviewScreenshot(opts.ReviewScreenshot)
		if err != nil {
			return failSubscriptionsSetupStep(result, subscriptionsSetupStepUploadReviewScreenshot, err, "invalid review screenshot")
		}
		defer cleanupSnapshot()
		if err := d.PreflightReviewScreenshot(opts.ReviewScreenshot, snapshot, info.Size()); err != nil {
			return failSubscriptionsSetupStep(result, subscriptionsSetupStepUploadReviewScreenshot, err, "invalid review screenshot")
		}
		checksum, err := asc.ComputeChecksumFromReader(io.NewSectionReader(snapshot, 0, info.Size()), asc.ChecksumAlgorithmMD5)
		if err != nil {
			return failSubscriptionsSetupStep(result, subscriptionsSetupStepUploadReviewScreenshot, err, "review screenshot checksum failed")
		}
		screenshotResp, err := createOrResumeSubscriptionReviewScreenshot(ctx, d, client, result.SubscriptionID, snapshot, info, checksum.Hash)
		if err != nil {
			return failSubscriptionsSetupStep(result, subscriptionsSetupStepUploadReviewScreenshot, remapSubscriptionSetupReviewScreenshotDiagnostic(err), "failed to upload review screenshot")
		}
		result.ReviewScreenshotID = strings.TrimSpace(screenshotResp.Data.ID)
		result.Steps = append(result.Steps, subscriptionsSetupStepResult{
			Name:   subscriptionsSetupStepUploadReviewScreenshot,
			Status: "completed",
			ID:     result.ReviewScreenshotID,
		})
	}

	if !opts.hasPricing(opts.StartDate) {
		result.Steps = append(
			result.Steps,
			subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepResolvePricePoint,
				Status:  "skipped",
				Message: "no pricing flags provided",
			},
			subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepSetPrice,
				Status:  "skipped",
				Message: "no pricing flags provided",
			},
		)
	} else {
		resolvedPricePointID := preflightPricePointID
		if !pricePreflightDone {
			pricePointCtx, pricePointCancel := d.Timeout(ctx)
			var err error
			resolvedPricePointID, err = resolveExpectedSubscriptionSetupPricePoint(pricePointCtx, d, client, result.SubscriptionID, opts)
			pricePointCancel()
			if err != nil {
				result.Status = "error"
				result.Error = err.Error()
				result.FailedStep = subscriptionsSetupStepResolvePricePoint
				result.Steps = append(result.Steps, subscriptionsSetupStepResult{
					Name:    subscriptionsSetupStepResolvePricePoint,
					Status:  "failed",
					Message: err.Error(),
				})
				return result, err
			}
		}
		result.ResolvedPricePointID = resolvedPricePointID
		result.Steps = append(result.Steps, subscriptionsSetupStepResult{
			Name:   subscriptionsSetupStepResolvePricePoint,
			Status: "completed",
			ID:     result.ResolvedPricePointID,
		})

		priceAttrs := asc.SubscriptionPriceCreateAttributes{
			StartDate: opts.StartDate,
			PlanType:  asc.SubscriptionPlanTypeUpfront,
		}
		found := false
		hasExistingPrices := false
		if reusedSubscription {
			if pricePreflightDone {
				found = preflightFoundPrice
				hasExistingPrices = preflightHasExistingPrices
			} else {
				priceCtx, priceCancel := d.Timeout(ctx)
				found, hasExistingPrices, err = findExistingSubscriptionSetupPrice(priceCtx, d, client, result.SubscriptionID, result.ResolvedPricePointID, opts.PriceTerritory, priceAttrs)
				priceCancel()
				if err != nil {
					result.Status = "error"
					result.Error = err.Error()
					result.FailedStep = subscriptionsSetupStepSetPrice
					result.Steps = append(result.Steps, subscriptionsSetupStepResult{
						Name:    subscriptionsSetupStepSetPrice,
						Status:  "failed",
						Message: err.Error(),
					})
					return result, fmt.Errorf("subscriptions setup: failed to find existing price: %w", err)
				}
			}
		}
		if hasExistingPrices && !found && !opts.Repair {
			err := mismatchedExistingSubscriptionSetupPriceError(result.SubscriptionID)
			result.Status = "error"
			result.Error = err.Error()
			result.FailedStep = subscriptionsSetupStepSetPrice
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepSetPrice,
				Status:  "failed",
				Message: err.Error(),
			})
			return result, err
		}
		matrixTerritories, mutated, err := ensureSubscriptionsSetupPriceMatrix(ctx, d, client, result.SubscriptionID, result.ResolvedPricePointID, opts.PriceTerritory, priceAttrs, opts.Repair)
		if err != nil {
			return failSubscriptionsSetupStep(result, subscriptionsSetupStepSetPrice, err, "failed to materialize complete price matrix")
		}
		message := fmt.Sprintf("verified complete price matrix across %d territories", len(matrixTerritories))
		if mutated {
			message = fmt.Sprintf("materialized complete price matrix across %d territories", len(matrixTerritories))
		}
		result.Steps = append(result.Steps, subscriptionsSetupStepResult{
			Name:    subscriptionsSetupStepSetPrice,
			Status:  "completed",
			ID:      result.SubscriptionID,
			Message: message,
		})
	}

	if len(availabilityTerritories) == 0 {
		result.Steps = append(result.Steps, subscriptionsSetupStepResult{
			Name:    subscriptionsSetupStepSetAvailability,
			Status:  "skipped",
			Message: "no availability flags provided",
		})
	} else {
		availabilityAttrs := asc.SubscriptionAvailabilityAttributes{
			AvailableInNewTerritories: opts.AvailableInNewTerritories,
		}
		existingAvailabilityID := ""
		found := false
		hasExistingAvailability := false
		if reusedSubscription {
			if availabilityPreflightDone {
				existingAvailabilityID = preflightAvailabilityID
				found = preflightFoundAvailability
				hasExistingAvailability = preflightHasAvailability
			} else {
				availabilityCtx, availabilityCancel := d.Timeout(ctx)
				existingAvailabilityID, found, hasExistingAvailability, err = findExistingSubscriptionSetupAvailability(availabilityCtx, client, result.SubscriptionID, availabilityTerritories, opts)
				availabilityCancel()
				if err != nil {
					result.Status = "error"
					result.Error = err.Error()
					result.FailedStep = subscriptionsSetupStepSetAvailability
					result.Steps = append(result.Steps, subscriptionsSetupStepResult{
						Name:    subscriptionsSetupStepSetAvailability,
						Status:  "failed",
						Message: err.Error(),
					})
					return result, fmt.Errorf("subscriptions setup: failed to find existing availability: %w", err)
				}
			}
		}
		if found {
			result.AvailabilityID = existingAvailabilityID
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepSetAvailability,
				Status:  "completed",
				ID:      result.AvailabilityID,
				Message: "used existing availability",
			})
		} else if hasExistingAvailability {
			err := mismatchedExistingSubscriptionSetupAvailabilityError(result.SubscriptionID, opts)
			result.Status = "error"
			result.Error = err.Error()
			result.FailedStep = subscriptionsSetupStepSetAvailability
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepSetAvailability,
				Status:  "failed",
				Message: err.Error(),
			})
			return result, err
		} else {
			availabilityCtx, availabilityCancel := d.Timeout(ctx)
			availabilityResp, err := client.CreateSubscriptionAvailability(availabilityCtx, result.SubscriptionID, availabilityTerritories, availabilityAttrs)
			availabilityCancel()
			if err != nil {
				result.Status = "error"
				result.Error = err.Error()
				result.FailedStep = subscriptionsSetupStepSetAvailability
				result.Steps = append(result.Steps, subscriptionsSetupStepResult{
					Name:    subscriptionsSetupStepSetAvailability,
					Status:  "failed",
					Message: err.Error(),
				})
				return result, fmt.Errorf("subscriptions setup: failed to set availability: %w", err)
			}
			result.AvailabilityID = strings.TrimSpace(availabilityResp.Data.ID)
			opts.AvailableInNewGiven = true // The create sent it, so the readback has to match.
			result.Steps = append(result.Steps, subscriptionsSetupStepResult{
				Name:    subscriptionsSetupStepSetAvailability,
				Status:  "completed",
				ID:      result.AvailabilityID,
				Message: subscriptionsSetupAvailabilityMessage(opts, availabilityTerritories),
			})
			if len(opts.Territories) == 0 {
				fmt.Fprintf(d.IO.ErrOut, "Note: the subscription is available only in %s, its price territory, because no --territories or --all-territories was given. To sell it everywhere: asc subscriptions pricing availability edit %s--subscription-id %s --all-territories\n", opts.PriceTerritory, subscriptionAppArg(opts.TypedApp), shared.SanitizeTerminal(result.SubscriptionID))
			}
		}
	}

	if opts.NoVerify {
		result.Verification = &subscriptionsSetupVerification{Status: "skipped"}
		result.Steps = append(result.Steps, subscriptionsSetupStepResult{
			Name:    subscriptionsSetupStepVerifyState,
			Status:  "skipped",
			Message: "--no-verify set",
		})
		return result, nil
	}

	verification, verifyStep, err := verifySubscriptionsSetupState(ctx, d, client, result, opts, availabilityTerritories, reusedSubscription)
	if err != nil {
		result.Status = "error"
		result.Error = err.Error()
		result.FailedStep = subscriptionsSetupStepVerifyState
		result.Verification = verification
		if verification != nil && strings.EqualFold(strings.TrimSpace(verification.SubscriptionState), "MISSING_METADATA") && opts.AppID != "" {
			diagnostics, diagnosticsErr := subscriptionsSetupDiagnostics(ctx, d, opts.AppID, result.SubscriptionID)
			if diagnosticsErr != nil {
				verifyStep.Message = fmt.Sprintf("%s; deep diagnostics unavailable: %v", verifyStep.Message, diagnosticsErr)
			} else {
				result.Diagnostics = diagnostics
			}
		}
		result.Steps = append(result.Steps, verifyStep)
		return result, fmt.Errorf("subscriptions setup: verify state: %w", err)
	}
	result.Verification = verification
	result.Steps = append(result.Steps, verifyStep)

	return result, nil
}

func verifySubscriptionsSetupState(ctx context.Context, d *shared.Deps, client *asc.Client, result subscriptionsSetupResult, opts subscriptionsSetupOptions, availabilityTerritories []string, reusedSubscription bool) (*subscriptionsSetupVerification, subscriptionsSetupStepResult, error) {
	verification := &subscriptionsSetupVerification{Status: "verified"}

	groupCtx, groupCancel := d.Timeout(ctx)
	groupResp, err := client.GetSubscriptionGroup(groupCtx, result.GroupID)
	groupCancel()
	if err != nil {
		verification.Status = "failed"
		return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, fmt.Errorf("fetch created group: %w", err)
	}
	groupExists := strings.TrimSpace(groupResp.Data.ID) != ""
	verification.GroupExists = &groupExists
	if opts.GroupReferenceName != "" && groupResp.Data.Attributes.ReferenceName != opts.GroupReferenceName {
		verification.Status = "failed"
		return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: fmt.Sprintf("group reference mismatch: got %q", groupResp.Data.Attributes.ReferenceName)}, fmt.Errorf("group reference mismatch: got %q want %q", groupResp.Data.Attributes.ReferenceName, opts.GroupReferenceName)
	}
	if opts.hasGroupLocalization() {
		groupLocCtx, groupLocCancel := d.Timeout(ctx)
		groupLocalization, found, err := findExistingSubscriptionSetupGroupLocalization(groupLocCtx, client, result.GroupID, opts.GroupLocale)
		groupLocCancel()
		if err != nil {
			verification.Status = "failed"
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, fmt.Errorf("fetch created group localization: %w", err)
		}
		if !found || strings.TrimSpace(groupLocalization.ID) != result.GroupLocalizationID {
			verification.Status = "failed"
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: "created group localization was not found"}, fmt.Errorf("created group localization was not found")
		}
		value := true
		verification.GroupLocalizationExists = &value
	}

	subCtx, subCancel := d.Timeout(ctx)
	subResp, err := client.GetSubscription(subCtx, result.SubscriptionID)
	subCancel()
	if err != nil {
		verification.Status = "failed"
		return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, fmt.Errorf("fetch created subscription: %w", err)
	}
	if strings.TrimSpace(subResp.Data.ID) == "" {
		verification.Status = "failed"
		return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: "created subscription readback returned empty id"}, fmt.Errorf("created subscription readback returned empty id")
	}
	verification.SubscriptionState = strings.TrimSpace(subResp.Data.Attributes.State)
	if subResp.Data.Attributes.Name != opts.ReferenceName {
		verification.Status = "failed"
		return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: fmt.Sprintf("reference name mismatch: got %q", subResp.Data.Attributes.Name)}, fmt.Errorf("reference name mismatch: got %q want %q", subResp.Data.Attributes.Name, opts.ReferenceName)
	}
	if subResp.Data.Attributes.ProductID != opts.ProductID {
		verification.Status = "failed"
		return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: fmt.Sprintf("product id mismatch: got %q", subResp.Data.Attributes.ProductID)}, fmt.Errorf("product id mismatch: got %q want %q", subResp.Data.Attributes.ProductID, opts.ProductID)
	}
	if opts.SubscriptionPeriod != "" && subResp.Data.Attributes.SubscriptionPeriod != string(opts.SubscriptionPeriod) {
		verification.Status = "failed"
		return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: fmt.Sprintf("subscription period mismatch: got %q", subResp.Data.Attributes.SubscriptionPeriod)}, fmt.Errorf("subscription period mismatch: got %q want %q", subResp.Data.Attributes.SubscriptionPeriod, opts.SubscriptionPeriod)
	}
	if opts.ReviewNote != "" && strings.TrimSpace(subResp.Data.Attributes.ReviewNote) != opts.ReviewNote {
		verification.Status = "failed"
		return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: fmt.Sprintf("review note mismatch: got %q", subResp.Data.Attributes.ReviewNote)}, fmt.Errorf("review note mismatch: got %q want %q", subResp.Data.Attributes.ReviewNote, opts.ReviewNote)
	}
	if opts.GroupLevel.IsSet() && subResp.Data.Attributes.GroupLevel != opts.GroupLevel.Value() {
		verification.Status = "failed"
		return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: fmt.Sprintf("group level mismatch: got %d", subResp.Data.Attributes.GroupLevel)}, fmt.Errorf("group level mismatch: got %d want %d", subResp.Data.Attributes.GroupLevel, opts.GroupLevel.Value())
	}
	if opts.FamilySharable && !subResp.Data.Attributes.FamilySharable {
		verification.Status = "failed"
		return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: "family-sharable mismatch: expected true"}, fmt.Errorf("family-sharable mismatch: expected true")
	}
	verification.SubscriptionExists = true

	if opts.hasLocalization() {
		locCtx, locCancel := d.Timeout(ctx)
		locResp, err := client.GetSubscriptionLocalizations(locCtx, result.SubscriptionID, asc.Limit[asc.SubscriptionLocalizationsOption](200)) //nolint:staticcheck // Compatibility path retained during the App Store Connect API 4.4.1 deprecation window.
		locCancel()
		if err != nil {
			verification.Status = "failed"
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, fmt.Errorf("fetch created localization: %w", err)
		}
		found := false
		for _, item := range locResp.Data {
			if strings.TrimSpace(item.ID) != result.LocalizationID {
				continue
			}
			if item.Attributes.Locale == opts.Locale && item.Attributes.Name == opts.DisplayName && (!opts.DescriptionGiven || item.Attributes.Description == opts.Description) {
				found = true
				break
			}
		}
		if !found {
			verification.Status = "failed"
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: "created localization did not match requested locale/name/description"}, fmt.Errorf("created localization did not match requested locale/name/description")
		}
		value := true
		verification.LocalizationExists = &value
	}

	if opts.ReviewScreenshot != "" {
		screenshotCtx, screenshotCancel := d.Timeout(ctx)
		screenshotResp, err := client.GetSubscriptionAppStoreReviewScreenshotForSubscription(
			screenshotCtx,
			result.SubscriptionID,
			asc.WithSubscriptionAppStoreReviewScreenshotFields(subscriptionReviewScreenshotFields),
		)
		screenshotCancel()
		if err != nil {
			verification.Status = "failed"
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, fmt.Errorf("fetch review screenshot: %w", err)
		}
		if strings.TrimSpace(screenshotResp.Data.ID) == "" || strings.TrimSpace(screenshotResp.Data.ID) != result.ReviewScreenshotID {
			verification.Status = "failed"
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: "review screenshot readback did not match uploaded screenshot"}, fmt.Errorf("review screenshot readback did not match uploaded screenshot")
		}
		verification.ReviewScreenshotState = subscriptionReviewScreenshotDeliveryState(screenshotResp)
		if verification.ReviewScreenshotState != "COMPLETE" {
			verification.Status = "failed"
			if verification.ReviewScreenshotState == "FAILED" {
				deliveryErr := remapSubscriptionSetupReviewScreenshotDiagnostic(subscriptionReviewScreenshotDeliveryError(screenshotResp))
				return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: deliveryErr.Error()}, deliveryErr
			}
			message := fmt.Sprintf("review screenshot delivery is %q, expected COMPLETE", verification.ReviewScreenshotState)
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: message}, shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("%s", message)), shared.DiagnosticStateNotReady, "")
		}
		value := true
		verification.ReviewScreenshotVerified = &value
	}

	if opts.hasPricing(opts.StartDate) {
		pricePointCtx, pricePointCancel := d.Timeout(ctx)
		expectedPrice, err := resolveExpectedSubscriptionSetupVerificationPrice(pricePointCtx, d, client, result.SubscriptionID, result.ResolvedPricePointID, opts)
		pricePointCancel()
		if err != nil {
			verification.Status = "failed"
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, err
		}
		priceDate, priceKind := "", "current"
		if start := parseSubscriptionPricingDate(opts.StartDate); start != nil && start.After(shared.PricingDate(d.Now())) {
			priceDate, priceKind = opts.StartDate, "scheduled"
		}
		summary, err := resolveSubscriptionPriceSummaryForStartDate(ctx, d, client, subWithGroup{Sub: subResp.Data}, opts.PriceTerritory, priceDate)
		if err != nil {
			verification.Status = "failed"
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, fmt.Errorf("resolve %s pricing: %w", priceKind, err)
		}
		verification.PriceTerritory = opts.PriceTerritory
		if priceDate == "" {
			verification.CurrentPrice = summary.CurrentPrice
		} else {
			verification.ScheduledPrice = summary.CurrentPrice
			verification.ScheduledStartDate = priceDate
		}
		if summary.priceErr != nil {
			verification.Status = "failed"
			err := fmt.Errorf("the %s price is saved, but it could not be confirmed: %w", priceKind, summary.priceErr)
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, err
		}
		if summary.CurrentPrice == nil {
			verification.Status = "failed"
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: priceKind + " price missing after setup"}, fmt.Errorf("%s price missing after setup", priceKind)
		}
		if expectedPrice != "" {
			priceFilter := shared.PriceFilter{Price: expectedPrice}
			if !priceFilter.MatchesPrice(summary.CurrentPrice.Amount) {
				verification.Status = "failed"
				return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: fmt.Sprintf("%s price mismatch: got %q", priceKind, summary.CurrentPrice.Amount)}, fmt.Errorf("%s price mismatch: got %q want %q", priceKind, summary.CurrentPrice.Amount, expectedPrice)
			}
		}
		value := true
		verification.PriceVerified = &value
	}

	if len(availabilityTerritories) > 0 || reusedSubscription {
		availabilityCtx, availabilityCancel := d.Timeout(ctx)
		availabilityResp, err := client.GetSubscriptionAvailabilityForSubscription(availabilityCtx, result.SubscriptionID)
		availabilityCancel()
		if err != nil {
			if asc.IsNotFound(err) && len(availabilityTerritories) == 0 {
				availabilityResp = nil
			} else {
				verification.Status = "failed"
				return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, fmt.Errorf("fetch created availability: %w", err)
			}
		}
		if availabilityResp != nil {
			resultID := strings.TrimSpace(availabilityResp.Data.ID)
			if resultID == "" {
				verification.Status = "failed"
				return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: "created availability readback returned empty id"}, fmt.Errorf("created availability readback returned empty id")
			}
			if opts.AvailableInNewGiven && len(availabilityTerritories) > 0 && availabilityResp.Data.Attributes.AvailableInNewTerritories != opts.AvailableInNewTerritories {
				verification.Status = "failed"
				return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: "available-in-new-territories mismatch"}, fmt.Errorf("available-in-new-territories mismatch")
			}
			territoriesCtx, territoriesCancel := d.Timeout(ctx)
			actualSet, actualTerritories, err := fetchSubscriptionSetupAvailabilityTerritories(territoriesCtx, client, resultID)
			territoriesCancel()
			if err != nil {
				verification.Status = "failed"
				return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, fmt.Errorf("fetch availability territories: %w", err)
			}
			for _, expected := range availabilityTerritories {
				if _, ok := actualSet[expected]; !ok {
					verification.Status = "failed"
					return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: fmt.Sprintf("missing availability territory %q", expected)}, fmt.Errorf("missing availability territory %q", expected)
				}
			}
			if found := shared.StillAvailableExcluded(opts.ExcludedTerritories, actualSet); len(found) > 0 {
				message := "still available in excluded territories: " + strings.Join(found, ", ")
				verification.Status = "failed"
				return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: message}, errors.New(message)
			}
			value := true
			verification.AvailabilityVerified = &value
			sort.Strings(actualTerritories)
			verification.Territories = actualTerritories
		}
	}

	if opts.hasPricing(opts.StartDate) {
		equalizationsCtx, equalizationsCancel := d.Timeout(ctx)
		equalizations, err := fetchEqualizations(equalizationsCtx, d, client, result.ResolvedPricePointID, opts.PriceTerritory)
		equalizationsCancel()
		if err != nil {
			verification.Status = "failed"
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, fmt.Errorf("fetch expected price matrix: %w", err)
		}
		priceAttrs := asc.SubscriptionPriceCreateAttributes{StartDate: opts.StartDate, PlanType: asc.SubscriptionPlanTypeUpfront}
		expectedMatrix, err := buildSubscriptionSetupPriceMatrix(result.ResolvedPricePointID, opts.PriceTerritory, priceAttrs, equalizations)
		if err != nil {
			verification.Status = "failed"
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, err
		}
		expectedTerritories := make([]string, 0, len(expectedMatrix))
		for _, target := range expectedMatrix {
			expectedTerritories = append(expectedTerritories, target.TerritoryID)
		}
		priceCtx, priceCancel := d.Timeout(ctx)
		priceState, err := fetchSubscriptionPriceImportStateForPlans(priceCtx, d, client, result.SubscriptionID, asc.SubscriptionPlanTypeUpfront)
		priceCancel()
		if err != nil {
			verification.Status = "failed"
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, fmt.Errorf("fetch subscription price coverage: %w", err)
		}
		verification.PricedTerritories, verification.MissingPriceTerritories = subscriptionSetupPriceCoverage(priceState.states, expectedTerritories)
		covered := len(verification.MissingPriceTerritories) == 0
		if covered {
			for _, target := range expectedMatrix {
				if !subscriptionSetupPriceStateMatches(priceState, subscriptionPriceImportResolvedRow{
					territoryID:  target.TerritoryID,
					pricePointID: target.PricePointID,
					startDate:    strings.TrimSpace(target.Attributes.StartDate),
					planType:     target.Attributes.PlanType,
				}) {
					covered = false
					verification.MissingPriceTerritories = append(verification.MissingPriceTerritories, target.TerritoryID)
				}
			}
		}
		verification.PriceCoverageVerified = &covered
		if !covered {
			verification.Status = "failed"
			sort.Strings(verification.MissingPriceTerritories)
			message := fmt.Sprintf("incomplete or mismatched App Store price matrix for territories: %s", strings.Join(verification.MissingPriceTerritories, ","))
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: message}, fmt.Errorf("%s", message)
		}
	} else if len(verification.Territories) > 0 {
		priceCtx, priceCancel := d.Timeout(ctx)
		priceState, err := fetchSubscriptionPriceImportStateForPlans(priceCtx, d, client, result.SubscriptionID, asc.SubscriptionPlanTypeUpfront)
		priceCancel()
		if err != nil {
			verification.Status = "failed"
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: err.Error()}, fmt.Errorf("fetch subscription price coverage: %w", err)
		}
		verification.PricedTerritories, verification.MissingPriceTerritories = subscriptionSetupPriceCoverage(priceState.states, verification.Territories)
		covered := len(verification.MissingPriceTerritories) == 0
		verification.PriceCoverageVerified = &covered
		if !covered {
			verification.Status = "failed"
			message := fmt.Sprintf("missing price coverage for enabled availability territories: %s", strings.Join(verification.MissingPriceTerritories, ","))
			return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: message}, fmt.Errorf("%s", message)
		}
	}

	if !subscriptionSetupStateIsComplete(verification.SubscriptionState) {
		verification.Status = "failed"
		state := strings.ToUpper(strings.TrimSpace(verification.SubscriptionState))
		if state == "" {
			state = "UNKNOWN"
		}
		message := fmt.Sprintf("Apple reports subscription state %s after setup", state)
		err := shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("apple reports subscription state %s after setup", state)), shared.DiagnosticStateNotReady, "")
		if state == "MISSING_METADATA" {
			const hint = "Run asc validate subscriptions --app APP_ID to list the metadata Apple still needs, add it, and run the validation again."
			err = shared.WithRecoveryHints(err, hint, hint)
		}
		return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "failed", Message: message}, err
	}

	return verification, subscriptionsSetupStepResult{Name: subscriptionsSetupStepVerifyState, Status: "completed"}, nil
}

func subscriptionSetupStateIsComplete(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "READY_TO_SUBMIT", "WAITING_FOR_REVIEW", "IN_REVIEW", "PENDING_BINARY_APPROVAL", "APPROVED":
		return true
	default:
		return false
	}
}

func subscriptionSetupPriceCoverage(states []subscriptionPriceImportState, availabilityTerritories []string) ([]string, []string) {
	pricedSet := make(map[string]struct{})
	for _, state := range states {
		territory := strings.ToUpper(strings.TrimSpace(state.territoryID))
		if territory != "" {
			pricedSet[territory] = struct{}{}
		}
	}
	priced := make([]string, 0, len(pricedSet))
	for territory := range pricedSet {
		priced = append(priced, territory)
	}
	sort.Strings(priced)
	missing := make([]string, 0)
	for _, rawTerritory := range availabilityTerritories {
		territory := strings.ToUpper(strings.TrimSpace(rawTerritory))
		if _, ok := pricedSet[territory]; !ok {
			missing = append(missing, territory)
		}
	}
	sort.Strings(missing)
	return priced, missing
}

func subscriptionsSetupDiagnostics(ctx context.Context, d *shared.Deps, appID, subscriptionID string) ([]validation.SubscriptionDiagnostics, error) {
	report, err := validatecmd.BuildSubscriptionsReportWith(ctx, d, validatecmd.SubscriptionsOptions{AppID: appID})
	if err != nil {
		return nil, err
	}
	for _, diagnostic := range report.Diagnostics {
		if strings.TrimSpace(diagnostic.SubscriptionID) == strings.TrimSpace(subscriptionID) {
			return []validation.SubscriptionDiagnostics{diagnostic}, nil
		}
	}
	return nil, fmt.Errorf("deep diagnostics did not include subscription %q; App Store Connect may still be propagating the new resource", subscriptionID)
}

func failSubscriptionsSetupStep(result subscriptionsSetupResult, step string, err error, message string) (subscriptionsSetupResult, error) {
	result.Status = "error"
	result.Error = err.Error()
	result.FailedStep = step
	result.Steps = append(result.Steps, subscriptionsSetupStepResult{
		Name:    step,
		Status:  "failed",
		Message: err.Error(),
	})
	return result, fmt.Errorf("subscriptions setup: %s: %w", message, err)
}

func findExistingSubscriptionSetupGroupLocalization(ctx context.Context, client *asc.Client, groupID, locale string) (asc.Resource[asc.SubscriptionGroupLocalizationAttributes], bool, error) {
	locale = strings.TrimSpace(locale)
	if locale == "" {
		return asc.Resource[asc.SubscriptionGroupLocalizationAttributes]{}, false, nil
	}
	firstPage, err := client.GetSubscriptionGroupLocalizations(ctx, groupID, asc.Limit[asc.SubscriptionGroupLocalizationsOption](200)) //nolint:staticcheck // Compatibility path retained during the App Store Connect API 4.4.1 deprecation window.
	if err != nil {
		return asc.Resource[asc.SubscriptionGroupLocalizationAttributes]{}, false, err
	}
	var found asc.Resource[asc.SubscriptionGroupLocalizationAttributes]
	if err := asc.PaginateEach(
		ctx,
		firstPage,
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return client.GetSubscriptionGroupLocalizations(ctx, groupID, asc.NextURL[asc.SubscriptionGroupLocalizationsOption](nextURL)) //nolint:staticcheck // Compatibility path retained during the App Store Connect API 4.4.1 deprecation window.
		},
		func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.SubscriptionGroupLocalizationsResponse)
			if !ok {
				return fmt.Errorf("unexpected subscription group localizations pagination type %T", page)
			}
			for _, localization := range resp.Data {
				if strings.TrimSpace(localization.Attributes.Locale) == locale {
					found = localization
					return errSubscriptionsSetupExistingResourceFound
				}
			}
			return nil
		},
	); err != nil && !errors.Is(err, errSubscriptionsSetupExistingResourceFound) {
		return asc.Resource[asc.SubscriptionGroupLocalizationAttributes]{}, false, err
	}
	return found, strings.TrimSpace(found.ID) != "", nil
}

func validateExistingSubscriptionSetupGroupLocalization(localization asc.Resource[asc.SubscriptionGroupLocalizationAttributes], opts subscriptionsSetupOptions) error {
	if strings.TrimSpace(localization.Attributes.Name) != opts.GroupDisplayName {
		return newSubscriptionsSetupConflictError("existing group localization %q has a different name", localization.ID)
	}
	if opts.GroupCustomAppName != "" && strings.TrimSpace(localization.Attributes.CustomAppName) != opts.GroupCustomAppName {
		return newSubscriptionsSetupConflictError("existing group localization %q has a different custom app name", localization.ID)
	}
	return nil
}

func ensureSubscriptionsSetupPriceMatrix(ctx context.Context, d *shared.Deps, client *asc.Client, subscriptionID, basePricePointID, baseTerritory string, attrs asc.SubscriptionPriceCreateAttributes, repair bool) ([]string, bool, error) {
	baseTerritory = strings.ToUpper(strings.TrimSpace(baseTerritory))
	equalizationsCtx, equalizationsCancel := d.Timeout(ctx)
	equalizations, err := fetchEqualizations(equalizationsCtx, d, client, basePricePointID, baseTerritory)
	equalizationsCancel()
	if err != nil {
		return nil, false, err
	}
	matrix, err := buildSubscriptionSetupPriceMatrix(basePricePointID, baseTerritory, attrs, equalizations)
	if err != nil {
		return nil, false, err
	}
	territories := make([]string, 0, len(matrix))
	for _, target := range matrix {
		territories = append(territories, target.TerritoryID)
	}

	stateCtx, stateCancel := d.Timeout(ctx)
	state, err := fetchSubscriptionPriceImportStateForPlans(stateCtx, d, client, subscriptionID, asc.SubscriptionPlanTypeUpfront)
	stateCancel()
	if err != nil {
		return nil, false, err
	}
	preMutationMatched := subscriptionSetupPriceMatrixMatches(state, matrix)
	if preMutationMatched && !repair {
		return territories, false, nil
	}
	if len(state.states) > 0 {
		if err := requireSingleTierBulkPriceWrite(ctx, d, client, subscriptionID, nil); err != nil {
			return nil, false, err
		}
	}

	matches := func(readCtx context.Context) (bool, error) {
		readbackState, err := fetchSubscriptionPriceImportStateForPlans(readCtx, d, client, subscriptionID, asc.SubscriptionPlanTypeUpfront)
		if err != nil {
			return false, err
		}
		return subscriptionSetupPriceMatrixMatches(readbackState, matrix) && (!repair || !preMutationMatched), nil
	}
	// The complete matrix PATCH may apply before a transport/5xx response is
	// observed, so reconcile its exact state without replaying the write.
	_, _, err = shared.RunReconciledMultiRequestMutationWith(
		ctx, d,
		func(requestCtx context.Context) (struct{}, error) {
			_, err := writeSubscriptionPrice(requestCtx, d, false, matches,
				func(checkCtx context.Context) error {
					if len(state.states) == 0 {
						return requireUnpricedSubscription(checkCtx, d, client, subscriptionID)
					}
					return requireSingleTierBulkPriceWrite(checkCtx, d, client, subscriptionID, nil)
				},
				func(writeCtx context.Context) error {
					_, err := client.SetSubscriptionPriceMatrix(writeCtx, subscriptionID, matrix)
					return err
				})
			return struct{}{}, err
		},
		func(readCtx context.Context) (struct{}, bool, error) {
			matched, err := matches(readCtx)
			return struct{}{}, matched, err
		}, false,
	)
	if err != nil {
		return nil, false, err
	}
	return territories, true, nil
}

func subscriptionSetupPriceMatrixMatches(index *subscriptionPriceImportStateIndex, matrix []asc.SubscriptionInlinePrice) bool {
	if index == nil {
		return false
	}
	for _, target := range matrix {
		if !subscriptionSetupPriceStateMatches(index, subscriptionPriceImportResolvedRow{
			territoryID:  target.TerritoryID,
			pricePointID: target.PricePointID,
			startDate:    strings.TrimSpace(target.Attributes.StartDate),
			planType:     target.Attributes.PlanType,
		}) {
			return false
		}
	}
	return true
}

// subscriptionSetupPriceStateMatches accepts an omitted start date only when
// Apple otherwise echoes the exact setup matrix row. App Store Connect can omit
// startDate on equalized UPFRONT rows even when the compound PATCH included it;
// a different explicit date remains a mismatch.
func subscriptionSetupPriceStateMatches(index *subscriptionPriceImportStateIndex, target subscriptionPriceImportResolvedRow) bool {
	if index == nil {
		return false
	}
	if index.matches(target) {
		return true
	}
	if strings.TrimSpace(target.startDate) == "" {
		return false
	}
	targetTerritory := strings.ToUpper(strings.TrimSpace(target.territoryID))
	targetPricePoint := strings.TrimSpace(target.pricePointID)
	for _, state := range index.states {
		if state.territoryID == targetTerritory &&
			state.planType == target.planType &&
			state.pricePointID == targetPricePoint &&
			strings.TrimSpace(state.startDate) == "" {
			return true
		}
	}
	return false
}

func buildSubscriptionSetupPriceMatrix(basePricePointID, baseTerritory string, attrs asc.SubscriptionPriceCreateAttributes, equalizations []equalization) ([]asc.SubscriptionInlinePrice, error) {
	basePricePointID = strings.TrimSpace(basePricePointID)
	baseTerritory = strings.ToUpper(strings.TrimSpace(baseTerritory))
	if basePricePointID == "" || baseTerritory == "" {
		return nil, fmt.Errorf("base price point and territory are %w", inputerror.ErrRequired)
	}
	byTerritory := map[string]string{baseTerritory: basePricePointID}
	for _, target := range equalizations {
		territory := strings.ToUpper(strings.TrimSpace(target.Territory))
		pricePointID := strings.TrimSpace(target.PricePointID)
		if territory == "" || pricePointID == "" {
			return nil, fmt.Errorf("equalized territory and price point are %w", inputerror.ErrRequired)
		}
		if existing, ok := byTerritory[territory]; ok && existing != pricePointID {
			return nil, fmt.Errorf("conflicting equalized price points for territory %s", territory)
		}
		byTerritory[territory] = pricePointID
	}
	territories := make([]string, 0, len(byTerritory))
	for territory := range byTerritory {
		territories = append(territories, territory)
	}
	sort.Strings(territories)
	matrix := make([]asc.SubscriptionInlinePrice, 0, len(territories))
	for _, territory := range territories {
		matrix = append(matrix, asc.SubscriptionInlinePrice{
			TerritoryID:  territory,
			PricePointID: byTerritory[territory],
			Attributes:   attrs,
		})
	}
	return matrix, nil
}

func remapSubscriptionSetupReviewScreenshotDiagnostic(err error) error {
	if diag, ok := shared.DiagnosticFromError(err); ok && diag.Parameter == "--file" {
		return shared.WithDiagnostic(err, diag.Code, "--review-screenshot")
	}
	return err
}

// requireSubscriptionSetupGroupInApp refuses a group outside the typed app and
// returns that app's ID. App Store Connect reports no app on a group, so it
// reads the app's groups.
func requireSubscriptionSetupGroupInApp(ctx context.Context, d *shared.Deps, client *asc.Client, app, groupID string) (string, error) {
	readCtx, cancel := d.Timeout(ctx)
	defer cancel()
	appID, err := shared.ResolveAppIDWithLookup(readCtx, client, app)
	if err != nil {
		return "", err
	}
	groupIDs, err := shared.ListSubscriptionGroupIDs(readCtx, client, appID)
	if err != nil {
		return "", err
	}
	if slices.Contains(groupIDs, groupID) {
		return appID, nil
	}
	const hint = "List the app's groups with asc subscriptions groups list --app APP_ID --paginate and pass one of those IDs, or pass the app that owns the group."
	return "", shared.WithRecoveryHints(shared.WithDiagnostic(
		shared.NewValidationError(fmt.Errorf("subscription group %q does not belong to app %q", groupID, appID)),
		shared.DiagnosticInvalidInput, "--group-id",
	), hint, hint)
}

func findExistingSubscriptionSetupGroup(ctx context.Context, client *asc.Client, appID, referenceName string) (string, bool, error) {
	referenceName = strings.TrimSpace(referenceName)
	if referenceName == "" {
		return "", false, nil
	}
	firstPage, err := client.GetSubscriptionGroups(ctx, appID, asc.Limit[asc.SubscriptionGroupsOption](200))
	if err != nil {
		return "", false, err
	}
	if firstPage == nil {
		return "", false, nil
	}

	var foundIDs []string
	if err := asc.PaginateEach(
		ctx,
		firstPage,
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return client.GetSubscriptionGroups(ctx, appID, asc.NextURL[asc.SubscriptionGroupsOption](nextURL))
		},
		func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.SubscriptionGroupsResponse)
			if !ok {
				return fmt.Errorf("unexpected subscription groups pagination type %T", page)
			}
			for _, group := range resp.Data {
				if strings.TrimSpace(group.Attributes.ReferenceName) != referenceName {
					continue
				}
				foundID := strings.TrimSpace(group.ID)
				if foundID != "" {
					foundIDs = append(foundIDs, foundID)
				}
			}
			return nil
		},
	); err != nil {
		return "", false, err
	}
	if len(foundIDs) > 1 {
		return "", false, shared.WithDiagnostic(
			shared.NewValidationError(fmt.Errorf("multiple subscription groups match reference name %q; pass --group-id to choose one", referenceName)),
			shared.DiagnosticResourceConflict,
			"--group-reference-name",
		)
	}
	var foundID string
	if len(foundIDs) == 1 {
		foundID = foundIDs[0]
	}
	return foundID, foundID != "", nil
}

func findExistingSubscriptionSetupSubscription(ctx context.Context, client *asc.Client, groupID, productID string) (asc.Resource[asc.SubscriptionAttributes], bool, error) {
	productID = strings.TrimSpace(productID)
	if productID == "" {
		return asc.Resource[asc.SubscriptionAttributes]{}, false, nil
	}
	firstPage, err := client.GetSubscriptions(ctx, groupID, asc.Limit[asc.SubscriptionsOption](200), asc.WithSubscriptionsProductIDs([]string{productID}))
	if err != nil {
		return asc.Resource[asc.SubscriptionAttributes]{}, false, err
	}
	if firstPage == nil {
		return asc.Resource[asc.SubscriptionAttributes]{}, false, nil
	}

	var foundSubscription asc.Resource[asc.SubscriptionAttributes]
	if err := asc.PaginateEach(
		ctx,
		firstPage,
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return client.GetSubscriptions(ctx, groupID, asc.NextURL[asc.SubscriptionsOption](nextURL))
		},
		func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.SubscriptionsResponse)
			if !ok {
				return fmt.Errorf("unexpected subscriptions pagination type %T", page)
			}
			for _, subscription := range resp.Data {
				if strings.TrimSpace(subscription.Attributes.ProductID) != productID {
					continue
				}
				foundSubscription = subscription
				return errSubscriptionsSetupExistingResourceFound
			}
			return nil
		},
	); err != nil && !errors.Is(err, errSubscriptionsSetupExistingResourceFound) {
		return asc.Resource[asc.SubscriptionAttributes]{}, false, err
	}
	return foundSubscription, strings.TrimSpace(foundSubscription.ID) != "", nil
}

func findExistingSubscriptionSetupLocalization(ctx context.Context, client *asc.Client, subscriptionID, locale string) (asc.Resource[asc.SubscriptionLocalizationAttributes], bool, error) {
	locale = strings.TrimSpace(locale)
	if locale == "" {
		return asc.Resource[asc.SubscriptionLocalizationAttributes]{}, false, nil
	}
	firstPage, err := client.GetSubscriptionLocalizations(ctx, subscriptionID, asc.Limit[asc.SubscriptionLocalizationsOption](200)) //nolint:staticcheck // Compatibility path retained during the App Store Connect API 4.4.1 deprecation window.
	if err != nil {
		return asc.Resource[asc.SubscriptionLocalizationAttributes]{}, false, err
	}
	if firstPage == nil {
		return asc.Resource[asc.SubscriptionLocalizationAttributes]{}, false, nil
	}

	var foundLocalization asc.Resource[asc.SubscriptionLocalizationAttributes]
	if err := asc.PaginateEach(
		ctx,
		firstPage,
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return client.GetSubscriptionLocalizations(ctx, subscriptionID, asc.NextURL[asc.SubscriptionLocalizationsOption](nextURL)) //nolint:staticcheck // Compatibility path retained during the App Store Connect API 4.4.1 deprecation window.
		},
		func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.SubscriptionLocalizationsResponse)
			if !ok {
				return fmt.Errorf("unexpected subscription localizations pagination type %T", page)
			}
			for _, localization := range resp.Data {
				if strings.TrimSpace(localization.Attributes.Locale) != locale {
					continue
				}
				foundLocalization = localization
				return errSubscriptionsSetupExistingResourceFound
			}
			return nil
		},
	); err != nil && !errors.Is(err, errSubscriptionsSetupExistingResourceFound) {
		return asc.Resource[asc.SubscriptionLocalizationAttributes]{}, false, err
	}
	return foundLocalization, strings.TrimSpace(foundLocalization.ID) != "", nil
}

// findExistingSubscriptionSetupPrice reports whether the requested price exists
// and is the only one in effect for new subscribers, and whether the
// subscription has any price.
func findExistingSubscriptionSetupPrice(ctx context.Context, d *shared.Deps, client *asc.Client, subID, pricePointID, territoryID string, attrs asc.SubscriptionPriceCreateAttributes) (bool, bool, error) {
	pricePointID = strings.TrimSpace(pricePointID)
	territoryID = strings.ToUpper(strings.TrimSpace(territoryID))
	if pricePointID == "" {
		return false, false, nil
	}
	// A MONTHLY price also means that the subscription is not unpriced.
	index, err := fetchSubscriptionPriceImportStateForPlans(ctx, d, client, subID, asc.SubscriptionPlanTypeMonthly+","+asc.SubscriptionPlanTypeUpfront)
	if err != nil {
		return false, false, err
	}
	target := subscriptionPriceImportResolvedRow{
		territoryID:  territoryID,
		pricePointID: pricePointID,
		startDate:    attrs.StartDate,
		planType:     attrs.PlanType,
	}
	if attrs.StartDate != "" {
		return index.matches(target), index.hasStates(), nil
	}
	today := shared.PricingDate(index.now)
	var evidence subscriptionPriceCurrentEvidence
	for _, state := range index.states {
		start, _ := time.Parse(equalizeDateLayout, state.startDate)
		if state.territoryID == territoryID && state.planType == attrs.PlanType && !start.After(today) {
			evidence.observe(state.startDate, state.preserveCurrentPrice, state.pricePointID)
		}
	}
	return !evidence.ambiguous && evidence.undatedUnpreservedPricePointID == pricePointID, index.hasStates(), nil
}

func mismatchedExistingSubscriptionSetupPriceError(subscriptionID string) error {
	return newSubscriptionsSetupConflictError("existing subscription %q already has prices but none match the requested price point, territory, start date, and upfront plan type, or the matching price is no longer in effect or competes with another current price; use asc subscriptions pricing prices set to add the requested price", subscriptionID)
}

func findExistingSubscriptionSetupAvailability(ctx context.Context, client *asc.Client, subID string, territories []string, opts subscriptionsSetupOptions) (string, bool, bool, error) {
	resp, err := client.GetSubscriptionAvailabilityForSubscription(ctx, subID)
	if err != nil {
		if errors.Is(err, asc.ErrNotFound) {
			return "", false, false, nil
		}
		return "", false, false, err
	}
	if resp == nil || strings.TrimSpace(resp.Data.ID) == "" {
		return "", false, false, nil
	}
	availabilityID := strings.TrimSpace(resp.Data.ID)
	if opts.AvailableInNewGiven && resp.Data.Attributes.AvailableInNewTerritories != opts.AvailableInNewTerritories {
		return availabilityID, false, true, nil
	}

	actual, _, err := fetchSubscriptionSetupAvailabilityTerritories(ctx, client, availabilityID)
	if err != nil {
		return "", false, true, err
	}
	for _, territory := range territories {
		if _, ok := actual[strings.ToUpper(strings.TrimSpace(territory))]; !ok {
			return availabilityID, false, true, nil
		}
	}
	return availabilityID, len(shared.StillAvailableExcluded(opts.ExcludedTerritories, actual)) == 0, true, nil
}

func mismatchedExistingSubscriptionSetupAvailabilityError(subscriptionID string, opts subscriptionsSetupOptions) error {
	selection := "--territories TERRITORIES"
	if opts.AllTerritories {
		selection = "--all-territories"
		if len(opts.ExcludedTerritories) > 0 {
			selection += " --exclude-territories " + strings.Join(opts.ExcludedTerritories, ",")
		}
	}
	if opts.AvailableInNewGiven {
		selection += fmt.Sprintf(" --available-in-new-territories=%t", opts.AvailableInNewTerritories)
	}
	return newSubscriptionsSetupConflictError("existing subscription %q already has availability but it does not match the requested territories and available-in-new-territories setting; update it with `asc subscriptions pricing availability edit %s--subscription-id %s %s` or choose a different product ID", subscriptionID, subscriptionAppArg(opts.TypedApp), subscriptionID, selection)
}

func fetchSubscriptionSetupAvailabilityTerritories(ctx context.Context, client *asc.Client, availabilityID string) (map[string]struct{}, []string, error) {
	firstPage, err := client.GetSubscriptionAvailabilityAvailableTerritories(ctx, availabilityID, asc.Limit[asc.SubscriptionAvailabilityTerritoriesOption](200))
	if err != nil {
		return nil, nil, err
	}
	actualSet := map[string]struct{}{}
	actualTerritories := []string{}
	if firstPage == nil {
		return actualSet, actualTerritories, nil
	}

	err = asc.PaginateEach(
		ctx,
		firstPage,
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return client.GetSubscriptionAvailabilityAvailableTerritories(ctx, availabilityID, asc.NextURL[asc.SubscriptionAvailabilityTerritoriesOption](nextURL))
		},
		func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.TerritoriesResponse)
			if !ok {
				return fmt.Errorf("unexpected subscription availability territories pagination type %T", page)
			}
			for _, item := range resp.Data {
				id := strings.ToUpper(strings.TrimSpace(item.ID))
				if id == "" {
					continue
				}
				if _, seen := actualSet[id]; !seen {
					actualTerritories = append(actualTerritories, id)
				}
				actualSet[id] = struct{}{}
			}
			return nil
		},
	)
	if err != nil {
		return nil, nil, err
	}
	return actualSet, actualTerritories, nil
}

func validateExistingSubscriptionSetupSubscription(subscription asc.Resource[asc.SubscriptionAttributes], target asc.SubscriptionCreateAttributes, opts subscriptionsSetupOptions) error {
	if strings.TrimSpace(subscription.Attributes.Name) != strings.TrimSpace(target.Name) {
		return newSubscriptionsSetupConflictError("existing subscription %q has a different reference name; update it or choose a different product ID", strings.TrimSpace(subscription.ID))
	}
	if target.SubscriptionPeriod != "" && strings.TrimSpace(subscription.Attributes.SubscriptionPeriod) != strings.TrimSpace(target.SubscriptionPeriod) {
		return newSubscriptionsSetupConflictError("existing subscription %q has a different subscription period; update it or choose a different product ID", strings.TrimSpace(subscription.ID))
	}
	if target.ReviewNote != "" && strings.TrimSpace(subscription.Attributes.ReviewNote) != target.ReviewNote {
		return newSubscriptionsSetupConflictError("existing subscription %q has a different review note; update it or choose a different product ID", strings.TrimSpace(subscription.ID))
	}
	if target.GroupLevel != nil && subscription.Attributes.GroupLevel != *target.GroupLevel {
		return newSubscriptionsSetupConflictError("existing subscription %q has a different group level (%d, not %d); change it with `asc subscriptions update --id %s --group-level %d`, then run the same setup again", strings.TrimSpace(subscription.ID), subscription.Attributes.GroupLevel, *target.GroupLevel, strings.TrimSpace(subscription.ID), *target.GroupLevel)
	}
	if opts.FamilySharableGiven && subscription.Attributes.FamilySharable != opts.FamilySharable {
		id := strings.TrimSpace(subscription.ID)
		if !opts.FamilySharable {
			return newSubscriptionsSetupConflictError("existing subscription %q has a different family sharing setting: it is on, which cannot be undone; leave out --family-sharable=false or choose a different product ID", id)
		}
		return newSubscriptionsSetupConflictError("existing subscription %q has a different family sharing setting: it is off; turn it on with `asc subscriptions update --id %s --family-sharable` (cannot be undone) or leave out --family-sharable", id, id)
	}
	return nil
}

func validateExistingSubscriptionSetupLocalization(localization asc.Resource[asc.SubscriptionLocalizationAttributes], opts subscriptionsSetupOptions) error {
	if strings.TrimSpace(localization.Attributes.Locale) != strings.TrimSpace(opts.Locale) {
		return newSubscriptionsSetupConflictError("existing subscription localization %q has a different locale; update it or choose a different locale", strings.TrimSpace(localization.ID))
	}
	if strings.TrimSpace(opts.DisplayName) != "" && strings.TrimSpace(localization.Attributes.Name) != strings.TrimSpace(opts.DisplayName) {
		return newSubscriptionsSetupConflictError("existing subscription localization %q has a different display name; update it or choose a different locale", strings.TrimSpace(localization.ID))
	}
	if opts.DescriptionGiven && strings.TrimSpace(localization.Attributes.Description) != strings.TrimSpace(opts.Description) {
		return newSubscriptionsSetupConflictError("existing subscription localization %q has a different description; update it or choose a different locale", strings.TrimSpace(localization.ID))
	}
	return nil
}

func subscriptionsSetupAvailabilityTerritories(opts subscriptionsSetupOptions) []string {
	if len(opts.Territories) > 0 {
		return opts.Territories
	}
	if opts.hasPricing(opts.StartDate) && opts.PriceTerritory != "" {
		return []string{opts.PriceTerritory}
	}
	return nil
}

func subscriptionsSetupAvailabilityMessage(opts subscriptionsSetupOptions, territories []string) string {
	if len(opts.Territories) > 0 {
		return ""
	}
	if len(territories) == 1 && opts.PriceTerritory != "" {
		return fmt.Sprintf("auto-enabled pricing territory %q", territories[0])
	}
	return ""
}

func resolveExpectedSubscriptionSetupPricePoint(ctx context.Context, d *shared.Deps, client *asc.Client, subID string, opts subscriptionsSetupOptions) (string, error) {
	foreign, isForeign := shared.ForeignProductPricePoint(opts.PricePointID, subID)
	if opts.PricePointID != "" && !isForeign {
		return opts.PricePointID, nil
	}

	tiers, err := d.ResolveSubscriptionTiers(ctx, client, subID, opts.PriceTerritory, opts.RefreshTierCache)
	if err != nil {
		return "", fmt.Errorf("subscriptions setup: resolve price point: %w", err)
	}
	if isForeign {
		return shared.MatchForeignProductPricePoint(tiers, foreign, "subscription", subID, opts.PriceTerritory,
			fmt.Sprintf("List this subscription's price points with asc subscriptions pricing price-points list --subscription-id %s --territory %s.", shared.SanitizeTerminal(subID), opts.PriceTerritory),
			"List this subscription's price points with asc subscriptions pricing price-points list --subscription-id SUBSCRIPTION_ID --territory TERRITORY.",
		)
	}
	if opts.Tier > 0 {
		id, err := shared.ResolvePricePointByTier(tiers, opts.Tier)
		if err != nil {
			return "", fmt.Errorf("subscriptions setup: %w", err)
		}
		return id, nil
	}
	id, err := shared.ResolvePricePointByPrice(tiers, opts.Price)
	if err != nil {
		err = fmt.Errorf("subscriptions setup: %w", err)
		// Apple lists prices per subscription, so an unknown price shows only
		// now that the subscription exists.
		err = &shared.HintedError{Err: err, Hint: subscriptionPriceListHint(subscriptionAppArg(opts.TypedApp), subID, opts.PriceTerritory) + " The subscription exists already; run the same setup again with an available price to continue."}
		return "", err
	}
	return id, nil
}

func resolveExpectedSubscriptionSetupVerificationPrice(ctx context.Context, d *shared.Deps, client *asc.Client, subID, resolvedPricePointID string, opts subscriptionsSetupOptions) (string, error) {
	if opts.Price != "" {
		return opts.Price, nil
	}
	if opts.Tier == 0 && opts.PricePointID == "" {
		return "", nil
	}
	tiers, err := d.ResolveSubscriptionTiers(ctx, client, subID, opts.PriceTerritory, true)
	if err != nil {
		return "", fmt.Errorf("resolve live tiers for verification: %w", err)
	}
	if opts.Tier > 0 {
		for _, tier := range tiers {
			if tier.Tier == opts.Tier {
				return strings.TrimSpace(tier.CustomerPrice), nil
			}
		}
		return "", fmt.Errorf("tier %d not found during verification", opts.Tier)
	}
	for _, tier := range tiers {
		if strings.TrimSpace(tier.PricePointID) == strings.TrimSpace(resolvedPricePointID) {
			return strings.TrimSpace(tier.CustomerPrice), nil
		}
	}
	return "", fmt.Errorf("price point %q not found in %s during verification", resolvedPricePointID, opts.PriceTerritory)
}

func printSubscriptionsSetupResult(d *shared.Deps, result *subscriptionsSetupResult, format string, pretty bool) error {
	headers, rows := subscriptionsSetupResultRows(result)
	diagnosticHeaders, diagnosticRows := subscriptionsSetupDiagnosticRows(result.Diagnostics)
	return d.PrintOutputWithRenderers(
		result,
		format,
		pretty,
		func() error {
			asc.RenderTableTo(d.IO.Out, headers, rows)
			if len(diagnosticRows) > 0 {
				asc.RenderTableTo(d.IO.Out, diagnosticHeaders, diagnosticRows)
			}
			return nil
		},
		func() error {
			render := asc.MarkdownTables()
			render(d.IO.Out, headers, rows)
			if len(diagnosticRows) > 0 {
				render(d.IO.Out, diagnosticHeaders, diagnosticRows)
			}
			return nil
		},
	)
}

func subscriptionsSetupDiagnosticRows(diagnostics []validation.SubscriptionDiagnostics) ([]string, [][]string) {
	headers := []string{"Subscription ID", "Conclusion", "Diagnostic", "Status", "Blocking", "Evidence", "Remediation"}
	rows := make([][]string, 0)
	for _, diagnostic := range diagnostics {
		for _, row := range diagnostic.Rows {
			rows = append(rows, []string{
				diagnostic.SubscriptionID,
				diagnostic.Conclusion,
				row.Label,
				string(row.Status),
				fmt.Sprintf("%t", row.Blocking),
				row.Evidence,
				row.Remediation,
			})
		}
	}
	return headers, rows
}

func subscriptionsSetupResultRows(result *subscriptionsSetupResult) ([]string, [][]string) {
	headers := []string{"Status", "Verification", "Apple State", "Group ID", "Group Localization ID", "Subscription ID", "Localization ID", "Review Screenshot ID", "Availability ID", "Price Point ID", "Price Coverage", "Current Price", "Failed Step", "Error"}
	rows := [][]string{{
		result.Status,
		subscriptionsSetupVerificationStatus(result.Verification),
		subscriptionsSetupVerificationState(result.Verification),
		result.GroupID,
		result.GroupLocalizationID,
		result.SubscriptionID,
		result.LocalizationID,
		result.ReviewScreenshotID,
		result.AvailabilityID,
		result.ResolvedPricePointID,
		subscriptionsSetupVerificationPriceCoverage(result.Verification),
		subscriptionsSetupVerificationCurrentPrice(result.Verification),
		result.FailedStep,
		result.Error,
	}}
	return headers, rows
}

func subscriptionsSetupVerificationState(verification *subscriptionsSetupVerification) string {
	if verification == nil {
		return ""
	}
	return verification.SubscriptionState
}

func subscriptionsSetupVerificationPriceCoverage(verification *subscriptionsSetupVerification) string {
	if verification == nil || verification.PriceCoverageVerified == nil {
		return ""
	}
	if *verification.PriceCoverageVerified {
		return "verified"
	}
	return "missing: " + strings.Join(verification.MissingPriceTerritories, ",")
}

func resolveSubscriptionsSetupAlias(primary, alias, primaryName, aliasName string) (string, error) {
	trimmedPrimary := strings.TrimSpace(primary)
	trimmedAlias := strings.TrimSpace(alias)
	if trimmedPrimary == "" {
		return trimmedAlias, nil
	}
	if trimmedAlias == "" || trimmedAlias == trimmedPrimary {
		return trimmedPrimary, nil
	}
	return "", fmt.Errorf("%s and %s must match when both are provided", primaryName, aliasName)
}

func subscriptionsSetupVerificationStatus(verification *subscriptionsSetupVerification) string {
	if verification == nil {
		return ""
	}
	return verification.Status
}

func subscriptionsSetupVerificationCurrentPrice(verification *subscriptionsSetupVerification) string {
	if verification == nil {
		return ""
	}
	if verification.CurrentPrice != nil {
		return formatSubMoney(verification.CurrentPrice)
	}
	if verification.ScheduledPrice != nil {
		return strings.TrimSpace(formatSubMoney(verification.ScheduledPrice) + " (effective " + verification.ScheduledStartDate + ")")
	}
	return ""
}
