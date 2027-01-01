package iap

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

const (
	iapSetupStepCreateIAP           = "create_iap"
	iapSetupStepCreateVersion       = "create_version"
	iapSetupStepCreateLocalization  = "create_localization"
	iapSetupStepResolvePricePoint   = "resolve_price_point"
	iapSetupStepCreatePriceSchedule = "create_price_schedule"
	iapSetupStepSetAvailability     = "set_availability"
	iapSetupStepUploadScreenshot    = "upload_review_screenshot"
	iapSetupStepVerifyState         = "verify_state"
)

type iapSetupOptions struct {
	AppID               string
	Type                string
	ReferenceName       string
	ProductID           string
	FamilySharable      bool
	FamilySharableGiven bool
	ReviewNote          string
	Locale              string
	DisplayName         string
	Description         string
	DescriptionGiven    bool
	BaseTerritory       string
	PricePointID        string
	Tier                int
	Price               string
	StartDate           string
	RefreshTierCache    bool
	NoVerify            bool

	Territories               []string
	AllTerritories            bool
	ExcludedTerritories       []string
	AvailableInNewTerritories bool
	AvailableInNewGiven       bool
	ReviewScreenshot          *iapSetupReviewScreenshot
}

type iapSetupReviewScreenshot struct {
	FileName string
	Size     int64
	Snapshot *os.File
	Checksum string
}

func (o iapSetupOptions) hasPricing(startDateInput string) bool {
	return o.BaseTerritory != "" ||
		o.PricePointID != "" ||
		o.Tier > 0 ||
		o.Price != "" ||
		strings.TrimSpace(startDateInput) != "" ||
		o.RefreshTierCache
}

var errIAPSetupExistingResourceFound = errors.New("existing iap setup resource found")

type iapSetupConflictError struct {
	message string
}

func (e iapSetupConflictError) Error() string {
	return e.message
}

func (e iapSetupConflictError) Unwrap() error {
	return asc.ErrConflict
}

func newIAPSetupConflictError(format string, args ...any) error {
	return iapSetupConflictError{message: fmt.Sprintf(format, args...)}
}

type iapSetupReviewScreenshotAction string

const (
	iapSetupReviewScreenshotCreate iapSetupReviewScreenshotAction = ""
	iapSetupReviewScreenshotSkip   iapSetupReviewScreenshotAction = "skip"
	iapSetupReviewScreenshotPoll   iapSetupReviewScreenshotAction = "poll"
	iapSetupReviewScreenshotResume iapSetupReviewScreenshotAction = "resume"
)

// iapSetupExisting holds the resources an existing in-app purchase already
// has that match the request; empty IDs are still to be created.
type iapSetupExisting struct {
	VersionID        string
	LocalizationID   string
	PricePointID     string
	PriceScheduleID  string
	AvailabilityID   string
	Screenshot       *asc.InAppPurchaseAppStoreReviewScreenshotResponse
	ScreenshotAction iapSetupReviewScreenshotAction
}

type iapSetupStepResult struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	ID      string `json:"id,omitempty"`
	Message string `json:"message,omitempty"`
}

type iapSetupResult struct {
	Status               string                `json:"status"`
	Error                string                `json:"error,omitempty"`
	AppID                string                `json:"appId"`
	Type                 string                `json:"type"`
	ProductID            string                `json:"productId"`
	ReferenceName        string                `json:"referenceName"`
	Locale               string                `json:"locale,omitempty"`
	BaseTerritory        string                `json:"baseTerritory,omitempty"`
	IAPID                string                `json:"iapId,omitempty"`
	VersionID            string                `json:"versionId,omitempty"`
	LocalizationID       string                `json:"localizationId,omitempty"`
	PriceScheduleID      string                `json:"priceScheduleId,omitempty"`
	ResolvedPricePointID string                `json:"resolvedPricePointId,omitempty"`
	AvailabilityID       string                `json:"availabilityId,omitempty"`
	ReviewScreenshotID   string                `json:"reviewScreenshotId,omitempty"`
	Verification         *iapSetupVerification `json:"verification,omitempty"`
	FailedStep           string                `json:"failedStep,omitempty"`
	Steps                []iapSetupStepResult  `json:"steps"`
}

type iapSetupVerification struct {
	Status             string    `json:"status"`
	IAPExists          bool      `json:"iapExists,omitempty"`
	LocalizationExists *bool     `json:"localizationExists,omitempty"`
	PriceVerified      *bool     `json:"priceVerified,omitempty"`
	BaseTerritory      string    `json:"baseTerritory,omitempty"`
	CurrentPrice       *iapMoney `json:"currentPrice,omitempty"`
	ScheduledPrice     *iapMoney `json:"scheduledPrice,omitempty"`
	ScheduledStartDate string    `json:"scheduledStartDate,omitempty"`
	EstimatedProceeds  *iapMoney `json:"estimatedProceeds,omitempty"`

	AvailabilityVerified     *bool    `json:"availabilityVerified,omitempty"`
	Territories              []string `json:"territories,omitempty"`
	ReviewScreenshotVerified *bool    `json:"reviewScreenshotVerified,omitempty"`
	ReviewScreenshotState    string   `json:"reviewScreenshotState,omitempty"`
}

// newIAPSetupCommand returns the high-level IAP bootstrap workflow command.
func newIAPSetupCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("setup", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	iapType := fs.String("type", "", "IAP type: CONSUMABLE, NON_CONSUMABLE, NON_RENEWING_SUBSCRIPTION")
	referenceName := fs.String("reference-name", "", "Reference name")
	refNameAlias := fs.String("ref-name", "", "Reference name alias")
	productID := fs.String("product-id", "", "Product ID (e.g., com.example.product)")
	familySharable := fs.Bool("family-sharable", false, "Enable Family Sharing (cannot be undone)")
	reviewNote := fs.String("review-note", "", "Review note for App Review")

	locale := fs.String("locale", "", "Locale for the first localization (e.g., en-US)")
	displayName := fs.String("display-name", "", "Display name for the first localization")
	nameAlias := fs.String("name", "", "Display name alias")
	description := fs.String("description", "", fmt.Sprintf("Description for the first localization (at most %d characters)", shared.ProductLocalizationDescriptionMaxLength))

	baseTerritory := fs.String("base-territory", "", "Base territory input for the initial price schedule (accepts alpha-2, alpha-3, or exact English country name)")
	pricePointID := fs.String("price-point-id", "", "Explicit price point ID for the initial price schedule")
	tier := fs.Int("tier", 0, "Pricing tier number for the initial price schedule")
	price := fs.String("price", "", "Customer price for the initial price schedule")
	startDate := fs.String("start-date", "", "Start date for the initial price schedule (YYYY-MM-DD)")
	refresh := fs.Bool("refresh", false, "Force refresh of the price-point tier cache when resolving --tier or --price")
	territories := shared.OnceCSVFlag(fs, "territories", "", "Availability territories to enable after creation (comma-separated; accepts alpha-2, alpha-3, or exact English country names)")
	allTerritories := fs.Bool("all-territories", false, "Make the in-app purchase available in every territory in Apple's current territory catalog (mutually exclusive with --territories)")
	excludeTerritories := shared.BindExcludeTerritoriesFlag(fs)
	availableInNewTerritories := fs.Bool("available-in-new-territories", false, "Include new territories automatically when creating availability")
	reviewScreenshot := fs.String("review-screenshot", "", "Path to the App Review screenshot for the in-app purchase")
	noVerify := fs.Bool("no-verify", false, "Skip post-create readback verification for faster execution")
	output := d.BindOutputFlags(fs)
	shared.SetCommandConstraints(fs, shared.ProductLocalizationDescriptionConstraints)

	shared.HideFlagFromHelp(fs.Lookup("ref-name"))
	shared.HideFlagFromHelp(fs.Lookup("name"))

	return &ffcli.Command{
		Name:       "setup",
		ShortUsage: "asc iap setup [flags]",
		ShortHelp:  "Create or reconcile an in-app purchase with optional pricing, availability, and review screenshot.",
		LongHelp: `Create or reconcile an in-app purchase and optionally bootstrap its
price schedule, availability, and App Review screenshot in one workflow.

When the app already has an in-app purchase with --product-id, setup reuses it
and each existing resource whose values match the request, and creates the
pieces that are still missing. It never updates or deletes anything: a value
that differs fails with a conflict naming the field and the low-level command
that changes it. Existing low-level commands remain available for partial
updates, repair flows, and advanced cases.

Setup also creates the in-app purchase version (or reuses one App Store
Connect already provisioned) and reports it as versionId. The localization
flags create a localization on that version. Use the version ID with
"asc iap versions" commands to add images, more localizations, or submit it
for review.

By default, setup reads the created state back from App Store Connect and
verifies the resulting IAP, localization, current price, availability, and
review screenshot delivery. Use
--no-verify to skip that postcondition check when speed matters more than
confirmed final state.

Examples:
  asc iap setup --app "APP_ID" --type NON_CONSUMABLE --reference-name "Pro Lifetime" --product-id "com.example.lifetime"
  asc iap setup --app "APP_ID" --type NON_CONSUMABLE --reference-name "Pro Lifetime" --product-id "com.example.lifetime" --price "3.99" --base-territory "United States" --start-date "2026-03-01"
  asc iap setup --app "APP_ID" --type CONSUMABLE --reference-name "Coins" --product-id "com.example.coins" --price "0.99" --base-territory "United States" --territories "US,Canada" --available-in-new-territories --review-screenshot "./review.png"
  asc iap setup --app "APP_ID" --type CONSUMABLE --reference-name "Coins" --product-id "com.example.coins" --all-territories --available-in-new-territories
  asc iap setup --app "APP_ID" --type CONSUMABLE --reference-name "Coins" --product-id "com.example.coins" --all-territories --exclude-territories "CHN"
  asc iap setup --app "APP_ID" --type NON_CONSUMABLE --reference-name "Pro Lifetime" --product-id "com.example.lifetime" --review-note "Purchase from Settings > Upgrade"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RecoverBoolFlagTailArgs(fs, args, availableInNewTerritories); err != nil {
				return err
			}

			referenceNameValue, err := resolveIAPSetupAlias(*referenceName, *refNameAlias, "--reference-name", "--ref-name")
			if err != nil {
				return d.UsageErr(err)
			}
			displayNameValue, err := resolveIAPSetupAlias(*displayName, *nameAlias, "--display-name", "--name")
			if err != nil {
				return d.UsageErr(err)
			}
			baseTerritoryValue := strings.TrimSpace(*baseTerritory)
			if shared.FlagProvided(fs, "base-territory") && baseTerritoryValue == "" {
				return d.InvalidUsageError("--base-territory cannot be empty")
			}
			if baseTerritoryValue != "" {
				baseTerritoryValue, err = ascterritory.Normalize(baseTerritoryValue)
				if err != nil {
					return d.UsageErr(shared.TerritoryFlagError("--base-territory", err))
				}
			}

			territoryValues, err := shared.NormalizeASCTerritoryCSV(*territories)
			if err != nil {
				return d.UsageErr(shared.TerritoryFlagError("--territories", err))
			}
			if shared.FlagProvided(fs, "territories") && len(territoryValues) == 0 {
				return d.InvalidUsageError("--territories cannot be empty")
			}
			if shared.FlagProvided(fs, "territories") && *allTerritories {
				fmt.Fprintln(d.IO.ErrOut, "Error: --territories and --all-territories are mutually exclusive")
				return shared.WithDiagnostic(shared.InvalidValueUsageError("--all-territories"), shared.DiagnosticConflictingInput, "--all-territories")
			}
			excludedTerritories, err := excludeTerritories.Resolve(d, *allTerritories)
			if err != nil {
				return err
			}
			if *availableInNewTerritories && len(territoryValues) == 0 && !*allTerritories {
				const hint = `Pass --territories (for example --territories "USA,GBR") or --all-territories, and list valid territory IDs with asc pricing territories list.`
				return shared.WithDiagnostic(
					shared.WithRecoveryHints(d.MissingUsageError("--territories is required when --available-in-new-territories is provided. "+hint), hint, hint),
					shared.DiagnosticRequiredInputMissing,
					"--territories",
				)
			}

			opts := iapSetupOptions{
				AppID:               d.ResolveAppID(*appID),
				ReferenceName:       referenceNameValue,
				ProductID:           strings.TrimSpace(*productID),
				FamilySharable:      *familySharable,
				FamilySharableGiven: shared.FlagProvided(fs, "family-sharable"),
				ReviewNote:          strings.TrimSpace(*reviewNote),
				Locale:              strings.TrimSpace(*locale),
				DisplayName:         displayNameValue,
				Description:         strings.TrimSpace(*description),
				DescriptionGiven:    shared.FlagProvided(fs, "description"),
				BaseTerritory:       baseTerritoryValue,
				PricePointID:        strings.TrimSpace(*pricePointID),
				Tier:                *tier,
				Price:               strings.TrimSpace(*price),
				RefreshTierCache:    *refresh,
				NoVerify:            *noVerify,

				Territories:               territoryValues,
				AllTerritories:            *allTerritories,
				ExcludedTerritories:       excludedTerritories,
				AvailableInNewTerritories: *availableInNewTerritories,
				AvailableInNewGiven:       shared.FlagProvided(fs, "available-in-new-territories"),
			}

			if opts.AppID == "" {
				return d.RequiredFlagError("--app", "--app is required (or set ASC_APP_ID)")
			}

			normalizedType, err := normalizeIAPType(*iapType)
			if err != nil {
				return d.UsageErr(err)
			}
			opts.Type = normalizedType

			if opts.ReferenceName == "" {
				return d.RequiredFlagError("--reference-name", "--reference-name is required")
			}
			if opts.ProductID == "" {
				return d.RequiredFlagError("--product-id", "--product-id is required")
			}
			if shared.FlagProvided(fs, "review-note") && opts.ReviewNote == "" {
				return d.InvalidUsageError("--review-note cannot be empty")
			}
			if message := validation.ProductReviewNoteOverLimit("--review-note", opts.ReviewNote); message != "" {
				return d.InvalidUsageError(message)
			}

			hasLocalization := opts.Locale != "" || opts.DisplayName != "" || opts.Description != "" ||
				shared.FlagProvided(fs, "locale") || shared.FlagProvided(fs, "display-name") || shared.FlagProvided(fs, "name")
			if hasLocalization {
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
				if opts.BaseTerritory == "" {
					return d.MissingUsageError("--base-territory is required when pricing flags are provided")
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
				if err := d.PricePointTerritoryError(opts.PricePointID, "--base-territory", opts.BaseTerritory, "asc iap pricing price-points list --iap-id IAP_ID"); err != nil {
					return err
				}
			}

			if strings.TrimSpace(*startDate) != "" {
				normalizedStartDate, err := normalizeIAPDate(*startDate, "--start-date")
				if err != nil {
					return d.UsageErr(err)
				}
				opts.StartDate = normalizedStartDate
			}

			reviewScreenshotPath := strings.TrimSpace(*reviewScreenshot)
			if shared.FlagProvided(fs, "review-screenshot") && reviewScreenshotPath == "" {
				return d.InvalidUsageError("--review-screenshot cannot be empty")
			}
			if reviewScreenshotPath != "" {
				screenshot, cleanup, err := openIAPSetupReviewScreenshot(d, reviewScreenshotPath)
				if err != nil {
					return d.ReviewScreenshotUsageError("--review-screenshot", fmt.Sprintf("invalid --review-screenshot: %v", err))
				}
				defer cleanup()
				opts.ReviewScreenshot = screenshot
			}

			result, runErr := executeIAPSetup(ctx, d, opts)
			if printErr := printIAPSetupResult(d, &result, *output.Output, *output.Pretty); printErr != nil {
				return printErr
			}
			if runErr != nil {
				return shared.NewReportedError(runErr)
			}
			return nil
		},
	}
}

func executeIAPSetup(ctx context.Context, d *shared.Deps, opts iapSetupOptions) (iapSetupResult, error) {
	result := iapSetupResult{
		Status:        "ok",
		AppID:         opts.AppID,
		Type:          opts.Type,
		ProductID:     opts.ProductID,
		ReferenceName: opts.ReferenceName,
		Locale:        opts.Locale,
		BaseTerritory: opts.BaseTerritory,
		Steps:         make([]iapSetupStepResult, 0, 6),
	}

	client, err := d.Client()
	if err != nil {
		result.Status = "error"
		result.Error = err.Error()
		result.FailedStep = iapSetupStepCreateIAP
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:    iapSetupStepCreateIAP,
			Status:  "failed",
			Message: err.Error(),
		})
		return result, fmt.Errorf("iap setup: %w", err)
	}

	if opts.AllTerritories {
		catalogCtx, catalogCancel := d.Timeout(ctx)
		opts.Territories, err = shared.FetchTerritoryCatalogIDs(catalogCtx, client)
		catalogCancel()
		if err == nil {
			opts.Territories, err = shared.ExcludeTerritoryIDs(opts.Territories, opts.ExcludedTerritories)
		}
		if err != nil {
			return failIAPSetupStep(result, iapSetupStepSetAvailability, err, "failed to read the territory catalog")
		}
	}

	lookupCtx, lookupCancel := d.Timeout(ctx)
	existingIAP, reused, err := findExistingIAPSetupProduct(lookupCtx, client, opts.AppID, opts.ProductID)
	lookupCancel()
	if err != nil {
		return failIAPSetupStep(result, iapSetupStepCreateIAP, err, "failed to find existing iap")
	}
	var existing iapSetupExisting
	if reused {
		if err := validateExistingIAPSetupProduct(existingIAP, opts); err != nil {
			return failIAPSetupStep(result, iapSetupStepCreateIAP, err, "existing iap does not match")
		}
		result.IAPID = strings.TrimSpace(existingIAP.ID)
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:    iapSetupStepCreateIAP,
			Status:  "completed",
			ID:      result.IAPID,
			Message: "used existing in-app purchase",
		})
		var step string
		existing, step, err = reconcileExistingIAPSetup(ctx, d, client, result.IAPID, opts)
		if err != nil {
			return failIAPSetupStep(result, step, err, "failed to reconcile existing iap")
		}
	} else {
		createCtx, createCancel := d.Timeout(ctx)
		iapResp, err := client.CreateInAppPurchaseV2(createCtx, opts.AppID, asc.InAppPurchaseV2CreateAttributes{
			Name:              opts.ReferenceName,
			ProductID:         opts.ProductID,
			InAppPurchaseType: opts.Type,
			FamilySharable:    opts.FamilySharable,
			ReviewNote:        opts.ReviewNote,
		})
		createCancel()
		if err != nil {
			return failIAPSetupStep(result, iapSetupStepCreateIAP, err, "failed to create iap")
		}

		result.IAPID = strings.TrimSpace(iapResp.Data.ID)
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:   iapSetupStepCreateIAP,
			Status: "completed",
			ID:     result.IAPID,
		})
	}

	versionID := existing.VersionID
	if versionID == "" {
		versionID, err = resolveIAPImportVersionID(ctx, d, client, result.IAPID)
	}
	if err != nil {
		result.Status = "error"
		result.Error = err.Error()
		result.FailedStep = iapSetupStepCreateVersion
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:    iapSetupStepCreateVersion,
			Status:  "failed",
			Message: err.Error(),
		})
		return result, fmt.Errorf("iap setup: %w", err)
	}
	result.VersionID = versionID
	result.Steps = append(result.Steps, iapSetupStepResult{
		Name:   iapSetupStepCreateVersion,
		Status: "completed",
		ID:     result.VersionID,
	})

	if opts.Locale == "" && opts.DisplayName == "" && opts.Description == "" {
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:    iapSetupStepCreateLocalization,
			Status:  "skipped",
			Message: "no localization flags provided",
		})
	} else if existing.LocalizationID != "" {
		result.LocalizationID = existing.LocalizationID
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:    iapSetupStepCreateLocalization,
			Status:  "completed",
			ID:      result.LocalizationID,
			Message: "used existing localization",
		})
	} else {
		attrs := asc.InAppPurchaseLocalizationV2CreateAttributes{Name: opts.DisplayName, Locale: opts.Locale}
		if opts.Description != "" {
			description := opts.Description
			attrs.Description = &asc.NullableString{Value: &description}
		}
		locCtx, locCancel := d.Timeout(ctx)
		localizationResp, err := client.CreateInAppPurchaseLocalizationV2(locCtx, result.VersionID, attrs)
		locCancel()
		if err != nil {
			result.Status = "error"
			result.Error = err.Error()
			result.FailedStep = iapSetupStepCreateLocalization
			result.Steps = append(result.Steps, iapSetupStepResult{
				Name:    iapSetupStepCreateLocalization,
				Status:  "failed",
				Message: err.Error(),
			})
			return result, fmt.Errorf("iap setup: failed to create localization: %w", err)
		}

		result.LocalizationID = strings.TrimSpace(localizationResp.Data.ID)
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:   iapSetupStepCreateLocalization,
			Status: "completed",
			ID:     result.LocalizationID,
		})
		if opts.Description == "" {
			fmt.Fprintf(d.IO.ErrOut, "Warning: the %s localization has no description, so the in-app purchase is not ready for review. Add one with `asc iap versions localizations update --localization-id %s --description TEXT`.\n", shared.SanitizeTerminal(opts.Locale), shared.SanitizeTerminal(result.LocalizationID))
		}
	}

	hasPricing := opts.hasPricing(opts.StartDate)
	if !hasPricing {
		result.Steps = append(
			result.Steps,
			iapSetupStepResult{
				Name:    iapSetupStepResolvePricePoint,
				Status:  "skipped",
				Message: "no pricing flags provided",
			},
			iapSetupStepResult{
				Name:    iapSetupStepCreatePriceSchedule,
				Status:  "skipped",
				Message: "no pricing flags provided",
			},
		)
	} else {
		resolvedPricePointID := existing.PricePointID
		if resolvedPricePointID == "" {
			resolvedPricePointID, err = resolveIAPSetupPricePoint(ctx, d, client, result.IAPID, opts)
			if err != nil {
				return failIAPSetupStep(result, iapSetupStepResolvePricePoint, err, "resolve price point")
			}
		}
		pricePointStep := iapSetupStepResult{
			Name:   iapSetupStepResolvePricePoint,
			Status: "completed",
			ID:     resolvedPricePointID,
		}
		if opts.PricePointID != "" {
			pricePointStep.Message = "used explicit price point id"
			if resolvedPricePointID != opts.PricePointID {
				pricePointStep.Message = "matched explicit price point id to this in-app purchase"
			}
		}
		result.Steps = append(result.Steps, pricePointStep)
		result.ResolvedPricePointID = strings.TrimSpace(resolvedPricePointID)
	}

	if hasPricing && existing.PriceScheduleID != "" {
		result.PriceScheduleID = existing.PriceScheduleID
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:    iapSetupStepCreatePriceSchedule,
			Status:  "completed",
			ID:      result.PriceScheduleID,
			Message: "used existing price schedule",
		})
	} else if hasPricing {
		scheduleID, _, err := shared.RunReconciledMutationNoReplayWith(ctx, d,
			func(requestCtx context.Context) (string, error) {
				resp, err := client.CreateInAppPurchasePriceSchedule(requestCtx, result.IAPID, asc.InAppPurchasePriceScheduleCreateAttributes{
					BaseTerritoryID: opts.BaseTerritory,
					Prices: []asc.InAppPurchasePriceSchedulePrice{
						{
							PricePointID: result.ResolvedPricePointID,
							StartDate:    opts.StartDate,
						},
					},
				})
				if err != nil {
					return "", err
				}
				return resp.Data.ID, nil
			},
			func(readCtx context.Context) (string, bool, error) {
				requestCtx, cancel := d.Timeout(readCtx)
				defer cancel()
				return findExistingIAPSetupPriceSchedule(requestCtx, client, result.IAPID, result.ResolvedPricePointID, opts, d.Now(), true)
			},
		)
		if unknown := shared.UnknownPriceScheduleOutcome(ctx, err); unknown != nil {
			return failIAPSetupStep(result, iapSetupStepCreatePriceSchedule, unknown, "create price schedule")
		}
		if err != nil {
			result.Status = "error"
			result.Error = err.Error()
			result.FailedStep = iapSetupStepCreatePriceSchedule
			result.Steps = append(result.Steps, iapSetupStepResult{
				Name:    iapSetupStepCreatePriceSchedule,
				Status:  "failed",
				Message: err.Error(),
			})
			return result, fmt.Errorf("iap setup: failed to create price schedule: %w", err)
		}

		result.PriceScheduleID = strings.TrimSpace(scheduleID)
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:   iapSetupStepCreatePriceSchedule,
			Status: "completed",
			ID:     result.PriceScheduleID,
		})
	}

	if len(opts.Territories) == 0 {
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:    iapSetupStepSetAvailability,
			Status:  "skipped",
			Message: "no availability flags provided",
		})
	} else if existing.AvailabilityID != "" {
		result.AvailabilityID = existing.AvailabilityID
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:    iapSetupStepSetAvailability,
			Status:  "completed",
			ID:      result.AvailabilityID,
			Message: "used existing availability",
		})
	} else {
		availabilityCtx, availabilityCancel := d.Timeout(ctx)
		availabilityResp, err := client.CreateInAppPurchaseAvailability(availabilityCtx, result.IAPID, opts.AvailableInNewTerritories, opts.Territories)
		availabilityCancel()
		if err != nil {
			return failIAPSetupStep(result, iapSetupStepSetAvailability, err, "failed to set availability")
		}
		result.AvailabilityID = strings.TrimSpace(availabilityResp.Data.ID)
		opts.AvailableInNewGiven = true // The create sent it, so the readback has to match.
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:   iapSetupStepSetAvailability,
			Status: "completed",
			ID:     result.AvailabilityID,
		})
	}

	if opts.ReviewScreenshot == nil {
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:    iapSetupStepUploadScreenshot,
			Status:  "skipped",
			Message: "no review screenshot provided",
		})
	} else {
		screenshot := opts.ReviewScreenshot
		step := iapSetupStepResult{Name: iapSetupStepUploadScreenshot, Status: "completed"}
		switch existing.ScreenshotAction {
		case iapSetupReviewScreenshotCreate:
			result.ReviewScreenshotID, err = uploadIAPReviewScreenshotSnapshot(ctx, d, client, result.IAPID, screenshot.FileName, screenshot.Snapshot, screenshot.Size, screenshot.Checksum)
		case iapSetupReviewScreenshotSkip:
			result.ReviewScreenshotID = strings.TrimSpace(existing.Screenshot.Data.ID)
			step.Message = "used existing review screenshot"
		case iapSetupReviewScreenshotPoll:
			result.ReviewScreenshotID = strings.TrimSpace(existing.Screenshot.Data.ID)
			step.Message = "used existing review screenshot"
			err = pollIAPReviewScreenshot(ctx, d, client, result.ReviewScreenshotID)
		case iapSetupReviewScreenshotResume:
			result.ReviewScreenshotID = strings.TrimSpace(existing.Screenshot.Data.ID)
			step.Message = "resumed existing review screenshot upload"
			err = finishIAPReviewScreenshotUpload(ctx, d, client, result.ReviewScreenshotID, existing.Screenshot.Data.Attributes.UploadOperations, screenshot.Snapshot, screenshot.Size, screenshot.Checksum)
		}
		if err != nil {
			return failIAPSetupStep(result, iapSetupStepUploadScreenshot, err, "failed to upload review screenshot")
		}
		step.ID = result.ReviewScreenshotID
		result.Steps = append(result.Steps, step)
	}

	if opts.NoVerify {
		result.Verification = &iapSetupVerification{Status: "skipped"}
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:    iapSetupStepVerifyState,
			Status:  "skipped",
			Message: "--no-verify set",
		})
		return result, nil
	}

	verification, verifyStep, err := verifyIAPSetupState(ctx, d, client, result, opts)
	if err != nil {
		result.Status = "error"
		result.Error = err.Error()
		result.FailedStep = iapSetupStepVerifyState
		result.Verification = verification
		result.Steps = append(result.Steps, verifyStep)
		return result, fmt.Errorf("iap setup: verify state: %w", err)
	}
	result.Verification = verification
	result.Steps = append(result.Steps, verifyStep)

	return result, nil
}

func verifyIAPSetupState(ctx context.Context, d *shared.Deps, client *asc.Client, result iapSetupResult, opts iapSetupOptions) (*iapSetupVerification, iapSetupStepResult, error) {
	verification := &iapSetupVerification{
		Status: "verified",
	}
	now := d.Now()

	iapCtx, iapCancel := d.Timeout(ctx)
	iapResp, err := client.GetInAppPurchaseV2(iapCtx, result.IAPID, asc.WithIAPGetFields([]string{
		"name", "productId", "inAppPurchaseType", "familySharable", "reviewNote",
	}))
	iapCancel()
	if err != nil {
		verification.Status = "failed"
		return verification, iapSetupStepResult{
			Name:    iapSetupStepVerifyState,
			Status:  "failed",
			Message: err.Error(),
		}, fmt.Errorf("fetch created iap: %w", err)
	}

	if strings.TrimSpace(iapResp.Data.ID) == "" {
		verification.Status = "failed"
		return verification, iapSetupStepResult{
			Name:    iapSetupStepVerifyState,
			Status:  "failed",
			Message: "created iap readback returned empty id",
		}, fmt.Errorf("created iap readback returned empty id")
	}
	if strings.TrimSpace(iapResp.Data.Attributes.Name) != opts.ReferenceName {
		verification.Status = "failed"
		return verification, iapSetupStepResult{
			Name:    iapSetupStepVerifyState,
			Status:  "failed",
			Message: fmt.Sprintf("reference name mismatch: got %q", iapResp.Data.Attributes.Name),
		}, fmt.Errorf("reference name mismatch: got %q want %q", iapResp.Data.Attributes.Name, opts.ReferenceName)
	}
	if strings.TrimSpace(iapResp.Data.Attributes.ProductID) != opts.ProductID {
		verification.Status = "failed"
		return verification, iapSetupStepResult{
			Name:    iapSetupStepVerifyState,
			Status:  "failed",
			Message: fmt.Sprintf("product id mismatch: got %q", iapResp.Data.Attributes.ProductID),
		}, fmt.Errorf("product id mismatch: got %q want %q", iapResp.Data.Attributes.ProductID, opts.ProductID)
	}
	if iapResp.Data.Attributes.InAppPurchaseType != opts.Type {
		verification.Status = "failed"
		return verification, iapSetupStepResult{
			Name:    iapSetupStepVerifyState,
			Status:  "failed",
			Message: fmt.Sprintf("type mismatch: got %q", iapResp.Data.Attributes.InAppPurchaseType),
		}, fmt.Errorf("type mismatch: got %q want %q", iapResp.Data.Attributes.InAppPurchaseType, opts.Type)
	}
	verification.IAPExists = true

	unconfirmedAttribute := ""
	if opts.FamilySharable && !iapResp.Data.Attributes.FamilySharable {
		unconfirmedAttribute = "Family Sharing"
	} else if opts.ReviewNote != "" && strings.TrimSpace(iapResp.Data.Attributes.ReviewNote) != opts.ReviewNote {
		unconfirmedAttribute = "review note"
	}
	if unconfirmedAttribute != "" {
		verification.Status = "failed"
		err := fmt.Errorf("readback did not confirm requested %s after creation. Inspect the returned iapId with asc iap view and repair with asc iap update", unconfirmedAttribute)
		return verification, iapSetupStepResult{
			Name:    iapSetupStepVerifyState,
			Status:  "failed",
			Message: err.Error(),
		}, err
	}

	hasLocalization := opts.Locale != "" || opts.DisplayName != "" || opts.Description != ""
	if hasLocalization {
		locCtx, locCancel := d.Timeout(ctx)
		locResp, err := client.GetInAppPurchaseVersionLocalizations(locCtx, result.VersionID, asc.Limit[asc.IAPVersionLocalizationsOption](200))
		locCancel()
		if err != nil {
			verification.Status = "failed"
			return verification, iapSetupStepResult{
				Name:    iapSetupStepVerifyState,
				Status:  "failed",
				Message: err.Error(),
			}, fmt.Errorf("fetch created localization: %w", err)
		}

		found := false
		for _, item := range locResp.Data {
			if strings.TrimSpace(item.ID) != result.LocalizationID {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(item.Attributes.Locale), opts.Locale) && strings.TrimSpace(item.Attributes.Name) == opts.DisplayName && (!opts.DescriptionGiven || strings.TrimSpace(item.Attributes.Description) == opts.Description) {
				found = true
				break
			}
		}
		if !found {
			verification.Status = "failed"
			return verification, iapSetupStepResult{
				Name:    iapSetupStepVerifyState,
				Status:  "failed",
				Message: "created localization did not match requested locale/name/description",
			}, fmt.Errorf("created localization did not match requested locale/name/description")
		}
		value := true
		verification.LocalizationExists = &value
	}

	hasPricing := opts.hasPricing(opts.StartDate)
	if hasPricing {
		pricePointCtx, pricePointCancel := d.Timeout(ctx)
		expectedVerificationPrice, err := resolveExpectedIAPSetupVerificationPrice(pricePointCtx, d, client, result.IAPID, result.ResolvedPricePointID, opts)
		pricePointCancel()
		if err != nil {
			verification.Status = "failed"
			return verification, iapSetupStepResult{
				Name:    iapSetupStepVerifyState,
				Status:  "failed",
				Message: err.Error(),
			}, err
		}

		summaryCtx, summaryCancel := d.Timeout(ctx)
		summary, err := resolveIAPPriceSummary(summaryCtx, client, iapResp.Data, opts.BaseTerritory, now)
		summaryCancel()
		if err != nil {
			verification.Status = "failed"
			return verification, iapSetupStepResult{
				Name:    iapSetupStepVerifyState,
				Status:  "failed",
				Message: err.Error(),
			}, fmt.Errorf("resolve current pricing: %w", err)
		}
		verification.BaseTerritory = summary.BaseTerritory
		verification.CurrentPrice = summary.CurrentPrice
		verification.EstimatedProceeds = summary.EstimatedProceeds
		if strings.ToUpper(strings.TrimSpace(summary.BaseTerritory)) != opts.BaseTerritory {
			verification.Status = "failed"
			return verification, iapSetupStepResult{
				Name:    iapSetupStepVerifyState,
				Status:  "failed",
				Message: fmt.Sprintf("base territory mismatch: got %q", summary.BaseTerritory),
			}, fmt.Errorf("base territory mismatch: got %q want %q", summary.BaseTerritory, opts.BaseTerritory)
		}
		if summary.unreadable != nil {
			return failIAPSetupVerification(verification, fmt.Errorf("price schedule %s is saved, but its prices could not be confirmed: %w", result.PriceScheduleID, summary.unreadable))
		}
		if isFutureSetupStartDate(opts.StartDate, now) {
			scheduledPriceCtx, scheduledPriceCancel := d.Timeout(ctx)
			scheduledPrice, scheduledStartDate, err := verifyScheduledIAPSetupPrice(scheduledPriceCtx, client, result.IAPID, opts.BaseTerritory, opts.StartDate, expectedVerificationPrice)
			scheduledPriceCancel()
			if err != nil {
				verification.Status = "failed"
				return verification, iapSetupStepResult{
					Name:    iapSetupStepVerifyState,
					Status:  "failed",
					Message: err.Error(),
				}, err
			}
			value := true
			verification.PriceVerified = &value
			verification.ScheduledPrice = scheduledPrice
			verification.ScheduledStartDate = scheduledStartDate
			verification.CurrentPrice = nil
		} else {
			if summary.priceErr != nil {
				return failIAPSetupVerification(verification, fmt.Errorf("price schedule %s is saved, but its prices could not be confirmed: %w", result.PriceScheduleID, summary.priceErr))
			}
			if summary.CurrentPrice == nil {
				verification.Status = "failed"
				return verification, iapSetupStepResult{
					Name:    iapSetupStepVerifyState,
					Status:  "failed",
					Message: "current price missing after schedule creation",
				}, fmt.Errorf("current price missing after schedule creation")
			}
			if expectedVerificationPrice != "" {
				priceFilter := shared.PriceFilter{Price: expectedVerificationPrice}
				if !priceFilter.MatchesPrice(summary.CurrentPrice.Amount) {
					verification.Status = "failed"
					return verification, iapSetupStepResult{
						Name:    iapSetupStepVerifyState,
						Status:  "failed",
						Message: fmt.Sprintf("current price mismatch: got %q", summary.CurrentPrice.Amount),
					}, fmt.Errorf("current price mismatch: got %q want %q", summary.CurrentPrice.Amount, expectedVerificationPrice)
				}
			}

			value := true
			verification.PriceVerified = &value
		}
	}

	if len(opts.Territories) > 0 {
		availabilityCtx, availabilityCancel := d.Timeout(ctx)
		availabilityResp, err := client.GetInAppPurchaseAvailability(availabilityCtx, result.IAPID)
		availabilityCancel()
		if err != nil {
			return failIAPSetupVerification(verification, fmt.Errorf("fetch created availability: %w", err))
		}
		availabilityID := strings.TrimSpace(availabilityResp.Data.ID)
		if availabilityID == "" {
			return failIAPSetupVerification(verification, fmt.Errorf("created availability readback returned empty id"))
		}
		if opts.AvailableInNewGiven && availabilityResp.Data.Attributes.AvailableInNewTerritories != opts.AvailableInNewTerritories {
			return failIAPSetupVerification(verification, fmt.Errorf("available-in-new-territories mismatch"))
		}
		territoriesCtx, territoriesCancel := d.Timeout(ctx)
		actualSet, actualTerritories, err := fetchIAPSetupAvailabilityTerritories(territoriesCtx, client, availabilityID)
		territoriesCancel()
		if err != nil {
			return failIAPSetupVerification(verification, fmt.Errorf("fetch availability territories: %w", err))
		}
		for _, expected := range opts.Territories {
			if _, ok := actualSet[expected]; !ok {
				return failIAPSetupVerification(verification, fmt.Errorf("missing availability territory %q", expected))
			}
		}
		if found := shared.StillAvailableExcluded(opts.ExcludedTerritories, actualSet); len(found) > 0 {
			return failIAPSetupVerification(verification, fmt.Errorf("still available in excluded territories: %s", strings.Join(found, ", ")))
		}
		value := true
		verification.AvailabilityVerified = &value
		sort.Strings(actualTerritories)
		verification.Territories = actualTerritories
	}

	if opts.ReviewScreenshot != nil {
		screenshotCtx, screenshotCancel := d.Timeout(ctx)
		screenshotResp, err := client.GetInAppPurchaseAppStoreReviewScreenshotForIAP(screenshotCtx, result.IAPID, asc.WithIAPReviewScreenshotFields([]string{"fileName", "fileSize", "sourceFileChecksum", "assetDeliveryState"}))
		screenshotCancel()
		if err != nil {
			return failIAPSetupVerification(verification, fmt.Errorf("fetch review screenshot: %w", err))
		}
		if id := strings.TrimSpace(screenshotResp.Data.ID); id == "" || id != result.ReviewScreenshotID {
			return failIAPSetupVerification(verification, fmt.Errorf("review screenshot readback did not match uploaded screenshot"))
		}
		if state := screenshotResp.Data.Attributes.AssetDeliveryState; state != nil && state.State != nil {
			verification.ReviewScreenshotState = strings.ToUpper(strings.TrimSpace(*state.State))
		}
		if verification.ReviewScreenshotState != "COMPLETE" {
			return failIAPSetupVerification(verification, fmt.Errorf("review screenshot delivery is %q, expected COMPLETE", verification.ReviewScreenshotState))
		}
		value := true
		verification.ReviewScreenshotVerified = &value
	}

	return verification, iapSetupStepResult{
		Name:   iapSetupStepVerifyState,
		Status: "completed",
	}, nil
}

func failIAPSetupStep(result iapSetupResult, step string, err error, message string) (iapSetupResult, error) {
	result.Status = "error"
	result.Error = err.Error()
	result.FailedStep = step
	result.Steps = append(result.Steps, iapSetupStepResult{
		Name:    step,
		Status:  "failed",
		Message: err.Error(),
	})
	return result, fmt.Errorf("iap setup: %s: %w", message, err)
}

func failIAPSetupVerification(verification *iapSetupVerification, err error) (*iapSetupVerification, iapSetupStepResult, error) {
	verification.Status = "failed"
	return verification, iapSetupStepResult{
		Name:    iapSetupStepVerifyState,
		Status:  "failed",
		Message: err.Error(),
	}, err
}

func openIAPSetupReviewScreenshot(d *shared.Deps, path string) (*iapSetupReviewScreenshot, func(), error) {
	file, info, err := shared.OpenValidatedImageFile(path)
	if err != nil {
		return nil, func() {}, err
	}
	defer file.Close()
	if _, err := asc.CheckReviewScreenshotImage(path, io.NewSectionReader(file, 0, info.Size())); err != nil {
		return nil, func() {}, err
	}
	snapshot, checksum, cleanup, err := snapshotIAPReviewScreenshot(d, path, file, info.Size())
	if err != nil {
		return nil, func() {}, err
	}
	return &iapSetupReviewScreenshot{
		FileName: info.Name(),
		Size:     info.Size(),
		Snapshot: snapshot,
		Checksum: checksum,
	}, cleanup, nil
}

func fetchIAPSetupAvailabilityTerritories(ctx context.Context, client *asc.Client, availabilityID string) (map[string]struct{}, []string, error) {
	firstPage, err := client.GetInAppPurchaseAvailabilityAvailableTerritories(ctx, availabilityID, asc.Limit[asc.IAPAvailabilityTerritoriesOption](200))
	if err != nil {
		return nil, nil, err
	}
	actualSet := map[string]struct{}{}
	actualTerritories := []string{}
	err = asc.PaginateEach(
		ctx,
		firstPage,
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return client.GetInAppPurchaseAvailabilityAvailableTerritories(ctx, availabilityID, asc.NextURL[asc.IAPAvailabilityTerritoriesOption](nextURL))
		},
		func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.TerritoriesResponse)
			if !ok {
				return fmt.Errorf("unexpected in-app purchase availability territories pagination type %T", page)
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

func verifyScheduledIAPSetupPrice(ctx context.Context, client *asc.Client, iapID, territory, startDate, expectedPrice string) (*iapMoney, string, error) {
	scheduleResp, err := client.GetInAppPurchasePriceSchedule(
		ctx,
		iapID,
		asc.WithIAPPriceScheduleInclude([]string{"baseTerritory", "manualPrices", "automaticPrices"}),
		asc.WithIAPPriceScheduleFields([]string{"baseTerritory", "manualPrices", "automaticPrices"}),
		asc.WithIAPPriceScheduleTerritoryFields([]string{"currency"}),
		asc.WithIAPPriceSchedulePriceFields([]string{"startDate", "endDate", "manual", "inAppPurchasePricePoint", "territory"}),
		asc.WithIAPPriceScheduleManualPricesLimit(maxIncludedScheduleLimit),
		asc.WithIAPPriceScheduleAutomaticPricesLimit(maxIncludedScheduleLimit),
	)
	if err != nil {
		return nil, "", fmt.Errorf("fetch price schedule for verification: %w", err)
	}

	entries, unreadable, territoryCurrencies, err := parseIAPPriceScheduleIncluded(scheduleResp.Included)
	if err == nil {
		err = unreadableIAPPricesError(unreadable)
	}
	if err != nil {
		return nil, "", fmt.Errorf("parse price schedule for verification: %w", err)
	}
	if scheduleEntriesRequireFullFetch(entries) {
		entries, unreadable, err = fetchAllSchedulePriceEntries(ctx, client, scheduleResp.Data.ID, nil)
		if err == nil {
			err = unreadableIAPPricesError(unreadable)
		}
		if err != nil {
			return nil, "", fmt.Errorf("fetch full price schedule entries for verification: %w", err)
		}
	}

	var matched *iapPriceEntry
	for idx := range entries {
		if strings.ToUpper(strings.TrimSpace(entries[idx].TerritoryID)) != territory {
			continue
		}
		if strings.TrimSpace(entries[idx].StartDate) != startDate {
			continue
		}
		matched = &entries[idx]
		break
	}
	if matched == nil {
		return nil, "", fmt.Errorf("no scheduled price entry found for territory %q starting on %q", territory, startDate)
	}

	pointValues, currency, err := fetchIAPPricePointValues(ctx, client, iapID, territory)
	if err != nil {
		return nil, "", err
	}
	if currency == "" {
		currency = territoryCurrencies[territory]
	}
	if currency == "" {
		currency = territory
	}
	value, ok := pointValues[matched.PricePointID]
	if !ok {
		return nil, "", fmt.Errorf("scheduled price point %q was not returned for territory %q", matched.PricePointID, territory)
	}
	if expectedPrice != "" {
		priceFilter := shared.PriceFilter{Price: expectedPrice}
		if !priceFilter.MatchesPrice(value.CustomerPrice) {
			return nil, "", fmt.Errorf("scheduled price mismatch: got %q want %q", value.CustomerPrice, expectedPrice)
		}
	}

	return &iapMoney{
		Amount:   value.CustomerPrice,
		Currency: currency,
	}, matched.StartDate, nil
}

func resolveExpectedIAPSetupVerificationPrice(ctx context.Context, d *shared.Deps, client *asc.Client, iapID, resolvedPricePointID string, opts iapSetupOptions) (string, error) {
	if opts.Price != "" {
		return opts.Price, nil
	}

	if opts.Tier == 0 && opts.PricePointID == "" {
		return "", nil
	}

	tiers, err := d.ResolveIAPTiers(ctx, client, iapID, opts.BaseTerritory, true)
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

	freeID, found, err := shared.FindFreeIAPPricePoint(ctx, client, iapID, opts.BaseTerritory)
	if err != nil {
		return "", fmt.Errorf("read price points for verification: %w", err)
	}
	if found && freeID == strings.TrimSpace(resolvedPricePointID) {
		return "0", nil
	}

	return "", fmt.Errorf("price point %q not found in %s during verification", resolvedPricePointID, opts.BaseTerritory)
}

func printIAPSetupResult(d *shared.Deps, result *iapSetupResult, format string, pretty bool) error {
	return d.PrintOutputWithRenderers(
		result,
		format,
		pretty,
		func() error {
			headers := []string{"Status", "Verification", "IAP ID", "Version ID", "Localization ID", "Price Schedule ID", "Price Point ID", "Availability ID", "Review Screenshot ID", "Current Price", "Failed Step", "Error"}
			rows := [][]string{{
				result.Status,
				iapSetupVerificationStatus(result.Verification),
				result.IAPID,
				result.VersionID,
				result.LocalizationID,
				result.PriceScheduleID,
				result.ResolvedPricePointID,
				result.AvailabilityID,
				result.ReviewScreenshotID,
				iapSetupVerificationCurrentPrice(result.Verification),
				result.FailedStep,
				result.Error,
			}}
			asc.RenderTableTo(d.IO.Out, headers, rows)
			return nil
		},
		func() error {
			headers := []string{"Status", "Verification", "IAP ID", "Version ID", "Localization ID", "Price Schedule ID", "Price Point ID", "Availability ID", "Review Screenshot ID", "Current Price", "Failed Step", "Error"}
			rows := [][]string{{
				result.Status,
				iapSetupVerificationStatus(result.Verification),
				result.IAPID,
				result.VersionID,
				result.LocalizationID,
				result.PriceScheduleID,
				result.ResolvedPricePointID,
				result.AvailabilityID,
				result.ReviewScreenshotID,
				iapSetupVerificationCurrentPrice(result.Verification),
				result.FailedStep,
				result.Error,
			}}
			asc.RenderMarkdownTo(d.IO.Out, headers, rows)
			return nil
		},
	)
}

func resolveIAPSetupAlias(primary, alias, primaryName, aliasName string) (string, error) {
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

func iapSetupVerificationStatus(verification *iapSetupVerification) string {
	if verification == nil {
		return ""
	}
	return verification.Status
}

func iapSetupVerificationCurrentPrice(verification *iapSetupVerification) string {
	if verification == nil {
		return ""
	}
	if verification.CurrentPrice != nil {
		return formatIAPMoney(verification.CurrentPrice)
	}
	if verification.ScheduledPrice != nil {
		return strings.TrimSpace(formatIAPMoney(verification.ScheduledPrice) + " (effective " + verification.ScheduledStartDate + ")")
	}
	return ""
}

func isFutureSetupStartDate(startDate string, now time.Time) bool {
	startDate = strings.TrimSpace(startDate)
	if startDate == "" {
		return false
	}
	parsed, err := time.Parse(iapPricesDateLayout, startDate)
	if err != nil {
		return false
	}
	return dateOnlyUTC(parsed.UTC()).After(shared.PricingDate(now))
}

func findExistingIAPSetupProduct(ctx context.Context, client *asc.Client, appID, productID string) (asc.Resource[asc.InAppPurchaseV2Attributes], bool, error) {
	firstPage, err := client.GetInAppPurchasesV2(
		ctx,
		appID,
		asc.WithIAPProductIDs([]string{productID}),
		asc.WithIAPFields([]string{"name", "productId", "inAppPurchaseType", "familySharable", "reviewNote"}),
		asc.Limit[asc.IAPOption](200),
	)
	if err != nil {
		return asc.Resource[asc.InAppPurchaseV2Attributes]{}, false, err
	}

	var found asc.Resource[asc.InAppPurchaseV2Attributes]
	if err := asc.PaginateEach(
		ctx,
		firstPage,
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return client.GetInAppPurchasesV2(ctx, appID, asc.NextURL[asc.IAPOption](nextURL))
		},
		func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.InAppPurchasesV2Response)
			if !ok {
				return fmt.Errorf("unexpected in-app purchases pagination type %T", page)
			}
			for _, item := range resp.Data {
				if strings.TrimSpace(item.Attributes.ProductID) == productID && strings.TrimSpace(item.ID) != "" {
					found = item
					return errIAPSetupExistingResourceFound
				}
			}
			return nil
		},
	); err != nil && !errors.Is(err, errIAPSetupExistingResourceFound) {
		return asc.Resource[asc.InAppPurchaseV2Attributes]{}, false, err
	}
	return found, strings.TrimSpace(found.ID) != "", nil
}

func validateExistingIAPSetupProduct(iap asc.Resource[asc.InAppPurchaseV2Attributes], opts iapSetupOptions) error {
	id := strings.TrimSpace(iap.ID)
	attrs := iap.Attributes
	if attrs.InAppPurchaseType != opts.Type {
		return newIAPSetupConflictError("existing in-app purchase %q has type %s, not %s; the type cannot change, so choose a different product ID", id, attrs.InAppPurchaseType, opts.Type)
	}
	if strings.TrimSpace(attrs.Name) != opts.ReferenceName {
		return newIAPSetupConflictError("existing in-app purchase %q has a different reference name; update it with `asc iap update --id %s --ref-name` or choose a different product ID", id, id)
	}
	if opts.ReviewNote != "" && strings.TrimSpace(attrs.ReviewNote) != opts.ReviewNote {
		return newIAPSetupConflictError("existing in-app purchase %q has a different review note; update it with `asc iap update --id %s --review-note` or choose a different product ID", id, id)
	}
	if attrs.FamilySharable && opts.FamilySharableGiven && !opts.FamilySharable {
		return newIAPSetupConflictError("existing in-app purchase %q has Family Sharing enabled, which cannot be undone; leave out --family-sharable=false or choose a different product ID", id)
	}
	if !attrs.FamilySharable && opts.FamilySharable {
		return newIAPSetupConflictError("existing in-app purchase %q does not have Family Sharing enabled; enable it with `asc iap update --id %s --family-sharable` or choose a different product ID", id, id)
	}
	return nil
}

// reconcileExistingIAPSetup checks every requested resource of an existing
// in-app purchase before setup writes anything, returning the failed step and
// a conflict for the first one that differs.
func reconcileExistingIAPSetup(ctx context.Context, d *shared.Deps, client *asc.Client, iapID string, opts iapSetupOptions) (iapSetupExisting, string, error) {
	var existing iapSetupExisting
	versionID, err := findIAPVersionID(ctx, d, client, iapID)
	if err != nil {
		return existing, iapSetupStepCreateVersion, err
	}
	existing.VersionID = versionID

	if versionID != "" && (opts.Locale != "" || opts.DisplayName != "" || opts.Description != "") {
		locCtx, locCancel := d.Timeout(ctx)
		localization, found, err := findExistingIAPSetupLocalization(locCtx, client, versionID, opts.Locale)
		locCancel()
		if err != nil {
			return existing, iapSetupStepCreateLocalization, fmt.Errorf("find existing localization: %w", err)
		}
		if found {
			localizationID := strings.TrimSpace(localization.ID)
			if strings.TrimSpace(localization.Attributes.Name) != opts.DisplayName {
				return existing, iapSetupStepCreateLocalization, newIAPSetupConflictError("existing %s localization %q has a different display name; update it with `asc iap versions localizations update --localization-id %s --name` or choose a different locale", opts.Locale, localizationID, localizationID)
			}
			if opts.DescriptionGiven && strings.TrimSpace(localization.Attributes.Description) != opts.Description {
				return existing, iapSetupStepCreateLocalization, newIAPSetupConflictError("existing %s localization %q has a different description; update it with `asc iap versions localizations update --localization-id %s --description` or choose a different locale", opts.Locale, localizationID, localizationID)
			}
			existing.LocalizationID = localizationID
		}
	}

	if opts.hasPricing(opts.StartDate) {
		existing.PricePointID, err = resolveIAPSetupPricePoint(ctx, d, client, iapID, opts)
		if err != nil {
			return existing, iapSetupStepResolvePricePoint, err
		}
		scheduleCtx, scheduleCancel := d.Timeout(ctx)
		scheduleID, matches, err := findExistingIAPSetupPriceSchedule(scheduleCtx, client, iapID, existing.PricePointID, opts, d.Now(), false)
		scheduleCancel()
		if err != nil {
			return existing, iapSetupStepCreatePriceSchedule, fmt.Errorf("find existing price schedule: %w", err)
		}
		if scheduleID != "" && !matches {
			return existing, iapSetupStepCreatePriceSchedule, iapSetupPriceScheduleConflict(opts, iapID, d.Now())
		}
		existing.PriceScheduleID = scheduleID
	}

	if len(opts.Territories) > 0 {
		availabilityCtx, availabilityCancel := d.Timeout(ctx)
		availabilityID, matches, err := findExistingIAPSetupAvailability(availabilityCtx, client, iapID, opts)
		availabilityCancel()
		if err != nil {
			return existing, iapSetupStepSetAvailability, fmt.Errorf("find existing availability: %w", err)
		}
		if availabilityID != "" && !matches {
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
			return existing, iapSetupStepSetAvailability, newIAPSetupConflictError("existing in-app purchase %q already has availability that does not match the requested territories and available-in-new-territories setting; update it with `asc iap pricing availability set %s %s` or choose a different product ID", iapID, iapSetupSelectorArgs(opts.AppID, opts.ProductID), selection)
		}
		existing.AvailabilityID = availabilityID
	}

	if opts.ReviewScreenshot != nil {
		screenshotCtx, screenshotCancel := d.Timeout(ctx)
		screenshot, err := client.GetInAppPurchaseAppStoreReviewScreenshotForIAP(screenshotCtx, iapID, asc.WithIAPReviewScreenshotFields([]string{"fileName", "fileSize", "sourceFileChecksum", "uploadOperations", "assetDeliveryState"}))
		screenshotCancel()
		if err != nil && !asc.IsNotFound(err) {
			return existing, iapSetupStepUploadScreenshot, fmt.Errorf("find existing review screenshot: %w", err)
		}
		if err == nil && screenshot != nil && strings.TrimSpace(screenshot.Data.ID) != "" {
			existing.ScreenshotAction, err = classifyIAPSetupReviewScreenshot(screenshot, opts.ReviewScreenshot)
			if err != nil {
				return existing, iapSetupStepUploadScreenshot, err
			}
			existing.Screenshot = screenshot
		}
	}
	return existing, "", nil
}

// iapSetupSelectorArgs selects the in-app purchase in a suggested command.
// Without --app, the command looks in the ASC_APP_ID app. With it, a resource
// ID can match the product ID of another in-app purchase, so it names the
// product ID.
func iapSetupSelectorArgs(appID, productID string) string {
	return fmt.Sprintf("--app %s --iap-id %s", shared.ShellQuoteFlagValueOr(appID, "APP_ID"), shared.ShellQuoteFlagValueOr(productID, "PRODUCT_ID"))
}

// iapSetupPriceScheduleConflict names the command that replaces a price
// schedule. A single price applies at once, so a future start date needs a
// timeline that keeps the current price until then.
func iapSetupPriceScheduleConflict(opts iapSetupOptions, iapID string, now time.Time) error {
	price := "--price PRICE"
	if isFutureSetupStartDate(opts.StartDate, now) {
		price = fmt.Sprintf(`--prices "CURRENT_PRICE_POINT_ID::%[1]s,NEW_PRICE_POINT_ID:%[1]s"`, opts.StartDate)
	}
	selector := iapSetupSelectorArgs(opts.AppID, opts.ProductID)
	return newIAPSetupConflictError("existing in-app purchase %q already has a price schedule that does not match the requested price point, base territory, and start date; see its prices with `asc iap pricing schedules view %s --include manualPrices --manual-prices-limit 50 --price-fields startDate,endDate,inAppPurchasePricePoint,territory --output json`, then replace it with `asc iap pricing schedules create %s --base-territory TERRITORY %s`, which replaces the whole schedule and drops every price it does not list, or choose a different product ID", iapID, selector, selector, price)
}

func resolveIAPSetupPricePoint(ctx context.Context, d *shared.Deps, client *asc.Client, iapID string, opts iapSetupOptions) (string, error) {
	foreign, isForeign := shared.ForeignProductPricePoint(opts.PricePointID, iapID)
	if opts.PricePointID != "" && !isForeign {
		return opts.PricePointID, nil
	}
	pricePointCtx, pricePointCancel := d.Timeout(ctx)
	defer pricePointCancel()
	if !isForeign && opts.Tier == 0 {
		pricePointID, err := d.ResolveIAPPricePointByPrice(pricePointCtx, client, iapID, opts.BaseTerritory, opts.Price, opts.RefreshTierCache)
		if shared.IsValidationError(err) {
			err = withIAPSetupPricePointHint(err, opts.AppID, opts.ProductID, opts.BaseTerritory, opts.Price)
		}
		return pricePointID, err
	}
	tiers, err := d.ResolveIAPTiers(pricePointCtx, client, iapID, opts.BaseTerritory, opts.RefreshTierCache)
	if err != nil {
		return "", err
	}
	if isForeign {
		return shared.MatchForeignProductPricePoint(tiers, foreign, "in-app purchase", iapID, opts.BaseTerritory,
			fmt.Sprintf("List this in-app purchase's price points with asc iap pricing price-points list %s --territory %s.", iapSetupSelectorArgs(opts.AppID, opts.ProductID), opts.BaseTerritory),
			"List this in-app purchase's price points with asc iap pricing price-points list --app APP_ID --iap-id PRODUCT_ID --territory TERRITORY.",
		)
	}
	return shared.ResolvePricePointByTier(tiers, opts.Tier)
}

func withIAPSetupPricePointHint(err error, appID, productID, territory, price string) error {
	if err == nil {
		return nil
	}
	safeTerritory := shared.SanitizeTerminal(strings.TrimSpace(territory))
	listCmd := "asc iap pricing price-points list " + iapSetupSelectorArgs(appID, productID)
	if safeTerritory != "" {
		listCmd += " --territory " + safeTerritory
	}
	hint := fmt.Sprintf("List available price points with %s.", listCmd)
	var jsonHint shared.JSONHint = "List available price points with asc iap pricing price-points list --app APP_ID --iap-id PRODUCT_ID --territory TERRITORY."
	if parsed, parseErr := strconv.ParseFloat(strings.TrimSpace(price), 64); parseErr == nil && parsed == 0 {
		scope := "this territory"
		if safeTerritory != "" {
			scope = safeTerritory
		}
		hint = fmt.Sprintf("Apple may not offer a 0 price point for this in-app purchase in %s. List available price points with %s, or omit pricing flags to configure pricing later.", scope, listCmd)
		jsonHint = "Apple may not offer a 0 price point for this in-app purchase in this territory. List available price points with asc iap pricing price-points list --app APP_ID --iap-id PRODUCT_ID --territory TERRITORY, or omit pricing flags to configure pricing later."
	}
	return shared.WithRecoveryHints(err, hint, jsonHint)
}

func findExistingIAPSetupLocalization(ctx context.Context, client *asc.Client, versionID, locale string) (asc.Resource[asc.InAppPurchaseLocalizationAttributes], bool, error) {
	firstPage, err := client.GetInAppPurchaseVersionLocalizations(ctx, versionID, asc.Limit[asc.IAPVersionLocalizationsOption](200))
	if err != nil {
		return asc.Resource[asc.InAppPurchaseLocalizationAttributes]{}, false, err
	}
	var found asc.Resource[asc.InAppPurchaseLocalizationAttributes]
	if err := asc.PaginateEach(
		ctx,
		firstPage,
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return client.GetInAppPurchaseVersionLocalizations(ctx, versionID, asc.NextURL[asc.IAPVersionLocalizationsOption](nextURL))
		},
		func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.InAppPurchaseLocalizationsResponse)
			if !ok {
				return fmt.Errorf("unexpected in-app purchase localizations pagination type %T", page)
			}
			for _, item := range resp.Data {
				if strings.EqualFold(strings.TrimSpace(item.Attributes.Locale), locale) {
					found = item
					return errIAPSetupExistingResourceFound
				}
			}
			return nil
		},
	); err != nil && !errors.Is(err, errIAPSetupExistingResourceFound) {
		return asc.Resource[asc.InAppPurchaseLocalizationAttributes]{}, false, err
	}
	return found, strings.TrimSpace(found.ID) != "", nil
}

// findExistingIAPSetupPriceSchedule returns the existing schedule ID, or ""
// when the in-app purchase has no price schedule, and whether it has the
// requested base territory and a price at the requested point and start date.
func findExistingIAPSetupPriceSchedule(ctx context.Context, client *asc.Client, iapID, pricePointID string, opts iapSetupOptions, now time.Time, exact bool) (string, bool, error) {
	scheduleResp, err := client.GetInAppPurchasePriceSchedule(
		ctx,
		iapID,
		asc.WithIAPPriceScheduleInclude([]string{"baseTerritory", "manualPrices"}),
		asc.WithIAPPriceScheduleFields([]string{"baseTerritory", "manualPrices"}),
		asc.WithIAPPriceSchedulePriceFields([]string{"startDate", "endDate", "manual", "inAppPurchasePricePoint", "territory"}),
		asc.WithIAPPriceScheduleManualPricesLimit(maxIncludedScheduleLimit),
	)
	if err != nil {
		if asc.IsNotFound(err) {
			return "", false, nil
		}
		return "", false, err
	}
	scheduleID := strings.TrimSpace(scheduleResp.Data.ID)
	baseTerritory, _ := relationshipID(scheduleResp.Data.Relationships, "baseTerritory")
	baseTerritory = strings.ToUpper(strings.TrimSpace(baseTerritory))
	entries, unreadable, _, err := parseIAPPriceScheduleIncluded(scheduleResp.Included)
	if err == nil {
		err = unreadableIAPPricesError(unreadable)
	}
	if err != nil {
		return "", false, err
	}
	if scheduleID == "" || (baseTerritory == "" && len(entries) == 0) {
		return "", false, nil
	}
	if baseTerritory != opts.BaseTerritory {
		return scheduleID, false, nil
	}
	if len(entries) >= maxIncludedScheduleLimit {
		entries, unreadable, err = fetchAllSchedulePriceEntries(ctx, client, scheduleID, nil)
		if err == nil {
			err = unreadableIAPPricesError(unreadable)
		}
		if err != nil {
			return "", false, err
		}
	}
	if exact && (len(entries) != 1 || entries[0].EndDate != "") {
		return scheduleID, false, nil
	}
	wantPricePointID := shared.PricePointKey(pricePointID)
	for _, entry := range entries {
		startDate := strings.TrimSpace(entry.StartDate)
		// App Store Connect stores a start date of today as null.
		startMatches := startDate == opts.StartDate ||
			startDate == "" && entry.EndDate == "" && !isFutureSetupStartDate(opts.StartDate, now)
		if strings.ToUpper(strings.TrimSpace(entry.TerritoryID)) == opts.BaseTerritory &&
			shared.PricePointKey(entry.PricePointID) == wantPricePointID &&
			startMatches {
			return scheduleID, true, nil
		}
	}
	return scheduleID, false, nil
}

// findExistingIAPSetupAvailability returns the existing availability ID, or ""
// when none is set, and whether it has the requested new-territories setting
// and includes every requested territory.
func findExistingIAPSetupAvailability(ctx context.Context, client *asc.Client, iapID string, opts iapSetupOptions) (string, bool, error) {
	resp, err := client.GetInAppPurchaseAvailability(ctx, iapID)
	if err != nil {
		if asc.IsNotFound(err) {
			return "", false, nil
		}
		return "", false, err
	}
	availabilityID := strings.TrimSpace(resp.Data.ID)
	if availabilityID == "" {
		return "", false, nil
	}
	if opts.AvailableInNewGiven && resp.Data.Attributes.AvailableInNewTerritories != opts.AvailableInNewTerritories {
		return availabilityID, false, nil
	}
	actual, _, err := fetchIAPSetupAvailabilityTerritories(ctx, client, availabilityID)
	if err != nil {
		return "", false, err
	}
	for _, territory := range opts.Territories {
		if _, ok := actual[territory]; !ok {
			return availabilityID, false, nil
		}
	}
	return availabilityID, len(shared.StillAvailableExcluded(opts.ExcludedTerritories, actual)) == 0, nil
}

func classifyIAPSetupReviewScreenshot(resp *asc.InAppPurchaseAppStoreReviewScreenshotResponse, target *iapSetupReviewScreenshot) (iapSetupReviewScreenshotAction, error) {
	id := strings.TrimSpace(resp.Data.ID)
	attrs := resp.Data.Attributes
	state := ""
	if attrs.AssetDeliveryState != nil && attrs.AssetDeliveryState.State != nil {
		state = strings.ToUpper(strings.TrimSpace(*attrs.AssetDeliveryState.State))
	}
	remoteChecksum := strings.TrimSpace(attrs.SourceFileChecksum)
	sameChecksum := remoteChecksum != "" && strings.EqualFold(remoteChecksum, target.Checksum)
	switch {
	case state == "FAILED":
		return "", newIAPSetupConflictError("existing review screenshot %q failed delivery; delete it with `asc iap review-screenshots delete --screenshot-id %s --confirm` and run setup again", id, id)
	case state == "COMPLETE" && sameChecksum:
		return iapSetupReviewScreenshotSkip, nil
	case state == "COMPLETE":
		return "", newIAPSetupConflictError("existing review screenshot %q is complete with a different checksum and cannot be replaced by update; delete it with `asc iap review-screenshots delete --screenshot-id %s --confirm` and run setup again", id, id)
	case sameChecksum:
		return iapSetupReviewScreenshotPoll, nil
	case remoteChecksum == "" && attrs.FileName == target.FileName && attrs.FileSize == target.Size && len(attrs.UploadOperations) > 0:
		return iapSetupReviewScreenshotResume, nil
	}
	return "", newIAPSetupConflictError("existing review screenshot %q is a different upload; delete it with `asc iap review-screenshots delete --screenshot-id %s --confirm` and run setup again", id, id)
}
