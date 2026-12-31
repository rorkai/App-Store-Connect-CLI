package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type resolvedAppPriceCandidate struct {
	entry   appPriceEntry
	row     shared.ResolvedPriceRow
	priceID string
	err     error
}

type initialSchedulePriceError struct{ error }

func (e initialSchedulePriceError) Unwrap() error { return e.error }

type appSchedulePriceFetcher func(context.Context, string, ...asc.AppPriceSchedulePricesOption) (*asc.AppPricesResponse, error)

// requireComplete rejects unresolved active rows before a full schedule replacement.
func fetchResolvedAppSchedulePrices(
	ctx context.Context,
	client *asc.Client,
	scheduleID string,
	surface string,
	limit int,
	nextURL string,
	now time.Time,
	requireComplete bool,
) (*shared.ResolvedPricesResult, error) {
	if limit <= 0 {
		limit = 200
	}

	sources := []struct {
		name  string
		fetch appSchedulePriceFetcher
	}{
		{"manual", client.GetAppPriceScheduleManualPrices},
		{"automatic", client.GetAppPriceScheduleAutomaticPrices},
	}
	surface = strings.TrimSpace(surface)
	switch surface {
	case "manual":
	case "automatic":
		sources[0], sources[1] = sources[1], sources[0]
	default:
		return nil, fmt.Errorf("unknown app price surface %q", surface)
	}
	if strings.TrimSpace(nextURL) != "" {
		sources = sources[:1]
	}

	opts := []asc.AppPriceSchedulePricesOption{
		asc.Limit[asc.AppPriceSchedulePricesOption](limit),
		asc.NextURL[asc.AppPriceSchedulePricesOption](nextURL),
		asc.WithAppPriceSchedulePricesInclude([]string{"appPricePoint", "territory"}),
		asc.WithAppPriceSchedulePricesFields([]string{"manual", "startDate", "endDate", "appPricePoint", "territory"}),
		asc.WithAppPriceSchedulePricesPricePointFields([]string{"customerPrice", "proceeds", "territory"}),
		asc.WithAppPriceSchedulePricesTerritoryFields([]string{"currency"}),
	}

	candidates := make(map[string]resolvedAppPriceCandidate)
	for i, source := range sources {
		firstPage, err := source.fetch(ctx, scheduleID, opts...)
		if err != nil {
			if i == 0 {
				err = initialSchedulePriceError{err}
			}
			return nil, fmt.Errorf("fetch %s prices: %w", source.name, err)
		}
		err = asc.PaginateEach(ctx, firstPage, func(ctx context.Context, next string) (asc.PaginatedResponse, error) {
			nextURL, err := shared.MergeNextURLQuery(next, appSchedulePricesQuery(limit))
			if err != nil {
				return nil, err
			}
			return source.fetch(ctx, scheduleID, asc.NextURL[asc.AppPriceSchedulePricesOption](nextURL))
		}, func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.AppPricesResponse)
			if !ok {
				return fmt.Errorf("unexpected app prices response type %T", page)
			}
			return consumeResolvedAppPricePage(candidates, resp, now, requireComplete)
		})
		if err != nil {
			return nil, fmt.Errorf("fetch %s prices: %w", source.name, err)
		}
	}

	rows := make([]shared.ResolvedPriceRow, 0, len(candidates))
	var unreadable []string
	for _, candidate := range candidates {
		if candidate.err != nil {
			if requireComplete {
				return nil, candidate.err
			}
			unreadable = append(unreadable, candidate.priceID)
			continue
		}
		rows = append(rows, candidate.row)
	}
	shared.SortResolvedPrices(rows)
	slices.Sort(unreadable)
	return &shared.ResolvedPricesResult{Prices: rows, Unreadable: unreadable}, nil
}

func appSchedulePricesQuery(limit int) url.Values {
	values := url.Values{}
	values.Set("include", "appPricePoint,territory")
	values.Set("fields[appPrices]", "manual,startDate,endDate,appPricePoint,territory")
	values.Set("fields[appPricePoints]", "customerPrice,proceeds,territory")
	values.Set("fields[territories]", "currency")
	if limit > 0 {
		values.Set("limit", fmt.Sprintf("%d", limit))
	}
	return values
}

func consumeResolvedAppPricePage(
	candidates map[string]resolvedAppPriceCandidate,
	page *asc.AppPricesResponse,
	now time.Time,
	requireComplete bool,
) error {
	if page == nil {
		return nil
	}

	values, currencies, err := parseResolvedAppPricePageIncluded(page.Included)
	if err != nil {
		return err
	}

	asOf := shared.PricingDate(now)
	for _, item := range page.Data {
		entry, row, ok := resolvedAppPriceCandidateFromResource(item, values, currencies)
		if !appPriceEntryActiveOn(entry, asOf) {
			continue
		}
		candidate := resolvedAppPriceCandidate{entry: entry, row: row, priceID: item.ID}
		key := entry.TerritoryID
		if !ok {
			candidate.err = fmt.Errorf("cannot resolve active price %q (territory %q, price point %q)", item.ID, entry.TerritoryID, entry.PricePointID)
			if entry.TerritoryID == "" || entry.PricePointID == "" {
				if requireComplete {
					return candidate.err
				}
				if key == "" {
					key = "unreadable price " + item.ID
				}
			}
		}

		existing, exists := candidates[key]
		if !exists || appPriceEntryIsNewer(entry, existing.entry) {
			candidates[key] = candidate
		}
	}

	return nil
}

func parseResolvedAppPricePageIncluded(raw json.RawMessage) (map[string]asc.AppPricePointV3Attributes, map[string]string, error) {
	values := make(map[string]asc.AppPricePointV3Attributes)
	currencies := make(map[string]string)
	if len(raw) == 0 {
		return values, currencies, nil
	}

	var included []struct {
		Type       string          `json:"type"`
		ID         string          `json:"id"`
		Attributes json.RawMessage `json:"attributes"`
	}
	if err := json.Unmarshal(raw, &included); err != nil {
		return nil, nil, fmt.Errorf("parse app price included resources: %w", err)
	}

	for _, item := range included {
		switch item.Type {
		case string(asc.ResourceTypeAppPricePoints):
			var attrs asc.AppPricePointV3Attributes
			if err := json.Unmarshal(item.Attributes, &attrs); err != nil {
				continue
			}
			values[strings.TrimSpace(item.ID)] = attrs
		case string(asc.ResourceTypeTerritories):
			var attrs struct {
				Currency string `json:"currency"`
			}
			if err := json.Unmarshal(item.Attributes, &attrs); err != nil {
				continue
			}
			if currency := strings.TrimSpace(attrs.Currency); currency != "" {
				currencies[strings.ToUpper(strings.TrimSpace(item.ID))] = currency
			}
		}
	}

	return values, currencies, nil
}

func resolvedAppPriceCandidateFromResource(
	item asc.Resource[asc.AppPriceV2Attributes],
	values map[string]asc.AppPricePointV3Attributes,
	currencies map[string]string,
) (appPriceEntry, shared.ResolvedPriceRow, bool) {
	territoryID := strings.ToUpper(strings.TrimSpace(appPriceRelationshipID(item.Relationships, "territory")))
	pricePointID := strings.TrimSpace(appPriceRelationshipID(item.Relationships, "appPricePoint"))
	entry := newAppPriceEntry(
		territoryID,
		pricePointID,
		strings.TrimSpace(item.Attributes.StartDate),
		strings.TrimSpace(item.Attributes.EndDate),
		item.Attributes.Manual,
	)
	if territoryID == "" || pricePointID == "" {
		return entry, shared.ResolvedPriceRow{}, false
	}

	value, ok := values[pricePointID]
	if !ok || strings.TrimSpace(value.CustomerPrice) == "" {
		return entry, shared.ResolvedPriceRow{}, false
	}

	currency := currencies[territoryID]
	if currency == "" {
		currency = territoryID
	}

	return entry, shared.ResolvedPriceRow{
		Territory:     territoryID,
		PriceID:       strings.TrimSpace(item.ID),
		PricePointID:  pricePointID,
		CustomerPrice: strings.TrimSpace(value.CustomerPrice),
		Currency:      currency,
		Proceeds:      strings.TrimSpace(value.Proceeds),
		StartDate:     entry.StartDate,
		EndDate:       entry.EndDate,
		Manual:        resolvedAppBoolPtr(item.Attributes.Manual),
	}, true
}

func resolvedAppBoolPtr(value bool) *bool {
	v := value
	return &v
}
