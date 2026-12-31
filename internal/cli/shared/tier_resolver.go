package shared

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

// TierEntry represents a single tier in a territory's price point list.
type TierEntry struct {
	Tier          int    `json:"tier"`
	PricePointID  string `json:"pricePointId"`
	CustomerPrice string `json:"customerPrice"`
	Proceeds      string `json:"proceeds"`
}

type pricePointEntry struct {
	id            string
	customerPrice float64
	rawPrice      string
	proceeds      string
}

type tierPage struct {
	entries []pricePointEntry
	nextURL string
}

type tierPageFetcher func(nextURL string) (tierPage, error)

type freePricePointPage struct {
	pricePointID string
	nextURL      string
	found        bool
}

type freePricePointPageFetcher func(nextURL string) (freePricePointPage, error)

const (
	tierCacheScopeSubscription = "subscription"
	tierCacheScopeIAP          = "iap"
)

// ResolveTiers fetches all price points for a territory, sorts by customerPrice ascending,
// and assigns tier numbers starting at 1. Free (0.00) price points are excluded.
// The cache warning goes to d's stderr.
func (d *Deps) ResolveTiers(ctx context.Context, client *asc.Client, appID, territory string, refresh bool) ([]TierEntry, error) {
	return resolveTiersTo(ctx, d.IO.ErrOut, client, appID, territory, refresh)
}

func resolveTiersTo(ctx context.Context, stderr io.Writer, client *asc.Client, appID, territory string, refresh bool) ([]TierEntry, error) {
	normalizedAppID, normalizedTerritory, err := normalizeTierResolverInputs("app", appID, territory)
	if err != nil {
		return nil, err
	}

	return resolveTiersWithFetcher(
		stderr,
		refresh,
		func() ([]TierEntry, error) {
			return LoadTierCache(normalizedAppID, normalizedTerritory)
		},
		func(tiers []TierEntry) error {
			return SaveTierCache(normalizedAppID, normalizedTerritory, tiers)
		},
		func(nextURL string) (tierPage, error) {
			opts := []asc.PricePointsOption{
				asc.Limit[asc.PricePointsOption](200),
				asc.WithPricePointsTerritory(normalizedTerritory),
			}
			if nextURL != "" {
				opts = []asc.PricePointsOption{asc.NextURL[asc.PricePointsOption](nextURL)}
			}
			resp, err := client.GetAppPricePoints(ctx, normalizedAppID, opts...)
			if err != nil {
				return tierPage{}, fmt.Errorf("fetch price points: %w", err)
			}

			entries := make([]pricePointEntry, 0, len(resp.Data))
			for _, pp := range resp.Data {
				entry, ok := newPricePointEntry(pp.ID, pp.Attributes.CustomerPrice, pp.Attributes.Proceeds)
				if !ok {
					continue
				}
				entries = append(entries, entry)
			}

			return tierPage{
				entries: entries,
				nextURL: resp.Links.Next,
			}, nil
		},
	)
}

// ResolveSubscriptionTiers resolves subscription price point tiers for a
// subscription and territory, with the cache warning written to d's stderr.
func (d *Deps) ResolveSubscriptionTiers(ctx context.Context, client *asc.Client, subscriptionID, territory string, refresh bool) ([]TierEntry, error) {
	return resolveSubscriptionTiersTo(ctx, d.IO.ErrOut, client, subscriptionID, territory, refresh)
}

func resolveSubscriptionTiersTo(ctx context.Context, stderr io.Writer, client *asc.Client, subscriptionID, territory string, refresh bool) ([]TierEntry, error) {
	return resolveScopedTiers(
		ctx, stderr, client, "subscription", subscriptionID, territory, tierCacheScopeSubscription, refresh,
		func(ctx context.Context, client *asc.Client, resourceID, territory, nextURL string) (tierPage, error) {
			opts := []asc.SubscriptionPricePointsOption{
				asc.WithSubscriptionPricePointsLimit(8000),
				asc.WithSubscriptionPricePointsTerritory(territory),
			}
			if nextURL != "" {
				opts = []asc.SubscriptionPricePointsOption{asc.WithSubscriptionPricePointsNextURL(nextURL)}
			}
			resp, err := client.GetSubscriptionPricePoints(ctx, resourceID, opts...)
			if err != nil {
				return tierPage{}, fmt.Errorf("fetch price points: %w", err)
			}
			return buildTierPage(resp.Links.Next, func(add func(string, string, string)) {
				for _, pp := range resp.Data {
					add(pp.ID, pp.Attributes.CustomerPrice, pp.Attributes.Proceeds)
				}
			}), nil
		},
	)
}

// ResolveIAPTiers resolves in-app purchase price point tiers for an IAP and
// territory, with the cache warning written to d's stderr.
func (d *Deps) ResolveIAPTiers(ctx context.Context, client *asc.Client, iapID, territory string, refresh bool) ([]TierEntry, error) {
	return resolveIAPTiersTo(ctx, d.IO.ErrOut, client, iapID, territory, refresh)
}

func resolveIAPTiersTo(ctx context.Context, stderr io.Writer, client *asc.Client, iapID, territory string, refresh bool) ([]TierEntry, error) {
	return resolveScopedTiers(
		ctx, stderr, client, "in-app purchase", iapID, territory, tierCacheScopeIAP, refresh,
		func(ctx context.Context, client *asc.Client, resourceID, territory, nextURL string) (tierPage, error) {
			opts := []asc.IAPPricePointsOption{
				asc.Limit[asc.IAPPricePointsOption](8000),
				asc.WithIAPPricePointsTerritory(territory),
			}
			if nextURL != "" {
				opts = []asc.IAPPricePointsOption{asc.NextURL[asc.IAPPricePointsOption](nextURL)}
			}
			resp, err := client.GetInAppPurchasePricePoints(ctx, resourceID, opts...)
			if err != nil {
				return tierPage{}, fmt.Errorf("fetch price points: %w", err)
			}
			return buildTierPage(resp.Links.Next, func(add func(string, string, string)) {
				for _, pp := range resp.Data {
					add(pp.ID, pp.Attributes.CustomerPrice, pp.Attributes.Proceeds)
				}
			}), nil
		},
	)
}

type scopedTierPageFetcher func(context.Context, *asc.Client, string, string, string) (tierPage, error)

func resolveScopedTiers(
	ctx context.Context,
	stderr io.Writer,
	client *asc.Client,
	resourceName string,
	resourceID string,
	territory string,
	cacheScope string,
	refresh bool,
	fetchPage scopedTierPageFetcher,
) ([]TierEntry, error) {
	normalizedResourceID, normalizedTerritory, err := normalizeTierResolverInputs(resourceName, resourceID, territory)
	if err != nil {
		return nil, err
	}

	return resolveTiersWithFetcher(
		stderr,
		refresh,
		func() ([]TierEntry, error) {
			return loadScopedTierCache(cacheScope, normalizedResourceID, normalizedTerritory)
		},
		func(tiers []TierEntry) error {
			return saveScopedTierCache(cacheScope, normalizedResourceID, normalizedTerritory, tiers)
		},
		func(nextURL string) (tierPage, error) {
			return fetchPage(ctx, client, normalizedResourceID, normalizedTerritory, nextURL)
		},
	)
}

func normalizeTierResolverInputs(resourceName, resourceID, territory string) (string, string, error) {
	normalizedResourceID := strings.TrimSpace(resourceID)
	normalizedTerritory := strings.ToUpper(strings.TrimSpace(territory))
	if normalizedResourceID == "" {
		return "", "", fmt.Errorf("%s ID is %w for tier resolution", resourceName, inputerror.ErrRequired)
	}
	if normalizedTerritory == "" {
		return "", "", fmt.Errorf("territory is %w for tier resolution", inputerror.ErrRequired)
	}
	return normalizedResourceID, normalizedTerritory, nil
}

func newPricePointEntry(id, customerPrice, proceeds string) (pricePointEntry, bool) {
	parsedPrice, err := strconv.ParseFloat(strings.TrimSpace(customerPrice), 64)
	if err != nil || parsedPrice <= 0 {
		return pricePointEntry{}, false
	}
	return pricePointEntry{
		id:            id,
		customerPrice: parsedPrice,
		rawPrice:      customerPrice,
		proceeds:      proceeds,
	}, true
}

func buildTierPage(nextURL string, appendEntries func(add func(string, string, string))) tierPage {
	entries := make([]pricePointEntry, 0)
	appendEntries(func(id, customerPrice, proceeds string) {
		entry, ok := newPricePointEntry(id, customerPrice, proceeds)
		if !ok {
			return
		}
		entries = append(entries, entry)
	})
	return tierPage{
		entries: entries,
		nextURL: nextURL,
	}
}

func resolveTiersWithFetcher(
	stderr io.Writer,
	refresh bool,
	loadCache func() ([]TierEntry, error),
	saveCache func([]TierEntry) error,
	fetchPage tierPageFetcher,
) ([]TierEntry, error) {
	if !refresh {
		cached, err := loadCache()
		if err == nil && len(cached) > 0 {
			return cached, nil
		}
	}

	var entries []pricePointEntry
	var nextURL string
	var guard asc.NextPageGuard

	for page := 1; ; page++ {
		tierPage, err := fetchPage(nextURL)
		if err != nil {
			return nil, err
		}
		entries = append(entries, tierPage.entries...)

		if tierPage.nextURL == "" {
			break
		}
		if err := guard.Check(page+1, tierPage.nextURL); err != nil {
			return nil, fmt.Errorf("fetch price points: %w", err)
		}
		nextURL = tierPage.nextURL
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].customerPrice < entries[j].customerPrice
	})

	tiers := make([]TierEntry, 0, len(entries))
	for i, e := range entries {
		tiers = append(tiers, TierEntry{
			Tier:          i + 1,
			PricePointID:  e.id,
			CustomerPrice: e.rawPrice,
			Proceeds:      e.proceeds,
		})
	}

	if len(tiers) > 0 {
		if err := saveCache(tiers); err != nil {
			fmt.Fprintf(stderr, "Warning: failed to cache price tiers: %v\n", err)
		}
	}

	return tiers, nil
}

// ResolveFreeAppPricePoint finds the free ($0) price point ID for an app in a territory.
func ResolveFreeAppPricePoint(ctx context.Context, client *asc.Client, appID, territory string) (string, error) {
	normalizedAppID, normalizedTerritory, err := normalizeTierResolverInputs("app", appID, territory)
	if err != nil {
		return "", err
	}

	return resolveFreeAppPricePointWithFetcher(normalizedTerritory, func(nextURL string) (freePricePointPage, error) {
		opts := []asc.PricePointsOption{
			asc.Limit[asc.PricePointsOption](200),
			asc.WithPricePointsTerritory(normalizedTerritory),
		}
		if nextURL != "" {
			opts = []asc.PricePointsOption{asc.NextURL[asc.PricePointsOption](nextURL)}
		}
		resp, err := client.GetAppPricePoints(ctx, normalizedAppID, opts...)
		if err != nil {
			return freePricePointPage{}, fmt.Errorf("fetch price points: %w", err)
		}
		pricePointID, found := findFreePricePointID(resp.Data)
		return freePricePointPage{
			pricePointID: pricePointID,
			nextURL:      resp.Links.Next,
			found:        found,
		}, nil
	})
}

// ResolvePricePointByTier finds the price point ID for a given tier number.
func ResolvePricePointByTier(tiers []TierEntry, tier int) (string, error) {
	for _, t := range tiers {
		if t.Tier == tier {
			return t.PricePointID, nil
		}
	}
	return "", WithDiagnostic(NewValidationError(fmt.Errorf("tier %d not found (valid range: 1-%d)", tier, len(tiers))), DiagnosticInvalidInput, "--tier")
}

func resolveFreeAppPricePointWithFetcher(territory string, fetchPage freePricePointPageFetcher) (string, error) {
	id, found, err := findFreePricePoint(fetchPage)
	if err == nil && !found {
		err = fmt.Errorf("no free ($0) price point found for territory %s", territory)
	}
	return id, err
}

func findFreePricePoint(fetchPage freePricePointPageFetcher) (string, bool, error) {
	var nextURL string
	var guard asc.NextPageGuard

	for page := 1; ; page++ {
		freePage, err := fetchPage(nextURL)
		if err != nil {
			return "", false, err
		}
		if freePage.found {
			return freePage.pricePointID, true, nil
		}
		if freePage.nextURL == "" {
			break
		}
		if err := guard.Check(page+1, freePage.nextURL); err != nil {
			return "", false, fmt.Errorf("fetch price points: %w", err)
		}
		nextURL = freePage.nextURL
	}

	return "", false, nil
}

// isFreePrice reports a price of exactly 0. A tiny amount that ParseFloat
// rounds to 0 is not free.
func isFreePrice(customerPrice string) bool {
	customerPrice = strings.ToLower(strings.TrimSpace(customerPrice))
	parsed, err := strconv.ParseFloat(customerPrice, 64)
	digits, _, _ := strings.Cut(customerPrice, "e")
	return err == nil && parsed == 0 && !strings.ContainsAny(digits, "123456789")
}

func findFreePricePointID(pricePoints []asc.Resource[asc.AppPricePointV3Attributes]) (string, bool) {
	for _, pp := range pricePoints {
		if isFreePrice(pp.Attributes.CustomerPrice) {
			return pp.ID, true
		}
	}
	return "", false
}

// ResolvePricePointByPrice finds the price point ID for a given customer price.
func ResolvePricePointByPrice(tiers []TierEntry, price string) (string, error) {
	target, err := strconv.ParseFloat(strings.TrimSpace(price), 64)
	if err != nil {
		return "", fmt.Errorf("invalid price %q: %w", price, err)
	}
	if math.IsNaN(target) || math.IsInf(target, 0) {
		return "", fmt.Errorf("price must be a finite number")
	}

	for _, t := range tiers {
		cp, err := strconv.ParseFloat(strings.TrimSpace(t.CustomerPrice), 64)
		if err != nil {
			continue
		}
		if math.Abs(cp-target) < priceMatchTolerance {
			return t.PricePointID, nil
		}
	}
	message := fmt.Sprintf("no price point found matching price %s in this territory", price)
	if closest := ClosestPrices(tiers, price); closest != "" {
		message += "; closest prices: " + closest
	}
	return "", WithDiagnostic(NewValidationError(errors.New(message)), DiagnosticInvalidInput, "--price")
}

// ClosestPrices lists the next lower and the next higher customer price in
// tiers, or "" when there is neither.
func ClosestPrices(tiers []TierEntry, price string) string {
	target, err := strconv.ParseFloat(strings.TrimSpace(price), 64)
	if err != nil {
		return ""
	}
	below, above := math.Inf(-1), math.Inf(1)
	belowText, aboveText := "", ""
	for _, tier := range tiers {
		text := strings.TrimSpace(tier.CustomerPrice)
		value, err := strconv.ParseFloat(text, 64)
		switch {
		case err != nil:
		case value < target && value > below:
			below, belowText = value, text
		case value > target && value < above:
			above, aboveText = value, text
		}
	}
	return strings.Join(slices.DeleteFunc([]string{belowText, aboveText}, func(text string) bool { return text == "" }), ", ")
}

// ResolveIAPPricePointByPrice finds an in-app purchase's price point for a
// customer price. Tiers leave out the free price point, so a price of 0 is read
// from the price points themselves.
func (d *Deps) ResolveIAPPricePointByPrice(ctx context.Context, client *asc.Client, iapID, territory, price string, refresh bool) (string, error) {
	if isFreePrice(price) {
		var paid []TierEntry
		id, found, err := findFreeIAPPricePoint(ctx, client, iapID, territory, &paid)
		if err != nil || found {
			return id, err
		}
		return ResolvePricePointByPrice(paid, price)
	}
	tiers, err := d.ResolveIAPTiers(ctx, client, iapID, territory, refresh)
	if err != nil {
		return "", fmt.Errorf("resolve tiers: %w", err)
	}
	return ResolvePricePointByPrice(tiers, price)
}

// FindFreeIAPPricePoint finds an in-app purchase's price point of 0 in a
// territory, if Apple offers one.
func FindFreeIAPPricePoint(ctx context.Context, client *asc.Client, iapID, territory string) (string, bool, error) {
	return findFreeIAPPricePoint(ctx, client, iapID, territory, nil)
}

// findFreeIAPPricePoint also collects the price points read before the free one
// in paid, when it is not nil.
func findFreeIAPPricePoint(ctx context.Context, client *asc.Client, iapID, territory string, paid *[]TierEntry) (string, bool, error) {
	normalizedIAPID, normalizedTerritory, err := normalizeTierResolverInputs("in-app purchase", iapID, territory)
	if err != nil {
		return "", false, err
	}
	return findFreePricePoint(func(nextURL string) (freePricePointPage, error) {
		opts := []asc.IAPPricePointsOption{
			asc.Limit[asc.IAPPricePointsOption](8000),
			asc.WithIAPPricePointsTerritory(normalizedTerritory),
		}
		if nextURL != "" {
			opts = []asc.IAPPricePointsOption{asc.NextURL[asc.IAPPricePointsOption](nextURL)}
		}
		resp, err := client.GetInAppPurchasePricePoints(ctx, normalizedIAPID, opts...)
		if err != nil {
			return freePricePointPage{}, fmt.Errorf("fetch price points: %w", err)
		}
		for _, point := range resp.Data {
			if isFreePrice(point.Attributes.CustomerPrice) {
				return freePricePointPage{pricePointID: point.ID, found: true}, nil
			}
			if paid != nil {
				*paid = append(*paid, TierEntry{PricePointID: point.ID, CustomerPrice: point.Attributes.CustomerPrice})
			}
		}
		return freePricePointPage{nextURL: resp.Links.Next}, nil
	})
}

// ValidatePriceSelectionFlags checks that --price-point, --tier, --price, and --free are mutually exclusive.
// Returns a usage-style error if more than one is set. Each failure carries a
// structured diagnostic so callers can classify it without re-deriving which
// rule was violated; the rendered messages are unchanged.
func ValidatePriceSelectionFlags(pricePoint string, tier int, price string, free ...bool) error {
	if tier < 0 {
		return WithDiagnostic(fmt.Errorf("--tier must be a positive integer"), DiagnosticInvalidInput, "--tier")
	}

	supportsFree := len(free) > 0
	isFree := supportsFree && free[0]
	requiredMessage, mutuallyExclusiveMessage := priceSelectionValidationMessages(supportsFree)

	count := 0
	if strings.TrimSpace(pricePoint) != "" {
		count++
	}
	if tier > 0 {
		count++
	}
	if strings.TrimSpace(price) != "" {
		count++
	}
	if isFree {
		count++
	}
	if count == 0 {
		return WithDiagnostic(fmt.Errorf("%s", requiredMessage), DiagnosticRequiredInputMissing, "")
	}
	if count > 1 {
		return WithDiagnostic(fmt.Errorf("%s", mutuallyExclusiveMessage), DiagnosticConflictingInput, "")
	}
	return nil
}

func priceSelectionValidationMessages(supportsFree bool) (required string, mutuallyExclusive string) {
	if supportsFree {
		return "one of --price-point, --tier, --price, or --free is required",
			"--price-point, --tier, --price, and --free are mutually exclusive"
	}
	return "one of --price-point, --tier, or --price is required",
		"--price-point, --tier, and --price are mutually exclusive"
}
