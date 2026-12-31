package asc

import (
	"encoding/json"
	"fmt"
)

func offerCodeCustomCodeRow(id, customCode string, numberOfCodes int, expirationDate, createdDate string, active bool) []string {
	return []string{
		SanitizeTerminalText(id),
		SanitizeTerminalText(customCode),
		fmt.Sprintf("%d", numberOfCodes),
		SanitizeTerminalText(expirationDate),
		SanitizeTerminalText(createdDate),
		fmt.Sprintf("%t", active),
	}
}

func offerCodeCustomCodesRows(resp *SubscriptionOfferCodeCustomCodesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Custom Code", "Codes", "Expires", "Created", "Active"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		attrs := item.Attributes
		rows = append(rows, offerCodeCustomCodeRow(item.ID, attrs.CustomCode, attrs.NumberOfCodes, attrs.ExpirationDate, attrs.CreatedDate, attrs.Active))
	}
	return headers, rows
}

func offerCodePricesRows(resp *SubscriptionOfferCodePricesResponse) ([]string, [][]string, error) {
	included, err := subscriptionPriceIncludedAttributes(resp.Included)
	if err != nil {
		return nil, nil, err
	}
	headers := []string{"ID", "Territory", "Price Point", "Customer Price", "Currency"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		territoryID, pricePointID, err := offerCodePriceRelationshipIDs(item.Relationships)
		if err != nil {
			return nil, nil, err
		}
		rows = append(rows, []string{
			SanitizeTerminalText(item.ID),
			SanitizeTerminalText(territoryID),
			SanitizeTerminalText(pricePointID),
			SanitizeTerminalText(includedAttributeValue(included, ResourceTypeSubscriptionPricePoints, pricePointID, "customerPrice")),
			SanitizeTerminalText(includedAttributeValue(included, ResourceTypeTerritories, territoryID, "currency")),
		})
	}
	return headers, rows, nil
}

func offerCodePriceRelationshipIDs(raw json.RawMessage) (string, string, error) {
	if len(raw) == 0 {
		return "", "", nil
	}
	var relationships SubscriptionOfferCodePriceRelationships
	if err := json.Unmarshal(raw, &relationships); err != nil {
		return "", "", fmt.Errorf("decode offer code price relationships: %w", err)
	}
	pricePointID := ""
	if relationships.SubscriptionPricePoint != nil {
		pricePointID = relationships.SubscriptionPricePoint.Data.ID
	}
	return relationships.Territory.Data.ID, pricePointID, nil
}

func offerCodeValuesRows(result *OfferCodeValuesResult) ([]string, [][]string) {
	if len(result.RedeemURLs) > 0 {
		headers := []string{"Code", "Redeem URL"}
		rows := make([][]string, 0, len(result.Codes))
		for i, code := range result.Codes {
			redeemURL := ""
			if i < len(result.RedeemURLs) {
				redeemURL = result.RedeemURLs[i]
			}
			rows = append(rows, []string{SanitizeTerminalText(code), SanitizeTerminalText(redeemURL)})
		}
		return headers, rows
	}

	headers := []string{"Code"}
	rows := make([][]string, 0, len(result.Codes))
	for _, code := range result.Codes {
		rows = append(rows, []string{SanitizeTerminalText(code)})
	}
	return headers, rows
}
