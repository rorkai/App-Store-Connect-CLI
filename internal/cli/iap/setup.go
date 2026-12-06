package iap

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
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
	AppID            string
	Type             string
	ReferenceName    string
	ProductID        string
	FamilySharable   bool
	ReviewNote       string
	Locale           string
	DisplayName      string
	Description      string
	BaseTerritory    string
	PricePointID     string
	Tier             int
	Price            string
	StartDate        string
	RefreshTierCache bool
	NoVerify         bool

	Territories               []string
	AvailableInNewTerritories bool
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
	description := fs.String("description", "", "Description for the first localization")

	baseTerritory := fs.String("base-territory", "", "Base territory input for the initial price schedule (accepts alpha-2, alpha-3, or exact English country name)")
	pricePointID := fs.String("price-point-id", "", "Explicit price point ID for the initial price schedule")
	tier := fs.Int("tier", 0, "Pricing tier number for the initial price schedule")
	price := fs.String("price", "", "Customer price for the initial price schedule")
	startDate := fs.String("start-date", "", "Start date for the initial price schedule (YYYY-MM-DD)")
	refresh := fs.Bool("refresh", false, "Force refresh of the price-point tier cache when resolving --tier or --price")
	territories := fs.String("territories", "", "Availability territories to enable after creation (comma-separated; accepts alpha-2, alpha-3, or exact English country names)")
	availableInNewTerritories := fs.Bool("available-in-new-territories", false, "Include new territories automatically when creating availability")
	reviewScreenshot := fs.String("review-screenshot", "", "Path to the App Review screenshot for the in-app purchase")
	noVerify := fs.Bool("no-verify", false, "Skip post-create readback verification for faster execution")
	output := d.BindOutputFlags(fs)

	shared.HideFlagFromHelp(fs.Lookup("ref-name"))
	shared.HideFlagFromHelp(fs.Lookup("name"))

	return &ffcli.Command{
		Name:       "setup",
		ShortUsage: "asc iap setup [flags]",
		ShortHelp:  "Create an in-app purchase with optional pricing, availability, and review screenshot.",
		LongHelp: `Create a new in-app purchase and optionally bootstrap its price
schedule, availability, and App Review screenshot in one workflow.

The setup command is create-oriented: use it when you want a one-shot happy
path for a new IAP. Existing low-level commands remain available for partial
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
  asc iap setup --app "APP_ID" --type NON_CONSUMABLE --reference-name "Pro Lifetime" --product-id "com.example.lifetime" --review-note "Purchase from Settings > Upgrade"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RecoverBoolFlagTailArgs(fs, args, availableInNewTerritories); err != nil {
				return err
			}

			referenceNameValue, err := resolveIAPSetupAlias(*referenceName, *refNameAlias, "--reference-name", "--ref-name")
			if err != nil {
				return d.UsageError(err.Error())
			}
			displayNameValue, err := resolveIAPSetupAlias(*displayName, *nameAlias, "--display-name", "--name")
			if err != nil {
				return d.UsageError(err.Error())
			}
			baseTerritoryValue := strings.TrimSpace(*baseTerritory)
			if flagSet(fs, "base-territory") && baseTerritoryValue == "" {
				return d.UsageError("--base-territory cannot be empty")
			}
			if baseTerritoryValue != "" {
				baseTerritoryValue, err = ascterritory.Normalize(baseTerritoryValue)
				if err != nil {
					return d.UsageError(err.Error())
				}
			}

			territoryValues, err := shared.NormalizeASCTerritoryCSV(*territories)
			if err != nil {
				return d.UsageError(err.Error())
			}
			if flagSet(fs, "territories") && len(territoryValues) == 0 {
				return d.UsageError("--territories cannot be empty")
			}
			if *availableInNewTerritories && len(territoryValues) == 0 {
				return d.UsageError("--territories is required when --available-in-new-territories is provided")
			}

			opts := iapSetupOptions{
				AppID:            d.ResolveAppID(*appID),
				ReferenceName:    referenceNameValue,
				ProductID:        strings.TrimSpace(*productID),
				FamilySharable:   *familySharable,
				ReviewNote:       strings.TrimSpace(*reviewNote),
				Locale:           strings.TrimSpace(*locale),
				DisplayName:      displayNameValue,
				Description:      strings.TrimSpace(*description),
				BaseTerritory:    baseTerritoryValue,
				PricePointID:     strings.TrimSpace(*pricePointID),
				Tier:             *tier,
				Price:            strings.TrimSpace(*price),
				RefreshTierCache: *refresh,
				NoVerify:         *noVerify,

				Territories:               territoryValues,
				AvailableInNewTerritories: *availableInNewTerritories,
			}

			if opts.AppID == "" {
				return d.UsageError("--app is required (or set ASC_APP_ID)")
			}

			normalizedType, err := normalizeIAPType(*iapType)
			if err != nil {
				return d.UsageError(err.Error())
			}
			opts.Type = normalizedType

			if opts.ReferenceName == "" {
				return d.UsageError("--reference-name is required")
			}
			if opts.ProductID == "" {
				return d.UsageError("--product-id is required")
			}
			if flagSet(fs, "review-note") && opts.ReviewNote == "" {
				return d.UsageError("--review-note cannot be empty")
			}

			hasLocalization := opts.Locale != "" || opts.DisplayName != "" || opts.Description != "" ||
				flagSet(fs, "locale") || flagSet(fs, "display-name") || flagSet(fs, "name")
			if hasLocalization {
				if opts.Locale == "" {
					return d.UsageError("--locale is required when localization flags are provided")
				}
				if opts.DisplayName == "" {
					return d.UsageError("--display-name is required when localization flags are provided")
				}
			}

			if flagSet(fs, "price-point-id") && opts.PricePointID == "" {
				return d.UsageError("--price-point-id cannot be empty")
			}
			if flagSet(fs, "price") && opts.Price == "" {
				return d.UsageError("--price cannot be empty")
			}
			if err := shared.ValidateFinitePriceFlag("--price", opts.Price); err != nil {
				return d.UsageError(err.Error())
			}
			if flagSet(fs, "tier") && opts.Tier <= 0 {
				return d.UsageError("--tier must be a positive integer")
			}

			hasPricing := opts.hasPricing(*startDate)
			if hasPricing {
				if opts.BaseTerritory == "" {
					return d.UsageError("--base-territory is required when pricing flags are provided")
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
					return d.UsageError("one of --price-point-id, --tier, or --price is required when pricing flags are provided")
				}
				if selectorCount > 1 {
					return d.UsageError("--price-point-id, --tier, and --price are mutually exclusive")
				}
			}

			if strings.TrimSpace(*startDate) != "" {
				normalizedStartDate, err := normalizeIAPDate(*startDate, "--start-date")
				if err != nil {
					return d.UsageError(err.Error())
				}
				opts.StartDate = normalizedStartDate
			}

			reviewScreenshotPath := strings.TrimSpace(*reviewScreenshot)
			if flagSet(fs, "review-screenshot") && reviewScreenshotPath == "" {
				return d.UsageError("--review-screenshot cannot be empty")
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
		result.Status = "error"
		result.Error = err.Error()
		result.FailedStep = iapSetupStepCreateIAP
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:    iapSetupStepCreateIAP,
			Status:  "failed",
			Message: err.Error(),
		})
		return result, fmt.Errorf("iap setup: failed to create iap: %w", err)
	}

	result.IAPID = strings.TrimSpace(iapResp.Data.ID)
	result.Steps = append(result.Steps, iapSetupStepResult{
		Name:   iapSetupStepCreateIAP,
		Status: "completed",
		ID:     result.IAPID,
	})

	versionID, err := resolveIAPImportVersionID(ctx, d, client, result.IAPID)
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
		resolvedPricePointID := opts.PricePointID
		if resolvedPricePointID != "" {
			result.Steps = append(result.Steps, iapSetupStepResult{
				Name:    iapSetupStepResolvePricePoint,
				Status:  "completed",
				ID:      resolvedPricePointID,
				Message: "used explicit price point id",
			})
		} else {
			pricePointCtx, pricePointCancel := d.Timeout(ctx)
			tiers, err := d.ResolveIAPTiers(pricePointCtx, client, result.IAPID, opts.BaseTerritory, opts.RefreshTierCache)
			pricePointCancel()
			if err != nil {
				result.Status = "error"
				result.Error = err.Error()
				result.FailedStep = iapSetupStepResolvePricePoint
				result.Steps = append(result.Steps, iapSetupStepResult{
					Name:    iapSetupStepResolvePricePoint,
					Status:  "failed",
					Message: err.Error(),
				})
				return result, fmt.Errorf("iap setup: resolve price point: %w", err)
			}
			if opts.Tier > 0 {
				resolvedPricePointID, err = shared.ResolvePricePointByTier(tiers, opts.Tier)
			} else {
				resolvedPricePointID, err = shared.ResolvePricePointByPrice(tiers, opts.Price)
			}
			if err != nil {
				result.Status = "error"
				result.Error = err.Error()
				result.FailedStep = iapSetupStepResolvePricePoint
				result.Steps = append(result.Steps, iapSetupStepResult{
					Name:    iapSetupStepResolvePricePoint,
					Status:  "failed",
					Message: err.Error(),
				})
				return result, fmt.Errorf("iap setup: resolve price point: %w", err)
			}
			result.Steps = append(result.Steps, iapSetupStepResult{
				Name:   iapSetupStepResolvePricePoint,
				Status: "completed",
				ID:     resolvedPricePointID,
			})
		}
		result.ResolvedPricePointID = strings.TrimSpace(resolvedPricePointID)

		priceScheduleCtx, priceScheduleCancel := d.Timeout(ctx)
		priceScheduleResp, err := client.CreateInAppPurchasePriceSchedule(priceScheduleCtx, result.IAPID, asc.InAppPurchasePriceScheduleCreateAttributes{
			BaseTerritoryID: opts.BaseTerritory,
			Prices: []asc.InAppPurchasePriceSchedulePrice{
				{
					PricePointID: result.ResolvedPricePointID,
					StartDate:    opts.StartDate,
				},
			},
		})
		priceScheduleCancel()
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

		result.PriceScheduleID = strings.TrimSpace(priceScheduleResp.Data.ID)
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
	} else {
		availabilityCtx, availabilityCancel := d.Timeout(ctx)
		availabilityResp, err := client.CreateInAppPurchaseAvailability(availabilityCtx, result.IAPID, opts.AvailableInNewTerritories, opts.Territories)
		availabilityCancel()
		if err != nil {
			return failIAPSetupStep(result, iapSetupStepSetAvailability, err, "failed to set availability")
		}
		result.AvailabilityID = strings.TrimSpace(availabilityResp.Data.ID)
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
		screenshotID, err := uploadIAPReviewScreenshotSnapshot(ctx, d, client, result.IAPID, screenshot.FileName, screenshot.Snapshot, screenshot.Size, screenshot.Checksum)
		result.ReviewScreenshotID = screenshotID
		if err != nil {
			return failIAPSetupStep(result, iapSetupStepUploadScreenshot, err, "failed to upload review screenshot")
		}
		result.Steps = append(result.Steps, iapSetupStepResult{
			Name:   iapSetupStepUploadScreenshot,
			Status: "completed",
			ID:     result.ReviewScreenshotID,
		})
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
	if iapResp.Data.Attributes.Name != opts.ReferenceName {
		verification.Status = "failed"
		return verification, iapSetupStepResult{
			Name:    iapSetupStepVerifyState,
			Status:  "failed",
			Message: fmt.Sprintf("reference name mismatch: got %q", iapResp.Data.Attributes.Name),
		}, fmt.Errorf("reference name mismatch: got %q want %q", iapResp.Data.Attributes.Name, opts.ReferenceName)
	}
	if iapResp.Data.Attributes.ProductID != opts.ProductID {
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
	} else if opts.ReviewNote != "" && iapResp.Data.Attributes.ReviewNote != opts.ReviewNote {
		unconfirmedAttribute = "review note"
	}
	if unconfirmedAttribute != "" {
		verification.Status = "failed"
		err := fmt.Errorf("readback did not confirm requested %s after creation. Inspect the returned iapId with asc iap get and repair with asc iap update", unconfirmedAttribute)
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
			if item.Attributes.Locale == opts.Locale && item.Attributes.Name == opts.DisplayName && item.Attributes.Description == opts.Description {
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
		expectedVerificationPrice, err := resolveExpectedIAPSetupVerificationPrice(pricePointCtx, d, client, result.IAPID, opts)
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
		if availabilityResp.Data.Attributes.AvailableInNewTerritories != opts.AvailableInNewTerritories {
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
	file, info, err := openImageFile(path)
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

	entries, territoryCurrencies, err := parseIAPPriceScheduleIncluded(scheduleResp.Included)
	if err != nil {
		return nil, "", fmt.Errorf("parse price schedule for verification: %w", err)
	}
	if scheduleEntriesRequireFullFetch(entries) {
		entries, err = fetchAllSchedulePriceEntries(ctx, client, scheduleResp.Data.ID)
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

func resolveExpectedIAPSetupVerificationPrice(ctx context.Context, d *shared.Deps, client *asc.Client, iapID string, opts iapSetupOptions) (string, error) {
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
		if strings.TrimSpace(tier.PricePointID) == strings.TrimSpace(opts.PricePointID) {
			return strings.TrimSpace(tier.CustomerPrice), nil
		}
	}

	return "", fmt.Errorf("price point %q not found in %s during verification", opts.PricePointID, opts.BaseTerritory)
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
