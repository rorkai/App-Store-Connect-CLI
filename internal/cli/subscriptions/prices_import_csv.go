package subscriptions

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

type subscriptionPriceImportCSVRow struct {
	row                  int
	territory            string
	currencyCode         string
	price                string
	startDate            string
	preserveSet          bool
	preserveCurrentPrice bool
	pricePointID         string
	planType             asc.SubscriptionPlanType
}

type subscriptionPriceImportResolvedRow struct {
	row                  int
	territoryID          string
	price                string
	priceKey             string
	startDate            string
	preserveSet          bool
	preserveCurrentPrice bool
	pricePointID         string
	planType             asc.SubscriptionPlanType
}

type subscriptionPricePointLookupCall struct {
	done   chan struct{}
	prices map[string][]string
	err    error
}

type subscriptionPricePointLookupCache struct {
	mu          sync.Mutex
	byTerritory map[string]map[string][]string
	inFlight    map[string]*subscriptionPricePointLookupCall
	rateLimited map[string]error
}

var subscriptionPricesImportKnownColumns = map[string]string{
	"territory":              "territory",
	"countries_or_regions":   "territory",
	"country_or_region":      "territory",
	"currency_code":          "currency_code",
	"price":                  "price",
	"start_date":             "start_date",
	"preserved":              "preserved",
	"preserve_current_price": "preserve_current_price",
	"price_point_id":         "price_point_id",
	"plan_type":              "plan_type",
}

func subscriptionImportCSVOpenError(err error) error {
	code, ok := shared.LocalFileDiagnostic(err, "")
	if !ok {
		return err
	}
	const hint = "Check that --input points to an existing CSV file you can read."
	return shared.WithJSONRecoveryHint(shared.WithDiagnostic(shared.NewValidationError(err), code, "--input"), hint)
}

func readSubscriptionPricesImportCSV(d *shared.Deps, path string) ([]subscriptionPriceImportCSVRow, error) {
	file, err := shared.OpenExistingNoFollow(d.OSPath(path))
	if err != nil {
		return nil, subscriptionImportCSVOpenError(err)
	}
	defer file.Close()

	reader := csv.NewReader(file)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	header, err := reader.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, d.UsageError("CSV file is empty")
		}
		return nil, fmt.Errorf("read header: %w", err)
	}

	columnIdx, err := parseSubscriptionPricesImportCSVHeader(d, header)
	if err != nil {
		return nil, err
	}

	rows := make([]subscriptionPriceImportCSVRow, 0)
	dataRowNumber := 0
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read csv: %w", err)
		}
		if record == nil || isSubscriptionPricesImportRecordEmpty(record) {
			continue
		}
		dataRowNumber++
		if err := rejectSurplusImportValues(d, record, len(header), dataRowNumber); err != nil {
			return nil, err
		}

		row, rowErr := parseSubscriptionPricesImportCSVRow(d, record, columnIdx, dataRowNumber)
		if rowErr != nil {
			return nil, rowErr
		}
		rows = append(rows, row)
	}

	return rows, nil
}

// rejectSurplusImportValues refuses a row with values past the last header
// column, such as an unquoted 4,99, whose second half would be dropped.
func rejectSurplusImportValues(d *shared.Deps, record []string, columns, rowNumber int) error {
	if len(record) > columns && !isSubscriptionPricesImportRecordEmpty(record[columns:]) {
		return d.InvalidUsageErrorf("row %d has more values than the header has columns; write decimals with a point and put quotes around a value that contains a comma", rowNumber)
	}
	return nil
}

func parseSubscriptionPricesImportCSVHeader(d *shared.Deps, header []string) (map[string]int, error) {
	if len(header) == 0 {
		return nil, d.MissingUsageError("CSV header row is required")
	}

	knownIdx := make(map[string]int)
	for idx, raw := range header {
		normalized := normalizeSubscriptionPricesImportHeader(raw)
		canonical, ok := subscriptionPricesImportKnownColumns[normalized]
		if !ok {
			continue
		}
		if _, exists := knownIdx[canonical]; exists {
			return nil, d.InvalidUsageErrorf("duplicate CSV column %q", canonical)
		}
		knownIdx[canonical] = idx
	}

	if _, ok := knownIdx["territory"]; !ok {
		return nil, d.MissingUsageError(`CSV header must include required column "territory"`)
	}
	if _, ok := knownIdx["price"]; !ok {
		return nil, d.MissingUsageError(`CSV header must include required column "price"`)
	}
	return knownIdx, nil
}

func parseSubscriptionPricesImportCSVRow(d *shared.Deps, record []string, columnIdx map[string]int, rowNumber int) (subscriptionPriceImportCSVRow, error) {
	get := func(col string) string {
		idx, ok := columnIdx[col]
		if !ok || idx < 0 || idx >= len(record) {
			return ""
		}
		return strings.TrimSpace(record[idx])
	}

	startDate := strings.TrimSpace(get("start_date"))
	if startDate != "" {
		normalized, err := normalizeSubscriptionPriceImportDate(startDate)
		if err != nil {
			return subscriptionPriceImportCSVRow{}, d.UsageErr(fmt.Errorf("row %d: %w", rowNumber, err))
		}
		startDate = normalized
	}

	currencyCode := strings.ToUpper(strings.TrimSpace(get("currency_code")))
	if currencyCode != "" && !isISO4217Code(currencyCode) {
		return subscriptionPriceImportCSVRow{}, d.InvalidUsageErrorf("row %d: currency_code must be a 3-letter ISO 4217 code", rowNumber)
	}

	preserved, preservedSet, err := parseSubscriptionPriceImportBool(get("preserved"))
	if err != nil {
		return subscriptionPriceImportCSVRow{}, d.InvalidUsageErrorf("row %d: preserved must be true or false", rowNumber)
	}
	preserveCurrentPrice, preserveCurrentPriceSet, err := parseSubscriptionPriceImportBool(get("preserve_current_price"))
	if err != nil {
		return subscriptionPriceImportCSVRow{}, d.InvalidUsageErrorf("row %d: preserve_current_price must be true or false", rowNumber)
	}
	switch {
	case preservedSet && preserveCurrentPriceSet && preserved != preserveCurrentPrice:
		return subscriptionPriceImportCSVRow{}, d.InvalidUsageErrorf("row %d: preserved and preserve_current_price must match when both are provided", rowNumber)
	case preserveCurrentPriceSet:
		preserved = preserveCurrentPrice
		preservedSet = true
	}

	planType := asc.SubscriptionPlanType("")
	if value := get("plan_type"); value != "" {
		planType, err = normalizeSubscriptionPlanType(value)
		if err != nil {
			return subscriptionPriceImportCSVRow{}, d.InvalidUsageErrorf("row %d: plan_type must be one of: MONTHLY, UPFRONT", rowNumber)
		}
	}

	return subscriptionPriceImportCSVRow{
		row:                  rowNumber,
		territory:            get("territory"),
		currencyCode:         currencyCode,
		price:                get("price"),
		startDate:            startDate,
		preserveSet:          preservedSet,
		preserveCurrentPrice: preserved,
		pricePointID:         strings.TrimSpace(get("price_point_id")),
		planType:             planType,
	}, nil
}

func resolveSubscriptionPriceImportRow(
	row subscriptionPriceImportCSVRow,
	defaultStartDate string,
	defaultPreserved bool,
	defaultPlanType asc.SubscriptionPlanType,
) (subscriptionPriceImportResolvedRow, error) {
	resolved := subscriptionPriceImportResolvedRow{
		row:                  row.row,
		price:                strings.TrimSpace(row.price),
		startDate:            row.startDate,
		preserveSet:          row.preserveSet,
		preserveCurrentPrice: row.preserveCurrentPrice,
		pricePointID:         strings.TrimSpace(row.pricePointID),
		planType:             subscriptionPriceImportRowPlanType(row, defaultPlanType),
	}

	if resolved.startDate == "" {
		resolved.startDate = defaultStartDate
	}
	if !resolved.preserveSet && defaultPreserved {
		resolved.preserveSet = true
		resolved.preserveCurrentPrice = true
	}

	territoryID, err := resolveSubscriptionPriceImportTerritoryID(row.territory)
	if err != nil {
		return resolved, err
	}
	resolved.territoryID = territoryID
	if err := validatePlanTypeTerritory(resolved.planType, territoryID, "territory"); err != nil {
		return resolved, err
	}

	priceKey, err := normalizeSubscriptionPriceImportPrice(resolved.price)
	if err != nil {
		return resolved, err
	}
	resolved.priceKey = priceKey

	return resolved, nil
}

func (c *subscriptionPricePointLookupCache) lookupPricePointID(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	subscriptionID string,
	row subscriptionPriceImportResolvedRow,
) (string, error) {
	territoryID := row.territoryID
	c.mu.Lock()
	if err := c.rateLimited[territoryID]; err != nil {
		c.mu.Unlock()
		return "", err
	}
	territoryPrices, ok := c.byTerritory[territoryID]
	var call *subscriptionPricePointLookupCall
	var owner bool
	if !ok {
		if c.inFlight == nil {
			c.inFlight = make(map[string]*subscriptionPricePointLookupCall)
		}
		if existing, inProgress := c.inFlight[territoryID]; inProgress {
			call = existing
		} else {
			call = &subscriptionPricePointLookupCall{done: make(chan struct{})}
			c.inFlight[territoryID] = call
			owner = true
		}
	}
	c.mu.Unlock()

	if !ok {
		if owner {
			byTerritory, err := fetchSubscriptionPricePointsByTerritory(ctx, d, client, subscriptionID, []string{territoryID})
			call.prices, call.err = byTerritory[territoryID], err
			c.mu.Lock()
			if call.err == nil {
				if c.byTerritory == nil {
					c.byTerritory = make(map[string]map[string][]string)
				}
				c.byTerritory[territoryID] = call.prices
			}
			delete(c.inFlight, territoryID)
			c.mu.Unlock()
			close(call.done)
		} else {
			select {
			case <-call.done:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		if call.err != nil {
			return "", call.err
		}
		territoryPrices = call.prices
	}

	ids := territoryPrices[row.priceKey]
	matched := slices.IndexFunc(ids, func(id string) bool { return samePricePointID(id, row.pricePointID) })
	switch {
	case len(ids) == 0 && row.pricePointID != "":
		return "", shared.NewValidationError(fmt.Errorf("row price %q was not found in subscription price points for territory %q, so price_point_id %q cannot belong to it; correct price or price_point_id in the row", row.price, territoryID, row.pricePointID))
	case len(ids) == 0:
		return "", shared.NewValidationError(fmt.Errorf("row price %q was not found in subscription price points for territory %q", row.price, territoryID))
	case row.pricePointID != "" && matched < 0:
		return "", shared.NewValidationError(fmt.Errorf("price_point_id %q is not this subscription's price point for price %q in territory %q, which is %s; correct price or price_point_id in the row", row.pricePointID, row.price, territoryID, strings.Join(ids, " or ")))
	case row.pricePointID != "":
		return ids[matched], nil
	case len(ids) == 1:
		return ids[0], nil
	default:
		return "", shared.NewValidationError(fmt.Errorf("row price %q matched multiple subscription price points in territory %q", row.price, territoryID))
	}
}

// prefetch reads the price points of a large import a few territories at a
// time. Rows report a read that ended in a rate limit, because asking again
// would only be rejected again. After any other failed read, they look their
// territory up alone.
func (c *subscriptionPricePointLookupCache) prefetch(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	subscriptionID string,
	territoryIDs []string,
	workers int,
) {
	if len(territoryIDs) <= pricePointTerritoriesPerRead {
		return
	}
	groups := slices.Collect(slices.Chunk(territoryIDs, pricePointTerritoriesPerRead))
	shared.RunBounded(len(groups), workers, func(i int) {
		byTerritory, err := fetchSubscriptionPricePointsByTerritory(ctx, d, client, subscriptionID, groups[i])
		c.mu.Lock()
		defer c.mu.Unlock()
		if shared.IsRateLimit(err) {
			if c.rateLimited == nil {
				c.rateLimited = make(map[string]error)
			}
			for _, territoryID := range groups[i] {
				c.rateLimited[territoryID] = err
			}
		}
		if err != nil {
			return
		}
		maps.Copy(c.byTerritory, byTerritory)
	})
}

// Small enough for a group to normally fit in one page of 8,000 price points.
const pricePointTerritoriesPerRead = 8

func fetchSubscriptionPricePointsByTerritory(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	subscriptionID string,
	territoryIDs []string,
) (map[string]map[string][]string, error) {
	byTerritory := make(map[string]map[string][]string, len(territoryIDs))
	for _, territoryID := range territoryIDs {
		byTerritory[territoryID] = make(map[string][]string)
	}
	territories := strings.Join(territoryIDs, ",")
	fields := []string{"customerPrice"}
	query := url.Values{
		"filter[territory]": []string{territories},
		"limit":             []string{"8000"},
	}
	var include []string
	if len(territoryIDs) > 1 {
		fields = append(fields, "territory")
		include = []string{"territory"}
		query.Set("include", "territory")
	}
	query.Set("fields[subscriptionPricePoints]", strings.Join(fields, ","))
	fetchPage := func(nextURL string) (*asc.SubscriptionPricePointsResponse, error) {
		if nextURL == "" {
			return shared.ReadWaitingOutRateLimit(ctx, d, func(requestCtx context.Context) (*asc.SubscriptionPricePointsResponse, error) {
				return client.GetSubscriptionPricePoints(
					requestCtx,
					subscriptionID,
					asc.WithSubscriptionPricePointsTerritories(territoryIDs),
					asc.WithSubscriptionPricePointsFields(fields),
					asc.WithSubscriptionPricePointsInclude(include),
					asc.WithSubscriptionPricePointsLimit(8000),
				)
			})
		}
		mergedNext, err := mergeSubscriptionPricesNextQuery(nextURL, query)
		if err != nil {
			return nil, err
		}
		return shared.ReadWaitingOutRateLimit(ctx, d, func(requestCtx context.Context) (*asc.SubscriptionPricePointsResponse, error) {
			return client.GetSubscriptionPricePoints(
				requestCtx,
				subscriptionID,
				asc.WithSubscriptionPricePointsNextURL(mergedNext),
			)
		})
	}

	firstPage, err := fetchPage("")
	if err != nil {
		return nil, fmt.Errorf("resolve price points for territory %q: %w", territories, err)
	}

	if err := asc.PaginateEach(
		ctx,
		firstPage,
		func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return fetchPage(nextURL)
		},
		func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.SubscriptionPricePointsResponse)
			if !ok {
				return fmt.Errorf("unexpected response type %T", page)
			}
			for _, pricePoint := range resp.Data {
				territoryID := territoryIDs[0]
				if len(territoryIDs) > 1 {
					territoryID = shared.PricePointTerritoryID(pricePoint.Relationships)
				}
				priceByAmount, ok := byTerritory[territoryID]
				if !ok {
					return fmt.Errorf("price point %q returned unexpected territory %q", pricePoint.ID, territoryID)
				}
				priceKey, priceErr := normalizeSubscriptionPriceImportPrice(pricePoint.Attributes.CustomerPrice)
				if priceErr != nil {
					continue
				}
				id := strings.TrimSpace(pricePoint.ID)
				if id == "" {
					continue
				}
				priceByAmount[priceKey] = appendUniqueString(priceByAmount[priceKey], id)
			}
			return nil
		},
	); err != nil {
		return nil, fmt.Errorf("resolve price points for territory %q: %w", territories, err)
	}

	return byTerritory, nil
}

func resolveSubscriptionPriceImportTerritoryID(raw string) (string, error) {
	return ascterritory.Normalize(raw)
}

func normalizeSubscriptionPriceImportPrice(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("price is %w", inputerror.ErrRequired)
	}
	rat := new(big.Rat)
	if _, ok := rat.SetString(trimmed); !ok {
		return "", fmt.Errorf("price %q is not a valid numeric value", trimmed)
	}
	return rat.RatString(), nil
}

func normalizeSubscriptionPriceImportDate(value string) (string, error) {
	parsed, err := time.Parse("2006-01-02", strings.TrimSpace(value))
	if err != nil {
		return "", fmt.Errorf("start_date must be in YYYY-MM-DD format")
	}
	return parsed.Format("2006-01-02"), nil
}

func parseSubscriptionPriceImportBool(value string) (bool, bool, error) {
	trimmed := strings.TrimSpace(strings.ToLower(value))
	switch trimmed {
	case "":
		return false, false, nil
	case "true":
		return true, true, nil
	case "false":
		return false, true, nil
	default:
		return false, false, fmt.Errorf("must be true or false")
	}
}

func normalizeSubscriptionPricesImportHeader(raw string) string {
	trimmed := strings.TrimSpace(strings.ToLower(raw))
	if trimmed == "" {
		return ""
	}

	var builder strings.Builder
	lastUnderscore := false
	for _, r := range trimmed {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			builder.WriteRune(r)
			lastUnderscore = false
		default:
			if !lastUnderscore {
				builder.WriteRune('_')
				lastUnderscore = true
			}
		}
	}

	return strings.Trim(builder.String(), "_")
}

func isSubscriptionPricesImportRecordEmpty(record []string) bool {
	for _, item := range record {
		if strings.TrimSpace(item) != "" {
			return false
		}
	}
	return true
}

func isISO4217Code(value string) bool {
	if len(value) != 3 {
		return false
	}
	for _, r := range value {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

func appendUniqueString(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	values = append(values, value)
	sort.Strings(values)
	return values
}

func fetchSubscriptionPriceImportCurrencies(ctx context.Context, d *shared.Deps, client *asc.Client) (map[string]string, error) {
	ctx = asc.WithNoRedirectReads(ctx)
	first, err := shared.ReadWaitingOutRateLimit(ctx, d, func(requestCtx context.Context) (*asc.TerritoriesResponse, error) {
		return client.GetTerritories(requestCtx, asc.WithTerritoriesFields([]string{"currency"}), asc.Limit[asc.TerritoriesOption](200))
	})
	if err != nil {
		return nil, err
	}
	pages, err := asc.PaginateAll(ctx, first, func(_ context.Context, next string) (asc.PaginatedResponse, error) {
		canonical, err := client.ValidateNoRedirectReadContinuation(ctx, next, "/v1/territories")
		if err != nil {
			return nil, err
		}
		return shared.ReadWaitingOutRateLimit(ctx, d, func(requestCtx context.Context) (*asc.TerritoriesResponse, error) {
			return client.GetTerritories(requestCtx, asc.NextURL[asc.TerritoriesOption](canonical))
		})
	})
	if err != nil {
		return nil, err
	}
	territories, ok := pages.(*asc.TerritoriesResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected territories response type %T", pages)
	}
	currencies := make(map[string]string, len(territories.Data))
	for _, territory := range territories.Data {
		currencies[strings.ToUpper(strings.TrimSpace(territory.ID))] = strings.ToUpper(strings.TrimSpace(territory.Attributes.Currency))
	}
	return currencies, nil
}

func subscriptionPriceImportRowPlanType(row subscriptionPriceImportCSVRow, defaultPlanType asc.SubscriptionPlanType) asc.SubscriptionPlanType {
	switch {
	case row.planType != "":
		return row.planType
	case defaultPlanType != "":
		return defaultPlanType
	default:
		return asc.SubscriptionPlanTypeUpfront
	}
}

func subscriptionPriceImportStatePlanFilter(rows []subscriptionPriceImportCSVRow, defaultPlanType asc.SubscriptionPlanType) asc.SubscriptionPlanType {
	filter := asc.SubscriptionPlanType("")
	for _, row := range rows {
		planType := subscriptionPriceImportRowPlanType(row, defaultPlanType)
		if filter != "" && filter != planType {
			return asc.SubscriptionPlanTypeMonthly + "," + asc.SubscriptionPlanTypeUpfront
		}
		filter = planType
	}
	if filter == "" {
		return asc.SubscriptionPlanTypeUpfront
	}
	return filter
}

// samePricePointID reports whether two IDs name the same price point, also when
// the same Apple payload is encoded with other padding or alphabet.
func samePricePointID(a, b string) bool {
	if a == b {
		return true
	}
	decodedA, okA := shared.DecodePriceID(a)
	decodedB, okB := shared.DecodePriceID(b)
	return okA && okB && decodedA == decodedB && decodedA.PricePointID != ""
}
