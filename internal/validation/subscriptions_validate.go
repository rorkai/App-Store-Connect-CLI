package validation

import (
	"fmt"
	"strings"
)

// Subscription represents an auto-renewable subscription for review-readiness validation.
type Subscription struct {
	ID                                  string
	Name                                string
	ProductID                           string
	State                               string
	GroupID                             string
	GroupName                           string
	HasImage                            bool
	ImageCheckSkipped                   bool
	ImageCheckSkipReason                string
	ImageChecksums                      []string
	ReviewScreenshotID                  string
	ReviewScreenshotAssetDeliveryState  string
	ReviewScreenshotAssetDeliveryErrors []string
	ReviewScreenshotCheckSkipped        bool
	ReviewScreenshotCheckReason         string
	AvailabilityID                      string
	AvailabilityTerritories             []string
	AvailabilityCheckSkipped            bool
	AvailabilityCheckSkipReason         string
	AvailabilityInNewTerritories        *bool
	SubscriptionPeriod                  string
	PlanAvailabilities                  []SubscriptionPlanAvailabilityInfo
	PlanAvailabilityCheckSkipped        bool
	PlanAvailabilityCheckReason         string

	// Deep diagnostics (populated when State is MISSING_METADATA).
	Localizations                 []SubscriptionLocalizationInfo
	LocalizationCheckSkipped      bool
	LocalizationCheckSkipReason   string
	GroupLocalizations            []SubscriptionGroupLocalizationInfo
	GroupLocalizationCheckSkipped bool
	GroupLocalizationCheckReason  string
	PriceCount                    int
	PriceTerritories              []string
	PriceCheckSkipped             bool
	PriceCheckSkipReason          string
	IntroductoryOfferCount        int
	IntroductoryOfferCheckSkipped bool
	IntroductoryOfferCheckReason  string
	PromotionalOfferCount         int
	PromotionalOfferCheckSkipped  bool
	PromotionalOfferCheckReason   string
	WinBackOfferCount             int
	WinBackOfferCheckSkipped      bool
	WinBackOfferCheckReason       string
}

// SubscriptionPlanAvailabilityInfo holds one billing plan's territory availability.
type SubscriptionPlanAvailabilityInfo struct {
	ID                        string
	PlanType                  string
	AvailableInNewTerritories *bool
	Territories               []string
}

// SubscriptionLocalizationInfo holds per-locale metadata for a subscription.
type SubscriptionLocalizationInfo struct {
	Locale      string
	Name        string
	Description string
}

// SubscriptionGroupLocalizationInfo holds per-locale metadata for a subscription group.
type SubscriptionGroupLocalizationInfo struct {
	Locale string
	Name   string
}

// SubscriptionsInput collects subscription validation inputs.
type SubscriptionsInput struct {
	AppID                             string
	Subscriptions                     []Subscription
	AvailableTerritories              int
	AppAvailableTerritories           []string
	AppAvailabilityCoverageSkipReason string
	PricingTerritories                []string
	PricingTerritoryCount             int
	PricingCoverageSkipReason         string
	AppBuildCount                     int
	BuildCheckSkipped                 bool
	BuildCheckSkipReason              string
}

// SubscriptionsReport is the top-level validate subscriptions output.
type SubscriptionsReport struct {
	AppID             string                    `json:"appId"`
	SubscriptionCount int                       `json:"subscriptionCount,omitempty"`
	Valid             bool                      `json:"valid"`
	Summary           Summary                   `json:"summary"`
	Checks            []CheckResult             `json:"checks"`
	Diagnostics       []SubscriptionDiagnostics `json:"diagnostics,omitempty"`
	Strict            bool                      `json:"strict,omitempty"`
}

// ValidateSubscriptions validates subscription review readiness and returns a report.
func ValidateSubscriptions(input SubscriptionsInput, strict bool) SubscriptionsReport {
	pricingTerritoryCount := input.PricingTerritoryCount
	pricingTerritories := input.PricingTerritories
	// Preserve programmatic callers compiled before pricing-territory discovery
	// was added; the CLI always supplies the canonical pricing universe.
	if pricingTerritoryCount == 0 && len(pricingTerritories) == 0 {
		pricingTerritoryCount = input.AvailableTerritories
		pricingTerritories = input.AppAvailableTerritories
	}
	if input.PricingCoverageSkipReason != "" {
		pricingTerritoryCount = 0
		pricingTerritories = nil
	}

	checks := make([]CheckResult, 0)
	checks = append(checks, subscriptionImageChecks(input.Subscriptions)...)
	checks = append(checks, subscriptionReviewReadinessChecks(input.Subscriptions)...)
	checks = append(checks, subscriptionPricingVerificationChecks(input.Subscriptions)...)
	checks = append(checks, subscriptionPricingCoverageSkipChecks(input.AppID, input.PricingCoverageSkipReason)...)
	checks = append(checks, subscriptionMetadataDiagnostics(input.Subscriptions)...)
	checks = append(checks, subscriptionPricingCoverageChecks(input.Subscriptions, pricingTerritoryCount, pricingTerritories)...)
	diagnostics := buildSubscriptionDiagnostics(input)
	summary := summarize(checks, strict)

	return SubscriptionsReport{
		AppID:             strings.TrimSpace(input.AppID),
		SubscriptionCount: len(input.Subscriptions),
		Valid:             summary.Blocking == 0,
		Summary:           summary,
		Checks:            checks,
		Diagnostics:       diagnostics,
		Strict:            strict,
	}
}

func subscriptionFetchChecks(reason string) []CheckResult {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil
	}

	return []CheckResult{{
		ID:          "subscriptions.readiness.unverified",
		Severity:    SeverityInfo,
		Field:       "subscriptions",
		Message:     "Could not verify subscription readiness for this app",
		Remediation: reason,
	}}
}

func subscriptionImageChecks(subs []Subscription) []CheckResult {
	var checks []CheckResult
	for _, sub := range subs {
		if isRemovedMonetizationState(sub.State) {
			continue
		}
		label := formatSubscriptionLabel(sub)
		if sub.ImageCheckSkipped {
			remediation := strings.TrimSpace(sub.ImageCheckSkipReason)
			if remediation == "" {
				remediation = "Review this subscription's promotional image in App Store Connect; validation could not verify image presence automatically"
			}
			checks = append(checks, CheckResult{
				ID:           "subscriptions.images.unverified",
				Severity:     SeverityInfo,
				Field:        "images",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(sub.ID),
				Message:      fmt.Sprintf("Could not verify whether %s has a subscription promotional image", label),
				Remediation:  remediation,
			})
			continue
		}
		if sub.HasImage {
			continue
		}

		checks = append(checks, CheckResult{
			ID:           "subscriptions.images.recommended",
			Severity:     SeverityWarning,
			Field:        "images",
			ResourceType: "subscription",
			ResourceID:   strings.TrimSpace(sub.ID),
			Message:      fmt.Sprintf("%s has no subscription promotional image", label),
			Remediation:  "Upload a unique promotional image if you plan to promote this subscription on the App Store, support offer-code redemption pages, or run win-back offers; the App Review screenshot is separate and review-only",
		})
	}

	return append(checks, subscriptionDuplicateImageChecks(subs)...)
}

// subscriptionDuplicateImageChecks flags subscriptions whose promotional images
// are the same file. Apple requires a unique image for each promoted In-App
// Purchase, and App Review rejects identical ones under Guideline 2.3.2.
func subscriptionDuplicateImageChecks(subs []Subscription) []CheckResult {
	indexesByChecksum := make(map[string][]int)
	var checksums []string
	for index, sub := range subs {
		if isRemovedMonetizationState(sub.State) || sub.ImageCheckSkipped {
			continue
		}
		seen := make(map[string]struct{}, len(sub.ImageChecksums))
		for _, checksum := range sub.ImageChecksums {
			checksum = strings.ToLower(strings.TrimSpace(checksum))
			if checksum == "" {
				continue
			}
			if _, ok := seen[checksum]; ok {
				continue
			}
			seen[checksum] = struct{}{}
			if _, ok := indexesByChecksum[checksum]; !ok {
				checksums = append(checksums, checksum)
			}
			indexesByChecksum[checksum] = append(indexesByChecksum[checksum], index)
		}
	}

	var checks []CheckResult
	for _, checksum := range checksums {
		indexes := indexesByChecksum[checksum]
		if len(indexes) < 2 {
			continue
		}
		for _, index := range indexes {
			others := make([]string, 0, len(indexes)-1)
			for _, other := range indexes {
				if other != index {
					others = append(others, formatSubscriptionLabel(subs[other]))
				}
			}
			checks = append(checks, CheckResult{
				ID:           "subscriptions.images.duplicate",
				Severity:     SeverityWarning,
				Field:        "images",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(subs[index].ID),
				Message:      fmt.Sprintf("%s has the same promotional image as %s", formatSubscriptionLabel(subs[index]), strings.Join(others, ", ")),
				Remediation:  "Give each subscription its own promotional image; Apple requires a unique image for each promoted In-App Purchase, and App Review rejects identical images under Guideline 2.3.2",
			})
		}
	}
	return checks
}

func subscriptionReviewReadinessChecks(subs []Subscription) []CheckResult {
	// These checks are warnings by default. Many apps have subscriptions that
	// aren't relevant to a given release. Use --strict to gate in CI.
	okStates := map[string]struct{}{
		"APPROVED":                {},
		"WAITING_FOR_REVIEW":      {},
		"IN_REVIEW":               {},
		"PENDING_BINARY_APPROVAL": {},
	}
	var checks []CheckResult
	for _, sub := range subs {
		state := normalizeMonetizationState(sub.State)
		if state == "" {
			continue
		}
		if _, ok := okStates[state]; ok {
			continue
		}
		if isRemovedMonetizationState(state) {
			continue
		}

		label := formatSubscriptionLabel(sub)
		message := fmt.Sprintf("%s is %s", label, state)
		remediation := remediationForSubscriptionState(state)

		checks = append(checks, CheckResult{
			ID:           "subscriptions.review_readiness.needs_attention",
			Severity:     SeverityWarning,
			Field:        "state",
			ResourceType: "subscription",
			ResourceID:   strings.TrimSpace(sub.ID),
			Message:      message,
			Remediation:  remediation,
			Resolution:   resolutionForSubscriptionState(state, sub.ID),
		})
	}

	return checks
}

func formatSubscriptionLabel(sub Subscription) string {
	name := strings.TrimSpace(sub.Name)
	productID := strings.TrimSpace(sub.ProductID)

	switch {
	case name != "" && productID != "":
		return fmt.Sprintf("Subscription %q (%s)", name, productID)
	case name != "":
		return fmt.Sprintf("Subscription %q", name)
	case productID != "":
		return fmt.Sprintf("Subscription %s", productID)
	default:
		return "Subscription"
	}
}

func remediationForSubscriptionState(state string) string {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "MISSING_METADATA":
		return "See diagnostic checks below for specific missing items (group localizations, subscription localizations, pricing); fix all issues then re-validate"
	case "READY_TO_SUBMIT":
		return "Nothing is missing. Add this subscription's version to the app's review submission (the one that holds the app version, for a first subscription) with the resolution commands. App Store Connect's web review listing, used by `asc web review subscriptions`, can still report MISSING_METADATA for a subscription the API reports READY_TO_SUBMIT; that state does not change by waiting"
	case "DEVELOPER_ACTION_NEEDED":
		return "Resolve developer action required issues for this subscription in App Store Connect"
	case "REJECTED":
		return "Address the rejection feedback for this subscription and resubmit in App Store Connect"
	default:
		return "Review this subscription in App Store Connect and submit it for review if needed"
	}
}

// resolutionForSubscriptionState returns the commands that send a complete
// subscription to App Review as a subscriptionVersions review item.
func resolutionForSubscriptionState(state, subscriptionID string) *Resolution {
	if strings.ToUpper(strings.TrimSpace(state)) != "READY_TO_SUBMIT" {
		return nil
	}
	return &Resolution{
		Fixability: FixabilityAPIFixable,
		Commands: []string{
			fmt.Sprintf("asc subscriptions versions list --subscription-id %q", fallbackString(strings.TrimSpace(subscriptionID), "SUB_ID")),
			`asc review items add --submission "SUBMISSION_ID" --item-type subscriptionVersions --item-id "VERSION_ID"`,
		},
		NeedsUserInput: true,
	}
}

func subscriptionPricingVerificationChecks(subs []Subscription) []CheckResult {
	var checks []CheckResult
	for _, sub := range subs {
		state := normalizeMonetizationState(sub.State)
		if state == "MISSING_METADATA" || isRemovedMonetizationState(state) {
			continue
		}
		if !sub.PriceCheckSkipped {
			continue
		}

		label := formatSubscriptionLabel(sub)
		remediation := strings.TrimSpace(sub.PriceCheckSkipReason)
		if remediation == "" {
			remediation = "Review this subscription's pricing in App Store Connect; validation could not verify it automatically"
		}
		checks = append(checks, CheckResult{
			ID:           "subscriptions.pricing.unverified",
			Severity:     SeverityInfo,
			Field:        "pricing",
			ResourceType: "subscription",
			ResourceID:   strings.TrimSpace(sub.ID),
			Message:      fmt.Sprintf("Could not verify whether %s has territory prices configured", label),
			Remediation:  remediation,
		})
	}

	return checks
}

func subscriptionPricingCoverageSkipChecks(appID, reason string) []CheckResult {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil
	}

	return []CheckResult{{
		ID:           "subscriptions.pricing_coverage.unverified",
		Severity:     SeverityInfo,
		Field:        "pricing",
		ResourceType: "app",
		ResourceID:   strings.TrimSpace(appID),
		Message:      "Could not verify the complete subscription price matrix against App Store pricing territories",
		Remediation:  reason,
	}}
}

// subscriptionPricingCoverageChecks warns when a subscription does not have the
// complete pricing matrix returned by App Store Connect. Sale availability is an
// independent subset and must not narrow this check.
func subscriptionPricingCoverageChecks(subs []Subscription, availableTerritories int, pricingTerritories []string) []CheckResult {
	pricingTerritories = sortedUniqueNonEmpty(pricingTerritories)
	if len(pricingTerritories) == 0 && availableTerritories <= 0 {
		return nil
	}
	if len(pricingTerritories) > 0 {
		availableTerritories = len(pricingTerritories)
	}

	var checks []CheckResult
	for _, sub := range subs {
		state := normalizeMonetizationState(sub.State)
		if isRemovedMonetizationState(state) {
			continue
		}
		if sub.PriceCheckSkipped || sub.PriceCount == 0 {
			continue
		}

		label := formatSubscriptionLabel(sub)
		priceTerritories := sortedUniqueNonEmpty(sub.PriceTerritories)
		if len(pricingTerritories) > 0 && len(priceTerritories) > 0 {
			missing := missingValues(pricingTerritories, priceTerritories)
			if len(missing) == 0 {
				continue
			}
			checks = append(checks, CheckResult{
				ID:           "subscriptions.pricing.partial_territory_coverage",
				Severity:     SeverityWarning,
				Field:        "pricing",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(sub.ID),
				Message:      fmt.Sprintf("%s has pricing for %d of %d App Store pricing territories; missing: %s", label, len(priceTerritories), len(pricingTerritories), strings.Join(missing, ",")),
				Remediation:  "Materialize the complete App Store pricing matrix using `asc subscriptions setup --repair` or `asc subscriptions pricing equalize`; missing pricing territories can leave Apple reporting MISSING_METADATA",
			})
			continue
		}
		if sub.PriceCount >= availableTerritories {
			continue
		}
		checks = append(checks, CheckResult{
			ID:           "subscriptions.pricing.partial_territory_coverage",
			Severity:     SeverityWarning,
			Field:        "pricing",
			ResourceType: "subscription",
			ResourceID:   strings.TrimSpace(sub.ID),
			Message:      fmt.Sprintf("%s has pricing for %d of %d App Store pricing territories", label, sub.PriceCount, availableTerritories),
			Remediation:  "Materialize the complete App Store pricing matrix using `asc subscriptions setup --repair` or `asc subscriptions pricing equalize`; missing pricing territories can leave Apple reporting MISSING_METADATA",
		})
	}

	return checks
}

// subscriptionMetadataDiagnostics produces specific diagnostic checks for subscriptions
// in MISSING_METADATA state, identifying exactly what's missing.
func subscriptionMetadataDiagnostics(subs []Subscription) []CheckResult {
	var checks []CheckResult

	// Track groups we've already checked to avoid duplicate group localization warnings.
	checkedGroups := make(map[string]bool)

	for _, sub := range subs {
		state := strings.ToUpper(strings.TrimSpace(sub.State))
		if state != "MISSING_METADATA" {
			continue
		}

		label := formatSubscriptionLabel(sub)

		// Check group localizations (only once per group).
		groupID := strings.TrimSpace(sub.GroupID)
		if groupID != "" && !checkedGroups[groupID] {
			checkedGroups[groupID] = true
			groupLabel := groupID
			if strings.TrimSpace(sub.GroupName) != "" {
				groupLabel = fmt.Sprintf("%q (%s)", sub.GroupName, groupID)
			}
			if sub.GroupLocalizationCheckSkipped {
				remediation := strings.TrimSpace(sub.GroupLocalizationCheckReason)
				if remediation == "" {
					remediation = "Review this subscription group's localizations in App Store Connect; validation could not verify them automatically"
				}
				checks = append(checks, CheckResult{
					ID:           "subscriptions.diagnostics.group_localization_unverified",
					Severity:     SeverityInfo,
					Field:        "groupLocalizations",
					ResourceType: "subscriptionGroup",
					ResourceID:   groupID,
					Message:      fmt.Sprintf("Could not verify whether subscription group %s has localizations", groupLabel),
					Remediation:  remediation,
				})
			} else if len(sub.GroupLocalizations) == 0 {
				checks = append(checks, CheckResult{
					ID:           "subscriptions.diagnostics.group_localization_missing",
					Severity:     SeverityWarning,
					Field:        "groupLocalizations",
					ResourceType: "subscriptionGroup",
					ResourceID:   groupID,
					Message:      fmt.Sprintf("Subscription group %s has no localizations", groupLabel),
					Remediation:  fmt.Sprintf("Create the localization in App Store Connect, or resolve the subscription group version with `asc subscriptions groups versions list --group-id %[1]q` (creating one with `asc subscriptions groups versions create --group-id %[1]q` if none exists) and run `asc subscriptions groups versions localizations create --version-id \"VERSION_ID\" --locale \"en-US\" --name \"GROUP_NAME\"`; this is a common cause of MISSING_METADATA", fallbackString(groupID, "GROUP_ID")),
				})
			} else {
				for _, loc := range sub.GroupLocalizations {
					locale := strings.TrimSpace(loc.Locale)
					if locale == "" {
						locale = "(unknown locale)"
					}
					if strings.TrimSpace(loc.Name) == "" {
						checks = append(checks, CheckResult{
							ID:           "subscriptions.diagnostics.group_localization_name_empty",
							Severity:     SeverityWarning,
							Field:        "groupLocalizations",
							ResourceType: "subscriptionGroup",
							ResourceID:   groupID,
							Locale:       locale,
							Message:      fmt.Sprintf("Subscription group %s localization for %s has an empty display name", groupLabel, locale),
							Remediation:  "Set a display name for this group localization",
						})
					}
				}
			}
		}

		// Check subscription localizations.
		if sub.LocalizationCheckSkipped {
			remediation := strings.TrimSpace(sub.LocalizationCheckSkipReason)
			if remediation == "" {
				remediation = "Review this subscription's localizations in App Store Connect; validation could not verify them automatically"
			}
			checks = append(checks, CheckResult{
				ID:           "subscriptions.diagnostics.localization_unverified",
				Severity:     SeverityInfo,
				Field:        "localizations",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(sub.ID),
				Message:      fmt.Sprintf("Could not verify whether %s has localizations", label),
				Remediation:  remediation,
			})
		} else if len(sub.Localizations) == 0 {
			checks = append(checks, CheckResult{
				ID:           "subscriptions.diagnostics.localization_missing",
				Severity:     SeverityWarning,
				Field:        "localizations",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(sub.ID),
				Message:      fmt.Sprintf("%s has no localizations (display name and description)", label),
				Remediation:  fmt.Sprintf("Create the localization in App Store Connect, or resolve the subscription version with `asc subscriptions versions list --subscription-id %[1]q` (creating one with `asc subscriptions versions create --subscription-id %[1]q` if none exists) and run `asc subscriptions versions localizations create --version-id \"VERSION_ID\" --locale \"en-US\" --name \"DISPLAY_NAME\" --description \"DESCRIPTION\"`", fallbackString(strings.TrimSpace(sub.ID), "SUB_ID")),
			})
		} else {
			for _, loc := range sub.Localizations {
				var missing []string
				locale := strings.TrimSpace(loc.Locale)
				if locale == "" {
					locale = "(unknown locale)"
				}
				if strings.TrimSpace(loc.Name) == "" {
					missing = append(missing, "display name")
				}
				if strings.TrimSpace(loc.Description) == "" {
					missing = append(missing, "description")
				}
				if len(missing) > 0 {
					checks = append(checks, CheckResult{
						ID:           "subscriptions.diagnostics.localization_incomplete",
						Severity:     SeverityWarning,
						Field:        "localizations",
						ResourceType: "subscription",
						ResourceID:   strings.TrimSpace(sub.ID),
						Locale:       locale,
						Message:      fmt.Sprintf("%s localization for %s is missing: %s", label, locale, strings.Join(missing, ", ")),
						Remediation:  "Complete the missing fields for this subscription localization",
					})
				}
			}
		}

		// Check the App Review screenshot and its asset delivery state.
		reviewScreenshotState := strings.ToUpper(strings.TrimSpace(sub.ReviewScreenshotAssetDeliveryState))
		if sub.ReviewScreenshotCheckSkipped {
			remediation := strings.TrimSpace(sub.ReviewScreenshotCheckReason)
			if remediation == "" {
				remediation = "Review this subscription's App Review screenshot in App Store Connect; validation could not verify it automatically"
			}
			checks = append(checks, CheckResult{
				ID:           "subscriptions.diagnostics.review_screenshot_unverified",
				Severity:     SeverityInfo,
				Field:        "reviewScreenshot",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(sub.ID),
				Message:      fmt.Sprintf("Could not verify whether %s has an App Review screenshot", label),
				Remediation:  remediation,
			})
		} else if strings.TrimSpace(sub.ReviewScreenshotID) == "" {
			checks = append(checks, CheckResult{
				ID:           "subscriptions.diagnostics.review_screenshot_missing",
				Severity:     SeverityWarning,
				Field:        "reviewScreenshot",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(sub.ID),
				Message:      fmt.Sprintf("%s has no App Review screenshot", label),
				Remediation:  "Upload a subscription App Review screenshot via `asc subscriptions review screenshots create`",
			})
		} else if reviewScreenshotState == "FAILED" {
			checks = append(checks, CheckResult{
				ID:           "subscriptions.diagnostics.review_screenshot_failed",
				Severity:     SeverityWarning,
				Field:        "reviewScreenshot",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(sub.ID),
				Message:      fmt.Sprintf("%s App Review screenshot failed asset delivery", label),
				Remediation:  reviewScreenshotFailedRemediation(sub),
			})
		} else if reviewScreenshotState != "COMPLETE" {
			checks = append(checks, CheckResult{
				ID:           "subscriptions.diagnostics.review_screenshot_unverified",
				Severity:     SeverityInfo,
				Field:        "reviewScreenshot",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(sub.ID),
				Message:      fmt.Sprintf("Could not verify whether %s has a completed App Review screenshot", label),
				Remediation:  reviewScreenshotDeliveryRemediation(reviewScreenshotState),
			})
		}

		if sub.AvailabilityCheckSkipped {
			remediation := strings.TrimSpace(sub.AvailabilityCheckSkipReason)
			if remediation == "" {
				remediation = "Review this subscription's availability in App Store Connect; validation could not verify it automatically"
			}
			checks = append(checks, CheckResult{
				ID:           "subscriptions.diagnostics.availability_unverified",
				Severity:     SeverityInfo,
				Field:        "subscriptionAvailability",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(sub.ID),
				Message:      fmt.Sprintf("Could not verify whether %s has subscription availability configured", label),
				Remediation:  remediation,
			})
		} else if strings.TrimSpace(sub.AvailabilityID) == "" {
			checks = append(checks, CheckResult{
				ID:           "subscriptions.diagnostics.availability_missing",
				Severity:     SeverityWarning,
				Field:        "subscriptionAvailability",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(sub.ID),
				Message:      fmt.Sprintf("%s has no subscription availability configured", label),
				Remediation:  "Configure subscription availability via `asc subscriptions pricing availability edit`",
			})
		} else if len(sortedUniqueNonEmpty(sub.AvailabilityTerritories)) == 0 {
			checks = append(checks, CheckResult{
				ID:           "subscriptions.diagnostics.availability_territories_missing",
				Severity:     SeverityWarning,
				Field:        "subscriptionAvailability",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(sub.ID),
				Message:      fmt.Sprintf("%s has subscription availability configured but no available territories", label),
				Remediation:  "Enable at least one subscription availability territory via `asc subscriptions pricing availability edit`",
			})
		}

		planAnalysis := analyzeSubscriptionPlanAvailability(sub)
		switch {
		case planAnalysis.unverified:
			checks = append(checks, CheckResult{
				ID: "subscriptions.diagnostics.plan_availability_unverified", Severity: SeverityInfo,
				Field: "planAvailabilities", ResourceType: "subscription", ResourceID: strings.TrimSpace(sub.ID),
				Message:     fmt.Sprintf("Could not verify %s billing-plan availability", label),
				Remediation: fallbackString(sub.PlanAvailabilityCheckReason, "Review billing-plan availability in App Store Connect"),
			})
		case planAnalysis.duplicateTypes:
			checks = append(checks, CheckResult{
				ID: "subscriptions.diagnostics.plan_availability_duplicate", Severity: SeverityWarning,
				Field: "planAvailabilities", ResourceType: "subscription", ResourceID: strings.TrimSpace(sub.ID),
				Message:     fmt.Sprintf("%s has duplicate billing-plan availability records", label),
				Remediation: "Review and repair duplicate plan availability records in App Store Connect",
			})
		case planAnalysis.upfront == nil:
			checks = append(checks, CheckResult{
				ID: "subscriptions.diagnostics.upfront_plan_availability_missing", Severity: SeverityWarning,
				Field: "planAvailabilities", ResourceType: "subscription", ResourceID: strings.TrimSpace(sub.ID),
				Message:     fmt.Sprintf("%s has no UPFRONT billing-plan availability", label),
				Remediation: "Configure UPFRONT plan availability for at least one territory",
			})
		case len(planAnalysis.upfrontTerritories) == 0:
			checks = append(checks, CheckResult{
				ID: "subscriptions.diagnostics.upfront_plan_availability_empty", Severity: SeverityWarning,
				Field: "planAvailabilities", ResourceType: "subscription", ResourceID: strings.TrimSpace(sub.ID),
				Message:     fmt.Sprintf("%s has UPFRONT billing-plan availability with no territories", label),
				Remediation: "Enable at least one territory for the UPFRONT plan",
			})
		}
		if !planAnalysis.unverified && planAnalysis.surfaceMismatch {
			checks = append(checks, CheckResult{
				ID: "subscriptions.diagnostics.availability_surfaces_mismatch", Severity: SeverityWarning,
				Field: "planAvailabilities", ResourceType: "subscription", ResourceID: strings.TrimSpace(sub.ID),
				Message:     fmt.Sprintf("%s has different territories on legacy and UPFRONT availability surfaces", label),
				Remediation: "Make legacy subscription availability and UPFRONT plan availability agree, then re-validate",
			})
		}
		if !planAnalysis.unverified && len(planAnalysis.monthlyIssues) > 0 {
			checks = append(checks, CheckResult{
				ID: "subscriptions.diagnostics.monthly_plan_invalid", Severity: SeverityWarning,
				Field: "planAvailabilities", ResourceType: "subscription", ResourceID: strings.TrimSpace(sub.ID),
				Message:     fmt.Sprintf("%s has invalid MONTHLY commitment availability: %s", label, strings.Join(planAnalysis.monthlyIssues, "; ")),
				Remediation: "Use MONTHLY only for ONE_YEAR subscriptions, only in UPFRONT territories, and exclude USA and Singapore",
			})
		}

		if sub.PriceCheckSkipped {
			remediation := strings.TrimSpace(sub.PriceCheckSkipReason)
			if remediation == "" {
				remediation = "Review this subscription's pricing in App Store Connect; validation could not verify it automatically"
			}
			checks = append(checks, CheckResult{
				ID:           "subscriptions.diagnostics.pricing_unverified",
				Severity:     SeverityInfo,
				Field:        "pricing",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(sub.ID),
				Message:      fmt.Sprintf("Could not verify whether %s has territory prices configured", label),
				Remediation:  remediation,
			})
		} else if sub.PriceCount == 0 {
			checks = append(checks, CheckResult{
				ID:           "subscriptions.diagnostics.pricing_missing",
				Severity:     SeverityWarning,
				Field:        "pricing",
				ResourceType: "subscription",
				ResourceID:   strings.TrimSpace(sub.ID),
				Message:      fmt.Sprintf("%s has no territory prices configured", label),
				Remediation:  "Set prices for all available territories using `asc subscriptions pricing equalize` or `asc subscriptions pricing prices set`",
			})
		} else if !sub.AvailabilityCheckSkipped && strings.TrimSpace(sub.AvailabilityID) != "" && len(sub.AvailabilityTerritories) > 0 {
			missing := missingValues(sub.AvailabilityTerritories, sub.PriceTerritories)
			if len(missing) > 0 {
				checks = append(checks, CheckResult{
					ID:           "subscriptions.diagnostics.availability_pricing_gap",
					Severity:     SeverityWarning,
					Field:        "pricing",
					ResourceType: "subscription",
					ResourceID:   strings.TrimSpace(sub.ID),
					Message:      fmt.Sprintf("%s is missing price records for subscription availability territories: %s", label, strings.Join(missing, ",")),
					Remediation:  "Set prices for each subscription availability territory using `asc subscriptions pricing equalize` or `asc subscriptions pricing prices set`",
				})
			}
		}
	}

	return checks
}
