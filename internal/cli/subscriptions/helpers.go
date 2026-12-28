package subscriptions

import (
	"fmt"
	"os"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

var subscriptionPeriodValues = []string{
	string(asc.SubscriptionPeriodOneWeek),
	string(asc.SubscriptionPeriodOneMonth),
	string(asc.SubscriptionPeriodTwoMonths),
	string(asc.SubscriptionPeriodThreeMonths),
	string(asc.SubscriptionPeriodSixMonths),
	string(asc.SubscriptionPeriodOneYear),
}

var subscriptionPeriodMap = map[string]asc.SubscriptionPeriod{
	string(asc.SubscriptionPeriodOneWeek):     asc.SubscriptionPeriodOneWeek,
	string(asc.SubscriptionPeriodOneMonth):    asc.SubscriptionPeriodOneMonth,
	string(asc.SubscriptionPeriodTwoMonths):   asc.SubscriptionPeriodTwoMonths,
	string(asc.SubscriptionPeriodThreeMonths): asc.SubscriptionPeriodThreeMonths,
	string(asc.SubscriptionPeriodSixMonths):   asc.SubscriptionPeriodSixMonths,
	string(asc.SubscriptionPeriodOneYear):     asc.SubscriptionPeriodOneYear,
}

var subscriptionGracePeriodDurationValues = []string{
	string(asc.SubscriptionGracePeriodDurationThreeDays),
	string(asc.SubscriptionGracePeriodDurationSixteenDays),
	string(asc.SubscriptionGracePeriodDurationTwentyEightDays),
}

var subscriptionGracePeriodDurationMap = map[string]string{
	string(asc.SubscriptionGracePeriodDurationThreeDays):       string(asc.SubscriptionGracePeriodDurationThreeDays),
	string(asc.SubscriptionGracePeriodDurationSixteenDays):     string(asc.SubscriptionGracePeriodDurationSixteenDays),
	string(asc.SubscriptionGracePeriodDurationTwentyEightDays): string(asc.SubscriptionGracePeriodDurationTwentyEightDays),
	"DAY_3":  "DAY_3",
	"DAY_16": "DAY_16",
	"DAY_28": "DAY_28",
}

var subscriptionGracePeriodRenewalTypeValues = []string{
	string(asc.SubscriptionGracePeriodRenewalTypeAllRenewals),
	string(asc.SubscriptionGracePeriodRenewalTypePaidToPaidOnly),
}

var subscriptionGracePeriodRenewalTypeMap = map[string]asc.SubscriptionGracePeriodRenewalType{
	string(asc.SubscriptionGracePeriodRenewalTypeAllRenewals):    asc.SubscriptionGracePeriodRenewalTypeAllRenewals,
	string(asc.SubscriptionGracePeriodRenewalTypePaidToPaidOnly): asc.SubscriptionGracePeriodRenewalTypePaidToPaidOnly,
}

var subscriptionOfferDurationValues = []string{
	string(asc.SubscriptionOfferDurationThreeDays),
	string(asc.SubscriptionOfferDurationOneWeek),
	string(asc.SubscriptionOfferDurationTwoWeeks),
	string(asc.SubscriptionOfferDurationOneMonth),
	string(asc.SubscriptionOfferDurationTwoMonths),
	string(asc.SubscriptionOfferDurationThreeMonths),
	string(asc.SubscriptionOfferDurationSixMonths),
	string(asc.SubscriptionOfferDurationOneYear),
}

var subscriptionOfferDurationMap = map[string]asc.SubscriptionOfferDuration{
	string(asc.SubscriptionOfferDurationThreeDays):   asc.SubscriptionOfferDurationThreeDays,
	string(asc.SubscriptionOfferDurationOneWeek):     asc.SubscriptionOfferDurationOneWeek,
	string(asc.SubscriptionOfferDurationTwoWeeks):    asc.SubscriptionOfferDurationTwoWeeks,
	string(asc.SubscriptionOfferDurationOneMonth):    asc.SubscriptionOfferDurationOneMonth,
	string(asc.SubscriptionOfferDurationTwoMonths):   asc.SubscriptionOfferDurationTwoMonths,
	string(asc.SubscriptionOfferDurationThreeMonths): asc.SubscriptionOfferDurationThreeMonths,
	string(asc.SubscriptionOfferDurationSixMonths):   asc.SubscriptionOfferDurationSixMonths,
	string(asc.SubscriptionOfferDurationOneYear):     asc.SubscriptionOfferDurationOneYear,
}

var subscriptionOfferModeValues = []string{
	string(asc.SubscriptionOfferModePayAsYouGo),
	string(asc.SubscriptionOfferModePayUpFront),
	string(asc.SubscriptionOfferModeFreeTrial),
}

var subscriptionOfferModeMap = map[string]asc.SubscriptionOfferMode{
	string(asc.SubscriptionOfferModePayAsYouGo): asc.SubscriptionOfferModePayAsYouGo,
	string(asc.SubscriptionOfferModePayUpFront): asc.SubscriptionOfferModePayUpFront,
	string(asc.SubscriptionOfferModeFreeTrial):  asc.SubscriptionOfferModeFreeTrial,
}

var subscriptionOfferEligibilityValues = []string{
	string(asc.SubscriptionOfferEligibilityStackWithIntroOffers),
	string(asc.SubscriptionOfferEligibilityReplaceIntroOffers),
}

var subscriptionOfferEligibilityMap = map[string]asc.SubscriptionOfferEligibility{
	string(asc.SubscriptionOfferEligibilityStackWithIntroOffers): asc.SubscriptionOfferEligibilityStackWithIntroOffers,
	string(asc.SubscriptionOfferEligibilityReplaceIntroOffers):   asc.SubscriptionOfferEligibilityReplaceIntroOffers,
}

var subscriptionCustomerEligibilityValues = []string{
	string(asc.SubscriptionCustomerEligibilityNew),
	string(asc.SubscriptionCustomerEligibilityExisting),
	string(asc.SubscriptionCustomerEligibilityExpired),
}

var subscriptionCustomerEligibilityMap = map[string]asc.SubscriptionCustomerEligibility{
	string(asc.SubscriptionCustomerEligibilityNew):      asc.SubscriptionCustomerEligibilityNew,
	string(asc.SubscriptionCustomerEligibilityExisting): asc.SubscriptionCustomerEligibilityExisting,
	string(asc.SubscriptionCustomerEligibilityExpired):  asc.SubscriptionCustomerEligibilityExpired,
}

func normalizeSubscriptionOfferDuration(value string) (asc.SubscriptionOfferDuration, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	if normalized == "" {
		return "", &shared.MissingFlagError{Flag: "--offer-duration"}
	}
	if duration, ok := subscriptionOfferDurationMap[normalized]; ok {
		return duration, nil
	}
	return "", fmt.Errorf("--offer-duration must be one of: %s", strings.Join(subscriptionOfferDurationValues, ", "))
}

func normalizeSubscriptionPeriod(value string, required bool) (asc.SubscriptionPeriod, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	if normalized == "" {
		if required {
			return "", &shared.MissingFlagError{Flag: "--subscription-period"}
		}
		return "", nil
	}
	if period, ok := subscriptionPeriodMap[normalized]; ok {
		return period, nil
	}
	return "", fmt.Errorf("--subscription-period must be one of: %s", strings.Join(subscriptionPeriodValues, ", "))
}

func normalizeSubscriptionGracePeriodDuration(value string, required bool) (string, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	if normalized == "" {
		if required {
			return "", &shared.MissingFlagError{Flag: "--duration"}
		}
		return "", nil
	}
	if duration, ok := subscriptionGracePeriodDurationMap[normalized]; ok {
		return duration, nil
	}
	return "", fmt.Errorf("--duration must be one of: %s", strings.Join(subscriptionGracePeriodDurationValues, ", "))
}

func normalizeSubscriptionGracePeriodRenewalType(value string, required bool) (asc.SubscriptionGracePeriodRenewalType, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	if normalized == "" {
		if required {
			return "", &shared.MissingFlagError{Flag: "--renewal-type"}
		}
		return "", nil
	}
	if renewalType, ok := subscriptionGracePeriodRenewalTypeMap[normalized]; ok {
		return renewalType, nil
	}
	return "", fmt.Errorf("--renewal-type must be one of: %s", strings.Join(subscriptionGracePeriodRenewalTypeValues, ", "))
}

func normalizeSubscriptionOfferMode(value string) (asc.SubscriptionOfferMode, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	if normalized == "" {
		return "", &shared.MissingFlagError{Flag: "--offer-mode"}
	}
	if mode, ok := subscriptionOfferModeMap[normalized]; ok {
		return mode, nil
	}
	return "", fmt.Errorf("--offer-mode must be one of: %s", strings.Join(subscriptionOfferModeValues, ", "))
}

func normalizeSubscriptionOfferEligibility(value string, required bool) (asc.SubscriptionOfferEligibility, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	if normalized == "" {
		if required {
			return "", &shared.MissingFlagError{Flag: "--offer-eligibility"}
		}
		return "", nil
	}
	if eligibility, ok := subscriptionOfferEligibilityMap[normalized]; ok {
		return eligibility, nil
	}
	return "", fmt.Errorf("--offer-eligibility must be one of: %s", strings.Join(subscriptionOfferEligibilityValues, ", "))
}

func normalizeSubscriptionCustomerEligibilities(value string) ([]asc.SubscriptionCustomerEligibility, error) {
	values := shared.SplitCSVUpper(value)
	if len(values) == 0 {
		return nil, &shared.MissingFlagError{Flag: "--customer-eligibilities"}
	}

	eligibilities := make([]asc.SubscriptionCustomerEligibility, 0, len(values))
	for _, item := range values {
		eligibility, ok := subscriptionCustomerEligibilityMap[item]
		if !ok {
			return nil, fmt.Errorf("--customer-eligibilities must be one of: %s", strings.Join(subscriptionCustomerEligibilityValues, ", "))
		}
		eligibilities = append(eligibilities, eligibility)
	}
	return eligibilities, nil
}

func parseSubscriptionOfferCodePrices(value string, mode asc.SubscriptionOfferMode) ([]asc.SubscriptionOfferCodePrice, error) {
	if mode == asc.SubscriptionOfferModeFreeTrial {
		if strings.Contains(value, ":") {
			return nil, fmt.Errorf("--prices for FREE_TRIAL must use TERRITORY entries without price point IDs")
		}
		territoryIDs, err := shared.NormalizeASCTerritoryCSV(value)
		if err != nil {
			return nil, shared.TerritoryFlagError("--prices", err)
		}
		prices := make([]asc.SubscriptionOfferCodePrice, 0, len(territoryIDs))
		for _, territoryID := range territoryIDs {
			prices = append(prices, asc.SubscriptionOfferCodePrice{TerritoryID: territoryID})
		}
		return prices, nil
	}

	entries, err := shared.ParseASCTerritoryValueCSV(value)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, nil
	}

	prices := make([]asc.SubscriptionOfferCodePrice, 0, len(entries))
	for _, entry := range entries {
		prices = append(prices, asc.SubscriptionOfferCodePrice{
			TerritoryID:  entry.TerritoryID,
			PricePointID: entry.Value,
		})
	}

	return prices, nil
}

func parseSubscriptionPromotionalOfferPrices(value string) ([]asc.SubscriptionPromotionalOfferPrice, error) {
	if strings.Contains(value, ":") {
		return parseSubscriptionPromotionalOfferInlinePrices(value)
	}

	territoryIDs, territoryErr := shared.NormalizeASCTerritoryCSV(value)
	if territoryErr == nil && len(territoryIDs) > 0 {
		prices := make([]asc.SubscriptionPromotionalOfferPrice, 0, len(territoryIDs))
		for _, territoryID := range territoryIDs {
			prices = append(prices, asc.SubscriptionPromotionalOfferPrice{TerritoryID: territoryID})
		}
		return prices, nil
	}

	priceIDs := shared.SplitCSV(value)
	if containsSubscriptionPromotionalOfferTerritory(priceIDs) {
		return nil, fmt.Errorf("--prices must not mix existing price IDs with inline TERRITORY or TERRITORY:PRICE_POINT_ID entries")
	}
	prices := make([]asc.SubscriptionPromotionalOfferPrice, 0, len(priceIDs))
	for _, priceID := range priceIDs {
		prices = append(prices, asc.SubscriptionPromotionalOfferPrice{ID: priceID})
	}
	return prices, nil
}

func containsSubscriptionPromotionalOfferTerritory(parts []string) bool {
	for start := range parts {
		for end := start + 1; end <= len(parts); end++ {
			territoryIDs, err := shared.NormalizeASCTerritoryCSV(strings.Join(parts[start:end], ","))
			if err == nil && len(territoryIDs) == 1 {
				return true
			}
		}
	}
	return false
}

func parseSubscriptionPromotionalOfferInlinePrices(value string) ([]asc.SubscriptionPromotionalOfferPrice, error) {
	parts := shared.SplitCSV(value)
	prices := make([]asc.SubscriptionPromotionalOfferPrice, 0, len(parts))

	for start := 0; start < len(parts); {
		compoundEnd := start
		for compoundEnd < len(parts) && !strings.Contains(parts[compoundEnd], ":") {
			compoundEnd++
		}

		if compoundEnd == len(parts) {
			territoryIDs, err := shared.NormalizeASCTerritoryCSV(strings.Join(parts[start:], ","))
			if err != nil {
				return nil, fmt.Errorf("--prices must not mix existing price IDs with TERRITORY:PRICE_POINT_ID entries: %w", err)
			}
			for _, territoryID := range territoryIDs {
				prices = append(prices, asc.SubscriptionPromotionalOfferPrice{TerritoryID: territoryID})
			}
			break
		}

		var candidateErr error
		mixedReferences := false
		matched := false
		for compoundStart := start; compoundStart <= compoundEnd; compoundStart++ {
			var territoryIDs []string
			if compoundStart > start {
				var err error
				territoryIDs, err = shared.NormalizeASCTerritoryCSV(strings.Join(parts[start:compoundStart], ","))
				if err != nil {
					if parsed, parseErr := shared.ParseASCTerritoryValueCSV(strings.Join(parts[compoundStart:compoundEnd+1], ",")); parseErr == nil && len(parsed) == 1 {
						mixedReferences = true
					}
					continue
				}
			}

			parsed, err := shared.ParseASCTerritoryValueCSV(strings.Join(parts[compoundStart:compoundEnd+1], ","))
			if err != nil {
				candidateErr = err
				continue
			}
			if len(parsed) != 1 {
				continue
			}

			for _, territoryID := range territoryIDs {
				prices = append(prices, asc.SubscriptionPromotionalOfferPrice{TerritoryID: territoryID})
			}
			prices = append(prices, asc.SubscriptionPromotionalOfferPrice{
				TerritoryID:  parsed[0].TerritoryID,
				PricePointID: parsed[0].Value,
			})
			matched = true
			break
		}

		if !matched {
			if mixedReferences {
				return nil, fmt.Errorf("--prices must not mix existing price IDs with inline TERRITORY or TERRITORY:PRICE_POINT_ID entries")
			}
			if candidateErr == nil {
				candidateErr = fmt.Errorf("--prices must use TERRITORY or TERRITORY:PRICE_POINT_ID entries")
			}
			return nil, candidateErr
		}
		start = compoundEnd + 1
	}

	return prices, nil
}

// validateSubscriptionReviewScreenshotFile rejects an App Review screenshot
// whose format or dimensions App Store Connect would refuse. It prints no
// warnings; the upload prints them for the bytes it actually sends.
func validateSubscriptionReviewScreenshotFile(path string) error {
	file, _, err := shared.OpenValidatedImageFile(path)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = asc.CheckReviewScreenshotImage(path, file)
	return err
}

// snapshotSubscriptionReviewScreenshot copies an App Review screenshot into a
// private snapshot. Callers check, hash, and upload only the snapshot, so a
// file replaced or rewritten after the check cannot reach App Store Connect
// unchecked or under a different checksum.
func snapshotSubscriptionReviewScreenshot(path string) (*os.File, os.FileInfo, func(), error) {
	file, info, err := shared.OpenValidatedImageFile(path)
	if err != nil {
		return nil, nil, func() {}, err
	}
	defer file.Close()
	snapshot, cleanup, err := shared.SnapshotImageFile(file, info.Size())
	if err != nil {
		return nil, nil, func() {}, err
	}
	return snapshot, info, cleanup, nil
}
