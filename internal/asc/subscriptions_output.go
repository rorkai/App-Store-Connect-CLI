package asc

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// SubscriptionIntroductoryOfferCreateSummary describes a single-territory,
// multi-territory, or all-territories introductory-offer create operation.
// AvailabilityID names a subscriptionAvailabilities resource and
// PlanAvailabilityID a subscriptionPlanAvailabilities one.
type SubscriptionIntroductoryOfferCreateSummary struct {
	SubscriptionID     string                                              `json:"subscriptionId"`
	AvailabilityID     string                                              `json:"availabilityId,omitempty"`
	PlanAvailabilityID string                                              `json:"planAvailabilityId,omitempty"`
	Territory          string                                              `json:"territory,omitempty"`
	Territories        []string                                            `json:"territories,omitempty"`
	AllTerritories     bool                                                `json:"allTerritories"`
	DryRun             bool                                                `json:"dryRun"`
	ContinueOnError    bool                                                `json:"continueOnError"`
	Total              int                                                 `json:"total"`
	Created            int                                                 `json:"created"`
	Skipped            int                                                 `json:"skipped"`
	Failed             int                                                 `json:"failed"`
	Skips              []SubscriptionIntroductoryOfferCreateSummarySkip    `json:"skips,omitempty"`
	Failures           []SubscriptionIntroductoryOfferCreateSummaryFailure `json:"failures,omitempty"`
}

// SubscriptionIntroductoryOfferCreateSummarySkip records an existing offer
// that was not recreated in a multi-territory operation.
type SubscriptionIntroductoryOfferCreateSummarySkip struct {
	Territory string `json:"territory"`
	Reason    string `json:"reason"`
}

// SubscriptionIntroductoryOfferCreateSummaryFailure records a territory that
// could not be processed.
type SubscriptionIntroductoryOfferCreateSummaryFailure struct {
	Territory string `json:"territory"`
	Error     string `json:"error"`
}

// SubscriptionIntroductoryOfferBulkFailure records an introductory offer that
// could not be updated or deleted in a bulk operation.
type SubscriptionIntroductoryOfferBulkFailure struct {
	OfferID   string `json:"offerId"`
	Territory string `json:"territory,omitempty"`
	Error     string `json:"error"`
}

// SubscriptionIntroductoryOfferBulkSkip records an ended introductory offer
// that a bulk update left unchanged.
type SubscriptionIntroductoryOfferBulkSkip struct {
	OfferID   string `json:"offerId"`
	Territory string `json:"territory,omitempty"`
	Reason    string `json:"reason"`
}

// SubscriptionIntroductoryOfferUpdateSummary describes a bulk introductory-offer
// update operation.
type SubscriptionIntroductoryOfferUpdateSummary struct {
	SubscriptionID  string                                     `json:"subscriptionId"`
	Territories     []string                                   `json:"territories,omitempty"`
	AllTerritories  bool                                       `json:"allTerritories"`
	EndDate         string                                     `json:"endDate,omitempty"`
	DryRun          bool                                       `json:"dryRun"`
	ContinueOnError bool                                       `json:"continueOnError"`
	Total           int                                        `json:"total"`
	Updated         int                                        `json:"updated"`
	Skipped         int                                        `json:"skipped"`
	Failed          int                                        `json:"failed"`
	Skips           []SubscriptionIntroductoryOfferBulkSkip    `json:"skips,omitempty"`
	Failures        []SubscriptionIntroductoryOfferBulkFailure `json:"failures,omitempty"`
}

// SubscriptionIntroductoryOfferDeleteSummary describes a bulk introductory-offer
// delete operation.
type SubscriptionIntroductoryOfferDeleteSummary struct {
	SubscriptionID  string                                     `json:"subscriptionId"`
	Territories     []string                                   `json:"territories,omitempty"`
	AllTerritories  bool                                       `json:"allTerritories"`
	DryRun          bool                                       `json:"dryRun"`
	ContinueOnError bool                                       `json:"continueOnError"`
	Total           int                                        `json:"total"`
	Deleted         int                                        `json:"deleted"`
	Failed          int                                        `json:"failed"`
	Failures        []SubscriptionIntroductoryOfferBulkFailure `json:"failures,omitempty"`

	// RemainingTerritories still have a targeted offer after a partial failure.
	RemainingTerritories []string `json:"remainingTerritories,omitempty"`
}

func subscriptionGroupsRows(resp *SubscriptionGroupsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Reference Name"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.ReferenceName),
		})
	}
	return headers, rows
}

func subscriptionGroupVersionsRows(resp *SubscriptionGroupVersionsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Version", "State"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			attributeCell(item, "version", item.Attributes.Version),
			item.Attributes.State,
		})
	}
	return headers, rows
}

func subscriptionGroupLocalizationsV2Rows(resp *SubscriptionGroupLocalizationsV2Response) ([]string, [][]string) {
	headers := []string{"ID", "Locale", "Name", "Custom App Name"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			item.Attributes.Locale,
			compactWhitespace(item.Attributes.Name),
			compactWhitespace(item.Attributes.CustomAppName),
		})
	}
	return headers, rows
}

func subscriptionsRows(resp *SubscriptionsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Name", "Product ID", "Period", "State", "Markets", "Multi-seat Status"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		markets := ""
		if item.Attributes.MarketSettings != nil {
			markets = strings.Join(*item.Attributes.MarketSettings, ", ")
		}
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.Name),
			item.Attributes.ProductID,
			item.Attributes.SubscriptionPeriod,
			item.Attributes.State,
			markets,
			formatOptionalString(item.Attributes.MultiSeatStatus),
		})
	}
	return headers, rows
}

func subscriptionVersionsRows(resp *SubscriptionVersionsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Version", "State"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{item.ID, attributeCell(item, "version", item.Attributes.Version), string(item.Attributes.State)})
	}
	return headers, rows
}

func subscriptionLocalizationsV2Rows(resp *SubscriptionLocalizationsV2Response) ([]string, [][]string) {
	return localeNameDescriptionRows(resp.Data, func(a SubscriptionLocalizationV2Attributes) (string, string, string) {
		return a.Locale, a.Name, a.Description
	})
}

func subscriptionImagesV2Rows(resp *SubscriptionImagesV2Response) ([]string, [][]string) {
	headers := []string{"ID", "File Name", "File Size", "State"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		state := ""
		if item.Attributes.AssetDeliveryState != nil && item.Attributes.AssetDeliveryState.State != nil {
			state = *item.Attributes.AssetDeliveryState.State
		}
		rows = append(rows, []string{item.ID, item.Attributes.FileName, attributeCell(item, "fileSize", item.Attributes.FileSize), state})
	}
	return headers, rows
}

func subscriptionPriceRows(resp *SubscriptionPriceResponse) ([]string, [][]string) {
	headers := []string{"ID", "Start Date", "Preserved"}
	preserved := ""
	if value, ok := resp.Data.Attributes.PreservedValue(); ok {
		preserved = fmt.Sprintf("%t", value)
	}
	rows := [][]string{{
		resp.Data.ID,
		resp.Data.Attributes.StartDate,
		preserved,
	}}
	return headers, rows
}

func subscriptionPricesRows(resp *SubscriptionPricesResponse) ([]string, [][]string, error) {
	included, err := subscriptionPriceIncludedAttributes(resp.Included)
	if err != nil {
		return nil, nil, err
	}
	showCurrency := includedHasAttribute(included, ResourceTypeTerritories, "currency")
	showCustomerPrice := includedHasAttribute(included, ResourceTypeSubscriptionPricePoints, "customerPrice")
	showProceeds := includedHasAttribute(included, ResourceTypeSubscriptionPricePoints, "proceeds")
	showProceedsYear2 := includedHasAttribute(included, ResourceTypeSubscriptionPricePoints, "proceedsYear2")
	showPricePointTerritory := false
	showEqualizations := false
	showAdjustedEqualizations := false
	showAdditionalTiers := false
	additionalTiers := make([]string, len(resp.Data))
	pricePointRelationships := make([]subscriptionPricePointIncludedRelationships, len(resp.Data))

	for index, item := range resp.Data {
		_, pricePointID, err := subscriptionPriceRelationshipIDs(item.Relationships)
		if err != nil {
			return nil, nil, err
		}
		var relationships SubscriptionPriceRelationships
		if len(item.Relationships) > 0 {
			if err := json.Unmarshal(item.Relationships, &relationships); err != nil {
				return nil, nil, err
			}
		}
		if tiers := relationships.AdditionalPriceTiers; tiers != nil && tiers.Data != nil {
			showAdditionalTiers = true
			var labels []string
			for _, tier := range tiers.Data {
				label := tier.ID
				resource := included[ResourceType("subscriptionPriceTiers")][tier.ID]
				var quantity int
				if raw := resource.Attributes["minQuantity"]; len(raw) > 0 && json.Unmarshal(raw, &quantity) == nil {
					label = fmt.Sprintf("%s (%d+)", label, quantity)
				}
				_, point, err := subscriptionPriceRelationshipIDs(resource.Relationships)
				if err != nil {
					return nil, nil, err
				}
				if point != "" {
					label += " [price point " + point + "]"
				}
				labels = append(labels, label)
			}
			additionalTiers[index] = strings.Join(labels, ", ")
		}
		pricePointRelationships[index].Territory, pricePointRelationships[index].HasTerritory = includedPricePointRelationshipValue(included, pricePointID, "territory")
		pricePointRelationships[index].Equalizations, pricePointRelationships[index].HasEqualizations = includedPricePointRelationshipValue(included, pricePointID, "equalizations")
		pricePointRelationships[index].AdjustedEqualizations, pricePointRelationships[index].HasAdjustedEqualizations = includedPricePointRelationshipValue(included, pricePointID, "adjustedEqualizations")
		showPricePointTerritory = pricePointRelationships[index].HasTerritory || showPricePointTerritory
		showEqualizations = pricePointRelationships[index].HasEqualizations || showEqualizations
		showAdjustedEqualizations = pricePointRelationships[index].HasAdjustedEqualizations || showAdjustedEqualizations
	}

	headers := []string{"ID", "Territory", "Price Point", "Plan Type", "Start Date", "Preserved"}
	if showCurrency {
		headers = append(headers, "Currency")
	}
	if showCustomerPrice {
		headers = append(headers, "Customer Price")
	}
	if showProceeds {
		headers = append(headers, "Proceeds")
	}
	if showProceedsYear2 {
		headers = append(headers, "Proceeds Y2")
	}
	if showPricePointTerritory {
		headers = append(headers, "Price Point Territory ID")
	}
	if showEqualizations {
		headers = append(headers, "Equalizations URL")
	}
	if showAdjustedEqualizations {
		headers = append(headers, "Adjusted Equalizations URL")
	}

	if showAdditionalTiers {
		headers = append(headers, "Additional Price Tiers")
	}

	rows := make([][]string, 0, len(resp.Data))
	for index, item := range resp.Data {
		territoryID, pricePointID, err := subscriptionPriceRelationshipIDs(item.Relationships)
		if err != nil {
			return nil, nil, err
		}
		preserved := ""
		if value, ok := item.Attributes.PreservedValue(); ok {
			preserved = fmt.Sprintf("%t", value)
		}
		row := []string{
			item.ID,
			territoryID,
			pricePointID,
			string(item.Attributes.PlanType),
			item.Attributes.StartDate,
			preserved,
		}
		if showCurrency {
			row = append(row, includedAttributeValue(included, ResourceTypeTerritories, territoryID, "currency"))
		}
		if showCustomerPrice {
			row = append(row, includedAttributeValue(included, ResourceTypeSubscriptionPricePoints, pricePointID, "customerPrice"))
		}
		if showProceeds {
			row = append(row, includedAttributeValue(included, ResourceTypeSubscriptionPricePoints, pricePointID, "proceeds"))
		}
		if showProceedsYear2 {
			row = append(row, includedAttributeValue(included, ResourceTypeSubscriptionPricePoints, pricePointID, "proceedsYear2"))
		}
		if showPricePointTerritory {
			row = append(row, pricePointRelationships[index].Territory)
		}
		if showEqualizations {
			row = append(row, pricePointRelationships[index].Equalizations)
		}
		if showAdjustedEqualizations {
			row = append(row, pricePointRelationships[index].AdjustedEqualizations)
		}
		if showAdditionalTiers {
			row = append(row, additionalTiers[index])
		}
		rows = append(rows, row)
	}
	return headers, rows, nil
}

func subscriptionAvailabilityRows(resp *SubscriptionAvailabilityResponse) ([]string, [][]string) {
	headers := []string{"ID", "Available In New Territories"}
	rows := [][]string{{
		resp.Data.ID,
		attributeCell(resp.Data, "availableInNewTerritories", resp.Data.Attributes.AvailableInNewTerritories),
	}}
	return headers, rows
}

func subscriptionGracePeriodRows(resp *SubscriptionGracePeriodResponse) ([]string, [][]string) {
	headers := []string{"ID", "Opt In", "Sandbox Opt In", "Duration", "Renewal Type"}
	rows := [][]string{{
		resp.Data.ID,
		attributeCell(resp.Data, "optIn", resp.Data.Attributes.OptIn),
		attributeCell(resp.Data, "sandboxOptIn", resp.Data.Attributes.SandboxOptIn),
		resp.Data.Attributes.Duration,
		resp.Data.Attributes.RenewalType,
	}}
	return headers, rows
}

func subscriptionIntroductoryOfferCreateSummaryRows(summary *SubscriptionIntroductoryOfferCreateSummary) ([]string, [][]string) {
	headers := []string{"Subscription ID"}
	row := []string{summary.SubscriptionID}
	if summary.AvailabilityID != "" {
		headers = append(headers, "Availability ID")
		row = append(row, summary.AvailabilityID)
	}
	if summary.PlanAvailabilityID != "" {
		headers = append(headers, "Plan Availability ID")
		row = append(row, summary.PlanAvailabilityID)
	}
	if summary.Territory != "" {
		headers = append(headers, "Territory")
		row = append(row, summary.Territory)
	}
	if len(summary.Territories) > 0 {
		headers = append(headers, "Territories")
		row = append(row, strings.Join(summary.Territories, ","))
	}
	headers = append(headers, "Dry Run", "Total", "Created", "Skipped", "Failed")
	row = append(
		row,
		fmt.Sprintf("%t", summary.DryRun),
		fmt.Sprintf("%d", summary.Total),
		fmt.Sprintf("%d", summary.Created),
		fmt.Sprintf("%d", summary.Skipped),
		fmt.Sprintf("%d", summary.Failed),
	)
	return headers, [][]string{row}
}

func subscriptionIntroductoryOfferCreateSummarySkipRows(summary *SubscriptionIntroductoryOfferCreateSummary) ([]string, [][]string) {
	rows := make([][]string, 0, len(summary.Skips))
	for _, skip := range summary.Skips {
		rows = append(rows, []string{skip.Territory, skip.Reason})
	}
	return []string{"Skipped Territory", "Reason"}, rows
}

func subscriptionIntroductoryOfferCreateSummaryFailureRows(summary *SubscriptionIntroductoryOfferCreateSummary) ([]string, [][]string) {
	rows := make([][]string, 0, len(summary.Failures))
	for _, failure := range summary.Failures {
		rows = append(rows, []string{failure.Territory, failure.Error})
	}
	return []string{"Failed Territory", "Error"}, rows
}

func subscriptionIntroductoryOfferUpdateSummaryRows(summary *SubscriptionIntroductoryOfferUpdateSummary) ([]string, [][]string) {
	headers := []string{"Subscription ID"}
	row := []string{summary.SubscriptionID}
	if len(summary.Territories) > 0 {
		headers = append(headers, "Territories")
		row = append(row, strings.Join(summary.Territories, ","))
	}
	if summary.EndDate != "" {
		headers = append(headers, "End Date")
		row = append(row, summary.EndDate)
	}
	headers = append(headers, "Dry Run", "Total", "Updated", "Skipped", "Failed")
	row = append(
		row,
		fmt.Sprintf("%t", summary.DryRun),
		fmt.Sprintf("%d", summary.Total),
		fmt.Sprintf("%d", summary.Updated),
		fmt.Sprintf("%d", summary.Skipped),
		fmt.Sprintf("%d", summary.Failed),
	)
	return headers, [][]string{row}
}

func subscriptionIntroductoryOfferBulkSkipRows(skips []SubscriptionIntroductoryOfferBulkSkip) ([]string, [][]string) {
	rows := make([][]string, 0, len(skips))
	for _, skip := range skips {
		rows = append(rows, []string{skip.OfferID, skip.Territory, skip.Reason})
	}
	return []string{"Skipped Offer ID", "Territory", "Reason"}, rows
}

func subscriptionIntroductoryOfferDeleteSummaryRows(summary *SubscriptionIntroductoryOfferDeleteSummary) ([]string, [][]string) {
	headers := []string{"Subscription ID"}
	row := []string{summary.SubscriptionID}
	if len(summary.Territories) > 0 {
		headers = append(headers, "Territories")
		row = append(row, strings.Join(summary.Territories, ","))
	}
	headers = append(headers, "Dry Run", "Total", "Deleted", "Failed")
	row = append(
		row,
		fmt.Sprintf("%t", summary.DryRun),
		fmt.Sprintf("%d", summary.Total),
		fmt.Sprintf("%d", summary.Deleted),
		fmt.Sprintf("%d", summary.Failed),
	)
	if len(summary.RemainingTerritories) > 0 {
		headers = append(headers, "Remaining Territories")
		row = append(row, strings.Join(summary.RemainingTerritories, ","))
	}
	return headers, [][]string{row}
}

func subscriptionIntroductoryOfferBulkFailureRows(failures []SubscriptionIntroductoryOfferBulkFailure) ([]string, [][]string) {
	rows := make([][]string, 0, len(failures))
	for _, failure := range failures {
		rows = append(rows, []string{failure.OfferID, failure.Territory, failure.Error})
	}
	return []string{"Failed Offer ID", "Territory", "Error"}, rows
}

func subscriptionPriceRelationshipIDs(raw json.RawMessage) (string, string, error) {
	if len(raw) == 0 {
		return "", "", nil
	}
	var relationships SubscriptionPriceRelationships
	if err := json.Unmarshal(raw, &relationships); err != nil {
		return "", "", fmt.Errorf("decode subscription price relationships: %w", err)
	}
	territoryID := ""
	pricePointID := ""
	if relationships.Territory != nil {
		territoryID = relationships.Territory.Data.ID
	}
	if relationships.SubscriptionPricePoint != nil {
		pricePointID = relationships.SubscriptionPricePoint.Data.ID
	}
	return territoryID, pricePointID, nil
}

// subscriptionPriceIncludedAttributes indexes included resource attributes
// and relationships by resource type and ID so human-readable output can
// retain fields requested for included territories and price points.
type subscriptionPriceIncludedResource struct {
	Attributes    map[string]json.RawMessage
	Relationships json.RawMessage
}

type subscriptionPriceIncludedAttributesMap map[ResourceType]map[string]subscriptionPriceIncludedResource

type subscriptionPricePointIncludedRelationships struct {
	Territory                string
	Equalizations            string
	AdjustedEqualizations    string
	HasTerritory             bool
	HasEqualizations         bool
	HasAdjustedEqualizations bool
}

func subscriptionPriceIncludedAttributes(raw json.RawMessage) (subscriptionPriceIncludedAttributesMap, error) {
	resources := make(subscriptionPriceIncludedAttributesMap)
	if len(raw) == 0 {
		return resources, nil
	}

	var included []struct {
		Type          ResourceType               `json:"type"`
		ID            string                     `json:"id"`
		Attributes    map[string]json.RawMessage `json:"attributes"`
		Relationships json.RawMessage            `json:"relationships"`
	}
	if err := json.Unmarshal(raw, &included); err != nil {
		return nil, fmt.Errorf("decode subscription price included resources: %w", err)
	}
	for _, resource := range included {
		if _, ok := resources[resource.Type]; !ok {
			resources[resource.Type] = make(map[string]subscriptionPriceIncludedResource)
		}
		resources[resource.Type][resource.ID] = subscriptionPriceIncludedResource{
			Attributes:    resource.Attributes,
			Relationships: resource.Relationships,
		}
	}
	return resources, nil
}

func includedHasAttribute(included subscriptionPriceIncludedAttributesMap, resourceType ResourceType, name string) bool {
	for _, resource := range included[resourceType] {
		if _, ok := resource.Attributes[name]; ok {
			return true
		}
	}
	return false
}

func includedAttributeValue(included subscriptionPriceIncludedAttributesMap, resourceType ResourceType, id, name string) string {
	resource := included[resourceType][id]
	raw, ok := resource.Attributes[name]
	if !ok {
		return ""
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return value
}

func includedPricePointRelationshipValue(included subscriptionPriceIncludedAttributesMap, id, name string) (string, bool) {
	resource, ok := included[ResourceTypeSubscriptionPricePoints][id]
	if !ok || len(resource.Relationships) == 0 {
		return "", false
	}

	var relationships map[string]json.RawMessage
	if err := json.Unmarshal(resource.Relationships, &relationships); err != nil {
		return "", false
	}
	raw, ok := relationships[name]
	if !ok {
		return "", false
	}

	switch name {
	case "territory":
		var relationship Relationship
		if err := json.Unmarshal(raw, &relationship); err != nil {
			return "", true
		}
		return relationship.Data.ID, true
	case "equalizations", "adjustedEqualizations":
		var relationship SubscriptionPricePointLinkRelationship
		if err := json.Unmarshal(raw, &relationship); err != nil {
			return "", true
		}
		if relationship.Links.Related != "" {
			return relationship.Links.Related, true
		}
		return relationship.Links.Self, true
	default:
		return "", false
	}
}

func subscriptionPricePointsRows(resp *SubscriptionPricePointsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Customer Price", "Proceeds", "Proceeds Year 2"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{item.ID, item.Attributes.CustomerPrice, item.Attributes.Proceeds, item.Attributes.ProceedsYear2})
	}
	return headers, rows
}

func subscriptionIntroductoryOffersRows(resp *SubscriptionIntroductoryOffersResponse) ([]string, [][]string) {
	headers := []string{"ID", "Duration", "Mode", "Periods", "Start Date", "End Date", "Target Plan Type"}
	rows := make([][]string, 0, len(resp.Data))
	territories := make([]string, len(resp.Data))
	for i, item := range resp.Data {
		attrs := item.Attributes
		rows = append(rows, []string{item.ID, string(attrs.Duration), string(attrs.OfferMode), formatInt(attrs.NumberOfPeriods), attrs.StartDate, attrs.EndDate, string(attrs.TargetSubscriptionPlanType)})
		territories[i], _, _ = offerCodePriceRelationshipIDs(item.Relationships)
	}
	// Apple names the territory only when it is included.
	if strings.Join(territories, "") != "" {
		headers = slices.Insert(headers, 1, "Territory")
		for i := range rows {
			rows[i] = slices.Insert(rows[i], 1, territories[i])
		}
	}
	return headers, rows
}

func subscriptionPromotionalOffersRows(resp *SubscriptionPromotionalOffersResponse) ([]string, [][]string) {
	headers := []string{"ID", "Name", "Offer Code", "Duration", "Mode", "Periods", "Target Plan Type"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		attrs := item.Attributes
		rows = append(rows, []string{item.ID, compactWhitespace(attrs.Name), attrs.OfferCode, string(attrs.Duration), string(attrs.OfferMode), formatInt(attrs.NumberOfPeriods), string(attrs.TargetSubscriptionPlanType)})
	}
	return headers, rows
}

func subscriptionPromotionalOfferPricesRows(resp *SubscriptionPromotionalOfferPricesResponse) ([]string, [][]string, error) {
	headers := []string{"ID", "Territory", "Price Point"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		territoryID, pricePointID, err := offerCodePriceRelationshipIDs(item.Relationships)
		if err != nil {
			return nil, nil, err
		}
		rows = append(rows, []string{item.ID, territoryID, pricePointID})
	}
	return headers, rows, nil
}

func subscriptionAppStoreReviewScreenshotRows(resp *SubscriptionAppStoreReviewScreenshotResponse) ([]string, [][]string) {
	headers := []string{"ID", "File Name", "File Size", "State"}
	attrs := resp.Data.Attributes
	rows := [][]string{{resp.Data.ID, attrs.FileName, attributeCell(resp.Data, "fileSize", attrs.FileSize), formatAppMediaAssetState(attrs.AssetDeliveryState)}}
	return headers, rows
}
