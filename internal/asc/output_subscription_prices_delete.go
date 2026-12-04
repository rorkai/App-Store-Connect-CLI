package asc

import (
	"fmt"
	"strings"
)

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
	Failures        []SubscriptionPriceBulkDeleteFailure `json:"failures,omitempty"`
}

func registerSubscriptionPriceBulkDeleteRenderers() {
	registerDirect(func(v *SubscriptionPriceBulkDeleteSummary, render func([]string, [][]string)) error {
		h, r := subscriptionPriceBulkDeleteSummaryRows(v)
		render(h, r)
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
	return headers, [][]string{row}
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
