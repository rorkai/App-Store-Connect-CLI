package subscriptions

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

type resolvedSubscriptionPriceCandidate struct {
	row       shared.ResolvedPriceRow
	startAt   *time.Time
	preserved bool
	// unreadable marks a price whose territory, price point or amount is missing.
	unreadable bool
}

// fetchResolvedSubscriptionPrices returns each territory's price that applies
// on date, a pricing date such as subscriptionPricingToday() or a scheduled
// start date. When some of those prices could not be read, it returns the others
// together with a *shared.UnreadablePricesError.
func fetchResolvedSubscriptionPrices(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	subscriptionID string,
	limit int,
	nextURL string,
	date time.Time,
	planType asc.SubscriptionPlanType,
	territory string,
) (*shared.ResolvedPricesResult, error) {
	return fetchResolvedSubscriptionPricesAndScheduled(ctx, d, client, subscriptionID, limit, nextURL, date, planType, territory, nil)
}

// scheduledSubscriptionPrices counts the prices that start after the resolved
// date.
type scheduledSubscriptionPrices struct {
	count int
	first string
}

func (s *scheduledSubscriptionPrices) add(page *asc.SubscriptionPricesResponse, date time.Time) {
	for _, price := range page.Data {
		startAt := parseSubscriptionPricingDate(price.Attributes.StartDate)
		if startAt == nil || !startAt.After(date) {
			continue
		}
		s.count++
		if start := strings.TrimSpace(price.Attributes.StartDate); s.first == "" || start < s.first {
			s.first = start
		}
	}
}

// fetchResolvedSubscriptionPricesAndScheduled is fetchResolvedSubscriptionPrices
// that also fills scheduled, when it is not nil.
func fetchResolvedSubscriptionPricesAndScheduled(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	subscriptionID string,
	limit int,
	nextURL string,
	date time.Time,
	planType asc.SubscriptionPlanType,
	territory string,
	scheduled *scheduledSubscriptionPrices,
) (*shared.ResolvedPricesResult, error) {
	if limit <= 0 {
		limit = 200
	}

	opts := []asc.SubscriptionPricesOption{
		asc.Limit[asc.SubscriptionPricesOption](limit),
		asc.NextURL[asc.SubscriptionPricesOption](nextURL),
		asc.WithSubscriptionPricesFields([]string{"startDate", "preserved", "planType", "territory", "subscriptionPricePoint"}),
		asc.WithSubscriptionPricesInclude([]string{"subscriptionPricePoint", "territory"}),
		asc.WithSubscriptionPricesPricePointFields([]string{"customerPrice", "proceeds", "proceedsYear2"}),
		asc.WithSubscriptionPricesTerritoryFields([]string{"currency"}),
	}
	if planType != "" {
		opts = append(opts, asc.WithSubscriptionPricesPlanType(planType))
	}
	if strings.TrimSpace(territory) != "" {
		opts = append(opts, asc.WithSubscriptionPricesTerritory(territory))
	}

	firstPage, err := shared.ReadWaitingOutRateLimit(ctx, d, func(requestCtx context.Context) (*asc.SubscriptionPricesResponse, error) {
		return client.GetSubscriptionPrices(requestCtx, subscriptionID, opts...)
	})
	if err != nil {
		return nil, err
	}

	candidates := make(map[string]resolvedSubscriptionPriceCandidate)
	if err := asc.PaginateEach(ctx, firstPage, func(_ context.Context, next string) (asc.PaginatedResponse, error) {
		query := resolvedSubscriptionPricesQuery(limit, planType, territory)
		canonical, err := client.ValidateNoRedirectReadContinuationQuery(ctx, next, "/v1/subscriptions/"+url.PathEscape(subscriptionID)+"/prices", url.Values{
			"filter[territory]": query["filter[territory]"], "filter[planType]": query["filter[planType]"], "filter[subscriptionPricePoint]": nil,
		})
		if err != nil {
			return nil, err
		}
		nextURL, err := mergeSubscriptionPricesNextQuery(canonical, query)
		if err != nil {
			return nil, err
		}
		return shared.ReadWaitingOutRateLimit(ctx, d, func(requestCtx context.Context) (*asc.SubscriptionPricesResponse, error) {
			return client.GetSubscriptionPrices(
				requestCtx,
				subscriptionID,
				asc.NextURL[asc.SubscriptionPricesOption](nextURL),
				asc.WithSubscriptionPricesFields([]string{"startDate", "preserved", "planType", "territory", "subscriptionPricePoint"}),
				asc.WithSubscriptionPricesInclude([]string{"subscriptionPricePoint", "territory"}),
				asc.WithSubscriptionPricesPricePointFields([]string{"customerPrice", "proceeds", "proceedsYear2"}),
				asc.WithSubscriptionPricesTerritoryFields([]string{"currency"}),
				asc.WithSubscriptionPricesPlanType(planType),
				asc.WithSubscriptionPricesTerritory(territory),
			)
		})
	}, func(page asc.PaginatedResponse) error {
		resp, ok := page.(*asc.SubscriptionPricesResponse)
		if !ok {
			return fmt.Errorf("unexpected subscription prices response type %T", page)
		}
		if scheduled != nil {
			scheduled.add(resp, date)
		}
		return consumeResolvedSubscriptionPricePage(candidates, resp, date, planType)
	}); err != nil {
		return nil, err
	}

	rows := make([]shared.ResolvedPriceRow, 0, len(candidates))
	var unreadable []string
	for _, candidate := range candidates {
		if candidate.unreadable {
			unreadable = append(unreadable, candidate.row.PriceID)
			continue
		}
		rows = append(rows, candidate.row)
	}
	shared.SortResolvedPrices(rows)
	result := &shared.ResolvedPricesResult{Prices: rows}
	if len(unreadable) > 0 {
		slices.Sort(unreadable)
		return result, &shared.UnreadablePricesError{IDs: unreadable}
	}
	return result, nil
}

func resolvedSubscriptionPricesQuery(limit int, planType asc.SubscriptionPlanType, territory string) url.Values {
	values := url.Values{}
	values.Set("include", "subscriptionPricePoint,territory")
	values.Set("fields[subscriptionPrices]", "startDate,preserved,planType,territory,subscriptionPricePoint")
	values.Set("fields[subscriptionPricePoints]", "customerPrice,proceeds,proceedsYear2")
	values.Set("fields[territories]", "currency")
	if limit > 0 {
		values.Set("limit", fmt.Sprintf("%d", limit))
	}
	if planType != "" {
		values.Set("filter[planType]", string(planType))
	}
	if strings.TrimSpace(territory) != "" {
		values.Set("filter[territory]", strings.ToUpper(strings.TrimSpace(territory)))
	}
	return values
}

// consumeResolvedSubscriptionPricePage records the prices on page that have
// started on date, a pricing date as midnight UTC.
func consumeResolvedSubscriptionPricePage(
	candidates map[string]resolvedSubscriptionPriceCandidate,
	page *asc.SubscriptionPricesResponse,
	date time.Time,
	planType asc.SubscriptionPlanType,
) error {
	if page == nil {
		return nil
	}

	values, currencies := parseSubscriptionPricesIncluded(page.Included)

	for _, price := range page.Data {
		territoryID := extractSubscriptionPriceRelationshipID(price, "territory")
		pricePointID := extractSubscriptionPriceRelationshipID(price, "subscriptionPricePoint")
		value := values[pricePointID]

		startAt := parseSubscriptionPricingDate(price.Attributes.StartDate)
		if !shared.PriceActiveOn(startAt, nil, date) {
			continue
		}

		territoryID = strings.ToUpper(strings.TrimSpace(territoryID))
		rowPlanType := strings.TrimSpace(string(price.Attributes.PlanType))
		if rowPlanType == "" {
			rowPlanType = strings.TrimSpace(string(planType))
		}
		currency := currencies[territoryID]
		if currency == "" {
			currency = territoryToCurrency(territoryID)
		}

		candidate := resolvedSubscriptionPriceCandidate{
			row: shared.ResolvedPriceRow{
				Territory:     territoryID,
				PlanType:      rowPlanType,
				PriceID:       strings.TrimSpace(price.ID),
				PricePointID:  strings.TrimSpace(pricePointID),
				CustomerPrice: value.CustomerPrice,
				Currency:      currency,
				Proceeds:      value.Proceeds,
				ProceedsYear2: value.ProceedsYear2,
				StartDate:     strings.TrimSpace(price.Attributes.StartDate),
				Preserved:     boolPtr(price.Attributes.Preserved),
			},
			startAt:    startAt,
			preserved:  price.Attributes.Preserved,
			unreadable: territoryID == "" || value.CustomerPrice == "",
		}

		candidateKey := resolvedSubscriptionPriceCandidateKey(territoryID, rowPlanType)
		if territoryID == "" {
			candidateKey = "unreadable price " + price.ID
		}
		existing, ok := candidates[candidateKey]
		if !ok || subscriptionResolvedCandidateIsNewer(candidate, existing) {
			candidates[candidateKey] = candidate
		}
	}

	return nil
}

func resolvedSubscriptionPriceCandidateKey(territoryID, planType string) string {
	normalizedPlanType := strings.ToUpper(strings.TrimSpace(planType))
	if normalizedPlanType == "" {
		return territoryID
	}
	return territoryID + "\x00" + normalizedPlanType
}

func subscriptionResolvedCandidateIsNewer(candidate, existing resolvedSubscriptionPriceCandidate) bool {
	if candidate.startAt == nil || existing.startAt == nil {
		if candidate.startAt != nil {
			return true
		}
		if existing.startAt != nil {
			return false
		}
	} else if candidate.startAt.After(*existing.startAt) {
		return true
	} else if candidate.startAt.Before(*existing.startAt) {
		return false
	}
	if candidate.preserved != existing.preserved {
		return !candidate.preserved && existing.preserved
	}
	return candidate.row.PriceID < existing.row.PriceID
}

func extractSubscriptionPriceRelationshipID(price asc.Resource[asc.SubscriptionPriceAttributes], key string) string {
	if len(price.Relationships) == 0 {
		return ""
	}

	var rels map[string]json.RawMessage
	if err := json.Unmarshal(price.Relationships, &rels); err != nil {
		return ""
	}

	rawRelationship, ok := rels[key]
	if !ok {
		return ""
	}

	var relationship struct {
		Data asc.ResourceData `json:"data"`
	}
	if err := json.Unmarshal(rawRelationship, &relationship); err != nil {
		return ""
	}

	return strings.TrimSpace(relationship.Data.ID)
}

func boolPtr(value bool) *bool {
	v := value
	return &v
}
