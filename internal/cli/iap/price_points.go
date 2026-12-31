package iap

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newIAPPricePointsCommand returns the canonical pricing price points command group.
func newIAPPricePointsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "price-points",
		ShortUsage: "asc iap pricing price-points <subcommand> [flags]",
		ShortHelp:  "List in-app purchase price points.",
		LongHelp: `List in-app purchase price points.

Examples:
  asc iap pricing price-points list --iap-id "IAP_ID"
  asc iap pricing price-points equalizations --id "PRICE_POINT_ID"`,
	},
		newIAPPricePointsListCommand(d),
		newIAPPricePointsEqualizationsCommand(d),
	)
}

// newIAPPricePointsListCommand returns the price points list subcommand.
func newIAPPricePointsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("price-points list", flag.ExitOnError)

	iapID := shared.BindResourceIDFlag(fs, "iap-id", "inAppPurchases", "In-app purchase ID, product ID, or exact current name")
	appID := addIAPLookupAppFlag(fs)
	territory := fs.String("territory", "", "Territory filter, comma-separated (accepts alpha-2, alpha-3, or exact English country name)")
	include := fs.String("include", "", "Relationships to include (comma-separated): territory")
	includedFields := shared.BindIncludedFieldFlags(fs, map[string]string{"territory": "territories"})
	price := fs.String("price", "", "Filter by exact customer price (e.g., 4.99)")
	minPrice := fs.String("min-price", "", "Filter by minimum customer price")
	maxPrice := fs.String("max-price", "", "Filter by maximum customer price")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc iap pricing price-points list --iap-id \"IAP_ID\"",
		ShortHelp:  "List price points for an in-app purchase.",
		LongHelp: `List price points for an in-app purchase.

Use --price to find a specific customer price, or --min-price/--max-price for
a range. These filters are applied client-side and read every page, so they
cover the whole ladder with or without --paginate.

--territory accepts several territories. Use --include territory to return each
price point's territory and currency.

Examples:
  asc iap pricing price-points list --iap-id "IAP_ID"
  asc iap pricing price-points list --iap-id "IAP_ID" --territory "United States"
  asc iap pricing price-points list --iap-id "IAP_ID" --territory "DEU,GBR" --include territory --paginate
  asc iap pricing price-points list --iap-id "IAP_ID" --territory "USA" --price "4.99"
  asc iap pricing price-points list --iap-id "IAP_ID" --territory "FR" --paginate --price "4.99"
  asc iap pricing price-points list --iap-id "IAP_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "iap pricing price-points list", 200, "territory", "include"); err != nil {
				return err
			}

			iapValue := strings.TrimSpace(*iapID)
			if iapValue == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--iap-id")
			}

			includes := shared.SplitCSV(*include)
			for _, value := range includes {
				if value != "territory" {
					return d.InvalidUsageError("--include must be: territory")
				}
			}
			included, err := includedFields.ResolveWith(d, "iap price-points list", *next, includes)
			if err != nil {
				return err
			}

			priceFilter := shared.PriceFilter{
				Price:    strings.TrimSpace(*price),
				MinPrice: strings.TrimSpace(*minPrice),
				MaxPrice: strings.TrimSpace(*maxPrice),
			}
			if err := priceFilter.Validate(); err != nil {
				return d.UsageErr(err)
			}
			territoryIDs, err := shared.NormalizeASCTerritoryFlagCSV("--territory", *territory)
			if err != nil {
				return d.UsageErr(err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap price-points list: %w", err)
			}

			if strings.TrimSpace(*next) == "" {
				iapValue, err = resolveIAPLookupIDWithTimeout(ctx, d, client, *appID, iapValue)
				if err != nil {
					return err
				}
			}

			opts := []asc.IAPPricePointsOption{
				asc.Limit[asc.IAPPricePointsOption](*limit),
				asc.NextURL[asc.IAPPricePointsOption](*next),
				asc.WithIAPPricePointsInclude(includes),
				asc.WithIncludedFields[asc.IAPPricePointsOption](included),
			}
			if len(territoryIDs) > 0 {
				opts = append(opts, asc.WithIAPPricePointsTerritory(strings.Join(territoryIDs, ",")))
			}

			if *paginate || priceFilter.HasFilter() {
				paginateOpts := append([]asc.IAPPricePointsOption{asc.Limit[asc.IAPPricePointsOption](8000)}, opts...)
				if !*paginate {
					// A price filter prints matches from every page, so a small
					// --limit would only add requests.
					paginateOpts = append(paginateOpts, asc.Limit[asc.IAPPricePointsOption](8000))
				}
				firstPageCtx, firstPageCancel := d.Timeout(ctx)
				firstPage, err := client.GetInAppPurchasePricePoints(firstPageCtx, iapValue, paginateOpts...)
				firstPageCancel()
				if err != nil {
					return fmt.Errorf("iap price-points list: failed to fetch: %w", err)
				}

				resp, err := asc.PaginateAll(ctx, firstPage, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
					pageCtx, pageCancel := d.Timeout(ctx)
					defer pageCancel()
					return client.GetInAppPurchasePricePoints(pageCtx, iapValue, asc.NextURL[asc.IAPPricePointsOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("iap price-points list: %w", err)
				}

				if priceFilter.HasFilter() {
					if typed, ok := resp.(*asc.InAppPurchasePricePointsResponse); ok {
						filterIAPPricePoints(typed, priceFilter)
						return d.PrintOutput(typed, *output.Output, *output.Pretty)
					}
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			resp, err := client.GetInAppPurchasePricePoints(requestCtx, iapValue, opts...)
			if err != nil {
				return fmt.Errorf("iap price-points list: failed to fetch: %w", err)
			}

			if priceFilter.HasFilter() {
				filterIAPPricePoints(resp, priceFilter)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// filterIAPPricePoints removes data entries that don't match the price filter.
func filterIAPPricePoints(resp *asc.InAppPurchasePricePointsResponse, pf shared.PriceFilter) {
	filtered := resp.Data[:0]
	for _, item := range resp.Data {
		if pf.MatchesPrice(item.Attributes.CustomerPrice) {
			filtered = append(filtered, item)
		}
	}
	resp.Data = filtered
}

// newIAPPricePointsEqualizationsCommand returns the price point equalizations subcommand.
func newIAPPricePointsEqualizationsCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPricePointEqualizationsCommand(shared.PricePointEqualizationsCommandConfig{
		Deps:        d,
		FlagSetName: "price-points equalizations",
		Name:        "equalizations",
		ShortUsage:  `asc iap pricing price-points equalizations --id "PRICE_POINT_ID"`,
		BaseExample: `asc iap pricing price-points equalizations --id "PRICE_POINT_ID"`,
		Subject:     "an in-app purchase price point",
		ParentFlag:  "id",
		ParentUsage: "In-app purchase price point ID",
		LimitMax:    8000,
		ErrorPrefix: "iap price-points equalizations",
		FetchPage: func(ctx context.Context, client *asc.Client, pricePointID string, limit int, next string, include []string, included asc.IncludedFields) (asc.PaginatedResponse, error) {
			opts := []asc.IAPPricePointsOption{
				asc.Limit[asc.IAPPricePointsOption](limit),
				asc.NextURL[asc.IAPPricePointsOption](next),
				asc.WithIAPPricePointsInclude(include),
				asc.WithIncludedFields[asc.IAPPricePointsOption](included),
			}
			return client.GetInAppPurchasePricePointEqualizations(ctx, pricePointID, opts...)
		},
	})
}
