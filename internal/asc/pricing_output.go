package asc

import (
	"strings"
)

func territoriesRows(resp *TerritoriesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Currency"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{item.ID, item.Attributes.Currency})
	}
	return headers, rows
}

func appPricePointsRows(resp *AppPricePointsV3Response) ([]string, [][]string) {
	headers := []string{"ID", "Customer Price", "Proceeds"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			item.Attributes.CustomerPrice,
			item.Attributes.Proceeds,
		})
	}
	return headers, rows
}

func appPricesRows(resp *AppPricesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Start Date", "End Date", "Manual"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.StartDate),
			compactWhitespace(item.Attributes.EndDate),
			attributeCell(item, "manual", item.Attributes.Manual),
		})
	}
	return headers, rows
}

func appPriceScheduleRows(resp *AppPriceScheduleResponse) ([]string, [][]string) {
	headers := []string{"ID"}
	rows := [][]string{{resp.Data.ID}}
	return headers, rows
}

func appAvailabilityRows(resp *AppAvailabilityV2Response) ([]string, [][]string) {
	headers := []string{"ID", "Available In New Territories"}
	rows := [][]string{{resp.Data.ID, attributeCell(resp.Data, "availableInNewTerritories", resp.Data.Attributes.AvailableInNewTerritories)}}
	return headers, rows
}

func territoryAvailabilitiesRows(resp *TerritoryAvailabilitiesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Territory", "Available", "Release Date", "Preorder Enabled", "Content Statuses"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		territoryID, _ := TerritoryOfAvailability(item)
		rows = append(rows, []string{
			item.ID,
			territoryID,
			attributeCell(item, "available", item.Attributes.Available),
			compactWhitespace(item.Attributes.ReleaseDate),
			attributeCell(item, "preOrderEnabled", item.Attributes.PreOrderEnabled),
			compactWhitespace(strings.Join(item.Attributes.ContentStatuses, ", ")),
		})
	}
	return headers, rows
}
