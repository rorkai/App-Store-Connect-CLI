package cmdtest

import (
	"slices"
	"testing"
)

func TestWinBackOffersCreateInvalidPricePointExitUsage(t *testing.T) {
	assertUsageExit(t, []string{
		"subscriptions", "offers", "win-back", "create",
		"--subscription-id", "sub-1",
		"--reference-name", "spring-2026",
		"--offer-id", "OFFER-1",
		"--duration", "ONE_MONTH",
		"--offer-mode", "PAY_AS_YOU_GO",
		"--period-count", "1",
		"--eligibility-paid-months", "6",
		"--eligibility-last-subscribed-min", "3",
		"--eligibility-last-subscribed-max", "12",
		"--start-date", "2026-02-01",
		"--priority", "HIGH",
		"--price", "not-a-price-point!!",
	}, `Error: subscriptions offers win-back create: --price "not-a-price-point!!" is not a subscription price point ID`)
}

// Two price points for one territory must not reach App Store Connect as two
// prices of the same offer.
func TestWinBackOffersCreateRefusesTwoPricesForOneTerritory(t *testing.T) {
	args := winBackFreeTrialCreateArgs("--price", "eyJzIjoic3ViLTEiLCJ0IjoiVVNBIiwicCI6IjEwMDAwIn0,eyJzIjoic3ViLTEiLCJ0IjoiVVNBIiwicCI6IjEwMDAxIn0")
	args[slices.Index(args, "FREE_TRIAL")] = "PAY_AS_YOU_GO"
	assertWinBackOfferUsageBeforeClient(t, args, "--price has more than one price for USA")
}
