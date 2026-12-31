package subscriptions

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const introductoryOffersSummaryCommandName = "subscriptions offers introductory summary"

func newSubscriptionsIntroductoryOffersSummaryCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("introductory-offers summary", flag.ExitOnError)

	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := addSubscriptionLookupAppFlag(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "summary",
		ShortUsage: `asc subscriptions offers introductory summary --subscription-id "SUB_ID" [flags]`,
		ShortHelp:  "Show which introductory offers a subscription has, and where.",
		LongHelp: `Show which introductory offers a subscription has, and where.

Reads the offers of all territories and prints one row for each combination of
mode, duration, periods, plan type, and dates, with its territories. Then it
names the territories where the subscription is sold without a current or
scheduled introductory offer. Paid offers with different prices share a row;
list --include subscriptionPricePoint shows the price points.

Examples:
  asc subscriptions offers introductory summary --subscription-id "SUB_ID"
  asc subscriptions offers introductory summary --app "APP_ID" --subscription-id "com.example.monthly" --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*subscriptionID)
			if id == "" {
				return d.RequiredFlag("--subscription-id")
			}
			if err := d.RequireAppForStableSelector(d.ResolveAppID(*appID), id, "--subscription-id"); err != nil {
				return err
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("%s: %w", introductoryOffersSummaryCommandName, err)
			}
			id, err = resolveSubscriptionLookupIDWithTimeout(ctx, d, client, *appID, id)
			if err != nil {
				return err
			}
			offers, err := fetchAllSubscriptionIntroductoryOffers(ctx, d, client, id)
			if err != nil {
				return shared.WithNotFoundRecovery(fmt.Errorf("%s: %w", introductoryOffersSummaryCommandName, err), "--subscription-id", subscriptionIDNotFoundHint)
			}
			summary, covered, known := summarizeIntroductoryOffers(id, offers, shared.PricingDate(d.Now()).Format("2006-01-02"))

			availability, err := shared.WaitOutRateLimit(ctx, func() (*asc.SubscriptionAvailabilityResponse, error) {
				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()
				return client.GetSubscriptionAvailabilityForSubscription(requestCtx, id)
			})
			switch {
			case asc.IsMissingResourceOfType(err, "subscriptionAvailabilities"):
			case err != nil:
				return fmt.Errorf("%s: failed to fetch subscription availability: %w", introductoryOffersSummaryCommandName, err)
			default:
				territories, err := fetchIntroductoryOfferAvailabilityTerritories(ctx, d, client, strings.TrimSpace(availability.Data.ID))
				if err != nil {
					return fmt.Errorf("%s: %w", introductoryOffersSummaryCommandName, err)
				}
				summary.SaleTerritories = new(len(territories))
				if known {
					without := []string{}
					for _, territory := range territories {
						if !covered[territory] {
							without = append(without, territory)
						}
					}
					slices.Sort(without)
					summary.TerritoriesWithoutOffer = &without
				}
			}
			return d.PrintOutput(summary, *output.Output, *output.Pretty)
		},
	}
}

// summarizeIntroductoryOffers groups equal offers. covered holds the territories
// with a current or scheduled offer; known is false when such an offer has no
// territory, so the uncovered territories cannot be told.
func summarizeIntroductoryOffers(subscriptionID string, offers []asc.Resource[asc.SubscriptionIntroductoryOfferAttributes], today string) (summary *asc.SubscriptionIntroductoryOffersSummary, covered map[string]bool, known bool) {
	summary = &asc.SubscriptionIntroductoryOffersSummary{SubscriptionID: subscriptionID, Total: len(offers), Offers: []asc.SubscriptionIntroductoryOfferGroup{}}
	covered, known = make(map[string]bool), true
	groups := make(map[asc.SubscriptionIntroductoryOfferAttributes]int)
	for _, offer := range offers {
		attrs := offer.Attributes
		index, ok := groups[attrs]
		if !ok {
			index = len(summary.Offers)
			groups[attrs] = index
			status := "current"
			switch {
			case attrs.EndDate != "" && attrs.EndDate < today:
				status = "ended"
			case attrs.StartDate > today:
				status = "scheduled"
			}
			summary.Offers = append(summary.Offers, asc.SubscriptionIntroductoryOfferGroup{
				Status: status, OfferMode: attrs.OfferMode, Duration: attrs.Duration, NumberOfPeriods: attrs.NumberOfPeriods,
				TargetSubscriptionPlanType: attrs.TargetSubscriptionPlanType, StartDate: attrs.StartDate, EndDate: attrs.EndDate,
				Territories: []string{},
			})
		}
		group := &summary.Offers[index]
		group.OfferCount++
		territory := introductoryOfferTerritoryID(offer)
		if territory == "" {
			group.OffersWithoutTerritory++
		} else if !slices.Contains(group.Territories, territory) {
			group.Territories = append(group.Territories, territory)
		}
		if group.Status == "ended" {
			continue
		}
		if territory == "" {
			known = false
		}
		covered[territory] = true
	}
	for i := range summary.Offers {
		slices.Sort(summary.Offers[i].Territories)
	}
	order := map[string]int{"current": 0, "scheduled": 1, "ended": 2}
	slices.SortStableFunc(summary.Offers, func(a, b asc.SubscriptionIntroductoryOfferGroup) int {
		return cmp.Or(cmp.Compare(order[a.Status], order[b.Status]), cmp.Compare(len(b.Territories), len(a.Territories)))
	})
	return summary, covered, known
}
