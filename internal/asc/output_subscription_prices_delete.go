package asc

import (
	"fmt"
	"strings"
)

// SubscriptionPriceBulkDeleteTarget is one scheduled price a bulk deletion
// selects.
type SubscriptionPriceBulkDeleteTarget struct {
	Territory string `json:"territory"`
	PriceID   string `json:"priceId"`
	StartDate string `json:"startDate"`
	PlanType  string `json:"planType"`
}

// SubscriptionPriceBulkDeleteFailure records one failed scheduled price deletion.
type SubscriptionPriceBulkDeleteFailure struct {
	Territory string `json:"territory"`
	PriceID   string `json:"priceId"`
	StartDate string `json:"startDate,omitempty"`
	PlanType  string `json:"planType,omitempty"`
	Error     string `json:"error"`
}

// SubscriptionPriceBulkDeleteSummary summarizes a bulk scheduled subscription
// price deletion run.
type SubscriptionPriceBulkDeleteSummary struct {
	SubscriptionID  string                               `json:"subscriptionId"`
	AllTerritories  bool                                 `json:"allTerritories"`
	Territories     []string                             `json:"territories,omitempty"`
	StartDate       string                               `json:"startDate,omitempty"`
	PlanType        string                               `json:"planType,omitempty"`
	DryRun          bool                                 `json:"dryRun"`
	ContinueOnError bool                                 `json:"continueOnError"`
	Total           int                                  `json:"total"`
	Deleted         int                                  `json:"deleted"`
	Failed          int                                  `json:"failed"`
	Prices          []SubscriptionPriceBulkDeleteTarget  `json:"prices,omitempty"`
	Failures        []SubscriptionPriceBulkDeleteFailure `json:"failures,omitempty"`

	// RemainingTerritories still have a targeted price after a partial failure.
	RemainingTerritories []string `json:"remainingTerritories,omitempty"`
}

func registerSubscriptionPriceBulkDeleteRenderers() {
	registerDirect(func(v *SubscriptionPriceBulkDeleteSummary, render func([]string, [][]string)) error {
		h, r := subscriptionPriceBulkDeleteSummaryRows(v)
		render(h, r)
		if len(v.Prices) > 0 {
			render([]string{"Territory", "Price ID", "Start Date", "Plan Type"}, subscriptionPriceBulkDeleteTargetRows(v.Prices))
		}
		if len(v.Failures) > 0 {
			fh, fr := subscriptionPriceBulkDeleteFailureRows(v)
			render(fh, fr)
		}
		return nil
	})
}

func subscriptionPriceBulkDeleteSummaryRows(summary *SubscriptionPriceBulkDeleteSummary) ([]string, [][]string) {
	headers := []string{"Subscription ID"}
	row := []string{summary.SubscriptionID}
	if summary.AllTerritories {
		headers = append(headers, "Scope")
		row = append(row, "all-territories")
	} else if len(summary.Territories) > 0 {
		headers = append(headers, "Territories")
		row = append(row, strings.Join(summary.Territories, ","))
	}
	if summary.StartDate != "" {
		headers = append(headers, "Start Date")
		row = append(row, summary.StartDate)
	}
	if summary.PlanType != "" {
		headers = append(headers, "Plan Type")
		row = append(row, summary.PlanType)
	}
	headers = append(headers, "Dry Run", "Continue On Error", "Total", "Deleted", "Failed")
	row = append(
		row,
		fmt.Sprintf("%t", summary.DryRun),
		fmt.Sprintf("%t", summary.ContinueOnError),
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

func subscriptionPriceBulkDeleteTargetRows(prices []SubscriptionPriceBulkDeleteTarget) [][]string {
	rows := make([][]string, 0, len(prices))
	for _, price := range prices {
		rows = append(rows, []string{price.Territory, price.PriceID, price.StartDate, price.PlanType})
	}
	return rows
}

func subscriptionPriceBulkDeleteFailureRows(summary *SubscriptionPriceBulkDeleteSummary) ([]string, [][]string) {
	rows := make([][]string, 0, len(summary.Failures))
	for _, failure := range summary.Failures {
		rows = append(rows, []string{
			failure.Territory,
			failure.PriceID,
			failure.StartDate,
			failure.PlanType,
			failure.Error,
		})
	}
	return []string{"Territory", "Price ID", "Start Date", "Plan Type", "Error"}, rows
}
